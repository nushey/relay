package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

type handApp struct {
	*liveApp
	events []string
	turns  map[string]func(context.Context) (string, error)
}

func newHandApp(t *testing.T) *handApp {
	t.Helper()
	h := &handApp{liveApp: watch(fakeApp(t, tempStore(t, false), session.History{}, nil, nil)), turns: map[string]func(context.Context) (string, error){}}
	h.conversation.agent = h.thread("m")
	h.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		h.events = append(h.events, "open "+model)
		return h.thread(model), nil
	}
	return h
}

func (h *handApp) thread(model string) *harnesstest.Agent {
	return &harnesstest.Agent{
		NativeID:  "thread-" + model,
		ModelName: model,
		OnTurn: func(ctx context.Context, input string) (string, error) {
			message := taskName(input)
			h.events = append(h.events, "turn "+model+" "+message)
			if turn := h.turns[message]; turn != nil {
				return turn(ctx)
			}
			return "reply to " + message, nil
		},
		OnSetEffort: func(_ context.Context, effort string) error {
			h.events = append(h.events, "effort "+effort)
			return nil
		},
	}
}

func (a *app) liveCommand(ctx context.Context, text string) { a.acceptCommand(ctx, text, nil)() }

func (h *handApp) during(t *testing.T, commands ...string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		for _, text := range commands {
			h.liveCommand(t.Context(), text)
		}
		if ctx.Err() != nil {
			t.Errorf("%q stopped the turn", commands)
		}
		return "reply", nil
	}
}

func (h *handApp) stopped(t *testing.T, commands ...string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		for _, text := range commands {
			h.liveCommand(t.Context(), text)
		}
		awaitStop(t, ctx)
		return "", ctx.Err()
	}
}

func awaitStop(t *testing.T, ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Error("not stopped")
	}
}

func (h *handApp) said(text string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.IndexFunc(h.messages, func(m string) bool { return strings.Contains(m, text) })
}

func (h *handApp) times(text string) (n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.messages {
		if strings.Contains(m, text) {
			n++
		}
	}
	return n
}

func (h *handApp) expect(t *testing.T, events ...string) {
	t.Helper()
	if !slices.Equal(h.events, events) {
		t.Fatalf("events = %q, want %q\n%q", h.events, events, h.messages)
	}
}

func TestWaitingChangesApplyBeforeTheNextMessage(t *testing.T) {
	h := newHandApp(t)
	h.turns["first"] = h.during(t, "/clean", "/model alt/x")
	s := script(t, h.app, "first", "second", "/exit")
	s.converse(h.app)
	h.expect(t, "turn m first", "open x", "turn x second")
	confirmed, cleaned, switched := h.said("/model applies when the turn ends."), h.said("No preserved worktrees to clean."), h.said("Switched to alt/x")
	if h.said("/clean applies when the turn ends.") < 0 || confirmed < 0 || cleaned < confirmed || switched < cleaned {
		t.Fatalf("messages = %q", h.messages)
	}
	if got := chatHolds(s); !slices.Equal(got, []bool{false, false, false}) {
		t.Fatalf("holds = %v", got)
	}
}

func TestLaterChangeReplacesTheWaitingOne(t *testing.T) {
	t.Run("model", func(t *testing.T) {
		h := newHandApp(t)
		h.turns["first"] = h.during(t, "/model fake/n", "/model alt/x")
		script(t, h.app, "first", "second", "/exit").converse(h.app)
		h.expect(t, "turn m first", "open x", "turn x second")
	})
	t.Run("effort", func(t *testing.T) {
		h := newHandApp(t)
		liveEfforts(h.app)
		h.turns["first"] = h.during(t, "/effort", "/effort")
		script(t, h.app, "first", "low", "high", "second", "/exit").converse(h.app)
		h.expect(t, "turn m first", "effort high", "turn m second")
		if h.conversation.effort() != "high" {
			t.Fatalf("effort = %q", h.conversation.effort())
		}
	})
}

func TestInvalidTargetIsRejectedDuringTheTurn(t *testing.T) {
	h := newHandApp(t)
	h.turns["first"] = func(context.Context) (string, error) {
		h.liveCommand(t.Context(), "/model nope/x")
		if h.said("nope/x") < 0 || h.said("applies when") >= 0 {
			t.Errorf("messages = %q", h.messages)
		}
		return "reply", nil
	}
	script(t, h.app, "first", "second", "/exit").converse(h.app)
	h.expect(t, "turn m first", "turn m second")
}

func TestWaitingChangesApplyAfterAnUncleanTurn(t *testing.T) {
	for name, end := range map[string]func(*handApp) error{
		"cancelled": func(h *handApp) error {
			h.mu.Lock()
			cancel := h.works[len(h.works)-1].Cancel
			h.mu.Unlock()
			cancel()
			return context.Canceled
		},
		"failed": func(*handApp) error { return errors.New("boom") },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHandApp(t)
			h.turns["first"] = func(context.Context) (string, error) {
				h.liveCommand(t.Context(), "/model alt/x")
				return "", end(h)
			}
			s := script(t, h.app, "first", "/exit")
			s.converse(h.app)
			h.expect(t, "turn m first", "open x")
			if got := chatHolds(s); !slices.Equal(got, []bool{false, true}) {
				t.Fatalf("holds = %v", got)
			}
		})
	}
}

func TestFailedWaitingChangeHoldsTheQueue(t *testing.T) {
	h := newHandApp(t)
	h.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return nil, errors.New("cannot start")
	}
	h.turns["first"] = h.during(t, "/model alt/x")
	s := script(t, h.app, "first", "second", "/exit")
	s.converse(h.app)
	h.expect(t, "turn m first", "turn m second")
	if got := chatHolds(s); !slices.Equal(got, []bool{false, true, false}) || h.said("cannot start") < 0 {
		t.Fatalf("holds = %v messages = %q", got, h.messages)
	}
}

func TestFatalErrorFromAWaitingChangeEndsRelay(t *testing.T) {
	h := newHandApp(t)
	fatal := errors.New("fatal")
	h.turns["first"] = func(context.Context) (string, error) {
		h.changes.add(waiting{effect: effect{scopeTurn, func(context.Context) (bool, error) { return false, fatal }}})
		return "reply", nil
	}
	s := script(t, h.app, "first")
	if err := h.converse(t.Context()); !errors.Is(err, fatal) {
		t.Fatalf("converse = %v", err)
	}
	s.done()
}

func TestQuotaPauseDropsWaitingChanges(t *testing.T) {
	for command, picks := range map[string][]string{"/model alt/x": nil, "/effort": {"high"}, "/clean": nil} {
		t.Run(command, func(t *testing.T) {
			h := newHandApp(t)
			liveEfforts(h.app)
			h.turns["first"] = func(context.Context) (string, error) {
				delete(h.turns, "first")
				h.liveCommand(t.Context(), command)
				return "", harness.ErrQuota
			}
			s := script(t, h.app, append(append([]string{"first"}, picks...), recoverStay, "/exit")...)
			s.converse(h.app)
			h.expect(t, "turn m first")
			name, _, _ := strings.Cut(command, " ")
			dropped := h.said(name + " was not applied: Relay is paused on quota.")
			summary := h.said("Orchestrator paused · Quota exhausted")
			if dropped < 0 || summary < dropped || h.said("worktree") >= 0 || h.conversation.effort() != "" || h.coord.Principal == nil {
				t.Fatalf("messages = %q", h.messages)
			}
			if last := s.prompts[len(s.prompts)-2]; last.Text != "Recovery" {
				t.Fatalf("prompts = %+v", s.prompts)
			}
			if _, waits := h.changes.next(false); waits {
				t.Fatal("change still waiting")
			}
		})
	}
}

func TestChangeEnteredWhilePausedAppliesAsWhenIdle(t *testing.T) {
	h := newHandApp(t)
	h.turns["first"] = func(context.Context) (string, error) {
		delete(h.turns, "first")
		return "", harness.ErrQuota
	}
	h.usage = func(context.Context, []string) []harness.ProviderUsage {
		h.liveCommand(t.Context(), "/model alt/x")
		return nil
	}
	script(t, h.app, "first", recoverStay, "/usage", "/exit").converse(h.app)
	if len(h.events) != 3 || h.events[1] != "open x" || !strings.HasPrefix(h.events[2], "turn x ") || h.said("was not applied") >= 0 || h.coord.IsPaused() {
		t.Fatalf("events = %q messages = %q", h.events, h.messages)
	}
}

func TestConversationCommandsStopTheTurn(t *testing.T) {
	for _, command := range []string{"/new", "/clear", "/renew", "/resume", "/exit"} {
		t.Run(command, func(t *testing.T) {
			h := newHandApp(t)
			other := saveOther(t, h.store)
			h.turns["first"] = h.stopped(t, command)
			answers := []string{"earlier", "first"}
			if command == "/resume" {
				answers = append(answers, other)
			}
			if command != "/exit" {
				answers = append(answers, "/exit")
			}
			s := script(t, h.app, answers...)
			s.converse(h.app)
			after := h.conversation.snapshot()
			if h.said(command+" stops the turn.") < 0 {
				t.Fatalf("messages = %q", h.messages)
			}
			switch command {
			case "/new", "/clear":
				h.expect(t, "turn m earlier", "turn m first", "open m")
				if len(after.Entries) != 0 || after.Carried != "" {
					t.Fatalf("conversation = %+v", after)
				}
			case "/renew":
				h.expect(t, "turn m earlier", "turn m first", "open m")
				if after.Renewal == nil || !strings.Contains(after.Carried, "earlier") {
					t.Fatalf("conversation = %+v", after)
				}
			case "/resume":
				if after.ID != other {
					t.Fatalf("session = %q, want %q", after.ID, other)
				}
			case "/exit":
				h.expect(t, "turn m earlier", "turn m first")
				return
			}
			if got := chatHolds(s); !slices.Equal(got, []bool{false, false, true}) {
				t.Fatalf("holds = %v", got)
			}
		})
	}
}

func TestWaitingRenewRechecksThatThereIsSomethingToRenew(t *testing.T) {
	h := newHandApp(t)
	h.usage = func(context.Context, []string) []harness.ProviderUsage {
		h.liveCommand(t.Context(), "/renew")
		return nil
	}
	script(t, h.app, "/usage", "/exit").converse(h.app)
	h.expect(t)
	if h.said("Nothing to renew yet.") < 0 {
		t.Fatalf("messages = %q", h.messages)
	}
}

func TestResumeWithoutAnotherSessionKeepsTheTurn(t *testing.T) {
	for name, pick := range map[string]func(*handApp) string{
		"closed": func(*handApp) string { return "" },
		"active": func(h *handApp) string { return h.conversation.id() },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHandApp(t)
			h.turns["first"] = h.during(t, "/resume")
			var chats int
			h.prompter.ask = func(p tui.Prompt) string {
				if p.Kind == tui.Select {
					return pick(h)
				}
				chats++
				return []string{"first", "/exit"}[chats-1]
			}
			if err := h.converse(t.Context()); err != nil {
				t.Fatal(err)
			}
			h.expect(t, "turn m first")
			if count(h.conversation.snapshot().Entries, "reply") != 1 {
				t.Fatalf("turn lost its reply: %q", h.messages)
			}
		})
	}
}

func TestNewStopsARunningBatch(t *testing.T) {
	h := newHandApp(t)
	together := barrier(2)
	stopped := make(chan string, 2)
	h.subagent = func(_ context.Context, _ harness.Options, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(ctx context.Context, task string) (string, error) {
			if err := together(); err != nil {
				return "", err
			}
			if taskName(task) == "one" {
				h.liveCommand(t.Context(), "/new")
			}
			awaitStop(t, ctx)
			stopped <- taskName(task)
			return "", ctx.Err()
		}}, nil
	}
	h.turns["first"] = func(context.Context) (string, error) {
		for _, task := range []string{"one", "two"} {
			if _, err := h.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: task, Access: session.AccessRead}); err != nil {
				return "", err
			}
		}
		return "queued", nil
	}
	script(t, h.app, "first", "/exit").converse(h.app)
	h.expect(t, "turn m first", "open m")
	if len(stopped) != 2 || len(h.conversation.jobs()) != 0 {
		t.Fatalf("stopped %d jobs = %+v", len(stopped), h.conversation.jobs())
	}
}

func TestNewStopsIdleQueries(t *testing.T) {
	for command, want := range map[string]string{"/usage": "Usage check cancelled.", "/mcp": "MCP check cancelled."} {
		t.Run(command, func(t *testing.T) {
			h := newHandApp(t)
			query := func(ctx context.Context) {
				h.liveCommand(t.Context(), "/new")
				awaitStop(t, ctx)
			}
			h.usage = func(ctx context.Context, _ []string) []harness.ProviderUsage {
				query(ctx)
				return nil
			}
			h.conversation.agent.(*harnesstest.Agent).OnMCPServers = func(ctx context.Context) ([]harness.MCPServer, error) {
				query(ctx)
				return nil, ctx.Err()
			}
			script(t, h.app, command, "/exit").converse(h.app)
			h.expect(t, "open m")
			if h.said(want) < 0 {
				t.Fatalf("messages = %q", h.messages)
			}
		})
	}
}

func TestStoppingDoesNotWaitForAModeChange(t *testing.T) {
	h := newHandApp(t)
	h.turns["first"] = func(ctx context.Context) (string, error) {
		release := h.modes.hold()
		defer release()
		h.liveCommand(t.Context(), "/new")
		awaitStop(t, ctx)
		return "", ctx.Err()
	}
	script(t, h.app, "first", "/exit").converse(h.app)
	h.expect(t, "turn m first", "open m")
}

func TestCommandJustBeforeTheTurnEndsRunsOnce(t *testing.T) {
	h := newHandApp(t)
	h.turns["first"] = func(context.Context) (string, error) {
		h.liveCommand(t.Context(), "/model alt/x")
		h.liveCommand(t.Context(), "/new")
		return "reply", nil
	}
	script(t, h.app, "first", "/exit").converse(h.app)
	h.expect(t, "turn m first", "open x", "open x")
	if h.times("Switched to alt/x") != 1 {
		t.Fatalf("messages = %q", h.messages)
	}
}

func TestCommandAsTheTurnEndsRunsOnce(t *testing.T) {
	h := newHandApp(t)
	posted := make(chan struct{})
	h.turns["first"] = func(context.Context) (string, error) {
		go func() {
			h.liveCommand(t.Context(), "/model alt/x")
			close(posted)
		}()
		return "reply", nil
	}
	var chats int
	h.prompter.ask = func(p tui.Prompt) string {
		chats++
		if chats == 1 {
			return "first"
		}
		if h.conversation.snapshot().Model != "x" {
			awaitStop(t, p.Ctx)
			return ""
		}
		<-posted
		return "/exit"
	}
	if err := h.converse(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.expect(t, "turn m first", "open x")
}

func TestCommandWithAnOpenChatPromptRunsOnce(t *testing.T) {
	for command, events := range map[string][]string{
		"/model alt/x": {"turn m first", "open x"},
		"/new":         {"turn m first", "open m"},
	} {
		t.Run(command, func(t *testing.T) {
			h := newHandApp(t)
			s := script(t, h.app, "first", "", "/exit")
			s.onAsk = func(p tui.Prompt) {
				if len(s.prompts) != 2 {
					return
				}
				posted := make(chan struct{})
				go func() {
					h.liveCommand(t.Context(), command)
					close(posted)
				}()
				awaitStop(t, p.Ctx)
				<-posted
			}
			s.converse(h.app)
			h.expect(t, events...)
			if got := chatHolds(s); !slices.Equal(got, []bool{false, false, command == "/new"}) {
				t.Fatalf("holds = %v", got)
			}
		})
	}
}

func TestCommandAfterAQueuedMessageWasTakenRunsOnce(t *testing.T) {
	for command, events := range map[string][]string{
		"/model alt/x": {"turn m first", "open x", "turn x queued"},
		"/new":         {"turn m first", "open m"},
		"/exit":        {"turn m first"},
	} {
		t.Run(command, func(t *testing.T) {
			h := newHandApp(t)
			answers := []string{"first", "queued", "/exit"}
			if command == "/exit" {
				answers = answers[:2]
			}
			s := script(t, h.app, answers...)
			s.onAsk = func(tui.Prompt) {
				if len(s.prompts) == 2 {
					h.liveCommand(t.Context(), command)
				}
			}
			s.converse(h.app)
			h.expect(t, events...)
		})
	}
}

func TestOpenPickerDelaysTheNextPrompt(t *testing.T) {
	h := newHandApp(t)
	liveEfforts(h.app)
	opened, ended, posted := make(chan struct{}), make(chan struct{}, 2), make(chan struct{})
	ui := h.ui
	publish := ui.Work
	ui.Work = func(w tui.Work) {
		publish(w)
		if w.Cancel == nil {
			ended <- struct{}{}
		}
	}
	h.setUI(ui)
	h.turns["first"] = func(context.Context) (string, error) {
		go func() {
			h.liveCommand(t.Context(), "/effort")
			close(posted)
		}()
		<-opened
		return "reply", nil
	}
	h.turns["second"] = func(context.Context) (string, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if !slices.Contains(h.messages, "Effort · high") {
			t.Errorf("message sent before the effort change: %q", h.messages)
		}
		return "reply", nil
	}
	var chats int
	h.prompter.ask = func(p tui.Prompt) string {
		if p.Kind == tui.Select {
			close(opened)
			<-ended
			return "high"
		}
		chats++
		return []string{"first", "second", "/exit"}[chats-1]
	}
	if err := h.converse(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-posted
}

func TestNewWithdrawsTheRecoveryMenu(t *testing.T) {
	h := newHandApp(t)
	h.turns["first"] = func(context.Context) (string, error) { return "", harness.ErrQuota }
	s := script(t, h.app, "first", "", "/exit")
	s.onAsk = func(p tui.Prompt) {
		if p.Text == "Recovery" {
			go h.liveCommand(t.Context(), "/new")
			awaitStop(t, p.Ctx)
		}
	}
	s.converse(h.app)
	h.expect(t, "turn m first", "open m")
	if !slices.Equal(s.kinds(), []tui.Kind{tui.Chat, tui.Select, tui.Chat}) || h.coord.IsPaused() {
		t.Fatalf("prompts = %+v", s.prompts)
	}
}

func TestPendingKeepsTheEnteredOrder(t *testing.T) {
	var p pending
	turn := effect{scope: scopeTurn}
	first, second, third := p.enter(), p.enter(), p.enter()
	p.add(waiting{name: "/b", order: second, effect: turn})
	p.add(waiting{name: "/a", order: first, effect: turn})
	p.add(waiting{name: "/b", order: third, text: "later", effect: turn})
	var got []string
	for w, ok := p.next(false); ok; w, ok = p.next(false) {
		got = append(got, w.name+w.text)
	}
	if !slices.Equal(got, []string{"/a", "/blater"}) {
		t.Fatalf("order = %q", got)
	}
}

func TestOnlyAReplacedConversationDiscardsTheQueue(t *testing.T) {
	for name, test := range map[string]struct {
		command string
		idle    bool
		pick    func(other string) []string
		want    int
	}{
		"new":              {command: "/new", want: 1},
		"clear":            {command: "/clear", want: 1},
		"renew":            {command: "/renew", want: 1},
		"resume":           {command: "/resume", pick: func(other string) []string { return []string{other} }, want: 1},
		"resume closed":    {command: "/resume", pick: func(string) []string { return []string{""} }},
		"nothing to renew": {command: "/renew", idle: true},
		"exit":             {command: "/exit"},
		"turn change":      {command: "/model alt/x"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHandApp(t)
			other := saveOther(t, h.store)
			replaced := 0
			post := func() { h.acceptCommand(t.Context(), test.command, func() { replaced++ })() }
			h.turns["first"] = func(context.Context) (string, error) {
				post()
				return "reply", nil
			}
			h.usage = func(context.Context, []string) []harness.ProviderUsage {
				post()
				return nil
			}
			answers := []string{"first"}
			if test.idle {
				answers = []string{"/usage"}
			}
			if test.pick != nil {
				answers = append(answers, test.pick(other)...)
			}
			if test.command != "/exit" {
				answers = append(answers, "/exit")
			}
			s := script(t, h.app, answers...)
			atPrompt := 0
			s.onAsk = func(p tui.Prompt) {
				if p.Kind == tui.Chat {
					atPrompt = replaced
				}
			}
			s.converse(h.app)
			if replaced != test.want || test.command != "/exit" && atPrompt != test.want {
				t.Fatalf("replaced %d times, %d before the next prompt, want %d: %q", replaced, atPrompt, test.want, h.messages)
			}
		})
	}
}

func runLate(run func(), overtaken <-chan struct{}) (done <-chan struct{}) {
	finished := make(chan struct{})
	go func() {
		select {
		case <-overtaken:
		case <-time.After(200 * time.Millisecond):
		}
		run()
		close(finished)
	}()
	return finished
}

func TestLateCommandKeepsThePausedStateOfItsEntry(t *testing.T) {
	for command, want := range map[string]string{
		"/model alt/x": "/model was not applied: Relay is paused on quota.",
		"/retry":       nothingPaused,
	} {
		t.Run(command, func(t *testing.T) {
			h := newHandApp(t)
			menu := make(chan struct{})
			var done <-chan struct{}
			h.turns["first"] = func(context.Context) (string, error) {
				delete(h.turns, "first")
				done = runLate(h.acceptCommand(t.Context(), command, nil), menu)
				return "", harness.ErrQuota
			}
			s := script(t, h.app, "first", recoverStay, "/exit")
			var opened sync.Once
			s.onAsk = func(p tui.Prompt) {
				if p.Text == "Recovery" {
					opened.Do(func() { close(menu) })
					<-done
				}
			}
			s.converse(h.app)
			h.expect(t, "turn m first")
			if h.said(want) < 0 || h.coord.Principal == nil {
				t.Fatalf("messages = %q", h.messages)
			}
		})
	}
}

func TestLateChangeAppliesBeforeTheNextMessage(t *testing.T) {
	h := newHandApp(t)
	second := make(chan struct{})
	var done <-chan struct{}
	h.turns["first"] = func(context.Context) (string, error) {
		done = runLate(h.acceptCommand(t.Context(), "/model alt/x", nil), second)
		return "reply", nil
	}
	h.turns["second"] = func(context.Context) (string, error) {
		close(second)
		<-done
		return "reply", nil
	}
	script(t, h.app, "first", "second", "/exit").converse(h.app)
	h.expect(t, "turn m first", "open x", "turn x second")
}

func TestReadOnlyQueriesNeverDelayTheNextMessage(t *testing.T) {
	for _, command := range []string{"/usage", "/mcp", "/diff"} {
		t.Run(command, func(t *testing.T) {
			h := newHandApp(t)
			h.turns["first"] = func(context.Context) (string, error) {
				h.acceptCommand(t.Context(), command, nil)
				return "reply", nil
			}
			script(t, h.app, "first", "second", "/exit")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := h.converse(ctx); err != nil {
				t.Fatal(err)
			}
			h.expect(t, "turn m first", "turn m second")
		})
	}
}

func TestSettleReturnsWhenRelayStops(t *testing.T) {
	var p pending
	p.hold()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		p.settle(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a command that never ran kept Relay from stopping")
	}
}

func TestOlderCommandDoesNotReplaceANewerOne(t *testing.T) {
	h := newHandApp(t)
	h.turns["first"] = func(context.Context) (string, error) {
		older := h.acceptCommand(t.Context(), "/model fake/n", nil)
		newer := h.acceptCommand(t.Context(), "/model alt/x", nil)
		newer()
		older()
		return "reply", nil
	}
	script(t, h.app, "first", "second", "/exit").converse(h.app)
	h.expect(t, "turn m first", "open x", "turn x second")
}

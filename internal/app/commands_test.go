package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/testkit"
	"github.com/nushey/relay/internal/tui"
)

func TestUnknownCommandsAreReported(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	for text, want := range map[string]string{
		"/modle x":      "unknown command /modle. Did you mean /model? See /help",
		"/jbos\nsecond": "unknown command /jbos. Did you mean /jobs? See /help",
		"/zzzzzzzz":     "unknown command /zzzzzzzz. See /help",
	} {
		if handled, err := a.command(t.Context(), text); !handled || err == nil || err.Error() != want {
			t.Fatalf("%q = %v, %v", text, handled, err)
		}
	}
	for _, text := range []string{"/usr/bin/x fails", "/notes.txt is wrong", "/retry"} {
		if handled, err := a.command(t.Context(), text); handled || err != nil {
			t.Fatalf("%q = %v, %v", text, handled, err)
		}
	}
}

func TestCommandHintsMatchAndAreSorted(t *testing.T) {
	var names []string
	for _, h := range TUIConfig().Commands {
		names = append(names, h.Name)
		if h.Description == "" {
			t.Fatalf("command hint %q missing description", h.Name)
		}
		if !strings.Contains(help, h.Name) {
			t.Fatalf("command hint %q missing from help text", h.Name)
		}
	}
	for _, name := range []string{"/base", "/diff", "/mcp", "/mode", "/permission", "/renew"} {
		if !slices.Contains(names, name) {
			t.Fatalf("%s missing from command hints", name)
		}
	}
	if len(names) == 0 {
		t.Fatal("commandHints is empty")
	}
	if !slices.IsSorted(names) {
		t.Fatalf("commandHints not sorted: %v", names)
	}
	if len(slices.Compact(slices.Clone(names))) != len(names) {
		t.Fatalf("commandHints contains duplicate names: %v", names)
	}
}

func TestRecoverWithoutAPause(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var out strings.Builder
	a.setUI(captureUI(&out))
	if handled, err := a.command(t.Context(), "/recover"); !handled || err != nil || !strings.Contains(out.String(), "Nothing is paused.") {
		t.Fatal(handled, err, out.String())
	}
}

type liveApp struct {
	*app
	mu       sync.Mutex
	messages []string
	works    []tui.Work
	status   tui.Status
	release  chan struct{}
	done     chan error
}

func watch(a *app) *liveApp {
	l := &liveApp{app: a}
	a.setUI(tui.UI{
		Emit: func(e tui.Entry) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.messages = append(l.messages, strings.TrimSpace(e.Title+" "+e.Text))
		},
		Work: func(w tui.Work) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.works = append(l.works, w)
		},
		Status: func(s tui.Status) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.status = s
		},
		OpenDiff: func(_ context.Context, v tui.DiffViewer) { a.system("diff viewer " + v.Files[0].Path) },
	})
	a.usage = func(context.Context, []string) []harness.ProviderUsage {
		return []harness.ProviderUsage{{Provider: "fake", Note: "usage note"}}
	}
	return l
}

func (l *liveApp) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	messages := l.messages
	l.messages = nil
	return messages
}

func (l *liveApp) published() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.works)
}

func (l *liveApp) live(t *testing.T, text string) string {
	t.Helper()
	l.take()
	l.liveCommand(t.Context(), text)
	return strings.Join(l.take(), "\n")
}

func heldTurn(t *testing.T, store *session.Store, before ...error) *liveApp {
	t.Helper()
	started := make(chan struct{})
	release := make(chan struct{})
	a := fakeApp(t, store, session.History{}, func(*app, string) (string, error) {
		if len(before) > 0 {
			err := before[0]
			before = before[1:]
			return "", err
		}
		close(started)
		<-release
		return "reply", nil
	}, nil)
	l := watch(a)
	l.release, l.done = release, make(chan error, 1)
	input := "hello"
	if len(before) > 0 {
		if err := a.chat(t.Context(), input); err != nil {
			t.Fatal(err)
		}
		input = "/retry"
	}
	go func() { l.done <- a.chat(t.Context(), input) }()
	<-started
	return l
}

func (l *liveApp) finish(t *testing.T) {
	t.Helper()
	close(l.release)
	if err := <-l.done; err != nil {
		t.Fatal(err)
	}
	if count(l.conversation.snapshot().Entries, "reply") != 1 {
		t.Fatalf("turn lost its reply: %+v", l.conversation.snapshot().Entries)
	}
}

func saveOther(t *testing.T, store *session.Store) string {
	t.Helper()
	other := session.History{Harness: "fake", Model: "m"}
	if err := store.Save(&other); err != nil {
		t.Fatal(err)
	}
	return other.ID
}

func liveEfforts(a *app) {
	a.coord.SetModelSpecs(map[string][]session.ModelSpec{"fake": {{ID: "m", Effort: session.EffortSpec{Levels: []string{"low", "high"}}}}})
}

func TestRunNowCommandsCompleteDuringATurn(t *testing.T) {
	l := heldTurn(t, tempStore(t, true))
	if err := l.store.SaveBaseBranch(strings.TrimSpace(testkit.Git(t, "branch", "--show-current"))); err != nil {
		t.Fatal(err)
	}
	if err := put(".", "changed.txt", "new\n"); err != nil {
		t.Fatal(err)
	}
	l.skills = map[string][]harness.Skill{"fake": {{Name: "review"}}}
	l.modes.setState(harness.ModeAsk, "")
	for _, step := range []struct{ text, want string }{
		{"/help", "/models · /model"},
		{"/models", "fake/m"},
		{"/jobs", "No delegations yet."},
		{"/context", "Context · fake/m"},
		{"/usage", "usage note"},
		{"/diff", "diff viewer changed.txt"},
		{"/skill", "/review"},
		{"/mcp", "no MCP servers reported"},
		{"/base", "Base"},
		{"/default", "No default model configured."},
		{"/default fake/n", "Default · fake/n"},
		{"/route research fake/m", "Route · research · fake/m"},
		{"/mode plan", "Work mode · plan"},
		{"/permission", "Permission · ask"},
		{"/model", "Orchestrator · fake/m"},
	} {
		if got := l.live(t, step.text); !strings.Contains(got, step.want) || strings.Contains(got, "when the turn ends") {
			t.Fatalf("%s = %q, want %q", step.text, got, step.want)
		}
	}
	if !l.modes.cancellable() {
		t.Fatal("turn no longer running")
	}
	l.finish(t)
}

func (m *modes) cancellable() bool {
	turn := m.turnCtx()
	return turn != nil && turn.Err() == nil
}

func TestEveryCommandHasAMidTurnBehavior(t *testing.T) {
	type step struct {
		args, pick string
		scope      scope
	}
	behaviors := map[string][]step{
		"/base":       {{}},
		"/clean":      {{scope: scopeTurn}},
		"/clear":      {{scope: scopeConversation}},
		"/context":    {{}},
		"/default":    {{}, {args: "fake/n"}},
		"/diff":       {{}},
		"/effort":     {{}, {pick: "high", scope: scopeTurn}},
		"/exit":       {{scope: scopeConversation}},
		"/help":       {{}},
		"/jobs":       {{}},
		"/mcp":        {{}},
		"/mode":       {{}, {args: "plan"}},
		"/model":      {{}, {args: "fake/m"}, {args: "fake/m", pick: "high", scope: scopeTurn}, {args: "alt/x", scope: scopeTurn}},
		"/models":     {{}},
		"/new":        {{scope: scopeConversation}},
		"/permission": {{}, {args: "auto"}},
		"/recover":    {{}},
		"/renew":      {{scope: scopeConversation}},
		"/resume":     {{}, {pick: "other", scope: scopeConversation}},
		"/retry":      {{}, {args: "alt/x"}},
		"/route":      {{}},
		"/skill":      {{}},
		"/usage":      {{}},
	}
	store := tempStore(t, false)
	l := heldTurn(t, store)
	liveEfforts(l.app)
	other := saveOther(t, store)
	for _, c := range commands {
		steps, known := behaviors[c.name]
		if !known {
			t.Errorf("%s has no expected mid-turn behavior", c.name)
		}
		delete(behaviors, c.name)
		for _, want := range steps {
			pick := want.pick
			if pick == "other" {
				pick = other
			}
			l.prompter.ask = func(tui.Prompt) string { return pick }
			before := l.conversation.snapshot()
			e, err := c.run(l.app, t.Context(), invocation{args: want.args, live: true})
			if err != nil || e.scope != want.scope || (e.apply == nil) != (want.scope == scopeNone) {
				t.Errorf("%s %s = scope %d apply %v err %v, want scope %d", c.name, want.args, e.scope, e.apply != nil, err, want.scope)
			}
			if after := l.conversation.snapshot(); after.ID != before.ID || after.Model != before.Model || after.Effort != before.Effort || len(after.Entries) != len(before.Entries) {
				t.Errorf("%s %s changed the conversation: %+v", c.name, want.args, after)
			}

			turn := heldTurn(t, store)
			liveEfforts(turn.app)
			turn.prompter.ask = func(tui.Prompt) string { return pick }
			got := turn.live(t, strings.TrimSpace(c.name+" "+want.args))
			w, waits := turn.changes.next(false)
			applies := strings.Contains(got, c.name+" applies when the turn ends.")
			stops := strings.Contains(got, c.name+" stops the turn.")
			if applies != (want.scope == scopeTurn) || stops != (want.scope == scopeConversation) || waits != (want.scope != scopeNone) || w.effect.scope != want.scope || turn.modes.cancellable() != (want.scope != scopeConversation) {
				t.Errorf("%s %s from the callback = %q, waiting %v scope %d, turn running %v", c.name, want.args, got, waits, w.effect.scope, turn.modes.cancellable())
			}
			turn.finish(t)
		}
	}
	if len(behaviors) != 0 {
		t.Errorf("behaviors without a command: %v", behaviors)
	}
	l.finish(t)
}

func TestWaitingCommandsAreNotAppliedDuringATurn(t *testing.T) {
	store := tempStore(t, false)
	l := heldTurn(t, store)
	liveEfforts(l.app)
	other := saveOther(t, store)
	agent := l.conversation.agent
	before := l.conversation.snapshot()
	for text, pick := range map[string]string{
		"/model fake/n": "high",
		"/model alt/x":  "",
		"/effort":       "high",
		"/clean":        "",
		"/new":          "",
		"/clear":        "",
		"/renew":        "",
		"/resume":       other,
		"/exit":         "",
	} {
		l.prompter.ask = func(tui.Prompt) string { return pick }
		name, _, _ := strings.Cut(text, " ")
		want := name + " applies when the turn ends."
		if slices.Contains([]string{"/new", "/clear", "/renew", "/resume", "/exit"}, name) {
			want = name + " stops the turn."
		}
		if got := l.live(t, text); got != want {
			t.Fatalf("%s = %q, want %q", text, got, want)
		}
	}
	if after := l.conversation.snapshot(); !reflect.DeepEqual(before, after) || l.conversation.agent != agent {
		t.Fatalf("state changed: %+v", after)
	}
	l.finish(t)
}

func TestRejectedCommandsFromTheCallback(t *testing.T) {
	l := heldTurn(t, tempStore(t, false))
	for text, want := range map[string]string{
		"/model nope/x": "nope/x",
		"/recover now":  "/recover takes no arguments",
		"/mcp now":      "/mcp takes no arguments",
	} {
		if got := l.live(t, text); !strings.Contains(got, want) || strings.Contains(got, "when the turn ends") {
			t.Fatalf("%q = %q, want %q", text, got, want)
		}
	}
	l.finish(t)
}

func TestRecoverAndRetryDuringATurn(t *testing.T) {
	for name, before := range map[string][]error{"normal turn": nil, "resumed turn": {harness.ErrQuota}} {
		t.Run(name, func(t *testing.T) {
			l := heldTurn(t, tempStore(t, false), before...)
			if paused := l.coord.IsPaused(); paused != (before != nil) {
				t.Fatalf("paused = %v", paused)
			}
			for _, text := range []string{"/recover", "/retry", "/retry alt/x", "/retry job-1 alt/x"} {
				if got := l.live(t, text); got != nothingPaused {
					t.Fatalf("%s = %q", text, got)
				}
			}
			l.finish(t)
		})
	}
}

func TestRunningCommandIsNotStartedTwice(t *testing.T) {
	l := heldTurn(t, tempStore(t, false))
	started, release, finished := make(chan struct{}, 2), make(chan struct{}), make(chan struct{})
	queries := 0
	l.usage = func(context.Context, []string) []harness.ProviderUsage {
		queries++
		started <- struct{}{}
		<-release
		return nil
	}
	go func() {
		l.liveCommand(t.Context(), "/usage")
		close(finished)
	}()
	<-started
	if got := l.live(t, "/usage"); got != "/usage is already running." {
		t.Fatalf("second /usage = %q", got)
	}
	l.take()
	if handled, err := l.command(t.Context(), "/usage"); !handled || err != nil {
		t.Fatal(handled, err)
	}
	if got := l.take(); !slices.Equal(got, []string{"/usage is already running."}) {
		t.Fatalf("idle /usage = %q", got)
	}
	if got := l.live(t, "/jobs"); got != "No delegations yet." {
		t.Fatalf("/jobs = %q", got)
	}
	close(release)
	<-finished
	if queries != 1 {
		t.Fatalf("queries = %d", queries)
	}
	l.live(t, "/usage")
	if queries != 2 {
		t.Fatalf("queries after the first finished = %d", queries)
	}
	l.finish(t)
}

func TestUsageAndMCPDuringATurnLeaveTheWorkState(t *testing.T) {
	l := heldTurn(t, tempStore(t, false))
	published := l.published()
	for text, notice := range map[string]string{"/usage": "Checking provider limits…", "/mcp": "Checking MCP servers…"} {
		if got := l.live(t, text); !strings.HasPrefix(got, notice+"\n") {
			t.Fatalf("%s = %q", text, got)
		}
	}
	if got := l.published(); got != published {
		t.Fatalf("work published %d times during the turn", got-published)
	}
	l.finish(t)
}

func TestMCPFromTheCallbackTimesOut(t *testing.T) {
	if mcpTimeout != 30*time.Second {
		t.Fatalf("time limit = %s", mcpTimeout)
	}
	mcpTimeout = time.Millisecond
	t.Cleanup(func() { mcpTimeout = 30 * time.Second })
	l := heldTurn(t, tempStore(t, false))
	agent := l.conversation.agent.(*harnesstest.Agent)
	agent.OnMCPServers = func(ctx context.Context) ([]harness.MCPServer, error) {
		<-ctx.Done()
		return nil, errors.New("adapter error")
	}
	if got := l.live(t, "/mcp"); got != "Checking MCP servers…\nMCP check timed out after 1ms" {
		t.Fatalf("/mcp = %q", got)
	}
	l.finish(t)

	agent.OnMCPServers = func(ctx context.Context) ([]harness.MCPServer, error) {
		if _, limited := ctx.Deadline(); limited {
			t.Error("idle /mcp got a time limit")
		}
		return nil, nil
	}
	run(t, l.app, "/mcp")
}

func TestPermissionDuringTurnMatchesShiftTab(t *testing.T) {
	type outcome struct {
		current, pending harness.Mode
		messages         []string
		status           tui.Status
		closed           []bool
	}
	failure := errors.New("mode refused")
	for name, answer := range map[string]error{"live": nil, "unsupported": harness.ErrLiveModeUnsupported, "rejected": failure} {
		for _, workers := range []int{0, 2} {
			t.Run(name+" with "+string(rune('0'+workers))+" workers", func(t *testing.T) {
				change := func(request func(*liveApp)) outcome {
					l := heldTurn(t, tempStore(t, false))
					l.modes.setState(harness.ModeAsk, "")
					l.principal = func(context.Context, string, string, string) (harness.Agent, error) {
						t.Error("reopened the CLI")
						return nil, errors.New("reopened")
					}
					principal := l.conversation.agent.(*harnesstest.Agent)
					principal.OnSetMode = func(context.Context, harness.Mode) error { return answer }
					agents := []*harnesstest.Agent{principal}
					for i := range workers {
						id := "job-" + string(rune('1'+i))
						agent := &harnesstest.Agent{OnSetMode: func(context.Context, harness.Mode) error { return answer }}
						l.modes.startWorker(t.Context(), id, "worker "+id)
						if _, err := l.modes.adoptWorker(t.Context(), id, agent); err != nil {
							t.Fatal(err)
						}
						agents = append(agents, agent)
					}
					l.take()
					request(l)
					got := outcome{messages: l.take()}
					got.current, got.pending = l.modes.state()
					l.mu.Lock()
					got.status = l.status
					l.mu.Unlock()
					for _, agent := range agents {
						got.closed = append(got.closed, agent.Closed)
					}
					l.modes.resetWorkers()
					l.modes.setState(got.current, "")
					l.finish(t)
					return got
				}
				tab := change(func(l *liveApp) { l.modes.cycle(t.Context()) })
				typed := change(func(l *liveApp) { l.liveCommand(t.Context(), "/permission auto") })
				tab.status.Repo, typed.status.Repo = "", ""
				if !reflect.DeepEqual(tab, typed) || slices.Contains(typed.closed, true) || len(typed.messages) == 0 {
					t.Fatalf("Shift+Tab = %+v\n/permission = %+v", tab, typed)
				}
			})
		}
	}
}

func TestPermissionAlreadyActiveDuringTurn(t *testing.T) {
	l := heldTurn(t, tempStore(t, false))
	l.modes.setState(harness.ModeAsk, "")
	agent := l.conversation.agent
	if got := l.live(t, "/permission ask"); got != "Permission · ask" {
		t.Fatalf("active mode = %q", got)
	}
	l.live(t, "/permission yolo")
	if _, pending := l.modes.state(); pending != harness.ModeYolo {
		t.Fatalf("pending = %q", pending)
	}
	if got := l.live(t, "/permission ask"); got != "Permission · ask (pending change cleared)" {
		t.Fatalf("cleared = %q", got)
	}
	if got := l.live(t, "/permission fast"); got != "usage: /permission [ask|auto|yolo]" {
		t.Fatalf("invalid = %q", got)
	}
	if l.conversation.agent != agent || agent.(*harnesstest.Agent).Closed {
		t.Fatal("CLI closed")
	}
	l.finish(t)
}

func TestPermissionWhileIdleWorkRunsKeepsTheCLI(t *testing.T) {
	l := watch(fakeApp(t, tempStore(t, false), session.History{}, nil, nil))
	l.modes.setState(harness.ModeAsk, "")
	agent := l.conversation.agent.(*harnesstest.Agent)
	l.live(t, "/permission yolo")
	if _, pending := l.modes.state(); pending != harness.ModeYolo || agent.Closed {
		t.Fatalf("pending = %q closed = %v", pending, agent.Closed)
	}
}

func TestWorkModeDuringAConversationChangeIsIgnored(t *testing.T) {
	l := watch(fakeApp(t, tempStore(t, false), session.History{}, nil, nil))
	done := l.conversation.transition()
	if got := l.live(t, "/mode plan"); got != "" || l.conversation.workMode() != session.WorkModeCode {
		t.Fatalf("/mode plan = %q, mode = %s", got, l.conversation.workMode())
	}
	done()
	if got := l.live(t, "/mode plan"); !strings.HasPrefix(got, "Work mode · plan") {
		t.Fatalf("/mode plan = %q", got)
	}
}

func TestEffortApplyRechecksTheThread(t *testing.T) {
	l := watch(fakeApp(t, tempStore(t, false), session.History{}, nil, nil))
	liveEfforts(l.app)
	l.prompter.ask = func(tui.Prompt) string { return "high" }
	e, err := l.effortRun(t.Context(), invocation{})
	if err != nil || e.scope != scopeTurn {
		t.Fatal(e.scope, err)
	}
	l.conversation.setTarget("fake", "n")
	if _, err := e.apply(t.Context()); err == nil || l.conversation.effort() != "" {
		t.Fatalf("applied to another model: %v", err)
	}
	l.conversation.close()
	l.take()
	if _, err := e.apply(t.Context()); err != nil || !slices.Equal(l.take(), []string{"Use /model CLI/model"}) {
		t.Fatalf("applied without a thread: %v", err)
	}
}

func TestStartBindsTheCommandCallback(t *testing.T) {
	store := tempStore(t, false)
	var send func(string, func()) func()
	var out strings.Builder
	ui := captureUI(&out)
	ui.Status = func(tui.Status) {}
	ui.BindCommand = func(fn func(string, func()) func()) { send = fn }
	a := newApp(store, func(tui.Prompt) string {
		send("/jobs", nil)()
		return "/exit"
	}, ui)
	a.discoverAll = func(context.Context) registry.Discovery {
		return registry.Discovery{Models: map[string][]string{"codex": {"m"}}}
	}
	a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "t1", ModelName: model}, nil
	}
	if err := a.start(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No delegations yet.") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestCommandsSplitOnAnyWhitespace(t *testing.T) {
	for _, separator := range []string{" ", "\t", "\n", "\r\n", "\u00a0"} {
		t.Run(fmt.Sprintf("%q", separator), func(t *testing.T) {
			for name, send := range map[string]func(*handApp, string){
				"during a turn": func(h *handApp, text string) { h.liveCommand(t.Context(), text) },
				"idle":          func(h *handApp, text string) { script(t, h.app, text, "/exit").converse(h.app) },
			} {
				h := newHandApp(t)
				send(h, "/mode"+separator+"plan")
				if h.conversation.workMode() != session.WorkModePlan || h.said("unknown command") >= 0 {
					t.Fatalf("%s: messages = %q", name, h.messages)
				}
			}

			h := newHandApp(t)
			h.turns["first"] = func(context.Context) (string, error) {
				delete(h.turns, "first")
				return "", harness.ErrQuota
			}
			script(t, h.app, "first", recoverStay, "/model"+separator+"alt/x", "/exit").converse(h.app)
			if len(h.events) != 3 || h.events[1] != "open x" || h.coord.IsPaused() {
				t.Fatalf("paused /model: events = %q messages = %q", h.events, h.messages)
			}
		})
	}
}

func TestRetryWithoutAThreadSplitsOnAnyWhitespace(t *testing.T) {
	history := delegationPause(
		[]session.Job{{ID: "job-1", Harness: "fake", Model: "m", State: session.StatePaused, Task: "task", Access: session.AccessRead}},
		session.Pause{Job: "job-1", Input: "task"},
	)
	l := watch(fakeApp(t, tempStore(t, false), history, nil, func(string, string) (string, error) { return "done", nil }))
	l.conversation.agent = nil
	if err := l.sendMessage(t.Context(), "/retry\talt/x"); err != nil {
		t.Fatal(err)
	}
	if job, err := l.coord.Lookup("job-1"); err != nil || job.State != session.StateCompleted {
		t.Fatalf("job = %+v, %v, messages = %q", job, err, l.take())
	}
}

func TestHelpListsTheCommandTable(t *testing.T) {
	want := "/models · /model [CLI/model] · /effort · /default [CLI/model|-] · /route [role] · /new · /clear · /renew · /resume · /clean\n" +
		"/mode [code|plan] · /permission [ask|auto|yolo] · /skill [filter] · /jobs · /base [branch|-] · /diff · /recover · /retry [[job-id] CLI/model] · /context · /mcp · /usage · /help · /exit"
	if help != want {
		t.Fatalf("help = %q", help)
	}
	var listed, table []string
	for _, line := range strings.Split(help, "\n") {
		for _, usage := range strings.Split(line, " · ") {
			name, _ := splitCommand(usage)
			listed = append(listed, name)
		}
	}
	for _, c := range commands {
		table = append(table, c.name)
	}
	if !slices.Equal(listed, table) {
		t.Fatalf("help lists %q, table has %q", listed, table)
	}
}

func TestExitActsThroughItsEffect(t *testing.T) {
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == "/exit" })
	original := commands[i]
	t.Cleanup(func() { commands[i] = original })
	applied := 0
	commands[i].run = func(a *app, ctx context.Context, in invocation) (effect, error) {
		e, err := original.run(a, ctx, in)
		return change(e.scope, func(ctx context.Context) error {
			applied++
			_, err := e.apply(ctx)
			return err
		}), err
	}
	for name, ui := range map[string]func(*handApp){
		"interactive": func(*handApp) {},
		"plain":       func(h *handApp) { h.setUI(captureUI(&strings.Builder{})) },
	} {
		applied = 0
		h := newHandApp(t)
		ui(h)
		script(t, h.app, "/exit").converse(h.app)
		if applied != 1 || !h.quitting {
			t.Fatalf("%s: applied %d times", name, applied)
		}
	}
}

package app

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

type workModeRun struct {
	*app
	output strings.Builder
	status tui.Status
	inputs []string
	opened int
}

func workModeApp(t *testing.T, history session.History) *workModeRun {
	t.Helper()
	r := &workModeRun{}
	r.app = fakeApp(t, tempStore(t, false), history, func(_ *app, input string) (string, error) {
		r.inputs = append(r.inputs, input)
		return "reply", nil
	}, nil)
	r.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		r.opened++
		return &harnesstest.Agent{NativeID: "reopened", ModelName: model}, nil
	}
	r.setUI(tui.UI{Emit: captureUI(&r.output).Emit, Status: func(s tui.Status) { r.status = s }})
	return r
}

func (r *workModeRun) exec(t *testing.T, text string) {
	t.Helper()
	if handled, err := r.command(t.Context(), text); !handled || err != nil {
		t.Fatal(text, handled, err)
	}
}

func (r *workModeRun) say(t *testing.T, text string) {
	t.Helper()
	if err := r.chat(t.Context(), text); err != nil {
		t.Fatal(err)
	}
}

func (r *workModeRun) tab() {
	if publish := r.toggleWorkMode(); publish != nil {
		publish()
	}
}

func (r *workModeRun) expectMode(t *testing.T, want session.WorkMode) {
	t.Helper()
	if got := r.conversation.workMode(); got != want || r.status.WorkMode != string(want) {
		t.Fatalf("work mode = %q, status = %q, want %q", got, r.status.WorkMode, want)
	}
}

func (r *workModeRun) expectSameThread(t *testing.T, agent harness.Agent) {
	t.Helper()
	if r.opened != 0 || r.conversation.agent != agent || agent.(*harnesstest.Agent).Closed {
		t.Fatalf("thread changed: opened=%d", r.opened)
	}
}

func TestWorkModeDefaultsToCode(t *testing.T) {
	r := workModeApp(t, session.History{})
	r.updateStatus()
	r.expectMode(t, session.WorkModeCode)
	if got := newApp(r.store, nil, tui.UI{}).conversation.workMode(); got != session.WorkModeCode {
		t.Fatal(got)
	}
}

func TestWorkModeArgumentsSwitchWithoutReopening(t *testing.T) {
	r := workModeApp(t, session.History{ID: "saved"})
	agent := r.conversation.agent
	for _, mode := range []session.WorkMode{session.WorkModePlan, session.WorkModeCode} {
		r.output.Reset()
		r.exec(t, "/mode "+string(mode))
		r.expectMode(t, mode)
		r.expectSameThread(t, agent)
		if saved := onlySaved(t, r.store); saved.WorkMode != mode || !strings.Contains(r.output.String(), "Work mode · "+string(mode)) {
			t.Fatalf("saved = %q, output = %q", saved.WorkMode, r.output.String())
		}
	}
}

func TestWorkModeRejectsOtherArguments(t *testing.T) {
	r := workModeApp(t, session.History{})
	r.exec(t, "/mode plan")
	agent := r.conversation.agent
	for _, permission := range []string{"ask", "auto", "yolo"} {
		handled, err := r.command(t.Context(), "/mode "+permission)
		if !handled || err == nil || !strings.Contains(err.Error(), "/permission [ask|auto|yolo]") || !strings.Contains(err.Error(), "/mode [code|plan]") {
			t.Fatal(permission, handled, err)
		}
	}
	for _, args := range []string{"fast", "Plan", "code plan"} {
		if handled, err := r.command(t.Context(), "/mode "+args); !handled || err == nil || err.Error() != "usage: /mode [code|plan]" {
			t.Fatal(args, handled, err)
		}
	}
	r.expectMode(t, session.WorkModePlan)
	r.expectSameThread(t, agent)
}

func TestWorkModePicker(t *testing.T) {
	for _, test := range []struct {
		name, answer string
		want         session.WorkMode
		output       string
	}{
		{"select code", "code", session.WorkModeCode, "Work mode · code"},
		{"select plan", "plan", session.WorkModePlan, "Work mode · plan"},
		{"cancel", "", session.WorkModePlan, ""},
		{"invalid plain choice", "\x009", session.WorkModePlan, "Invalid work mode choice."},
		{"permission name is not a choice", "yolo", session.WorkModePlan, "Invalid work mode choice."},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := workModeApp(t, session.History{WorkMode: session.WorkModePlan})
			var prompts []tui.Prompt
			r.prompter.ask = func(p tui.Prompt) string {
				prompts = append(prompts, p)
				return test.answer
			}
			agent := r.conversation.agent
			r.updateStatus()
			r.exec(t, "/mode")
			want := []tui.Prompt{{Kind: tui.Select, Text: "Work mode", Options: []tui.SelectOption{
				{Label: "Code", Value: "code"},
				{Label: "Plan", Value: "plan", Active: true},
			}}}
			if !reflect.DeepEqual(prompts, want) {
				t.Fatalf("prompts = %+v", prompts)
			}
			r.expectMode(t, test.want)
			r.expectSameThread(t, agent)
			if got := r.output.String(); test.output == "" && got != "" || !strings.Contains(got, test.output) {
				t.Fatalf("output = %q, want %q", got, test.output)
			}
		})
	}
}

func TestWorkModeToggle(t *testing.T) {
	t.Run("unstarted session is not persisted", func(t *testing.T) {
		r := workModeApp(t, session.History{})
		r.tab()
		r.expectMode(t, session.WorkModePlan)
		if saved, _, err := r.store.List(); err != nil || len(saved) != 0 {
			t.Fatal(saved, err)
		}
		r.tab()
		r.expectMode(t, session.WorkModeCode)
	})

	t.Run("started session is persisted", func(t *testing.T) {
		r := workModeApp(t, session.History{ID: "saved"})
		agent := r.conversation.agent
		r.tab()
		r.expectMode(t, session.WorkModePlan)
		r.expectSameThread(t, agent)
		if saved := onlySaved(t, r.store); saved.WorkMode != session.WorkModePlan || !strings.Contains(r.output.String(), "Work mode · plan") {
			t.Fatal(saved.WorkMode, r.output.String())
		}
	})

	t.Run("save failure is reported", func(t *testing.T) {
		r := workModeApp(t, session.History{ID: "../invalid"})
		r.tab()
		r.expectMode(t, session.WorkModePlan)
		if !strings.Contains(r.output.String(), "invalid session ID") {
			t.Fatal(r.output.String())
		}
	})

	t.Run("concurrent presses never lose a flip", func(t *testing.T) {
		r := workModeApp(t, session.History{ID: "saved"})
		var mu sync.Mutex
		r.setUI(tui.UI{Emit: captureUI(&r.output).Emit, Status: func(s tui.Status) {
			mu.Lock()
			r.status = s
			mu.Unlock()
		}})
		var presses sync.WaitGroup
		for range 25 {
			presses.Go(r.tab)
		}
		presses.Wait()
		r.expectMode(t, session.WorkModePlan)
		if saved := onlySaved(t, r.store); saved.WorkMode != session.WorkModePlan {
			t.Fatal(saved.WorkMode)
		}
	})

	t.Run("mid-turn applies to the next turn", func(t *testing.T) {
		r := workModeApp(t, session.History{})
		agent := r.conversation.agent.(*harnesstest.Agent)
		turn := agent.OnTurn
		agent.OnTurn = func(ctx context.Context, input string) (string, error) {
			if len(r.inputs) == 0 {
				done := make(chan struct{})
				go func() {
					r.tab()
					close(done)
				}()
				<-done
			}
			return turn(ctx, input)
		}
		r.say(t, "first")
		r.say(t, "second")
		r.expectSameThread(t, agent)
		want := []string{
			workModeInstructions(session.WorkModeCode) + instructions + "first",
			workModeInstructions(session.WorkModePlan) + instructions + "second",
		}
		if !slices.Equal(r.inputs, want) {
			t.Fatalf("inputs = %q", r.inputs)
		}
	})
}

func TestStartBindsWorkModeToggle(t *testing.T) {
	var out strings.Builder
	a := newApp(tempStore(t, false), nil, captureUI(&out))
	var toggle func() func()
	a.ui.BindToggleWorkMode = func(fn func() func()) { toggle = fn }
	a.discoverAll = func(context.Context) registry.Discovery {
		return registry.Discovery{Models: map[string][]string{"codex": {"m"}}}
	}
	a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "t1", ModelName: model}, nil
	}
	var toggled session.WorkMode
	a.prompter.ask = func(tui.Prompt) string {
		if toggle != nil {
			toggle()()
			toggled = a.conversation.workMode()
		}
		return "/exit"
	}
	if err := a.start(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if toggled != session.WorkModePlan {
		t.Fatalf("toggled = %q, output = %q", toggled, out.String())
	}
}

func TestWorkModeAcrossNewSessions(t *testing.T) {
	for command, want := range map[string]session.WorkMode{
		"/new":   session.WorkModeCode,
		"/clear": session.WorkModeCode,
		"/renew": session.WorkModePlan,
	} {
		t.Run(command, func(t *testing.T) {
			r := workModeApp(t, session.History{})
			r.exec(t, "/mode plan")
			r.say(t, "design the parser")
			r.exec(t, command)
			r.expectMode(t, want)
			if saved := onlySaved(t, r.store); saved.WorkMode != session.WorkModePlan {
				t.Fatalf("previous session work mode = %q", saved.WorkMode)
			}
		})
	}
}

func TestResumeRestoresWorkMode(t *testing.T) {
	for _, test := range []struct {
		name  string
		saved session.WorkMode
		want  session.WorkMode
	}{
		{"plan", session.WorkModePlan, session.WorkModePlan},
		{"legacy", "", session.WorkModeCode},
		{"unknown", "review", session.WorkModeCode},
	} {
		for _, startup := range []bool{false, true} {
			name := test.name
			if startup {
				name += " at startup"
			}
			t.Run(name, func(t *testing.T) {
				r := workModeApp(t, session.History{})
				saved := session.History{Harness: "fake", Model: "m", NativeID: "old", WorkMode: test.saved}
				if err := r.store.Save(&saved); err != nil {
					t.Fatal(err)
				}
				r.prompter.ask = func(tui.Prompt) string { return saved.ID }
				if test.want == session.WorkModeCode {
					r.conversation.setWorkMode(session.WorkModePlan)
				}
				r.updateStatus()
				if startup {
					if resumed, err := r.resumeAtStartup(t.Context()); !resumed || err != nil {
						t.Fatal(resumed, err)
					}
				} else {
					r.exec(t, "/resume")
				}
				r.expectMode(t, test.want)
			})
		}
	}
}

func TestWorkModeFramesEveryTurn(t *testing.T) {
	r := workModeApp(t, session.History{})
	agent := r.conversation.agent
	r.say(t, "explain the parser")
	r.exec(t, "/mode plan")
	r.say(t, "plan the parser")
	r.exec(t, "/mode code")
	r.say(t, "build the parser")
	r.expectSameThread(t, agent)

	code, plan := workModeInstructions(session.WorkModeCode), workModeInstructions(session.WorkModePlan)
	want := []string{
		code + instructions + "explain the parser",
		plan + instructions + "plan the parser",
		code + instructions + "build the parser",
	}
	if !slices.Equal(r.inputs, want) {
		t.Fatalf("inputs = %q", r.inputs)
	}
	for _, clause := range []string{"work mode: Plan", "Do not modify source code", "planning documents or specs as part of the planning workflow", "read-only research"} {
		if !strings.Contains(plan, clause) {
			t.Fatalf("plan framing missing %q", clause)
		}
	}
	for _, clause := range []string{"work mode: Code", "authorized to implement", "overrides any Plan mode"} {
		if !strings.Contains(code, clause) {
			t.Fatalf("code framing missing %q", clause)
		}
	}
	var requests []string
	for _, entry := range r.conversation.history.Entries {
		if entry.Role == session.RoleUser {
			requests = append(requests, entry.Text)
		}
	}
	if !slices.Equal(requests, []string{"explain the parser", "plan the parser", "build the parser"}) || !slices.Equal(r.conversation.history.Goals, requests) {
		t.Fatalf("entries = %q, goals = %q", requests, r.conversation.history.Goals)
	}
	if strings.Contains(plan, ".spec") || strings.Contains(plan, "when requested") {
		t.Fatalf("plan framing is workflow specific: %q", plan)
	}
}

func TestWorkModeToggleCannotOverwriteAResumingSession(t *testing.T) {
	r := workModeApp(t, session.History{ID: "current"})
	saved := session.History{
		Harness: "fake", Model: "m", NativeID: "old", WorkMode: session.WorkModePlan,
		Entries:   []session.Entry{{Role: session.RoleUser, Text: "build the parser"}},
		Principal: &session.Pause{Input: instructions + "build the parser"},
		Handoff:   "facts",
	}
	if err := r.store.Save(&saved); err != nil {
		t.Fatal(err)
	}
	r.prompter.ask = func(tui.Prompt) string { return saved.ID }
	queued := r.toggleWorkMode()
	var published <-chan struct{}
	emit := r.ui.Emit
	r.ui.Emit = func(e tui.Entry) {
		if published == nil && e.Role == tui.RoleUser {
			late := r.toggleWorkMode()
			if late != nil {
				t.Error("toggle accepted while the session was being restored")
			}
			published = overtake(&r.modes.transitionMu, func() {
				queued()
				if late != nil {
					late()
				}
			})
		}
		emit(e)
	}
	r.exec(t, "/resume")
	if published == nil {
		t.Fatal("history was not replayed")
	}
	<-published

	got, err := r.store.Load(saved.ID)
	if err != nil || got.Principal == nil || got.Principal.Input != saved.Principal.Input || got.Handoff != "facts" || got.WorkMode != session.WorkModePlan {
		t.Fatalf("saved = %+v, principal = %+v, err = %v", got, got.Principal, err)
	}
	if outgoing, err := r.store.Load("current"); err != nil || outgoing.WorkMode != session.WorkModePlan {
		t.Fatalf("outgoing = %+v, err = %v", outgoing, err)
	}
	r.expectMode(t, session.WorkModePlan)
	if strings.Contains(r.output.String(), "Work mode ·") {
		t.Fatal(r.output.String())
	}
}

func TestWorkModeToggleStaysWithItsChat(t *testing.T) {
	for _, command := range []string{"/new", "/resume"} {
		for _, started := range []bool{true, false} {
			name := "unstarted session " + command
			if started {
				name = "started session " + command
			}
			t.Run(name, func(t *testing.T) {
				previous := session.History{WorkMode: session.WorkModeCode}
				if started {
					previous.ID = "previous"
				}
				r := workModeApp(t, previous)
				if started {
					previous.Harness, previous.Model = "fake", "m"
					if err := r.store.Save(&previous); err != nil {
						t.Fatal(err)
					}
				}
				other := session.History{ID: "other", Harness: "fake", Model: "m", NativeID: "old", WorkMode: session.WorkModeCode}
				if command == "/resume" {
					if err := r.store.Save(&other); err != nil {
						t.Fatal(err)
					}
					r.prompter.ask = func(tui.Prompt) string { return other.ID }
				}
				queued := r.toggleWorkMode()
				open := r.principal
				r.principal = func(ctx context.Context, name, model, resume string) (harness.Agent, error) {
					if r.toggleWorkMode() != nil {
						t.Error("toggle accepted while the session was being replaced")
					}
					return open(ctx, name, model, resume)
				}
				r.exec(t, command)
				r.output.Reset()
				queued()
				r.expectMode(t, session.WorkModeCode)
				if r.output.String() != "" {
					t.Fatal(r.output.String())
				}
				saved, _, err := r.store.List()
				if err != nil {
					t.Fatal(err)
				}
				got := map[string]session.WorkMode{}
				for _, h := range saved {
					got[h.ID] = h.WorkMode
				}
				want := map[string]session.WorkMode{}
				if started {
					want[previous.ID] = session.WorkModePlan
				}
				if command == "/resume" {
					want[other.ID] = session.WorkModeCode
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("saved work modes = %v, want %v", got, want)
				}
				r.tab()
				r.expectMode(t, session.WorkModePlan)
			})
		}
	}
}

func TestSessionReplacementReportsAnUnsavedWorkMode(t *testing.T) {
	for _, command := range []string{"/new", "/resume"} {
		t.Run(command, func(t *testing.T) {
			r := workModeApp(t, session.History{ID: "../invalid"})
			other := session.History{Harness: "fake", Model: "m", NativeID: "old"}
			if err := r.store.Save(&other); err != nil {
				t.Fatal(err)
			}
			r.prompter.ask = func(tui.Prompt) string { return other.ID }
			r.toggleWorkMode()
			if handled, err := r.command(t.Context(), command); !handled || err == nil || !strings.Contains(err.Error(), "invalid session ID") {
				t.Fatal(handled, err)
			}
			if id, mode := r.conversation.id(), r.conversation.workMode(); id != "../invalid" || mode != session.WorkModePlan {
				t.Fatalf("id = %q, work mode = %q", id, mode)
			}
		})
	}
}

func TestWorkModeFlipPrecedesItsPublish(t *testing.T) {
	r := workModeApp(t, session.History{})
	publish := r.toggleWorkMode()
	r.say(t, "plan the parser")
	publish()
	if want := []string{workModeInstructions(session.WorkModePlan) + instructions + "plan the parser"}; !slices.Equal(r.inputs, want) {
		t.Fatalf("inputs = %q", r.inputs)
	}
}

func TestWorkModeToggleBeforeDispatchAppliesToTheNextTurn(t *testing.T) {
	r := workModeApp(t, session.History{WorkMode: session.WorkModePlan})
	pressed := false
	r.setUI(tui.UI{Emit: r.ui.Emit, Status: r.ui.Status, Work: func(w tui.Work) {
		if w.Cancel != nil && !pressed {
			pressed = true
			r.tab()
		}
	}})
	r.say(t, "first")
	r.say(t, "second")
	want := []string{
		workModeInstructions(session.WorkModePlan) + instructions + "first",
		workModeInstructions(session.WorkModeCode) + instructions + "second",
	}
	if !slices.Equal(r.inputs, want) {
		t.Fatalf("inputs = %q", r.inputs)
	}
}

func TestQuotaRecoveryUsesTheCurrentWorkMode(t *testing.T) {
	for _, modes := range [][2]session.WorkMode{
		{session.WorkModeCode, session.WorkModePlan},
		{session.WorkModePlan, session.WorkModeCode},
	} {
		for _, recovery := range []string{"/retry", "/model alt/x"} {
			t.Run(string(modes[0])+" to "+string(modes[1])+" "+recovery, func(t *testing.T) {
				r := workModeApp(t, session.History{WorkMode: modes[0]})
				agent := r.conversation.agent.(*harnesstest.Agent)
				answer := agent.OnTurn
				agent.OnTurn = func(context.Context, string) (string, error) { return "", harness.ErrQuota }
				r.say(t, "build the parser")
				if p := r.coord.Principal; p == nil || p.Input != instructions+"build the parser" {
					t.Fatalf("pause = %+v", p)
				}
				agent.OnTurn = answer
				r.exec(t, "/mode "+string(modes[1]))
				inputs := func() []string { return r.inputs }
				if recovery != "/retry" {
					next := &recorder{inputs: map[string][]string{}}
					r.principal = next.open
					if handled, err := r.command(t.Context(), recovery); err != nil || handled {
						t.Fatal(handled, err)
					}
					inputs = func() []string { return next.inputs["thread-1"] }
				}
				r.say(t, recovery)
				got := inputs()
				if len(got) != 1 || !strings.HasPrefix(got[0], workModeInstructions(modes[1])) || !strings.HasSuffix(got[0], instructions+"build the parser") || strings.Count(got[0], "Relay work mode:") != 1 {
					t.Fatalf("inputs = %q", got)
				}
			})
		}
	}
}

func TestQuotaRecoveryReplacesBakedWorkModeFraming(t *testing.T) {
	const bakedPlan = "Relay work mode: Plan. Explore the codebase, ask clarifying questions, and produce a concrete plan. Do not modify source code, either directly or through delegations. You may write planning artifacts, such as files under .spec/, when requested, and you may delegate read-only research.\n\n"
	for _, test := range []struct {
		name, baked, handoff string
		mode                 session.WorkMode
	}{
		{"plan to code", bakedPlan, "", session.WorkModeCode},
		{"code to plan", workModeInstructions(session.WorkModeCode), "", session.WorkModePlan},
		{"behind a handoff", bakedPlan, "facts", session.WorkModeCode},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := workModeApp(t, session.History{
				WorkMode:  test.mode,
				Principal: &session.Pause{Input: test.baked + instructions + "build the parser"},
				Handoff:   test.handoff,
			})
			r.say(t, "/retry")
			handoff := test.handoff
			if handoff != "" {
				handoff += "\n\n"
			}
			if want := []string{workModeInstructions(test.mode) + handoff + instructions + "build the parser"}; !slices.Equal(r.inputs, want) {
				t.Fatalf("inputs = %q", r.inputs)
			}
		})
	}
}

func TestQuotaRecoveryKeepsTheAdmittedWorkMode(t *testing.T) {
	for _, modes := range [][2]session.WorkMode{
		{session.WorkModeCode, session.WorkModePlan},
		{session.WorkModePlan, session.WorkModeCode},
	} {
		for _, recovery := range []string{"/retry", "/model alt/x"} {
			t.Run(string(modes[0])+" to "+string(modes[1])+" "+recovery, func(t *testing.T) {
				r := workModeApp(t, session.History{WorkMode: modes[0]})
				agent := r.conversation.agent.(*harnesstest.Agent)
				answer := agent.OnTurn
				agent.OnTurn = func(context.Context, string) (string, error) { return "", harness.ErrQuota }
				r.say(t, "build the parser")
				agent.OnTurn = answer
				inputs := func() []string { return r.inputs }
				if recovery != "/retry" {
					next := &recorder{inputs: map[string][]string{}}
					r.principal = next.open
					if handled, err := r.command(t.Context(), recovery); err != nil || handled {
						t.Fatal(handled, err)
					}
					inputs = func() []string { return next.inputs["thread-1"] }
				}
				pressed := false
				r.setUI(tui.UI{Emit: r.ui.Emit, Status: r.ui.Status, Work: func(w tui.Work) {
					if w.Cancel != nil && !pressed {
						pressed = true
						r.tab()
					}
				}})
				r.say(t, recovery)
				r.say(t, "continue")
				got := inputs()
				if len(got) != 2 || !strings.HasPrefix(got[0], workModeInstructions(modes[0])) || !strings.HasSuffix(got[0], instructions+"build the parser") || got[1] != workModeInstructions(modes[1])+instructions+"continue" {
					t.Fatalf("inputs = %q", got)
				}
			})
		}
	}
}

func TestWorkModeFramingKeepsQuotedCues(t *testing.T) {
	for name, cue := range map[string]string{
		"legacy plan": legacyPlanInstructions,
		"code":        workModeInstructions(session.WorkModeCode),
	} {
		quote := "compare " + cue + instructions + "with the new framing"
		t.Run(name+" in a fresh prompt", func(t *testing.T) {
			r := workModeApp(t, session.History{WorkMode: session.WorkModePlan})
			r.say(t, quote)
			if want := []string{workModeInstructions(session.WorkModePlan) + instructions + quote}; !slices.Equal(r.inputs, want) {
				t.Fatalf("inputs = %q", r.inputs)
			}
		})
		for pending, input := range map[string]string{
			"current": instructions + quote,
			"legacy":  legacyPlanInstructions + instructions + quote,
		} {
			t.Run(name+" behind a "+pending+" pause", func(t *testing.T) {
				r := workModeApp(t, session.History{Principal: &session.Pause{Input: input}, Handoff: cue + instructions + "facts"})
				r.say(t, "/retry")
				if want := []string{workModeInstructions(session.WorkModeCode) + cue + instructions + "facts\n\n" + instructions + quote}; !slices.Equal(r.inputs, want) {
					t.Fatalf("inputs = %q", r.inputs)
				}
			})
		}
	}
}

func TestBatchReportCarriesTheCurrentWorkMode(t *testing.T) {
	const report = "Relay delegation batch finished:"
	var r *parallelRun
	r = parallelApp(t, false, session.AccessRead, []string{"research"}, func(context.Context, harness.Options, string) (string, error) {
		r.toggleWorkMode()()
		return "done", nil
	})
	r.run(t, "plan the parser")
	if len(r.returns) != 1 || !strings.HasPrefix(r.returns[0], workModeInstructions(session.WorkModePlan)+report) {
		t.Fatalf("returns = %q", r.returns)
	}
}

func TestPendingBatchReportOnANewModelCarriesTheCurrentWorkMode(t *testing.T) {
	var inputs []string
	a := fakeApp(t, tempStore(t, false), session.History{}, func(a *app, input string) (string, error) {
		inputs = append(inputs, input)
		if len(inputs) == 1 {
			_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "research", Access: session.AccessRead})
			return "queued", err
		}
		return "", harness.ErrQuota
	}, func(string, string) (string, error) { return "done", nil })
	if err := a.chat(t.Context(), "build the parser"); err != nil {
		t.Fatal(err)
	}
	if a.coord.Principal == nil || len(a.coord.Principal.Batch) != 1 {
		t.Fatalf("pause = %+v", a.coord.Principal)
	}
	report := a.coord.Principal.Input
	next := &recorder{inputs: map[string][]string{}}
	a.principal = next.open
	for _, command := range []string{"/mode plan", "/model alt/x"} {
		if _, err := a.command(t.Context(), command); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.chat(t.Context(), "/model alt/x"); err != nil {
		t.Fatal(err)
	}
	got := next.inputs["thread-1"]
	if len(got) != 1 || !strings.HasPrefix(got[0], workModeInstructions(session.WorkModePlan)) || !strings.HasSuffix(got[0], "\n\n"+report) || strings.Count(got[0], "Relay work mode:") != 1 {
		t.Fatalf("inputs = %q", got)
	}
}

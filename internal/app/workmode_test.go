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
		r.toggleWorkMode()
		r.expectMode(t, session.WorkModePlan)
		if saved, _, err := r.store.List(); err != nil || len(saved) != 0 {
			t.Fatal(saved, err)
		}
		r.toggleWorkMode()
		r.expectMode(t, session.WorkModeCode)
	})

	t.Run("started session is persisted", func(t *testing.T) {
		r := workModeApp(t, session.History{ID: "saved"})
		agent := r.conversation.agent
		r.toggleWorkMode()
		r.expectMode(t, session.WorkModePlan)
		r.expectSameThread(t, agent)
		if saved := onlySaved(t, r.store); saved.WorkMode != session.WorkModePlan || !strings.Contains(r.output.String(), "Work mode · plan") {
			t.Fatal(saved.WorkMode, r.output.String())
		}
	})

	t.Run("save failure is reported", func(t *testing.T) {
		r := workModeApp(t, session.History{ID: "../invalid"})
		r.toggleWorkMode()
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
			presses.Go(r.toggleWorkMode)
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
					r.toggleWorkMode()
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
	var toggle func()
	a.ui.BindToggleWorkMode = func(fn func()) { toggle = fn }
	a.discoverAll = func(context.Context) registry.Discovery {
		return registry.Discovery{Models: map[string][]string{"codex": {"m"}}}
	}
	a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "t1", ModelName: model}, nil
	}
	var toggled session.WorkMode
	a.prompter.ask = func(tui.Prompt) string {
		if toggle != nil {
			toggle()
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
	for _, clause := range []string{"work mode: Plan", "Do not modify source code", ".spec/", "read-only research"} {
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
}

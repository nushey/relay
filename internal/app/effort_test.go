package app

import (
	"context"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

var effortSpecs = map[string][]harness.ModelSpec{
	"fake": {
		{ID: "m", Effort: harness.EffortSpec{Levels: []string{"low", "medium", "high"}, Default: "medium"}},
		{ID: "n"},
	},
	"alt": {{ID: "x", Aliases: []string{"ex"}, Effort: harness.EffortSpec{Levels: []string{"min", "max"}}}},
}

type effortRun struct {
	*app
	store   *session.Store
	output  strings.Builder
	status  tui.Status
	prompts []tui.Prompt
	answers []string
	opened  []string
	failing bool
	opening func()
}

func effortApp(t *testing.T, history session.History) *effortRun {
	t.Helper()
	store := tempStore(t, false)
	r := &effortRun{app: fakeApp(t, store, history, func(*app, string) (string, error) { return "ok", nil }, nil), store: store}
	r.coord.Aliases = map[string][]string{"alt": {"ex"}}
	r.coord.SetModelSpecs(modelSpecs(effortSpecs))
	r.setUI(tui.UI{Emit: captureUI(&r.output).Emit, Status: func(s tui.Status) { r.status = s }})
	r.prompter.ask = func(p tui.Prompt) string {
		r.prompts = append(r.prompts, p)
		if len(r.answers) == 0 {
			return ""
		}
		answer := r.answers[0]
		r.answers = r.answers[1:]
		return answer
	}
	r.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		if r.opening != nil {
			r.opening()
		}
		if r.failing {
			return nil, errors.New("cannot start")
		}
		r.opened = append(r.opened, name+"/"+model+" "+resume+" "+r.conversation.effort())
		return &harnesstest.Agent{NativeID: "opened", ModelName: model, OnTurn: func(context.Context, string) (string, error) { return "ok", nil }}, nil
	}
	return r
}

func (r *effortRun) agent() *harnesstest.Agent { return r.conversation.agent.(*harnesstest.Agent) }

func (r *effortRun) exec(t *testing.T, text string, answers ...string) {
	t.Helper()
	r.answers, r.prompts = answers, nil
	r.output.Reset()
	if _, err := r.command(t.Context(), text); err != nil {
		t.Fatal(err)
	}
}

func (r *effortRun) expectOptions(t *testing.T, active string, levels ...string) {
	t.Helper()
	if len(r.prompts) != 1 || r.prompts[0].Kind != tui.Select {
		t.Fatalf("prompts = %+v", r.prompts)
	}
	var want []tui.SelectOption
	for _, level := range levels {
		want = append(want, tui.SelectOption{Label: level, Value: level, Active: level == active})
	}
	if !reflect.DeepEqual(r.prompts[0].Options, want) {
		t.Fatalf("options = %+v, want %+v", r.prompts[0].Options, want)
	}
}

func TestEffortRejectsArgumentsAndUnsupportedModels(t *testing.T) {
	r := effortApp(t, session.History{Effort: "low"})
	for _, text := range []string{"/effort high", "/effort -"} {
		if handled, err := r.command(t.Context(), text); !handled || err == nil || !strings.Contains(err.Error(), "takes no arguments") {
			t.Fatal(handled, err)
		}
	}
	r.conversation.setTarget("fake", "n")
	r.exec(t, "/effort")
	if len(r.prompts) != 0 || r.conversation.effort() != "low" || !strings.Contains(r.output.String(), "Effort · not supported by fake/n") {
		t.Fatal(r.prompts, r.conversation.effort(), r.output.String())
	}
}

func TestEffortPickerMarksActiveLevelAndCancels(t *testing.T) {
	for _, test := range []struct{ name, explicit, observed, active string }{
		{"model default", "", "", "medium"},
		{"observed", "", "high", "high"},
		{"explicit", "low", "high", "low"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := effortApp(t, session.History{Effort: test.explicit})
			r.agent().EffortValue = test.observed
			r.exec(t, "/effort")
			r.expectOptions(t, test.active, "low", "medium", "high")
			if r.conversation.effort() != test.explicit || len(r.opened) != 0 || r.output.Len() != 0 {
				t.Fatal(r.conversation.effort(), r.opened, r.output.String())
			}
		})
	}
}

func TestEffortUsesObservedModelWhenNoneWasRequested(t *testing.T) {
	r := effortApp(t, session.History{})
	r.conversation.history.Model, r.conversation.history.Observed = "", "m"
	r.exec(t, "/effort")
	r.expectOptions(t, "medium", "low", "medium", "high")
}

func TestEffortAppliesLiveAndPersists(t *testing.T) {
	r := effortApp(t, session.History{ID: "saved"})
	var applied string
	r.agent().OnSetEffort = func(_ context.Context, effort string) error {
		if !r.conversation.stateMu.TryLock() {
			return errors.New("state lock held")
		}
		r.conversation.stateMu.Unlock()
		applied = effort
		return nil
	}
	r.exec(t, "/effort", "high")
	if applied != "high" || r.status.Effort != "high" || len(r.opened) != 0 || !strings.Contains(r.output.String(), "Effort · high") {
		t.Fatal(applied, r.status, r.opened, r.output.String())
	}
	if saved := onlySaved(t, r.store); saved.Effort != "high" {
		t.Fatalf("saved = %+v", saved)
	}
}

func TestEffortKeepsPreviousLevelOnRejection(t *testing.T) {
	r := effortApp(t, session.History{Effort: "low"})
	r.agent().OnSetEffort = func(context.Context, string) error { return harness.ErrEffortRejected }
	r.answers = []string{"high"}
	if _, err := r.command(t.Context(), "/effort"); !errors.Is(err, harness.ErrEffortRejected) || r.conversation.effort() != "low" || len(r.opened) != 0 {
		t.Fatal(err, r.conversation.effort(), r.opened)
	}
}

func TestEffortReopensWhenLiveChangeUnsupported(t *testing.T) {
	r := effortApp(t, session.History{})
	r.exec(t, "/effort", "high")
	if !reflect.DeepEqual(r.opened, []string{"fake/m principal "}) || r.status.Effort != "high" || !strings.Contains(r.output.String(), "Effort · high") {
		t.Fatal(r.opened, r.status, r.output.String())
	}
}

func TestEffortRestoresPreviousLevelWhenReopenFails(t *testing.T) {
	r := effortApp(t, session.History{Effort: "low"})
	old := r.agent()
	r.failing, r.answers = true, []string{"high"}
	if _, err := r.command(t.Context(), "/effort"); err == nil || !strings.Contains(err.Error(), "cannot start") {
		t.Fatal(err)
	}
	if r.conversation.effort() != "low" || r.status.Effort != "low" || r.agent() != old || old.Closed {
		t.Fatal(r.conversation.effort(), r.status, old.Closed)
	}
}

func TestModelFollowsWithEffortPicker(t *testing.T) {
	for _, test := range []struct {
		name, current, target, answer, active string
		levels                                []string
		opened                                string
	}{
		{"keeps valid effort", "high", "fake/m", "high", "high", []string{"low", "medium", "high"}, "fake/m  high"},
		{"model default", "max", "fake/m", "low", "medium", []string{"low", "medium", "high"}, "fake/m  max"},
		{"first level through alias", "high", "alt/ex", "max", "min", []string{"min", "max"}, "alt/ex  high"},
		{"no levels", "high", "fake/n", "", "", nil, "fake/n  high"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := effortApp(t, session.History{Effort: test.current})
			r.exec(t, "/model "+test.target, test.answer)
			if test.levels == nil {
				if len(r.prompts) != 0 {
					t.Fatal(r.prompts)
				}
			} else {
				r.expectOptions(t, test.active, test.levels...)
			}
			if !reflect.DeepEqual(r.opened, []string{test.opened}) || r.conversation.effort() != test.answer {
				t.Fatal(r.opened, r.conversation.effort())
			}
		})
	}
}

func TestModelCancelAndFailureKeepEffort(t *testing.T) {
	r := effortApp(t, session.History{Effort: "low", NativeID: "keep"})
	old := r.agent()
	r.exec(t, "/model alt/x")
	if len(r.opened) != 0 || r.agent() != old || r.conversation.history.Model != "m" || r.conversation.effort() != "low" {
		t.Fatal(r.opened, r.conversation.history)
	}
	r.failing, r.answers = true, []string{"max"}
	if _, err := r.command(t.Context(), "/model alt/x"); err == nil || r.conversation.effort() != "low" || r.agent() != old {
		t.Fatal(err, r.conversation.effort())
	}
}

func TestModelResumesPausedTurnWithChosenEffort(t *testing.T) {
	store := tempStore(t, false)
	a, _ := pausedPrincipal(t, store)
	a.coord.SetModelSpecs(modelSpecs(effortSpecs))
	var efforts []string
	a.principal = func(ctx context.Context, name, model, resume string) (harness.Agent, error) {
		efforts = append(efforts, a.conversation.effort())
		return (&recorder{inputs: map[string][]string{}}).open(ctx, name, model, resume)
	}
	a.prompter.ask = func(tui.Prompt) string { return "" }
	if handled, err := a.command(t.Context(), "/model alt/x"); !handled || err != nil || a.coord.Principal == nil {
		t.Fatal(handled, err)
	}
	a.prompter.ask = func(tui.Prompt) string { return "max" }
	if handled, err := a.command(t.Context(), "/model alt/x"); handled || err != nil {
		t.Fatal(handled, err)
	}
	if err := a.chat(t.Context(), "/model alt/x"); err != nil || a.coord.Principal != nil || a.conversation.effort() != "max" || len(efforts) != 1 {
		t.Fatal(err, efforts, a.conversation.effort())
	}
}

func TestDefaultFollowsWithEffortPicker(t *testing.T) {
	r := effortApp(t, session.History{})
	expectSaved := func(model, effort string) {
		t.Helper()
		gotModel, gotEffort, err := r.store.Default()
		if err != nil || gotModel != model || gotEffort != effort {
			t.Fatal(gotModel, gotEffort, err)
		}
	}
	r.exec(t, "/default fake/m", "high")
	r.expectOptions(t, "medium", "low", "medium", "high")
	expectSaved("fake/m", "high")
	if !strings.Contains(r.output.String(), "Default · fake/m (high) (used on next startup)") {
		t.Fatal(r.output.String())
	}
	r.exec(t, "/default alt/x")
	expectSaved("fake/m", "high")
	r.exec(t, "/default")
	if !strings.Contains(r.output.String(), "Default · fake/m (high)") {
		t.Fatal(r.output.String())
	}
	r.exec(t, "/default fake/n")
	if len(r.prompts) != 0 || !strings.Contains(r.output.String(), "Default · fake/n (used on next startup)") {
		t.Fatal(r.prompts, r.output.String())
	}
	expectSaved("fake/n", "")
	r.exec(t, "/default fake/m", "low")
	r.exec(t, "/default -")
	expectSaved("", "")
	if r.defaultTarget != "" || r.defaultEffort != "" || len(r.opened) != 0 || r.conversation.effort() != "" {
		t.Fatal(r.defaultTarget, r.defaultEffort, r.opened)
	}
}

func TestPlainPickerCancelSelectionAndInvalidInput(t *testing.T) {
	for _, test := range []struct{ input, want string }{{"\n", ""}, {"3\n", "high"}, {"9\n", ""}} {
		r := effortApp(t, session.History{})
		err := tui.RunPlain(t.Context(), strings.NewReader(test.input), io.Discard, func(ctx context.Context, ask func(tui.Prompt) string, _ tui.UI) error {
			r.prompter.ask = ask
			_, err := r.command(ctx, "/effort")
			return err
		})
		if err != nil || r.conversation.effort() != test.want {
			t.Fatal(test.input, err, r.conversation.effort())
		}
	}
}

func TestStartupRestoresSupportedEffort(t *testing.T) {
	for _, test := range []struct {
		name, saved, requested string
		history                session.History
		want                   string
		warns                  bool
	}{
		{name: "saved default", saved: "high", want: "high"},
		{name: "unsupported default", saved: "max", warns: true},
		{name: "explicit target", saved: "high", requested: "fake/m"},
		{name: "resumed", saved: "high", history: session.History{ID: "s", Harness: "fake", Model: "m", Effort: "low"}, want: "low"},
		{name: "resumed unsupported", history: session.History{ID: "s", Harness: "fake", Model: "m", Effort: "max"}, warns: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := effortApp(t, session.History{})
			if err := r.store.SaveDefault("fake/m", test.saved); err != nil {
				t.Fatal(err)
			}
			r.conversation.load(test.history)
			r.resolveStartupTarget(test.requested)
			if r.conversation.effort() != test.want || strings.Contains(r.output.String(), "Warning: effort") != test.warns {
				t.Fatal(r.conversation.effort(), r.output.String())
			}
		})
	}
}

func TestDiscoveryIndexesModelSpecs(t *testing.T) {
	r := effortApp(t, session.History{})
	r.discoverAll = func(context.Context) registry.Discovery {
		return registry.Discovery{Models: map[string][]string{"alt": {"x"}}, Aliases: map[string][]string{"alt": {"ex"}}, Specs: effortSpecs}
	}
	if found, err := r.discover(t.Context()); !found || err != nil {
		t.Fatal(found, err)
	}
	if got := r.coord.Efforts("alt", "ex").Levels; !reflect.DeepEqual(got, []string{"min", "max"}) {
		t.Fatal(got)
	}
}

func TestResumeRestoresSupportedEffort(t *testing.T) {
	for _, test := range []struct{ saved, want string }{{"low", "low"}, {"max", ""}} {
		r := effortApp(t, session.History{})
		saved := session.History{ID: "other", Harness: "fake", Model: "m", Effort: test.saved, NativeID: "native"}
		if err := r.store.Save(&saved); err != nil {
			t.Fatal(err)
		}
		r.exec(t, "/resume", "other")
		if !reflect.DeepEqual(r.opened, []string{"fake/m native " + test.want}) || strings.Contains(r.output.String(), "Warning: effort") != (test.want == "") {
			t.Fatal(r.opened, r.output.String())
		}
	}
}

func TestNewSessionsKeepEffort(t *testing.T) {
	for _, command := range []string{"/new", "/clear", "/renew"} {
		r := effortApp(t, session.History{Effort: "high", Entries: []session.Entry{{Role: session.RoleUser, Text: "go"}}})
		r.exec(t, command)
		if !reflect.DeepEqual(r.opened, []string{"fake/m  high"}) || r.conversation.effort() != "high" {
			t.Fatal(command, r.opened, r.output.String())
		}
	}
}

func TestWorkerReceivesJobEffort(t *testing.T) {
	r := parallelApp(t, false, session.AccessRead, nil, nil)
	r.coord.SetModelSpecs(modelSpecs(effortSpecs))
	queued := false
	var views []tui.JobView
	var efforts []string
	r.conversation.agent = &harnesstest.Agent{NativeID: "principal", OnTurn: func(context.Context, string) (string, error) {
		if queued {
			return "reported", nil
		}
		queued = true
		_, err := r.coord.Delegate(session.Request{Harness: "fake", Model: "m", Effort: "high", Task: "review", Access: session.AccessRead})
		return "queued", err
	}}
	r.ui.Jobs = func(list []tui.JobView) { views = append(views, list...) }
	r.activity.ui = r.ui
	r.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
		efforts = append(efforts, options.Effort)
		return &harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(context.Context, string) (string, error) { return "done", nil }}, nil
	}
	r.run(t, "go")
	if !reflect.DeepEqual(efforts, []string{"high"}) || len(views) == 0 || views[0].Effort != "high" || !strings.Contains(r.log(), "fake/m (high) · completed") {
		t.Fatal(efforts, views, r.log())
	}
}

func TestRetryNoticesDroppedEffort(t *testing.T) {
	for _, test := range []struct {
		target, want string
		notices      int
	}{{"fake/m", "high", 0}, {"alt/x", "", 1}} {
		r := effortApp(t, session.History{
			PausedJobs: []session.Pause{{Job: "j1"}},
			Jobs:       []session.Job{{ID: "j1", Harness: "fake", Model: "m", Effort: "high", State: session.StatePaused, Access: session.AccessRead}},
		})
		var efforts []string
		r.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
			efforts = append(efforts, options.Effort)
			return &harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(context.Context, string) (string, error) { return "done", nil }}, nil
		}
		if err := r.chat(t.Context(), "/retry "+test.target); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(efforts, []string{test.want}) || strings.Count(r.output.String(), "delegation j1 uses the default effort") != test.notices {
			t.Fatal(efforts, r.output.String())
		}
	}
}

func TestRetryCurrentTargetsNoticeDroppedEffortPerJob(t *testing.T) {
	r := effortApp(t, session.History{
		PausedJobs: []session.Pause{{Job: "j1"}, {Job: "j2"}},
		Jobs: []session.Job{
			{ID: "j1", Harness: "fake", Model: "n", Effort: "high", State: session.StatePaused, Access: session.AccessRead},
			{ID: "j2", Harness: "alt", Model: "x", Effort: "max", State: session.StatePaused, Access: session.AccessRead},
		},
	})
	r.subagent = func(_ context.Context, _ harness.Options, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(context.Context, string) (string, error) { return "done", nil }}, nil
	}
	if err := r.retryJobs(t.Context(), "", ""); err != nil {
		t.Fatal(err)
	}
	output := r.output.String()
	if !strings.Contains(output, `Effort "high" is not supported by fake/n; delegation j1 uses the default effort.`) || strings.Contains(output, "delegation j2 uses the default effort") {
		t.Fatal(output)
	}
}

func TestModelKeepsOldStatusWhileOpening(t *testing.T) {
	for _, failing := range []bool{false, true} {
		r := effortApp(t, session.History{Effort: "low"})
		var during []tui.Status
		r.opening = func() {
			r.updateStatus()
			during = append(during, r.status)
		}
		r.failing, r.answers = failing, []string{"max"}
		if _, err := r.command(t.Context(), "/model alt/x"); (err != nil) != failing {
			t.Fatal(err)
		}
		if len(during) != 1 || during[0].Target != "fake/m" || during[0].Effort != "low" {
			t.Fatal(during)
		}
		r.updateStatus()
		target, effort := "alt/x", "max"
		if failing {
			target, effort = "fake/m", "low"
		}
		if r.status.Target != target || r.status.Effort != effort {
			t.Fatal(r.status)
		}
	}
}

func TestTurnRejectionSyncsRevertedEffort(t *testing.T) {
	r := effortApp(t, session.History{ID: "saved", Effort: "low"})
	agent := r.agent()
	agent.OnSetEffort = func(context.Context, string) error { return nil }
	r.exec(t, "/effort", "high")
	agent.OnTurn = func(context.Context, string) (string, error) {
		agent.EffortValue = "low"
		return "", harness.ErrEffortRejected
	}
	if err := r.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if saved := onlySaved(t, r.store); saved.Effort != "low" || r.status.Effort != "low" {
		t.Fatal(saved.Effort, r.status.Effort)
	}
}

func TestRejectedRetryEmitsNoDroppedEffortNotice(t *testing.T) {
	r := effortApp(t, session.History{
		PausedJobs: []session.Pause{{Job: "j1"}, {Job: "j2"}},
		Jobs: []session.Job{
			{ID: "j1", Harness: "fake", Model: "m", Effort: "high", State: session.StatePaused, Access: session.AccessRead},
			{ID: "j2", Harness: "fake", Model: "m", State: session.StateCompleted, Access: session.AccessRead},
		},
	})
	if err := r.chat(t.Context(), "/retry alt/x"); err != nil {
		t.Fatal(err)
	}
	noticed := slices.ContainsFunc(r.conversation.snapshot().Entries, func(e session.Entry) bool {
		return strings.Contains(e.Text, "uses the default effort")
	})
	if noticed || strings.Contains(r.output.String(), "uses the default effort") || !strings.Contains(r.output.String(), "no paused delegation") {
		t.Fatal(r.output.String())
	}
}

package app

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestDefaultCommandSaveAndClearWithoutSwitching(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{NativeID: "keep-thread"}, nil, nil)
	origAgent := a.conversation.agent
	var output strings.Builder
	var statuses []tui.Status
	a.setUI(tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(s tui.Status) { statuses = append(statuses, s) },
	})

	if handled, err := a.command(t.Context(), "/default"); !handled || err != nil {
		t.Fatalf("/default = %v, %v", handled, err)
	}
	if !strings.Contains(output.String(), "No default model configured.") {
		t.Fatalf("unexpected empty /default output: %q", output.String())
	}

	for _, bad := range []string{"/default review x", "/default role:review fake/m", "/default * fake/m", "/default missing/model"} {
		if handled, err := a.command(t.Context(), bad); !handled || err == nil {
			t.Fatalf("%q should be rejected, got handled=%v err=%v", bad, handled, err)
		}
	}

	output.Reset()
	if handled, err := a.command(t.Context(), "/default x"); !handled || err != nil {
		t.Fatalf("/default x failed: %v %v", handled, err)
	}
	if saved, _, err := store.Default(); err != nil || saved != "alt/x" {
		t.Fatalf("saved default = %q, err=%v", saved, err)
	}
	if a.defaultTarget != "alt/x" || statuses[len(statuses)-1].DefaultTarget != "alt/x" {
		t.Fatalf("status defaultTarget = %q / %+v", a.defaultTarget, statuses)
	}
	if a.conversation.history.Harness != "fake" || a.conversation.history.Model != "m" || a.conversation.history.NativeID != "keep-thread" || a.conversation.agent != origAgent || !origAgent.Alive() {
		t.Fatalf("/default must not switch active conversation: agent=%p history=%+v", a.conversation.agent, a.conversation.history)
	}

	output.Reset()
	if handled, err := a.command(t.Context(), "/default"); !handled || err != nil {
		t.Fatalf("/default = %v, %v", handled, err)
	}
	if !strings.Contains(output.String(), "Default · alt/x") {
		t.Fatalf("unexpected set /default output: %q", output.String())
	}

	output.Reset()
	if handled, err := a.command(t.Context(), "/default -"); !handled || err != nil {
		t.Fatalf("clear default failed: %v %v", handled, err)
	}
	if saved, _, err := store.Default(); err != nil || saved != "" {
		t.Fatalf("default not cleared: %q err=%v", saved, err)
	}
	if a.defaultTarget != "" || statuses[len(statuses)-1].DefaultTarget != "" {
		t.Fatalf("status defaultTarget not cleared: %q / %+v", a.defaultTarget, statuses)
	}
	if !strings.Contains(output.String(), "Default model cleared.") {
		t.Fatalf("unexpected clear output: %q", output.String())
	}

	for _, removed := range []string{"/resources", "/prefer * fake/m", "/once fake/m", "/recover abc", "/agent fake/m"} {
		if handled, err := a.command(t.Context(), removed); !handled || err == nil || !strings.Contains(err.Error(), "unknown command") {
			t.Fatalf("removed command %q = %v, %v", removed, handled, err)
		}
	}
}

func TestTargetCommandsExplainUnavailableCLI(t *testing.T) {
	store := tempStore(t, false)
	if err := store.SaveDefault("alt/x", ""); err != nil {
		t.Fatal(err)
	}
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.setDefault("alt/x", "")
	a.unavailable = map[string]registry.Unavailable{"claude": signedOutCLI}
	active := a.conversation.agent
	for _, command := range []string{"/default", "/model"} {
		for target, want := range map[string]string{
			"claude/sonnet": "target unavailable: claude/sonnet · sign-in required · run claude auth login",
			"fake/missing":  "target unavailable: fake/missing",
		} {
			if handled, err := a.command(t.Context(), command+" "+target); !handled || err == nil || err.Error() != want {
				t.Errorf("%s %s = %v, %v, want %q", command, target, handled, err, want)
			}
		}
	}
	if saved, _, err := store.Default(); err != nil || saved != "alt/x" || a.defaultTarget != "alt/x" {
		t.Fatalf("saved default = %q, in memory = %q, err = %v", saved, a.defaultTarget, err)
	}
	if a.conversation.agent != active {
		t.Fatal("rejected target replaced the active orchestrator")
	}
}

func TestModelSwitchDeliversHandoffOnce(t *testing.T) {
	for _, target := range []string{"fake/n", "x"} {
		t.Run(target, func(t *testing.T) {
			store := tempStore(t, false)
			a, old := pausedPrincipal(t, store)
			r := &recorder{inputs: map[string][]string{}}
			a.principal = r.open
			var output strings.Builder
			a.setUI(captureUI(&output))
			if handled, err := a.command(t.Context(), "/model "+target); err != nil || handled {
				t.Fatal(handled, err)
			}
			handoff := a.coord.Handoff
			if strings.Contains(handoff, "build the parser") || !strings.Contains(handoff, "previous orchestrator turn paused on quota") {
				t.Fatal(handoff)
			}
			if err := a.chat(t.Context(), "/model "+target); err != nil {
				t.Fatal(err)
			}
			if err := a.chat(t.Context(), "next"); err != nil {
				t.Fatal(err)
			}
			got := r.inputs["thread-1"]
			pending := a.framedInput("build the parser")
			if len(*old) != 1 || len(got) != 2 || got[0] != handoff+"\n\n"+pending || strings.Count(got[0], "build the parser") != 1 || strings.Contains(got[1], "Relay handoff") {
				t.Fatal(*old, got)
			}
			name, model, err := a.coord.Target(target)
			if err != nil {
				t.Fatal(err)
			}
			if a.coord.Principal != nil || a.coord.Handoff != "" || a.conversation.history.Model != model || a.conversation.history.Observed != "observed-"+name || a.conversation.history.NativeID != "thread-1" {
				t.Fatal(a.coord.Principal, a.conversation.history)
			}
			if count(a.conversation.history.Entries, "build the parser") != 1 {
				t.Fatal(a.conversation.history.Entries)
			}
			for _, want := range []string{"Orchestrator · " + name + " · requested " + model + " · unverified model", "Orchestrator · " + name + " · observed observed-" + name} {
				if !strings.Contains(output.String(), want) {
					t.Fatalf("missing %q:\n%s", want, output.String())
				}
			}
		})
	}
}

func TestModelOpenFailureKeepsPause(t *testing.T) {
	store := tempStore(t, false)
	a, old := pausedPrincipal(t, store)
	a.principal = (&recorder{fail: true}).open
	if _, err := a.command(t.Context(), "/model alt/x"); err == nil {
		t.Fatal("open failure not reported")
	}
	if a.coord.Principal == nil || a.coord.Handoff != "" || a.conversation.agent.ID() != "principal" || len(*old) != 1 {
		t.Fatal(a.coord.Principal, a.coord.Handoff, a.conversation.agent.ID())
	}
	if err := a.chat(t.Context(), "/retry"); err != nil || len(*old) != 2 || (*old)[1] != (*old)[0] {
		t.Fatal(err, *old)
	}
	if strings.Count((*old)[1], "build the parser") != 1 || count(a.conversation.history.Entries, "build the parser") != 1 {
		t.Fatal(*old, a.conversation.history.Entries)
	}
}

func TestModelSwitchKeepsRequestBehindBatchReport(t *testing.T) {
	const report = "Relay delegation batch finished:\n- j1 · fake/m · write · completed"
	history := session.History{
		Goals:     []string{"build the parser"},
		Entries:   []session.Entry{{Role: session.RoleUser, Text: "build the parser"}, {Role: session.RoleOrchestrator, Text: "queued"}},
		Principal: &session.Pause{Input: report, Job: "j1", Batch: []string{"j1"}, DelegationAllowed: true},
	}
	a := fakeApp(t, tempStore(t, false), history, nil, nil)
	r := &recorder{inputs: map[string][]string{}}
	a.principal = r.open
	if handled, err := a.command(t.Context(), "/model alt/x"); err != nil || handled {
		t.Fatal(handled, err)
	}
	if err := a.chat(t.Context(), "/model alt/x"); err != nil {
		t.Fatal(err)
	}
	got := r.inputs["thread-1"]
	if len(got) != 1 || !strings.Contains(got[0], "- User: build the parser\n  Orchestrator: queued") || !strings.HasSuffix(got[0], "\n\n"+report) || strings.Count(got[0], report) != 1 {
		t.Fatal(got)
	}
}

func TestModelSwitchUsesCurrentJobs(t *testing.T) {
	history := session.History{
		Goals: []string{"build the parser"},
		Jobs:  []session.Job{{ID: "j1", Harness: "fake", Model: "m", State: session.StatePaused}},
	}
	a := fakeApp(t, tempStore(t, false), history, nil, nil)
	a.coord.Amend(session.Job{ID: "j1", Harness: "alt", Model: "x", State: session.StateCompleted})
	a.principal = (&recorder{inputs: map[string][]string{}}).open
	if _, err := a.command(t.Context(), "/model alt/x"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.coord.Handoff, "- j1 · alt/x · completed") {
		t.Fatal(a.coord.Handoff)
	}
}

func TestModelsAndNoArgModelCommands(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var output strings.Builder
	var published []string
	a.setUI(tui.UI{
		Emit: captureUI(&output).Emit,
		Models: func(list []string) {
			published = list
		},
	})
	if handled, err := a.command(t.Context(), "/models"); !handled || err != nil {
		t.Fatalf("/models = %v, %v", handled, err)
	}
	wantModels := []string{"alt/x", "fake/m", "fake/n"}
	if !reflect.DeepEqual(published, wantModels) || strings.TrimSpace(output.String()) != strings.Join(wantModels, "\n") {
		t.Fatalf("published = %v, output = %q", published, output.String())
	}

	output.Reset()
	a.unavailable = map[string]registry.Unavailable{"agy": missingCLI, "claude": signedOutCLI, "codex": brokenCLI}
	if handled, err := a.command(t.Context(), "/models"); !handled || err != nil {
		t.Fatalf("/models with unavailable CLIs = %v, %v", handled, err)
	}
	wantOutput := strings.Join(wantModels, "\n") + `

Unavailable at startup:
agy · not installed
claude · sign-in required · run claude auth login
codex · probe failed stderr: boom`
	if !reflect.DeepEqual(published, wantModels) || strings.TrimSpace(output.String()) != wantOutput {
		t.Fatalf("published = %v, output = %q, want %q", published, output.String(), wantOutput)
	}

	output.Reset()
	a.conversation.history.Observed = "obs-m"
	if handled, err := a.command(t.Context(), "/model"); !handled || err != nil {
		t.Fatalf("/model = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "Orchestrator · fake/obs-m" {
		t.Fatalf("no-arg /model with observed = %q", output.String())
	}

	output.Reset()
	a.conversation.history.Model, a.conversation.history.Observed = "", ""
	if handled, err := a.command(t.Context(), "/model"); !handled || err != nil {
		t.Fatalf("/model empty = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "Orchestrator · fake" {
		t.Fatalf("no-arg /model without model = %q", output.String())
	}
}

func TestCancelledSwitchDropsTheResolvedNotice(t *testing.T) {
	a, _ := pausedPrincipal(t, tempStore(t, false))
	var inputs []string
	var work tui.Work
	a.setUI(tui.UI{Work: func(w tui.Work) { work = w }})
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "next", ModelName: "n", OnTurn: func(_ context.Context, input string) (string, error) {
			inputs = append(inputs, input)
			if len(inputs) > 1 {
				return "ok", nil
			}
			work.Cancel()
			return "", context.Canceled
		}}, nil
	}
	if handled, err := a.command(t.Context(), "/model fake/n"); handled || err != nil {
		t.Fatal(handled, err)
	}
	if err := a.chat(t.Context(), "/model fake/n"); err != nil {
		t.Fatal(err)
	}
	saved := onlySaved(t, a.store)
	if saved.Principal != nil || !strings.Contains(saved.Handoff, "build the parser") || strings.Contains(saved.Handoff, "Pending:") {
		t.Fatalf("%q %+v", saved.Handoff, saved.Principal)
	}
	if err := a.chat(t.Context(), "something else"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(inputs[1], "build the parser") || strings.Contains(inputs[1], "Pending:") || onlySaved(t, a.store).Handoff != "" {
		t.Fatalf("%q", inputs[1])
	}
}

func TestModelSwitchDeliversEveryAttemptsActivityUntilRecovery(t *testing.T) {
	calls := 0
	var old []string
	a := fakeApp(t, tempStore(t, false), session.History{}, func(a *app, input string) (string, error) {
		old = append(old, input)
		calls++
		toolCall(orchestratorHost{a}, harness.ActionEdit, fmt.Sprintf("evidence/attempt_%d.go", calls), false)
		return "", harness.ErrQuota
	}, nil)
	for _, input := range []string{"build the parser", "/retry"} {
		if err := a.chat(t.Context(), input); err != nil {
			t.Fatal(err)
		}
	}
	if len(old) != 2 || old[1] != old[0] {
		t.Fatalf("same-thread retry changed the input: %q", old)
	}
	r := &recorder{inputs: map[string][]string{}}
	a.principal = r.open
	if handled, err := a.command(t.Context(), "/model alt/x"); err != nil || handled {
		t.Fatal(handled, err)
	}
	for _, input := range []string{"/model alt/x", "something unrelated"} {
		if err := a.chat(t.Context(), input); err != nil {
			t.Fatal(err)
		}
	}
	got := r.inputs["thread-1"]
	if len(got) != 2 {
		t.Fatalf("inputs = %q", got)
	}
	for _, want := range []string{"evidence/attempt_1.go", "evidence/attempt_2.go"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("switched input missing activity path %q:\n%s", want, got[0])
		}
	}
	if strings.Count(got[0], "build the parser") != 1 || strings.Contains(got[0], "secret-") {
		t.Errorf("switched input = %q", got[0])
	}
	if strings.Contains(got[1], "evidence/") {
		t.Errorf("resolved activity in an unrelated input:\n%s", got[1])
	}
}

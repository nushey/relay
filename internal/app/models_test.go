package app

import (
	"reflect"
	"strings"
	"testing"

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
	if saved, err := store.DefaultModel(); err != nil || saved != "alt/x" {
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
	if saved, err := store.DefaultModel(); err != nil || saved != "" {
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
			if !strings.Contains(handoff, "build the parser") || !strings.Contains(handoff, "previous orchestrator turn paused on quota") {
				t.Fatal(handoff)
			}
			if err := a.chat(t.Context(), "/model "+target); err != nil {
				t.Fatal(err)
			}
			if err := a.chat(t.Context(), "next"); err != nil {
				t.Fatal(err)
			}
			got := r.inputs["thread-1"]
			pending := instructions + "build the parser"
			if len(*old) != 1 || len(got) != 2 || got[0] != handoff+"\n\n"+pending || strings.Contains(got[1], "Relay handoff") {
				t.Fatal(*old, got)
			}
			name, model, err := a.coord.Target(target)
			if err != nil {
				t.Fatal(err)
			}
			if a.coord.Principal != nil || a.coord.Handoff != "" || a.conversation.history.Model != model || a.conversation.history.Observed != "observed-"+name || a.conversation.history.NativeID != "thread-1" {
				t.Fatal(a.coord.Principal, a.conversation.history)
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

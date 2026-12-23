package app

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func blockedTurn(started func()) func(context.Context, string) (string, error) {
	return func(ctx context.Context, _ string) (string, error) {
		started()
		<-ctx.Done()
		return "", ctx.Err()
	}
}

func TestPrincipalPauseSurvivesRestartAndRetriesSameThread(t *testing.T) {
	store := tempStore(t, false)
	runs := 0
	var inputs []string
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		inputs = append(inputs, input)
		if len(inputs) == 1 {
			_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "step"})
			return "", err
		}
		return "", harness.ErrQuota
	}, func(resume, task string) (string, error) {
		runs++
		return "step done", nil
	})
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	id := a.conversation.history.Jobs[0].ID
	if runs != 1 || a.conversation.history.Principal == nil || a.conversation.history.Principal.Job != id {
		t.Fatal(runs, a.conversation.history.Principal)
	}
	if err := a.chat(t.Context(), "hello"); err != nil || len(inputs) != 2 {
		t.Fatal("paused orchestrator received a message", err, inputs)
	}
	if err := a.chat(t.Context(), "/retry fake/n"); err != nil || len(inputs) != 2 || runs != 1 {
		t.Fatal("delegation retry ran for a paused orchestrator", err, inputs, runs)
	}
	entries, _, err := store.List()
	if err != nil || len(entries) != 1 || entries[0].Principal == nil || entries[0].Principal.Job != id {
		t.Fatal(entries, err)
	}
	var resumed []string
	b := fakeApp(t, store, entries[0], func(b *app, input string) (string, error) {
		resumed = append(resumed, input)
		return "reported", nil
	}, func(resume, task string) (string, error) {
		runs++
		return "", nil
	})
	if err := b.chat(t.Context(), "/retry"); err != nil {
		t.Fatal(err)
	}
	if runs != 1 || len(resumed) != 1 || resumed[0] != inputs[1] || !strings.Contains(resumed[0], id) || b.coord.Principal != nil || b.conversation.history.Principal != nil {
		t.Fatal(runs, resumed, b.coord.Principal)
	}
	if b.conversation.history.NativeID != "principal" || count(b.conversation.history.Entries, "reported") != 1 {
		t.Fatal(b.conversation.history.NativeID, b.conversation.history.Entries)
	}
}

func TestCancelledTurnReturnsToChat(t *testing.T) {
	store := tempStore(t, true)
	delegate := false
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		if delegate {
			_, err := a.coord.Delegate(session.Request{Task: "step", Model: "m"})
			return "queued", err
		}
		return "continued", nil
	}, nil)
	var work tui.Work
	var agents []string
	a.setUI(tui.UI{Work: func(w tui.Work) { work, agents = w, append(agents, w.Agent) }})
	agent := a.conversation.agent.(*harnesstest.Agent)
	turn := agent.OnTurn
	agent.OnTurn = blockedTurn(func() { work.Cancel() })
	if err := a.chat(t.Context(), "first"); err != nil || count(a.conversation.history.Entries, turnCancelled) != 1 {
		t.Fatal(err, a.conversation.history.Entries)
	}
	agent.OnTurn = turn
	if err := a.chat(t.Context(), "second"); err != nil || count(a.conversation.history.Entries, "continued") != 1 {
		t.Fatal(err, a.conversation.history.Entries)
	}

	delegate = true
	a.subagent = func(_ context.Context, _ harness.Options, _, _, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "worker", OnTurn: blockedTurn(func() { work.Cancel() })}, nil
	}
	if err := a.chat(t.Context(), "delegate"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Orchestrator · fake/m", "Subagent · fake/m", ""}; !reflect.DeepEqual(slices.Compact(agents)[4:], want) {
		t.Fatalf("work shown for %q", agents)
	}
	job := a.conversation.history.Jobs[0]
	if job.State != session.StateCancelled || job.Native != "worker" || a.conversation.history.Diffs[job.ID] != "No changes." || count(a.conversation.history.Entries, "queued") != 1 || count(a.conversation.history.Entries, turnCancelled) != 2 {
		t.Fatal(a.conversation.history.Jobs, a.conversation.history.Diffs, a.conversation.history.Entries)
	}
	entries, _, err := store.List()
	if err != nil || entries[0].Jobs[0].State != session.StateCancelled {
		t.Fatal(entries, err)
	}

	a.subagent = func(ctx context.Context, _ harness.Options, _, _, _ string) (harness.Agent, error) {
		work.Cancel()
		<-ctx.Done()
		return (*harnesstest.Agent)(nil), ctx.Err()
	}
	if err := a.chat(t.Context(), "cancel while opening"); err != nil || a.conversation.history.Jobs[1].State != session.StateCancelled {
		t.Fatal(err, a.conversation.history.Jobs)
	}
}

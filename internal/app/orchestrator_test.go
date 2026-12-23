package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
)

func countEntry(entries []session.Entry, role session.Role, text string) int {
	n := 0
	for _, entry := range entries {
		if entry.Role == role && entry.Text == text {
			n++
		}
	}
	return n
}

func TestTurnErrorReturnsToChatAndReopensNativeThread(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		a.conversation.agent.(*harnesstest.Agent).Closed = true
		return "", errors.New("connection reset")
	}, nil)
	var output strings.Builder
	a.setUI(captureUI(&output))
	var resumed []string
	fail := true
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		resumed = append(resumed, resume)
		if fail {
			return nil, harness.ErrSessionNotFound
		}
		return &harnesstest.Agent{NativeID: resume, ModelName: "m", OnTurn: func(context.Context, string) (string, error) { return "recovered", nil }}, nil
	}
	if err := a.chat(t.Context(), "first"); err != nil {
		t.Fatal(err)
	}
	entries, _, err := store.List()
	if err != nil || len(entries) != 1 || countEntry(entries[0].Entries, session.RoleUser, "first") != 1 || !strings.Contains(output.String(), "connection reset") {
		t.Fatal(entries, err, output.String())
	}
	if err := a.chat(t.Context(), "second"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Use /model") {
		t.Fatal(output.String())
	}
	fail = false
	if err := a.chat(t.Context(), "third"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resumed, []string{"principal", "principal"}) || count(a.conversation.history.Entries, "recovered") != 1 || a.conversation.history.NativeID != "principal" {
		t.Fatal(resumed, a.conversation.history.Entries)
	}
}

func TestDeadThreadWithoutTurnsIsReplaced(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	r := &recorder{inputs: map[string][]string{}}
	var resumed []string
	a.principal = func(ctx context.Context, name, model, resume string) (harness.Agent, error) {
		resumed = append(resumed, resume)
		return r.open(ctx, name, model, resume)
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	r.agents[0].Closed = true
	if err := a.chat(t.Context(), "hello"); err != nil {
		t.Fatal(err)
	}
	r.agents[1].Closed = true
	if err := a.chat(t.Context(), "again"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resumed, []string{"", "", "thread-2"}) || len(r.inputs["thread-2"]) != 1 {
		t.Fatal(resumed, r.inputs)
	}
}

func TestPrincipalModelEvidence(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	r := &recorder{inputs: map[string][]string{}}
	a.principal = r.open
	var output strings.Builder
	a.setUI(captureUI(&output))
	if err := a.open(t.Context(), "alt", "", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Orchestrator · alt · default · unverified model") || a.conversation.history.Observed != "" || a.conversation.history.Model != "" {
		t.Fatal(output.String(), a.conversation.history)
	}
	r.model = "reported-x"
	if err := a.open(t.Context(), "alt", "x", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Orchestrator · alt · requested x · observed reported-x") || a.conversation.history.Observed != "reported-x" || a.conversation.history.Model != "x" {
		t.Fatal(output.String(), a.conversation.history)
	}
}

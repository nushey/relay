package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
)

type identifyingAgent struct {
	*harnesstest.Agent
	onID func()
}

func (a identifyingAgent) ID() string {
	a.onID()
	return a.NativeID
}

func TestSaveOverlappingReopenKeepsCLIAndNativeID(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "alt-thread", ModelName: "x"}, nil
	}
	reopened := make(chan error, 1)
	a.conversation.agent = identifyingAgent{&harnesstest.Agent{NativeID: "fake-thread", ModelName: "m"}, func() {
		done := make(chan struct{})
		go func() {
			reopened <- a.open(t.Context(), "alt", "x", "")
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(100 * time.Millisecond):
		}
	}}
	if err := a.save(); err != nil {
		t.Fatal(err)
	}
	if err := <-reopened; err != nil {
		t.Fatal(err)
	}
	native := map[string]string{"fake": "fake-thread", "alt": "alt-thread"}
	saved, _, err := store.List()
	if err != nil || len(saved) != 1 || saved[0].NativeID != native[saved[0].Harness] {
		t.Fatalf("saved = %+v, err = %v", saved, err)
	}
	if a.conversation.history.Harness != "alt" || a.conversation.history.NativeID != "alt-thread" {
		t.Fatalf("history = %+v", a.conversation.history)
	}
}

func TestLiveModeIgnoresReplacedAgent(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.options.Mode = harness.ModeAsk
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "second", ModelName: "m"}, nil
	}
	a.conversation.agent = &harnesstest.Agent{NativeID: "first", ModelName: "m", OnSetMode: func(context.Context, harness.Mode) error {
		return a.open(t.Context(), "fake", "m", "")
	}}
	a.conversation.agentMode = harness.ModeAsk
	a.inTurn, a.turn = true, t.Context()
	a.cycleMode(t.Context())
	if a.conversation.agentMode != harness.ModeAsk || a.options.Mode != harness.ModeAsk || a.pendingMode != harness.ModeAuto {
		t.Fatalf("agent=%s mode=%s pending=%s", a.conversation.agentMode, a.options.Mode, a.pendingMode)
	}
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

package app

import (
	"context"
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
	a.modes.current = harness.ModeAsk
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "second", ModelName: "m"}, nil
	}
	a.conversation.agent = &harnesstest.Agent{NativeID: "first", ModelName: "m", OnSetMode: func(context.Context, harness.Mode) error {
		return a.open(t.Context(), "fake", "m", "")
	}}
	a.conversation.agentMode = harness.ModeAsk
	a.modes.turn = t.Context()
	a.modes.cycle(t.Context())
	if a.conversation.agentMode != harness.ModeAsk || a.modes.current != harness.ModeAsk || a.modes.pending != harness.ModeAuto {
		t.Fatalf("agent=%s mode=%s pending=%s", a.conversation.agentMode, a.modes.current, a.modes.pending)
	}
}

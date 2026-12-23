package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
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
		if a.conversation.stateMu.TryLock() {
			a.conversation.stateMu.Unlock()
			t.Error("save reads the native ID without holding the state lock")
		}
		go func() { reopened <- a.open(t.Context(), "alt", "x", "") }()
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

func TestGoalAndMessageAppearTogether(t *testing.T) {
	var c conversation
	done := make(chan struct{})
	var writer sync.WaitGroup
	writer.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
				c.load(session.History{})
				c.addInput("build", true)
			}
		}
	})
	defer writer.Wait()
	defer close(done)
	for changes, last := 0, 0; changes < 1000; {
		h := c.snapshot()
		if len(h.Goals) != len(h.Entries) {
			t.Fatalf("goals = %q, entries = %+v", h.Goals, h.Entries)
		}
		if len(h.Entries) != last {
			changes, last = changes+1, len(h.Entries)
		}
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

func restart(t *testing.T, store *session.Store, saved session.History) (*app, *strings.Builder) {
	t.Helper()
	if err := store.Save(&saved); err != nil {
		t.Fatal(err)
	}
	a := fakeApp(t, store, session.History{}, func(*app, string) (string, error) { return "reported", nil }, func(string, string) (string, error) { return "step done", nil })
	var output strings.Builder
	a.setUI(captureUI(&output))
	a.prompter.ask = func(tui.Prompt) string { return saved.ID }
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: resume, ModelName: model, OnTurn: func(context.Context, string) (string, error) { return "reported", nil }}, nil
	}
	if err := a.resumeSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	return a, &output
}

func delegatingApp(t *testing.T, store *session.Store) *app {
	t.Helper()
	return fakeApp(t, store, session.History{}, func(a *app, _ string) (string, error) {
		_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "step"})
		return "queued", err
	}, nil)
}

func onlySaved(t *testing.T, store *session.Store) session.History {
	t.Helper()
	saved, _, err := store.List()
	if err != nil || len(saved) != 1 {
		t.Fatalf("saved = %+v, err = %v", saved, err)
	}
	return saved[0]
}

func TestSaveBetweenQuotaPauseAndItsRecordCanBeRetriedAfterRestart(t *testing.T) {
	store := tempStore(t, false)
	a := delegatingApp(t, store)
	run := &turnRun{app: a, ctx: t.Context(), turnCtx: t.Context()}
	var saved session.History
	_, err := a.coord.Chat(t.Context(), "go", run.orchestrate, func(context.Context, session.Job, string) (string, string, error) {
		return "", "", session.ErrQuota
	}, func(j session.Job) {
		if j.State == session.StatePaused {
			if err := a.save(); err != nil {
				t.Fatal(err)
			}
			saved = onlySaved(t, store)
		}
		run.show(j)
	})
	if !errors.Is(err, session.ErrQuota) || len(saved.PausedJobs) != 1 {
		t.Fatalf("err = %v, saved = %+v", err, saved)
	}

	b, output := restart(t, store, saved)
	if err := b.chat(t.Context(), "/retry fake/n"); err != nil {
		t.Fatal(err)
	}
	if jobs := b.conversation.jobs(); len(jobs) != 1 || jobs[0].State != session.StateCompleted || b.coord.IsPaused() {
		t.Fatalf("jobs = %+v, out = %q", jobs, output.String())
	}
}

func TestSaveBetweenRetryAndItsFirstRecordIsInterruptedAfterRestart(t *testing.T) {
	store := tempStore(t, false)
	a := delegatingApp(t, store)
	a.subagent = func(context.Context, harness.Options, string, string, string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "w", ModelName: "m", OnTurn: func(context.Context, string) (string, error) { return "", harness.ErrQuota }}, nil
	}
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	run := &turnRun{app: a, ctx: t.Context(), turnCtx: t.Context()}
	var saved session.History
	a.coord.Hooks = nil
	_, err := a.coord.RetryJob(t.Context(), "", "fake/n", "", run.orchestrate, func(context.Context, session.Job, string) (string, string, error) {
		return "", "", session.ErrQuota
	}, func(j session.Job) {
		if j.State == session.StateRunning {
			if err := a.save(); err != nil {
				t.Fatal(err)
			}
			saved = onlySaved(t, store)
		}
		run.show(j)
	})
	if !errors.Is(err, session.ErrQuota) || saved.ID == "" || len(saved.PausedJobs) != 0 {
		t.Fatalf("err = %v, saved = %+v", err, saved)
	}

	b, output := restart(t, store, saved)
	if jobs := b.conversation.jobs(); len(jobs) != 1 || jobs[0].State != session.StateInterrupted || b.coord.IsPaused() {
		t.Fatalf("jobs = %+v, out = %q", jobs, output.String())
	}
	if !strings.Contains(output.String(), "marked 1 running job(s) as interrupted") {
		t.Fatalf("out = %q", output.String())
	}
}

package app

import (
	"context"
	"errors"
	"slices"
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
	a.coord.Hooks = runHooks(func(context.Context, session.Job, string) (string, string, error) {
		return "", "", &session.AttemptError{Attempt: session.Attempt{Activity: []session.Activity{{Action: "read"}}}, Err: session.ErrQuota}
	})
	_, err := a.coord.Chat(t.Context(), "go", run.orchestrate, func(j session.Job) {
		if j.State == session.StatePaused {
			if err := a.save(); err != nil {
				t.Fatal(err)
			}
			saved = onlySaved(t, store)
		}
		run.show(j)
	})
	if !errors.Is(err, session.ErrQuota) || len(saved.PausedJobs) != 1 || len(saved.PausedJobs[0].Attempts) != 1 || len(saved.PausedJobs[0].Attempts[0].Activity) != 1 {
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
	a.coord.Hooks = runHooks(func(context.Context, session.Job, string) (string, string, error) {
		return "", "", session.ErrQuota
	})
	_, err := a.coord.RetryJob(t.Context(), "", "fake/n", session.History{}, run.orchestrate, func(j session.Job) {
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

func TestSaveBetweenJobCompletionAndItsRecordKeepsTheResult(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, delegateOnce(nil), nil)
	run := &turnRun{app: a, ctx: t.Context(), turnCtx: t.Context()}
	var saved session.History
	a.coord.Hooks = runHooks(func(context.Context, session.Job, string) (string, string, error) {
		return "done", "observed", nil
	})
	_, err := a.coord.Chat(t.Context(), "go", run.orchestrate, func(j session.Job) {
		if j.State == session.StateCompleted && saved.ID == "" {
			if err := a.save(); err != nil {
				t.Error(err)
			}
			saved = onlySaved(t, store)
		}
		run.show(j)
	})
	if err != nil || len(saved.Jobs) != 1 || saved.Jobs[0].State != session.StateCompleted || saved.Jobs[0].Result != "done" || saved.Jobs[0].Observed != "observed" {
		t.Fatalf("err = %v, saved jobs = %+v", err, saved.Jobs)
	}
}

func TestSaveReadsTheCoordinatorAfterTheNativeID(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{Jobs: []session.Job{{ID: "j1", State: session.StateRunning}}}, nil, nil)
	a.conversation.agent = identifyingAgent{&harnesstest.Agent{NativeID: "thread"}, func() { a.coord.Deny("j1", "late") }}
	if err := a.save(); err != nil {
		t.Fatal(err)
	}
	if jobs := onlySaved(t, store).Jobs; len(jobs) != 1 || !slices.Equal(jobs[0].Denied, []string{"late"}) {
		t.Fatalf("saved jobs = %+v", jobs)
	}
}

func TestSaveDuringIntegrationKeepsWhatTheMergeRecorded(t *testing.T) {
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		name := taskName(task)
		err := put(options.WorkDir, name+".txt", name+"\n")
		if name == "b" {
			return "", errors.Join(errors.New("boom"), err)
		}
		return "done", err
	}, []string{"a", "b"})
	var during []session.Job
	emit := r.ui.Emit
	r.ui.Emit = func(e tui.Entry) {
		if e.Role == tui.RoleSubagent && strings.Contains(e.Title, "completed") {
			during = onlySaved(t, r.store).Jobs
		}
		emit(e)
	}
	r.run(t, "write")
	i := slices.IndexFunc(during, func(j session.Job) bool { return strings.HasSuffix(j.Task, "b") })
	if i < 0 || during[i].PatchPath == "" {
		t.Fatalf("saved jobs during integration = %+v\n%s", during, r.log())
	}
}

func TestReopenBeforeTheNextSaveResumesTheReplacedNativeID(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{NativeID: "missing"}, nil, nil)
	a.modes.current = harness.ModeAsk
	agent := &harnesstest.Agent{NativeID: "missing", ModelName: "m"}
	agent.OnTurn = func(context.Context, string) (string, error) {
		agent.NativeID = "replacement"
		return "done", nil
	}
	a.conversation.agent = agent
	var resumed []string
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		resumed = append(resumed, resume)
		return &harnesstest.Agent{NativeID: resume, ModelName: model}, nil
	}
	if _, err := a.conversation.turn(t.Context(), agent, "go"); err != nil {
		t.Fatal(err)
	}
	if err := a.modes.set(t.Context(), harness.ModeAuto); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resumed, []string{"replacement"}) {
		t.Fatalf("resumed = %q", resumed)
	}
}

func TestActiveSnapshotLeavesTheConversationUnchanged(t *testing.T) {
	var c conversation
	c.load(session.History{NativeID: "stored", Entries: []session.Entry{{Role: session.RoleUser, Text: "go"}}})
	if got := c.Active(); got.NativeID != "" || got.History.NativeID != "stored" {
		t.Fatalf("active without an agent = %+v", got)
	}
	c.agent = &harnesstest.Agent{NativeID: "live"}
	first := c.Active()
	first.History.Entries[0].Text = "changed"
	if first.NativeID != "live" || c.history.NativeID != "stored" || c.history.Entries[0].Text != "go" || c.history.ID != "" {
		t.Fatalf("active = %+v history = %+v", first, c.history)
	}
	c.load(c.history)
	if first.Chat == "" || c.Active().Chat == first.Chat {
		t.Fatalf("chat token kept across a load: %q", first.Chat)
	}
}

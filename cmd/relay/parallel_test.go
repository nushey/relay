package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

type parallelRun struct {
	*app
	mu      sync.Mutex
	output  strings.Builder
	returns []string
	status  tui.Status
	cancel  func()
}

func (r *parallelRun) log() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.output.String()
}

type workerFunc func(ctx context.Context, options harness.Options, task string) (string, error)

type ctxAgent struct {
	fakeAgent
	options harness.Options
	work    workerFunc
}

func (c *ctxAgent) Turn(ctx context.Context, task string) (string, error) {
	return c.work(ctx, c.options, task)
}

func parallelApp(t *testing.T, repository bool, access session.Access, tasks []string, work workerFunc) *parallelRun {
	t.Helper()
	r := &parallelRun{}
	queued := false
	r.app = fakeApp(t, tempStore(t, repository), session.History{}, func(a *app, input string) (string, error) {
		if queued {
			r.returns = append(r.returns, input)
			return "reported", nil
		}
		queued = true
		for _, task := range tasks {
			if _, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: task, Access: access}); err != nil {
				return "", err
			}
		}
		return "queued", nil
	}, nil)
	capture := captureUI(&r.output)
	r.ui = tui.UI{
		Emit: func(e tui.Entry) {
			r.mu.Lock()
			defer r.mu.Unlock()
			capture.Emit(e)
		},
		Status: func(s tui.Status) {
			r.mu.Lock()
			r.status = s
			r.mu.Unlock()
		},
		Work: func(w tui.Work) {
			r.mu.Lock()
			if w.Cancel != nil {
				r.cancel = w.Cancel
			}
			r.mu.Unlock()
		},
	}
	r.subagent = func(options harness.Options, _ context.Context, _, model, _ string) (harness.Agent, error) {
		return &ctxAgent{fakeAgent{id: "w", model: model}, options, work}, nil
	}
	return r
}

func (r *parallelRun) run(t *testing.T, input string) {
	t.Helper()
	if err := r.chat(t.Context(), input); err != nil {
		t.Fatal(err)
	}
}

func (r *parallelRun) job(t *testing.T, task string) session.Job {
	t.Helper()
	i := slices.IndexFunc(r.history.Jobs, func(j session.Job) bool { return j.Task == task })
	if i < 0 {
		t.Fatalf("no job %q in %+v", task, r.history.Jobs)
	}
	return r.history.Jobs[i]
}

func barrier(n int) func() error {
	var mu sync.Mutex
	open := make(chan struct{})
	return func() error {
		mu.Lock()
		n--
		if n == 0 {
			close(open)
		}
		mu.Unlock()
		select {
		case <-open:
			return nil
		case <-time.After(10 * time.Second):
			return errors.New("workers did not run concurrently")
		}
	}
}

func TestParallelReadFanOut(t *testing.T) {
	arrive := barrier(3)
	var a *parallelRun
	a = parallelApp(t, true, session.AccessRead, []string{"a", "b", "c"}, func(_ context.Context, options harness.Options, task string) (string, error) {
		if !options.ReadOnly {
			return "", errors.New("worker is not read-only")
		}
		options.Activity(harness.ActivityEvent{ID: "t", Label: "read " + task})
		options.Progress("read " + task)
		if err := a.save(); err != nil {
			return "", err
		}
		return "done " + task, arrive()
	})
	a.run(t, "review")
	for _, task := range []string{"a", "b", "c"} {
		job := a.job(t, task)
		if job.State != session.StateCompleted || job.Result != "done "+task || a.history.Diffs[job.ID] != "Read-only job." {
			t.Fatalf("job = %+v diff = %q", job, a.history.Diffs[job.ID])
		}
		if len(a.returns) != 1 || !strings.Contains(a.returns[0], job.ID) {
			t.Fatalf("return prompt = %q", a.returns)
		}
	}
	if strings.Contains(a.log(), "drift") || strings.Contains(a.returns[0], "working tree changed") {
		t.Fatal(a.log())
	}
	saved, _, err := a.store.List()
	if err != nil || len(saved) != 1 || len(saved[0].Jobs) != 3 || len(saved[0].Diffs) != 3 {
		t.Fatalf("saved = %+v err=%v", saved, err)
	}
}

func TestParallelPromptsSerializeAndRecheckGrants(t *testing.T) {
	arrive := barrier(3)
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b", "c"}, func(_ context.Context, options harness.Options, task string) (string, error) {
		if err := arrive(); err != nil {
			return "", err
		}
		if !options.Approve(harness.Permission{Action: "run a command", Detail: "go test", Grant: "go test"}) {
			return "", errors.New("shared grant denied")
		}
		if options.Approve(harness.Permission{Action: "run a command", Detail: "push " + task, Grant: "push " + task}) {
			return "", errors.New("push allowed")
		}
		if options.Approve(harness.Permission{Action: "edit files", Detail: "base.txt", Paths: []string{"base.txt"}}) {
			return "", errors.New("read-only edit allowed")
		}
		return "done", nil
	})
	var trace []string
	capture := a.ui.Emit
	a.ui.Emit = func(e tui.Entry) {
		if e.Role == tui.RolePermission {
			a.mu.Lock()
			trace = append(trace, "show "+e.Title+" "+e.Text)
			a.mu.Unlock()
		}
		capture(e)
	}
	a.ask = func(p tui.Prompt) string {
		time.Sleep(5 * time.Millisecond)
		a.mu.Lock()
		defer a.mu.Unlock()
		trace = append(trace, "ask "+p.Title+" "+p.Detail)
		if p.Ctx == nil || p.Action != "run a command" || !strings.HasPrefix(p.Title, "Subagent [") {
			trace = append(trace, fmt.Sprintf("bad prompt %+v", p))
		}
		if p.Detail == "go test" {
			return "s"
		}
		return "n"
	}
	a.run(t, "review")
	if len(trace) != 8 {
		t.Fatalf("want one shared grant prompt and three own prompts, got %q", trace)
	}
	for i := 0; i < len(trace); i += 2 {
		if strings.TrimPrefix(trace[i], "show ") != strings.TrimPrefix(trace[i+1], "ask ") {
			t.Fatalf("prompts interleaved: %q", trace)
		}
	}
	for _, task := range []string{"a", "b", "c"} {
		job := a.job(t, task)
		want := []string{"run a command: push " + task, "edit files: base.txt"}
		if job.State != session.StateCompleted || !slices.Equal(job.Denied, want) {
			t.Fatalf("job = %+v", job)
		}
	}
}

func TestParallelModeCycleReconcilesStartingWorker(t *testing.T) {
	running, release, opening, open := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	modes := map[string][]harness.Mode{}
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b"}, nil)
	a.options.Mode = harness.ModeAsk
	first := true
	a.subagent = func(options harness.Options, _ context.Context, _, model, _ string) (harness.Agent, error) {
		mu.Lock()
		name, slow := "fast", !first
		first = false
		mu.Unlock()
		if slow {
			name = "slow"
			close(opening)
			<-open
		}
		return &modeSetterAgent{
			fakeAgent: fakeAgent{id: name, model: model, turn: func(string) (string, error) {
				if !slow {
					close(running)
				}
				<-release
				return "done", nil
			}},
			setMode: func(_ context.Context, mode harness.Mode) error {
				mu.Lock()
				modes[name] = append(modes[name], mode)
				mu.Unlock()
				return nil
			},
		}, nil
	}
	done := make(chan error, 1)
	go func() { done <- a.chat(t.Context(), "review") }()
	<-running
	<-opening
	a.cycleMode(t.Context())
	a.mu.Lock()
	status := a.status
	a.mu.Unlock()
	if status.Mode != "ask" || status.PendingMode != "auto" {
		t.Fatalf("pending mode hidden while a worker starts: %+v", status)
	}
	close(open)
	deadline := time.Now().Add(10 * time.Second)
	for status.Mode != "auto" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
		a.mu.Lock()
		status = a.status
		a.mu.Unlock()
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if status.Mode != "auto" || status.PendingMode != "" {
		t.Fatalf("mode not settled: %+v", status)
	}
	for _, name := range []string{"fast", "slow"} {
		if !slices.Equal(modes[name], []harness.Mode{harness.ModeAuto}) {
			t.Fatalf("modes = %v", modes)
		}
	}
}

func TestParallelReadDriftOnDirtyFile(t *testing.T) {
	var a *parallelRun
	a = parallelApp(t, true, session.AccessRead, []string{"a"}, func(context.Context, harness.Options, string) (string, error) {
		return "done", os.WriteFile("base.txt", []byte("two\n"), 0600)
	})
	if err := os.WriteFile("base.txt", []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a.run(t, "review")
	if len(a.returns) != 1 || !strings.Contains(a.returns[0], "working tree changed") || !strings.Contains(a.log(), "working tree changed") {
		t.Fatalf("missing drift warning: %q %q", a.returns, a.log())
	}
}

func TestParallelPartialFailure(t *testing.T) {
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b"}, func(_ context.Context, _ harness.Options, task string) (string, error) {
		if task == "a" {
			return "", errors.New("boom")
		}
		return "done", nil
	})
	a.run(t, "review")
	if a.job(t, "a").State != session.StateFailed || a.job(t, "b").State != session.StateCompleted {
		t.Fatalf("jobs = %+v", a.history.Jobs)
	}
	if len(a.returns) != 1 || !strings.Contains(a.returns[0], "Delegation is disabled") || !strings.Contains(a.log(), "read-only drift check skipped") {
		t.Fatalf("returns = %q log = %q", a.returns, a.log())
	}
}

func TestParallelPartialQuotaAndRetry(t *testing.T) {
	var mu sync.Mutex
	exhausted := map[string]bool{"a": true, "b": true}
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b", "c"}, func(_ context.Context, _ harness.Options, task string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		name := task[strings.LastIndex(task, "\n")+1:]
		if exhausted[name] {
			exhausted[name] = false
			return "", &harness.Error{Kind: harness.KindQuota}
		}
		return "done", nil
	})
	a.run(t, "review")
	saved, _, err := a.store.List()
	if err != nil || len(saved) != 1 || len(saved[0].PausedJobs) != 2 || len(saved[0].Batch) != 3 || len(a.returns) != 0 {
		t.Fatalf("saved = %+v err=%v", saved, err)
	}
	b := a.job(t, "b")
	a.run(t, "/retry "+b.ID+" alt/x")
	if a.job(t, "b").State != session.StateCompleted || a.job(t, "a").State != session.StatePaused || len(a.returns) != 0 {
		t.Fatalf("jobs = %+v", a.history.Jobs)
	}
	if saved, _, _ = a.store.List(); len(saved[0].PausedJobs) != 1 {
		t.Fatalf("paused = %+v", saved[0].PausedJobs)
	}
	a.run(t, "/retry alt/x")
	if a.job(t, "a").State != session.StateCompleted || len(a.returns) != 1 || len(a.coord.Snapshot().PausedJobs) != 0 {
		t.Fatalf("jobs = %+v returns = %q", a.history.Jobs, a.returns)
	}
	for _, job := range a.history.Jobs {
		if !strings.Contains(a.returns[0], job.ID) {
			t.Fatalf("return prompt misses %s: %q", job.ID, a.returns[0])
		}
	}
}

func TestParallelCancelWithQueuedPrompt(t *testing.T) {
	arrive := barrier(2)
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b"}, func(ctx context.Context, options harness.Options, task string) (string, error) {
		if err := arrive(); err != nil {
			return "", err
		}
		if options.Approve(harness.Permission{Action: "run a command", Detail: task, Grant: task}) {
			return "", errors.New("allowed")
		}
		return "", ctx.Err()
	})
	prompts := 0
	a.ask = func(p tui.Prompt) string {
		prompts++
		a.mu.Lock()
		cancel := a.cancel
		a.mu.Unlock()
		cancel()
		<-p.Ctx.Done()
		return ""
	}
	a.run(t, "review")
	if prompts != 1 || a.job(t, "a").State != session.StateCancelled || a.job(t, "b").State != session.StateCancelled {
		t.Fatalf("prompts = %d jobs = %+v", prompts, a.history.Jobs)
	}
	if len(a.returns) != 0 || len(a.activeWorkers) != 0 || !strings.Contains(a.log(), turnCancelled) {
		t.Fatalf("returns = %q workers = %v", a.returns, a.activeWorkers)
	}
}

func TestMarkInterruptedParallelStates(t *testing.T) {
	h := session.History{Jobs: []session.Job{{State: session.StateQueued}, {State: session.StateIntegrating}, {State: session.StatePaused}}}
	if markInterrupted(&h) != 2 || h.Jobs[2].State != session.StatePaused {
		t.Fatalf("jobs = %+v", h.Jobs)
	}
}

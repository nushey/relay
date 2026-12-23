package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/testkit"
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
	r.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(ctx context.Context, task string) (string, error) {
			return work(ctx, options, task)
		}}, nil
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
		options.Host.Activity(harness.ActivityEvent{ID: "t", Label: "read " + task})
		options.Host.Progress("read " + task)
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
		if !options.Host.Approve(harness.Permission{Action: "run a command", Detail: "go test", Grant: "go test"}) {
			return "", errors.New("shared grant denied")
		}
		if options.Host.Approve(harness.Permission{Action: "run a command", Detail: "push " + task, Grant: "push " + task}) {
			return "", errors.New("push allowed")
		}
		if options.Host.Approve(harness.Permission{Action: "edit files", Detail: "base.txt", Paths: []string{"base.txt"}}) {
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
	a.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
		mu.Lock()
		name, slow := "fast", !first
		first = false
		mu.Unlock()
		if slow {
			name = "slow"
			close(opening)
			<-open
		}
		return &harnesstest.Agent{
			NativeID: name, ModelName: model,
			OnTurn: func(context.Context, string) (string, error) {
				if !slow {
					close(running)
				}
				<-release
				return "done", nil
			},
			OnSetMode: func(_ context.Context, mode harness.Mode) error {
				mu.Lock()
				modes[name] = append(modes[name], mode)
				mu.Unlock()
				return nil
			},
		}, nil
	}
	settled := make(chan struct{})
	var once sync.Once
	capture := a.ui.Status
	a.ui.Status = func(s tui.Status) {
		capture(s)
		if s.Mode == "auto" {
			once.Do(func() { close(settled) })
		}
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
	select {
	case <-settled:
	case <-time.After(10 * time.Second):
	}
	a.mu.Lock()
	status = a.status
	a.mu.Unlock()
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

func TestJobHostResolvesPathsInWorktree(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "sub")
	var prompt tui.Prompt
	a := &app{ask: func(p tui.Prompt) string { prompt = p; return "y" }}
	host := jobHost{a: a, title: "Subagent", root: root, workDir: workDir}
	paths := []string{"a.txt"}
	if !host.Approve(harness.Permission{Action: "edit files", Detail: "a.txt", Paths: paths}) || !prompt.Session || prompt.Title != "Subagent" {
		t.Fatalf("prompt = %+v", prompt)
	}
	if paths[0] != "a.txt" {
		t.Fatalf("host changed the request paths: %q", paths)
	}
	if !host.Approve(harness.Permission{Action: "edit files", Paths: []string{"../../a.txt"}}) || prompt.Session {
		t.Fatalf("edit outside the worktree offered a session grant: %+v", prompt)
	}
}

func TestParallelCancelWithQueuedPrompt(t *testing.T) {
	arrive := barrier(2)
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b"}, func(ctx context.Context, options harness.Options, task string) (string, error) {
		if err := arrive(); err != nil {
			return "", err
		}
		if options.Host.Approve(harness.Permission{Action: "run a command", Detail: task, Grant: task}) {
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

func writerApp(t *testing.T, work func(ctx context.Context, options harness.Options, task string) (string, error), batches ...[]string) *parallelRun {
	t.Helper()
	r := &parallelRun{}
	turns := 0
	r.app = fakeApp(t, tempStore(t, true), session.History{}, func(a *app, input string) (string, error) {
		if !strings.HasPrefix(input, instructions) {
			r.returns = append(r.returns, input)
			return "reported", nil
		}
		tasks := batches[turns]
		turns++
		for _, task := range tasks {
			access := session.AccessWrite
			if strings.HasPrefix(task, "read") {
				access = session.AccessRead
			}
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
		Work: func(w tui.Work) {
			r.mu.Lock()
			if w.Cancel != nil {
				r.cancel = w.Cancel
			}
			r.mu.Unlock()
		},
	}
	r.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(ctx context.Context, task string) (string, error) {
			return work(ctx, options, task)
		}}, nil
	}
	r.prepareWorktrees(t.Context())
	if !r.coord.WorktreesSupported {
		t.Skip("Git 2.38 or newer required")
	}
	return r
}

func taskName(task string) string { return task[strings.LastIndex(task, "\n")+1:] }

func put(dir, name, content string) error {
	return os.WriteFile(filepath.Join(dir, name), []byte(content), 0600)
}

func expectFile(t *testing.T, name, want string) {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil || string(data) != want {
		t.Fatalf("%s = %q, %v; want %q", name, data, err, want)
	}
}

func commitFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := put(".", name, content); err != nil {
			t.Fatal(err)
		}
	}
	testkit.Git(t, "add", ".")
	testkit.Git(t, "commit", "-m", "fixture")
}

func (r *parallelRun) expectWorktrees(t *testing.T, want int) {
	t.Helper()
	if got := r.preservedWorktrees(); len(got) != want {
		t.Fatalf("worktrees = %q, want %d\n%s", got, want, r.log())
	}
}

func (r *parallelRun) expectPatch(t *testing.T, job session.Job, contains string) {
	t.Helper()
	data, err := os.ReadFile(job.PatchPath)
	if err != nil || !strings.Contains(string(data), contains) {
		t.Fatalf("patch of %+v = %q, %v", job, data, err)
	}
}

func TestWorktreeParallelWritersMerge(t *testing.T) {
	arrive := barrier(2)
	var workDirs sync.Map
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		workDirs.Store(task, options.WorkDir)
		if options.ReadOnly || filepath.Base(options.WorkDir) != "sub" || options.GrantRoot != filepath.Dir(options.WorkDir) {
			return "", fmt.Errorf("bad options %+v", options)
		}
		if err := arrive(); err != nil {
			return "", err
		}
		root := options.GrantRoot
		if task == "a" {
			return "done", errors.Join(put(root, "base.txt", "a\n"), os.Remove(filepath.Join(root, "gone.txt")))
		}
		return "done", errors.Join(put(root, "new.txt", "new\n"), put(root, "bin.dat", "\x00\x01"))
	}, []string{"a", "b"})
	commitFiles(t, map[string]string{"gone.txt": "gone\n", "sub/keep.txt": "keep\n"})
	head, err := changes.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir("sub")
	r.run(t, "write")
	t.Chdir(root)
	expectFile(t, "base.txt", "a\n")
	expectFile(t, "new.txt", "new\n")
	expectFile(t, "bin.dat", "\x00\x01")
	if _, err := os.Lstat("gone.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted file survived", err)
	}
	a, b := r.job(t, "a"), r.job(t, "b")
	for _, job := range []session.Job{a, b} {
		if job.State != session.StateCompleted || job.WorktreePath != "" {
			t.Fatalf("job = %+v\n%s", job, r.log())
		}
	}
	r.expectPatch(t, a, "gone.txt")
	r.expectPatch(t, b, "GIT binary patch")
	r.expectWorktrees(t, 0)
	if diff := r.history.Diffs[a.ID]; !strings.Contains(diff, "base.txt") || strings.Contains(diff, "new.txt") {
		t.Fatalf("diff is not isolated: %q", diff)
	}
	if _, err := r.command(t.Context(), "/diff "+b.ID); err != nil || !strings.Contains(r.log(), "new.txt") {
		t.Fatal(err, r.log())
	}
	if after, err := changes.Head(t.Context()); err != nil || after != head {
		t.Fatal("HEAD moved", after, err)
	}
	if len(r.returns) != 1 || strings.Contains(r.returns[0], "Delegation is disabled") {
		t.Fatalf("returns = %q", r.returns)
	}
}

func TestWorktreeConflictIsPreservedAcrossBatches(t *testing.T) {
	var preserved string
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		switch name := taskName(task); name {
		case "a", "b":
			return "done", put(options.WorkDir, "base.txt", name+"\n")
		case "fix":
			data, err := os.ReadFile(filepath.Join(preserved, "base.txt"))
			return string(data), err
		default:
			return "done", put(options.WorkDir, name+".txt", name+"\n")
		}
	}, []string{"a", "b"}, []string{"fix"}, []string{"c", "d"})
	r.run(t, "write")
	expectFile(t, "base.txt", "a\n")
	b := r.job(t, "b")
	preserved = b.WorktreePath
	if r.job(t, "a").WorktreePath != "" || b.State != session.StateCompleted || !slices.Equal(b.ConflictFiles, []string{"base.txt"}) || preserved == "" {
		t.Fatalf("jobs = %+v\n%s", r.history.Jobs, r.log())
	}
	if len(r.returns) != 1 || !strings.Contains(r.returns[0], "Delegation is disabled") || !strings.Contains(r.returns[0], preserved) {
		t.Fatalf("returns = %q", r.returns)
	}
	r.run(t, "fix it")
	if job := r.job(t, "fix"); job.State != session.StateCompleted || job.Result != "b\n" {
		t.Fatalf("fix = %+v", job)
	}
	r.run(t, "more")
	r.prepareWorktrees(t.Context())
	expectFile(t, filepath.Join(preserved, "base.txt"), "b\n")
	expectFile(t, "c.txt", "c\n")
	r.expectWorktrees(t, 1)
	if _, err := r.command(t.Context(), "/clean"); err != nil {
		t.Fatal(err)
	}
	r.expectWorktrees(t, 0)
	if job, err := r.coord.Lookup(b.ID); err != nil || job.WorktreePath != "" || r.job(t, "b").WorktreePath != "" {
		t.Fatalf("job = %+v %v", job, err)
	}
	if _, err := r.command(t.Context(), "/clean"); err != nil || !strings.Contains(r.log(), "No preserved worktrees to clean.") {
		t.Fatal(err, r.log())
	}
	r.expectPatch(t, b, "+b")
}

func TestWorktreeNewSessionRemovesPreserved(t *testing.T) {
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		return "done", put(options.WorkDir, "base.txt", task+"\n")
	}, []string{"a", "b"})
	r.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "next", ModelName: "m"}, nil
	}
	r.run(t, "write")
	r.expectWorktrees(t, 1)
	old := r.history.ID
	if _, err := r.command(t.Context(), "/new"); err != nil {
		t.Fatal(err)
	}
	r.expectWorktrees(t, 0)
	saved, _, err := r.store.List()
	if err != nil || !strings.Contains(r.log(), "Removed 1 preserved worktree(s).") {
		t.Fatal(err, r.log())
	}
	i := slices.IndexFunc(saved, func(h session.History) bool { return h.ID == old })
	if i < 0 || slices.ContainsFunc(saved[i].Jobs, func(j session.Job) bool { return j.WorktreePath != "" }) {
		t.Fatalf("saved = %+v", saved)
	}
}

func TestWorktreeNestedRepositoryIsNotIntegrated(t *testing.T) {
	r := writerApp(t, func(ctx context.Context, options harness.Options, task string) (string, error) {
		if task == "a" {
			_, err := testkit.RunGit(ctx, "init", filepath.Join(options.WorkDir, "nested"))
			return "done", err
		}
		return "done", put(options.WorkDir, "b.txt", "b\n")
	}, []string{"a", "b"})
	r.run(t, "write")
	expectFile(t, "b.txt", "b\n")
	a := r.job(t, "a")
	if a.State != session.StateCompleted || a.WorktreePath == "" || !strings.Contains(a.Error, "not integrated") {
		t.Fatalf("job = %+v\n%s", a, r.log())
	}
	if !strings.Contains(r.returns[0], "Delegation is disabled") {
		t.Fatal(r.returns)
	}
	r.expectWorktrees(t, 1)
}

func TestWorktreeMixedBatch(t *testing.T) {
	var root string
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		if options.ReadOnly {
			if options.WorkDir != "" {
				return "", errors.New("reader isolated")
			}
			return "reviewed", nil
		}
		if options.WorkDir == "" || options.WorkDir == root {
			return "", errors.New("writer not isolated")
		}
		return "done", put(options.WorkDir, "base.txt", "written\n")
	}, []string{"read", "write"})
	root, _ = os.Getwd()
	r.run(t, "both")
	expectFile(t, "base.txt", "written\n")
	if r.job(t, "read").State != session.StateCompleted || r.job(t, "write").State != session.StateCompleted || strings.Contains(r.log(), "working tree changed") {
		t.Fatalf("jobs = %+v\n%s", r.history.Jobs, r.log())
	}
	r.expectWorktrees(t, 0)
}

func TestWorktreeExternalEdits(t *testing.T) {
	for _, overlap := range []bool{false, true} {
		t.Run(fmt.Sprint(overlap), func(t *testing.T) {
			var root string
			external := "user.txt"
			if overlap {
				external = "base.txt"
			}
			arrive := barrier(2)
			r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
				if err := arrive(); err != nil {
					return "", err
				}
				if task == "b" {
					return "done", put(options.WorkDir, "b.txt", "b\n")
				}
				return "done", errors.Join(put(options.WorkDir, "base.txt", "a\n"), put(root, external, "user\n"))
			}, []string{"a", "b"})
			root, _ = os.Getwd()
			r.run(t, "write")
			expectFile(t, external, "user\n")
			expectFile(t, "b.txt", "b\n")
			a := r.job(t, "a")
			if overlap {
				if !slices.Equal(a.ConflictFiles, []string{"base.txt"}) || a.WorktreePath == "" {
					t.Fatalf("job = %+v\n%s", a, r.log())
				}
				r.expectWorktrees(t, 1)
				return
			}
			expectFile(t, "base.txt", "a\n")
			if a.WorktreePath != "" || len(a.ConflictFiles) != 0 {
				t.Fatalf("job = %+v\n%s", a, r.log())
			}
			r.expectWorktrees(t, 0)
		})
	}
}

func TestWorktreePartialFailure(t *testing.T) {
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		err := put(options.WorkDir, task+".txt", task+"\n")
		if task == "a" {
			return "", errors.Join(errors.New("boom"), err)
		}
		return "done", err
	}, []string{"a", "b"})
	r.run(t, "write")
	expectFile(t, "b.txt", "b\n")
	if _, err := os.Lstat("a.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed writer was merged", err)
	}
	a := r.job(t, "a")
	if a.State != session.StateFailed || !strings.Contains(r.returns[0], "Delegation is disabled") {
		t.Fatalf("job = %+v returns = %q", a, r.returns)
	}
	r.expectPatch(t, a, "a.txt")
	r.expectWorktrees(t, 0)
	saved, _, err := r.store.List()
	if err != nil || len(saved) != 1 || saved[0].Jobs[0].PatchPath != a.PatchPath {
		t.Fatalf("saved = %+v %v", saved, err)
	}
}

func TestWorktreeCancelWithQueuedPrompt(t *testing.T) {
	arrive := barrier(2)
	r := writerApp(t, func(ctx context.Context, options harness.Options, task string) (string, error) {
		if err := errors.Join(put(options.WorkDir, task+".txt", task+"\n"), arrive()); err != nil {
			return "", err
		}
		options.Host.Approve(harness.Permission{Action: "run a command", Detail: task, Grant: task})
		return "", ctx.Err()
	}, []string{"a", "b"})
	prompts := 0
	r.ask = func(p tui.Prompt) string {
		prompts++
		r.mu.Lock()
		cancel := r.cancel
		r.mu.Unlock()
		cancel()
		<-p.Ctx.Done()
		return ""
	}
	r.run(t, "write")
	for _, task := range []string{"a", "b"} {
		job := r.job(t, task)
		if _, err := os.Lstat(task + ".txt"); !errors.Is(err, os.ErrNotExist) || job.State != session.StateCancelled {
			t.Fatalf("partial edit merged: %+v %v", job, err)
		}
		r.expectPatch(t, job, task+".txt")
	}
	if prompts != 1 || len(r.returns) != 0 {
		t.Fatal(prompts, r.returns)
	}
	r.expectWorktrees(t, 0)
}

func TestWorktreeQuotaAndRetry(t *testing.T) {
	var mu sync.Mutex
	exhausted := map[string]bool{"b": true, "c": true, "d": true}
	dirs := map[string]string{}
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		name := taskName(task)
		mu.Lock()
		defer mu.Unlock()
		dirs[name] = options.WorkDir
		if exhausted[name] {
			exhausted[name] = false
			return "", errors.Join(&harness.Error{Kind: harness.KindQuota}, put(cmp.Or(options.WorkDir, "."), name+".partial", "half\n"))
		}
		return "done", put(cmp.Or(options.WorkDir, "."), name+".txt", name+"\n")
	}, []string{"a", "b", "c", "d"})
	r.run(t, "write")
	expectFile(t, "a.txt", "a\n")
	b := r.job(t, "b")
	if b.State != session.StatePaused || len(r.coord.Snapshot().PausedJobs) != 3 || len(r.returns) != 0 {
		t.Fatalf("jobs = %+v", r.history.Jobs)
	}
	r.expectPatch(t, b, "b.partial")
	r.expectWorktrees(t, 0)
	r.run(t, "/retry "+b.ID+" alt/x")
	expectFile(t, "b.txt", "b\n")
	if dirs["b"] != "" || r.job(t, "b").State != session.StateCompleted || len(r.coord.Snapshot().PausedJobs) != 2 {
		t.Fatalf("single retry: dir = %q jobs = %+v", dirs["b"], r.history.Jobs)
	}
	r.run(t, "/retry alt/x")
	expectFile(t, "c.txt", "c\n")
	expectFile(t, "d.txt", "d\n")
	if dirs["c"] == "" || dirs["d"] == "" || len(r.returns) != 1 || strings.Contains(r.returns[0], "Delegation is disabled") {
		t.Fatalf("dirs = %v returns = %q", dirs, r.returns)
	}
	r.expectWorktrees(t, 0)
}

func TestWorktreeSetupApproval(t *testing.T) {
	for _, mode := range []harness.Mode{harness.ModeAsk, harness.ModeAuto} {
		t.Run(string(mode), func(t *testing.T) {
			var mu sync.Mutex
			launched := 0
			batch := []string{"a", "b"}
			r := writerApp(t, func(context.Context, harness.Options, string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				launched++
				return "done", nil
			}, batch, batch, batch, batch, batch)
			r.options.Mode = mode
			log := filepath.Join(t.TempDir(), "setup.log")
			configure := func(word string) {
				if err := os.MkdirAll(".relay", 0700); err != nil {
					t.Fatal(err)
				}
				config, err := json.Marshal(map[string]string{"setup": "echo " + word + `>> "` + log + `"`})
				if err != nil {
					t.Fatal(err)
				}
				if err := put(".relay", "worktree.json", string(config)); err != nil {
					t.Fatal(err)
				}
			}
			runs := func() int {
				data, _ := os.ReadFile(log)
				return len(strings.Fields(string(data)))
			}
			var replies []string
			prompts := 0
			r.ask = func(p tui.Prompt) string {
				if p.Action != "run worktree setup" || !p.Session {
					t.Errorf("prompt = %+v", p)
				}
				prompts++
				reply := replies[0]
				replies = replies[1:]
				return reply
			}
			configure("one")
			replies = []string{"n"}
			r.run(t, "denied")
			if prompts != 1 || launched != 0 || runs() != 0 || r.job(t, "a").State != session.StateFailed {
				t.Fatalf("prompts=%d launched=%d jobs=%+v", prompts, launched, r.history.Jobs)
			}
			r.expectWorktrees(t, 0)
			for _, task := range batch {
				denied := r.job(t, task).Denied
				looked, err := r.coord.Lookup(r.job(t, task).ID)
				if err != nil || len(denied) != 1 || !strings.HasPrefix(denied[0], "run worktree setup: ") || !slices.Equal(looked.Denied, denied) {
					t.Fatal(denied, looked.Denied, err)
				}
			}
			replies = []string{"s"}
			r.run(t, "granted")
			r.run(t, "remembered")
			if prompts != 2 || launched != 4 || runs() != 4 {
				t.Fatalf("prompts=%d launched=%d runs=%d\n%s", prompts, launched, runs(), r.log())
			}
			configure("two")
			replies = []string{"n"}
			r.run(t, "changed")
			if prompts != 3 || launched != 4 {
				t.Fatalf("changed config kept the grant: prompts=%d launched=%d", prompts, launched)
			}
			r.options.Mode = harness.ModeYolo
			r.run(t, "yolo")
			if prompts != 3 || launched != 6 || runs() != 6 {
				t.Fatalf("prompts=%d launched=%d runs=%d", prompts, launched, runs())
			}
			r.expectWorktrees(t, 0)
		})
	}
}

func TestWorktreeResumeKeepsIntegratingAndPrunesOrphans(t *testing.T) {
	r := writerApp(t, nil)
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	head, err := changes.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	add := func(id string) string {
		if err := os.MkdirAll(r.store.WorktreesDir(), 0700); err != nil {
			t.Fatal(err)
		}
		wt, _, err := changes.PrepareWorktree(t.Context(), root, head, r.newWorktreeDir(id), changes.WorktreeConfig{})
		if err != nil {
			t.Fatal(err)
		}
		return wt.Dir
	}
	integrating, conflicted, marked, orphan := add("integrating-job"), add("conflicted-job"), add("marked-job"), add("orphan-job")
	if err := changes.KeepWorktree(marked); err != nil {
		t.Fatal(err)
	}
	h := session.History{Jobs: []session.Job{
		{ID: "integrating-job", State: session.StateIntegrating},
		{ID: "conflicted-job", State: session.StateCompleted, WorktreePath: conflicted},
	}}
	r.recoverWorktrees(&h)
	if markInterrupted(&h) != 1 || h.Jobs[0].WorktreePath != integrating {
		t.Fatalf("jobs = %+v", h.Jobs)
	}
	if err := r.store.Save(&h); err != nil {
		t.Fatal(err)
	}
	r.prepareWorktrees(t.Context())
	for _, dir := range []string{integrating, conflicted, marked} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatal("pruned a preserved worktree", err)
		}
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan survived", err)
	}
}

func TestRecoverWorktreesIgnoresPrefixCollisions(t *testing.T) {
	r := writerApp(t, nil)
	for _, name := range []string{"job", "job-2", "abcdefghijkl-2"} {
		if err := os.MkdirAll(filepath.Join(r.store.WorktreesDir(), name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	h := session.History{Jobs: []session.Job{
		{ID: "job", State: session.StateIntegrating},
		{ID: "abcdefghijklmnop", State: session.StateIntegrating},
		{ID: "job-owner", State: session.StateIntegrating, WorktreePath: "/kept"},
	}}
	r.recoverWorktrees(&h)
	if h.Jobs[0].WorktreePath != filepath.Join(r.store.WorktreesDir(), "job") || h.Jobs[1].WorktreePath != "" || h.Jobs[2].WorktreePath != "/kept" {
		t.Fatalf("jobs = %+v", h.Jobs)
	}
}

func TestCleanKeepsOtherSessionsWorktrees(t *testing.T) {
	r := writerApp(t, nil)
	dir := func(name string) string {
		path := filepath.Join(r.store.WorktreesDir(), name)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	current, other, integrating, elsewhere, orphan := dir("current"), dir("other"), dir("integrating-"), dir("elsewhere"), dir("orphan")
	r.history = session.History{ID: "current-session", Jobs: []session.Job{{ID: "c", State: session.StateCompleted, WorktreePath: current}}}
	save := func(store *session.Store, h session.History) {
		if err := store.Save(&h); err != nil {
			t.Fatal(err)
		}
	}
	save(r.store, r.history)
	save(r.store, session.History{ID: "other-session", Jobs: []session.Job{
		{ID: "o", State: session.StateCompleted, WorktreePath: other},
		{ID: "integrating-job", State: session.StateIntegrating},
	}})
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("sub", 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir("sub")
	sub, err := session.OpenStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	save(sub, session.History{ID: "sub-session", Jobs: []session.Job{{ID: "s", State: session.StateCompleted, WorktreePath: elsewhere}}})
	if sub.WorktreesDir() != r.store.WorktreesDir() {
		t.Fatal("stores do not share worktrees", sub.WorktreesDir())
	}
	if _, err := r.command(t.Context(), "/clean"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{other, integrating, elsewhere} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("removed another session's worktree", err, r.log())
		}
	}
	for _, path := range []string{current, orphan} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("kept", path, err, r.log())
		}
	}
	if r.history.Jobs[0].WorktreePath != "" {
		t.Fatalf("job = %+v", r.history.Jobs[0])
	}
}

func TestWorktreeApplyFailurePreservesWriters(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory the user cannot write")
	}
	var root string
	arrive := barrier(3)
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		if err := arrive(); err != nil {
			return "", err
		}
		switch task {
		case "a":
			return "done", put(options.WorkDir, "base.txt", "a\n")
		case "b":
			return "done", errors.Join(put(options.WorkDir, "ro/f.txt", "b\n"), os.Chmod(filepath.Join(root, "ro"), 0500))
		default:
			return "", errors.Join(errors.New("boom"), put(options.WorkDir, "c.txt", "c\n"))
		}
	}, []string{"a", "b", "c"})
	commitFiles(t, map[string]string{"ro/f.txt": "f\n"})
	root, _ = os.Getwd()
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "ro"), 0700) })
	before, err := os.ReadFile("base.txt")
	if err != nil {
		t.Fatal(err)
	}
	r.run(t, "write")
	expectFile(t, "base.txt", string(before))
	expectFile(t, "ro/f.txt", "f\n")
	for _, task := range []string{"a", "b", "c"} {
		job := r.job(t, task)
		if job.WorktreePath == "" {
			t.Fatalf("job = %+v\n%s", job, r.log())
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(job.WorktreePath), filepath.Base(job.WorktreePath)+".keep")); err != nil {
			entries, _ := os.ReadDir(r.store.WorktreesDir())
			t.Fatal(err, entries)
		}
		r.expectPatch(t, job, "diff --git")
	}
	if !strings.Contains(r.returns[0], "Delegation is disabled") || !strings.Contains(r.returns[0], "not integrated (could not apply the merged changes)") {
		t.Fatal(r.returns)
	}
	r.expectWorktrees(t, 3)
}

func TestWorktreeSetupFailure(t *testing.T) {
	var launched atomic.Int32
	r := writerApp(t, func(context.Context, harness.Options, string) (string, error) {
		launched.Add(1)
		return "done", nil
	}, []string{"a", "b"})
	r.options.Mode = harness.ModeYolo
	commitFiles(t, map[string]string{".relay/worktree.json": `{"setup":"echo setup-broke > partial.txt && echo setup-output && exit 3"}`})
	r.run(t, "write")
	for _, task := range []string{"a", "b"} {
		job := r.job(t, task)
		if job.State != session.StateFailed || !strings.Contains(job.Error, "setup-output") || job.WorktreePath != "" {
			t.Fatalf("job = %+v\n%s", job, r.log())
		}
		r.expectPatch(t, job, "setup-broke")
	}
	if _, err := os.Lstat("partial.txt"); launched.Load() != 0 || !errors.Is(err, os.ErrNotExist) {
		t.Fatal(launched.Load(), err)
	}
	r.expectWorktrees(t, 0)
}

func TestWorktreeRetryKeepsPreservedWorktree(t *testing.T) {
	var mu sync.Mutex
	attempts := map[string]int{}
	r := writerApp(t, func(ctx context.Context, options harness.Options, task string) (string, error) {
		name := taskName(task)
		mu.Lock()
		defer mu.Unlock()
		if attempts[name]++; attempts[name] == 1 {
			nested := filepath.Join(options.WorkDir, "nested")
			_, initErr := testkit.RunGit(ctx, "init", nested)
			_, commitErr := testkit.RunGit(ctx, "-C", nested, "commit", "--allow-empty", "-m", "x")
			return "", errors.Join(&harness.Error{Kind: harness.KindQuota}, initErr, commitErr, put(options.WorkDir, name+".partial", "half\n"))
		}
		return "done", put(options.WorkDir, name+".txt", name+"\n")
	}, []string{"a", "b"})
	r.run(t, "write")
	before := r.job(t, "a")
	if before.State != session.StatePaused || before.WorktreePath == "" || before.PatchPath == "" {
		t.Fatalf("job = %+v\n%s", before, r.log())
	}
	r.run(t, "/retry alt/x")
	after := r.job(t, "a")
	if after.State != session.StateCompleted || after.WorktreePath != before.WorktreePath || after.PatchPath == "" {
		t.Fatalf("job = %+v\n%s", after, r.log())
	}
	expectFile(t, "a.txt", "a\n")
	r.expectWorktrees(t, 2)
}

func TestPublishJobsShowsOnlyActiveSubsessions(t *testing.T) {
	store := tempStore(t, false)
	var output strings.Builder
	var lastJobs []tui.JobView
	a := fakeApp(t, store, session.History{
		Jobs: []session.Job{
			{ID: "done", Harness: "fake", Model: "m", State: session.StateCompleted, Result: "ok", ConflictFiles: []string{"a.go"}, WorktreePath: "/wt/done", PatchPath: "/p/done.patch"},
			{ID: "fail", Harness: "fake", Model: "m", State: session.StateFailed, Error: "boom"},
			{ID: "cancel", Harness: "fake", Model: "m", State: session.StateCancelled},
			{ID: "pause", Harness: "fake", Model: "m", State: session.StatePaused},
			{ID: "q", Harness: "fake", Model: "m", State: session.StateQueued},
			{ID: "run", Harness: "fake", Model: "m", State: session.StateRunning},
			{ID: "int", Harness: "fake", Model: "m", State: session.StateIntegrating},
		},
	}, nil, nil)
	a.ui = tui.UI{
		Emit: captureUI(&output).Emit,
		Jobs: func(jobs []tui.JobView) { lastJobs = jobs },
	}
	a.publishJobs()
	var got []string
	for _, j := range lastJobs {
		got = append(got, j.ID+":"+j.State)
	}
	if !slices.Equal(got, []string{"q:queued", "run:running", "int:integrating"}) {
		t.Fatalf("published live jobs = %v, want [q:queued run:running int:integrating]", got)
	}
	if handled, err := a.command(t.Context(), "/jobs"); !handled || err != nil {
		t.Fatalf("/jobs = %v, %v", handled, err)
	}
	for _, want := range []string{"[done]", "Conflicts: a.go", "Preserved worktree: /wt/done", "Saved patch: /p/done.patch", "[fail]", "[run]"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("/jobs output missing %q:\n%s", want, output.String())
		}
	}
}

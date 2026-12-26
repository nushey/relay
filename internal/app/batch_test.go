package app

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestParallelReadFanOut(t *testing.T) {
	arrive := barrier(3)
	var a *parallelRun
	a = parallelApp(t, true, session.AccessRead, []string{"a", "b", "c"}, func(_ context.Context, options harness.Options, task string) (string, error) {
		if !options.ReadOnly {
			return "", errors.New("worker is not read-only")
		}
		options.Host.Activity(harness.ActivityEvent{ID: "t", Step: harness.Step{Kind: harness.StepTool, Detail: "read " + task}})
		options.Host.Progress("read " + task)
		if err := a.save(); err != nil {
			return "", err
		}
		return "done " + task, arrive()
	})
	a.run(t, "review")
	for _, task := range []string{"a", "b", "c"} {
		job := a.job(t, task)
		if job.State != session.StateCompleted || job.Result != "done "+task {
			t.Fatalf("job = %+v", job)
		}
		if len(a.returns) != 1 || !strings.Contains(a.returns[0], job.ID) {
			t.Fatalf("return prompt = %q", a.returns)
		}
	}
	if strings.Contains(a.log(), "drift") || strings.Contains(a.returns[0], "working tree changed") {
		t.Fatal(a.log())
	}
	saved, _, err := a.store.List()
	if err != nil || len(saved) != 1 || len(saved[0].Jobs) != 3 || slices.ContainsFunc(saved[0].Jobs, func(job session.Job) bool { return job.Result == "" }) {
		t.Fatalf("saved = %+v err=%v", saved, err)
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
		t.Fatalf("jobs = %+v", a.conversation.history.Jobs)
	}
	if len(a.returns) != 1 || !strings.Contains(a.returns[0], "Delegation is disabled") || !strings.Contains(a.log(), "read-only drift check skipped") {
		t.Fatalf("returns = %q log = %q", a.returns, a.log())
	}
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
		t.Fatalf("jobs = %+v\n%s", r.conversation.history.Jobs, r.log())
	}
	r.expectWorktrees(t, 0)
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
	r.prompter.ask = func(p tui.Prompt) string {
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

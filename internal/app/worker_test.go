package app

import (
	"cmp"
	"context"
	"errors"
	"github.com/nushey/relay/internal/harness/harnesstest"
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

func TestRetryPausedSubagentWithPlainHandoff(t *testing.T) {
	store := tempStore(t, true)
	turns := 0
	var tasks []string
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		turns++
		if turns == 1 {
			_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "original task"})
			return "queued", err
		}
		return "done", nil
	}, func(resume, task string) (string, error) {
		tasks = append(tasks, task)
		if len(tasks) == 1 {
			if err := os.WriteFile("work.txt", []byte("half\n"), 0600); err != nil {
				return "", err
			}
			return "partial", harness.ErrQuota
		}
		return "finished", nil
	})
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if a.coord.Paused == nil || a.conversation.history.Jobs[0].State != session.StatePaused {
		t.Fatal("delegation not paused", a.conversation.history.Jobs)
	}
	id := a.conversation.history.Jobs[0].ID
	if err := a.chat(t.Context(), "/retry fake/n"); err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 || turns != 2 || a.coord.Paused != nil {
		t.Fatal(tasks, turns)
	}
	for _, want := range []string{"Relay handoff", "go", "work.txt", "original task"} {
		if !strings.Contains(tasks[1], want) {
			t.Fatalf("retry missing %q:\n%s", want, tasks[1])
		}
	}
	if len(a.conversation.history.Jobs) != 1 || a.conversation.history.Jobs[0].ID != id || a.conversation.history.Jobs[0].State != session.StateCompleted {
		t.Fatal(a.conversation.history.Jobs)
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
		t.Fatalf("jobs = %+v", a.conversation.history.Jobs)
	}
	if saved, _, _ = a.store.List(); len(saved[0].PausedJobs) != 1 {
		t.Fatalf("paused = %+v", saved[0].PausedJobs)
	}
	a.run(t, "/retry alt/x")
	if a.job(t, "a").State != session.StateCompleted || len(a.returns) != 1 || len(a.coord.Snapshot().PausedJobs) != 0 {
		t.Fatalf("jobs = %+v returns = %q", a.conversation.history.Jobs, a.returns)
	}
	for _, job := range a.conversation.history.Jobs {
		if !strings.Contains(a.returns[0], job.ID) {
			t.Fatalf("return prompt misses %s: %q", job.ID, a.returns[0])
		}
	}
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
		t.Fatalf("jobs = %+v", r.conversation.history.Jobs)
	}
	r.expectPatch(t, b, "b.partial")
	r.expectWorktrees(t, 0)
	r.run(t, "/retry "+b.ID+" alt/x")
	expectFile(t, "b.txt", "b\n")
	if dirs["b"] != "" || r.job(t, "b").State != session.StateCompleted || len(r.coord.Snapshot().PausedJobs) != 2 {
		t.Fatalf("single retry: dir = %q jobs = %+v", dirs["b"], r.conversation.history.Jobs)
	}
	r.run(t, "/retry alt/x")
	expectFile(t, "c.txt", "c\n")
	expectFile(t, "d.txt", "d\n")
	if dirs["c"] == "" || dirs["d"] == "" || len(r.returns) != 1 || strings.Contains(r.returns[0], "Delegation is disabled") {
		t.Fatalf("dirs = %v returns = %q", dirs, r.returns)
	}
	r.expectWorktrees(t, 0)
}

func TestWorkerReleasesItsOpeningContext(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var opened context.Context
	var during error
	a.subagent = func(ctx context.Context, _ harness.Options, _, model, _ string) (harness.Agent, error) {
		opened = ctx
		return &harnesstest.Agent{ModelName: model, OnTurn: func(context.Context, string) (string, error) {
			during = opened.Err()
			return "done", nil
		}}, nil
	}
	a.modes.turn = t.Context()
	if _, _, err := a.worker(t.Context(), session.Job{ID: "j1", Harness: "fake", Model: "m", Access: session.AccessRead}, "task", nil); err != nil {
		t.Fatal(err)
	}
	if during != nil || opened.Err() == nil {
		t.Fatalf("during the turn: %v, after the job: %v", during, opened.Err())
	}
}

type closeWaitingAgent struct {
	*harnesstest.Agent
	wait func()
}

func (a closeWaitingAgent) Close() {
	a.wait()
	a.Agent.Close()
}

func within(t *testing.T, signal <-chan struct{}, failure string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Error(failure)
	}
}

func TestDeadWorkerEndsItsOpenPrompt(t *testing.T) {
	for name, request := range map[string]func(harness.Host) bool{
		"approval": func(h harness.Host) bool {
			return h.Approve(harness.Permission{Action: "run a command", Detail: "git push", Grant: "git push"})
		},
		"question": func(h harness.Host) bool {
			_, ok := h.Ask([]harness.Question{{ID: "q", Text: "Continue?"}})
			return ok
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := parallelApp(t, false, session.AccessRead, []string{"a"}, nil)
			shown, answer, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
			allowed := false
			a.prompter.ask = func(p tui.Prompt) string {
				close(shown)
				select {
				case <-p.Ctx.Done():
				case <-answer:
				}
				return ""
			}
			a.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
				return closeWaitingAgent{&harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(context.Context, string) (string, error) {
					go func() {
						allowed = request(options.Host)
						close(returned)
					}()
					<-shown
					return "", errors.New("CLI died")
				}}, func() {
					within(t, returned, "the job waits for an answer to a dead worker's prompt")
					close(answer)
					<-returned
				}}, nil
			}
			a.run(t, "review")
			if job := a.job(t, "a"); allowed || job.State != session.StateFailed || job.Error != "CLI died" || job.Denied != nil {
				t.Fatalf("allowed = %t job = %+v", allowed, job)
			}
		})
	}
}

func TestDeadWorkerWithdrawsItsQueuedPrompt(t *testing.T) {
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b"}, nil)
	shown, closed := make(chan struct{}), make(chan struct{})
	var asked []string
	permission := func(name string) harness.Permission {
		return harness.Permission{Action: "run a command", Detail: name, Grant: name}
	}
	a.prompter.ask = func(p tui.Prompt) string {
		asked = append(asked, p.Detail)
		if p.Detail != "a" {
			return "n"
		}
		close(shown)
		within(t, closed, "the dead worker waits behind another worker's prompt")
		return "s"
	}
	a.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
		returned := make(chan struct{})
		dead := false
		agent := &harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(_ context.Context, task string) (string, error) {
			if taskName(task) == "a" {
				if !options.Host.Approve(permission("a")) {
					return "", errors.New("other worker's prompt refused")
				}
				return "done", nil
			}
			<-shown
			dead = true
			go func() {
				options.Host.Approve(permission("b"))
				close(returned)
			}()
			return "", errors.New("CLI died")
		}}
		return closeWaitingAgent{agent, func() {
			if dead {
				<-returned
				close(closed)
			}
		}}, nil
	}
	a.run(t, "review")
	if a.job(t, "a").State != session.StateCompleted || a.job(t, "b").State != session.StateFailed || a.job(t, "b").Denied != nil {
		t.Fatalf("jobs = %+v", a.conversation.history.Jobs)
	}
	if !slices.Equal(asked, []string{"a"}) {
		t.Fatalf("asked = %q", asked)
	}
}

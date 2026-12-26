package session

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeHooks struct {
	prepare   func([]Job) (BatchPlan, error)
	run       func(context.Context, Job, string) (string, string, error)
	integrate func(context.Context, []Job) (BatchOutcome, error)
}

func (f fakeHooks) Prepare(_ context.Context, jobs []Job) (BatchPlan, error) {
	if f.prepare == nil {
		return BatchPlan{}, nil
	}
	return f.prepare(jobs)
}

func (f fakeHooks) Run(ctx context.Context, _ BatchPlan, job Job, task string) (string, string, error) {
	return f.run(ctx, job, task)
}

func (f fakeHooks) Integrate(ctx context.Context, _ BatchPlan, jobs []Job) (BatchOutcome, error) {
	if f.integrate == nil {
		return BatchOutcome{}, nil
	}
	return f.integrate(ctx, jobs)
}

func delegateAll(t *testing.T, c *Coordinator, requests ...Request) []string {
	t.Helper()
	var ids []string
	for _, r := range requests {
		r.Model = "one"
		job, err := c.Delegate(r)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, job.ID)
	}
	return ids
}

func TestBatchRunsConcurrentlyAndReportsEveryJob(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	started, release := make(chan string, 6), make(chan struct{})
	c.Hooks = fakeHooks{run: func(_ context.Context, job Job, _ string) (string, string, error) {
		started <- job.ID
		<-release
		return "ok", job.Model, nil
	}}
	var ids []string
	turns := 0
	turn := func(_ context.Context, text string) (string, error) {
		turns++
		if turns == 1 {
			r := Request{Task: "t", Access: AccessRead}
			ids = delegateAll(t, c, r, r, r, r, r, r)
			return "", nil
		}
		for _, id := range ids {
			if !strings.Contains(text, id+" · a/one · read · completed") {
				t.Error(text)
			}
		}
		return "done", nil
	}
	go func() {
		for range workerLimit {
			<-started
		}
		if len(started) != 0 {
			t.Error("worker limit exceeded")
		}
		close(release)
	}()
	shown := 0
	if answer, err := c.Chat(t.Context(), "go", turn, nil, func(Job) { shown++ }); err != nil || answer != "done" || turns != 2 || shown != 12 || c.Batch != nil {
		t.Fatal(answer, err, turns, shown, c.Batch)
	}
}

func TestIsolatedWritersIntegrate(t *testing.T) {
	for name, test := range map[string]struct {
		integrate func([]Job) (BatchOutcome, error)
		state     JobState
		allowed   bool
	}{
		"clean": {func(jobs []Job) (BatchOutcome, error) {
			jobs[0].State = StateCompleted
			return BatchOutcome{Jobs: jobs, Warning: "DRIFT"}, nil
		}, StateCompleted, true},
		"conflict": {func(jobs []Job) (BatchOutcome, error) {
			jobs[0].State, jobs[0].ConflictFiles, jobs[0].WorktreePath = StateCompleted, []string{"a file"}, "wt"
			return BatchOutcome{Jobs: jobs}, nil
		}, StateCompleted, false},
		"error": {func([]Job) (BatchOutcome, error) { return BatchOutcome{}, errors.New("apply") }, StateFailed, false},
	} {
		t.Run(name, func(t *testing.T) {
			c := New(map[string][]string{"a": {"one"}})
			c.WorktreesSupported = true
			c.Hooks = fakeHooks{
				prepare: func([]Job) (BatchPlan, error) { return BatchPlan{Isolated: true}, nil },
				run:     func(context.Context, Job, string) (string, string, error) { return "ok", "", nil },
				integrate: func(_ context.Context, jobs []Job) (BatchOutcome, error) {
					if jobs[0].State != StateIntegrating {
						t.Error(jobs[0].State)
					}
					return test.integrate(jobs)
				},
			}
			var ids []string
			turns := 0
			turn := func(_ context.Context, text string) (string, error) {
				turns++
				if turns == 1 {
					ids = delegateAll(t, c, Request{Task: "t"})
					return "", nil
				}
				if strings.Contains(text, "disabled") == test.allowed || name == "clean" && !strings.Contains(text, "DRIFT") {
					t.Error(text)
				}
				return "", ErrPrincipal
			}
			if _, err := c.Chat(t.Context(), "go", turn, nil, func(Job) {}); !errors.Is(err, ErrPrincipal) {
				t.Fatal(err)
			}
			if job, _ := c.Lookup(ids[0]); job.State != test.state {
				t.Fatal(job)
			}
			saved := c.Snapshot()
			if saved.Principal.DelegationAllowed != test.allowed || len(saved.Principal.Batch) != 1 {
				t.Fatal(saved.Principal)
			}
			c.Restore(&History{Principal: saved.Principal})
			_, err := c.Resume(t.Context(), func(context.Context, string) (string, error) {
				if _, err := c.Delegate(Request{Task: "next", Model: "one"}); (err == nil) != test.allowed {
					t.Error(err)
				}
				return "", errors.New("stop")
			}, nil, func(Job) {})
			if err == nil {
				t.Fatal("expected stop")
			}
		})
	}
}

func TestPartialFailureDisablesDelegation(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.Hooks = fakeHooks{run: func(_ context.Context, job Job, task string) (string, string, error) {
		if task == "bad" {
			return "", "", errors.New("broken")
		}
		return "ok", "", nil
	}}
	turns := 0
	turn := func(_ context.Context, text string) (string, error) {
		turns++
		if turns == 1 {
			delegateAll(t, c, Request{Task: "bad", Access: AccessRead}, Request{Task: "good", Access: AccessRead})
			return "", nil
		}
		if _, err := c.Delegate(Request{Task: "x", Model: "one"}); err == nil || !strings.Contains(text, "failed") || !strings.Contains(text, "completed") {
			t.Error(text, err)
		}
		return "", nil
	}
	if _, err := c.Chat(t.Context(), "go", turn, nil, func(Job) {}); err != nil || turns != 2 {
		t.Fatal(err, turns)
	}
}

func TestPartialQuotaKeepsBatchOpen(t *testing.T) {
	for _, one := range []bool{true, false} {
		c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
		integrated := 0
		c.Hooks = fakeHooks{
			run: func(_ context.Context, job Job, task string) (string, string, error) {
				if job.Harness == "a" && task != "fine" {
					return "", "", ErrQuota
				}
				return "ok", "", nil
			},
			integrate: func(context.Context, []Job) (BatchOutcome, error) {
				integrated++
				return BatchOutcome{}, nil
			},
		}
		var ids []string
		var returned string
		turn := func(_ context.Context, text string) (string, error) {
			if ids == nil {
				r := Request{Task: "stuck", Access: AccessRead}
				ids = delegateAll(t, c, r, r, Request{Task: "fine", Access: AccessRead})
			} else {
				returned = text
			}
			return "", nil
		}
		show := func(Job) {}
		if _, err := c.Chat(t.Context(), "go", turn, nil, show); !errors.Is(err, ErrQuota) || integrated != 1 {
			t.Fatal(err, integrated)
		}
		saved := c.Snapshot()
		if len(saved.PausedJobs) != 2 || len(saved.Batch) != 3 || saved.Paused == nil {
			t.Fatal(saved)
		}
		c.Restore(&History{PausedJobs: saved.PausedJobs, Batch: saved.Batch})
		if _, err := c.RetryJob(t.Context(), "nope", "b/two", History{}, turn, nil, show); err == nil {
			t.Fatal("unknown job retried")
		}
		if one {
			if _, err := c.RetryJob(t.Context(), ids[1], "b/two", History{}, turn, nil, show); !errors.Is(err, ErrQuota) || returned != "" || len(c.PausedJobs) != 1 || c.Paused.Job != ids[0] {
				t.Fatal(err, returned, c.PausedJobs)
			}
		}
		if _, err := c.RetryJob(t.Context(), "", "b/two", History{}, turn, nil, show); err != nil || c.Paused != nil || c.Batch != nil {
			t.Fatal(err, c.Paused, c.Batch)
		}
		for _, id := range ids {
			if !strings.Contains(returned, id) {
				t.Fatal(returned)
			}
		}
	}
}

func TestBatchCancellation(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.WorktreesSupported = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var final []Job
	started := make(chan struct{}, 8)
	c.Hooks = fakeHooks{
		prepare: func([]Job) (BatchPlan, error) { return BatchPlan{Isolated: true}, nil },
		run: func(ctx context.Context, _ Job, _ string) (string, string, error) {
			started <- struct{}{}
			<-ctx.Done()
			return "partial", "", ctx.Err()
		},
		integrate: func(ctx context.Context, jobs []Job) (BatchOutcome, error) {
			final = jobs
			return BatchOutcome{}, ctx.Err()
		},
	}
	go func() {
		for range workerLimit {
			<-started
		}
		cancel()
	}()
	turns := 0
	turn := func(context.Context, string) (string, error) {
		turns++
		r := Request{Task: "t"}
		delegateAll(t, c, r, r, r, r, r, r)
		return "", nil
	}
	if _, err := c.Chat(ctx, "go", turn, nil, func(Job) {}); !errors.Is(err, context.Canceled) || turns != 1 || len(final) != 6 || c.Batch != nil {
		t.Fatal(err, turns, len(final), c.Batch)
	}
	for _, job := range final {
		if job.State != StateCancelled {
			t.Fatal(job)
		}
	}
}

func TestPrepareFailureFailsBatch(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.Hooks = fakeHooks{prepare: func([]Job) (BatchPlan, error) { return BatchPlan{}, errors.New("no snapshot") }}
	var id string
	turn := func(context.Context, string) (string, error) {
		if id == "" {
			id = delegateAll(t, c, Request{Task: "t"})[0]
		}
		return "", nil
	}
	if _, err := c.Chat(t.Context(), "go", turn, nil, func(Job) {}); err != nil {
		t.Fatal(err)
	}
	if job, _ := c.Lookup(id); job.State != StateFailed || job.Error != "no snapshot" {
		t.Fatal(job)
	}
}

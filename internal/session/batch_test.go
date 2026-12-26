package session

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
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

func TestQuotaPauseRecordsWriterIsolation(t *testing.T) {
	for _, isolated := range []bool{false, true} {
		c := New(map[string][]string{"a": {"one"}})
		c.WorktreesSupported = true
		c.Hooks = fakeHooks{
			prepare: func([]Job) (BatchPlan, error) { return BatchPlan{Isolated: isolated}, nil },
			run:     func(context.Context, Job, string) (string, string, error) { return "", "", ErrQuota },
		}
		turn := func(context.Context, string) (string, error) {
			delegateAll(t, c, Request{Task: "default"}, Request{Task: "write", Access: AccessWrite}, Request{Task: "read", Access: AccessRead})
			return "", nil
		}
		if _, err := c.Chat(t.Context(), "go", turn, nil, func(Job) {}); !errors.Is(err, ErrQuota) {
			t.Fatal(err)
		}
		paused := c.Snapshot().PausedJobs
		if len(paused) != 3 {
			t.Fatal(paused)
		}
		for _, pause := range paused {
			if want := isolated && pause.Input != "read"; len(pause.Attempts) != 1 || pause.Attempts[0].Isolated != want {
				t.Fatalf("isolated=%t %s: %+v", isolated, pause.Input, pause.Attempts)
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

func TestCancelOnePausedJobThenRetrySibling(t *testing.T) {
	for _, restore := range []bool{false, true} {
		c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
		var mu sync.Mutex
		var ran, inputs, ids []string
		c.Hooks = fakeHooks{run: func(_ context.Context, job Job, _ string) (string, string, error) {
			mu.Lock()
			defer mu.Unlock()
			ran = append(ran, job.ID)
			if job.Harness == "a" && job.Task != "fine" {
				return "partial", "", ErrQuota
			}
			return "ok", "", nil
		}}
		turn := func(_ context.Context, text string) (string, error) {
			inputs = append(inputs, text)
			if ids == nil {
				r := Request{Task: "stuck", Access: AccessRead}
				ids = delegateAll(t, c, r, r, Request{Task: "fine", Access: AccessRead})
			}
			return "", nil
		}
		if _, err := c.Chat(t.Context(), "go", turn, nil, func(Job) {}); !errors.Is(err, ErrQuota) {
			t.Fatal(err)
		}
		stuck, _ := c.Lookup(ids[0])
		stuck.PatchPath, stuck.WorktreePath, stuck.ConflictFiles = "patch", "wt", []string{"f"}
		c.Amend(stuck)
		sibling, _ := c.Lookup(ids[2])
		cancelled, _, err := c.CancelJobs(ids[0])
		want := stuck
		want.State = StateCancelled
		if err != nil || !reflect.DeepEqual(cancelled, []Job{want}) {
			t.Fatal(cancelled, err)
		}
		if job, _ := c.Lookup(ids[2]); !reflect.DeepEqual(job, sibling) {
			t.Fatal(job)
		}
		s := c.Snapshot()
		if len(s.PausedJobs) != 1 || s.PausedJobs[0].Job != ids[1] || s.Paused.Job != ids[1] || !slices.Equal(s.Batch, ids) || len(inputs) != 1 || len(ran) != 3 {
			t.Fatal(s, inputs, ran)
		}
		if _, _, err := c.CancelJobs(ids[0]); err == nil || !strings.Contains(err.Error(), ids[0]) {
			t.Fatal(err)
		}
		if restore {
			hooks := c.Hooks
			c = reload(c, History{})
			c.Hooks = hooks
		}
		ran = nil
		if _, err := c.RetryJob(t.Context(), ids[1], "b/two", History{}, turn, nil, func(Job) {}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ran, []string{ids[1]}) || len(inputs) != 2 || c.IsPaused() || c.Batch != nil {
			t.Fatal(ran, inputs, c.Batch)
		}
		for _, line := range []string{ids[0] + " · a/one · read · cancelled · conflicts: f", ids[1] + " · b/two · read · completed", ids[2] + " · a/one · read · completed", "Delegation is disabled"} {
			if !strings.Contains(inputs[1], line) {
				t.Fatalf("missing %q:\n%s", line, inputs[1])
			}
		}
	}
}

func TestCancelAllPausedJobsReturnsToChat(t *testing.T) {
	for _, each := range []bool{false, true} {
		c := New(map[string][]string{"a": {"one"}})
		var mu sync.Mutex
		runs, integrated := 0, 0
		c.Hooks = fakeHooks{
			run: func(context.Context, Job, string) (string, string, error) {
				mu.Lock()
				defer mu.Unlock()
				runs++
				return "", "", ErrQuota
			},
			integrate: func(context.Context, []Job) (BatchOutcome, error) {
				integrated++
				return BatchOutcome{Warning: "DRIFT"}, errors.New("apply")
			},
		}
		var inputs, ids []string
		turn := func(_ context.Context, text string) (string, error) {
			inputs = append(inputs, text)
			if ids == nil {
				r := Request{Task: "stuck", Access: AccessRead}
				ids = delegateAll(t, c, r, r)
			}
			return "answer", nil
		}
		if _, err := c.Chat(t.Context(), "go", turn, nil, func(Job) {}); !errors.Is(err, ErrQuota) {
			t.Fatal(err)
		}
		targets := []string{""}
		if each {
			targets = ids
		}
		var cancelled []string
		for _, target := range targets {
			jobs, _, err := c.CancelJobs(target)
			if err != nil {
				t.Fatal(err)
			}
			for _, job := range jobs {
				if job.State != StateCancelled {
					t.Fatal(job)
				}
				cancelled = append(cancelled, job.ID)
			}
		}
		s := c.Snapshot()
		if !slices.Equal(slices.Sorted(slices.Values(cancelled)), slices.Sorted(slices.Values(ids))) || s.Paused != nil || len(s.PausedJobs) != 0 || s.Batch != nil || c.warnings != nil || c.blocked || len(inputs) != 1 || runs != 2 || integrated != 1 {
			t.Fatal(cancelled, s, c.warnings, c.blocked, inputs, runs, integrated)
		}
		if _, _, err := c.CancelJobs(""); err == nil {
			t.Fatal("cancelled without a pause")
		}
		for _, next := range []*Coordinator{reload(c, History{}), c} {
			inputs = inputs[:1]
			if answer, err := next.Chat(t.Context(), "new", turn, nil, func(Job) {}); err != nil || answer != "answer" || !slices.Equal(inputs, []string{"go", "new"}) || runs != 2 {
				t.Fatal(answer, err, inputs, runs)
			}
		}
	}
}

func TestUndoCancelJobsRestoresTheOpenBatch(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	history := History{
		Jobs: []Job{
			{ID: "first", Harness: "a", Model: "one", State: StatePaused},
			{ID: "second", Harness: "a", Model: "one", State: StatePaused},
		},
		PausedJobs: []Pause{{Job: "first"}, {Job: "second"}},
		Batch:      []string{"first", "second"},
		Handoff:    "waiting",
	}
	c.Restore(&history)
	c.warnings, c.blocked = []string{"DRIFT"}, true
	before := c.Snapshot()
	for _, id := range []string{"first", ""} {
		_, undo, err := c.CancelJobs(id)
		if err != nil {
			t.Fatal(err)
		}
		c.RefreshHandoff(history)
		undo()
		if s := c.Snapshot(); !reflect.DeepEqual(s, before) || !slices.Equal(c.warnings, []string{"DRIFT"}) || !c.blocked {
			t.Fatal(s, c.warnings, c.blocked)
		}
	}
	if jobs, _, err := c.CancelJobs(""); err != nil || len(jobs) != 2 || c.Batch != nil || c.warnings != nil || c.blocked {
		t.Fatal(jobs, err, c.Batch, c.warnings, c.blocked)
	}
}

func TestCancelJobsFromLegacyPause(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	history := History{
		Jobs:   []Job{{ID: "job", Harness: "a", Model: "one", Task: "x", State: StatePaused}},
		Paused: &Pause{Input: "x", Job: "job"},
	}
	history.Handoff = Handoff(&history)
	c.Restore(&history)
	if _, _, err := c.CancelJobs("nope"); err == nil || !strings.Contains(err.Error(), "nope") || c.Paused == nil {
		t.Fatal(err, c.Paused)
	}
	if jobs, _, err := c.CancelJobs("job"); err != nil || len(jobs) != 1 || jobs[0].State != StateCancelled {
		t.Fatal(jobs, err)
	}
	c.RefreshHandoff(history)
	if s := c.Snapshot(); s.Paused != nil || len(s.PausedJobs) != 0 || s.Batch != nil || strings.Contains(s.Handoff, "Pending:") || !strings.Contains(s.Handoff, "job · a/one · cancelled") {
		t.Fatal(s)
	}
	var inputs []string
	turn := func(_ context.Context, text string) (string, error) {
		inputs = append(inputs, text)
		return "", nil
	}
	restored := reload(c, history)
	if _, err := restored.Chat(t.Context(), "new", turn, nil, func(Job) {}); err != nil || !slices.Equal(inputs, []string{c.Handoff + "\n\nnew"}) {
		t.Fatal(err, inputs)
	}
}

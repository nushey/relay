package session

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestResolveAndTargets(t *testing.T) {
	c := New(map[string][]string{"a": {"one", "two"}, "b": {"three", "one"}})
	for _, test := range []struct {
		in   Request
		want string
	}{
		{Request{Harness: "a", Model: "two"}, "a/two"},
		{Request{Model: "three"}, "b/three"},
		{Request{}, ""},
		{Request{Model: "missing"}, ""},
		{Request{Model: "one"}, ""},
	} {
		name, model, err := c.resolve(test.in)
		if (test.want == "") != (err != nil) || err == nil && name+"/"+model != test.want {
			t.Fatal(test, err, name, model)
		}
	}
	if name, model, err := c.Target("three"); err != nil || name != "b" || model != "three" {
		t.Fatal(name, model, err)
	}
	if _, _, err := c.Target("one"); err == nil {
		t.Fatal("ambiguous bare model accepted")
	}
}

func TestAliasesStayValidWithoutBeingListed(t *testing.T) {
	c := New(map[string][]string{"a": {"model-one"}, "b": {"two"}})
	c.Aliases = map[string][]string{"a": {"one"}}
	for _, value := range []string{"one", "a/one"} {
		if name, model, err := c.Target(value); err != nil || name != "a" || model != "one" {
			t.Fatal(value, name, model, err)
		}
	}
	if name, model, err := c.resolve(Request{Model: "one"}); err != nil || name != "a" || model != "one" {
		t.Fatal(name, model, err)
	}
	if name, model, err := c.resolve(Request{Harness: "a", Model: "one"}); err != nil || name != "a" || model != "one" {
		t.Fatal(name, model, err)
	}
	if len(c.Models()["a"]) != 1 || c.Available("b", "one") {
		t.Fatal(c.Models())
	}
}

func TestReset(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.Aliases = map[string][]string{"a": {"alias-one"}}
	c.jobs["j1"] = Job{ID: "j1", Harness: "a", Model: "one", State: StateCompleted}
	c.Paused = &Pause{Input: "paused", Job: "j1"}
	c.Principal = &Pause{Input: "principal", Job: "j1"}
	c.Handoff = "handoff"
	c.PausedJobs = []Pause{{Input: "paused", Job: "j1"}}
	c.Batch = []string{"j1"}
	c.queue = []string{"j1"}
	c.accepting = true

	c.busy = true
	if err := c.Reset(); err == nil {
		t.Fatal("reset succeeded while busy")
	}
	if _, err := c.Lookup("j1"); err != nil || c.Paused == nil || c.Principal == nil || c.Handoff != "handoff" || len(c.queue) != 1 || len(c.PausedJobs) != 1 || !c.accepting {
		t.Fatal("failed reset mutated coordinator state")
	}
	c.busy = false

	if err := c.Reset(); err != nil {
		t.Fatal(err)
	}
	if len(c.jobs) != 0 || c.Paused != nil || c.Principal != nil || c.Handoff != "" || c.queue != nil || c.PausedJobs != nil || c.Batch != nil || c.accepting {
		t.Fatalf("reset left state: jobs=%v paused=%v principal=%v handoff=%q queue=%v accepting=%v", c.jobs, c.Paused, c.Principal, c.Handoff, c.queue, c.accepting)
	}
	if _, err := c.Lookup("j1"); err == nil {
		t.Fatal("reset kept old job")
	}
	if len(c.Models()["a"]) != 1 {
		t.Fatalf("reset cleared models: %v", c.Models())
	}
	if name, model, err := c.Target("alias-one"); err != nil || name != "a" || model != "alias-one" {
		t.Fatalf("reset cleared aliases: %s/%s %v", name, model, err)
	}
}

func TestQuotaRequiresExplicitResume(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
	turns, runs := 0, 0
	turn := func(ctx context.Context, text string) (string, error) {
		turns++
		if turns == 1 {
			_, err := c.Delegate(Request{Task: "goal", Context: "decision", Model: "one"})
			return "", err
		}
		return "finished", nil
	}
	worker := func(ctx context.Context, job Job, task string) (string, string, error) {
		runs++
		if runs == 1 {
			return "partial", job.Model, ErrQuota
		}
		if job.Harness != "b" || job.Model != "two" || !strings.Contains(task, "HANDOFF") || !strings.Contains(task, "goal") || !strings.Contains(task, "decision") {
			t.Fatal(job, task)
		}
		return "ok", job.Model, nil
	}
	show := func(Job) {}
	for range 2 {
		if _, err := c.Chat(t.Context(), "work", turn, worker, show); !errors.Is(err, ErrQuota) {
			t.Fatal(err)
		}
	}
	if _, err := c.Retry(t.Context(), "b/bad", "", turn, worker, show); err == nil || runs != 1 || turns != 1 {
		t.Fatal(err, runs, turns)
	}
	if _, err := c.Retry(t.Context(), "b/two", "HANDOFF", turn, worker, show); err != nil || runs != 2 || turns != 2 || c.Paused != nil {
		t.Fatal(err, runs, turns)
	}
}

func TestChainOfThreeDelegations(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	active, turns := 0, 0
	var ids, targets []string
	turn := func(ctx context.Context, text string) (string, error) {
		active++
		defer func() { active-- }()
		if active != 1 {
			t.Fatal("overlap")
		}
		turns++
		if turns > 1 {
			id := ids[len(ids)-1]
			if !strings.Contains(text, id) || !strings.Contains(text, "completed") {
				t.Fatal(text)
			}
			for range 2 {
				job, err := c.Lookup(id)
				if err != nil || job.Result != "result "+id {
					t.Fatal(job, err)
				}
			}
		}
		if turns > 3 {
			return "summary", nil
		}
		job, err := c.Delegate(Request{Task: "step", Model: "one"})
		if err != nil {
			return "", err
		}
		if _, err := c.Delegate(Request{Task: "again", Model: "one"}); err == nil {
			t.Fatal("second pending delegation accepted")
		}
		ids = append(ids, job.ID)
		return "queued", nil
	}
	worker := func(ctx context.Context, job Job, task string) (string, string, error) {
		active++
		defer func() { active-- }()
		if active != 1 {
			t.Fatal("overlap")
		}
		targets = append(targets, job.Harness+"/"+job.Model)
		return "result " + ids[len(ids)-1], job.Model, nil
	}
	var shown []string
	answer, err := c.Chat(t.Context(), "go", turn, worker, func(j Job) { shown = append(shown, j.ID+":"+string(j.State)) })
	if err != nil || answer != "summary" || turns != 4 || len(ids) != 3 || ids[0] == ids[1] || ids[1] == ids[2] {
		t.Fatal(answer, err, turns, ids)
	}
	if strings.Join(targets, ",") != "a/one,a/one,a/one" {
		t.Fatal(targets)
	}
	var want []string
	for _, id := range ids {
		want = append(want, id+":running", id+":completed")
	}
	if strings.Join(shown, ",") != strings.Join(want, ",") {
		t.Fatal(shown)
	}
	if _, err := c.Delegate(Request{Task: "late", Model: "one"}); err == nil {
		t.Fatal("delegation accepted outside a turn")
	}
}

func TestFailedDelegationStopsChain(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	turns, runs := 0, 0
	turn := func(ctx context.Context, text string) (string, error) {
		turns++
		_, err := c.Delegate(Request{Task: "step", Model: "one"})
		if turns == 1 {
			return "", err
		}
		if err == nil || !strings.Contains(text, "failed") || !strings.Contains(text, "disabled") {
			t.Fatal(text, err)
		}
		return "stopped", nil
	}
	worker := func(ctx context.Context, job Job, task string) (string, string, error) {
		runs++
		return "", job.Model, errors.New("broken")
	}
	if answer, err := c.Chat(t.Context(), "go", turn, worker, func(Job) {}); err != nil || answer != "stopped" || turns != 2 || runs != 1 {
		t.Fatal(answer, err, turns, runs)
	}
}

func TestCancellationStopsChain(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	turns, runs := 0, 0
	turn := func(ctx context.Context, text string) (string, error) {
		turns++
		if _, err := c.Delegate(Request{Task: "step", Model: "one"}); err != nil {
			t.Fatal(err)
		}
		if turns == 2 {
			cancel()
		}
		return "", nil
	}
	worker := func(ctx context.Context, job Job, task string) (string, string, error) {
		runs++
		return "ok", job.Model, nil
	}
	var last Job
	if _, err := c.Chat(ctx, "go", turn, worker, func(j Job) { last = j }); !errors.Is(err, context.Canceled) || turns != 2 || runs != 1 || last.State != StateCancelled {
		t.Fatal(err, turns, runs, last)
	}
}

func TestCancelledDelegationDoesNotRestartOrchestrator(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.Handoff = "earlier work"
	ctx, cancel := context.WithCancel(t.Context())
	turns := 0
	turn := func(context.Context, string) (string, error) {
		turns++
		if turns == 1 {
			_, err := c.Delegate(Request{Task: "step", Model: "one"})
			return "", err
		}
		return "next", nil
	}
	worker := func(ctx context.Context, job Job, task string) (string, string, error) {
		cancel()
		return "partial", job.Model, ctx.Err()
	}
	var last Job
	if _, err := c.Chat(ctx, "go", turn, worker, func(j Job) { last = j }); !errors.Is(err, context.Canceled) || turns != 1 {
		t.Fatal(err, turns)
	}
	if last.State != StateCancelled || last.Result != "partial" || last.Error != "" {
		t.Fatalf("job = %+v", last)
	}
	if answer, err := c.Chat(t.Context(), "continue", turn, worker, func(Job) {}); err != nil || answer != "next" {
		t.Fatal(answer, err)
	}
	c.Handoff = "earlier work"
	ctx, cancel = context.WithCancel(t.Context())
	stopped := func(ctx context.Context, _ string) (string, error) {
		cancel()
		return "", ctx.Err()
	}
	if _, err := c.Chat(ctx, "go", stopped, worker, func(Job) {}); !errors.Is(err, context.Canceled) || c.Handoff == "" {
		t.Fatal("cancelled turn dropped the handoff", err)
	}
}

func TestQuotaPausesChainAndRetryContinues(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
	turns, runs := 0, 0
	var targets []string
	turn := func(ctx context.Context, text string) (string, error) {
		turns++
		if turns <= 3 {
			_, err := c.Delegate(Request{Task: "step", Model: "one"})
			return "", err
		}
		return "done", nil
	}
	worker := func(ctx context.Context, job Job, task string) (string, string, error) {
		runs++
		targets = append(targets, job.Harness+"/"+job.Model)
		if runs == 2 {
			return "partial", job.Model, ErrQuota
		}
		return "ok", job.Model, nil
	}
	if _, err := c.Chat(t.Context(), "go", turn, worker, func(Job) {}); !errors.Is(err, ErrQuota) || turns != 2 || runs != 2 {
		t.Fatal(err, turns, runs)
	}
	if answer, err := c.Retry(t.Context(), "b/two", "", turn, worker, func(Job) {}); err != nil || answer != "done" || turns != 4 || runs != 4 || c.Paused != nil {
		t.Fatal(answer, err, turns, runs)
	}
	if strings.Join(targets, ",") != "a/one,a/one,b/two,a/one" {
		t.Fatal(targets)
	}
}

func TestPlainResultReturnedWithoutSentinels(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	var id string
	turns := 0
	turn := func(ctx context.Context, text string) (string, error) {
		turns++
		if turns == 1 {
			job, err := c.Delegate(Request{Task: "check", Model: "one"})
			id = job.ID
			return "queued", err
		}
		if !strings.Contains(text, id) || !strings.Contains(text, "completed") {
			t.Fatal(text)
		}
		return "summary", nil
	}
	worker := func(ctx context.Context, job Job, task string) (string, string, error) {
		if strings.Contains(task, "RELAY_QUESTION:") || strings.Contains(task, "RELAY_BLOCKED:") {
			t.Fatalf("unexpected sentinel instructions in task: %q", task)
		}
		return "RELAY_QUESTION: which file?", job.Model, nil
	}
	answer, err := c.Chat(t.Context(), "go", turn, worker, func(Job) {})
	if err != nil || answer != "summary" {
		t.Fatal(answer, err)
	}
	job, err := c.Lookup(id)
	if err != nil || job.State != StateCompleted || job.Result != "RELAY_QUESTION: which file?" {
		t.Fatal(job, err)
	}
}

func TestPrincipalQuotaOnFirstTurn(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.Handoff = "HANDOFF"
	var inputs []string
	quota := true
	turn := func(ctx context.Context, text string) (string, error) {
		inputs = append(inputs, text)
		if quota {
			return "", ErrPrincipal
		}
		return "done", nil
	}
	worker := func(ctx context.Context, job Job, task string) (string, string, error) {
		t.Fatal("no delegation expected")
		return "", "", nil
	}
	if _, err := c.Chat(t.Context(), "go", turn, worker, func(Job) {}); !errors.Is(err, ErrPrincipal) || c.Principal == nil || c.Principal.Input != "go" || c.Principal.Job != "" || c.Handoff != "HANDOFF" {
		t.Fatal(err, c.Principal, c.Handoff)
	}
	if _, err := c.Chat(t.Context(), "other", turn, worker, func(Job) {}); !errors.Is(err, ErrPrincipal) || len(inputs) != 1 {
		t.Fatal("paused orchestrator received a new message", err, inputs)
	}
	if _, err := c.Resume(t.Context(), turn, worker, func(Job) {}); !errors.Is(err, ErrPrincipal) || len(inputs) != 2 || inputs[1] != "HANDOFF\n\ngo" {
		t.Fatal(err, inputs)
	}
	quota = false
	if answer, err := c.Resume(t.Context(), turn, worker, func(Job) {}); err != nil || answer != "done" || inputs[2] != "HANDOFF\n\ngo" || c.Principal != nil || c.Handoff != "" {
		t.Fatal(answer, err, inputs, c.Principal, c.Handoff)
	}
	if _, err := c.Resume(t.Context(), turn, worker, func(Job) {}); err == nil || len(inputs) != 3 {
		t.Fatal("resumed without a pause", err)
	}
}

func TestPrincipalQuotaOnReturnTurn(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	runs := 0
	var inputs []string
	turn := func(ctx context.Context, text string) (string, error) {
		inputs = append(inputs, text)
		switch len(inputs) {
		case 1:
			_, err := c.Delegate(Request{Task: "step", Model: "one"})
			return "", err
		case 2:
			return "", ErrPrincipal
		case 3:
			_, err := c.Delegate(Request{Task: "next", Model: "one"})
			return "", err
		}
		return "done", nil
	}
	worker := func(ctx context.Context, job Job, task string) (string, string, error) {
		runs++
		return "result " + job.Task, job.Model, nil
	}
	var jobs []Job
	show := func(j Job) { jobs = append(jobs, j) }
	if _, err := c.Chat(t.Context(), "go", turn, worker, show); !errors.Is(err, ErrPrincipal) || runs != 1 || c.Principal == nil {
		t.Fatal(err, runs, c.Principal)
	}
	id := jobs[len(jobs)-1].ID
	if c.Principal.Job != id || c.Principal.Input != inputs[1] || !strings.Contains(inputs[1], id) {
		t.Fatal(c.Principal, inputs)
	}
	c.Handoff = "HANDOFF"
	if answer, err := c.Resume(t.Context(), turn, worker, show); err != nil || answer != "done" || runs != 2 {
		t.Fatal(answer, err, runs)
	}
	if inputs[2] != "HANDOFF\n\n"+inputs[1] || strings.Contains(inputs[3], "HANDOFF") || c.Principal != nil {
		t.Fatal("completed delegation was not returned once with the handoff", inputs)
	}
	if job, _ := c.Lookup(id); job.State != StateCompleted || job.Result != "result step" {
		t.Fatal(job)
	}
}

func TestFailedTurnKeepsHandoff(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.Handoff = "HANDOFF"
	var inputs []string
	fail := errors.New("boom")
	turn := func(_ context.Context, text string) (string, error) {
		inputs = append(inputs, text)
		return "", fail
	}
	worker := func(context.Context, Job, string) (string, string, error) { return "", "", nil }
	if _, err := c.Chat(t.Context(), "go", turn, worker, func(Job) {}); !errors.Is(err, fail) || c.Handoff != "HANDOFF" {
		t.Fatal(err, c.Handoff)
	}
	fail = nil
	if _, err := c.Chat(t.Context(), "again", turn, worker, func(Job) {}); err != nil || inputs[1] != "HANDOFF\n\nagain" || c.Handoff != "" {
		t.Fatal(err, inputs, c.Handoff)
	}
}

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

func TestDelegateValidation(t *testing.T) {
	read, write := Request{Task: "t", Model: "one", Access: AccessRead}, Request{Task: "t", Model: "one"}
	for name, test := range map[string]struct {
		worktrees bool
		queued    []Request
		next      Request
		ok        bool
	}{
		"invalid access":         {next: Request{Task: "t", Model: "one", Access: "admin"}},
		"reads":                  {queued: []Request{read}, next: read, ok: true},
		"two writers":            {queued: []Request{write}, next: write},
		"read then write":        {queued: []Request{read}, next: write},
		"write then read":        {queued: []Request{write}, next: read},
		"worktrees mix":          {worktrees: true, queued: []Request{write, read}, next: write, ok: true},
		"ninth":                  {queued: []Request{read, read, read, read, read, read, read, read}, next: read},
		"default access written": {next: write, ok: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := New(map[string][]string{"a": {"one"}})
			c.WorktreesSupported, c.accepting = test.worktrees, true
			for _, r := range test.queued {
				if _, err := c.Delegate(r); err != nil {
					t.Fatal(err)
				}
			}
			job, err := c.Delegate(test.next)
			if (err == nil) != test.ok || test.ok && job.Access == "" {
				t.Fatal(job, err)
			}
		})
	}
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
		if _, err := c.RetryJob(t.Context(), "nope", "b/two", "", turn, nil, show); err == nil {
			t.Fatal("unknown job retried")
		}
		if one {
			if _, err := c.RetryJob(t.Context(), ids[1], "b/two", "", turn, nil, show); !errors.Is(err, ErrQuota) || returned != "" || len(c.PausedJobs) != 1 || c.Paused.Job != ids[0] {
				t.Fatal(err, returned, c.PausedJobs)
			}
		}
		if _, err := c.Retry(t.Context(), "b/two", "", turn, nil, show); err != nil || c.Paused != nil || c.Batch != nil {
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

func TestRetryKeepsPreservedPaths(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
	c.Restore(&History{
		Jobs:       []Job{{ID: "job", Harness: "a", Model: "one", Task: "x", State: StatePaused, ConflictFiles: []string{"f"}, WorktreePath: "/wt/job", PatchPath: "/patches/job.patch"}},
		PausedJobs: []Pause{{Input: "x", Job: "job"}},
	})
	turn := func(context.Context, string) (string, error) { return "", nil }
	work := func(context.Context, Job, string) (string, string, error) { return "done", "", nil }
	if _, err := c.Retry(t.Context(), "b/two", "", turn, work, func(Job) {}); err != nil {
		t.Fatal(err)
	}
	job, err := c.Lookup("job")
	if err != nil || job.State != StateCompleted || job.WorktreePath != "/wt/job" || job.PatchPath != "/patches/job.patch" || job.ConflictFiles != nil {
		t.Fatal(job, err)
	}
}

package session

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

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
	if _, err := c.RetryJob(t.Context(), "", "b/bad", History{}, turn, worker, show); err == nil || runs != 1 || turns != 1 {
		t.Fatal(err, runs, turns)
	}
	if _, err := c.RetryJob(t.Context(), "", "b/two", History{Goals: []string{"HANDOFF"}}, turn, worker, show); err != nil || runs != 2 || turns != 2 || c.Paused != nil {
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
	if answer, err := c.RetryJob(t.Context(), "", "b/two", History{}, turn, worker, func(Job) {}); err != nil || answer != "done" || turns != 4 || runs != 4 || c.Paused != nil {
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

func TestRetryKeepsPreservedPaths(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
	c.Restore(&History{
		Jobs:       []Job{{ID: "job", Harness: "a", Model: "one", Task: "x", State: StatePaused, ConflictFiles: []string{"f"}, WorktreePath: "/wt/job", PatchPath: "/patches/job.patch"}},
		PausedJobs: []Pause{{Input: "x", Job: "job"}},
	})
	turn := func(context.Context, string) (string, error) { return "", nil }
	work := func(context.Context, Job, string) (string, string, error) { return "done", "", nil }
	if _, err := c.RetryJob(t.Context(), "", "b/two", History{}, turn, work, func(Job) {}); err != nil {
		t.Fatal(err)
	}
	job, err := c.Lookup("job")
	if err != nil || job.State != StateCompleted || job.WorktreePath != "/wt/job" || job.PatchPath != "/patches/job.patch" || job.ConflictFiles != nil {
		t.Fatal(job, err)
	}
}

func TestRetryEffortFollowsNewTarget(t *testing.T) {
	for name, test := range map[string]struct {
		target, want string
		warned       bool
	}{
		"supported":   {target: "b/two", want: "high"},
		"unsupported": {target: "b/three", warned: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := New(map[string][]string{"a": {"one"}, "b": {"two", "three"}})
			c.SetModelSpecs(map[string][]ModelSpec{"b": {{ID: "two", Effort: EffortSpec{Levels: []string{"high"}}}, {ID: "three"}}})
			c.Restore(&History{
				Jobs:       []Job{{ID: "job", Harness: "a", Model: "one", Effort: "high", Task: "x", State: StatePaused}},
				PausedJobs: []Pause{{Input: "x", Job: "job"}},
			})
			var report, ran string
			turn := func(_ context.Context, input string) (string, error) {
				report = input
				return "", nil
			}
			work := func(_ context.Context, job Job, _ string) (string, string, error) {
				ran = job.Effort
				return "done", "", nil
			}
			if _, err := c.RetryJob(t.Context(), "", test.target, History{}, turn, work, func(Job) {}); err != nil {
				t.Fatal(err)
			}
			job, err := c.Lookup("job")
			if err != nil || job.Effort != test.want || ran != test.want || strings.Contains(report, `effort "high" is not supported by `+test.target) != test.warned {
				t.Fatal(job, ran, report, err)
			}
		})
	}
}

func TestRefreshHandoffFollowsCoordinatorState(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
	stale := History{Jobs: []Job{{ID: "job", Harness: "a", Model: "one", State: StatePaused}}, PausedJobs: []Pause{{Job: "job"}}}
	current := stale
	current.Jobs = []Job{{ID: "job", Harness: "b", Model: "two", State: StateCompleted}}
	current.PausedJobs = nil
	c.Restore(&current)
	c.RefreshHandoff(stale)
	if c.Handoff != "" {
		t.Fatal(c.Handoff)
	}
	c.Handoff = Handoff(&stale)
	c.RefreshHandoff(stale)
	if c.Handoff != Handoff(&current) || stale.Jobs[0].State != StatePaused {
		t.Fatal(c.Handoff, stale.Jobs)
	}
}

func interruptedBy(sentinel error, action string) error {
	return &AttemptError{Attempt: Attempt{Harness: "a", Model: "one", Activity: []Activity{{Action: action, Paths: []string{"f.go"}}}}, Err: sentinel}
}

func actions(p Pause) []string {
	var list []string
	for _, attempt := range p.Attempts {
		entry := attempt.Harness + "/" + attempt.Model
		for _, activity := range attempt.Activity {
			entry += " " + activity.Action
		}
		list = append(list, entry)
	}
	return list
}

func TestPrincipalAttemptsAccumulateUntilResolved(t *testing.T) {
	for name, end := range map[string]error{"recovered": nil, "failed": errors.New("boom"), "cancelled": context.Canceled} {
		t.Run(name, func(t *testing.T) {
			c := New(map[string][]string{"a": {"one"}})
			results := []error{interruptedBy(ErrPrincipal, "read"), interruptedBy(ErrPrincipal, "edit"), ErrPrincipal, end}
			turn := func(context.Context, string) (string, error) {
				err := results[0]
				results = results[1:]
				return "", err
			}
			c.Chat(t.Context(), "go", turn, nil, func(Job) {})
			c.Resume(t.Context(), turn, nil, func(Job) {})
			before := c.Snapshot()
			c.Resume(t.Context(), turn, nil, func(Job) {})
			after := c.Snapshot()
			if want := []string{"a/one read", "a/one edit", "/"}; !slices.Equal(actions(*after.Principal), want) || len(before.Principal.Attempts) != 2 {
				t.Fatal(actions(*after.Principal), actions(*before.Principal))
			}
			after.Principal.Attempts[0].Activity[0].Paths[0] = "changed"
			if c.Snapshot().Principal.Attempts[0].Activity[0].Paths[0] != "f.go" {
				t.Fatal("snapshot shares activity")
			}
			c.Resume(t.Context(), turn, nil, func(Job) {})
			if c.Snapshot().Principal != nil {
				t.Fatal("resolved pause kept")
			}
		})
	}
}

func TestJobAttemptsFollowOnlyTheirJob(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
	old := []Attempt{{Harness: "a", Model: "one", Activity: []Activity{{Action: "read"}}}}
	c.Restore(&History{
		Jobs: []Job{
			{ID: "x", Harness: "a", Model: "one", Task: "x", State: StatePaused},
			{ID: "y", Harness: "a", Model: "one", Task: "y", State: StatePaused},
		},
		PausedJobs: []Pause{{Input: "x", Job: "x", Attempts: old}, {Input: "y", Job: "y"}},
	})
	turn := func(context.Context, string) (string, error) { return "", nil }
	quota := func(context.Context, Job, string) (string, string, error) { return "", "", ErrQuota }
	if _, err := c.RetryJob(t.Context(), "x", "b/two", History{}, turn, quota, func(Job) {}); !errors.Is(err, ErrQuota) {
		t.Fatal(err)
	}
	paused := c.Snapshot().PausedJobs
	if len(paused) != 2 || paused[0].Job != "y" || len(paused[0].Attempts) != 0 || !slices.Equal(actions(paused[1]), []string{"a/one read", "b/two"}) {
		t.Fatalf("%+v", paused)
	}
	done := func(_ context.Context, job Job, _ string) (string, string, error) {
		if job.ID == "y" {
			return "", "", interruptedBy(ErrQuota, "edit")
		}
		return "done", "", nil
	}
	if _, err := c.RetryJob(t.Context(), "", "b/two", History{}, turn, done, func(Job) {}); !errors.Is(err, ErrQuota) {
		t.Fatal(err)
	}
	paused = c.Snapshot().PausedJobs
	if len(paused) != 1 || paused[0].Job != "y" || !slices.Equal(actions(paused[0]), []string{"b/two edit"}) {
		t.Fatalf("%+v", paused)
	}
}

func TestCancelledRetryClearsOnlyItsRecord(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	kept := []Attempt{{Harness: "a", Model: "one", Activity: []Activity{{Action: "read"}}}}
	c.Restore(&History{
		Jobs: []Job{
			{ID: "x", Harness: "a", Model: "one", Task: "x", State: StatePaused},
			{ID: "y", Harness: "a", Model: "one", Task: "y", State: StatePaused},
		},
		PausedJobs: []Pause{{Input: "x", Job: "x", Attempts: kept}, {Input: "y", Job: "y", Attempts: kept}},
	})
	ctx, cancel := context.WithCancel(t.Context())
	work := func(context.Context, Job, string) (string, string, error) {
		cancel()
		return "", "", interruptedBy(ErrQuota, "edit")
	}
	if _, err := c.RetryJob(ctx, "x", "a/one", History{}, nil, work, func(Job) {}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if paused := c.Snapshot().PausedJobs; len(paused) != 1 || paused[0].Job != "y" || !slices.Equal(actions(paused[0]), []string{"a/one read"}) {
		t.Fatalf("%+v", paused)
	}
}

func TestRetryDeliversEachWorkerItsOwnAttempts(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
	attempts := func(path string) []Attempt {
		return []Attempt{{Harness: "a", Model: "one", Activity: []Activity{{Action: "edit", Paths: []string{path}}}}}
	}
	history := History{
		Goals: []string{"shared request"},
		Jobs: []Job{
			{ID: "x", Harness: "a", Model: "one", Task: "task x\n\nContext:\nmore", State: StatePaused},
			{ID: "y", Harness: "a", Model: "one", Task: "task y", State: StatePaused},
			{ID: "z", Harness: "a", Model: "one", Task: "task z", State: StateCompleted},
		},
		PausedJobs: []Pause{{Input: "x", Job: "x", Attempts: attempts("x.go")}, {Input: "y", Job: "y", Attempts: attempts("y.go")}},
	}
	c.Restore(&history)
	var mu sync.Mutex
	inputs := map[string]string{}
	work := func(_ context.Context, job Job, task string) (string, string, error) {
		mu.Lock()
		defer mu.Unlock()
		inputs[job.ID] = task
		return "done", "", nil
	}
	turn := func(context.Context, string) (string, error) { return "", nil }
	if _, err := c.RetryJob(t.Context(), "", "b/two", history, turn, work, func(Job) {}); err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 2 {
		t.Fatal(inputs)
	}
	for id, other := range map[string]string{"x": "y", "y": "x"} {
		got := inputs[id]
		if !strings.Contains(got, "shared request") || !strings.Contains(got, id+".go") || strings.Contains(got, other+".go") ||
			strings.Contains(got, "Pending:") || !strings.HasSuffix(got, "\n\n"+history.Jobs[strings.Index("xy", id)].Task) {
			t.Fatalf("%s:\n%s", id, got)
		}
	}
	for id, states := range map[string][]string{"x": {"running", "queued"}, "y": {"completed", "running"}} {
		want := "- x · b/two · " + states[0] + " — task x Context: more"
		if states[0] == "completed" {
			want += " => done"
		}
		want += "\n- y · b/two · " + states[1] + " — task y\n- z · a/one · completed — task z\n"
		if !strings.Contains(inputs[id], want) {
			t.Fatalf("%s missing %q:\n%s", id, want, inputs[id])
		}
	}
	if history.Jobs[0].State != StatePaused || history.Jobs[0].Harness != "a" {
		t.Fatal(history.Jobs)
	}
}

func TestFailedResumeDropsResolvedNoticeAndActivity(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	history := History{
		Goals:     []string{"request"},
		Principal: &Pause{Input: "go", Attempts: []Attempt{{Activity: []Activity{{Action: "read"}}}}},
	}
	history.Handoff = Handoff(&history)
	c.Restore(&history)
	turn := func(context.Context, string) (string, error) { return "", context.Canceled }
	c.Resume(t.Context(), turn, nil, func(Job) {})
	c.RefreshHandoff(history)
	if c.Handoff == "" || strings.Contains(c.Handoff, "Pending:") || strings.Contains(c.Handoff, activityTitle) {
		t.Fatal(c.Handoff)
	}
}

package session

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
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
	c.Hooks = fakeHooks{run: worker}
	show := func(Job) {}
	for range 2 {
		if _, err := c.Chat(t.Context(), "work", turn, show); !errors.Is(err, ErrQuota) {
			t.Fatal(err)
		}
	}
	if _, err := c.RetryJob(t.Context(), "", "b/bad", History{}, turn, show); err == nil || runs != 1 || turns != 1 {
		t.Fatal(err, runs, turns)
	}
	if _, err := c.RetryJob(t.Context(), "", "b/two", History{Goals: []string{"HANDOFF"}}, turn, show); err != nil || runs != 2 || turns != 2 || c.Snapshot().Paused != nil {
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
	c.Hooks = fakeHooks{run: worker}
	var shown []string
	answer, err := c.Chat(t.Context(), "go", turn, func(j Job) { shown = append(shown, j.ID+":"+string(j.State)) })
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
	c.Hooks = fakeHooks{run: worker}
	if answer, err := c.Chat(t.Context(), "go", turn, func(Job) {}); err != nil || answer != "stopped" || turns != 2 || runs != 1 {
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
	c.Hooks = fakeHooks{run: worker}
	var last Job
	if _, err := c.Chat(ctx, "go", turn, func(j Job) { last = j }); !errors.Is(err, context.Canceled) || turns != 2 || runs != 1 || last.State != StateCancelled {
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
	c.Hooks = fakeHooks{run: worker}
	var last Job
	if _, err := c.Chat(ctx, "go", turn, func(j Job) { last = j }); !errors.Is(err, context.Canceled) || turns != 1 {
		t.Fatal(err, turns)
	}
	if last.State != StateCancelled || last.Result != "partial" || last.Error != "" {
		t.Fatalf("job = %+v", last)
	}
	if answer, err := c.Chat(t.Context(), "continue", turn, func(Job) {}); err != nil || answer != "next" {
		t.Fatal(answer, err)
	}
	c.Handoff = "earlier work"
	ctx, cancel = context.WithCancel(t.Context())
	stopped := func(ctx context.Context, _ string) (string, error) {
		cancel()
		return "", ctx.Err()
	}
	if _, err := c.Chat(ctx, "go", stopped, func(Job) {}); !errors.Is(err, context.Canceled) || c.Handoff == "" {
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
	c.Hooks = fakeHooks{run: worker}
	if _, err := c.Chat(t.Context(), "go", turn, func(Job) {}); !errors.Is(err, ErrQuota) || turns != 2 || runs != 2 {
		t.Fatal(err, turns, runs)
	}
	if answer, err := c.RetryJob(t.Context(), "", "b/two", History{}, turn, func(Job) {}); err != nil || answer != "done" || turns != 4 || runs != 4 || c.Snapshot().Paused != nil {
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
	c.Hooks = fakeHooks{run: worker}
	answer, err := c.Chat(t.Context(), "go", turn, func(Job) {})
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
	c.Hooks = fakeHooks{run: worker}
	if _, err := c.Chat(t.Context(), "go", turn, func(Job) {}); !errors.Is(err, ErrPrincipal) || c.Principal == nil || c.Principal.Input != "go" || c.Principal.Job != "" || c.Handoff != "HANDOFF" {
		t.Fatal(err, c.Principal, c.Handoff)
	}
	if _, err := c.Chat(t.Context(), "other", turn, func(Job) {}); !errors.Is(err, ErrPrincipal) || len(inputs) != 1 {
		t.Fatal("paused orchestrator received a new message", err, inputs)
	}
	if _, err := c.Resume(t.Context(), turn, func(Job) {}); !errors.Is(err, ErrPrincipal) || len(inputs) != 2 || inputs[1] != "HANDOFF\n\ngo" {
		t.Fatal(err, inputs)
	}
	quota = false
	if answer, err := c.Resume(t.Context(), turn, func(Job) {}); err != nil || answer != "done" || inputs[2] != "HANDOFF\n\ngo" || c.Principal != nil || c.Handoff != "" {
		t.Fatal(answer, err, inputs, c.Principal, c.Handoff)
	}
	if _, err := c.Resume(t.Context(), turn, func(Job) {}); err == nil || len(inputs) != 3 {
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
	c.Hooks = fakeHooks{run: worker}
	var jobs []Job
	show := func(j Job) { jobs = append(jobs, j) }
	if _, err := c.Chat(t.Context(), "go", turn, show); !errors.Is(err, ErrPrincipal) || runs != 1 || c.Principal == nil {
		t.Fatal(err, runs, c.Principal)
	}
	id := jobs[len(jobs)-1].ID
	if c.Principal.Job != id || c.Principal.Input != inputs[1] || !strings.Contains(inputs[1], id) {
		t.Fatal(c.Principal, inputs)
	}
	c.Handoff = "HANDOFF"
	if answer, err := c.Resume(t.Context(), turn, show); err != nil || answer != "done" || runs != 2 {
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
	c.Hooks = fakeHooks{run: worker}
	if _, err := c.Chat(t.Context(), "go", turn, func(Job) {}); !errors.Is(err, fail) || c.Handoff != "HANDOFF" {
		t.Fatal(err, c.Handoff)
	}
	fail = nil
	if _, err := c.Chat(t.Context(), "again", turn, func(Job) {}); err != nil || inputs[1] != "HANDOFF\n\nagain" || c.Handoff != "" {
		t.Fatal(err, inputs, c.Handoff)
	}
}

func TestMissingOrchestratorKeepsTheTurnPending(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	runs := 0
	c.Restore(&History{
		Jobs:       []Job{{ID: "x", Harness: "a", Model: "one", Task: "step", State: StatePaused}},
		PausedJobs: []Pause{{Job: "x"}},
		Handoff:    "HANDOFF",
	})
	var inputs []string
	result := ErrNoOrchestrator
	turn := func(_ context.Context, input string) (string, error) {
		inputs = append(inputs, input)
		return "", result
	}
	worker := func(context.Context, Job, string) (string, string, error) {
		runs++
		return "done", "one", nil
	}
	c.Hooks = fakeHooks{run: worker}
	if _, err := c.RetryJob(t.Context(), "", "", History{}, turn, func(Job) {}); !errors.Is(err, ErrNoOrchestrator) {
		t.Fatal(err)
	}
	pending := c.Snapshot()
	p := pending.Principal
	if p == nil || !slices.Equal(p.Batch, []string{"x"}) || p.Job != "x" || !p.DelegationAllowed || len(p.Attempts) != 0 || pending.Handoff != "HANDOFF" {
		t.Fatalf("%+v %q", p, pending.Handoff)
	}
	next := reload(c, History{})
	if _, err := next.Resume(t.Context(), turn, func(Job) {}); !errors.Is(err, ErrNoOrchestrator) || !reflect.DeepEqual(next.Snapshot().Principal, p) {
		t.Fatal(err, next.Snapshot().Principal)
	}
	result = nil
	if _, err := next.Resume(t.Context(), turn, func(Job) {}); err != nil || next.IsPaused() || next.Handoff != "" {
		t.Fatal(err, next.Snapshot())
	}
	if want := "HANDOFF\n\n" + p.Input; runs != 1 || len(inputs) != 3 || inputs[2] != want {
		t.Fatal(runs, inputs)
	}

	direct := &Pause{Input: "go", Attempts: []Attempt{{Harness: "a", Model: "one"}}}
	c.Restore(&History{Principal: direct, Handoff: "HANDOFF"})
	result = ErrNoOrchestrator
	if _, err := c.Resume(t.Context(), turn, func(Job) {}); !errors.Is(err, ErrNoOrchestrator) || !reflect.DeepEqual(c.Snapshot().Principal, direct) || c.Handoff != "HANDOFF" {
		t.Fatal(err, c.Snapshot().Principal, c.Handoff)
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
	c.Hooks = fakeHooks{run: work}
	if _, err := c.RetryJob(t.Context(), "", "b/two", History{}, turn, func(Job) {}); err != nil {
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
			c.Hooks = fakeHooks{run: work}
			if _, err := c.RetryJob(t.Context(), "", test.target, History{}, turn, func(Job) {}); err != nil {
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
	c.Principal, c.Handoff = &Pause{Input: "go"}, "waiting"
	c.RefreshHandoff(stale)
	if c.Handoff != "waiting" {
		t.Fatal(c.Handoff)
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
	for name, end := range map[string]error{"recovered": nil, "cancelled": context.Canceled} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := New(map[string][]string{"a": {"one"}})
			results := []error{interruptedBy(ErrPrincipal, "read"), interruptedBy(ErrPrincipal, "edit"), ErrPrincipal, end}
			turn := func(context.Context, string) (string, error) {
				err := results[0]
				results = results[1:]
				if errors.Is(err, context.Canceled) {
					cancel()
				}
				return "", err
			}
			c.Chat(t.Context(), "go", turn, func(Job) {})
			c.Resume(t.Context(), turn, func(Job) {})
			before := c.Snapshot()
			c.Resume(t.Context(), turn, func(Job) {})
			after := c.Snapshot()
			if want := []string{"a/one read", "a/one edit", "/"}; !slices.Equal(actions(*after.Principal), want) || len(before.Principal.Attempts) != 2 {
				t.Fatal(actions(*after.Principal), actions(*before.Principal))
			}
			after.Principal.Attempts[0].Activity[0].Paths[0] = "changed"
			if c.Snapshot().Principal.Attempts[0].Activity[0].Paths[0] != "f.go" {
				t.Fatal("snapshot shares activity")
			}
			c.Resume(ctx, turn, func(Job) {})
			if c.Snapshot().Principal != nil {
				t.Fatal("resolved pause kept")
			}
		})
	}
}

func TestFailedResumeKeepsThePause(t *testing.T) {
	for name, pause := range map[string]*Pause{
		"request": {Input: "go", Attempts: []Attempt{{Harness: "a", Model: "one", Activity: []Activity{{Action: "read"}}}}},
		"report":  {Input: "report", Job: "j1", Batch: []string{"j1"}, DelegationAllowed: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := New(map[string][]string{"a": {"one"}})
			c.Restore(&History{Principal: pause, Handoff: "HANDOFF", Jobs: []Job{{ID: "j1", State: StateCompleted}}})
			boom := errors.New("boom")
			var inputs []string
			turn := func(context.Context, string) (string, error) { return "", nil }
			failing := func(_ context.Context, input string) (string, error) {
				inputs = append(inputs, input)
				return "partial", boom
			}
			for range 2 {
				if _, err := c.Resume(t.Context(), failing, func(Job) {}); !errors.Is(err, boom) {
					t.Fatal(err)
				}
				c.RefreshHandoff(History{Goals: []string{"go"}})
				if state := c.Snapshot(); !reflect.DeepEqual(state.Principal, pause) || state.Handoff != "HANDOFF" {
					t.Fatalf("pause = %+v, handoff = %q", state.Principal, state.Handoff)
				}
			}
			if want := "HANDOFF\n\n" + pause.Input; !slices.Equal(inputs, []string{want, want}) {
				t.Fatalf("inputs = %q", inputs)
			}
			if _, err := c.Resume(t.Context(), turn, func(Job) {}); err != nil || c.IsPaused() {
				t.Fatal(err, c.Snapshot().Principal)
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
	c.Hooks = fakeHooks{run: quota}
	if _, err := c.RetryJob(t.Context(), "x", "b/two", History{}, turn, func(Job) {}); !errors.Is(err, ErrQuota) {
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
	c.Hooks = fakeHooks{run: done}
	if _, err := c.RetryJob(t.Context(), "", "b/two", History{}, turn, func(Job) {}); !errors.Is(err, ErrQuota) {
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
	c.Hooks = fakeHooks{run: work}
	if _, err := c.RetryJob(ctx, "x", "a/one", History{}, nil, func(Job) {}); !errors.Is(err, context.Canceled) {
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
	queued := history
	queued.Jobs = slices.Clone(history.Jobs)
	queued.PausedJobs = []Pause{history.PausedJobs[0]}
	for i := range workerLimit - 1 {
		id := "filler" + strconv.Itoa(i)
		queued.Jobs = append(queued.Jobs, Job{ID: id, Harness: "a", Model: "one", Task: id, State: StatePaused})
		queued.PausedJobs = append(queued.PausedJobs, Pause{Input: id, Job: id})
	}
	queued.PausedJobs = append(queued.PausedJobs, history.PausedJobs[1])
	c.Restore(&queued)
	delivered := make(chan struct{})
	var mu sync.Mutex
	inputs := map[string]string{}
	work := func(_ context.Context, job Job, task string) (string, string, error) {
		if strings.HasPrefix(job.ID, "filler") {
			<-delivered
			return "done", "", nil
		}
		if job.ID == "y" {
			defer close(delivered)
		}
		mu.Lock()
		defer mu.Unlock()
		inputs[job.ID] = task
		return "done", "", nil
	}
	c.Hooks = fakeHooks{run: work}
	turn := func(context.Context, string) (string, error) { return "", nil }
	if _, err := c.RetryJob(t.Context(), "", "b/two", history, turn, func(Job) {}); err != nil {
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
	for _, jobs := range [][]Job{history.Jobs, queued.Jobs} {
		if jobs[0].State != StatePaused || jobs[0].Harness != "a" {
			t.Fatal(jobs)
		}
	}
}

func TestCancelledResumeDropsResolvedNoticeAndActivity(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c := New(map[string][]string{"a": {"one"}})
	history := History{
		Goals:     []string{"request"},
		Principal: &Pause{Input: "go", Attempts: []Attempt{{Activity: []Activity{{Action: "read"}}}}},
	}
	history.Handoff = Handoff(&history)
	c.Restore(&history)
	turn := func(context.Context, string) (string, error) {
		cancel()
		return "", context.Canceled
	}
	c.Resume(ctx, turn, func(Job) {})
	c.RefreshHandoff(history)
	if c.Handoff == "" || strings.Contains(c.Handoff, "Pending:") || strings.Contains(c.Handoff, activityTitle) {
		t.Fatal(c.Handoff)
	}
}

func withSnapshot(h History, s Snapshot) History {
	h.Paused, h.PausedJobs, h.Principal = s.Paused, s.PausedJobs, s.Principal
	h.Batch, h.Handoff, h.Jobs = s.Batch, s.Handoff, slices.Collect(maps.Values(s.Jobs))
	return h
}

func reload(c *Coordinator, h History) *Coordinator {
	h = withSnapshot(h, c.Snapshot())
	restored := New(c.Models())
	restored.Hooks = c.Hooks
	restored.Restore(&h)
	return restored
}

func TestCancelPrincipalDropsDirectInput(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	var inputs []string
	turn := func(_ context.Context, text string) (string, error) {
		inputs = append(inputs, text)
		if len(inputs) == 1 {
			return "", ErrPrincipal
		}
		return "done", nil
	}
	if _, _, err := c.CancelPrincipal(); err == nil {
		t.Fatal("cancelled without a pause")
	}
	if _, err := c.Chat(t.Context(), "abandoned", turn, func(Job) {}); !errors.Is(err, ErrPrincipal) {
		t.Fatal(err)
	}
	if _, _, err := c.CancelPrincipal(); err != nil || c.IsPaused() || len(inputs) != 1 {
		t.Fatal(err, c.Principal, inputs)
	}
	if _, _, err := c.CancelPrincipal(); err == nil {
		t.Fatal("cancelled twice")
	}
	for _, next := range []*Coordinator{c, reload(c, History{})} {
		inputs = inputs[:1]
		if _, err := next.Resume(t.Context(), turn, func(Job) {}); err == nil || len(inputs) != 1 {
			t.Fatal("abandoned input resent", err, inputs)
		}
		if answer, err := next.Chat(t.Context(), "new", turn, func(Job) {}); err != nil || answer != "done" || !slices.Equal(inputs, []string{"abandoned", "new"}) {
			t.Fatal(answer, err, inputs)
		}
	}
}

func TestCancelPrincipalDropsBatchReport(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	runs := 0
	var inputs []string
	turn := func(_ context.Context, text string) (string, error) {
		inputs = append(inputs, text)
		switch len(inputs) {
		case 1:
			_, err := c.Delegate(Request{Task: "step", Model: "one"})
			return "", err
		case 2:
			return "", ErrPrincipal
		}
		return "done", nil
	}
	worker := func(_ context.Context, job Job, _ string) (string, string, error) {
		runs++
		return "result", job.Model, nil
	}
	c.Hooks = fakeHooks{run: worker}
	if _, err := c.Chat(t.Context(), "go", turn, func(Job) {}); !errors.Is(err, ErrPrincipal) || len(c.Principal.Batch) != 1 {
		t.Fatal(err, c.Principal)
	}
	id := c.Principal.Job
	restored := reload(c, History{})
	for _, next := range []*Coordinator{c, restored} {
		inputs = inputs[:2]
		if _, _, err := next.CancelPrincipal(); err != nil || next.IsPaused() || len(inputs) != 2 || runs != 1 {
			t.Fatal(err, inputs, runs)
		}
		again := reload(next, History{})
		if _, err := again.Resume(t.Context(), turn, func(Job) {}); err == nil || len(inputs) != 2 {
			t.Fatal("abandoned report resent", err, inputs)
		}
		if answer, err := next.Chat(t.Context(), "new", turn, func(Job) {}); err != nil || answer != "done" || len(inputs) != 3 || inputs[2] != "new" || runs != 1 {
			t.Fatal(answer, err, inputs, runs)
		}
		if job, err := next.Lookup(id); err != nil || job.State != StateCompleted || job.Result != "result" {
			t.Fatal(job, err)
		}
	}
}

func TestCancelPrincipalRefreshesWaitingHandoff(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	history := History{
		Entries: []Entry{
			{Role: RoleUser, Text: "earlier request"},
			{Role: RoleOrchestrator, Text: "earlier reply"},
			{Role: RoleUser, Text: "abandoned request", Cancelled: true},
		},
		Principal: &Pause{Input: "abandoned input", Attempts: []Attempt{{Activity: []Activity{{Action: "read"}}}}},
	}
	history.Handoff = Handoff(&history)
	c.Restore(&history)
	if _, _, err := c.CancelPrincipal(); err != nil {
		t.Fatal(err)
	}
	c.RefreshHandoff(history)
	want := handoffHeader + "\nConversation:\n- User: earlier request\n  Orchestrator: earlier reply\n- User (cancelled): abandoned request\n" + inspectNotice
	if c.Handoff != want {
		t.Fatalf("got:\n%q\nwant:\n%q", c.Handoff, want)
	}
	var inputs []string
	turn := func(_ context.Context, text string) (string, error) {
		inputs = append(inputs, text)
		return "", nil
	}
	if _, err := reload(c, history).Chat(t.Context(), "new", turn, func(Job) {}); err != nil || !slices.Equal(inputs, []string{want + "\n\nnew"}) {
		t.Fatal(err, inputs)
	}
}

func TestUndoCancelPrincipalRestoresThePauseAndHandoff(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	history := History{Principal: &Pause{Input: "go"}, Handoff: "waiting"}
	c.Restore(&history)
	before := c.Snapshot()
	pause, undo, err := c.CancelPrincipal()
	if err != nil || pause.Input != "go" {
		t.Fatal(pause, err)
	}
	c.RefreshHandoff(history)
	undo()
	if s := c.Snapshot(); !reflect.DeepEqual(s, before) {
		t.Fatal(s)
	}
}

func TestCancellationRejectsBusySession(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.Restore(&History{Principal: &Pause{Input: "go"}})
	calls := 0
	turn := func(context.Context, string) (string, error) {
		calls++
		if _, _, err := c.CancelPrincipal(); err == nil || err.Error() != "session busy" {
			t.Fatal(err)
		}
		if jobs, _, err := c.CancelJobs(""); err == nil || err.Error() != "session busy" || jobs != nil {
			t.Fatal(jobs, err)
		}
		return "", ErrPrincipal
	}
	if _, err := c.Resume(t.Context(), turn, func(Job) {}); !errors.Is(err, ErrPrincipal) || calls != 1 || c.Principal == nil {
		t.Fatal(err, calls, c.Principal)
	}
}

func mixedTargets(effort string) (*Coordinator, History) {
	c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
	c.SetModelSpecs(map[string][]ModelSpec{
		"a": {{ID: "one", Effort: EffortSpec{Levels: []string{"low"}}}},
		"b": {{ID: "two", Effort: EffortSpec{Levels: []string{"high"}}}},
	})
	history := History{
		Jobs: []Job{
			{ID: "x", Harness: "a", Model: "one", Effort: "low", Task: "task x", State: StatePaused, Native: "n", Observed: "o", Denied: []string{"d"}, ConflictFiles: []string{"f"}},
			{ID: "y", Harness: "b", Model: "two", Effort: effort, Task: "task y", State: StatePaused},
			{ID: "z", Harness: "a", Model: "one", Task: "task z", State: StateCompleted, Result: "kept"},
		},
		PausedJobs: []Pause{
			{Input: "task x", Job: "x", Attempts: []Attempt{{Harness: "a", Model: "one", Activity: []Activity{{Action: "read"}}}}},
			{Input: "task y", Job: "y", Attempts: []Attempt{{Harness: "b", Model: "two"}}},
		},
		Batch: []string{"z", "x", "y"},
	}
	c.Restore(&history)
	return c, history
}

type delivery struct {
	job  Job
	task string
}

func deliveries(results map[string]error) (func(context.Context, Job, string) (string, string, error), func() map[string]delivery) {
	var mu sync.Mutex
	seen := map[string]delivery{}
	work := func(_ context.Context, job Job, task string) (string, string, error) {
		mu.Lock()
		defer mu.Unlock()
		seen[job.ID] = delivery{job, task}
		return "done", "", results[job.ID]
	}
	return work, func() map[string]delivery {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(seen)
	}
}

func TestRetryCurrentTargetsRunsEveryPausedJobOnItsOwn(t *testing.T) {
	c, history := mixedTargets("high")
	work, seen := deliveries(nil)
	c.Hooks = fakeHooks{run: work}
	var reports []string
	turn := func(_ context.Context, input string) (string, error) {
		reports = append(reports, input)
		return "reported", nil
	}
	if answer, err := c.RetryJob(t.Context(), "", "", history, turn, func(Job) {}); err != nil || answer != "reported" {
		t.Fatal(answer, err)
	}
	got := seen()
	if len(got) != 2 || len(reports) != 1 {
		t.Fatal(got, reports)
	}
	for id, want := range map[string]Job{"x": {Harness: "a", Model: "one", Effort: "low"}, "y": {Harness: "b", Model: "two", Effort: "high"}} {
		job := got[id].job
		if job.Harness != want.Harness || job.Model != want.Model || job.Effort != want.Effort || job.Native != "" || job.Observed != "" || job.Denied != nil || job.ConflictFiles != nil {
			t.Fatalf("%s: %+v", id, job)
		}
		if !strings.HasPrefix(got[id].task, handoffHeader) || !strings.HasSuffix(got[id].task, "\n\ntask "+id) {
			t.Fatalf("%s: %s", id, got[id].task)
		}
		if line := "- " + id + " · " + want.Harness + "/" + want.Model + " · write · completed"; !strings.Contains(reports[0], line) {
			t.Fatalf("report missing %q:\n%s", line, reports[0])
		}
	}
	if !strings.Contains(reports[0], "- z · a/one · write · completed") || strings.Contains(reports[0], "Warning:") || c.Snapshot().Paused != nil {
		t.Fatal(reports[0], c.Snapshot().Paused)
	}
}

func TestRetryCurrentTargetOfOneJobKeepsItsSiblingPaused(t *testing.T) {
	c, history := mixedTargets("high")
	work, seen := deliveries(nil)
	c.Hooks = fakeHooks{run: work}
	before := c.Snapshot()
	if _, err := c.RetryJob(t.Context(), "y", "", history, nil, func(Job) {}); !errors.Is(err, ErrQuota) {
		t.Fatal(err)
	}
	after := c.Snapshot()
	if got := seen(); len(got) != 1 || got["y"].job.Harness != "b" || got["y"].job.Model != "two" {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(after.PausedJobs, before.PausedJobs[:1]) || !reflect.DeepEqual(after.Jobs["x"], before.Jobs["x"]) || after.Jobs["y"].State != StateCompleted {
		t.Fatalf("%+v", after)
	}
}

func TestRetryUnavailableCurrentTargetChangesNothing(t *testing.T) {
	c, history := mixedTargets("high")
	history.Jobs[0].Effort = "high"
	history.Jobs[1].Model = "gone"
	c.Restore(&history)
	before := c.Snapshot()
	work, seen := deliveries(nil)
	c.Hooks = fakeHooks{run: work}
	_, err := c.RetryJob(t.Context(), "", "", history, nil, func(Job) { t.Fatal("job changed") })
	if err == nil || err.Error() != "delegation y: target unavailable: b/gone" {
		t.Fatal(err)
	}
	if after := c.Snapshot(); !reflect.DeepEqual(after, before) || len(seen()) != 0 || c.warnings != nil || c.queue != nil {
		t.Fatalf("%+v %q", after, c.warnings)
	}
}

func TestRetryCurrentTargetDropsItsUnsupportedEffort(t *testing.T) {
	c, history := mixedTargets("low")
	work, seen := deliveries(nil)
	c.Hooks = fakeHooks{run: work}
	var report string
	turn := func(_ context.Context, input string) (string, error) {
		report = input
		return "", nil
	}
	if _, err := c.RetryJob(t.Context(), "", "", history, turn, func(Job) {}); err != nil {
		t.Fatal(err)
	}
	got := seen()
	if got["x"].job.Effort != "low" || got["y"].job.Effort != "" {
		t.Fatal(got)
	}
	if !strings.Contains(report, `effort "low" is not supported by b/two; delegation y uses`) || strings.Count(report, "is not supported by") != 1 {
		t.Fatal(report)
	}
}

func TestCancelOneJobThenRetryTheRestOnCurrentTargets(t *testing.T) {
	c, history := mixedTargets("high")
	if _, _, err := c.CancelJobs("x"); err != nil {
		t.Fatal(err)
	}
	work, seen := deliveries(nil)
	c.Hooks = fakeHooks{run: work}
	var report string
	turn := func(_ context.Context, input string) (string, error) {
		report = input
		return "", nil
	}
	if _, err := c.RetryJob(t.Context(), "", "", history, turn, func(Job) {}); err != nil {
		t.Fatal(err)
	}
	if got := seen(); len(got) != 1 || got["y"].job.Harness != "b" || got["y"].job.Model != "two" {
		t.Fatal(got)
	}
	if !strings.Contains(report, "- x · a/one · write · cancelled") || !strings.Contains(report, "- y · b/two · write · completed") {
		t.Fatal(report)
	}
}

func TestRepeatedQuotaOnCurrentTargetKeepsThatJobsAttempts(t *testing.T) {
	c, history := mixedTargets("high")
	work, _ := deliveries(map[string]error{"y": interruptedBy(ErrQuota, "edit")})
	c.Hooks = fakeHooks{run: work}
	if _, err := c.RetryJob(t.Context(), "", "", history, nil, func(Job) {}); !errors.Is(err, ErrQuota) {
		t.Fatal(err)
	}
	paused := c.Snapshot().PausedJobs
	if len(paused) != 1 || paused[0].Job != "y" || !slices.Equal(actions(paused[0]), []string{"b/two", "b/two edit"}) {
		t.Fatalf("%+v", paused)
	}
}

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
	c.pending = &Request{Model: "one", Task: "pending"}
	c.current = "j1"
	c.accepting = true

	c.busy = true
	if err := c.Reset(); err == nil {
		t.Fatal("reset succeeded while busy")
	}
	if _, err := c.Lookup("j1"); err != nil || c.Paused == nil || c.Principal == nil || c.Handoff != "handoff" || c.pending == nil || c.current != "j1" || !c.accepting {
		t.Fatal("failed reset mutated coordinator state")
	}
	c.busy = false

	if err := c.Reset(); err != nil {
		t.Fatal(err)
	}
	if len(c.jobs) != 0 || c.Paused != nil || c.Principal != nil || c.Handoff != "" || c.pending != nil || c.current != "" || c.accepting {
		t.Fatalf("reset left state: jobs=%v paused=%v principal=%v handoff=%q pending=%v current=%q accepting=%v", c.jobs, c.Paused, c.Principal, c.Handoff, c.pending, c.current, c.accepting)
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

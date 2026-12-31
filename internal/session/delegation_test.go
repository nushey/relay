package session

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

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

func TestDelegateEffort(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.SetModelSpecs(map[string][]ModelSpec{"a": {{ID: "one", Effort: EffortSpec{Levels: []string{"low"}}}}})
	c.accepting = true
	if job, err := c.Delegate(Request{Task: "t", Model: "one", Effort: "max"}); err == nil || len(c.Batch) != 0 {
		t.Fatal(job, err)
	}
	job, err := c.Delegate(Request{Task: "t", Model: "one", Effort: "low"})
	if err != nil || job.Effort != "low" {
		t.Fatal(job, err)
	}
}

func TestDelegateKeepsTheTaskBoundaryAcrossReloadAndRetry(t *testing.T) {
	const task, private = "say\n\nContext:\nliterally", "private notes"
	c := New(map[string][]string{"a": {"one"}})
	var inputs []string
	work := func(err error) func(context.Context, Job, string) (string, string, error) {
		return func(_ context.Context, _ Job, input string) (string, string, error) {
			inputs = append(inputs, input)
			return "", "", err
		}
	}
	turn := func(context.Context, string) (string, error) {
		if len(inputs) == 0 {
			if _, err := c.Delegate(Request{Task: task, Context: private, Model: "one"}); err != nil {
				return "", err
			}
		}
		return "", nil
	}
	c.Hooks = fakeHooks{run: work(ErrQuota)}
	if _, err := c.Chat(context.Background(), "go", turn, func(Job) {}); !errors.Is(err, ErrQuota) {
		t.Fatal(err)
	}
	store, err := openStore(t.TempDir(), "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	h := withSnapshot(History{}, c.Snapshot())
	if err := store.Save(&h); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	c = reload(c, loaded)
	c.Hooks = fakeHooks{run: work(nil)}
	if _, err := c.RetryJob(context.Background(), "", "", loaded, turn, func(Job) {}); err != nil {
		t.Fatal(err)
	}
	combined := task + "\n\nContext:\n" + private
	if len(inputs) != 2 || inputs[0] != combined || !strings.HasSuffix(inputs[1], combined) {
		t.Fatalf("%q", inputs)
	}
	if got := loaded.Jobs[0].verifiedTask(); got != task {
		t.Fatal(got)
	}
}

func TestVerifiedTask(t *testing.T) {
	for name, test := range map[string]struct {
		job  Job
		want string
	}{
		"new":              {Job{Task: "a\n\nContext:\nb", TaskLength: 1}, "a"},
		"legacy plain":     {Job{Task: "a"}, "a"},
		"legacy separator": {Job{Task: "a\n\nContext:\nb"}, ""},
		"wrong boundary":   {Job{Task: "a\n\nContext:\nb", TaskLength: 2}, ""},
	} {
		if got := test.job.verifiedTask(); got != test.want {
			t.Fatal(name, got)
		}
	}
}

func TestDelegateRoutes(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}, "b": {"two"}})
	c.SetModelSpecs(map[string][]ModelSpec{
		"a": {{ID: "one", Effort: EffortSpec{Levels: []string{"low", "high"}}}},
		"b": {{ID: "two", Effort: EffortSpec{Levels: []string{"low"}}}},
	})
	c.SetRoutes(map[RouteRole]Route{
		RouteImplementation: {Model: "a/one", Effort: "high"},
		RouteCodeReview:     {Model: "b/two", Effort: "removed"},
		RouteResearch:       {Model: "gone/model"},
	})
	c.accepting, c.WorktreesSupported = true, true
	for _, test := range []struct {
		in           Request
		target, fail string
		role         RouteRole
	}{
		{in: Request{Role: RouteImplementation}, target: "a/one/high", role: RouteImplementation},
		{in: Request{Role: RouteImplementation, Effort: "low"}, target: "a/one/low", role: RouteImplementation},
		{in: Request{Role: RouteCodeReview}, target: "b/two/", role: RouteCodeReview},
		{in: Request{Role: RouteImplementation, Model: "two"}, target: "b/two/"},
		{in: Request{Role: RouteImplementation, Harness: "b", Model: "two"}, target: "b/two/"},
		{in: Request{Role: RouteImplementation, Effort: "max"}, fail: "unsupported effort"},
		{in: Request{Role: RouteImplementation, Harness: "b"}, fail: "no target specified"},
		{in: Request{Role: "planning"}, fail: "unknown role"},
		{in: Request{Role: RouteAcceptanceReview}, fail: "no route configured"},
		{in: Request{Role: RouteResearch}, fail: "target unavailable: gone/model; other available alternatives (quota unverified): a/one, b/two"},
	} {
		queued := len(c.queue)
		test.in.Task = "t"
		job, err := c.Delegate(test.in)
		if test.fail != "" {
			if err == nil || !strings.Contains(err.Error(), test.fail) || len(c.queue) != queued || len(c.Batch) != queued || len(c.jobs) != queued {
				t.Fatal(test, job, err)
			}
		} else {
			if err != nil || job.Harness+"/"+job.Model+"/"+job.Effort != test.target || job.Role != test.role {
				t.Fatal(test, job, err)
			}
			data, err := json.Marshal(job)
			if err != nil {
				t.Fatal(err)
			}
			var saved Job
			if err := json.Unmarshal(data, &saved); err != nil || saved.Role != test.role || strings.Contains(string(data), `"role":`) != (test.role != "") {
				t.Fatalf("saved job = %s, role = %q, err = %v", data, saved.Role, err)
			}
		}
	}
}

func TestLegacyJobWithoutRole(t *testing.T) {
	var job Job
	if err := json.Unmarshal([]byte(`{"id":"job-1","harness":"a","model":"one","state":"completed"}`), &job); err != nil || job.ID != "job-1" || job.Role != "" {
		t.Fatalf("job = %+v, err = %v", job, err)
	}
}

func TestDelegateRejectsExhaustedProviders(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}, "b": {"two"}, "c": {"three"}})
	c.SetRoutes(map[RouteRole]Route{RouteResearch: {Model: "a/one"}})
	quota := map[string]Quota{"a": {Exhausted: true, ResetsAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}, "b": {Remaining: map[string]int{"5h": 1}}, "c": {Remaining: map[string]int{"5h": 80}, Groups: map[string]map[string]int{"Spark": {"5h": 0}}}}
	c.Runtime = func() RuntimeState {
		c.Snapshot()
		return RuntimeState{Quota: quota}
	}
	c.accepting = true
	for _, r := range []Request{{Task: "t", Role: RouteResearch}, {Task: "t", Model: "one"}} {
		_, err := c.Delegate(r)
		if err == nil || !strings.Contains(err.Error(), "quota exhausted for a/one (provider a), resets 2027-01-01T00:00:00Z; confirmed healthy alternatives: b/two; other available alternatives (quota unverified): c/three. Do not silently") {
			t.Fatal(err)
		}
		if len(c.queue) != 0 || len(c.Batch) != 0 || len(c.jobs) != 0 {
			t.Fatal(c.queue, c.Batch, c.jobs)
		}
	}
	quota["b"], quota["c"] = Quota{Exhausted: true}, Quota{Exhausted: true}
	if _, err := c.Delegate(Request{Task: "t", Model: "two"}); err == nil || !strings.Contains(err.Error(), "(provider b), reset unknown (run /usage to refresh); available alternatives: none") {
		t.Fatal(err)
	}
	quota = nil
	if _, err := c.Delegate(Request{Task: "t", Model: "one"}); err != nil {
		t.Fatal(err)
	}
}

func TestDelegateDisclosesDroppedRouteEffort(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.SetRoutes(map[RouteRole]Route{RouteResearch: {Model: "a/one", Effort: "removed"}})
	c.accepting = true
	job, err := c.Delegate(Request{Task: "t", Role: RouteResearch})
	if err != nil {
		t.Fatal(err)
	}
	want := `Warning: effort "removed" is not supported by a/one; delegation ` + job.ID + ` uses the default effort.`
	if !slices.Contains(c.warnings, want) {
		t.Fatal(c.warnings)
	}
	if notice, ok := c.TakeEffortNotice(job.ID); !ok || notice != want {
		t.Fatal(notice, ok)
	}
	if notice, ok := c.TakeEffortNotice(job.ID); ok {
		t.Fatal(notice)
	}
	status := c.Catalog().Routes[RouteResearch]
	if status.Effort != "" || status.UnsupportedEffort != "removed" {
		t.Fatalf("status = %+v", status)
	}
}

func TestDelegateSequentialIDs(t *testing.T) {
	delegate := func(t *testing.T, c *Coordinator) string {
		t.Helper()
		c.accepting = true
		job, err := c.Delegate(Request{Task: "t", Model: "one", Access: AccessRead})
		if err != nil {
			t.Fatal(err)
		}
		return job.ID
	}
	for name, test := range map[string]struct{ restored, want []string }{
		"fresh":             {want: []string{"job-1", "job-2"}},
		"restored gaps":     {restored: []string{"job-1", "job-3"}, want: []string{"job-4", "job-5"}},
		"restored legacy":   {restored: []string{"MZXW6YTBOI4DKNRXHA2TSMZQGE", "job-2"}, want: []string{"job-3"}},
		"restored past ten": {restored: []string{"job-10", "job-9"}, want: []string{"job-11"}},
	} {
		t.Run(name, func(t *testing.T) {
			c := New(map[string][]string{"a": {"one"}})
			var h History
			for _, id := range test.restored {
				h.Jobs = append(h.Jobs, Job{ID: id, State: StateCompleted})
			}
			c.Restore(&h)
			for _, want := range test.want {
				if got := delegate(t, c); got != want {
					t.Fatalf("ID = %q, want %q", got, want)
				}
			}
			if err := c.Reset(); err != nil {
				t.Fatal(err)
			}
			if got := delegate(t, c); got != "job-1" {
				t.Fatalf("ID after reset = %q, want %q", got, "job-1")
			}
		})
	}
	t.Run("custom", func(t *testing.T) {
		c := New(map[string][]string{"a": {"one"}})
		c.NewID = func() string { return "custom" }
		if got := delegate(t, c); got != "custom" {
			t.Fatalf("ID = %q, want %q", got, "custom")
		}
	})
}

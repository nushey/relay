package session

import (
	"context"
	"errors"
	"strings"
	"testing"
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
	snapshot := c.Snapshot()
	h := &History{PausedJobs: snapshot.PausedJobs, Batch: snapshot.Batch}
	for _, job := range snapshot.Jobs {
		h.Jobs = append(h.Jobs, job)
	}
	if err := store.Save(h); err != nil {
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

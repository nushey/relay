package session

import (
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

package session

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

func TestReset(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	c.Aliases = map[string][]string{"a": {"alias-one"}}
	c.jobs["j1"] = Job{ID: "j1", Harness: "a", Model: "one", State: StateCompleted}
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
	if _, err := c.Lookup("j1"); err != nil || c.Snapshot().Paused == nil || c.Principal == nil || c.Handoff != "handoff" || len(c.queue) != 1 || len(c.PausedJobs) != 1 || !c.accepting {
		t.Fatal("failed reset mutated coordinator state")
	}
	c.busy = false

	if err := c.Reset(); err != nil {
		t.Fatal(err)
	}
	if len(c.jobs) != 0 || c.Snapshot().Paused != nil || c.Principal != nil || c.Handoff != "" || c.queue != nil || c.PausedJobs != nil || c.Batch != nil || c.accepting {
		t.Fatalf("reset left state: jobs=%v paused=%v principal=%v handoff=%q queue=%v accepting=%v", c.jobs, c.Snapshot().Paused, c.Principal, c.Handoff, c.queue, c.accepting)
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

func TestRestorePausedJobsAndDirs(t *testing.T) {
	var h History
	if err := json.Unmarshal([]byte(`{"Paused":{"input":"task","job":"j1"},"Jobs":[{"id":"j1","state":"paused"}]}`), &h); err != nil {
		t.Fatal(err)
	}
	c := New(nil)
	c.Restore(&h)
	if len(c.PausedJobs) != 1 || c.Snapshot().Paused == nil || c.Snapshot().Paused.Job != "j1" || !slices.Equal(c.Batch, []string{"j1"}) {
		t.Fatal(c.PausedJobs, c.Snapshot().Paused, c.Batch)
	}
	c.Restore(&History{PausedJobs: []Pause{{Job: "j2"}, {Job: "j3"}}, Batch: []string{"j1", "j2", "j3"}})
	if len(c.PausedJobs) != 2 || c.Snapshot().Paused.Job != "j2" || len(c.Batch) != 3 {
		t.Fatal(c.PausedJobs, c.Snapshot().Paused, c.Batch)
	}
	s := &Store{project: "p"}
	if s.WorktreesDir() != filepath.Join("p", "wt") || s.PatchesDir() != filepath.Join("p", "patches") {
		t.Fatal(s.WorktreesDir(), s.PatchesDir())
	}
}

func TestSetHandoffConcurrentWithSnapshot(t *testing.T) {
	c := New(map[string][]string{"a": {"one"}})
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 200 {
			c.SetHandoff("handoff")
			c.SetHandoff("")
		}
	})
	wg.Go(func() {
		for range 200 {
			_ = c.Snapshot().Handoff
		}
	})
	wg.Wait()
	c.SetHandoff("final")
	if got := c.Snapshot().Handoff; got != "final" {
		t.Fatalf("Handoff = %q, want %q", got, "final")
	}
}

package session

import (
	"fmt"
	"strings"
	"testing"
)

func TestPlainHandoff(t *testing.T) {
	if Handoff(&History{}, "") != "" {
		t.Fatal("empty history produced a handoff")
	}
	h := &History{
		Goals: []string{"first goal", "second goal", "third goal", "fourth goal"},
		Entries: []Entry{
			{Role: RoleUser, Text: "first goal"},
			{Role: RoleOrchestrator, Text: "first reply"},
			{Role: RoleUser, Text: "second goal"},
			{Role: RoleOrchestrator, Text: "HEAD" + strings.Repeat("x", 900) + "TAIL"},
			{Role: RoleUser, Text: "third goal"},
			{Role: RoleSubagent, Text: "subagent output"},
			{Role: RoleError, Text: "error output"},
			{Role: RoleUser, Text: "/model a/one"},
			{Role: RoleOrchestrator, Text: "resumed reply"},
			{Role: RoleUser, Text: "fourth goal"},
		},
		Jobs: []Job{
			{ID: "J1", Harness: "a", Model: "one", State: StateCompleted, Task: "write tests", Result: "all passed"},
			{ID: "J2", Harness: "b", Model: "two", State: StateFailed, Task: "build"},
		},
		Paused:    &Pause{Input: "implement", Job: "J2"},
		Principal: &Pause{Input: "unsent"},
	}
	status := strings.Repeat(" M file.go\n", 12) + "?? new.txt"
	out := Handoff(h, status)
	last := 0
	for _, want := range []string{
		"Relay handoff",
		"subagent paused on quota",
		"previous orchestrator turn paused on quota",
		"First request:\n- first goal",
		"Recent exchanges:\n- User: second goal\n  Orchestrator: HEAD",
		"TAIL\n- User: third goal\n  Orchestrator: resumed reply\n- User: fourth goal",
		"J1 · a/one · completed — write tests => all passed",
		"J2 · b/two · failed — build",
		"Git status:\n M file.go",
		"+3 more",
	} {
		at := strings.Index(out, want)
		if at < last {
			t.Fatalf("handoff missing or misordered %q:\n%s", want, out)
		}
		last = at
	}
	for _, unwanted := range []string{"first reply", "subagent output", "error output", "/model", "new.txt", strings.Repeat("x", 500)} {
		if strings.Contains(out, unwanted) {
			t.Errorf("handoff should not contain %q:\n%s", unwanted, out)
		}
	}
	short := Handoff(&History{Goals: []string{"only"}, Entries: []Entry{{Role: RoleUser, Text: "only"}}}, "")
	if strings.Contains(short, "First request") {
		t.Errorf("first request repeated:\n%s", short)
	}
}

func TestHandoffCoversEightJobsAndEveryPause(t *testing.T) {
	h := History{PausedJobs: []Pause{{Job: "j1"}, {Job: "j2"}}}
	for i := range 10 {
		h.Jobs = append(h.Jobs, Job{ID: fmt.Sprintf("job-%d", i), State: StateCompleted})
	}
	got := Handoff(&h, "")
	if !strings.Contains(got, "2 subagents paused") || strings.Contains(got, "job-1 ") || !strings.Contains(got, "job-2 ") || !strings.Contains(got, "job-9 ") {
		t.Fatal(got)
	}
}

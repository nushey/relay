package session

import (
	"strings"
	"testing"
)

func TestPlainHandoff(t *testing.T) {
	if Handoff(&History{}, "") != "" {
		t.Fatal("empty history produced a handoff")
	}
	h := &History{
		Goals: []string{"first goal", "second goal", "third goal", "fourth goal"},
		Jobs: []Job{
			{ID: "J1", Harness: "a", Model: "one", State: StateCompleted, Task: "write tests", Result: "all passed"},
			{ID: "J2", Harness: "b", Model: "two", State: StateFailed, Task: "build"},
		},
		Paused:    &Pause{Input: "implement", Job: "J2"},
		Principal: &Pause{Input: "unsent"},
	}
	out := Handoff(h, " M file.go\n?? new.txt")
	for _, want := range []string{
		"Relay handoff",
		"second goal",
		"fourth goal",
		"J1 · a/one · completed — write tests => all passed",
		"J2 · b/two · failed — build",
		"Git status:",
		"M file.go",
		"?? new.txt",
		"subagent paused on quota",
		"previous orchestrator turn paused on quota",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("handoff missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "first goal") {
		t.Errorf("handoff should keep only recent goals:\n%s", out)
	}
	if lines := strings.Split(out, "\n"); len(lines) > 26 {
		t.Errorf("handoff exceeded 25 content lines (%d):\n%s", len(lines), out)
	}
}

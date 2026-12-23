package app

import (
	"strings"
	"testing"

	"github.com/nushey/relay/internal/session"
)

func TestJobsCommand(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var output strings.Builder
	a.setUI(captureUI(&output))
	jobs := func() string {
		t.Helper()
		output.Reset()
		if handled, err := a.command(t.Context(), "/jobs"); !handled || err != nil {
			t.Fatalf("/jobs = %v, %v", handled, err)
		}
		return output.String()
	}
	if got := jobs(); got != "No delegations yet.\n" {
		t.Fatalf("empty /jobs = %q", got)
	}
	a.conversation.history.Jobs = []session.Job{
		{ID: "a", Harness: "fake", Model: "m", State: session.StateRunning},
		{ID: "b", Harness: "fake", Model: "m", State: session.StateFailed, Error: "boom"},
		{ID: "c", Harness: "alt", Model: "x", Observed: "x2", State: session.StateCompleted, Result: "done", ConflictFiles: []string{"f", "g"}, WorktreePath: "/wt", PatchPath: "/p"},
	}
	want := strings.Join([]string{
		"[a] fake/m · running",
		"[b] fake/m · failed · unverified model", "boom",
		"[c] alt/x · completed · observed x2", "done", "Conflicts: f, g", "Preserved worktree: /wt", "Saved patch: /p", "",
	}, "\n")
	if got := jobs(); got != want {
		t.Fatalf("/jobs = %q, want %q", got, want)
	}
}

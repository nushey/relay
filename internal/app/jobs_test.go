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

func TestJobsCommandListsActiveAndFinishedJobs(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{Jobs: []session.Job{
		{ID: "done", Harness: "fake", Model: "m", State: session.StateCompleted, Result: "ok", ConflictFiles: []string{"a.go"}, WorktreePath: "/wt/done", PatchPath: "/p/done.patch"},
		{ID: "fail", Harness: "fake", Model: "m", State: session.StateFailed, Error: "boom"},
		{ID: "run", Harness: "fake", Model: "m", State: session.StateRunning},
	}}, nil, nil)
	var output strings.Builder
	a.setUI(captureUI(&output))
	if handled, err := a.command(t.Context(), "/jobs"); !handled || err != nil {
		t.Fatalf("/jobs = %v, %v", handled, err)
	}
	for _, want := range []string{"[done]", "Conflicts: a.go", "Preserved worktree: /wt/done", "Saved patch: /p/done.patch", "[fail]", "[run]"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("/jobs output missing %q:\n%s", want, output.String())
		}
	}
}

func TestJobTitle(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	job := session.Job{ID: "job-2", Harness: "fake", Model: "m"}
	for _, c := range []struct {
		batch []string
		want  string
	}{
		{[]string{"job-2"}, "Subagent · fake/m"},
		{[]string{"job-2", "job-3"}, "Subagent [job-2] · fake/m"},
	} {
		a.coord.Restore(&session.History{Batch: c.batch})
		if got := a.jobTitle(job); got != c.want {
			t.Fatalf("title for batch %v = %q, want %q", c.batch, got, c.want)
		}
	}
}

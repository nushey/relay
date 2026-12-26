package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestJobRowsAndDetailView(t *testing.T) {
	m := &model{width: 80, height: 18, jobRow: -1}
	m.View()
	if m.jobRow != -1 {
		t.Fatal("job rows should be hidden when no jobs exist")
	}
	m.Update(jobsMsg(finishedAndRunningJobs()))
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "2  claude/sonnet   → edit dialog.go") || !strings.Contains(view, "1  codex/gpt       ✓ done") {
		t.Fatalf("missing job rows:\n%s", view)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	detail := ansi.Strip(m.View().Content)
	for _, want := range []string{"→ j2  running   claude/sonnet", "  edit    dialog.go", "partial warning", "› 2  claude/sonnet", "f3 next   esc back"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q in j2 detail view:\n%s", want, detail)
		}
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	detail = ansi.Strip(m.View().Content)
	for _, want := range []string{"✓ j1  completed   codex/gpt · observed gpt-5", "  run     go test ./..."} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q in j1 detail view:\n%s", want, detail)
		}
	}

	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.jobScroll != 3 || m.scroll != 0 {
		t.Fatalf("mouse wheel down should scroll job detail independently: jobScroll=%d scroll=%d", m.jobScroll, m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	detail = ansi.Strip(m.View().Content)
	if !strings.Contains(detail, "run a command: rm -rf /") {
		t.Fatalf("scrolling down j1 did not reveal denied actions:\n%s", detail)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.jobScroll != 0 {
		t.Fatalf("jobScroll = %d, want 0", m.jobScroll)
	}
}

func TestParallelJobMetadataAndWorkers(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobRow: -1}
	m.Update(workMsg{Agent: "Subagent · fake/m", Tool: "Read x", Workers: 3, Cancel: func() {}})
	m.Update(jobsMsg{{ID: "j1", Target: "fake/m", State: "completed", Access: "read", ConflictFiles: []string{"a b.txt"}, WorktreePath: "/wt/j1", PatchPath: "/patches/j1.patch"}})
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"→ 3 subagents running · Read x", "1  fake/m   read   ▲ conflict in a b.txt"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
	detail := strings.Join(m.renderJobDetail(m.jobs[0], 100), "\n")
	for _, want := range []string{"read access", "a b.txt", "/wt/j1", "/patches/j1.patch"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
}

func TestJobDetailWithOnlyPreservationMetadataIsNotWaiting(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobRow: -1}
	for _, job := range []JobView{{ConflictFiles: []string{"a"}}, {WorktreePath: "/wt/j"}, {PatchPath: "/p.patch"}} {
		job.ID, job.State = "j", "completed"
		if detail := strings.Join(m.renderJobDetail(job, 100), "\n"); strings.Contains(detail, "Waiting for output") {
			t.Fatal(detail)
		}
	}
}

func TestJobDetailShowsEffortOnlyWhenSet(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobRow: -1}
	job := JobView{ID: "j1", Target: "fake/m", State: "completed", Effort: "high", Access: "read"}
	if header := ansi.Strip(m.renderJobDetail(job, 100)[0]); !strings.Contains(header, "completed   fake/m · effort high · read access") {
		t.Fatalf("header = %q", header)
	}
	job.Effort = ""
	if header := ansi.Strip(m.renderJobDetail(job, 100)[0]); strings.Contains(header, "effort") {
		t.Fatalf("header without effort = %q", header)
	}
}

func TestJobRowsPutTheOnesThatNeedYouFirst(t *testing.T) {
	m := &model{width: 80, height: 24, jobRow: -1}
	m.Update(jobsMsg{
		{ID: "a", Target: "x/a", State: "running"}, {ID: "b", Target: "x/b", State: "queued"},
		{ID: "c", Target: "x/c", State: "failed", Error: "rate limit reached\nretry"}, {ID: "d", Target: "x/d", State: "running"},
		{ID: "e", Target: "x/e", State: "running"}, {ID: "f", Target: "x/f", State: "running", ConflictFiles: []string{"a.go"}},
		{ID: "g", Target: "x/g", State: "running"},
	})
	view := ansi.Strip(m.View().Content)
	if got := strings.Join(m.jobIDs, ""); got != "fcade" || !strings.Contains(view, "✕ rate limit reached") || !strings.Contains(view, "+2 more") {
		t.Fatalf("job order = %q:\n%s", got, view)
	}
	m.selectedJobID = "b"
	m.View()
	if got := strings.Join(m.jobIDs, ""); got != "fcadb" {
		t.Fatalf("selected job is not listed: %q", got)
	}
}

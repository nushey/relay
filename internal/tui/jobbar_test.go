package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestJobBarAndDetailView(t *testing.T) {
	m := &model{width: 80, height: 18, jobBarRow: -1}
	if bar := m.renderJobBar(80); bar != "" {
		t.Fatalf("job bar should be hidden when no jobs exist, got %q", bar)
	}

	m.Update(jobsMsg(finishedAndRunningJobs()))
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "[1] codex/gpt · completed") || !strings.Contains(view, "[2] claude/sonnet · running") {
		t.Fatalf("job bar missing jobs:\n%s", view)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	detail := ansi.Strip(m.View().Content)
	for _, want := range []string{"Job j2 · claude/sonnet · running", "◌ Editing dialog.go", "partial warning"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q in j2 detail view:\n%s", want, detail)
		}
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	detail = ansi.Strip(m.View().Content)
	for _, want := range []string{"Job j1 · codex/gpt · completed · observed gpt-5", "✓ go test ./..."} {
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
	m := &model{ctx: t.Context(), width: 100, height: 40, jobBarRow: -1}
	m.Update(workMsg{Agent: "Subagent · fake/m", Tool: "Read x", Workers: 3, Cancel: func() {}})
	m.Update(jobsMsg{{ID: "j1", Target: "fake/m", State: "completed", Access: "read", ConflictFiles: []string{"a b.txt"}, WorktreePath: "/wt/j1", PatchPath: "/patches/j1.patch"}})
	view := m.View().Content
	for _, want := range []string{"3 subagents running", "fake/m (read)"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
	assertOmits(t, view, "Read x")
	detail := strings.Join(m.renderJobDetail(m.jobs[0], 100), "\n")
	for _, want := range []string{"read access", "a b.txt", "/wt/j1", "/patches/j1.patch"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
}

func TestJobDetailWithOnlyPreservationMetadataIsNotWaiting(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobBarRow: -1}
	for _, job := range []JobView{{ConflictFiles: []string{"a"}}, {WorktreePath: "/wt/j"}, {PatchPath: "/p.patch"}} {
		job.ID, job.State = "j", "completed"
		if detail := strings.Join(m.renderJobDetail(job, 100), "\n"); strings.Contains(detail, "Waiting for output") {
			t.Fatal(detail)
		}
	}
}

func TestJobDetailShowsEffortOnlyWhenSet(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobBarRow: -1}
	job := JobView{ID: "j1", Target: "fake/m", State: "completed", Effort: "high", Access: "read"}
	if header := ansi.Strip(m.renderJobDetail(job, 100)[0]); !strings.Contains(header, "completed · effort high · read access") {
		t.Fatalf("header = %q", header)
	}
	job.Effort = ""
	if header := ansi.Strip(m.renderJobDetail(job, 100)[0]); strings.Contains(header, "effort") {
		t.Fatalf("header without effort = %q", header)
	}
}

func TestJobBarSpansStartAtColumnTwo(t *testing.T) {
	m := &model{width: 80, height: 18, jobBarRow: -1}
	m.Update(jobsMsg(finishedAndRunningJobs()))
	view := strings.Split(ansi.Strip(m.View().Content), "\n")
	bar := view[m.jobBarRow]
	if !strings.HasPrefix(bar, "  [1] ") || len(m.jobSpans) != 2 {
		t.Fatalf("bar = %q, spans = %+v", bar, m.jobSpans)
	}
	for i, span := range m.jobSpans {
		if chip := ansi.Cut(bar, span.start, span.end); !strings.HasPrefix(chip, fmt.Sprintf("[%d] ", i+1)) {
			t.Fatalf("span %+v covers %q in %q", span, chip, bar)
		}
	}
	first := m.jobSpans[0]
	for _, x := range []int{first.start - 1, first.end} {
		m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: m.jobBarRow})
		if m.selectedJobID != "" {
			t.Fatalf("click at %d selected %q", x, m.selectedJobID)
		}
	}
	for _, x := range []int{first.start, first.end - 1} {
		m.selectedJobID = ""
		m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: m.jobBarRow})
		if m.selectedJobID != first.id {
			t.Fatalf("click at %d selected %q, want %q", x, m.selectedJobID, first.id)
		}
	}
}

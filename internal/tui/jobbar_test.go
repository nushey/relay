package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestJobBarAndDetailView(t *testing.T) {
	m := &model{width: 80, height: 18, jobBarRow: -1}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	m.Update(entryMsg{Role: RoleOrchestrator, Title: "claude/sonnet", Text: "Main chat message"})

	if bar := m.renderJobBar(80); bar != "" {
		t.Fatalf("job bar should be hidden when no jobs exist, got %q", bar)
	}

	jobs := []JobView{
		{
			ID:       "j1",
			Target:   "codex/gpt",
			State:    "completed",
			Observed: "gpt-5",
			Result:   "All **tests** passed.\n" + strings.Repeat("line\n", 15),
			Denied:   []string{"run a command: rm -rf /"},
			Activity: []JobActivity{{ID: "a1", Label: "go test ./...", Done: true}},
		},
		{
			ID:       "j2",
			Target:   "claude/sonnet",
			State:    "running",
			Error:    "partial warning",
			Activity: []JobActivity{{ID: "a2", Label: "Editing dialog.go", Done: false}},
		},
	}
	m.Update(jobsMsg(jobs))
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "[1] codex/gpt · completed") || !strings.Contains(view, "[2] claude/sonnet · running") {
		t.Fatalf("job bar missing jobs:\n%s", view)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if m.selectedJobID != "j2" {
		t.Fatalf("first F3 should open running job j2, got %q", m.selectedJobID)
	}
	detail := ansi.Strip(m.View().Content)
	for _, want := range []string{"Job j2 · claude/sonnet · running", "◌ Editing dialog.go", "partial warning"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q in j2 detail view:\n%s", want, detail)
		}
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if m.selectedJobID != "j1" {
		t.Fatalf("second F3 should cycle to j1, got %q", m.selectedJobID)
	}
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

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if m.selectedJobID != "" {
		t.Fatalf("third F3 should close job view, got %q", m.selectedJobID)
	}

	m.View()
	if m.jobBarRow < 0 || len(m.jobSpans) != 2 {
		t.Fatalf("job bar layout not recorded: row=%d spans=%+v", m.jobBarRow, m.jobSpans)
	}
	first := m.jobSpans[0]
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: first.start + 1, Y: m.jobBarRow})
	if m.selectedJobID != "j1" {
		t.Fatalf("clicking first job did not select j1, got %q", m.selectedJobID)
	}
	typeText(m, "still for orchestrator")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "still for orchestrator" {
		t.Fatalf("composer did not stay bound to orchestrator: %q", got)
	}

	cancelled := 0
	m.Update(workMsg{Agent: "Orchestrator", Cancel: func() { cancelled++ }})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.selectedJobID != "" || cancelled != 0 {
		t.Fatalf("Esc on job view should close without cancelling turn: selected=%q cancelled=%d", m.selectedJobID, cancelled)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cancelled != 1 {
		t.Fatalf("second Esc should cancel turn, cancelled=%d", cancelled)
	}

	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: first.start + 1, Y: m.jobBarRow})
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: first.start + 1, Y: m.jobBarRow})
	if m.selectedJobID != "" {
		t.Fatalf("clicking selected job should toggle off, got %q", m.selectedJobID)
	}
}

func TestParallelJobMetadataAndWorkers(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobBarRow: -1}
	m.Update(workMsg{Agent: "Subagent · fake/m", Tool: "Read x", Workers: 3, Cancel: func() {}})
	m.Update(jobsMsg{{ID: "j1", Target: "fake/m", State: "completed", Access: "read", ConflictFiles: []string{"a b.txt"}, WorktreePath: "/wt/j1", PatchPath: "/patches/j1.patch"}})
	view := m.View().Content
	for _, want := range []string{"3 subagents running · Read x", "fake/m (read)"} {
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
	m := &model{ctx: t.Context(), width: 100, height: 40, jobBarRow: -1}
	for _, job := range []JobView{{ConflictFiles: []string{"a"}}, {WorktreePath: "/wt/j"}, {PatchPath: "/p.patch"}} {
		job.ID, job.State = "j", "completed"
		if detail := strings.Join(m.renderJobDetail(job, 100), "\n"); strings.Contains(detail, "Waiting for output") {
			t.Fatal(detail)
		}
	}
}

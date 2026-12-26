package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func finishedAndRunningJobs() []JobView {
	return []JobView{
		{
			ID:       "j1",
			Target:   "codex/gpt",
			State:    "completed",
			Observed: "gpt-5",
			Result:   "All **tests** passed.\n" + strings.Repeat("line\n", 15),
			Denied:   []string{"run a command: rm -rf /"},
			Activity: []Step{{ID: "a1", Verb: "run", Detail: "go test ./...", Done: true}},
		},
		{
			ID:       "j2",
			Target:   "claude/sonnet",
			State:    "running",
			Error:    "partial warning",
			Activity: []Step{{ID: "a2", Verb: "edit", Detail: "dialog.go"}},
		},
	}
}

func TestJobNavigation(t *testing.T) {
	m := &model{width: 80, height: 18, jobRow: -1}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	m.Update(entryMsg{Role: RoleOrchestrator, Title: "claude/sonnet", Text: "Main chat message"})
	m.Update(jobsMsg(finishedAndRunningJobs()))

	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if m.selectedJobID != "j2" {
		t.Fatalf("first F3 should open running job j2, got %q", m.selectedJobID)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if m.selectedJobID != "j1" {
		t.Fatalf("second F3 should cycle to j1, got %q", m.selectedJobID)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if m.selectedJobID != "" {
		t.Fatalf("third F3 should close job view, got %q", m.selectedJobID)
	}

	m.View()
	if m.jobRow < 0 || !slices.Equal(m.jobIDs, []string{"j2", "j1"}) {
		t.Fatalf("job rows not recorded: row=%d ids=%v", m.jobRow, m.jobIDs)
	}
	clickFirst := func() {
		m.View()
		m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 3, Y: m.jobRow + 1})
	}
	clickFirst()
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

	clickFirst()
	clickFirst()
	if m.selectedJobID != "" {
		t.Fatalf("clicking selected job should toggle off, got %q", m.selectedJobID)
	}
}

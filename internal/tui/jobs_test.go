package tui

import (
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
}

func TestJobNavigation(t *testing.T) {
	m := &model{width: 80, height: 18, jobBarRow: -1}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	m.Update(entryMsg{Role: RoleOrchestrator, Title: "claude/sonnet", Text: "Main chat message"})
	jobs := finishedAndRunningJobs()
	m.Update(jobsMsg(jobs))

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

	jobs[0].State = "queued"
	m.Update(jobsMsg(jobs))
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

func TestF3OpensNewestActiveJob(t *testing.T) {
	for _, state := range []string{"queued", "running", "integrating"} {
		m := &model{width: 80, height: 24, jobBarRow: -1}
		m.Update(jobsMsg{{ID: "job-1", State: "failed"}, {ID: "job-2", State: state}, {ID: "job-3", State: "completed"}})
		for _, want := range []string{"job-2", "job-3", "job-1", ""} {
			m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
			if m.selectedJobID != want {
				t.Fatalf("%s: F3 selected %q, want %q", state, m.selectedJobID, want)
			}
		}
	}
}

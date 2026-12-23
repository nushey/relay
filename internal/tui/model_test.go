package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestClearResetsTranscriptJobsAndTransientState(t *testing.T) {
	var emitted tea.Msg
	ui := UI{Reset: func() { emitted = clearMsg{} }}
	ui.Clear()
	if _, ok := emitted.(clearMsg); !ok {
		t.Fatalf("UI.Clear() emitted %T, want clearMsg", emitted)
	}
	UI{}.Clear()

	m := &model{config: testPickerConfig(), width: 80, height: 24, jobBarRow: 5}
	m.Update(statusMsg{Target: "codex/gpt", DefaultTarget: "claude/sonnet", Repo: "relay"})
	m.Update(modelsMsg{"codex/gpt", "claude/sonnet"})
	m.Update(skillsMsg{{Name: "review", Description: "Review changes"}})
	m.Update(entryMsg{Role: RoleUser, Text: "hello"})
	m.Update(entryMsg{Role: RoleOrchestrator, Text: "world"})
	m.Update(jobsMsg{{ID: "j1", Target: "codex/gpt", State: "running", Result: "working"}})
	m.View()
	m.scroll = 2
	m.selectedJobID = "j1"
	m.jobCycleSteps = 1
	m.jobScroll = 3
	m.picking = true
	m.pickingDefault = true
	m.pickingSkill = true
	m.filter = input{text: []rune("abc"), pos: 3}
	m.selection = 1
	m.cmdSelection = 2
	m.cmdDismissed = true
	m.draft = input{text: []rune("keep me"), pos: 7}

	m.Update(emitted)

	if len(m.entries) != 0 || len(m.jobs) != 0 {
		t.Fatalf("entries/jobs not cleared: entries=%d jobs=%d", len(m.entries), len(m.jobs))
	}
	if m.selectedJobID != "" || m.jobCycleSteps != 0 || m.jobScroll != 0 || m.scroll != 0 {
		t.Fatalf("scroll/job state not cleared: selected=%q steps=%d jobScroll=%d scroll=%d", m.selectedJobID, m.jobCycleSteps, m.jobScroll, m.scroll)
	}
	if m.jobBarRow != -1 || m.jobSpans != nil {
		t.Fatalf("job bar layout not cleared: row=%d spans=%v", m.jobBarRow, m.jobSpans)
	}
	if m.picking || m.pickingDefault || m.pickingSkill || len(m.filter.text) != 0 || m.selection != 0 || m.cmdSelection != 0 || m.cmdDismissed {
		t.Fatalf("transient picker/command state not cleared: picking=%v default=%v skill=%v filter=%q sel=%d cmdSel=%d cmdDismissed=%v",
			m.picking, m.pickingDefault, m.pickingSkill, string(m.filter.text), m.selection, m.cmdSelection, m.cmdDismissed)
	}
	if m.status.Target != "codex/gpt" || m.status.DefaultTarget != "claude/sonnet" || len(m.models) != 2 || len(m.skills) != 1 || string(m.draft.text) != "keep me" {
		t.Fatalf("preserved state disturbed: status=%+v models=%v skills=%v draft=%q", m.status, m.models, m.skills, string(m.draft.text))
	}
	if view := ansi.Strip(m.View().Content); strings.Contains(view, "hello") || strings.Contains(view, "world") || !strings.Contains(view, "Multi-model chat") {
		t.Fatalf("view after clear still shows old content or misses empty state:\n%s", view)
	}
}

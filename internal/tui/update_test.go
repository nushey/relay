package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestWorkShowsAgentToolAndElapsedTime(t *testing.T) {
	m := &model{width: 80, height: 24}
	cancel := func() {}
	if _, cmd := m.Update(workMsg{Agent: "Orchestrator · claude/one", Cancel: cancel}); cmd == nil || !m.ticking {
		t.Fatal("clock not started")
	}
	m.Update(tickMsg(m.started.Add(65 * time.Second)))
	m.Update(workMsg{Agent: "Subagent · codex/two", Tool: "Running go test ./... " + strings.Repeat("long ", 40), Cancel: cancel})
	view := strings.ReplaceAll(ansi.Strip(m.View().Content), "← ", "→ ")
	for _, want := range []string{"  1m 5s", "→ Subagent · codex/two · Running go test ./...", "esc stop"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
	m.Update(workMsg{})
	if _, cmd := m.Update(tickMsg(time.Now())); cmd != nil || m.ticking {
		t.Fatal("clock kept running without work")
	}
	m.Update(workMsg{Cancel: cancel})
	if m.elapsed() != "0s" {
		t.Fatal("clock not reset", m.elapsed())
	}
}

func TestMultilineSkillDescriptionsNormalized(t *testing.T) {
	cfg := Config{
		SkillTrigger: "/skill",
		FormatSkill:  func(name string) string { return "/" + name + " " },
	}
	m := &model{config: cfg, width: 80, height: 24, jobRow: -1}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	m.Update(skillsMsg{
		{Name: "deploy\nnow", Description: "First line\nSecond line\n  Third line"},
		{Name: "review", Description: "Simple\tdescription"},
	})
	if m.skills[0].Name != "deploy now" {
		t.Fatalf("skill name not collapsed: %q", m.skills[0].Name)
	}
	if m.skills[0].Description != "First line Second line Third line" {
		t.Fatalf("skill description not collapsed: %q", m.skills[0].Description)
	}
	typeText(m, "/skill")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	for i, row := range m.panel(80, 24).rows {
		if strings.Contains(row, "\n") {
			t.Fatalf("row %d contains embedded newline: %q", i, row)
		}
		if lipgloss.Width(row) > 80 {
			t.Fatalf("row %d overflows width: %q", i, ansi.Strip(row))
		}
	}
}

func TestStatusAndJobEffortAreSanitized(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobRow: -1}
	m.Update(statusMsg{Effort: "hi\x1bgh"})
	m.Update(jobsMsg{{ID: "j1", Effort: "lo\x1bw"}})
	if m.status.Effort != "high" || m.jobs[0].Effort != "low" {
		t.Fatalf("status effort = %q, job effort = %q", m.status.Effort, m.jobs[0].Effort)
	}
}

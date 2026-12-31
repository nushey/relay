package tui

import (
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestWorkShowsAgentAndElapsedTime(t *testing.T) {
	m := &model{width: 80, height: 24}
	cancel := func() {}
	if _, cmd := m.Update(workMsg{Agent: "Orchestrator · claude/one", Cancel: cancel}); cmd == nil || !m.ticking {
		t.Fatal("clock not started")
	}
	m.Update(tickMsg(m.started.Add(65 * time.Second)))
	m.Update(workMsg{Agent: "Subagent · codex/two", Tool: "Command: go test ./... " + strings.Repeat("long ", 40), Cancel: cancel})
	view := m.View().Content
	for _, want := range []string{"Working 1m5s", "Subagent · codex/two"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
	assertOmits(t, view, "go test")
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
	m := &model{config: cfg, width: 80, height: 24, jobBarRow: -1}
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
	panel, _, _, _ := m.renderPanel(80, 24)
	for i, row := range panel {
		if strings.Contains(row, "\n") {
			t.Fatalf("panel row %d contains embedded newline: %q", i, row)
		}
		if lipgloss.Width(row) > 80 {
			t.Fatalf("panel row %d overflows width: %q", i, ansi.Strip(row))
		}
	}
}

func TestStatusAndJobEffortAreSanitized(t *testing.T) {
	m := &model{ctx: t.Context(), width: 100, height: 40, jobBarRow: -1}
	m.Update(statusMsg{Effort: "hi\x1bgh"})
	m.Update(jobsMsg{{ID: "j1", Effort: "lo\x1bw"}})
	if m.status.Effort != "high" || m.jobs[0].Effort != "low" {
		t.Fatalf("status effort = %q, job effort = %q", m.status.Effort, m.jobs[0].Effort)
	}
}

func TestStructuredStatusIsSanitizedAndCloned(t *testing.T) {
	m := &model{width: 100, height: 40}
	msg := statusMsg{
		Quota:   []QuotaGroup{{Name: "gr\x1boup", Windows: []QuotaWindow{{Label: "5-\x1bhour", LeftPercent: 8, Resets: "18:\x1b04", Low: true}}}},
		Changes: ChangesStatus{Files: 1, Added: 2, Removed: 3, Entries: []ChangeItem{{Path: "a\x1b\nb.go", Status: "\x1bM", Added: 2, Removed: 3, Binary: true}}},
		Routes:  []RouteStatus{{Role: "rese\x1barch", Target: "fake/\x1bm", Effort: "hi\x1bgh"}},
	}
	m.Update(msg)
	quota := []QuotaGroup{{Name: "group", Windows: []QuotaWindow{{Label: "5-hour", LeftPercent: 8, Resets: "18:04", Low: true}}}}
	changes := ChangesStatus{Files: 1, Added: 2, Removed: 3, Entries: []ChangeItem{{Path: "a b.go", Status: "M", Added: 2, Removed: 3, Binary: true}}}
	routes := []RouteStatus{{Role: "research", Target: "fake/m", Effort: "high"}}
	msg.Quota[0].Windows[0].LeftPercent, msg.Changes.Entries[0].Added, msg.Routes[0].Role = 99, 99, "changed"
	if !reflect.DeepEqual(m.status.Quota, quota) || !reflect.DeepEqual(m.status.Changes, changes) || !reflect.DeepEqual(m.status.Routes, routes) {
		t.Fatalf("status = %+v", m.status)
	}
}

func TestStatusFieldsStayOnOneLine(t *testing.T) {
	broken := "a\r\n\nb\rc"
	m := &model{ctx: t.Context(), width: 120, height: 30, jobBarRow: -1}
	m.Update(statusMsg{
		Target: broken, DefaultTarget: broken, Repo: broken, Branch: broken, State: broken, Loading: broken,
		Mode: broken, PendingMode: broken, Effort: broken, WorkMode: broken,
		Quota:   []QuotaGroup{{Name: broken, Windows: []QuotaWindow{{Label: broken, Resets: broken, ResetsShort: broken}}}},
		Changes: ChangesStatus{Files: 1, Partial: true, Entries: []ChangeItem{{Path: broken, Status: broken, Unmeasured: true}}},
		Routes:  []RouteStatus{{Role: broken, Target: broken, Effort: broken, DisplayName: broken, Active: true}},
	})
	const flat = "a b c"
	want := Status{
		Target: flat, DefaultTarget: flat, Repo: flat, Branch: flat, State: flat, Loading: flat,
		Mode: flat, PendingMode: flat, Effort: flat, WorkMode: flat,
		Quota:   []QuotaGroup{{Name: flat, Windows: []QuotaWindow{{Label: flat, Resets: flat, ResetsShort: flat}}}},
		Changes: ChangesStatus{Files: 1, Partial: true, Entries: []ChangeItem{{Path: flat, Status: flat, Unmeasured: true}}},
		Routes:  []RouteStatus{{Role: flat, Target: flat, Effort: flat, DisplayName: flat, Active: true}},
	}
	if !reflect.DeepEqual(m.status, want) {
		t.Fatalf("status = %+v", m.status)
	}
	if rows := strings.Split(m.View().Content, "\n"); len(rows) != m.height {
		t.Fatalf("frame has %d rows, want %d", len(rows), m.height)
	}
}

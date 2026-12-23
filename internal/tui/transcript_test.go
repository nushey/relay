package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestOutputIsSanitizedAndScrolls(t *testing.T) {
	m := &model{width: 50, height: 8}
	m.Update(entryMsg{Role: RoleSystem, Text: "older\n\x1b]52;c;payload\x07\x1b[2J\nmiddle\nlater\nnewest"})
	if strings.ContainsAny(m.entries[0].Text, "\x1b\x07") {
		t.Fatalf("stored terminal controls: %q", m.entries[0].Text)
	}
	if strings.Contains(m.View().Content, "older") {
		t.Fatal("initial viewport did not follow recent output")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if !strings.Contains(m.View().Content, "older") {
		t.Fatal("scroll did not reveal earlier output")
	}
}

func TestPermissionAndQuestionRendering(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.addEntry(Entry{Role: RolePermission, Title: "Subagent · claude/sonnet", Action: "use bash", Text: `{"command":"go test ./...","cwd":"/repo"}`})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow? [y once/s session/N] ", Session: true}, reply})
	if len(m.entries) != 1 {
		t.Fatalf("questionMsg duplicated prompt as system entry: %+v", m.entries)
	}
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"Permission · Subagent · claude/sonnet", "use bash", `"command": "go test ./..."`, "Allow? [y once/s session/N]", "[y] Allow once", "[s] Allow for this session", "[n] Deny"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in permission view:\n%s", want, view)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	<-reply

	mLegacy := &model{width: 80, height: 24}
	mLegacy.addEntry(Entry{Role: RolePermission, Title: "edit files", Text: "a.go"})
	legacyPlain := ansi.Strip(strings.Join(mLegacy.rows(), "\n"))
	if strings.Contains(legacyPlain, "Permission · edit files") || !strings.Contains(legacyPlain, "▎ edit files") {
		t.Fatalf("legacy permission entry without Action rendered unexpectedly:\n%s", legacyPlain)
	}

	m2 := &model{width: 80, height: 24}
	m2.addEntry(Entry{Role: RoleQuestion, Title: "Question 1/2 · Approach", Text: "Which option do you prefer?\n1. Minimal: Keep existing structure\n2. Rewrite: Start fresh"})
	m2.Update(questionMsg{Prompt{Kind: Question, Text: "Option number (empty or Esc cancels): "}, reply})
	if len(m2.entries) != 1 {
		t.Fatalf("questionMsg duplicated question prompt as system entry: %+v", m2.entries)
	}
	qview := ansi.Strip(m2.View().Content)
	for _, want := range []string{"Question 1/2 · Approach", "Which option do you prefer?", "1. Minimal", "Keep existing structure", "2. Rewrite", "Start fresh", "Option number (empty or Esc cancels):"} {
		if !strings.Contains(qview, want) {
			t.Fatalf("missing %q in question view:\n%s", want, qview)
		}
	}

	for _, width := range []int{24, 40, 80} {
		m.width = width
		for _, row := range m.rows() {
			if lipgloss.Width(row) > width {
				t.Fatalf("permission row overflows width %d: %q", width, ansi.Strip(row))
			}
		}
		m2.width = width
		for _, row := range m2.rows() {
			if lipgloss.Width(row) > width {
				t.Fatalf("question row overflows width %d: %q", width, ansi.Strip(row))
			}
		}
	}
}

func TestLiveActivityLifecycleAndSpacing(t *testing.T) {
	m := &model{width: 80, height: 24, jobBarRow: -1}
	m.Update(workMsg{Agent: "Orchestrator · claude/sonnet", Cancel: func() {}})
	m.Update(activityMsg{id: "t1", label: "Running go test\x1b[2J", done: false})
	m.Update(activityMsg{id: "t2", label: "Reading main.go", done: false})

	if len(m.entries) != 2 {
		t.Fatalf("entries = %+v, want 2", m.entries)
	}
	if strings.Contains(m.entries[0].Title, "\x1b") {
		t.Fatalf("activity label not sanitized: %q", m.entries[0].Title)
	}

	rows := m.rows()
	if len(rows) != 2 {
		t.Fatalf("consecutive activity entries should not have blank lines between them, got %d rows: %q", len(rows), rows)
	}
	plain := ansi.Strip(strings.Join(rows, "\n"))
	if !strings.Contains(plain, "◌ Running go test") || !strings.Contains(plain, "◌ Reading main.go") {
		t.Fatalf("missing running indicators:\n%s", plain)
	}

	m.Update(activityMsg{id: "t1", label: "Running go test", done: true})
	if len(m.entries) != 2 || !m.entries[0].Done {
		t.Fatalf("t1 should be updated in place: %+v", m.entries)
	}
	m.Update(workMsg{})
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "✓ Running go test") || !strings.Contains(view, "◌ Reading main.go") {
		t.Fatalf("activity not preserved after turn end:\n%s", view)
	}

	m.scroll = 1
	m.Update(activityMsg{id: "t3", label: "Editing file.go", done: false})
	if m.scroll != 2 {
		t.Fatalf("scroll offset not preserved on new activity: scroll=%d", m.scroll)
	}

	m.Update(activityMsg{id: "t1", label: "Running go test second time", done: false})
	if len(m.entries) != 4 {
		t.Fatalf("reused completed activity id should append new row, got %+v", m.entries)
	}
	if !m.entries[0].Done || m.entries[0].Title != "Running go test" {
		t.Fatalf("completed t1 entry was overwritten: %+v", m.entries[0])
	}
	if m.entries[3].Done || m.entries[3].ID != "t1" || m.entries[3].Title != "Running go test second time" {
		t.Fatalf("new t1 entry wrong: %+v", m.entries[3])
	}
}

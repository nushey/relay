package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestOutputIsSanitizedAndScrolls(t *testing.T) {
	m := &model{width: 50, height: 5}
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

func TestApprovalIsNotRepeatedInTheTranscript(t *testing.T) {
	m := &model{width: 80, height: 24, jobRow: -1}
	m.addEntry(Entry{Role: RolePermission, Title: "claude/sonnet", Action: "use bash", Text: "{}"})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Title: "claude/sonnet", Action: "use bash", Detail: `{"command":"go test ./...","cwd":"/repo"}`, Session: true}, reply})
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"▲ claude/sonnet wants to use bash", `"command": "go test ./..."`, "› n  Deny", "  y  Allow once", "  s  Allow for this session"} {
		if strings.Count(view, want) != 1 {
			t.Fatalf("%q appears %d times:\n%s", want, strings.Count(view, want), view)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	<-reply
	if view = ansi.Strip(m.View().Content); !strings.Contains(view, `Denied · use bash: {"command":"go test ./..."`) {
		t.Fatalf("the decision does not say what was denied:\n%s", view)
	}
}

func TestQuestionRendering(t *testing.T) {
	m := &model{width: 80, height: 24, jobRow: -1}
	m.addEntry(Entry{Role: RoleQuestion, Title: "Question 1/2 · Approach", Text: "Which option do you prefer?\n1. Minimal: Keep existing structure\n2. Rewrite: Start fresh"})
	m.Update(questionMsg{Prompt{Kind: Question, Text: "Option number (empty or Esc cancels): "}, make(chan string, 1)})
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"Question 1/2 · Approach", "Which option do you prefer?", "1  Minimal   Keep existing structure", "2  Rewrite   Start fresh", "▲ Option number (empty or Esc cancels):"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in question view:\n%s", want, view)
		}
	}
	for _, width := range []int{8, 24, 40, 80} {
		m.width = width
		for _, row := range m.rows() {
			if lipgloss.Width(row) > width {
				t.Fatalf("question row overflows width %d: %q", width, ansi.Strip(row))
			}
		}
	}
}

func TestTurnsNameTheSpeakerOnlyWhenItChanges(t *testing.T) {
	m := &model{width: 60, height: 24}
	for _, e := range []Entry{
		{Role: RoleUser, Text: "one"},
		{Role: RoleOrchestrator, Title: "codex/gpt", Text: "first"},
		{Role: RoleUser, Text: "two"},
		{Role: RoleOrchestrator, Title: "codex/gpt", Text: "second"},
		{Role: RoleSubagent, Title: "claude/opus", Text: "third"},
		{Role: RoleOrchestrator, Title: "codex/gpt", Text: "fourth"},
		{Role: RoleError, Text: "claude stopped\nUse /retry"},
		{Role: RoleSystem, Text: "Base branch set to dev"},
	} {
		m.addEntry(e)
	}
	var got []string
	for _, row := range m.rows() {
		got = append(got, strings.TrimRight(ansi.Strip(row), " "))
	}
	want := []string{"› one", "", "  codex/gpt", "  first", "", "› two", "", "  second", "", "  subagent claude/opus", "  third", "", "  codex/gpt", "  fourth", "", "✕ claude stopped", "  Use /retry", "", "  Base branch set to dev"}
	if !slices.Equal(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
}

func TestLiveStepsLifecycle(t *testing.T) {
	m := &model{width: 80, height: 24, jobRow: -1}
	m.Update(workMsg{Agent: "claude/sonnet", Cancel: func() {}})
	m.Update(stepMsg{ID: "t1", Verb: "run", Detail: "go test\x1b[2J\nnow"})
	m.Update(stepMsg{ID: "t2", Verb: "read", Detail: "main.go"})
	if len(m.entries) != 2 || m.entries[0].Step.Detail != "go test[2J now" {
		t.Fatalf("entries = %+v", m.entries)
	}
	m.Update(stepMsg{ID: "t1", Verb: "run", Detail: "go test", Failure: "exit 1", Done: true})
	view := ansi.Strip(m.View().Content)
	if len(m.entries) != 2 || !strings.Contains(view, "✕ run     go test ") || !strings.Contains(view, " exit 1 \n  read    main.go") {
		t.Fatalf("t1 should be updated in place:\n%s", view)
	}
	m.scroll = 1
	m.Update(stepMsg{ID: "t3", Verb: "edit", Detail: "file.go"})
	if m.scroll != 2 {
		t.Fatalf("scroll offset not preserved on a new step: scroll=%d", m.scroll)
	}
	m.Update(stepMsg{ID: "t1", Verb: "run", Detail: "go vet"})
	if len(m.entries) != 4 || m.entries[0].Step.Detail != "go test" || m.entries[3].Step.Detail != "go vet" {
		t.Fatalf("a reused id should append a new step: %+v", m.entries)
	}
}

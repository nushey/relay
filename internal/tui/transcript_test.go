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
	detail := `{"command":"go test ./...","cwd":"/repo"}`
	m.addEntry(Entry{Role: RolePermission, Title: "Subagent · claude/sonnet", Action: "use bash", Text: detail})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow? [y once/s session/N] ", Session: true, Title: "Subagent · claude/sonnet", Action: "use bash", Detail: detail}, reply})
	if rows := ansi.Strip(strings.Join(m.rows(), "\n")); rows != "" {
		t.Fatalf("pending permission shown in transcript:\n%s", rows)
	}
	if len(m.entries) != 1 {
		t.Fatalf("questionMsg duplicated prompt as system entry: %+v", m.entries)
	}
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"Subagent · claude/sonnet wants to use bash", `"command": "go test ./..."`, "[y] Allow once", "[s] Allow for this session", "[n] Deny"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in permission view:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Allow? [") {
		t.Fatalf("redundant prompt text:\n%s", view)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	<-reply
	if got, want := ansi.Strip(strings.Join(m.rows(), "\n")), "✕ Denied · "+detail; got != want {
		t.Fatalf("answered permission = %q, want %q", got, want)
	}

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

	for _, number := range []string{"1. ", "2. "} {
		rows := strings.Join(m2.rows(), "\n")
		if !strings.Contains(rows, styleMuted.Render(number)) || strings.Contains(rows, styleBrand.Render(number)) {
			t.Fatalf("choice number %q is not gray:\n%q", number, rows)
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

func TestSpeakerNaming(t *testing.T) {
	for _, tt := range []struct{ title, name, model string }{
		{"claude/sonnet", "Claude", "sonnet"},
		{"codex/gpt-5", "Codex", "gpt-5"},
		{"agy/gemini-pro", "Antigravity", "gemini-pro"},
		{"unknown/model-x", "Orchestrator", "model-x"},
		{"", "Orchestrator", ""},
	} {
		m := &model{width: 80, height: 24}
		m.addEntry(Entry{Role: RoleOrchestrator, Title: tt.title, Text: "reply"})
		header := m.rows()[0]
		want := "▎ " + tt.name
		if tt.model != "" {
			want += " · " + tt.model
			if !strings.Contains(header, styleMuted.Render(tt.model)) {
				t.Fatalf("%q: model is not gray: %q", tt.title, header)
			}
		}
		if got := ansi.Strip(header); got != want {
			t.Fatalf("%q: header = %q, want %q", tt.title, got, want)
		}
	}

	m := &model{width: 80, height: 24}
	m.addEntry(Entry{Role: RoleSubagent, Title: "[j1] codex/gpt-5", Text: "reply"})
	header := m.rows()[0]
	if got, want := ansi.Strip(header), "▎ Subagent · [j1] codex/gpt-5"; got != want || !strings.Contains(header, styleSubLabel.Render("Subagent")) {
		t.Fatalf("subagent header = %q", header)
	}
}

func TestLiveCommentaryBetweenTools(t *testing.T) {
	m := &model{width: 36, height: 20}
	m.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
	m.Update(entryMsg{Role: RoleCommentary, Title: "codex/model", Text: "Checking **tests**\x07", Turn: 1})
	m.Update(activityMsg{id: "t", label: "go test"})
	m.Update(entryMsg{Role: RoleCommentary, Title: "codex/model", Text: "Checking the documentation for the next step.", Turn: 1})
	m.Update(activityMsg{id: "t", label: "go test", done: true})
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "▎ Checking tests") || strings.Contains(view, "\x07") || !strings.Contains(view, "✓ go test") ||
		strings.Index(view, "Checking tests") > strings.Index(view, "go test") || strings.Index(view, "go test") > strings.Index(view, "Checking the") {
		t.Fatalf("during turn:\n%s", view)
	}
	m.Update(entryMsg{Role: RoleOrchestrator, Title: "codex/model", Text: "Complete", Turn: 1})
	view = ansi.Strip(m.View().Content)
	if strings.Count(view, "▎ Codex") != 1 || strings.Index(view, "▎ Codex") > strings.Index(view, "Checking tests") || strings.Count(view, "Checking tests") != 1 || !strings.Contains(view, "Complete") {
		t.Fatalf("after reply:\n%s", view)
	}
	for _, row := range m.rows() {
		if cells(row) > m.width {
			t.Fatalf("overflow: %q", row)
		}
	}
}

func TestSpeakerHeaderOncePerTurn(t *testing.T) {
	m := &model{width: 80, height: 24}
	view := func(entries ...Entry) string {
		m.entries = entries
		return ansi.Strip(strings.Join(m.rows(), "\n"))
	}
	first := Entry{Role: RoleActivity, Title: "read a.go"}
	second := Entry{Role: RoleActivity, Title: "read b.go"}
	invisible := Entry{Role: RoleCommentary, Title: "codex/m", Text: "&#x07;", Turn: 1}
	if got, want := view(first, invisible, second), view(first, second); got != want {
		t.Errorf("invisible commentary changed spacing:\n%q\n%q", got, want)
	}
	commentary := Entry{Role: RoleCommentary, Title: "codex/m", Text: "Checking", Turn: 1}
	reply := Entry{Role: RoleOrchestrator, Title: "codex/m", Text: "Done", Turn: 1}
	got := view(invisible, first, commentary, second, commentary, reply)
	if strings.Count(got, "▎ Codex · m") != 1 || !strings.Contains(got, "▎ Codex · m\n▎ Checking") || !strings.HasSuffix(strings.TrimRight(got, " "), "  Done") {
		t.Errorf("one turn:\n%s", got)
	}
	next := Entry{Role: RoleOrchestrator, Title: "codex/m", Text: "Final only", Turn: 2}
	if got := view(commentary, reply, next); strings.Count(got, "▎ Codex · m") != 2 || !strings.Contains(got, "▎ Codex · m\n  Final only") {
		t.Errorf("next turn:\n%s", got)
	}
	replayed := Entry{Role: RoleOrchestrator, Title: "codex/m", Text: "Replayed"}
	if got := view(replayed, replayed); strings.Count(got, "▎ Codex · m") != 2 {
		t.Errorf("replay:\n%s", got)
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

func TestStatusOnlySubagentEntriesStack(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.addEntry(Entry{Role: RoleSubagent, Title: "[job-1] running"})
	m.addEntry(Entry{Role: RoleSubagent, Title: "[job-2] running"})
	m.addEntry(Entry{Role: RoleSubagent, Title: "Jobs", Text: "report"})
	m.addEntry(Entry{Role: RoleSubagent, Title: "[job-1] completed"})
	got := strings.Split(ansi.Strip(strings.Join(m.rows(), "\n")), "\n")
	want := []string{
		"▎ Subagent · [job-1] running",
		"▎ Subagent · [job-2] running",
		"",
		"▎ Subagent · Jobs",
		"  report",
		"",
		"▎ Subagent · [job-1] completed",
	}
	for i := range got {
		got[i] = strings.TrimRight(got[i], " ")
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rows = %q", got)
	}
}

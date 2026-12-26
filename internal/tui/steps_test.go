package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func plainRows(m *model) []string {
	var out []string
	for _, row := range m.rows() {
		out = append(out, strings.TrimRight(ansi.Strip(row), " "))
	}
	return out
}

func TestStepsFoldWhenTheAnswerArrives(t *testing.T) {
	m := &model{width: 100, height: 24, jobRow: -1}
	m.Update(workMsg{Agent: "codex/gpt", Cancel: func() {}})
	m.addEntry(Entry{Role: RoleUser, Text: "go"})
	for i, s := range []Step{
		{Verb: "web"}, {Verb: "web"}, {Verb: "web"},
		{Verb: "edit", Detail: "tui/view.go", Files: []string{"tui/view.go"}},
		{Verb: "edit", Detail: "tui/view.go", Files: []string{"tui/view.go"}},
		{Verb: "edit", Detail: "a.go, b.go, c.go", Files: []string{"a.go", "b.go", `x\c.go`}},
		{Verb: "edit", Detail: "broken.go", Files: []string{"broken.go"}, Failure: "failed"},
		{Verb: "run", Detail: "go test", Failure: "exit 1"},
	} {
		s.ID, s.Done = fmt.Sprint(i), true
		m.Update(stepMsg(s))
		if i == 3 {
			m.addEntry(Entry{Role: RoleSystem, Text: "Allowed once · " + strings.Repeat("long ", 40), Fold: true})
			m.addEntry(Entry{Role: RoleSystem, Text: "Denied · rm"})
		}
	}
	if rows := plainRows(m); !slices.Contains(rows, "  web     3 searches") || !strings.HasSuffix(rows[4], "…") || !strings.HasPrefix(rows[4], "  Allowed once") || len(rows) != 10 {
		t.Fatalf("live rows = %q", rows)
	}
	m.addEntry(Entry{Role: RoleOrchestrator, Text: "Done"})
	want := []string{"› go", "", "  8 steps · edited view.go, a.go, b.go, +1 · 2 failed   ctrl+o", "  Denied · rm", "", "  Done"}
	if rows := plainRows(m); !slices.Equal(rows, want) {
		t.Fatalf("folded rows = %q, want %q", rows, want)
	}
	m.Update(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
	if rows := plainRows(m); !slices.Contains(rows, "  edit    a.go, b.go, c.go") || slices.Contains(rows, want[2]) {
		t.Fatalf("open rows = %q", rows)
	}
	m.Update(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
	if rows := plainRows(m); !slices.Equal(rows, want) {
		t.Fatalf("folded again = %q", rows)
	}
}

func TestLiveStepsShowTheLastEight(t *testing.T) {
	m := &model{width: 40, height: 24, jobRow: -1}
	m.Update(workMsg{Agent: "codex/gpt", Cancel: func() {}})
	long := strings.Repeat("word ", 20)
	for i := range 12 {
		m.Update(stepMsg{ID: fmt.Sprint(i), Verb: "run", Detail: fmt.Sprintf("%d %s", i, long)})
	}
	rows := plainRows(m)
	if len(rows) != liveSteps || !strings.HasPrefix(rows[0], "  run     4 ") || !strings.HasSuffix(rows[0], "…") {
		t.Fatalf("live rows = %q", rows)
	}
	m.allSteps = true
	if rows = plainRows(m); len(rows) <= 12 || strings.Contains(strings.Join(rows, ""), "…") {
		t.Fatalf("open rows = %q", rows)
	}
	for _, width := range []int{1, 8, 12, 24} {
		m.width = width
		for _, all := range []bool{false, true} {
			m.allSteps = all
			for _, row := range m.rows() {
				if lipgloss.Width(row) > width {
					t.Fatalf("row overflows width %d: %q", width, ansi.Strip(row))
				}
			}
		}
	}
	m.width, m.allSteps = 40, false
	m.Update(workMsg{})
	if rows = plainRows(m); !slices.Equal(rows, []string{"  12 steps   ctrl+o"}) {
		t.Fatalf("a stopped turn should fold its steps: %q", rows)
	}
}

package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestMouseWheelAndArrowScrolling(t *testing.T) {
	m := &model{width: 50, height: 12}
	var lines []string
	for i := 1; i <= 25; i++ {
		lines = append(lines, "line-"+string(rune('A'+i-1)))
	}
	m.Update(entryMsg{Role: RoleSystem, Text: strings.Join(lines, "\n")})
	view := m.View()
	if view.MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("MouseMode = %v, want MouseModeCellMotion", view.MouseMode)
	}
	if strings.Contains(view.Content, "line-A") {
		t.Fatal("initial viewport did not show bottom")
	}

	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.scroll != 3 {
		t.Fatalf("scroll after wheel up = %d, want 3", m.scroll)
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.scroll != 0 {
		t.Fatalf("scroll after wheel down = %d, want 0", m.scroll)
	}

	m.Update(questionMsg{Prompt{Kind: Question}, make(chan string, 1)})
	typeText(m, "single")
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 1 {
		t.Fatalf("up on single-line draft did not scroll transcript: scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scroll != 0 {
		t.Fatalf("down on single-line draft did not scroll back: scroll=%d", m.scroll)
	}

	m.reply = input{}
	typeText(m, "top")
	m.reply.insert("\n")
	typeText(m, "bottom")
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 0 || m.reply.pos != 3 {
		t.Fatalf("up on second line should move cursor, got scroll=%d pos=%d", m.scroll, m.reply.pos)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 1 {
		t.Fatalf("up on first line should scroll transcript, got scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scroll != 1 || m.reply.pos != 7 {
		t.Fatalf("down on first line should move cursor to second line, got scroll=%d pos=%d", m.scroll, m.reply.pos)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scroll != 0 {
		t.Fatalf("down on bottom line should scroll transcript back, got scroll=%d", m.scroll)
	}

	m.reply = input{}
	typeText(m, strings.Repeat("a", m.editorBodyWidth()+5))
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 0 || m.reply.pos >= m.editorBodyWidth() {
		t.Fatalf("up on wrapped second line should move cursor up, got scroll=%d pos=%d", m.scroll, m.reply.pos)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 1 {
		t.Fatalf("up on wrapped first line should scroll transcript, got scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.scroll <= 1 {
		t.Fatalf("pgup should scroll by page, got scroll=%d", m.scroll)
	}
}

func TestPageStepMatchesViewportWithWrappedJobBar(t *testing.T) {
	var lines []string
	for i := range 60 {
		lines = append(lines, fmt.Sprintf("row-%02d", i))
	}
	for _, height := range []int{9, 12, 14, 24} {
		for _, selected := range []string{"", "job-8"} {
			m := &model{width: 50, height: height, jobBarRow: -1}
			m.Update(entryMsg{Role: RoleSystem, Text: strings.Join(lines, "\n")})
			jobs := numberedJobs(8, "running")
			jobs[7].Result = strings.Join(lines, "\n\n")
			m.Update(jobsMsg(jobs))
			m.selectedJobID = selected
			view := strings.Split(ansi.Strip(m.View().Content), "\n")
			if m.jobBarRow < 0 || len(view) != height {
				t.Fatalf("height %d selected %q: bar row %d, %d lines", height, selected, m.jobBarRow, len(view))
			}
			space := m.jobBarRow - headerRows(height)
			if view[m.jobBarRow-1] == "" {
				space--
			}
			if got := m.pageStep(); got != max(1, space) {
				t.Fatalf("height %d selected %q: pageStep = %d, viewport = %d\n%s", height, selected, got, space, strings.Join(view, "\n"))
			}
		}
	}
}

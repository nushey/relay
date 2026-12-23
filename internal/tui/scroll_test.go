package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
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

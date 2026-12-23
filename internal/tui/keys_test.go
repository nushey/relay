package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestDraftAndPermissionRemainSeparate(t *testing.T) {
	m := &model{width: 80, height: 24}
	m.Update(tea.PasteMsg{Content: "draft during turn"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	permission := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Edit file?\nAllow? [y/N] "}, permission})
	m.Update(tea.PasteMsg{Content: "y"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-permission; got != "n" {
		t.Fatalf("paste became permission: %q", got)
	}
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow? [y/N]"}, permission})
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	select {
	case answer := <-permission:
		t.Fatalf("permission accepted before confirmation: %q", answer)
	default:
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-permission; got != "y" {
		t.Fatalf("explicit approval returned %q", got)
	}

	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, chat})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "draft during turn" {
		t.Fatalf("chat draft = %q", got)
	}
}

func TestPermissionArrowScrolling(t *testing.T) {
	m := &model{width: 50, height: 12, jobBarRow: -1}
	var lines []string
	for i := 1; i <= 25; i++ {
		lines = append(lines, "detail-line-"+string(rune('A'+i-1)))
	}
	m.addEntry(Entry{Role: RolePermission, Title: "Subagent", Action: "run a command", Text: strings.Join(lines, "\n")})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, reply})
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 1 {
		t.Fatalf("up during permission did not scroll up: scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.scroll != 2 {
		t.Fatalf("second up during permission did not scroll up: scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scroll != 1 {
		t.Fatalf("down during permission did not scroll down: scroll=%d", m.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scroll != 0 {
		t.Fatalf("second down during permission did not scroll back: scroll=%d", m.scroll)
	}
}

func TestCtrlCNeedsSecondPress(t *testing.T) {
	cancelled := 0
	m := &model{width: 80, height: 24}
	press := func() tea.Cmd {
		_, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		return cmd
	}
	m.Update(workMsg{Cancel: func() { cancelled++ }})
	typeText(m, "draft")
	if press() != nil || len(m.draft.text) != 0 || cancelled != 0 {
		t.Fatal("first press must clear the draft")
	}
	if !strings.Contains(m.View().Content, "Press Ctrl+C again to quit") {
		t.Fatal(m.View().Content)
	}
	if press() != nil || cancelled != 1 {
		t.Fatal("second press must cancel the turn")
	}
	typeText(m, "x")
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if press() != nil {
		t.Fatal("another key must disarm quit")
	}
	if cmd := press(); cmd == nil || cmd() != tea.Quit() {
		t.Fatal("consecutive press must quit")
	}
}

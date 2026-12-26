package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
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

func TestPermissionArrowsMoveTheChoice(t *testing.T) {
	m := &model{width: 80, height: 24, jobRow: -1}
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?", Session: true}, reply})
	press := func(code rune) { m.Update(tea.KeyPressMsg{Code: code}) }
	for _, step := range []struct {
		code rune
		want string
	}{{tea.KeyUp, "› n  Deny"}, {tea.KeyDown, "› y  Allow once"}, {tea.KeyDown, "› s  Allow for this session"}, {tea.KeyDown, "› s  Allow for this session"}, {tea.KeyUp, "› y  Allow once"}} {
		press(step.code)
		if view := ansi.Strip(m.View().Content); !strings.Contains(view, step.want) {
			t.Fatalf("missing %q:\n%s", step.want, view)
		}
	}
	press(tea.KeyEnter)
	if got := <-reply; got != "y" {
		t.Fatalf("answer = %q", got)
	}
}

func TestPagingScrollsALongCommand(t *testing.T) {
	m := &model{width: 50, height: 16, jobRow: -1}
	m.Update(questionMsg{Prompt{Kind: Permission, Action: "run a command", Detail: "first\n" + strings.Repeat("echo\n", 30) + "last"}, make(chan string, 1)})
	view := func() string { return ansi.Strip(m.View().Content) }
	if !strings.Contains(view(), "first") || strings.Contains(view(), "last") || !strings.Contains(view(), "more lines") {
		t.Fatal(view())
	}
	for range 10 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	}
	if !strings.Contains(view(), "last") || m.scroll != 0 {
		t.Fatal(view())
	}
	for range 10 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	}
	if !strings.Contains(view(), "first") || m.scroll != 0 {
		t.Fatal(view())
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
	if !strings.Contains(m.View().Content, "ctrl+c again to quit") {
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

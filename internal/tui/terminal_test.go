package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestTitleAndProgressFollowTheTurn(t *testing.T) {
	m := &model{width: 80, height: 24, jobRow: -1}
	m.Update(statusMsg{Repo: "relay"})
	check := func(title string, state tea.ProgressBarState) {
		t.Helper()
		view := m.View()
		got := tea.ProgressBarNone
		if view.ProgressBar != nil {
			got = view.ProgressBar.State
		}
		if view.WindowTitle != title || got != state || !view.ReportFocus {
			t.Fatalf("title = %q, progress = %v, focus = %t", view.WindowTitle, got, view.ReportFocus)
		}
	}
	check("⇄ relay", tea.ProgressBarNone)
	m.Update(workMsg{Agent: "x", Cancel: func() {}})
	check("⇄ relay", tea.ProgressBarIndeterminate)
	m.Update(questionMsg{Prompt{Kind: Permission}, make(chan string, 1)})
	check("▲ relay", tea.ProgressBarWarning)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(workMsg{})
	m.Update(questionMsg{Prompt{Kind: Chat}, make(chan string, 1)})
	check("⇄ relay", tea.ProgressBarNone)
}

func TestNotifiesOnlyWhenAway(t *testing.T) {
	m := &model{status: Status{Repo: "relay"}}
	if m.notify("x") != nil {
		t.Fatal("notified while the terminal has focus")
	}
	m.Update(tea.BlurMsg{})
	cmd := m.addQuestion(questionMsg{Prompt{Kind: Permission, Title: "codex/gpt", Action: "run a\x1b command"}, make(chan string, 1)})
	if cmd == nil {
		t.Fatal("no notification while away")
	}
	raw, ok := cmd().(tea.RawMsg)
	if text, _ := raw.Msg.(string); !ok || !strings.HasPrefix(text, "\x1b]9;Relay · relay · codex/gpt wants to run a command\x07") {
		t.Fatalf("notification = %q", raw.Msg)
	}
	if m.addQuestion(questionMsg{Prompt{Kind: Chat}, make(chan string, 1)}) != nil {
		t.Fatal("the composer is not a request for input")
	}
	m.Update(tea.FocusMsg{})
	if m.notify("x") != nil {
		t.Fatal("notified after the focus came back")
	}
}

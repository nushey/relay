package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestCancelledPromptIsDroppedAndUnblocksCaller(t *testing.T) {
	events := make(chan tea.Msg, 4)
	emit := func(msg tea.Msg) { events <- msg }
	turn, cancel := context.WithCancel(t.Context())
	answer := make(chan string, 1)
	m := &model{ctx: t.Context(), width: 80, height: 24}
	go func() { answer <- awaitAnswer(t.Context(), emit, Prompt{Kind: Permission, Ctx: turn}) }()
	m.Update(<-events)
	m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	cancel()
	if got := <-answer; got != "" {
		t.Fatalf("cancelled prompt answered %q", got)
	}
	m.Update(<-events)
	if len(m.questions) != 0 || m.consent != "" {
		t.Fatalf("cancelled prompt kept: questions=%d consent=%q", len(m.questions), m.consent)
	}
	if got := awaitAnswer(t.Context(), emit, Prompt{Kind: Question, Ctx: turn}); got != "" || len(events) != 0 {
		t.Fatalf("already cancelled prompt was emitted: %q", got)
	}
	m.Update(questionMsg{Prompt{Kind: Question, Ctx: turn}, make(chan string, 1)})
	if len(m.questions) != 0 {
		t.Fatal("cancelled question was queued")
	}
}

func TestTurnCancelWithOpenPrompt(t *testing.T) {
	for _, kind := range []Kind{Permission, Question} {
		m := &model{ctx: t.Context(), width: 80, height: 24}
		cancelled := 0
		reply := make(chan string, 1)
		m.Update(workMsg{Agent: "Subagent", Cancel: func() { cancelled++ }})
		m.Update(questionMsg{Prompt{Kind: kind, Text: "Allow?", Title: "Subagent [2] · fake/m", Action: "run a command", Detail: "git push\nsecond"}, reply})
		view := m.View().Content
		for _, want := range []string{"Subagent [2] · fake/m", "run a command"} {
			if !strings.Contains(view, want) {
				t.Fatalf("kind %v view missing %q:\n%s", kind, want, view)
			}
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if cancelled != 0 || len(reply) != 1 {
			t.Fatalf("kind %v Esc should answer the prompt only: cancelled=%d replies=%d", kind, cancelled, len(reply))
		}
		m.Update(questionMsg{Prompt{Kind: kind}, make(chan string, 1)})
		m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		if cancelled != 1 {
			t.Fatalf("kind %v Ctrl+C did not cancel the turn: %d", kind, cancelled)
		}
	}
}

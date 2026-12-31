package tui

import (
	"context"
	"slices"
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

func TestWithdrawnChatPromptKeepsTheQueueAndDraft(t *testing.T) {
	for name, send := range map[string]func(*model){
		"queued message": func(*model) {},
		"typed message":  func(m *model) { m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}) },
	} {
		t.Run(name, func(t *testing.T) {
			events := make(chan tea.Msg, 4)
			emit := func(msg tea.Msg) { events <- msg }
			prompts, withdraw := context.WithCancel(t.Context())
			answer := make(chan string, 1)
			m := &model{ctx: t.Context(), width: 80, height: 24}
			go func() { answer <- awaitAnswer(t.Context(), emit, Prompt{Kind: Chat, Ctx: prompts}) }()
			arrived := <-events
			withdraw()
			if got := <-answer; got != "" {
				t.Fatalf("withdrawn prompt answered %q", got)
			}
			question := arrived.(questionMsg)
			question.prompt.Ctx = nil
			if name == "queued message" {
				m.queue = []queuedMessage{{1, "keep me"}}
			}
			m.draft = input{text: []rune("draft"), pos: 5}
			m.Update(question)
			send(m)
			if name == "queued message" && !slices.Equal(queuedTexts(m), []string{"keep me"}) || string(m.draft.text) != "draft" || len(m.entries) != 0 {
				t.Fatalf("queue = %q draft = %q entries = %+v", queuedTexts(m), string(m.draft.text), m.entries)
			}
			m.Update(<-events)
			if len(m.questions) != 0 {
				t.Fatal("withdrawn prompt kept")
			}
		})
	}
}

func TestAnsweredChatPromptKeepsItsAnswerWhenWithdrawn(t *testing.T) {
	for range 50 {
		prompts, withdraw := context.WithCancel(t.Context())
		m := &model{ctx: t.Context(), width: 80, height: 24, queue: []queuedMessage{{1, "queued"}}}
		emit := func(msg tea.Msg) {
			if question, ok := msg.(questionMsg); ok {
				m.Update(question)
				withdraw()
			}
		}
		if got := awaitAnswer(t.Context(), emit, Prompt{Kind: Chat, Ctx: prompts}); got != "queued" {
			t.Fatalf("taken message = %q", got)
		}
	}
}

func TestPickedCommandOnAWithdrawnPromptGoesToTheApp(t *testing.T) {
	prompts, withdraw := context.WithCancel(t.Context())
	var sent []string
	m := &model{ctx: t.Context(), width: 80, height: 24, models: []string{"fake/m"}}
	m.onCommand = func(text string, _ int) func() { return func() { sent = append(sent, text) } }
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat, Ctx: prompts}, reply})
	m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
	withdraw()
	reply <- ""
	_, run := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if run == nil {
		t.Fatal("picked command lost")
	}
	run()
	if !slices.Equal(sent, []string{"fake/m"}) {
		t.Fatalf("sent = %q", sent)
	}
}

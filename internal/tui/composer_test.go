package tui

import (
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestEscapeCancelsWork(t *testing.T) {
	cancelled := 0
	m := &model{width: 80, height: 24}
	press := func() { m.Update(tea.KeyPressMsg{Code: tea.KeyEscape}) }
	m.Update(workMsg{Cancel: func() { cancelled++ }})
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Permission, Text: "Allow?"}, reply})
	press()
	if got := <-reply; got != "n" || cancelled != 0 {
		t.Fatal("Esc on a permission cancelled the turn", got, cancelled)
	}
	m.Update(questionMsg{Prompt{Kind: Question, Text: "Which?"}, reply})
	press()
	if got := <-reply; got != "" || cancelled != 0 {
		t.Fatal("Esc on a question cancelled the turn", got, cancelled)
	}
	m.Update(tea.PasteMsg{Content: "draft"})
	if !strings.Contains(m.View().Content, "Esc Cancel turn") {
		t.Fatal(m.View().Content)
	}
	press()
	press()
	if cancelled != 1 || !strings.Contains(m.View().Content, "Cancelling") || string(m.draft.text) != "draft" {
		t.Fatal("Esc did not cancel once", cancelled, m.View().Content)
	}
	m.Update(workMsg{})
	m.Update(questionMsg{Prompt{Kind: Chat, Text: "> "}, reply})
	press()
	if cancelled != 1 || strings.Contains(m.View().Content, "Cancel") {
		t.Fatal(m.View().Content)
	}
}

func TestEscapeCancelFirst(t *testing.T) {
	for name, cancelFirst := range map[string]bool{"cancel first": true, "panel first": false} {
		t.Run(name, func(t *testing.T) {
			cancelled := 0
			m := &model{config: Config{Commands: []CommandHint{{Name: "/mcp"}}}, width: 80, height: 24}
			m.Update(workMsg{Cancel: func() { cancelled++ }, CancelFirst: cancelFirst})
			m.jobs, m.selectedJobID = []JobView{{ID: "j1"}}, "j1"
			typeText(m, "/m")
			m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			if cancelFirst && (cancelled != 1 || m.selectedJobID != "j1") {
				t.Fatal("first Esc did not cancel", cancelled, m.selectedJobID)
			}
			if !cancelFirst {
				if !m.cmdDismissed || cancelled != 0 || m.selectedJobID != "j1" {
					t.Fatal("first Esc did not close the command popup", cancelled, m.selectedJobID)
				}
				m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			}
			if !cancelFirst && (cancelled != 0 || m.selectedJobID != "") {
				t.Fatal("first Esc did not clear the job selection", cancelled, m.selectedJobID)
			}
		})
	}
}

func TestMultilinePromptEditing(t *testing.T) {
	m := &model{width: 80, height: 24}
	chat := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, chat})
	typeText(m, "first")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	typeText(m, "second")
	m.Update(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	typeText(m, "third")
	if got := string(m.draft.text); got != "first\nsecond\nthird" {
		t.Fatalf("draft = %q", got)
	}
	m.Update(tea.PasteMsg{Content: "\nfourth\nfifth"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-chat; got != "first\nsecond\nthird\nfourth\nfifth" {
		t.Fatalf("submitted = %q", got)
	}
}

func TestPromptHistory(t *testing.T) {
	m := &model{width: 80, height: 24, config: Config{Commands: []CommandHint{{Name: "/help"}}}}
	reply := make(chan string, 8)
	send := func(text string) {
		m.Update(questionMsg{Prompt{Kind: Chat}, reply})
		m.draft = input{}
		typeText(m, text)
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	}
	send("first")
	send("/help")
	send("/help")
	m.clear()
	typeText(m, "unsent")
	for _, step := range []struct {
		code rune
		want string
	}{{tea.KeyUp, "/help"}, {tea.KeyUp, "first"}, {tea.KeyUp, "first"}, {tea.KeyDown, "/help"}, {tea.KeyDown, "unsent"}, {tea.KeyDown, "unsent"}} {
		m.Update(tea.KeyPressMsg{Code: step.code})
		if got := string(m.draft.text); got != step.want || m.commandMatches() != nil {
			t.Fatalf("draft = %q, want %q", got, step.want)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	typeText(m, "!")
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := string(m.draft.text); got != "/help!" {
		t.Fatalf("edited recall lost: %q", got)
	}
}

func TestTabTogglesWorkModeOnlyFromTheComposer(t *testing.T) {
	toggled, published := 0, 0
	m := &model{config: testPickerConfig(), width: 80, height: 24}
	UI{BindToggleWorkMode: func(fn func() func()) { m.onToggleWorkMode = fn }}.SetToggleWorkMode(func() func() {
		toggled++
		return func() { published++ }
	})
	tab := tea.KeyPressMsg{Code: tea.KeyTab}
	toggles := func(state string) {
		t.Helper()
		before, sent, draft := toggled, published, string(m.draft.text)
		_, cmd := m.Update(tab)
		if cmd == nil || toggled != before+1 || published != sent {
			t.Fatalf("%s: toggle must flip in Update and publish as a command", state)
		}
		cmd()
		if published != sent+1 || string(m.draft.text) != draft {
			t.Fatalf("%s: published = %d, draft = %q", state, published, string(m.draft.text))
		}
	}
	ignores := func(state string) {
		t.Helper()
		before := toggled
		if _, cmd := m.Update(tab); cmd != nil || toggled != before {
			t.Fatalf("%s: tab toggled the work mode", state)
		}
	}
	reply := make(chan string, 1)
	answer := func(prompt Prompt) {
		t.Helper()
		m.Update(questionMsg{prompt, reply})
		ignores(prompt.Text)
		press(m, tea.KeyEscape)
		<-reply
	}

	ignores("neither chat nor work")
	m.Update(statusMsg{Loading: "Resuming session…"})
	ignores("loading")
	m.Update(statusMsg{})

	m.Update(questionMsg{Prompt{Kind: Chat}, reply})
	typeText(m, "draft")
	toggles("idle chat")
	m.draft = input{}
	typeText(m, "/")
	toggles("command popup")
	m.draft = input{}

	m.Update(modelsMsg{"claude/a", "codex/b"})
	for _, open := range []func(){m.pick, m.pickDefault} {
		open()
		ignores("model picker")
		press(m, tea.KeyEscape)
	}
	m.Update(skillsMsg{{Name: "plan"}})
	m.pickSkill()
	ignores("skill picker")
	press(m, tea.KeyEscape)

	m.questions = nil
	m.Update(workMsg{Agent: "Orchestrator", Cancel: func() {}})
	toggles("active turn")
	answer(Prompt{Kind: Permission, Text: "Allow?"})
	answer(Prompt{Kind: Question, Text: "Why?"})
	answer(Prompt{Kind: Select, Text: "Pick", Options: []SelectOption{{Label: "One", Value: "1"}}})

	m.onToggleWorkMode = func() func() { return nil }
	ignores("refused")
	m.onToggleWorkMode = nil
	ignores("unbound")
	UI{}.SetToggleWorkMode(func() func() { return nil })
}

func TestTabFlipsWorkModeBeforeTheFollowingEnter(t *testing.T) {
	var mode atomic.Value
	mode.Store("code")
	m := &model{width: 80, height: 24}
	m.onToggleWorkMode = func() func() {
		mode.Store("plan")
		return func() {}
	}
	reply := make(chan string, 1)
	m.Update(questionMsg{Prompt{Kind: Chat}, reply})
	typeText(m, "plan the parser")
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := <-reply; got != "plan the parser" || mode.Load() != "plan" {
		t.Fatalf("submitted %q in %v", got, mode.Load())
	}
}

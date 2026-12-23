package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestWordDeletionAndClear(t *testing.T) {
	run := func(in *input, key tea.KeyPressMsg) { in.key(key) }
	ctrlW := tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl}
	ctrlBS := tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModCtrl}
	ctrlDel := tea.KeyPressMsg{Code: tea.KeyDelete, Mod: tea.ModCtrl}
	ctrlU := tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}

	in := input{text: []rune("hello world   "), pos: 14}
	run(&in, ctrlW)
	if got, pos := string(in.text), in.pos; got != "hello " || pos != 6 {
		t.Fatalf("ctrl+w = %q (pos %d), want %q (pos 6)", got, pos, "hello ")
	}
	run(&in, ctrlBS)
	if got, pos := string(in.text), in.pos; got != "" || pos != 0 {
		t.Fatalf("ctrl+backspace = %q (pos %d), want empty (pos 0)", got, pos)
	}

	in = input{text: []rune("one   two three"), pos: 3}
	run(&in, ctrlDel)
	if got, pos := string(in.text), in.pos; got != "one three" || pos != 3 {
		t.Fatalf("ctrl+delete = %q (pos %d), want %q (pos 3)", got, pos, "one three")
	}
	run(&in, ctrlDel)
	if got, pos := string(in.text), in.pos; got != "one" || pos != 3 {
		t.Fatalf("second ctrl+delete = %q (pos %d), want %q (pos 3)", got, pos, "one")
	}

	m := &model{config: testPickerConfig(), width: 80, height: 24}
	answer := make(chan string, 1)
	m.Update(modelsMsg{"claude/one", "codex/two"})
	m.Update(questionMsg{Prompt{Kind: Chat}, answer})
	typeText(m, "alpha beta gamma")
	m.Update(ctrlW)
	if string(m.draft.text) != "alpha beta " {
		t.Fatalf("draft after ctrl+w = %q", string(m.draft.text))
	}
	m.Update(ctrlU)
	if string(m.draft.text) != "" {
		t.Fatalf("draft after ctrl+u = %q", string(m.draft.text))
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
	typeText(m, "claude one")
	m.Update(ctrlBS)
	if string(m.filter.text) != "claude " {
		t.Fatalf("filter after ctrl+backspace = %q", string(m.filter.text))
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(questionMsg{Prompt{Kind: Question, Text: "Why?"}, make(chan string, 1)})
	m.questions = m.questions[:1]
	m.questions[0].prompt = Prompt{Kind: Question, Text: "Why?"}
	typeText(m, "first second third")
	m.Update(ctrlW)
	if string(m.reply.text) != "first second " {
		t.Fatalf("reply after ctrl+w = %q", string(m.reply.text))
	}
}

func TestWordMovement(t *testing.T) {
	m := &model{width: 80, height: 24}
	typeText(m, "one two  three")
	for _, step := range []struct {
		code rune
		pos  int
	}{{tea.KeyLeft, 9}, {tea.KeyLeft, 4}, {tea.KeyRight, 7}} {
		m.Update(tea.KeyPressMsg{Code: step.code, Mod: tea.ModCtrl})
		if m.draft.pos != step.pos {
			t.Fatalf("pos = %d, want %d", m.draft.pos, step.pos)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModAlt})
	if got := string(m.draft.text); got != "one   three" {
		t.Fatalf("draft = %q", got)
	}
}

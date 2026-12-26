package tui

import (
	"cmp"
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *model) key(key tea.KeyPressMsg) tea.Cmd {
	if m.viewingDiff() {
		m.quitArmed = false
		m.diffKey(key)
		return nil
	}
	if key.String() == "ctrl+c" {
		return m.interrupt()
	}
	m.quitArmed = false
	switch key.String() {
	case "ctrl+o":
		m.allSteps = !m.allSteps
		m.clampScroll()
		return nil
	case "pgup":
		m.page(1)
		return nil
	case "pgdown":
		m.page(-1)
		return nil
	}
	if m.permission() {
		m.consentKey(key)
		return nil
	}
	if m.question() && key.String() == "esc" {
		m.reply = input{}
		m.answer("", RoleSystem, "Answer cancelled")
		return nil
	}
	switch {
	case m.selecting():
		m.selectKey(key)
	case m.picking:
		m.modelKey(key)
	case m.pickingDefault:
		m.defaultModelKey(key)
	case m.pickingSkill:
		m.skillKey(key)
	default:
		return m.editorKey(key)
	}
	return nil
}

func (m *model) consentKey(key tea.KeyPressMsg) {
	choices := m.approvals()
	switch strings.ToLower(key.String()) {
	case "up":
		m.consent = choices[max(0, m.approvalChoice()-1)].key
	case "down":
		m.consent = choices[min(len(choices)-1, m.approvalChoice()+1)].key
	case "y", "n":
		m.consent = strings.ToLower(key.String())
	case "s":
		if m.questions[0].prompt.Session {
			m.consent = "s"
		}
	case "enter":
		m.decide(cmp.Or(m.consent, "n"))
	case "esc":
		m.decide("n")
	}
}

func (m *model) interrupt() tea.Cmd {
	editor := m.editor()
	switch {
	case len(editor.text) != 0:
		*editor = input{}
		m.cmdDismissed = false
		m.cmdSelection = 0
	case m.cancellable():
		m.stopping = true
		m.work.Cancel()
	case m.quitArmed:
		return tea.Quit
	}
	m.quitArmed = true
	return nil
}

func (m *model) cancellable() bool {
	return !m.chat() && m.work.Cancel != nil && !m.stopping
}

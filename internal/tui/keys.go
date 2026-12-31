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
	case "f4":
		m.toggleSidebar()
		return nil
	case "f6":
		if m.sidebarFocused() {
			m.unfocusSidebar()
		} else if m.focusSidebar() {
			m.revealSidebarSelection()
		}
		return nil
	}
	if m.sidebarFocused() {
		if key.String() == "f2" {
			m.openModels()
		} else {
			m.sidebarKey(key.String())
		}
		return nil
	}
	switch key.String() {
	case "pgup":
		m.scrollBy(max(1, m.pageStep()))
		return nil
	case "pgdown":
		m.scrollBy(-max(1, m.pageStep()))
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
	case m.picker == pickerModel:
		return m.modelKey(key)
	case m.picker == pickerDefault:
		return m.defaultModelKey(key)
	case m.picker == pickerSkill:
		return m.skillKey(key)
	default:
		return m.editorKey(key)
	}
	return nil
}

func (m *model) consentKey(key tea.KeyPressMsg) {
	switch strings.ToLower(key.String()) {
	case "up":
		m.scrollConsent(-1)
	case "down":
		m.scrollConsent(1)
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

func (m *model) scrollConsent(delta int) {
	m.consentScroll += delta
	m.renderPanel(m.mainWidth(), max(1, m.height))
}

func (m *model) interrupt() tea.Cmd {
	editor := m.editor()
	switch {
	case len(editor.text) != 0:
		*editor = input{}
		m.resetCommands()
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

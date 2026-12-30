package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *model) editorKey(key tea.KeyPressMsg) tea.Cmd {
	editor := m.editor()
	cmdMatches := m.commandMatches()
	switch key.String() {
	case "shift+tab":
		return m.cycleMode()
	case "tab":
		return m.toggleWorkMode()
	case "esc":
		m.escape(cmdMatches)
	case "f3":
		m.cycleJob()
	case "f2":
		m.openModels()
	case "up":
		m.arrow(editor, cmdMatches, -1)
	case "down":
		m.arrow(editor, cmdMatches, 1)
	case "shift+enter", "ctrl+j":
		if !m.question() {
			editor.insert("\n")
			m.resetCommands()
		}
	case "enter":
		m.enter(editor, cmdMatches)
	default:
		m.edit(editor, key)
	}
	return nil
}

func (m *model) cycleMode() tea.Cmd {
	if m.question() {
		return nil
	}
	return command(m.onCycleMode)
}

func (m *model) toggleWorkMode() tea.Cmd {
	if m.onToggleWorkMode == nil || !m.chat() && (m.question() || m.work.Cancel == nil) {
		return nil
	}
	return command(m.onToggleWorkMode())
}

func command(fn func()) tea.Cmd {
	if fn == nil {
		return nil
	}
	return func() tea.Msg {
		fn()
		return nil
	}
}

func (m *model) escape(cmdMatches []CommandHint) {
	if m.work.CancelFirst && m.cancellable() {
		m.stopping = true
		m.work.Cancel()
		return
	}
	if len(cmdMatches) > 0 {
		m.cmdDismissed = true
		return
	}
	if m.selectedJobIdx() >= 0 {
		m.clearJobSelection()
		return
	}
	if m.cancellable() {
		m.stopping = true
		m.work.Cancel()
	}
}

func (m *model) openModels() {
	if m.chat() {
		if len(m.models) == 0 {
			m.addEntry(Entry{Role: RoleSystem, Text: "No models available."})
		} else {
			m.pick()
		}
	}
}

func (m *model) arrow(editor *input, cmdMatches []CommandHint, delta int) {
	if len(cmdMatches) > 0 {
		next := m.cmdSelection + delta
		if delta > 0 {
			next = min(len(cmdMatches)-1, next)
		}
		m.cmdSelection = max(0, next)
		return
	}
	if m.question() && m.questions[0].prompt.Secret || !moveVertical(editor, m.editorBodyWidth(), delta) {
		if editor == &m.draft && m.selectedJobIdx() < 0 {
			m.recall(-delta)
		} else {
			m.scrollBy(-delta)
		}
	}
}

func (m *model) enter(editor *input, cmdMatches []CommandHint) {
	if len(cmdMatches) > 0 && m.completeCommand(editor, cmdMatches) {
		return
	}
	if len(m.questions) == 0 {
		return
	}
	value := string(editor.text)
	if m.chat() {
		m.remember(value)
	}
	if m.openPicker(editor, value) {
		return
	}
	m.submit(editor, value)
}

func (m *model) completeCommand(editor *input, cmdMatches []CommandHint) bool {
	idx := max(0, min(m.cmdSelection, len(cmdMatches)-1))
	selected := cmdMatches[idx].Name
	if string(editor.text) != selected {
		editor.text = []rune(selected)
		editor.pos = len(editor.text)
		m.cmdSelection = 0
		return true
	}
	return false
}

func (m *model) openPicker(editor *input, value string) bool {
	if !m.chat() {
		return false
	}
	trigger := strings.TrimSpace(value)
	var open func()
	switch {
	case m.config.PickTrigger != "" && trigger == m.config.PickTrigger && len(m.models) != 0:
		open = m.pick
	case m.config.DefaultTrigger != "" && trigger == m.config.DefaultTrigger && len(m.models) != 0:
		open = m.pickDefault
	case m.config.SkillTrigger != "" && trigger == m.config.SkillTrigger && len(m.skills) != 0:
		open = m.pickSkill
	default:
		return false
	}
	*editor = input{}
	m.resetCommands()
	open()
	return true
}

func (m *model) submit(editor *input, value string) {
	if !m.chat() || strings.TrimSpace(value) != "" {
		*editor = input{}
		m.resetCommands()
		role, label := RoleUser, value
		if !m.chat() {
			role = RoleSystem
			if m.questions[0].prompt.Secret {
				label = "Hidden answer"
			}
		}
		m.answer(value, role, label)
	}
}

func (m *model) edit(editor *input, key tea.KeyPressMsg) {
	before := ""
	if editor == &m.draft {
		before = string(editor.text)
	}
	editor.key(key)
	if editor == &m.draft && string(editor.text) != before {
		m.resetCommands()
	}
}

func (m *model) remember(prompt string) {
	m.recalled = 0
	if strings.TrimSpace(prompt) == "" || len(m.history) != 0 && m.history[len(m.history)-1] == prompt {
		return
	}
	m.history = append(m.history, prompt)
}

func (m *model) recall(delta int) {
	if m.recalled > 0 && string(m.draft.text) != m.history[len(m.history)-m.recalled] {
		m.recalled = 0
	}
	next := m.recalled + delta
	if next < 0 || next > len(m.history) {
		return
	}
	if m.recalled == 0 {
		m.unsent = m.draft
	}
	m.recalled = next
	if next == 0 {
		m.draft = m.unsent
	} else {
		text := []rune(m.history[len(m.history)-next])
		m.draft = input{text: text, pos: len(text)}
	}
	m.cmdDismissed = true
	m.cmdSelection = 0
}

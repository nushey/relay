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
		return m.enter(editor, cmdMatches)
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
	if m.composing() {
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
		switch {
		case editor != &m.draft || m.selectedJobIdx() >= 0:
			m.scrollBy(-delta)
		case delta < 0 && len(editor.text) == 0 && len(m.queue) > 0:
			m.unqueue()
		default:
			m.recall(-delta)
		}
	}
}

func (m *model) enter(editor *input, cmdMatches []CommandHint) tea.Cmd {
	if len(cmdMatches) > 0 && m.completeCommand(editor, cmdMatches) {
		return nil
	}
	if len(m.questions) == 0 {
		if m.work.Cancel != nil {
			return m.enterDuringWork(editor)
		}
		return nil
	}
	value := string(editor.text)
	if m.chat() {
		m.remember(value)
	}
	if !m.openPicker(editor, value) {
		m.submit(editor, value)
	}
	return nil
}

func (m *model) enterDuringWork(editor *input) tea.Cmd {
	value := string(editor.text)
	if !m.isCommand(value) {
		m.enqueue()
		return nil
	}
	if m.openPicker(editor, value) {
		m.remember(value)
		return nil
	}
	run := m.send(value)
	if run != nil {
		m.remember(value)
		*editor = input{}
		m.resetCommands()
	}
	return run
}

func (m *model) send(text string) tea.Cmd {
	if m.onCommand == nil {
		return nil
	}
	run := m.onCommand(text, m.queued)
	if run == nil {
		return nil
	}
	m.scroll = 0
	m.addEntry(Entry{Role: RoleUser, Text: text})
	return command(run)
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
	if !m.composing() {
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
		draft := *editor
		*editor = input{}
		m.resetCommands()
		role, label := RoleUser, value
		if !m.chat() {
			role = RoleSystem
			if m.questions[0].prompt.Secret {
				label = "Hidden answer"
			}
		}
		if !m.answer(value, role, label) {
			*editor = draft
		}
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

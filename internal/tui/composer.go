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
	case "esc":
		m.escape(cmdMatches)
	case "f3":
		m.cycleJob()
	case "f2":
		m.openModels()
	case "up":
		m.arrowUp(editor, cmdMatches)
	case "down":
		m.arrowDown(editor, cmdMatches)
	case "shift+enter", "ctrl+j":
		if !m.question() {
			editor.insert("\n")
			m.cmdDismissed = false
			m.cmdSelection = 0
		}
	case "enter":
		m.enter(editor, cmdMatches)
	default:
		m.edit(editor, key)
	}
	return nil
}

func (m *model) cycleMode() tea.Cmd {
	if !m.question() && m.onCycleMode != nil {
		fn := m.onCycleMode
		return func() tea.Msg {
			fn()
			return nil
		}
	}
	return nil
}

func (m *model) escape(cmdMatches []CommandHint) {
	if len(cmdMatches) > 0 {
		m.cmdDismissed = true
		return
	}
	if m.selectedJobIdx() >= 0 {
		m.selectedJobID = ""
		m.jobCycleSteps = 0
		m.jobScroll = 0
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

func (m *model) arrowUp(editor *input, cmdMatches []CommandHint) {
	if len(cmdMatches) > 0 {
		m.cmdSelection = max(0, m.cmdSelection-1)
		return
	}
	if m.question() && m.questions[0].prompt.Secret || !moveVertical(editor, m.editorBodyWidth(), -1) {
		if editor == &m.draft && m.selectedJobIdx() < 0 {
			m.recall(1)
		} else {
			m.scrollBy(1)
		}
	}
}

func (m *model) arrowDown(editor *input, cmdMatches []CommandHint) {
	if len(cmdMatches) > 0 {
		m.cmdSelection = max(0, min(len(cmdMatches)-1, m.cmdSelection+1))
		return
	}
	if m.question() && m.questions[0].prompt.Secret || !moveVertical(editor, m.editorBodyWidth(), 1) {
		if editor == &m.draft && m.selectedJobIdx() < 0 {
			m.recall(-1)
		} else {
			m.scrollBy(-1)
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
	if m.chat() && m.config.PickTrigger != "" && strings.TrimSpace(value) == m.config.PickTrigger && len(m.models) != 0 {
		*editor = input{}
		m.cmdDismissed = false
		m.cmdSelection = 0
		m.pick()
		return true
	}
	if m.chat() && m.config.DefaultTrigger != "" && strings.TrimSpace(value) == m.config.DefaultTrigger && len(m.models) != 0 {
		*editor = input{}
		m.cmdDismissed = false
		m.cmdSelection = 0
		m.pickDefault()
		return true
	}
	if m.chat() && m.config.SkillTrigger != "" && strings.TrimSpace(value) == m.config.SkillTrigger && len(m.skills) != 0 {
		*editor = input{}
		m.cmdDismissed = false
		m.cmdSelection = 0
		m.pickSkill()
		return true
	}
	return false
}

func (m *model) submit(editor *input, value string) {
	if !m.chat() || strings.TrimSpace(value) != "" {
		*editor = input{}
		m.cmdDismissed = false
		m.cmdSelection = 0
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
		m.cmdDismissed = false
		m.cmdSelection = 0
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

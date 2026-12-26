package tui

import (
	"slices"
	"strings"
)

func (m *model) editor() *input {
	if len(m.questions) > 0 && !m.chat() {
		return &m.reply
	}
	return &m.draft
}

func (m *model) kind() Kind {
	if len(m.questions) == 0 {
		return -1
	}
	return m.questions[0].prompt.Kind
}

func (m *model) chat() bool { return m.kind() == Chat }

func (m *model) question() bool { return m.kind() == Question }

func (m *model) selecting() bool { return m.kind() == Select }

func (m *model) permission() bool { return m.kind() == Permission || m.kind() == Confirm }

func (m *model) decide(choice string) {
	if m.kind() == Confirm {
		m.answer(choice, RoleSystem, map[string]string{"y": "Yes", "n": "No"}[choice])
		return
	}
	m.collapsePermission(choice)
	m.answerQuiet(choice)
}

func (m *model) pendingPermission() int {
	if m.kind() != Permission {
		return -1
	}
	prompt := m.questions[0].prompt
	for i := len(m.entries) - 1; i >= 0; i-- {
		e := m.entries[i]
		if e.Role == RolePermission && !e.Done && e.Title == prompt.Title && e.Action == prompt.Action && e.Text == prompt.Detail {
			return i
		}
	}
	return -1
}

func (m *model) collapsePermission(choice string) {
	prompt := m.questions[0].prompt
	text := map[string]string{"y": "✓ Allowed once", "s": "✓ Allowed for session", "n": "✕ Denied"}[choice]
	for _, line := range strings.Split(prompt.Detail+"\n"+prompt.Action, "\n") {
		if summary := strings.TrimSpace(line); summary != "" {
			text += " · " + summary
			break
		}
	}
	entry := Entry{Role: RolePermission, Text: text, Done: true}
	if i := m.pendingPermission(); i >= 0 {
		m.entries[i] = entry
		return
	}
	m.addEntry(entry)
}

func (m *model) answer(value string, role Role, label string) {
	m.addEntry(Entry{Role: role, Text: label})
	m.answerQuiet(value)
}

func (m *model) answerQuiet(value string) {
	m.scroll = 0
	m.consent = ""
	m.consentScroll = 0
	m.questions[0].reply <- value
	m.questions = m.questions[1:]
	if m.selecting() {
		m.initSelect()
	}
}

func (m *model) dropQuestion(reply chan string) {
	idx := slices.IndexFunc(m.questions, func(q questionMsg) bool { return q.reply == reply })
	if idx < 0 {
		return
	}
	m.questions = slices.Delete(m.questions, idx, idx+1)
	if idx != 0 {
		return
	}
	m.consent = ""
	m.consentScroll = 0
	m.reply = input{}
	m.filter = input{}
	if m.selecting() {
		m.initSelect()
	}
}

func (m *model) addQuestion(msg questionMsg) {
	if msg.prompt.Ctx != nil && msg.prompt.Ctx.Err() != nil {
		return
	}
	msg.prompt.Text = safeText(msg.prompt.Text)
	msg.prompt.Title = safeText(msg.prompt.Title)
	msg.prompt.Action = safeText(msg.prompt.Action)
	msg.prompt.Detail = safeText(msg.prompt.Detail)
	if len(msg.prompt.Options) > 0 {
		opts := make([]SelectOption, len(msg.prompt.Options))
		for i, opt := range msg.prompt.Options {
			opts[i] = SelectOption{
				Label:  safeText(opt.Label),
				Value:  opt.Value,
				Active: opt.Active,
			}
		}
		msg.prompt.Options = opts
	}
	if len(m.questions) == 0 {
		m.consentScroll = 0
	}
	m.questions = append(m.questions, msg)
	if msg.prompt.Kind != Chat {
		m.scroll = 0
		m.selectedJobID = ""
		m.jobCycleSteps = 0
		m.jobScroll = 0
	}
	if msg.prompt.Kind == Select {
		m.picking = false
		m.pickingDefault = false
		m.pickingSkill = false
		if len(m.questions) == 1 {
			m.initSelect()
		}
	}
}

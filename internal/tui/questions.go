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

func (m *model) composing() bool {
	return m.chat() || len(m.questions) == 0 && m.work.Cancel != nil
}

func (m *model) permission() bool { return m.kind() == Permission }

func (m *model) decide(choice string) {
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

func (m *model) answer(value string, role Role, label string) bool {
	if !m.deliver(value) {
		return false
	}
	m.addEntry(Entry{Role: role, Text: label})
	m.advance()
	return true
}

func (m *model) answerQuiet(value string) {
	if m.deliver(value) {
		m.advance()
	}
}

func (m *model) deliver(value string) bool {
	select {
	case m.questions[0].reply <- value:
		return true
	default:
		return false
	}
}

func (m *model) advance() {
	if m.chat() && m.questions[0].prompt.Hold && len(m.queue) > 0 {
		m.restoreQueue()
	}
	m.scroll = 0
	m.consent = ""
	m.consentScroll = 0
	m.questions = m.questions[1:]
	if m.selecting() {
		m.initSelect()
	}
	m.serveQueue()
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
	m.serveQueue()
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
	at := len(m.questions)
	if msg.prompt.Kind != Chat && at > 0 && m.questions[at-1].prompt.Kind == Chat {
		at--
	}
	if at == 0 {
		m.consentScroll = 0
	}
	m.questions = slices.Insert(m.questions, at, msg)
	if msg.prompt.Kind != Chat {
		m.unfocusSidebar()
		m.scroll = 0
		m.clearJobSelection()
	}
	if msg.prompt.Kind == Select || msg.prompt.Kind == Question {
		m.picker = pickerNone
		if at == 0 {
			m.initSelect()
		}
	}
	m.serveQueue()
}

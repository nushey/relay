package tui

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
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
	label := map[string]string{"y": "Allowed once", "s": "Allowed for this session", "n": "Denied"}[choice]
	if m.kind() == Confirm {
		label = map[string]string{"y": "Yes", "n": "No"}[choice]
	}
	prompt := m.questions[0].prompt
	if subject := strings.Trim(prompt.Action+": "+oneLine(prompt.Detail), ": "); subject != "" {
		label += " · " + ansi.Truncate(subject, measure, "…")
	}
	m.addEntry(Entry{Role: RoleSystem, Text: label, Fold: choice != "n"})
	m.answerQuiet(choice)
}

func (m *model) answer(value string, role Role, label string) {
	m.addEntry(Entry{Role: role, Text: label})
	m.answerQuiet(value)
}

func (m *model) answerQuiet(value string) {
	m.scroll = 0
	m.consent, m.detailTop = "", 0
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
	m.consent, m.detailTop = "", 0
	m.reply = input{}
	m.filter = input{}
	if m.selecting() {
		m.initSelect()
	}
}

func (m *model) addQuestion(msg questionMsg) tea.Cmd {
	if msg.prompt.Ctx != nil && msg.prompt.Ctx.Err() != nil {
		return nil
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
	if msg.prompt.Kind == Chat {
		return nil
	}
	return m.notify(cmp.Or(msg.prompt.heading(), strings.TrimSpace(msg.prompt.Text), "Waiting for you"))
}

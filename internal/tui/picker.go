package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *model) pick() {
	m.picking = true
	m.pickingDefault = false
	m.pickingSkill = false
	m.filter = input{}
	m.selection = max(0, slices.Index(m.models, m.status.Target))
}

func (m *model) pickDefault() {
	m.pickingDefault = true
	m.picking = false
	m.pickingSkill = false
	m.filter = input{}
	m.selection = 0
	if m.status.DefaultTarget != "" {
		for i, item := range m.defaultMatches() {
			if item.value == m.status.DefaultTarget {
				m.selection = i
				break
			}
		}
	}
}

func (m *model) pickSkill() {
	m.pickingSkill = true
	m.picking = false
	m.pickingDefault = false
	m.filter = input{}
	m.selection = 0
}

func (m *model) initSelect() {
	m.filter = input{}
	m.selection = 0
	for i, opt := range m.questions[0].prompt.Options {
		if opt.Active {
			m.selection = i
			return
		}
	}
}

const clearDefaultLabel = "(clear default)"

type defaultOption struct {
	label string
	value string
}

func (m *model) defaultMatches() []defaultOption {
	filter := strings.ToLower(strings.TrimSpace(string(m.filter.text)))
	var list []defaultOption
	if m.status.DefaultTarget != "" && strings.Contains(strings.ToLower(clearDefaultLabel), filter) {
		list = append(list, defaultOption{label: clearDefaultLabel, value: "-"})
	}
	for _, item := range m.models {
		if strings.Contains(strings.ToLower(item), filter) {
			list = append(list, defaultOption{label: item, value: item})
		}
	}
	return list
}

func (m *model) selectMatches() []SelectOption {
	if !m.selecting() {
		return nil
	}
	filter := strings.ToLower(strings.TrimSpace(string(m.filter.text)))
	var list []SelectOption
	for _, opt := range m.questions[0].prompt.Options {
		if strings.Contains(strings.ToLower(opt.Label), filter) {
			list = append(list, opt)
		}
	}
	return list
}

func (m *model) matches() []string {
	filter := strings.ToLower(strings.TrimSpace(string(m.filter.text)))
	var list []string
	for _, item := range m.models {
		if strings.Contains(strings.ToLower(item), filter) {
			list = append(list, item)
		}
	}
	return list
}

func (m *model) skillMatches() []Skill {
	filter := strings.ToLower(strings.TrimSpace(string(m.filter.text)))
	var list []Skill
	for _, item := range m.skills {
		if filter == "" ||
			strings.Contains(strings.ToLower(item.Name), filter) ||
			strings.Contains(strings.ToLower(item.Description), filter) {
			list = append(list, item)
		}
	}
	return list
}

func (m *model) navigate(key tea.KeyPressMsg, count int) {
	switch key.String() {
	case "up":
		m.selection = max(0, m.selection-1)
	case "down":
		m.selection = max(0, min(count-1, m.selection+1))
	case "home":
		m.selection = 0
	case "end":
		m.selection = max(0, count-1)
	default:
		m.filter.key(key)
		m.selection = 0
	}
}

func (m *model) selectKey(key tea.KeyPressMsg) {
	matches := m.selectMatches()
	switch key.String() {
	case "enter":
		if len(matches) > 0 {
			chosen := matches[m.selection].Value
			m.filter = input{}
			m.selection = 0
			m.answerQuiet(chosen)
		}
	case "esc":
		m.filter = input{}
		m.selection = 0
		m.answerQuiet("")
	default:
		m.navigate(key, len(matches))
	}
}

func (m *model) modelKey(key tea.KeyPressMsg) {
	matches := m.matches()
	switch key.String() {
	case "enter":
		if len(matches) > 0 && m.chat() {
			m.picking = false
			command := matches[m.selection]
			if m.config.FormatPick != nil {
				command = m.config.FormatPick(command)
			}
			m.answer(command, RoleUser, command)
		}
	case "esc":
		m.picking = false
	default:
		m.navigate(key, len(matches))
	}
}

func (m *model) defaultModelKey(key tea.KeyPressMsg) {
	matches := m.defaultMatches()
	switch key.String() {
	case "enter":
		if len(matches) > 0 && m.chat() {
			m.pickingDefault = false
			command := matches[m.selection].value
			if m.config.FormatDefault != nil {
				command = m.config.FormatDefault(command)
			}
			m.answer(command, RoleUser, command)
		}
	case "esc":
		m.pickingDefault = false
	default:
		m.navigate(key, len(matches))
	}
}

func (m *model) skillKey(key tea.KeyPressMsg) {
	matches := m.skillMatches()
	switch key.String() {
	case "enter":
		if len(matches) > 0 && m.chat() {
			m.pickingSkill = false
			command := matches[m.selection].Name
			if m.config.FormatSkill != nil {
				command = m.config.FormatSkill(command)
			}
			runes := []rune(command)
			m.draft = input{text: runes, pos: len(runes)}
			m.cmdDismissed = false
			m.cmdSelection = 0
		}
	case "esc":
		m.pickingSkill = false
	default:
		m.navigate(key, len(matches))
	}
}

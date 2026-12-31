package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *model) pick() {
	m.unfocusSidebar()
	m.picker = pickerModel
	m.filter = input{}
	m.selection = max(0, slices.Index(m.models, m.status.Target))
}

func (m *model) pickDefault() {
	m.unfocusSidebar()
	m.picker = pickerDefault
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
	m.unfocusSidebar()
	m.picker = pickerSkill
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

func (m *model) filterQuery() string {
	return strings.ToLower(strings.TrimSpace(string(m.filter.text)))
}

func (m *model) defaultMatches() []defaultOption {
	filter := m.filterQuery()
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
	filter := m.filterQuery()
	var list []SelectOption
	for _, opt := range m.questions[0].prompt.Options {
		if strings.Contains(strings.ToLower(opt.Label), filter) {
			list = append(list, opt)
		}
	}
	return list
}

func (m *model) matches() []string {
	filter := m.filterQuery()
	var list []string
	for _, item := range m.models {
		if strings.Contains(strings.ToLower(item), filter) {
			list = append(list, item)
		}
	}
	return list
}

func (m *model) skillMatches() []Skill {
	filter := m.filterQuery()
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

func (m *model) pickerKey(key tea.KeyPressMsg, count int, choose func() tea.Cmd) tea.Cmd {
	switch key.String() {
	case "enter":
		if count > 0 && m.composing() {
			m.picker = pickerNone
			cmd := choose()
			m.serveQueue()
			return cmd
		}
	case "esc":
		m.picker = pickerNone
		m.serveQueue()
	default:
		m.navigate(key, count)
	}
	return nil
}

func (m *model) issue(text string) tea.Cmd {
	if m.chat() && m.answer(text, RoleUser, text) {
		return nil
	}
	return m.send(text)
}

func (m *model) modelKey(key tea.KeyPressMsg) tea.Cmd {
	matches := m.matches()
	return m.pickerKey(key, len(matches), func() tea.Cmd {
		command := matches[m.selection]
		if m.config.FormatPick != nil {
			command = m.config.FormatPick(command)
		}
		return m.issue(command)
	})
}

func (m *model) defaultModelKey(key tea.KeyPressMsg) tea.Cmd {
	matches := m.defaultMatches()
	return m.pickerKey(key, len(matches), func() tea.Cmd {
		command := matches[m.selection].value
		if m.config.FormatDefault != nil {
			command = m.config.FormatDefault(command)
		}
		return m.issue(command)
	})
}

func (m *model) skillKey(key tea.KeyPressMsg) tea.Cmd {
	matches := m.skillMatches()
	return m.pickerKey(key, len(matches), func() tea.Cmd {
		command := matches[m.selection].Name
		if m.config.FormatSkill != nil {
			command = m.config.FormatSkill(command)
		}
		runes := []rune(command)
		m.draft = input{text: runes, pos: len(runes)}
		m.resetCommands()
		return nil
	})
}

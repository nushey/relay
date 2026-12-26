package tui

import (
	"fmt"
	"strings"
)

const listRows = 6

type listItem struct {
	label  string
	detail string
	tag    string
	urgent bool
}

type list struct {
	items    []listItem
	selected int
	empty    string
}

func (l list) render(width, limit int) []string {
	if len(l.items) == 0 {
		return []string{line{{styleMuted, "  " + l.empty}}.render(width, nil)}
	}
	limit = max(1, min(limit, listRows))
	labels, details := 0, 0
	for _, item := range l.items {
		labels = max(labels, cells(item.label))
		details = max(details, cells(item.detail))
	}
	labels = min(labels, max(8, width/2))
	top := max(0, l.selected-limit+1)
	var rows []string
	for i := top; i < min(len(l.items), top+limit); i++ {
		item := l.items[i]
		row := line{{styleMuted, "  "}, {styleMuted, item.label}}
		detail := styleDim
		if i == l.selected {
			row = line{{styleLime, "› "}, {styleStrong, item.label}}
			detail = styleMuted
		}
		if item.urgent {
			detail = styleAmber
		}
		if item.detail != "" || item.tag != "" {
			row = append(row, span{stylePrimary, pad(item.label, labels) + "   "})
		}
		if item.detail != "" {
			row = append(row, span{detail, item.detail})
		}
		if item.tag != "" {
			gap := ""
			if details > 0 {
				gap = pad(item.detail, details) + "   "
			}
			row = append(row, span{styleDim, gap + item.tag})
		}
		rows = append(rows, row.render(width, nil))
	}
	return rows
}

func pad(text string, width int) string {
	return strings.Repeat(" ", max(0, width-cells(text)))
}

func (m *model) listing() bool {
	return m.selecting() || m.picking || m.pickingDefault || m.pickingSkill
}

func (m *model) listPanel(p *panel) {
	var l list
	var placeholder, enter string
	total := len(m.models)
	switch {
	case m.selecting():
		prompt := m.questions[0].prompt
		placeholder, enter, total = strings.TrimSpace(prompt.Text), "choose", len(prompt.Options)
		if placeholder == "" {
			placeholder = "Filter"
		}
		l.empty = "No matching options"
		for _, option := range m.selectMatches() {
			l.items = append(l.items, listItem{label: option.Label, tag: current(option.Active)})
		}
	case m.picking:
		placeholder, enter = "Filter models", "switch"
		l.empty = "No matching models"
		for _, target := range m.matches() {
			l.items = append(l.items, m.modelItem(target, target, m.status.Target))
		}
	case m.pickingDefault:
		placeholder, enter = "Filter models, choose the default", "save"
		l.empty = "No matching models"
		if m.status.DefaultTarget != "" {
			total++
		}
		for _, option := range m.defaultMatches() {
			l.items = append(l.items, m.modelItem(option.label, option.value, m.status.DefaultTarget))
		}
	case m.pickingSkill:
		placeholder, enter, total = "Filter skills", "insert", len(m.skills)
		l.empty = "No matching skills"
		for _, skill := range m.skillMatches() {
			l.items = append(l.items, listItem{label: skill.Name, detail: skill.Description})
		}
	}
	l.selected = m.selection
	p.add(l.render(p.width, p.height/3)...)
	p.gap()
	filter, _, column := wrapInput(m.filter.text, m.filter.pos, max(1, p.width-3))
	text := span{stylePrimary, filter[0]}
	if len(m.filter.text) == 0 {
		text = span{styleDim, placeholder}
	}
	p.cursorX, p.cursorRow = min(p.width-1, 2+column), len(p.rows)
	p.add(line{{styleDim, "› "}, text}.band(p.width, line{{styleDim, fmt.Sprintf("%d of %d", len(l.items), total)}}))
	p.keys = "↑↓ choose   enter " + enter + "   esc close"
}

func (m *model) modelItem(label, target, chosen string) listItem {
	provider, _, _ := strings.Cut(target, "/")
	quota := m.status.Quotas[provider]
	return listItem{label: label, detail: quota.Left, urgent: quota.Low, tag: current(target == chosen)}
}

func current(yes bool) string {
	if yes {
		return "current"
	}
	return ""
}

package tui

import (
	"fmt"
	"strings"
)

type pickerItem struct {
	label string
	tag   string
}

func (m *model) renderOptionPicker(title string, items []pickerItem, emptyText string, width, height, innerWidth int, framed bool) ([]string, string, int, int) {
	hints := "Type to filter · ↑/↓ Navigate · Enter Select · Esc Cancel"
	limit := min(6, max(1, height/3))
	start := 0
	if m.selection >= limit {
		start = m.selection - limit + 1
	}
	filter, _, column := wrapInput(m.filter.text, m.filter.pos, max(1, innerWidth-9))
	rows := []string{styleDim.Render("Filter ") + styleBright.Render(filter[0])}
	if len(items) == 0 {
		rows = append(rows, styleMuted.Render(clip(emptyText, innerWidth)))
	}
	for i := start; i < min(len(items), start+limit); i++ {
		item := items[i]
		prefix := "  "
		itemStyle := stylePrimary
		if i == m.selection {
			prefix = "› "
			itemStyle = stylePickerActive
		}
		tag := item.tag
		maxItem := max(1, innerWidth-2)
		if tag != "" && innerWidth >= cells(item.label)+cells(tag)+4 {
			maxItem = max(1, innerWidth-2-cells(tag)-2)
		} else {
			tag = ""
		}
		shown := clip(item.label, maxItem)
		line := itemStyle.Render(prefix + shown)
		if tag != "" {
			gap := max(1, innerWidth-2-cells(shown)-cells(tag))
			line += strings.Repeat(" ", gap) + styleDim.Render(tag)
		}
		rows = append(rows, line)
	}
	if !framed {
		return rows, hints, min(width-1, 7+column), 0
	}
	return frameBox(styleMuted.Render(title), rows, width, styleBorderIdle), hints, min(width-2, 9+column), 1
}

func (m *model) selectPanel(width, height, innerWidth int, framed bool) ([]string, string, int, int) {
	matches := m.selectMatches()
	promptTitle := strings.TrimSpace(m.questions[0].prompt.Text)
	if promptTitle == "" {
		promptTitle = "Select"
	}
	title := fmt.Sprintf("%s (%d/%d)", promptTitle, min(m.selection+1, len(matches)), len(matches))
	items := make([]pickerItem, len(matches))
	for i, opt := range matches {
		tag := ""
		if opt.Active {
			tag = "active"
		}
		items[i] = pickerItem{label: opt.Label, tag: tag}
	}
	return m.renderOptionPicker(title, items, "No matching options", width, height, innerWidth, framed)
}

func (m *model) modelPanel(width, height, innerWidth int, framed bool) ([]string, string, int, int) {
	matches := m.matches()
	title := fmt.Sprintf("Switch model (%d/%d)", min(m.selection+1, len(matches)), len(matches))
	items := make([]pickerItem, len(matches))
	for i, item := range matches {
		tag := ""
		if item == m.status.Target {
			tag = "active"
		}
		items[i] = pickerItem{label: item, tag: tag}
	}
	return m.renderOptionPicker(title, items, "No matching models", width, height, innerWidth, framed)
}

func (m *model) defaultModelPanel(width, height, innerWidth int, framed bool) ([]string, string, int, int) {
	matches := m.defaultMatches()
	title := fmt.Sprintf("Default model (%d/%d)", min(m.selection+1, len(matches)), len(matches))
	items := make([]pickerItem, len(matches))
	for i, item := range matches {
		tag := ""
		if item.value != "-" && item.value == m.status.DefaultTarget {
			tag = "default"
		}
		items[i] = pickerItem{label: item.label, tag: tag}
	}
	return m.renderOptionPicker(title, items, "No matching models", width, height, innerWidth, framed)
}

func (m *model) skillPanel(width, height, innerWidth int, framed bool) ([]string, string, int, int) {
	hints := "Type to filter · ↑/↓ Navigate · Enter Insert · Esc Cancel"
	matches := m.skillMatches()
	title := fmt.Sprintf("Select skill (%d/%d)", min(m.selection+1, len(matches)), len(matches))
	limit := min(6, max(1, height/3))
	start := 0
	if m.selection >= limit {
		start = m.selection - limit + 1
	}
	filter, _, column := wrapInput(m.filter.text, m.filter.pos, max(1, innerWidth-9))
	rows := []string{styleDim.Render("Filter ") + styleBright.Render(filter[0])}
	if len(matches) == 0 {
		rows = append(rows, styleMuted.Render(clip("No matching skills", innerWidth)))
	}
	end := min(len(matches), start+limit)
	nameWidth := 0
	for _, item := range matches[start:end] {
		nameWidth = max(nameWidth, cells(item.Name))
	}
	for i := start; i < end; i++ {
		item := matches[i]
		prefix := "  "
		itemStyle := stylePrimary
		descStyle := styleDim
		if i == m.selection {
			prefix = "› "
			itemStyle = stylePickerActive
			descStyle = styleMuted
		}
		maxItem := max(1, innerWidth-2)
		shownName := clip(item.Name, maxItem)
		line := itemStyle.Render(prefix + shownName)
		if item.Description != "" {
			descAvail := maxItem - nameWidth - 2
			pad := max(0, nameWidth-cells(shownName))
			if descAvail < 6 {
				descAvail = maxItem - cells(shownName) - 2
				pad = 0
			}
			if descAvail >= 6 {
				line += strings.Repeat(" ", pad+2) + descStyle.Render(clip(item.Description, descAvail))
			}
		}
		rows = append(rows, line)
	}
	if !framed {
		return rows, hints, min(width-1, 7+column), 0
	}
	return frameBox(styleMuted.Render(title), rows, width, styleBorderIdle), hints, min(width-2, 9+column), 1
}

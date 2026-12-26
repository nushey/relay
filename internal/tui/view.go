package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func (m *model) View() tea.View { return m.decorate(m.screen()) }

func (m *model) screen() tea.View {
	width := max(1, m.width)
	height := max(1, m.height)
	if m.viewingDiff() {
		m.jobRow, m.jobIDs = -1, nil
		return fullScreen(m.diffScreen(width, height), height)
	}
	p := m.panel(width, height)
	space := max(0, height-len(p.rows))
	screen := append(m.body(width, space), p.rows...)
	cut := max(0, len(screen)-height)
	screen = screen[cut:]
	if m.jobRow >= 0 {
		m.jobRow += space - cut
	}
	view := fullScreen(screen, height)
	if row := space - cut + p.cursorRow; p.cursorRow >= 0 && row >= 0 {
		view.Cursor = tea.NewCursor(p.cursorX, row)
	}
	return view
}

func (m *model) body(width, space int) []string {
	var rows []string
	top := 0
	switch jobIdx := m.selectedJobIdx(); {
	case jobIdx >= 0:
		rows = m.renderJobDetail(m.jobs[jobIdx], width)
		top = max(0, min(m.jobScroll, len(rows)-space))
	case len(m.entries) == 0:
		return renderEmpty(width, space, m.status.Loading)
	default:
		rows = m.rows()
		top = max(0, len(rows)-m.scroll-space)
		rows = rows[:max(0, len(rows)-m.scroll)]
	}
	screen := make([]string, space)
	copy(screen, rows[top:])
	return screen
}

func fullScreen(screen []string, height int) tea.View {
	view := tea.NewView(strings.Join(screen[:min(height, len(screen))], "\n"))
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	view.BackgroundColor = bgCanvas
	view.ForegroundColor = fgCanvas
	return view
}

func (m *model) statusLine(width int, keys string) string {
	right := m.modeLine()
	if m.quitArmed {
		return line{{styleStrong, "  ctrl+c again to quit"}}.render(width, right)
	}
	right = append(m.alerts(), right...)
	if keys != "" {
		return line{{styleDim, "  " + keys}}.render(width, right)
	}
	room := width - right.width() - 3
	facts := m.facts()
	for i, l := range facts {
		if l.width() <= room || i == len(facts)-1 {
			return l.render(width, right)
		}
	}
	return line{}.render(width, right)
}

func (m *model) modeLine() line {
	if m.status.Mode == "" {
		return nil
	}
	mode := line{{modeStyle(m.status.Mode), m.status.Mode}}
	if pending := m.status.PendingMode; pending != "" && pending != m.status.Mode {
		mode = append(mode, span{styleDim, " → " + pending})
	}
	return mode
}

func (m *model) alerts() line {
	var alerts line
	add := func(style lipgloss.Style, text string) {
		gap := ""
		if m.status.Mode != "" {
			gap = "   "
		}
		alerts = append(alerts, span{style, text}, span{styleDim, gap})
	}
	if m.scroll > 0 && m.selectedJobIdx() < 0 {
		add(styleDim, fmt.Sprintf("%d lines below", m.scroll))
	}
	if m.status.State != "" {
		add(styleAmber, "▲ "+m.status.State)
	}
	if m.status.ContextHigh {
		add(styleAmber, m.status.Context)
	}
	if m.status.QuotaLow {
		add(styleAmber, m.status.QuotaShort)
	}
	return alerts
}

func (m *model) facts() []line {
	place := m.status.Repo
	if m.status.Branch != "" {
		place = strings.TrimSpace(place + " " + m.status.Branch)
	}
	target := m.status.Target
	if target == "" {
		return []line{{{styleDim, "  " + place}}, {{styleDim, "  " + m.status.Repo}}}
	}
	full := target
	if m.status.Effort != "" {
		full += " " + m.status.Effort
	}
	return []line{
		{{styleMuted, "  " + full}, {styleDim, "   " + place}},
		{{styleMuted, "  " + full}, {styleDim, "   " + m.status.Repo}},
		{{styleMuted, "  " + full}},
		{{styleMuted, "  " + target}},
	}
}

func modeStyle(mode string) lipgloss.Style {
	switch mode {
	case "yolo":
		return styleCoral
	case "auto":
		return styleAmber
	}
	return styleDim
}

func renderEmpty(width, space int, loading string) []string {
	rows := make([]string, space)
	if space == 0 {
		return rows
	}
	mark := line{{styleStrong, "⇄ Relay"}}
	help := line{{styleMuted, "/"}, {styleDim, " commands   "}, {styleMuted, "f2"}, {styleDim, " model   "}, {styleMuted, "shift+tab"}, {styleDim, " mode"}}
	if loading != "" {
		help = line{{styleDim, loading}}
	}
	top := max(0, (space-3)/2)
	rows[top] = centered(mark, width)
	if top+2 < space {
		rows[top+2] = centered(help, width)
	}
	return rows
}

func centered(l line, width int) string {
	gap := strings.Repeat(" ", max(0, (width-l.width())/2))
	return append(line{{stylePrimary, gap}}, l...).render(width, nil)
}

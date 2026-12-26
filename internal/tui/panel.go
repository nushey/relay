package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type panel struct {
	width, height int
	rows          []string
	cursorX       int
	cursorRow     int
	keys          string
}

func (p *panel) add(rows ...string) { p.rows = append(p.rows, rows...) }

func (p *panel) gap() {
	if p.height >= 12 {
		p.add("")
	}
}

func (m *model) panel(width, height int) *panel {
	p := &panel{width: width, height: height, cursorRow: -1}
	m.jobRow, m.jobIDs = -1, nil
	p.gap()
	switch {
	case m.permission():
		m.approvalPanel(p)
	case m.listing():
		m.listPanel(p)
	case m.question():
		m.questionPanel(p)
	default:
		m.workRows(p)
		m.jobRows(p)
		m.composerPanel(p)
	}
	p.add(m.statusLine(width, p.keys))
	return p
}

type approval struct{ key, label string }

func (m *model) approvals() []approval {
	if m.kind() == Confirm {
		return []approval{{"n", "No"}, {"y", "Yes"}}
	}
	choices := []approval{{"n", "Deny"}, {"y", "Allow once"}}
	if m.questions[0].prompt.Session {
		choices = append(choices, approval{"s", "Allow for this session"})
	}
	return choices
}

func (m *model) approvalChoice() int {
	return max(0, slices.IndexFunc(m.approvals(), func(a approval) bool { return a.key == m.consent }))
}

func (m *model) approvalPanel(p *panel) {
	prompt := m.questions[0].prompt
	choices := m.approvals()
	for i, text := range wrapWords(cmp.Or(prompt.heading(), strings.TrimSpace(prompt.Text), "Continue?"), max(1, p.width-3)) {
		p.add(line{{styleAmber, lead(i, "▲ ")}, {styleStrong, text}}.render(p.width, nil))
	}
	detail := detailRows(prompt.Detail, max(1, p.width-3))
	if len(detail) > 0 {
		p.gap()
		room := max(1, p.height-len(p.rows)-len(choices)-3)
		if len(detail) > room {
			room = max(1, room-1)
		}
		m.detailPage, m.detailTop = room, max(0, min(m.detailTop, len(detail)-room))
		for _, text := range detail[m.detailTop:min(len(detail), m.detailTop+room)] {
			p.add(line{{stylePrimary, "  " + text}}.render(p.width, nil))
		}
		if hidden := len(detail) - room; hidden > 0 {
			p.add(line{{styleAmber, fmt.Sprintf("  ⋯ %d more lines", hidden)}, {styleDim, "   pgup pgdn"}}.render(p.width, nil))
		}
	}
	p.gap()
	for i, choice := range choices {
		row := line{{styleMuted, "  " + choice.key + "  " + choice.label}}
		if i == m.approvalChoice() {
			row = line{{styleLime, "› "}, {styleStrong, choice.key + "  " + choice.label}}
		}
		p.add(row.render(p.width, nil))
	}
	p.gap()
	p.keys = "↑↓ choose   enter confirm   esc " + strings.ToLower(choices[0].label)
}

func detailRows(detail string, width int) []string {
	if detail = strings.TrimSpace(detail); detail == "" {
		return nil
	}
	return wrapWords(formatDetailText(detail), width)
}

func lead(row int, glyph string) string {
	if row == 0 {
		return glyph
	}
	return "  "
}

func (m *model) questionPanel(p *panel) {
	prompt := m.questions[0].prompt
	rows := wrapWords(strings.TrimSpace(prompt.Text), max(1, p.width-3))
	style := styleMuted
	if heading := prompt.heading(); heading != "" {
		p.add(line{{styleAmber, "▲ "}, {styleStrong, heading}}.render(p.width, nil))
	} else {
		style = styleStrong
	}
	for i, text := range rows[max(0, len(rows)-max(1, p.height/4)):] {
		glyph := "  "
		if prompt.heading() == "" {
			glyph = lead(i, "▲ ")
		}
		p.add(line{{styleAmber, glyph}, {style, text}}.render(p.width, nil))
	}
	in := m.reply
	if prompt.Secret {
		in.text = []rune(strings.Repeat("•", len(in.text)))
	}
	m.compose(p, in, "Answer", true, nil)
	p.keys = "enter answer   esc cancel"
}

func (m *model) composerPanel(p *panel) {
	var count line
	if matches := m.commandMatches(); len(matches) > 0 {
		l := list{selected: max(0, min(m.cmdSelection, len(matches)-1))}
		for _, command := range matches {
			l.items = append(l.items, listItem{label: command.Name, detail: command.Description})
		}
		p.add(l.render(p.width, p.height/3)...)
		p.gap()
		count = line{{styleDim, fmt.Sprintf("%d of %d", len(matches), len(m.config.Commands))}}
		p.keys = "↑↓ choose   enter insert   esc close"
	}
	m.compose(p, m.draft, "Message Relay", m.chat(), count)
	if m.selectedJobIdx() >= 0 && p.keys == "" {
		p.keys = "f3 next   esc back"
	}
}

func (m *model) compose(p *panel, in input, placeholder string, active bool, right line) {
	chevron := styleDim
	if active {
		chevron = styleLime
	}
	wrapped, row, column := wrapInput(in.text, in.pos, editorWidth(p.width))
	limit := max(3, p.height/3)
	top := max(0, row-limit+1)
	p.cursorX, p.cursorRow = min(p.width-1, 2+column), len(p.rows)+row-top
	for i := top; i < min(len(wrapped), top+limit); i++ {
		text := span{stylePrimary, wrapped[i]}
		if len(in.text) == 0 {
			text = span{styleDim, placeholder}
		}
		edge := right
		if i > top {
			edge = nil
		}
		p.add(line{{chevron, lead(i, "› ")}, text}.band(p.width, edge))
	}
}

func (m *model) workRows(p *panel) {
	if m.work.Cancel == nil {
		if m.status.Loading != "" && len(m.entries) > 0 {
			p.add(line{{styleLime, m.arrow()}, {stylePrimary, m.status.Loading}}.render(p.width, nil))
		}
		return
	}
	doing := m.work.Tool
	switch agent := m.work.Agent; {
	case m.stopping:
		doing = "Stopping"
	case m.work.Workers > 1:
		doing = strings.TrimSuffix(fmt.Sprintf("%d subagents running · %s", m.work.Workers, doing), " · ")
	case agent != "" && agent != m.status.Target:
		doing = strings.TrimSuffix(agent+" · "+doing, " · ")
	}
	var stop line
	if !m.stopping {
		stop = line{{styleDim, "esc stop"}}
	}
	elapsed := "  " + m.elapsed()
	doing = ansi.Truncate(cmp.Or(doing, "Working"), max(1, p.width-cells(elapsed)-stop.width()-5), "…")
	p.add(line{{styleLime, m.arrow()}, {stylePrimary, doing}, {styleDim, elapsed}}.render(p.width, stop))
}

func (m *model) arrow() string {
	if m.beat%2 == 1 {
		return "← "
	}
	return "→ "
}

func editorWidth(width int) int { return max(1, width-3) }

func (m *model) editorBodyWidth() int { return editorWidth(m.width) }

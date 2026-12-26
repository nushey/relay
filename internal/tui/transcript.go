package tui

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) addEntry(e Entry) {
	if e.Role == RolePermission {
		return
	}
	e.Title = safeText(e.Title)
	e.Action = safeText(e.Action)
	e.Text = safeText(e.Text)
	if e.Title == "" && e.Action == "" && e.Text == "" {
		return
	}
	m.keepingPlace(func() { m.entries = append(m.entries, e) })
}

func (m *model) updateStep(step Step) {
	step = cleanStep(step)
	if step.ID != "" {
		for i := len(m.entries) - 1; i >= 0; i-- {
			if e := &m.entries[i]; e.Role == RoleActivity && !e.Step.Done && e.Step.ID == step.ID {
				m.keepingPlace(func() { e.Step = step })
				return
			}
		}
	}
	m.keepingPlace(func() { m.entries = append(m.entries, Entry{Role: RoleActivity, Step: step}) })
}

func cleanStep(s Step) Step {
	s.ID, s.Verb, s.Detail, s.Failure = safeText(s.ID), oneLine(s.Verb), oneLine(s.Detail), oneLine(s.Failure)
	files := make([]string, len(s.Files))
	for i, file := range s.Files {
		files[i] = oneLine(file)
	}
	s.Files = files
	return s
}

func (m *model) keepingPlace(change func()) {
	if m.scroll == 0 {
		change()
		return
	}
	before := len(m.rows())
	change()
	m.scroll = max(1, m.scroll+len(m.rows())-before)
}

func (m *model) rows() []string {
	width := max(1, m.width)
	var rows []string
	speaker := ""
	lastSteps := m.lastSteps()
	for i := 0; i < len(m.entries); {
		e := m.entries[i]
		if i > 0 && (e.Role != RoleSystem || m.entries[i-1].Role != RoleSystem) {
			rows = append(rows, "")
		}
		if e.Role == RoleActivity {
			g := groupAt(m.entries, i)
			i += len(g)
			live := m.work.Cancel != nil && onlyNotes(m.entries[i:])
			switch {
			case live && !m.allSteps:
				steps := g.rows(width, false)
				rows = append(rows, steps[max(0, len(steps)-liveSteps):]...)
			case m.allSteps:
				rows = append(rows, g.rows(width, true)...)
			default:
				rows = append(rows, g.summary(width, i == lastSteps)...)
			}
			continue
		}
		i++
		switch e.Role {
		case RoleSystem:
			rows = append(rows, noteRows(e, width)...)
		case RoleOrchestrator:
			if e.Title != "" && e.Title != speaker {
				rows = append(rows, line{{styleDim, "  " + e.Title}}.render(width, nil))
			}
			speaker = e.Title
			rows = append(rows, m.replyRows(e.Text, width)...)
		case RoleSubagent:
			speaker = ""
			rows = append(rows, line{{styleDim, strings.TrimRight("  subagent "+e.Title, " ")}}.render(width, nil))
			rows = append(rows, m.replyRows(e.Text, width)...)
		default:
			rows = append(rows, turnRows(e, width)...)
		}
	}
	return rows
}

func onlyNotes(entries []Entry) bool {
	return !slices.ContainsFunc(entries, func(e Entry) bool { return e.Role != RoleSystem })
}

func (m *model) lastSteps() int {
	for i := len(m.entries); i > 0; i-- {
		if m.entries[i-1].Role == RoleActivity {
			return i
		}
	}
	return 0
}

func (m *model) replyRows(text string, width int) []string {
	if text == "" {
		return nil
	}
	var rows []string
	for _, row := range m.markdown.render(text, textWidth(width)) {
		rows = append(rows, "  "+row)
	}
	return rows
}

func noteRows(e Entry, width int) []string {
	var rows []string
	text := strings.Trim(e.Title+"\n"+e.Text, "\n")
	style := styleDim
	if strings.Contains(text, "\n") {
		style = styleMuted
	}
	wrapped := wrapWords(text, max(1, width-3))
	if e.Fold {
		wrapped = []string{ansi.Truncate(oneLine(text), max(1, width-3), "…")}
	}
	for _, row := range wrapped {
		rows = append(rows, line{{style, "  " + row}}.render(width, nil))
	}
	return rows
}

func turnRows(e Entry, width int) []string {
	var rows []string
	room := max(1, width-3)
	switch e.Role {
	case RoleUser:
		for i, row := range wrapWords(e.Text, room) {
			rows = append(rows, line{{styleDim, lead(i, "› ")}, {styleStrong, row}}.band(width, nil))
		}
	case RoleError:
		head, rest, _ := strings.Cut(strings.Trim(e.Title+"\n"+e.Text, "\n"), "\n")
		for i, row := range wrapWords(head, textWidth(width)) {
			rows = append(rows, line{{styleCoral, lead(i, "✕ ")}, {styleStrong, row}}.render(width, nil))
		}
		if rest != "" {
			for _, row := range wrapWords(rest, textWidth(width)) {
				rows = append(rows, line{{styleMuted, "  " + row}}.render(width, nil))
			}
		}
	case RoleQuestion:
		for _, row := range wrapWords(cmp.Or(e.Title, "Question"), textWidth(width)) {
			rows = append(rows, line{{styleDim, "  " + row}}.render(width, nil))
		}
		if e.Text != "" {
			rows = append(rows, questionRows(e.Text, width)...)
		}
	case RoleDiff:
		if e.Title != "" {
			rows = append(rows, line{{styleStrong, "  " + e.Title}}.render(width, nil), "")
		}
		for _, raw := range strings.Split(e.Text, "\n") {
			for _, row := range wrapWords(raw, room) {
				rows = append(rows, line{{diffLineStyle(raw), "  " + row}}.render(width, nil))
			}
		}
	}
	return rows
}

func questionRows(text string, width int) []string {
	var rows []string
	for _, raw := range strings.Split(text, "\n") {
		index, rest, choice := splitChoiceLine(raw)
		if !choice {
			for _, row := range wrapWords(raw, textWidth(width)) {
				rows = append(rows, line{{styleStrong, "  " + row}}.render(width, nil))
			}
			continue
		}
		label, detail, _ := strings.Cut(rest, ": ")
		number := fmt.Sprintf("  %s  ", index)
		room := max(1, textWidth(width)+2-cells(number))
		if row := (line{{styleDim, number}, {stylePrimary, label}, {styleMuted, "   " + detail}}); row.width() <= min(width, measure+2) {
			rows = append(rows, row.render(width, nil))
			continue
		}
		for _, row := range wrapWords(label, room) {
			rows = append(rows, line{{styleDim, number}, {stylePrimary, row}}.render(width, nil))
			number = strings.Repeat(" ", cells(number))
		}
		if detail != "" {
			for _, row := range wrapWords(detail, room) {
				rows = append(rows, line{{styleMuted, strings.Repeat(" ", cells(number)) + row}}.render(width, nil))
			}
		}
	}
	return rows
}

func formatDetailText(text string) string {
	trimmed := strings.TrimSpace(text)
	if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid([]byte(trimmed)) {
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(trimmed), "", "  "); err == nil {
			return buf.String()
		}
	}
	return text
}

func splitChoiceLine(line string) (index, rest string, ok bool) {
	dot := strings.Index(line, ". ")
	if dot <= 0 || dot > 3 {
		return "", "", false
	}
	for _, r := range line[:dot] {
		if r < '0' || r > '9' {
			return "", "", false
		}
	}
	return line[:dot], line[dot+2:], true
}

func diffLineStyle(line string) lipgloss.Style {
	switch {
	case strings.HasPrefix(line, "diff --git "), strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"), strings.HasPrefix(line, "index "):
		return styleMuted
	case strings.HasPrefix(line, "@@"):
		return styleDim
	case strings.HasPrefix(line, "+"):
		return styleDiffAdd
	case strings.HasPrefix(line, "-"):
		return styleDiffDel
	default:
		return stylePrimary
	}
}

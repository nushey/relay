package tui

import (
	"bytes"
	"encoding/json"
	"strings"

	"charm.land/lipgloss/v2"
)

func (m *model) addEntry(e Entry) {
	e.ID = safeText(e.ID)
	e.Title = safeText(e.Title)
	e.Action = safeText(e.Action)
	e.Text = safeText(e.Text)
	if e.Title == "" && e.Action == "" && e.Text == "" {
		return
	}
	m.preserveScroll(func() { m.entries = append(m.entries, e) })
}

func (m *model) preserveScroll(change func()) {
	before := 0
	if m.scroll > 0 {
		before = len(m.rows())
	}
	change()
	if m.scroll > 0 {
		m.scroll += max(0, len(m.rows())-before)
	}
}

func (m *model) updateActivity(id, label string, done bool) {
	id = safeText(id)
	label = safeText(label)
	if id != "" {
		for i := len(m.entries) - 1; i >= 0; i-- {
			if m.entries[i].Role == RoleActivity && !m.entries[i].Done && m.entries[i].ID == id {
				m.preserveScroll(func() {
					m.entries[i].Done = done
					if label != "" {
						m.entries[i].Title = label
					}
				})
				return
			}
		}
	}
	if label == "" {
		return
	}
	m.addEntry(Entry{Role: RoleActivity, ID: id, Title: label, Done: done})
}

func (m *model) rows() []string {
	width := max(1, m.width)
	bodyWidth := max(1, width-3)
	var rows []string
	hidden := m.pendingPermission()
	previous := Role(-1)
	previousStatus := false
	named := 0
	for idx, entry := range m.entries {
		if idx == hidden {
			continue
		}
		var body []string
		spoken := entry.Role == RoleCommentary || entry.Role == RoleOrchestrator
		if spoken && entry.Text != "" {
			if body = m.markdown.render(entry.Text, bodyWidth); len(body) == 0 {
				continue
			}
		}
		status := entry.Role == RoleSubagent && entry.Text == ""
		if previous >= 0 && !(entry.Role == RoleSystem && previous == RoleSystem) && !(entry.Role == RoleActivity && previous == RoleActivity) && !(status && previousStatus) {
			rows = append(rows, "")
		}
		previous, previousStatus = entry.Role, status
		if spoken && (entry.Turn == 0 || entry.Turn != named) {
			name, model := speaker(entry.Title)
			rows = append(rows, roleHeader(styleOrchLabel, name, model, width))
			named = entry.Turn
		}
		switch entry.Role {
		case RoleCommentary:
			rows = append(rows, gutter(body)...)
		case RoleOrchestrator:
			for _, line := range body {
				rows = append(rows, "  "+line)
			}
		case RoleActivity:
			label := entry.Title
			if label == "" {
				label = entry.Text
			}
			rows = append(rows, renderActivityLines(label, entry.Done, width)...)
		case RoleSystem:
			if entry.Title != "" {
				for _, line := range wrapWords(entry.Title, bodyWidth) {
					rows = append(rows, styleDim.Render("· ")+stylePrimary.Render(line))
				}
			}
			if entry.Text != "" {
				for i, line := range wrapWords(entry.Text, bodyWidth) {
					prefix := "  "
					if i == 0 && entry.Title == "" {
						prefix = styleDim.Render("· ")
					}
					rows = append(rows, prefix+styleMuted.Render(line))
				}
			}
		case RolePermission:
			if entry.Done {
				rows = append(rows, renderDecisionLine(entry.Text, width))
				continue
			}
			headerTitle := entry.Title
			action := entry.Action
			if action == "" && entry.Title != "" {
				action = entry.Title
				headerTitle = ""
			}
			rows = append(rows, roleHeader(styleAmberBold, "Permission", headerTitle, width))
			if action != "" {
				for _, line := range wrapWords(action, bodyWidth) {
					rows = append(rows, styleBorderAmber.Render("▎ ")+styleBrightBold.Render(line))
				}
			}
			if entry.Text != "" {
				rows = append(rows, renderDetailBlock(formatDetailText(entry.Text), width, styleBorderAmber, styleBright)...)
			}
		case RoleQuestion:
			header := entry.Title
			if header == "" {
				header = "Question"
			}
			rows = append(rows, styleOrchLabel.Render("▎ "+clip(header, max(1, width-2))))
			if entry.Text != "" {
				rows = append(rows, renderQuestionLines(entry.Text, bodyWidth)...)
			}
		case RoleDiff:
			rows = append(rows, roleHeader(styleDiffLabel, "Diff", entry.Title, width))
			for _, raw := range strings.Split(entry.Text, "\n") {
				s := diffLineStyle(raw)
				for _, wrapped := range wrapWords(raw, bodyWidth) {
					rows = append(rows, "  "+s.Render(wrapped))
				}
			}
		default:
			labelStyle, label, bodyStyle := roleStyle(entry.Role)
			rows = append(rows, roleHeader(labelStyle, label, entry.Title, width))
			switch {
			case entry.Text == "":
			case entry.Role == RoleSubagent:
				for _, line := range m.markdown.render(entry.Text, bodyWidth) {
					rows = append(rows, "  "+line)
				}
			default:
				for _, line := range wrapWords(entry.Text, bodyWidth) {
					rows = append(rows, "  "+bodyStyle.Render(line))
				}
			}
		}
	}
	return rows
}

func gutter(lines []string) []string {
	var rows []string
	for _, line := range lines {
		rows = append(rows, styleOrchLabel.Render("▎ ")+line)
	}
	return rows
}

func renderDecisionLine(text string, width int) string {
	if cells(text) > width {
		text = clip(text, max(0, width-1)) + "…"
	}
	if rest, ok := strings.CutPrefix(text, "✕"); ok {
		return styleErrorLabel.Render("✕") + styleMuted.Render(rest)
	}
	return styleMuted.Render(text)
}

func renderActivityLines(label string, done bool, width int) []string {
	icon, iconStyle, textStyle := "◌ ", styleOrchLabel, stylePrimary
	if done {
		icon, iconStyle, textStyle = "✓ ", styleDim, styleMuted
	}
	wrapped := wrapWords(label, max(1, width-2))
	rows := make([]string, 0, len(wrapped))
	for i, line := range wrapped {
		if i == 0 {
			rows = append(rows, iconStyle.Render(icon)+textStyle.Render(line))
		} else {
			rows = append(rows, "  "+textStyle.Render(line))
		}
	}
	return rows
}

func formatDetailText(text string) string {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(trimmed), "", "  "); err == nil {
			return buf.String()
		}
	}
	return text
}

func renderDetailBlock(text string, width int, border, bodyStyle lipgloss.Style) []string {
	if width >= 16 {
		contentWidth := max(1, width-6)
		var wrapped []string
		for _, raw := range strings.Split(text, "\n") {
			for _, line := range wrapWords(raw, contentWidth) {
				wrapped = append(wrapped, bodyStyle.Render(line))
			}
		}
		box := frameBox("", wrapped, width-2, border)
		for i := range box {
			box[i] = "  " + box[i]
		}
		return box
	}
	contentWidth := max(1, width-4)
	var rows []string
	for _, raw := range strings.Split(text, "\n") {
		for _, line := range wrapWords(raw, contentWidth) {
			rows = append(rows, "  "+border.Render("│ ")+bodyStyle.Render(line))
		}
	}
	return rows
}

func renderQuestionLines(text string, bodyWidth int) []string {
	var rows []string
	for _, raw := range strings.Split(text, "\n") {
		if idx, rest, ok := splitChoiceLine(raw); ok {
			label, desc, hasDesc := strings.Cut(rest, ": ")
			prefix := idx + ". "
			indent := strings.Repeat(" ", cells(prefix))
			avail := max(1, bodyWidth-cells(prefix))
			styledLabel := styleBright.Render(label)
			combined := label
			if hasDesc && desc != "" {
				combined = label + ": " + desc
			}
			if cells(combined) <= avail {
				line := "  " + styleMuted.Render(prefix) + styledLabel
				if hasDesc && desc != "" {
					line += styleDim.Render(" — ") + styleMuted.Render(desc)
				}
				rows = append(rows, line)
				continue
			}
			for i, wline := range wrapWords(label, avail) {
				if i == 0 {
					rows = append(rows, "  "+styleMuted.Render(prefix)+styleBright.Render(wline))
				} else {
					rows = append(rows, "  "+indent+styleBright.Render(wline))
				}
			}
			if hasDesc && desc != "" {
				for _, wline := range wrapWords(desc, avail) {
					rows = append(rows, "  "+indent+styleMuted.Render(wline))
				}
			}
			continue
		}
		for _, line := range wrapWords(raw, bodyWidth) {
			rows = append(rows, styleBorderIce.Render("▎ ")+styleBrightBold.Render(line))
		}
	}
	return rows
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

func roleStyle(role Role) (lipgloss.Style, string, lipgloss.Style) {
	switch role {
	case RoleUser:
		return styleUserLabel, "You", styleBright
	case RoleOrchestrator:
		return styleOrchLabel, "Orchestrator", stylePrimary
	case RoleSubagent:
		return styleSubLabel, "Subagent", stylePrimary
	case RoleError:
		return styleErrorLabel, "Error", styleErrorText
	default:
		return styleMuted, "", styleMuted
	}
}

func speaker(target string) (name, model string) {
	cli, model, _ := strings.Cut(target, "/")
	switch cli {
	case "claude":
		return "Claude", model
	case "codex":
		return "Codex", model
	case "agy":
		return "Antigravity", model
	default:
		return "Orchestrator", model
	}
}

func roleHeader(labelStyle lipgloss.Style, label, title string, width int) string {
	gutter := labelStyle.Render("▎") + " "
	if title == "" {
		return gutter + labelStyle.Render(clip(label, max(1, width-2)))
	}
	avail := max(1, width-2-cells(label)-3)
	return gutter + labelStyle.Render(label) + styleDim.Render(" · ") + styleMuted.Render(clip(title, avail))
}

func diffLineStyle(line string) lipgloss.Style {
	switch {
	case strings.HasPrefix(line, "diff --git "), strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"), strings.HasPrefix(line, "index "):
		return styleDiffMeta
	case strings.HasPrefix(line, "@@"):
		return styleDiffHunk
	case strings.HasPrefix(line, "+"):
		return styleDiffAdd
	case strings.HasPrefix(line, "-"):
		return styleDiffDel
	default:
		return stylePrimary
	}
}

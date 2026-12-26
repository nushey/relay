package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
)

func (m *model) renderPanel(width, height int) ([]string, string, int, int) {
	framed := height >= 10 && width >= 16
	innerWidth := width
	if framed {
		innerWidth = max(1, width-4)
	}

	switch {
	case m.permission():
		return m.consentPanel(width, height, innerWidth, framed)
	case m.selecting():
		return m.selectPanel(width, height, innerWidth, framed)
	case m.picking:
		return m.modelPanel(width, height, innerWidth, framed)
	case m.pickingDefault:
		return m.defaultModelPanel(width, height, innerWidth, framed)
	case m.pickingSkill:
		return m.skillPanel(width, height, innerWidth, framed)
	default:
		return m.composerPanel(width, height, innerWidth, framed)
	}
}

func (m *model) consentPanel(width, height, innerWidth int, framed bool) ([]string, string, int, int) {
	title := "Permission"
	choices := [][2]string{{"y", "Allow once"}, {"n", "Deny"}}
	if m.questions[0].prompt.Session {
		choices = [][2]string{{"y", "Allow once"}, {"s", "Allow for this session"}, {"n", "Deny"}}
	}
	if m.kind() == Confirm {
		title = "Confirmation"
		choices = [][2]string{{"y", "Yes"}, {"n", "No"}}
	}
	denied := choices[len(choices)-1][1]
	var pills, keys []string
	state, plain := styleDim.Render("Default: "+denied), denied+" by default"
	for _, choice := range choices {
		style := styleMuted
		if m.consent == choice[0] {
			style, plain = styleAmberBold, choice[1]
			if choice[0] == "n" {
				style = styleErrorLabel
			}
			state = style.Render("Selected")
		}
		pills = append(pills, style.Render("["+choice[0]+"] "+choice[1]))
		keys = append(keys, choice[0]+" "+choice[1])
	}
	hints := strings.Join(keys, " · ") + " · Enter Confirm · Esc " + denied
	prompt := m.questions[0].prompt
	promptText := ""
	if m.kind() == Confirm {
		promptText = strings.TrimSpace(prompt.Text)
	}
	heading := prompt.heading()
	if !framed {
		label := title + " · " + plain
		if heading != "" {
			label = heading + " · " + plain
		} else if promptText != "" {
			label = strings.ReplaceAll(promptText, "\n", " ") + " · " + plain
		}
		rows := []string{styleAmberBold.Render(clip(label, width))}
		return append(rows, m.consentDetail(height, width, len(rows))...), hints, 0, -1
	}
	var rows []string
	if heading != "" {
		wrapped := wrapWords(heading, innerWidth)
		for _, line := range wrapped[:min(len(wrapped), 2)] {
			rows = append(rows, styleBrightBold.Render(line))
		}
	}
	var footer []string
	if promptText != "" {
		for _, line := range wrapWords(promptText, innerWidth) {
			footer = append(footer, styleBrightBold.Render(line))
		}
	}
	pillRow := strings.Join(append(pills, state), "   ")
	if lipgloss.Width(pillRow) > innerWidth {
		footer = append(footer, pills...)
		footer = append(footer, state)
	} else {
		footer = append(footer, pillRow)
	}
	rows = append(rows, m.consentDetail(height, innerWidth, len(rows)+len(footer)+2)...)
	return frameBox(title, append(rows, footer...), width, styleBorderAmber, styleAmberBold), hints, 0, -1
}

func (m *model) consentDetail(height, width, used int) []string {
	detail := strings.TrimRight(m.questions[0].prompt.Detail, "\n ")
	if detail == "" {
		m.consentScroll = 0
		return nil
	}
	lines := wrapWords(formatDetailText(detail), width)
	header := 1
	if height >= 6 {
		header = 2
	}
	bar := min(1, len(m.jobs))
	window := max(1, height-header-bar-1-used-height/4)
	overflow := len(lines) > window
	if overflow {
		window = max(1, window-1)
	}
	m.consentScroll = max(0, min(m.consentScroll, len(lines)-window))
	end := min(len(lines), m.consentScroll+window)
	var rows []string
	for _, line := range lines[m.consentScroll:end] {
		rows = append(rows, styleBright.Render(line))
	}
	if overflow {
		var parts []string
		if below := len(lines) - end; below > 0 {
			parts = append(parts, fmt.Sprintf("↓ %d more lines", below))
		}
		if m.consentScroll > 0 {
			parts = append(parts, fmt.Sprintf("↑ %d above", m.consentScroll))
		}
		parts = append(parts, "↑/↓ scroll")
		rows = append(rows, styleMuted.Render(clip(strings.Join(parts, " · "), width)))
	}
	return rows
}

func (m *model) composerPanel(width, height, innerWidth int, framed bool) ([]string, string, int, int) {
	title, hints, borderStyle, promptStyle := m.composerChrome(width, framed)

	var promptRows []string
	if m.question() {
		promptRows = m.questionRows(height, innerWidth)
	}

	in := m.editor()
	shown := in.text
	if m.question() && m.questions[0].prompt.Secret {
		shown = []rune(strings.Repeat("•", len(in.text)))
	}
	bodyWidth := max(1, innerWidth-2)
	wrapped, curRow, curCol := wrapInput(shown, in.pos, bodyWidth)
	maxRows := max(3, height/3)
	start := max(0, curRow-maxRows+1)
	end := min(len(wrapped), start+maxRows)
	rows := append([]string{}, promptRows...)
	for i := start; i < end; i++ {
		prefix := "  "
		if i == 0 {
			prefix = "› "
		}
		text := wrapped[i]
		styledText := styleBright.Render(text)
		if len(shown) == 0 && i == 0 && m.chat() {
			styledText = styleDim.Render(clip("Message Relay… (F2 switch model)", bodyWidth))
		}
		rows = append(rows, promptStyle.Render(prefix)+styledText)
	}

	cmdMatches := m.commandMatches()
	var popup []string
	if len(cmdMatches) > 0 {
		hints = "↑/↓ Navigate · Enter Insert/Run · Esc Dismiss"
		popup = m.renderCommandPopup(cmdMatches, width, height)
	}

	if !framed {
		out := append(popup, rows...)
		return out, hints, min(width-1, 2+curCol), len(popup) + len(promptRows) + (curRow - start)
	}
	box := frameBox(title, rows, width, borderStyle, promptStyle)
	out := append(popup, box...)
	return out, hints, min(width-2, 4+curCol), len(popup) + 1 + len(promptRows) + (curRow - start)
}

func (m *model) composerChrome(width int, framed bool) (title, hints string, borderStyle, promptStyle lipgloss.Style) {
	hints = "PgUp/PgDn Scroll · Ctrl+C Quit"
	borderStyle = styleBorderDim
	promptStyle = styleDim
	if m.cancellable() {
		hints = "Esc Cancel turn · " + hints
	}
	if m.work.Cancel != nil {
		title = m.work.Agent
		if m.work.Workers > 1 {
			title = fmt.Sprintf("%d subagents running", m.work.Workers)
		}
		if m.work.Tool != "" {
			title += " · " + m.work.Tool
		}
		if framed {
			title = clip(title, max(1, width-6))
		} else {
			hints = title + " · " + hints
		}
	}
	if m.chat() {
		hints = "F2 Model · /help Commands · PgUp/PgDn Scroll · Ctrl+C Quit"
		if m.status.State != "" {
			borderStyle = styleBorderAmber
			promptStyle = styleAmberBold
		} else {
			borderStyle = styleBorderIdle
			promptStyle = styleBrand
		}
	} else if len(m.questions) != 0 {
		title = "Answer"
		hints = "Enter Submit · Esc Cancel · PgUp/PgDn Scroll · Ctrl+C Quit"
		borderStyle = styleBorderAmber
		promptStyle = styleAmberBold
	}
	return title, hints, borderStyle, promptStyle
}

func (m *model) questionRows(height, innerWidth int) []string {
	var promptRows []string
	if heading := m.questions[0].prompt.heading(); heading != "" {
		promptRows = append(promptRows, styleBrightBold.Render(clip(heading, innerWidth)))
	}
	if promptText := strings.TrimSpace(m.questions[0].prompt.Text); promptText != "" {
		wrappedPrompt := wrapWords(promptText, innerWidth)
		maxPrompt := max(1, height/4)
		if len(wrappedPrompt) > maxPrompt {
			wrappedPrompt = wrappedPrompt[len(wrappedPrompt)-maxPrompt:]
		}
		for _, line := range wrappedPrompt {
			promptRows = append(promptRows, styleMuted.Render(line))
		}
	}
	return promptRows
}

func frameBox(title string, body []string, width int, border, titleStyle lipgloss.Style) []string {
	inner := max(1, width-2)
	var top string
	if title == "" || inner < cells(title)+4 {
		top = border.Render("╭" + strings.Repeat("─", inner) + "╮")
	} else {
		rest := max(0, inner-cells(title)-3)
		top = border.Render("╭─ ") + titleStyle.Render(title) + border.Render(" "+strings.Repeat("─", rest)+"╮")
	}
	contentWidth := max(1, width-4)
	lines := make([]string, 0, len(body)+2)
	lines = append(lines, top)
	for _, row := range body {
		rowWidth := lipgloss.Width(row)
		pad := max(0, contentWidth-rowWidth)
		lines = append(lines, border.Render("│")+" "+row+strings.Repeat(" ", pad)+" "+border.Render("│"))
	}
	lines = append(lines, border.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return lines
}

func (m *model) editorBodyWidth() int {
	width := max(1, m.width)
	height := max(1, m.height)
	innerWidth := width
	if height >= 10 && width >= 16 {
		innerWidth = max(1, width-4)
	}
	return max(1, innerWidth-2)
}

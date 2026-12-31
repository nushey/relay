package tui

import (
	"cmp"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) renderPanel(width, height int) ([]string, string, int, int) {
	innerWidth, framed := panelFrame(width, height)

	switch {
	case m.permission():
		return m.consentPanel(width, height, innerWidth, framed)
	case m.selecting():
		return m.selectPanel(width, height, innerWidth, framed)
	case m.picker == pickerModel:
		return m.modelPanel(width, height, innerWidth, framed)
	case m.picker == pickerDefault:
		return m.defaultModelPanel(width, height, innerWidth, framed)
	case m.picker == pickerSkill:
		return m.skillPanel(width, height, innerWidth, framed)
	default:
		return m.composerPanel(width, height, innerWidth, framed)
	}
}

func panelFrame(width, height int) (innerWidth int, framed bool) {
	if height >= 10 && width >= 16 {
		return max(1, width-4), true
	}
	return width, false
}

func headerRows(height int) int {
	if height >= 6 {
		return 2
	}
	return 1
}

func (m *model) chromeRows(width, height, panelRows int) (header, jobBar int) {
	rows, _, gap := m.jobBarLayout(width, height, panelRows)
	return headerRows(height), len(rows) + gap
}

func (m *model) consentPanel(width, height, innerWidth int, framed bool) ([]string, string, int, int) {
	title := "Permission"
	choices := [][3]string{{"y", "Allow once", "Once"}, {"n", "Deny", "Deny"}}
	if m.questions[0].prompt.Session {
		choices = [][3]string{{"y", "Allow once", "Once"}, {"s", "Allow for this session", "Session"}, {"n", "Deny", "Deny"}}
	}
	denied := choices[len(choices)-1][1]
	var pills, shortPills, keys []string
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
		shortPills = append(shortPills, style.Render("["+choice[0]+"] "+choice[2]))
		keys = append(keys, choice[0]+" "+choice[1])
	}
	hints := strings.Join(keys, " · ") + " · Enter Confirm · Esc " + denied
	prompt := m.questions[0].prompt
	heading := prompt.heading()
	if !framed {
		label := title + " · " + plain
		if heading != "" {
			label = heading + " · " + plain
		}
		rows := []string{styleAmberBold.Render(clip(label, width))}
		return append(rows, m.consentDetail(height, width, len(rows), "")...), hints, 0, -1
	}
	var headingRows []string
	if heading != "" {
		wrapped := wrapWords(heading, innerWidth)
		for _, line := range wrapped[:min(len(wrapped), 2)] {
			headingRows = append(headingRows, styleBrightBold.Render(line))
		}
	}
	var footer []string
	pillRow := strings.Join(append(pills, state), "   ")
	if lipgloss.Width(pillRow) > innerWidth {
		footer = append(footer, pills...)
		footer = append(footer, state)
	} else {
		footer = append(footer, pillRow)
	}
	detailRows := 0
	if detail := m.consentText(); detail != "" {
		detailRows = min(2, len(wrapWords(detail, innerWidth)))
	}
	budget := height - headerRows(height) - 1
	overflows := func() bool { return 2+len(headingRows)+len(footer)+detailRows > budget }
	if overflows() {
		footer = flowRow(append(shortPills, state), innerWidth)
	}
	if overflows() {
		footer = flowRow(shortPills, innerWidth)
	}
	lead := ""
	if overflows() {
		lead, headingRows = heading, nil
	}
	rows := append(headingRows, m.consentDetail(height, innerWidth, len(headingRows)+len(footer)+2, lead)...)
	return frameBox(styleAmberBold.Render(title), append(rows, footer...), width, styleBorderAmber), hints, 0, -1
}

func flowRow(parts []string, width int) []string {
	rows := parts[:1:1]
	for _, part := range parts[1:] {
		if joined := rows[len(rows)-1] + "   " + part; cells(joined) <= width {
			rows[len(rows)-1] = joined
		} else {
			rows = append(rows, part)
		}
	}
	return rows
}

func (m *model) consentText() string {
	detail := strings.TrimRight(m.questions[0].prompt.Detail, "\n ")
	if detail == "" {
		return ""
	}
	return formatDetailText(detail)
}

func (m *model) consentDetail(height, width, used int, lead string) []string {
	var lines []string
	for _, text := range []string{lead, m.consentText()} {
		if text != "" {
			lines = append(lines, wrapWords(text, width)...)
		}
	}
	if len(lines) == 0 {
		m.consentScroll = 0
		return nil
	}
	header, bar := m.chromeRows(m.mainWidth(), height, used)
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

const promptMarker = "› "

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
	prefix := m.promptPrefix(width, framed)
	bodyWidth := max(1, innerWidth-cells(prefix))
	wrapped, curRow, curCol := wrapInput(shown, in.pos, bodyWidth)
	maxRows := max(3, height/3)
	start := max(0, curRow-maxRows+1)
	end := min(len(wrapped), start+maxRows)
	rows := append([]string{}, promptRows...)
	for i := start; i < end; i++ {
		lead := promptStyle.Render(strings.Repeat(" ", cells(prefix)))
		if i == 0 || i == start && !framed {
			lead = m.styledPrefix(width, framed, promptStyle)
		}
		text := clip(wrapped[i], bodyWidth)
		styledText := styleBright.Render(text)
		if len(shown) == 0 && i == 0 && m.chat() {
			styledText = styleDim.Render(clip("Message Relay… (F2 switch model)", bodyWidth))
		}
		rows = append(rows, lead+styledText)
	}

	cmdMatches := m.commandMatches()
	var popup []string
	if len(cmdMatches) > 0 {
		hints = "↑/↓ Navigate · Enter Insert/Run · Esc Dismiss"
		popup = m.renderCommandPopup(cmdMatches, width, height)
	}

	box, cursorX, cursorRow := rows, min(width-1, cells(prefix)+curCol), len(promptRows)+(curRow-start)
	if framed {
		box, cursorX, cursorRow = frameBox(title, rows, width, borderStyle), min(width-2, 4+curCol), cursorRow+1
	}
	header, jobBar := m.chromeRows(width, height, len(box)+len(popup))
	above := append(m.renderQueue(width, height, height-header-jobBar-1-len(box)-len(popup)), popup...)
	return append(above, box...), hints, cursorX, len(above) + cursorRow
}

func (m *model) composerChrome(width int, framed bool) (title, hints string, borderStyle, promptStyle lipgloss.Style) {
	hints = "Ctrl+C Quit"
	borderStyle = styleBorderDim
	promptStyle = styleDim
	_, modeStyle, modeBorder := m.workModeChrome()
	if m.cancellable() {
		hints = "Esc Cancel turn · " + hints
	}
	agent := ""
	if m.work.Cancel != nil {
		agent = m.work.Agent
		switch {
		case m.work.Workers > 1:
			agent = fmt.Sprintf("%d subagents running", m.work.Workers)
		case m.work.Workers == 1:
			agent = "1 subagent running"
		}
		if !framed {
			hints = agent + " · " + hints
		}
	}
	if m.composing() {
		var plain string
		plain, title, _ = m.modeTitle(width - 6)
		if agent != "" {
			title += styleDim.Render(clip(" · "+agent, max(0, width-6-cells(plain))))
		}
	}
	if m.chat() {
		toggle := ""
		if sidebarEligible(m.width, m.height) {
			toggle = " · F4 Sidebar"
		}
		hints = "Tab Code/Plan · Shift+Tab Permission · F2 Model" + toggle + " · /help · Ctrl+C Quit"
		if m.status.State != "" {
			borderStyle = styleBorderAmber
			promptStyle = styleAmberBold
		} else {
			borderStyle = modeBorder
			promptStyle = modeStyle
		}
	} else if len(m.questions) != 0 {
		title = styleAmberBold.Render("Answer")
		hints = "Enter Submit · Esc Cancel · Ctrl+C Quit"
		borderStyle = styleBorderAmber
		promptStyle = styleAmberBold
	}
	if m.chat() && m.status.State == "" && m.sidebarFocused() {
		borderStyle = styleBorderDim
	}
	return title, hints, borderStyle, promptStyle
}

func (m *model) modeTitle(budget int) (plain, styled string, whole bool) {
	label, labelStyle, _ := m.workModeChrome()
	if m.status.Mode == "" {
		return label, labelStyle.Render(label), cells(label) <= budget
	}
	pair := label + " | "
	complete := func(permission string) bool {
		return strings.HasSuffix(permission, m.targetMode()) && !strings.HasPrefix(permission, "→")
	}
	permission, permissionStyled := m.modeLabel(budget - cells(pair))
	if complete(permission) {
		return pair + permission, labelStyle.Render(label) + styleDim.Render(" | ") + permissionStyled, true
	}
	permission, permissionStyled = m.modeLabel(budget)
	return permission, permissionStyled, complete(permission)
}

func (m *model) targetMode() string {
	return cmp.Or(m.status.PendingMode, m.status.Mode)
}

func (m *model) riskyMode() bool {
	return m.status.Mode == "yolo" || m.targetMode() != m.status.Mode
}

func (m *model) workModeChrome() (label string, prompt, border lipgloss.Style) {
	if m.status.WorkMode == "plan" {
		return "Plan", styleOrchLabel, styleBorderIce
	}
	return "Code", styleBrand, styleBorderIdle
}

func (m *model) promptPrefix(width int, framed bool) string {
	label, _ := m.promptLabel(width, framed)
	return label + promptMarker
}

func (m *model) promptLabel(width int, framed bool) (plain, styled string) {
	if framed || m.question() {
		return "", ""
	}
	budget := width - cells(promptMarker) - 2
	gap := func(label string) string {
		if width-cells(label+" "+promptMarker) < 2 {
			return ""
		}
		return " "
	}
	label, labelStyle, _ := m.workModeChrome()
	if m.composing() && m.status.Mode != "" {
		pair, styledPair, whole := m.modeTitle(budget)
		if whole && (m.riskyMode() || strings.HasPrefix(pair, label)) {
			return pair + gap(pair), styledPair + gap(pair)
		}
	}
	if cells(label) > budget {
		return "", ""
	}
	return label + gap(label), labelStyle.Render(label + gap(label))
}

func (m *model) styledPrefix(width int, framed bool, marker lipgloss.Style) string {
	plain, styled := m.promptLabel(width, framed)
	if !m.composing() {
		return marker.Render(plain + promptMarker)
	}
	return styled + marker.Render(promptMarker)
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

func frameBox(title string, body []string, width int, border lipgloss.Style) []string {
	inner := max(1, width-2)
	var top string
	if title == "" || inner < cells(title)+4 {
		top = border.Render("╭" + strings.Repeat("─", inner) + "╮")
	} else {
		rest := max(0, inner-cells(title)-3)
		top = border.Render("╭─ ") + title + border.Render(" "+strings.Repeat("─", rest)+"╮")
	}
	contentWidth := max(1, width-4)
	lines := make([]string, 0, len(body)+2)
	lines = append(lines, top)
	for _, row := range body {
		row = ansi.Truncate(row, contentWidth, "…")
		rowWidth := lipgloss.Width(row)
		pad := max(0, contentWidth-rowWidth)
		lines = append(lines, border.Render("│")+" "+row+strings.Repeat(" ", pad)+" "+border.Render("│"))
	}
	lines = append(lines, border.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return lines
}

func (m *model) editorBodyWidth() int {
	width := m.mainWidth()
	innerWidth, framed := panelFrame(width, max(1, m.height))
	return max(1, innerWidth-cells(m.promptPrefix(width, framed)))
}

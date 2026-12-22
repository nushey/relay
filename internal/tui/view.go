package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

var (
	bgCanvas = color.RGBA{R: 0x12, G: 0x16, B: 0x1A, A: 255}
	fgCanvas = color.RGBA{R: 0xE6, G: 0xEC, B: 0xF0, A: 255}

	colorLime     = lipgloss.Color("#B8FF47")
	colorIce      = lipgloss.Color("#7DD3FC")
	colorViolet   = lipgloss.Color("#C4B5FD")
	colorAmber    = lipgloss.Color("#FBBF24")
	colorCoral    = lipgloss.Color("#F87171")
	colorDiffAdd  = lipgloss.Color("#4ADE80")
	colorDiffDel  = lipgloss.Color("#F87171")
	colorDiffHunk = lipgloss.Color("#67E8F9")
	colorBright   = lipgloss.Color("#F8FAFC")
	colorPrimary  = lipgloss.Color("#E6ECF0")
	colorMuted    = lipgloss.Color("#94A3B8")
	colorDim      = lipgloss.Color("#64748B")
	colorBorder   = lipgloss.Color("#2A3441")

	styleBrand        = lipgloss.NewStyle().Foreground(colorLime).Bold(true)
	styleUserLabel    = lipgloss.NewStyle().Foreground(colorLime).Bold(true)
	styleOrchLabel    = lipgloss.NewStyle().Foreground(colorIce).Bold(true)
	styleSubLabel     = lipgloss.NewStyle().Foreground(colorViolet).Bold(true)
	styleErrorLabel   = lipgloss.NewStyle().Foreground(colorCoral).Bold(true)
	styleDiffLabel    = lipgloss.NewStyle().Foreground(colorDiffHunk).Bold(true)
	styleBright       = lipgloss.NewStyle().Foreground(colorBright)
	styleBrightBold   = lipgloss.NewStyle().Foreground(colorBright).Bold(true)
	stylePrimary      = lipgloss.NewStyle().Foreground(colorPrimary)
	styleMuted        = lipgloss.NewStyle().Foreground(colorMuted)
	styleDim          = lipgloss.NewStyle().Foreground(colorDim)
	styleErrorText    = lipgloss.NewStyle().Foreground(colorCoral)
	styleAmberBold    = lipgloss.NewStyle().Foreground(colorAmber).Bold(true)
	styleDiffAdd      = lipgloss.NewStyle().Foreground(colorDiffAdd)
	styleDiffDel      = lipgloss.NewStyle().Foreground(colorDiffDel)
	styleDiffHunk     = lipgloss.NewStyle().Foreground(colorDiffHunk)
	styleDiffMeta     = lipgloss.NewStyle().Foreground(colorMuted).Bold(true)
	styleBorderDim    = lipgloss.NewStyle().Foreground(colorBorder)
	styleBorderLime   = lipgloss.NewStyle().Foreground(colorLime)
	styleBorderAmber  = lipgloss.NewStyle().Foreground(colorAmber)
	styleBorderIce    = lipgloss.NewStyle().Foreground(colorIce)
	stylePickerActive = lipgloss.NewStyle().Foreground(colorLime).Bold(true)
)

func (m *model) View() tea.View {
	width := max(1, m.width)
	height := max(1, m.height)

	panel, hints, cursorX, cursorRow := m.renderPanel(width, height)
	jobIdx := m.selectedJobIdx()
	if jobIdx >= 0 {
		hints = "Esc Back to chat · F3 Next job · " + hints
		if m.jobScroll > 0 {
			hints = "↑ Scrolled · " + hints
		}
	} else {
		if len(m.jobs) > 0 {
			hints = "F3 Jobs · " + hints
		}
		if m.scroll > 0 {
			hints = "↑ Scrolled · " + hints
		}
	}

	if m.quitArmed {
		hints = "Press Ctrl+C again to quit"
	}

	screen := []string{m.renderHeader(width)}
	if height >= 6 {
		screen = append(screen, styleBorderDim.Render(strings.Repeat("─", width)))
	}

	jobBar := m.renderJobBar(width)
	barLines := 0
	if jobBar != "" {
		barLines = 1
	}

	space := max(0, height-len(screen)-barLines-len(panel)-1)
	if jobIdx >= 0 {
		rows := m.renderJobDetail(m.jobs[jobIdx], width)
		top := max(0, min(m.jobScroll, max(0, len(rows)-space)))
		bottom := min(len(rows), top+space)
		screen = append(screen, rows[top:bottom]...)
		for i := bottom - top; i < space; i++ {
			screen = append(screen, "")
		}
	} else if len(m.entries) == 0 && space >= 3 {
		screen = append(screen, renderEmpty(width, space)...)
	} else {
		rows := m.rows()
		bottom := max(0, len(rows)-m.scroll)
		top := max(0, bottom-space)
		screen = append(screen, rows[top:bottom]...)
		for i := bottom - top; i < space; i++ {
			screen = append(screen, "")
		}
	}

	if jobBar != "" {
		m.jobBarRow = len(screen)
		screen = append(screen, jobBar)
	} else {
		m.jobBarRow = -1
		m.jobSpans = nil
	}

	panelTop := len(screen)
	screen = append(screen, panel...)
	screen = append(screen, styleDim.Render(clip(" "+hints, width)))

	view := tea.NewView(strings.Join(screen[:min(height, len(screen))], "\n"))
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	view.BackgroundColor = bgCanvas
	view.ForegroundColor = fgCanvas
	if cursorRow >= 0 && panelTop+cursorRow < height {
		view.Cursor = tea.NewCursor(cursorX, panelTop+cursorRow)
	}
	return view
}

func (m *model) renderHeader(width int) string {
	mark := "⇄ Relay"
	if width < 56 {
		mark = "⇄ R"
	}
	left := " " + styleBrand.Render(mark)
	leftWidth := 1 + cells(mark)

	badgeText, badgeStyled := m.statusBadge()
	badgeWidth := cells(badgeText) + 1
	right := badgeStyled + " "
	modePlain := m.status.Mode
	if m.status.Mode != "" {
		modeStyled := modeStyle(m.status.Mode).Render(m.status.Mode)
		if m.status.PendingMode != "" && m.status.PendingMode != m.status.Mode {
			modePlain += " → " + m.status.PendingMode
			modeStyled += styleDim.Render(" → ") + styleAmberBold.Render(m.status.PendingMode)
		}
		right = modeStyled + "  " + right
		badgeWidth += cells(modePlain) + 2
	}

	avail := width - leftWidth - badgeWidth
	if avail < 1 {
		return clip(" "+strings.TrimLeft(modePlain+" "+mark, " "), width)
	}

	meta := ""
	metaWidth := 0
	repoLabel := m.status.Repo
	if repoLabel != "" && m.status.Branch != "" {
		repoLabel += " (" + m.status.Branch + ")"
	} else if m.status.Branch != "" {
		repoLabel = m.status.Branch
	}
	switch {
	case m.status.Target != "" && repoLabel != "" && avail >= cells(m.status.Target)+cells(repoLabel)+7:
		meta = "   " + stylePrimary.Render(m.status.Target) + styleDim.Render(" · "+repoLabel)
		metaWidth = 3 + cells(m.status.Target) + 3 + cells(repoLabel)
	case m.status.Target != "" && m.status.Repo != "" && avail >= cells(m.status.Target)+cells(m.status.Repo)+7:
		meta = "   " + stylePrimary.Render(m.status.Target) + styleDim.Render(" · "+m.status.Repo)
		metaWidth = 3 + cells(m.status.Target) + 3 + cells(m.status.Repo)
	case m.status.Target != "" && avail >= 6:
		target := clip(m.status.Target, avail-4)
		meta = "   " + stylePrimary.Render(target)
		metaWidth = 3 + cells(target)
	case repoLabel != "" && avail >= 6:
		repo := clip(repoLabel, avail-4)
		meta = "   " + styleDim.Render(repo)
		metaWidth = 3 + cells(repo)
	}

	gap := max(1, width-leftWidth-metaWidth-badgeWidth)
	return left + meta + strings.Repeat(" ", gap) + right
}

func modeStyle(mode string) lipgloss.Style {
	switch mode {
	case "yolo":
		return styleErrorLabel
	case "auto":
		return styleAmberBold
	}
	return styleMuted
}

func (m *model) statusBadge() (string, string) {
	switch {
	case m.kind() == Permission:
		return "▲ Permission", styleAmberBold.Render("▲ Permission")
	case m.kind() == Confirm:
		return "▲ Confirmation", styleAmberBold.Render("▲ Confirmation")
	case m.selecting():
		return "● Select", styleBrand.Render("● Select")
	case m.picking:
		return "● Select model", styleBrand.Render("● Select model")
	case m.pickingDefault:
		return "● Default model", styleBrand.Render("● Default model")
	case m.pickingSkill:
		return "● Select skill", styleBrand.Render("● Select skill")
	case m.question():
		return "▲ Answer pending", styleAmberBold.Render("▲ Answer pending")
	case m.chat() && m.status.State != "":
		text := "● " + m.status.State
		return text, styleAmberBold.Render(text)
	case m.chat():
		return "● Ready", styleBrand.Render("● Ready")
	case m.stopping:
		return "◌ Cancelling…", styleAmberBold.Render("◌ Cancelling…")
	case m.work.Cancel != nil:
		text := "◌ Working " + m.elapsed()
		return text, styleOrchLabel.Render(text)
	default:
		return "◌ Working…", styleOrchLabel.Render("◌ Working…")
	}
}

func renderEmpty(width, space int) []string {
	lines := make([]string, space)
	mid := space / 2
	mark := "⇄ Relay"
	subtitle := "Multi-model chat · F2 model · /help commands"
	if space >= 4 && mid > 0 {
		mid--
	}
	lines[mid] = centerStyled(mark, styleBrand.Render(mark), width)
	if mid+1 < space {
		clipped := clip(subtitle, max(1, width-2))
		lines[mid+1] = centerStyled(clipped, styleDim.Render(clipped), width)
	}
	return lines
}

func centerStyled(plain, styled string, width int) string {
	pad := max(0, (width-cells(plain))/2)
	return strings.Repeat(" ", pad) + styled
}

func (m *model) renderPanel(width, height int) ([]string, string, int, int) {
	framed := height >= 10 && width >= 16
	innerWidth := width
	if framed {
		innerWidth = max(1, width-4)
	}

	switch {
	case m.permission():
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
				style, plain = styleBrand, choice[1]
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
		promptText := strings.TrimSpace(prompt.Text)
		heading := prompt.heading()
		if !framed {
			label := title + " · " + plain
			if heading != "" {
				label = heading + " · " + plain
			} else if promptText != "" {
				label = strings.ReplaceAll(promptText, "\n", " ") + " · " + plain
			}
			return []string{styleAmberBold.Render(clip(label, width))}, hints, 0, -1
		}
		var rows []string
		if heading != "" {
			for _, line := range wrapWords(heading, innerWidth) {
				rows = append(rows, styleBrightBold.Render(line))
			}
		}
		if detail, _, _ := strings.Cut(strings.TrimSpace(prompt.Detail), "\n"); detail != "" {
			rows = append(rows, styleMuted.Render(clip(detail, innerWidth)))
		}
		if promptText != "" {
			for _, line := range wrapWords(promptText, innerWidth) {
				rows = append(rows, styleBrightBold.Render(line))
			}
		}
		pillRow := strings.Join(append(pills, state), "   ")
		if lipgloss.Width(pillRow) > innerWidth {
			rows = append(rows, pills...)
			rows = append(rows, state)
		} else {
			rows = append(rows, pillRow)
		}
		return frameBox(title, rows, width, styleBorderAmber, styleAmberBold), hints, 0, -1

	case m.selecting():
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

	case m.picking:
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

	case m.pickingDefault:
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

	case m.pickingSkill:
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
		return frameBox(title, rows, width, styleBorderLime, styleBrand), hints, min(width-2, 9+column), 1

	default:
		hints := "PgUp/PgDn Scroll · Ctrl+C Quit"
		title := ""
		borderStyle := styleBorderDim
		promptStyle := styleDim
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
				borderStyle = styleBorderLime
				promptStyle = styleBrand
			}
		} else if len(m.questions) != 0 {
			title = "Answer"
			hints = "Enter Submit · Esc Cancel · PgUp/PgDn Scroll · Ctrl+C Quit"
			borderStyle = styleBorderAmber
			promptStyle = styleAmberBold
		}

		var promptRows []string
		if m.question() {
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
}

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
		if tag != "" && innerWidth >= cells(item.label)+len(tag)+4 {
			maxItem = max(1, innerWidth-2-len(tag)-2)
		} else {
			tag = ""
		}
		shown := clip(item.label, maxItem)
		line := itemStyle.Render(prefix + shown)
		if tag != "" {
			gap := max(1, innerWidth-2-cells(shown)-len(tag))
			line += strings.Repeat(" ", gap) + styleDim.Render(tag)
		}
		rows = append(rows, line)
	}
	if !framed {
		return rows, hints, min(width-1, 7+column), 0
	}
	return frameBox(title, rows, width, styleBorderLime, styleBrand), hints, min(width-2, 9+column), 1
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

func (m *model) renderCommandPopup(matches []CommandHint, width, height int) []string {
	sel := max(0, min(m.cmdSelection, len(matches)-1))
	limit := min(len(matches), max(1, height-9))
	start := 0
	if sel >= limit {
		start = sel - limit + 1
	}
	innerWidth := width
	framed := height >= 10 && width >= 16
	if framed {
		innerWidth = max(1, width-4)
	}
	nameWidth := 0
	for _, cmd := range matches {
		nameWidth = max(nameWidth, cells(cmd.Name))
	}
	var rows []string
	for i := start; i < min(len(matches), start+limit); i++ {
		cmd := matches[i]
		prefix := "  "
		nameStyle := styleMuted
		descStyle := styleDim
		if i == sel {
			prefix = "› "
			nameStyle = stylePickerActive
			descStyle = styleMuted
		}
		avail := max(1, innerWidth-2)
		shownName := clip(cmd.Name, avail)
		line := nameStyle.Render(prefix + shownName)
		descAvail := avail - nameWidth - 2
		if cmd.Description != "" && descAvail >= 6 {
			pad := max(0, nameWidth-cells(shownName))
			line += strings.Repeat(" ", pad+2) + descStyle.Render(clip(cmd.Description, descAvail))
		}
		rows = append(rows, line)
	}
	if !framed {
		return rows
	}
	title := "Commands"
	if len(matches) > limit {
		title = fmt.Sprintf("Commands (%d/%d)", sel+1, len(matches))
	}
	return frameBox(title, rows, width, styleBorderDim, styleMuted)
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

func (m *model) pageStep() int {
	width := max(1, m.width)
	height := max(1, m.height)
	panel, _, _, _ := m.renderPanel(width, height)
	header := 1
	if height >= 6 {
		header = 2
	}
	barLines := 0
	if len(m.jobs) > 0 {
		barLines = 1
	}
	return max(1, height-header-barLines-len(panel)-1)
}

func (m *model) clampScroll() {
	step := m.pageStep()
	if idx := m.selectedJobIdx(); idx >= 0 {
		limit := max(0, len(m.renderJobDetail(m.jobs[idx], max(1, m.width)))-step)
		if m.jobScroll > limit {
			m.jobScroll = limit
		}
		if m.jobScroll < 0 {
			m.jobScroll = 0
		}
		return
	}
	limit := max(0, len(m.rows())-step)
	if m.scroll > limit {
		m.scroll = limit
	}
	if m.scroll < 0 {
		m.scroll = 0
	}
}

func jobStateStyle(state string) lipgloss.Style {
	switch state {
	case "running":
		return styleOrchLabel
	case "completed":
		return styleDiffAdd
	case "failed", "interrupted":
		return styleErrorLabel
	case "paused":
		return styleAmberBold
	default:
		return styleMuted
	}
}

func chipTarget(j JobView) string {
	if j.Access == "read" {
		return j.Target + " (read)"
	}
	return j.Target
}

func (m *model) renderJobBar(width int) string {
	if len(m.jobs) == 0 {
		m.jobSpans = nil
		return ""
	}
	selectedIdx := m.selectedJobIdx()
	start := 0
	if selectedIdx >= 0 {
		total := 1
		for i, j := range m.jobs {
			chipPlain := fmt.Sprintf("[%d] %s · %s", i+1, chipTarget(j), j.State)
			total += cells(chipPlain) + 2
			if i == selectedIdx && total > width {
				start = selectedIdx
				break
			}
		}
	}
	var parts []string
	var spans []jobSpan
	col := 1
	for i := start; i < len(m.jobs); i++ {
		if i > start {
			if col+2 >= width {
				break
			}
			parts = append(parts, "  ")
			col += 2
		}
		j := m.jobs[i]
		selected := i == selectedIdx
		prefix := fmt.Sprintf("[%d] ", i+1)
		if selected {
			prefix = fmt.Sprintf("▸[%d] ", i+1)
		}
		target := chipTarget(j)
		chipPlain := prefix + target + " · " + j.State
		avail := width - col
		if avail <= 0 {
			break
		}
		if cells(chipPlain) > avail {
			clipped := clip(chipPlain, avail)
			if selected {
				parts = append(parts, stylePickerActive.Render(clipped))
			} else {
				parts = append(parts, styleMuted.Render(clipped))
			}
			spans = append(spans, jobSpan{start: col, end: col + cells(clipped), id: j.ID})
			col += cells(clipped)
			break
		}
		var styled string
		if selected {
			styled = stylePickerActive.Render(prefix+target) + styleDim.Render(" · ") + jobStateStyle(j.State).Render(j.State)
		} else {
			styled = styleDim.Render(prefix) + styleMuted.Render(target) + styleDim.Render(" · ") + jobStateStyle(j.State).Render(j.State)
		}
		parts = append(parts, styled)
		w := cells(chipPlain)
		spans = append(spans, jobSpan{start: col, end: col + w, id: j.ID})
		col += w
	}
	m.jobSpans = spans
	return " " + strings.Join(parts, "")
}

func (m *model) renderJobDetail(job JobView, width int) []string {
	bodyWidth := max(1, width-3)
	var rows []string
	header := fmt.Sprintf("Job %s · %s · %s", job.ID, job.Target, job.State)
	if job.Observed != "" && job.State != "running" {
		header += " · observed " + job.Observed
	}
	if job.Access != "" {
		header += " · " + job.Access + " access"
	}
	rows = append(rows, styleSubLabel.Render("▎ "+clip(header, max(1, width-2))))
	section := func(title string, style lipgloss.Style, lines []string) {
		if len(lines) == 0 {
			return
		}
		rows = append(rows, "", style.Render(title))
		for _, value := range lines {
			for _, line := range wrapWords(value, max(1, width-4)) {
				rows = append(rows, styleMuted.Render("  "+line))
			}
		}
	}
	section("Conflicts", styleErrorLabel, job.ConflictFiles)
	if job.WorktreePath != "" {
		section("Preserved worktree", styleDim, []string{job.WorktreePath})
	}
	if job.PatchPath != "" {
		section("Saved patch", styleDim, []string{job.PatchPath})
	}

	if len(job.Activity) > 0 {
		rows = append(rows, "")
		rows = append(rows, styleDim.Render("Activity"))
		for _, act := range job.Activity {
			rows = append(rows, renderActivityLines(act.Label, act.Done, width)...)
		}
	}
	if job.Result != "" {
		rows = append(rows, "")
		rows = append(rows, styleDim.Render("Result"))
		for _, line := range m.markdown.render(job.Result, bodyWidth) {
			rows = append(rows, "  "+line)
		}
	}
	if job.Error != "" {
		rows = append(rows, "")
		rows = append(rows, styleErrorLabel.Render("Error"))
		for _, line := range wrapWords(job.Error, bodyWidth) {
			rows = append(rows, "  "+styleErrorText.Render(line))
		}
	}
	if len(job.Denied) > 0 {
		rows = append(rows, "")
		rows = append(rows, styleAmberBold.Render("Denied actions"))
		for _, d := range job.Denied {
			for i, line := range wrapWords(d, max(1, width-4)) {
				prefix := "  - "
				if i > 0 {
					prefix = "    "
				}
				rows = append(rows, styleMuted.Render(prefix+line))
			}
		}
	}
	if len(job.Activity) == 0 && job.Result == "" && job.Error == "" && len(job.Denied) == 0 && len(job.ConflictFiles) == 0 && job.WorktreePath == "" && job.PatchPath == "" {
		rows = append(rows, "")
		rows = append(rows, styleMuted.Render("  Waiting for output…"))
	}
	return rows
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

func (m *model) rows() []string {
	width := max(1, m.width)
	bodyWidth := max(1, width-3)
	var rows []string
	for idx, entry := range m.entries {
		if idx > 0 && !(entry.Role == RoleSystem && m.entries[idx-1].Role == RoleSystem) && !(entry.Role == RoleActivity && m.entries[idx-1].Role == RoleActivity) {
			rows = append(rows, "")
		}
		switch entry.Role {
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
			case entry.Role == RoleOrchestrator || entry.Role == RoleSubagent:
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

func renderDetailBlock(text string, width int, border, bodyStyle lipgloss.Style) []string {
	if width >= 16 {
		contentWidth := max(1, width-6)
		var wrapped []string
		for _, raw := range strings.Split(text, "\n") {
			for _, line := range wrapWords(raw, contentWidth) {
				wrapped = append(wrapped, bodyStyle.Render(line))
			}
		}
		box := frameBox("", wrapped, width-2, border, border)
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
				line := "  " + styleBrand.Render(prefix) + styledLabel
				if hasDesc && desc != "" {
					line += styleDim.Render(" — ") + styleMuted.Render(desc)
				}
				rows = append(rows, line)
				continue
			}
			for i, wline := range wrapWords(label, avail) {
				if i == 0 {
					rows = append(rows, "  "+styleBrand.Render(prefix)+styleBright.Render(wline))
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

func wrapWords(text string, width int) []string {
	if width <= 0 {
		return []string{""}
	}
	var out []string
	for _, para := range strings.Split(text, "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		out = append(out, wrapParagraph(para, width)...)
	}
	return out
}

func wrapParagraph(para string, width int) []string {
	var lines []string
	var cur strings.Builder
	curWidth := 0

	flush := func() {
		lines = append(lines, strings.TrimRight(cur.String(), " "))
		cur.Reset()
		curWidth = 0
	}

	i := 0
	for i < len(para) {
		if para[i] == ' ' {
			j := i
			for j < len(para) && para[j] == ' ' {
				j++
			}
			spaces := para[i:j]
			i = j
			if curWidth == 0 {
				if len(lines) == 0 && len(spaces) < width {
					cur.WriteString(spaces)
					curWidth += len(spaces)
				}
				continue
			}
			if curWidth+len(spaces) <= width {
				cur.WriteString(spaces)
				curWidth += len(spaces)
			} else {
				flush()
			}
			continue
		}
		j := i
		for j < len(para) && para[j] != ' ' {
			j++
		}
		word := para[i:j]
		i = j
		w := cells(word)
		if curWidth > 0 && curWidth+w > width {
			flush()
		}
		if w <= width {
			cur.WriteString(word)
			curWidth += w
			continue
		}
		for _, r := range word {
			rw := runeCells(r)
			if curWidth > 0 && curWidth+rw > width {
				flush()
			}
			cur.WriteRune(r)
			curWidth += rw
		}
	}
	if cur.Len() > 0 || len(lines) == 0 {
		lines = append(lines, strings.TrimRight(cur.String(), " "))
	}
	return lines
}

type lineSpan struct {
	start int
	end   int
}

func inputLayout(runes []rune, pos, width int) ([]lineSpan, int, int) {
	if width <= 0 {
		width = 1
	}
	var spans []lineSpan
	start := 0
	curWidth := 0
	curRow, curCol := 0, 0
	posSet := false

	for i, r := range runes {
		if i == pos {
			curRow, curCol, posSet = len(spans), curWidth, true
		}
		if r == '\n' {
			spans = append(spans, lineSpan{start: start, end: i})
			start = i + 1
			curWidth = 0
			continue
		}
		rw := runeCells(r)
		if curWidth > 0 && curWidth+rw > width {
			spans = append(spans, lineSpan{start: start, end: i})
			start = i
			curWidth = 0
			if i == pos {
				curRow, curCol = len(spans), 0
			}
		}
		curWidth += rw
	}
	if !posSet {
		curRow, curCol = len(spans), curWidth
	}
	spans = append(spans, lineSpan{start: start, end: len(runes)})
	return spans, curRow, curCol
}

func wrapInput(runes []rune, pos, width int) ([]string, int, int) {
	if width <= 0 {
		width = 1
	}
	spans, curRow, curCol := inputLayout(runes, pos, width)
	lines := make([]string, len(spans))
	for i, sp := range spans {
		lines[i] = string(runes[sp.start:sp.end])
	}
	if curCol >= width {
		curCol = width - 1
	}
	return lines, curRow, curCol
}

func moveVertical(in *input, width, delta int) bool {
	spans, row, col := inputLayout(in.text, in.pos, width)
	target := row + delta
	if target < 0 || target >= len(spans) {
		return false
	}
	sp := spans[target]
	w := 0
	for i := sp.start; i < sp.end; i++ {
		rw := runeCells(in.text[i])
		if w+rw > col {
			in.pos = i
			return true
		}
		w += rw
	}
	in.pos = sp.end
	return true
}

func clip(text string, width int) string {
	size := 0
	for i, r := range text {
		size += runeCells(r)
		if size > width {
			return text[:i]
		}
	}
	return text
}

func cells(text string) int {
	n := 0
	for _, r := range text {
		n += runeCells(r)
	}
	return n
}

func runeCells(r rune) int {
	switch {
	case unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r):
		return 0
	case unicode.In(r, unicode.Han, unicode.Hangul, unicode.Hiragana, unicode.Katakana),
		r >= 0xff01 && r <= 0xff60, r >= 0x1f300 && r <= 0x1faff:
		return 2
	default:
		return 1
	}
}

package tui

import (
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
	stylePickerActive = lipgloss.NewStyle().Foreground(colorLime).Bold(true)
)

func (m *model) View() tea.View {
	width := max(1, m.width)
	height := max(1, m.height)

	panel, hints, cursorX, cursorRow := m.renderPanel(width, height)
	if m.scroll > 0 {
		hints = "↑ Scrolled · " + hints
	}

	screen := []string{m.renderHeader(width)}
	if height >= 6 {
		screen = append(screen, styleBorderDim.Render(strings.Repeat("─", width)))
	}

	space := max(0, height-len(screen)-len(panel)-1)
	if len(m.entries) == 0 && space >= 3 {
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

	panelTop := len(screen)
	screen = append(screen, panel...)
	screen = append(screen, styleDim.Render(clip(" "+hints, width)))

	view := tea.NewView(strings.Join(screen[:min(height, len(screen))], "\n"))
	view.AltScreen = true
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
	if m.status.Mode != "" {
		right = modeStyle(m.status.Mode).Render(m.status.Mode) + "  " + right
		badgeWidth += cells(m.status.Mode) + 2
	}

	avail := width - leftWidth - badgeWidth
	if avail < 1 {
		return clip(" "+strings.TrimLeft(m.status.Mode+" "+mark, " "), width)
	}

	meta := ""
	metaWidth := 0
	if m.status.Target != "" && m.status.Repo != "" && avail >= cells(m.status.Target)+cells(m.status.Repo)+7 {
		meta = "   " + stylePrimary.Render(m.status.Target) + styleDim.Render(" · "+m.status.Repo)
		metaWidth = 3 + cells(m.status.Target) + 3 + cells(m.status.Repo)
	} else if m.status.Target != "" && avail >= 6 {
		target := clip(m.status.Target, avail-4)
		meta = "   " + stylePrimary.Render(target)
		metaWidth = 3 + cells(target)
	} else if m.status.Repo != "" && avail >= 6 {
		repo := clip(m.status.Repo, avail-4)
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
	case m.picking:
		return "● Select model", styleBrand.Render("● Select model")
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
		if !framed {
			return []string{styleAmberBold.Render(clip(title+" · "+plain, width))}, hints, 0, -1
		}
		rows := []string{strings.Join(append(pills, state), "   ")}
		if lipgloss.Width(rows[0]) > innerWidth {
			rows = append(pills, state)
		}
		return frameBox(title, rows, width, styleBorderAmber, styleAmberBold), hints, 0, -1

	case m.picking:
		hints := "Type to filter · ↑/↓ Navigate · Enter Select · Esc Cancel"
		matches := m.matches()
		title := fmt.Sprintf("Switch model (%d/%d)", min(m.selection+1, len(matches)), len(matches))
		limit := min(6, max(1, height/3))
		start := 0
		if m.selection >= limit {
			start = m.selection - limit + 1
		}
		filter, _, column := wrapInput(m.filter.text, m.filter.pos, max(1, innerWidth-9))
		rows := []string{styleDim.Render("Filter ") + styleBright.Render(filter[0])}
		if len(matches) == 0 {
			rows = append(rows, styleMuted.Render(clip("No matching models", innerWidth)))
		}
		for i := start; i < min(len(matches), start+limit); i++ {
			item := matches[i]
			active := item == m.status.Target
			prefix := "  "
			itemStyle := stylePrimary
			if i == m.selection {
				prefix = "› "
				itemStyle = stylePickerActive
			}
			tag := ""
			maxItem := max(1, innerWidth-2)
			if active && innerWidth >= cells(item)+10 {
				tag = "active"
				maxItem = max(1, innerWidth-2-len(tag)-2)
			}
			shown := clip(item, maxItem)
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

		in := m.editor()
		shown := in.text
		if m.question() && m.questions[0].prompt.Secret {
			shown = []rune(strings.Repeat("•", len(in.text)))
		}
		bodyWidth := max(1, innerWidth-2)
		wrapped, curRow, curCol := wrapInput(shown, in.pos, bodyWidth)
		start := max(0, curRow-2)
		end := min(len(wrapped), start+3)
		var rows []string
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
		if !framed {
			return rows, hints, min(width-1, 2+curCol), curRow - start
		}
		return frameBox(title, rows, width, borderStyle, promptStyle), hints, min(width-2, 4+curCol), 1 + (curRow - start)
	}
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
	return max(1, height-header-len(panel)-1)
}

func (m *model) clampScroll() {
	limit := max(0, len(m.rows())-m.pageStep())
	if m.scroll > limit {
		m.scroll = limit
	}
	if m.scroll < 0 {
		m.scroll = 0
	}
}

func (m *model) rows() []string {
	width := max(1, m.width)
	bodyWidth := max(1, width-3)
	var rows []string
	for idx, entry := range m.entries {
		if idx > 0 && !(entry.Role == RoleSystem && m.entries[idx-1].Role == RoleSystem) {
			rows = append(rows, "")
		}
		switch entry.Role {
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

func wrapInput(runes []rune, pos, width int) ([]string, int, int) {
	if width <= 0 {
		width = 1
	}
	var lines []string
	var cur strings.Builder
	curWidth := 0
	curRow, curCol := 0, 0
	posSet := false

	for i, r := range runes {
		if i == pos {
			curRow, curCol, posSet = len(lines), curWidth, true
		}
		if r == '\n' {
			lines = append(lines, cur.String())
			cur.Reset()
			curWidth = 0
			continue
		}
		rw := runeCells(r)
		if curWidth > 0 && curWidth+rw > width {
			lines = append(lines, cur.String())
			cur.Reset()
			curWidth = 0
			if i == pos {
				curRow, curCol = len(lines), 0
			}
		}
		cur.WriteRune(r)
		curWidth += rw
	}
	if !posSet {
		curRow, curCol = len(lines), curWidth
	}
	lines = append(lines, cur.String())
	if curCol >= width {
		curCol = width - 1
	}
	return lines, curRow, curCol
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

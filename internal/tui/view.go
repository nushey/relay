package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func (m *model) View() tea.View {
	width := max(1, m.width)
	height := max(1, m.height)
	if m.viewingDiff() {
		m.jobBarRow, m.jobSpans = -1, nil
		return fullScreen(m.diffScreen(width, height), height)
	}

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
		screen = append(screen, renderEmpty(width, space, m.status.Loading)...)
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

	view := fullScreen(screen, height)
	if cursorRow >= 0 && panelTop+cursorRow < height {
		view.Cursor = tea.NewCursor(cursorX, panelTop+cursorRow)
	}
	return view
}

func fullScreen(screen []string, height int) tea.View {
	view := tea.NewView(strings.Join(screen[:min(height, len(screen))], "\n"))
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	view.BackgroundColor = bgCanvas
	view.ForegroundColor = fgCanvas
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
	target := m.status.Target
	if target != "" && m.status.Effort != "" {
		target += " (" + m.status.Effort + ")"
	}
	figures, figuresWidth := "", 0
	if target != "" {
		figures, figuresWidth = m.figures(avail - 4 - cells(target))
	}
	room := avail - figuresWidth
	switch {
	case target != "" && repoLabel != "" && room >= cells(target)+cells(repoLabel)+7:
		meta = "   " + stylePrimary.Render(target) + styleDim.Render(" · "+repoLabel)
		metaWidth = 3 + cells(target) + 3 + cells(repoLabel)
	case target != "" && m.status.Repo != "" && room >= cells(target)+cells(m.status.Repo)+7:
		meta = "   " + stylePrimary.Render(target) + styleDim.Render(" · "+m.status.Repo)
		metaWidth = 3 + cells(target) + 3 + cells(m.status.Repo)
	case target != "" && avail >= 6:
		clipped := clip(target, avail-4)
		meta = "   " + stylePrimary.Render(clipped)
		metaWidth = 3 + cells(clipped)
	case repoLabel != "" && avail >= 6:
		repo := clip(repoLabel, avail-4)
		meta = "   " + styleDim.Render(repo)
		metaWidth = 3 + cells(repo)
	}

	meta += figures
	metaWidth += figuresWidth

	gap := max(1, width-leftWidth-metaWidth-badgeWidth)
	return left + meta + strings.Repeat(" ", gap) + right
}

func (m *model) figures(budget int) (styled string, width int) {
	quota := m.status.Quota
	contextWidth := 0
	if m.status.Context != "" {
		contextWidth = 3 + cells(m.status.Context)
	}
	bothFitShort := contextWidth > 0 && contextWidth+3+cells(m.status.QuotaShort) <= budget
	if 3+cells(quota) > budget || bothFitShort && contextWidth+3+cells(quota) > budget {
		quota = m.status.QuotaShort
	}
	texts := [2]string{m.status.Context, quota}
	high := [2]bool{m.status.ContextHigh, m.status.QuotaLow}
	order := [2]int{0, 1}
	if high[1] && !high[0] {
		order = [2]int{1, 0}
	}
	var shown [2]string
	for _, i := range order {
		if texts[i] == "" || width+3+cells(texts[i]) > budget {
			continue
		}
		style := styleDim
		if high[i] {
			style = styleAmberBold
		}
		width += 3 + cells(texts[i])
		shown[i] = styleDim.Render(" · ") + style.Render(texts[i])
	}
	return shown[0] + shown[1], width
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
	case m.status.Loading != "":
		if len(m.entries) == 0 {
			return "◌ Loading…", styleOrchLabel.Render("◌ Loading…")
		}
		text := "◌ " + m.status.Loading
		return text, styleOrchLabel.Render(text)
	default:
		return "◌ Working…", styleOrchLabel.Render("◌ Working…")
	}
}

func renderEmpty(width, space int, loading string) []string {
	lines := make([]string, space)
	mid := space / 2
	mark := clip("⇄ Relay", max(1, width))
	if space >= 4 && mid > 0 {
		mid--
	}
	lines[mid] = centerStyled(mark, styleBrand.Render(mark), width)
	if mid+1 < space {
		if loading != "" {
			plain := clip("◌ "+loading, max(1, width-2))
			styled := styleMuted.Render(plain)
			if rest, ok := strings.CutPrefix(plain, "◌ "); ok {
				styled = styleOrchLabel.Render("◌ ") + styleMuted.Render(rest)
			}
			lines[mid+1] = centerStyled(plain, styled, width)
		} else {
			clipped := clip("Multi-model chat · F2 model · /help commands", max(1, width-2))
			lines[mid+1] = centerStyled(clipped, styleDim.Render(clipped), width)
		}
	}
	return lines
}

func centerStyled(plain, styled string, width int) string {
	pad := max(0, (width-cells(plain))/2)
	return strings.Repeat(" ", pad) + styled
}

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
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
			hints = jobsHint + hintSeparator + hints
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

	jobBar, jobSpans, jobGap := m.jobBarLayout(width, height, len(panel))
	space := max(0, height-len(screen)-jobGap-len(jobBar)-len(panel)-1)
	if jobIdx >= 0 {
		rows := m.renderJobDetail(m.jobs[jobIdx], width)
		top := max(0, min(m.jobScroll, max(0, len(rows)-space)))
		bottom := min(len(rows), top+space)
		screen = appendPadded(screen, rows[top:bottom], space)
	} else if len(m.entries) == 0 && space >= 3 {
		screen = append(screen, renderEmpty(width, space, m.status.Loading)...)
	} else {
		rows := m.rows()
		bottom := max(0, len(rows)-m.scroll)
		top := max(0, bottom-space)
		screen = appendPadded(screen, rows[top:bottom], space)
	}

	m.jobBarRow, m.jobSpans = -1, nil
	if len(jobBar) > 0 {
		screen = appendPadded(screen, nil, jobGap)
		m.jobBarRow, m.jobSpans = len(screen), jobSpans
		screen = append(screen, jobBar...)
	}

	panelTop := len(screen)
	screen = append(screen, panel...)
	screen = append(screen, m.renderStatus(width, hints))

	view := fullScreen(screen, height)
	if cursorRow >= 0 && panelTop+cursorRow < height {
		view.Cursor = tea.NewCursor(cursorX, panelTop+cursorRow)
	}
	return view
}

func appendPadded(screen, window []string, space int) []string {
	screen = append(screen, window...)
	for i := len(window); i < space; i++ {
		screen = append(screen, "")
	}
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

func (m *model) renderHeader(width int) string {
	mark := "⇄ Relay"
	if width < 56 {
		mark = "⇄ R"
	}
	left := "  " + styleBrand.Render(mark)
	leftWidth := 2 + cells(mark)

	badgeText, badgeStyled := m.statusBadge()
	spare := width - leftWidth - 1 - cells(badgeText)
	if spare < 0 {
		margin := max(0, min(2, width-cells(badgeText)))
		if cells(badgeText) > width-margin {
			badgeStyled = styleMuted.Render(clip(badgeText, width-margin))
		}
		return strings.Repeat(" ", margin) + badgeStyled
	}
	pad := min(2, spare)
	avail := width - leftWidth - cells(badgeText) - pad

	meta := ""
	metaWidth := 0
	if target := m.status.Target; target != "" && avail >= 6 {
		effort := ""
		if m.status.Effort != "" {
			effort = " · " + m.status.Effort
		}
		if cells(target)+cells(effort) > avail-4 {
			target, effort = clip(target, avail-4), ""
		}
		meta = "   " + stylePrimary.Render(target) + styleDim.Render(effort)
		metaWidth = 3 + cells(target) + cells(effort)
	}

	gap := width - leftWidth - metaWidth - cells(badgeText) - pad
	return left + meta + strings.Repeat(" ", gap) + badgeStyled + strings.Repeat(" ", pad)
}

const hintSeparator = " · "

const jobsHint = "F3 Jobs"

func (m *model) renderStatus(width int, hints string) string {
	var notices, regular []string
	jobs := false
	for hint := range strings.SplitSeq(hints, hintSeparator) {
		switch hint {
		case "":
		case jobsHint:
			jobs = true
		case "Press Ctrl+C again to quit", "↑ Scrolled", "Esc Cancel turn":
			notices = append(notices, hint)
		default:
			regular = append(regular, hint)
		}
	}

	mode, modeStyled := m.modeLabel(width)
	margin := max(0, min(2, width-cells(mode)))
	left := strings.Repeat(" ", margin) + modeStyled
	leftWidth := margin + cells(mode)

	if jobs && len(notices) == 0 && leftWidth+2+cells(jobsHint) <= width {
		notices, jobs = []string{jobsHint}, false
	}

	notice := strings.Join(notices, hintSeparator)
	reserved := 0
	if notice != "" {
		notice = clip(notice, max(0, width-leftWidth-2))
		if notice != "" {
			reserved = 2 + cells(notice)
		}
	}

	add := func(plain, styled string) {
		if mode != "" || leftWidth > margin {
			left += styleDim.Render(hintSeparator)
			leftWidth += cells(hintSeparator)
		}
		left += styled
		leftWidth += cells(plain)
	}

	figures, figuresWidth := m.figures(width - leftWidth - reserved)
	wanted := 0
	for _, text := range []string{m.status.Context, m.status.Quota} {
		if text != "" {
			wanted++
		}
	}
	complete := strings.Count(ansi.Strip(figures), hintSeparator) == wanted
	unclipped := notice == strings.Join(notices, hintSeparator)
	if next := notice + hintSeparator + jobsHint; jobs && unclipped && notice != "" && leftWidth+figuresWidth+2+cells(next) <= width {
		notices, notice, reserved = append(notices, jobsHint), next, 2+cells(next)
	}

	full := m.status.Repo
	if full != "" && m.status.Branch != "" {
		full += " (" + m.status.Branch + ")"
	} else if m.status.Branch != "" {
		full = m.status.Branch
	}
	if complete && full != "" {
		room := width - leftWidth - reserved - figuresWidth - cells(hintSeparator)
		switch {
		case cells(full) <= room:
			add(full, styleDim.Render(full))
		case m.status.Repo != "" && cells(m.status.Repo) <= room:
			add(m.status.Repo, styleDim.Render(m.status.Repo))
			complete = false
		default:
			complete = false
		}
	}
	if figures != "" {
		if leftWidth == margin {
			figures = strings.TrimPrefix(figures, styleDim.Render(hintSeparator))
			figuresWidth -= cells(hintSeparator)
		}
		left += figures
		leftWidth += figuresWidth
	}

	right := notice
	if complete && unclipped {
		for _, hint := range regular {
			next := hint
			if right != "" {
				next = right + hintSeparator + hint
			}
			if leftWidth+cells(next)+4 > width {
				break
			}
			right = next
		}
	}
	if right == "" {
		return left
	}
	pad := max(0, min(2, width-leftWidth-2-cells(right)))
	gap := width - leftWidth - cells(right) - pad
	return left + strings.Repeat(" ", gap) + styleDim.Render(right) + strings.Repeat(" ", pad)
}

func (m *model) modeLabel(width int) (plain, styled string) {
	mode, pending := m.status.Mode, m.status.PendingMode
	if mode == "" {
		return "", ""
	}
	if pending == "" || pending == mode {
		plain = clip(mode, width)
		return plain, modeStyle(mode).Render(plain)
	}
	arrow := " → "
	if cells(mode+arrow+pending) > width {
		arrow = "→"
	}
	plain = mode + arrow + pending
	if cells(plain) > width {
		plain = clip(plain, width)
		return plain, styleAmberBold.Render(plain)
	}
	return plain, modeStyle(mode).Render(mode) + styleDim.Render(arrow) + styleAmberBold.Render(pending)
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
	case m.selecting():
		return "● select", styleMuted.Render("● select")
	case m.picker == pickerModel:
		return "● select model", styleMuted.Render("● select model")
	case m.picker == pickerDefault:
		return "● default model", styleMuted.Render("● default model")
	case m.picker == pickerSkill:
		return "● select skill", styleMuted.Render("● select skill")
	case m.question():
		return "▲ Answer pending", styleAmberBold.Render("▲ Answer pending")
	case m.chat() && m.status.State != "":
		text := "● " + m.status.State
		return text, styleAmberBold.Render(text)
	case m.chat():
		return "● ready", styleMuted.Render("● ready")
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

package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) View() tea.View {
	width := max(1, m.width)
	height := max(1, m.height)
	if m.viewingDiff() {
		m.sidebar.hits = sidebarHits{}
		m.jobBarRow, m.jobSpans = -1, nil
		return fullScreen(m.diffScreen(width, height), height)
	}

	main := m.mainWidth()
	panel, hints, cursorX, cursorRow := m.renderPanel(main, height)
	jobIdx := m.selectedJobIdx()
	if m.sidebarFocused() {
		hints = "F2 Model · F4 Sidebar · Ctrl+C Quit"
	} else if jobIdx >= 0 {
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
		hints = quitHint
	}

	screen := []string{m.renderHeader(width)}
	if height >= 6 {
		screen = append(screen, styleBorderDim.Render(strings.Repeat("─", width)))
	}
	bodyTop := len(screen)

	jobBar, jobSpans, jobGap := m.jobBarLayout(main, height, len(panel))
	space := max(0, height-len(screen)-jobGap-len(jobBar)-len(panel)-1)
	if jobIdx >= 0 {
		rows := m.renderJobDetail(m.jobs[jobIdx], main)
		top := max(0, min(m.jobScroll, max(0, len(rows)-space)))
		bottom := min(len(rows), top+space)
		screen = appendPadded(screen, rows[top:bottom], space)
	} else if len(m.entries) == 0 && space >= 3 {
		screen = append(screen, renderEmpty(main, space, m.status.Loading)...)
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
	bodyEnd := max(0, height-1)
	if clipped := len(screen) + len(panel) - bodyEnd; clipped > 0 {
		clipped = min(clipped, len(panel))
		panel = panel[clipped:]
		cursorRow -= clipped
	}
	screen = append(screen, panel...)
	screen = screen[:min(len(screen), bodyEnd)]
	var shown shownWarnings
	if side := m.sidebarWidth(width, height); side > 0 {
		lines, visible, hits := m.renderSidebar(side, len(screen)-bodyTop)
		shown = visible
		hits.top = bodyTop
		m.sidebar.hits = hits
		for i, sideLine := range lines {
			row := bodyTop + i
			left := ansi.Truncate(screen[row], main, "")
			screen[row] = left + strings.Repeat(" ", main-cells(left)+sidebarGap) + sideLine
		}
	} else {
		m.sidebar.hits = sidebarHits{}
	}
	screen = append(screen, m.renderFooter(width, hints, shown))

	view := fullScreen(screen, height)
	if cursorRow >= 0 && panelTop+cursorRow < height && !m.sidebarFocused() {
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
	badgeText, badgeStyled := m.statusBadge()
	mark := "⇄ Relay"
	leftWidth := 2 + cells(mark)
	spare := width - leftWidth - 1 - cells(badgeText)
	targetRoom := spare + 1 - min(2, spare) - 4
	if spare < 0 || m.status.Target != "" && targetRoom < min(12, cells(m.status.Target)) {
		mark = "⇄ R"
		leftWidth = 2 + cells(mark)
		spare = width - leftWidth - 1 - cells(badgeText)
	}
	left := "  " + styleBrand.Render(mark)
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

const quitHint = "Press Ctrl+C again to quit"

func (m *model) renderFooter(width int, hints string, visible shownWarnings) string {
	var notices, regular []string
	jobs, quit := false, false
	for hint := range strings.SplitSeq(hints, hintSeparator) {
		switch hint {
		case "":
		case jobsHint:
			jobs = true
		case quitHint:
			quit = true
		case "↑ Scrolled", "Esc Cancel turn":
			notices = append(notices, hint)
		default:
			regular = append(regular, hint)
		}
	}
	if jobs {
		notices = append(notices, jobsHint)
	}
	if quit {
		notices, regular = []string{quitHint}, nil
	}

	mode, modeStyled := m.footerMode(width, max(1, m.height))
	margin := max(0, min(2, width-cells(mode)))
	left := strings.Repeat(" ", margin) + modeStyled
	leftWidth := margin + cells(mode)
	occupied := mode != ""
	room := func() int {
		if occupied {
			return width - leftWidth - 2
		}
		return width - leftWidth
	}

	right, complete := "", true
	for _, notice := range notices {
		next := joinHint(right, notice)
		if cells(next) > room() {
			if right == "" {
				right = clip(notice, max(0, room()))
			}
			complete = false
			break
		}
		right = next
	}

	if !quit {
		reserved := 0
		if right != "" {
			reserved = 2 + cells(right)
		}
		shown := 0
		for _, warning := range m.limitWarnings(visible) {
			separator := ""
			if occupied {
				separator = hintSeparator
			}
			text := warning.full
			compact := leftWidth+cells(separator+text)+reserved > width
			if compact {
				text = warning.compact
				if shown == 0 && occupied && leftWidth+cells(separator+text) > width {
					if avail := width - cells(" "+text); avail > 0 {
						if short, shortStyled := m.modeLabel(avail); short != "" && strings.Contains(short, m.targetMode()) && cells(short+" "+text) <= width {
							pad := min(2, width-cells(short+" "+text))
							left, leftWidth, separator = strings.Repeat(" ", pad)+shortStyled, pad+cells(short), " "
						}
					}
				}
			}
			if leftWidth+cells(separator+text)+reserved > width {
				if shown > 0 || leftWidth+cells(separator+text) > width {
					complete = false
					break
				}
				right, reserved, complete = "", 0, false
			}
			left += styleDim.Render(separator) + styleAmberBold.Render(text)
			leftWidth += cells(separator + text)
			occupied = true
			shown++
		}
		if complete {
			if label := m.footerWorkspace(width-leftWidth-reserved, occupied); label != "" {
				separator := ""
				if occupied {
					separator = hintSeparator
				}
				left += styleDim.Render(separator + label)
				leftWidth += cells(separator + label)
				occupied = true
			}
		}
	}

	if complete {
		for _, hint := range regular {
			next := joinHint(right, hint)
			if cells(next) > room()-2 {
				break
			}
			right = next
		}
	}
	if right == "" {
		return left
	}
	pad := max(0, min(2, room()-cells(right)))
	gap := width - leftWidth - cells(right) - pad
	return left + strings.Repeat(" ", gap) + styleDim.Render(right) + strings.Repeat(" ", pad)
}

func joinHint(hints, hint string) string {
	if hints == "" {
		return hint
	}
	return hints + hintSeparator + hint
}

func (m *model) footerWorkspace(avail int, occupied bool) string {
	if occupied {
		avail -= cells(hintSeparator)
	}
	full := m.status.Repo
	if full != "" && m.status.Branch != "" {
		full += " (" + m.status.Branch + ")"
	} else if m.status.Branch != "" {
		full = m.status.Branch
	}
	switch {
	case full != "" && cells(full) <= avail:
		return full
	case m.status.Repo != "" && cells(m.status.Repo) <= avail:
		return m.status.Repo
	}
	return ""
}

func (m *model) footerMode(width, height int) (plain, styled string) {
	if !m.riskyMode() {
		return "", ""
	}
	if m.picker == pickerNone && m.composing() {
		_, framed := panelFrame(width, height)
		label, _ := m.promptLabel(width, framed)
		if framed || strings.Contains(label, m.targetMode()) {
			return "", ""
		}
	}
	return m.modeLabel(width)
}

type limitWarning struct {
	full, compact string
}

type windowKey struct {
	group, window int
}

type shownWarnings struct {
	context bool
	windows map[windowKey]bool
}

func (m *model) limitWarnings(shown shownWarnings) []limitWarning {
	var warnings []limitWarning
	if m.status.Context.High && !shown.context {
		used := tokens(m.status.Context.Used)
		warnings = append(warnings, limitWarning{"Context " + used, used})
	}
	type lowWindow struct {
		name string
		QuotaWindow
	}
	var low []lowWindow
	for g, group := range m.status.Quota {
		for w, window := range group.Windows {
			if window.Low && !shown.windows[windowKey{g, w}] {
				low = append(low, lowWindow{group.Name, window})
			}
		}
	}
	slices.SortStableFunc(low, func(a, b lowWindow) int { return cmp.Compare(a.LeftPercent, b.LeftPercent) })
	for _, window := range low {
		full := fmt.Sprintf("%s %s %d%% left", window.name, window.Label, window.LeftPercent)
		warnings = append(warnings, limitWarning{strings.TrimSpace(full), fmt.Sprintf("%d%%", window.LeftPercent)})
	}
	return warnings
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
	from := mode
	if cells(from+arrow+pending) > width {
		from = ""
	}
	plain = from + arrow + pending
	if cells(plain) > width {
		plain = clip(plain, width)
		return plain, styleAmberBold.Render(plain)
	}
	styled = styleDim.Render(arrow) + styleAmberBold.Render(pending)
	if from != "" {
		styled = modeStyle(from).Render(from) + styled
	}
	return plain, styled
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

package tui

import (
	"fmt"
	"image/color"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	sidebarMinWidth  = 120
	sidebarMinHeight = 10
	sidebarGap       = 2
	sidebarHideLabel = "F4 Hide ›"
)

type sidebarRow struct {
	text string
	node sidebarNode
}

func sidebarEligible(width, height int) bool {
	return width >= sidebarMinWidth && height >= sidebarMinHeight
}

func (m *model) sidebarWidth(width, height int) int {
	if m.sidebarHidden || !sidebarEligible(width, height) {
		return 0
	}
	return min(46, max(38, width*28/100))
}

func (m *model) mainWidth() int {
	width := max(1, m.width)
	if side := m.sidebarWidth(width, m.height); side > 0 {
		return width - side - sidebarGap
	}
	return width
}

func (m *model) sidebarRows(inner int) ([]sidebarRow, int, map[windowKey]int) {
	rule := sidebarRow{text: sidebarStyle(styleBorderDim, false).Render(strings.Repeat("─", inner))}
	rows := m.workspaceSection(inner)
	rows = append(rows, rule)
	contextRow := len(rows)
	rows = append(rows, m.contextSection(inner)...)
	quota, windows := m.quotaSection(inner)
	if len(quota) > 0 {
		rows = append(rows, sidebarRow{})
		for key, row := range windows {
			windows[key] = len(rows) + row
		}
		rows = append(rows, quota...)
	}
	changes, routes := m.changesSection(inner), m.routesSection(inner)
	if len(changes)+len(routes) > 0 {
		rows = append(rows, rule)
		rows = append(rows, changes...)
		rows = append(rows, routes...)
	}

	return rows, contextRow, windows
}

func (m *model) renderSidebar(width, height int) ([]string, shownWarnings, sidebarHits) {
	inner := width - 4
	rows, contextRow, windows := m.sidebarRows(inner)
	capacity := sidebarCapacity(height)
	top := sidebarOffset(m.sidebar.scroll, len(rows), capacity)
	end := min(len(rows), top+capacity)
	shown := shownWarnings{
		context: contextRow >= top && contextRow < end,
		windows: make(map[windowKey]bool),
	}
	for key, row := range windows {
		shown.windows[key] = row >= top && row < end
	}

	border := styleBorderDim
	if m.sidebarFocused() {
		border = styleDiffHunk
	}
	edge := strings.Repeat("─", width-2)
	lines := make([]string, 0, height)
	lines = append(lines, border.Render("┌"+edge+"┐"))
	hits := sidebarHits{rows: make(map[int]sidebarNode)}
	for _, row := range rows[top:end] {
		if row.node.kind != sidebarNoNode {
			hits.rows[len(lines)] = row.node
		}
		lines = append(lines, m.sidebarLine(row, inner, border))
	}
	for len(lines) < height-2 {
		lines = append(lines, m.sidebarLine(sidebarRow{}, inner, border))
	}

	hint := "F6 Focus"
	if m.sidebarFocused() {
		hint = "↑↓ Select  Enter Toggle  Esc Back"
		if len(rows) > capacity && cells(hint)+2 > inner {
			hint = "↑↓ Select  Enter Toggle"
		}
	}
	muted := sidebarStyle(styleDim, false)
	if len(rows) > capacity {
		cue := "↕"
		if top == 0 {
			cue = "↓"
		} else if end == len(rows) {
			cue = "↑"
		}
		hint = sidebarSpread(muted.Render(ansi.Truncate(hint, inner-2, "…")), muted.Render(cue), inner, false)
	} else {
		hint = muted.Render(ansi.Truncate(hint, inner, "…"))
	}
	lines = append(lines, m.sidebarLine(sidebarRow{text: hint}, inner, border), border.Render("└"+edge+"┘"))
	return lines, shown, hits
}

func (m *model) sidebarLine(row sidebarRow, width int, border lipgloss.Style) string {
	selected := m.sidebarSelected(row.node)
	pad := sidebarStyle(sidebarSurface, selected)
	marker := pad.Render(" ")
	if selected {
		marker = sidebarStyle(styleDiffHunk, true).Render("▎")
	}
	return border.Render("│") + marker + row.text + pad.Render(strings.Repeat(" ", width+1-cells(row.text))) + border.Render("│")
}

func sidebarSpread(left, right string, width int, selected bool) string {
	return left + sidebarStyle(sidebarSurface, selected).Render(strings.Repeat(" ", max(1, width-cells(left)-cells(right)))) + right
}

func (m *model) workspaceSection(width int) []sidebarRow {
	label := sidebarStyle(styleMuted, false)
	rows := []sidebarRow{{text: sidebarSpread(label.Render("Workspace"), label.Render(sidebarHideLabel), width, false), node: sidebarNode{kind: sidebarHideNode}}}
	if m.status.Repo != "" {
		rows = append(rows, sidebarRow{text: sidebarStyle(styleBrightBold, false).Render(ansi.Truncate(m.status.Repo, width, "…"))})
	}
	if m.status.Branch != "" {
		rows = append(rows, sidebarRow{text: label.Render(ansi.Truncate("⎇ "+m.status.Branch, width, "…"))})
	}
	return rows
}

func (m *model) contextSection(width int) []sidebarRow {
	usage := m.status.Context
	value, style := "—", styleMuted
	if usage.Used > 0 {
		value, style = tokens(usage.Used)+" tokens", stylePrimary
		if usage.Window > 0 {
			value = tokens(usage.Used) + " / " + tokens(usage.Window)
		}
	}
	tone := colorDiffHunk
	if usage.High {
		tone, style = colorAmber, styleAmberBold
	}
	rows := []sidebarRow{{text: sidebarSpread(sidebarStyle(styleMuted, false).Render("Context"), sidebarStyle(style, false).Render(value), width, false)}}
	if usage.Used > 0 && usage.Window > 0 {
		pct := int(min(100, float64(usage.Used)*100/float64(usage.Window)))
		rows = append(rows, sidebarRow{text: sidebarBar(width-7, pct, tone) + sidebarStyle(style, false).Render(fmt.Sprintf(" %3d%%", pct))})
	}
	return rows
}

func sidebarBar(width, percent int, tone color.Color) string {
	filled := (width*min(100, max(0, percent)) + 50) / 100
	muted := sidebarStyle(styleDim, false)
	return muted.Render("[") +
		sidebarSurface.Foreground(tone).Render(strings.Repeat("■", filled)) +
		muted.Render(strings.Repeat("·", width-filled)+"]")
}

func tokens(count int) string {
	switch {
	case count < 1000:
		return strconv.Itoa(count)
	case count >= 100_000:
		return strconv.Itoa((count+500)/1000) + "k"
	}
	return strings.TrimSuffix(strconv.FormatFloat(float64(count)/1000, 'f', 1, 64), ".0") + "k"
}

func quotaLabel(label string) string {
	switch label {
	case "5-hour":
		return "5h"
	case "Weekly":
		return "Week"
	}
	return ansi.Truncate(label, 6, "…")
}

func quotaReset(window QuotaWindow) string {
	if window.ResetsShort != "" {
		return window.ResetsShort
	}
	return window.Resets
}

func (m *model) quotaSection(width int) ([]sidebarRow, map[windowKey]int) {
	labelWidth, resetWidth, percentWidth := 0, 0, 0
	for _, group := range m.status.Quota {
		for _, window := range group.Windows {
			labelWidth = max(labelWidth, cells(quotaLabel(window.Label)))
			resetWidth = max(resetWidth, cells(quotaReset(window)))
			percentWidth = max(percentWidth, cells(fmt.Sprintf("%d%%", window.LeftPercent)))
		}
	}
	if percentWidth == 0 {
		return nil, nil
	}
	resetWidth = min(resetWidth, max(0, width-labelWidth-percentWidth-11))
	barWidth := width - labelWidth - percentWidth - 4
	if resetWidth > 0 {
		barWidth -= resetWidth + 1
	}

	muted, primary := sidebarStyle(styleMuted, false), sidebarStyle(stylePrimary, false)
	rows := []sidebarRow{{text: sidebarSpread(muted.Render("Quota"), muted.Render("remaining"), width, false)}}
	windows := make(map[windowKey]int)
	for g, group := range m.status.Quota {
		if len(group.Windows) == 0 {
			continue
		}
		if group.Name != "" {
			rows = append(rows, sidebarRow{text: muted.Render(ansi.Truncate(group.Name, width, "…"))})
		}
		for w, window := range group.Windows {
			tone := colorDiffAdd
			switch {
			case window.LeftPercent <= 10:
				tone = colorCoral
			case window.LeftPercent <= 50:
				tone = colorAmber
			}
			label := quotaLabel(window.Label)
			line := primary.Render(label+strings.Repeat(" ", labelWidth-cells(label)+1)) +
				sidebarBar(barWidth, window.LeftPercent, tone) +
				primary.Render(fmt.Sprintf(" %*d%%", percentWidth-1, window.LeftPercent))
			if resetWidth > 0 {
				reset := ansi.Truncate(quotaReset(window), resetWidth, "…")
				line += muted.Render(strings.Repeat(" ", resetWidth-cells(reset)+1) + reset)
			}
			windows[windowKey{g, w}] = len(rows)
			rows = append(rows, sidebarRow{text: line})
		}
	}
	return rows, windows
}

func sidebarDisclosure(label string, expanded, selected bool) string {
	chevron := "▸ "
	if expanded {
		chevron = "▾ "
	}
	if selected {
		return sidebarStyle(styleDiffHunk, true).Render(chevron) + sidebarStyle(styleBrightBold, true).Render(label)
	}
	return sidebarStyle(styleMuted, false).Render(chevron + label)
}

func (m *model) changesSection(width int) []sidebarRow {
	changes := m.status.Changes
	if changes.Files == 0 {
		return nil
	}
	node := sidebarNode{kind: sidebarChangesNode}
	selected := m.sidebarSelected(node)
	expanded := m.sidebar.changesExpanded
	noun := "files"
	if changes.Files == 1 {
		noun = "file"
	}
	title := sidebarDisclosure("Changes", expanded, selected)
	summary := fmt.Sprintf("%d %s  ", changes.Files, noun)
	totals := sidebarStyle(styleDim, selected).Render("—")
	if !changes.Partial || changes.Added != 0 || changes.Removed != 0 {
		totals = lineStats(changes.Added, changes.Removed, selected)
	}
	summary = sidebarStyle(stylePrimary, selected).Render(summary) + totals
	line := sidebarSpread(title, summary, width, selected)
	if cells(line) > width {
		line = title + sidebarStyle(stylePrimary, selected).Render(ansi.Truncate(" "+ansi.Strip(summary), width-cells(title), "…"))
	}
	rows := []sidebarRow{{text: line, node: node}}
	if expanded {
		for _, entry := range changes.Entries {
			rows = append(rows, sidebarRow{text: changeRow(entry, width)})
		}
		if hidden := changes.Files - len(changes.Entries); hidden > 0 {
			rows = append(rows, sidebarRow{text: sidebarStyle(styleMuted, false).Render(fmt.Sprintf("+%d more", hidden))})
		}
	}
	return rows
}

func lineStats(added, removed int, selected bool) string {
	return sidebarStyle(styleDiffAdd, selected).Render(fmt.Sprintf("+%d ", added)) + sidebarStyle(styleDiffDel, selected).Render(fmt.Sprintf("-%d", removed))
}

func changeRow(entry ChangeItem, width int) string {
	muted := sidebarStyle(styleMuted, false)
	var stats string
	switch {
	case entry.Binary:
		stats = muted.Render("bin")
	case entry.Unmeasured:
		stats = sidebarStyle(styleDim, false).Render("—")
	default:
		stats = lineStats(entry.Added, entry.Removed, false)
	}
	if cells(stats) >= width-2 {
		return sidebarStyle(stylePrimary, false).Render(ansi.Truncate(entry.Status+" "+entry.Path+" "+ansi.Strip(stats), width, "…"))
	}
	status := ansi.Truncate(entry.Status, width-cells(stats)-3, "…")
	path := shortenPath(entry.Path, width-cells(status)-cells(stats)-2)
	return sidebarSpread(muted.Render(status+" ")+sidebarStyle(stylePrimary, false).Render(path), stats, width, false)
}

func shortenPath(path string, width int) string {
	if cells(path) <= width {
		return path
	}
	parts := strings.Split(path, "/")
	for i := 1; i < len(parts); i++ {
		if short := "…/" + strings.Join(parts[i:], "/"); cells(short) <= width {
			return short
		}
	}
	name := parts[len(parts)-1]
	for remaining := cells(name); len(name) > 0 && remaining > width-1; {
		cluster, size := ansi.FirstGraphemeCluster(name, ansi.GraphemeWidth)
		name = name[len(cluster):]
		remaining -= size
	}
	return "…" + name
}

func (m *model) routesSection(width int) []sidebarRow {
	routes := m.status.Routes
	if len(routes) == 0 {
		return nil
	}
	expanded := !m.sidebar.routesCollapsed
	node := sidebarNode{kind: sidebarRoutesNode}
	selected := m.sidebarSelected(node)
	label := sidebarStyle(styleMuted, selected)
	rows := []sidebarRow{{text: sidebarSpread(sidebarDisclosure("Model routes", expanded, selected), label.Render(strconv.Itoa(len(routes))), width, selected), node: node}}
	if !expanded {
		return rows
	}
	for i, route := range routes {
		node := sidebarNode{kind: sidebarRouteNode, route: i}
		selected := m.sidebarSelected(node)
		role := routeRoleLabel(route.Role)
		name := route.DisplayName
		if name == "" {
			name = compactRouteTarget(route.Target)
		}
		role = ansi.Truncate(role, width/2-2, "…")
		name = ansi.Truncate(name, width-cells(role)-3, "…")
		label := sidebarStyle(styleMuted, selected)
		prefix := "  "
		if route.Active {
			label = sidebarStyle(styleDiffHunk, selected)
			prefix = "● "
		}
		line := sidebarSpread(label.Render(prefix+role), sidebarStyle(stylePrimary, selected).Render(name), width, selected)
		rows = append(rows, sidebarRow{text: line, node: node})
		if selected {
			detail := route.Target
			if route.Effort != "" {
				detail += " · " + route.Effort
			}
			for part := range strings.SplitSeq(ansi.Hardwrap(detail, width-2, true), "\n") {
				rows = append(rows, sidebarRow{text: sidebarStyle(styleMuted, false).Render("  " + part)})
			}
		}
	}
	return rows
}

func routeRoleLabel(role string) string {
	switch role {
	case "implementation":
		return "Implementation"
	case "code-review":
		return "Code review"
	case "acceptance-review":
		return "Acceptance"
	case "research":
		return "Research"
	}
	return sidebarTitle(role)
}

var modelDateSuffix = regexp.MustCompile(`-[0-9]{8}$`)

func compactRouteTarget(target string) string {
	if _, model, ok := strings.Cut(target, "/"); ok {
		target = model
	}
	return sidebarTitle(modelDateSuffix.ReplaceAllString(target, ""))
}

func sidebarTitle(text string) string {
	words := strings.FieldsFunc(text, func(r rune) bool { return r == '-' || r == '_' || unicode.IsSpace(r) })
	for i, word := range words {
		letters := []rune(strings.ToLower(word))
		letters[0] = unicode.ToTitle(letters[0])
		words[i] = string(letters)
	}
	return strings.Join(words, " ")
}

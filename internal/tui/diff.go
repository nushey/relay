package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	diffContext = 3
	diffPanStep = 4
)

const (
	tabSplit = iota
	tabNew
	tabOld
	tabCount
)

var tabNames = [tabCount]string{"Side by side", "New file", "Old file"}

type openDiffMsg struct {
	viewer DiffViewer
	closed chan struct{}
}

type closeDiffMsg struct{ closed chan struct{} }

type diffView struct {
	viewer    DiffViewer
	closed    chan struct{}
	root      *diffNode
	collapsed map[string]bool
	cursor    int
	treeTop   int
	file      *diffFile
}

type diffNode struct {
	name     string
	path     string
	depth    int
	parent   *diffNode
	entry    *DiffFileEntry
	children []*diffNode
}

type diffFile struct {
	content  DiffFileContent
	message  string
	full     bool
	tab      int
	top      [tabCount]int
	horiz    int
	oldWidth int
	newWidth int
	aligned  []diffRow
	compact  []diffRow
	newSide  []diffRow
	oldSide  []diffRow
}

type diffRow struct {
	old     int
	new     int
	hidden  int
	changed bool
}

func newDiffView(msg openDiffMsg) *diffView {
	return &diffView{viewer: msg.viewer, closed: msg.closed, root: diffTree(msg.viewer.Files), collapsed: map[string]bool{}}
}

func diffTree(files []DiffFileEntry) *diffNode {
	root := &diffNode{depth: -1}
	dirs := map[string]*diffNode{"": root}
	for _, entry := range files {
		parts := strings.Split(entry.Path, "/")
		parent := root
		for i, part := range parts[:len(parts)-1] {
			path := strings.Join(parts[:i+1], "/")
			dir := dirs[path]
			if dir == nil {
				dir = &diffNode{name: part, path: path, depth: i, parent: parent}
				dirs[path] = dir
				parent.children = append(parent.children, dir)
			}
			parent = dir
		}
		parent.children = append(parent.children, &diffNode{name: parts[len(parts)-1], path: entry.Path, depth: len(parts) - 1, parent: parent, entry: &entry})
	}
	for _, dir := range dirs {
		slices.SortFunc(dir.children, func(a, b *diffNode) int {
			if (a.entry == nil) != (b.entry == nil) {
				if a.entry == nil {
					return -1
				}
				return 1
			}
			return cmp.Compare(a.name, b.name)
		})
	}
	return root
}

func (d *diffView) visible() []*diffNode {
	var out []*diffNode
	var walk func(*diffNode)
	walk = func(node *diffNode) {
		for _, child := range node.children {
			out = append(out, child)
			if child.entry == nil && !d.collapsed[child.path] {
				walk(child)
			}
		}
	}
	walk(d.root)
	return out
}

func loadDiffFile(load func(DiffFileEntry) (DiffFileContent, error), entry DiffFileEntry) *diffFile {
	content, err := load(entry)
	f := &diffFile{content: content}
	switch {
	case err != nil:
		f.content = DiffFileContent{Path: entry.Path}
		f.message = "Unable to load file: " + err.Error()
	case content.Note != "":
		f.message = content.Note
	case content.Binary:
		f.message = "Binary file: no text comparison available."
	default:
		f.aligned = alignDiff(len(content.OldLines), len(content.NewLines), content.Hunks)
		f.compact = compactDiff(f.aligned)
		f.oldWidth, f.newWidth = widestLine(content.OldLines), widestLine(content.NewLines)
		for _, row := range f.aligned {
			if row.old != 0 {
				f.oldSide = append(f.oldSide, row)
			}
			if row.new != 0 {
				f.newSide = append(f.newSide, row)
			}
		}
	}
	return f
}

func widestLine(lines []string) int {
	widest := 0
	for _, line := range lines {
		widest = max(widest, ansi.StringWidth(oneLine(line)))
	}
	return widest
}

func alignDiff(oldCount, newCount int, hunks []DiffHunk) []diffRow {
	var rows []diffRow
	oldAt, newAt := 0, 0
	pair := func(oldEnd, newEnd int, changed bool) {
		for oldAt < oldEnd || newAt < newEnd {
			row := diffRow{changed: changed}
			if oldAt < oldEnd {
				oldAt++
				row.old = oldAt
			}
			if newAt < newEnd {
				newAt++
				row.new = newAt
			}
			row.changed = changed || row.old == 0 || row.new == 0
			rows = append(rows, row)
		}
	}
	rangeOf := func(start, count, total int) (int, int) {
		start = max(0, min(start-1, total))
		return start, max(start, min(start+count, total))
	}
	for _, h := range hunks {
		oldStart, oldEnd := rangeOf(h.OldStart, h.OldCount, oldCount)
		newStart, newEnd := rangeOf(h.NewStart, h.NewCount, newCount)
		pair(oldStart, newStart, false)
		pair(oldEnd, newEnd, true)
	}
	pair(oldCount, newCount, false)
	return rows
}

func compactDiff(rows []diffRow) []diffRow {
	keep := make([]bool, len(rows))
	for i, row := range rows {
		if row.changed {
			for j := max(0, i-diffContext); j < min(len(rows), i+diffContext+1); j++ {
				keep[j] = true
			}
		}
	}
	var out []diffRow
	hidden := 0
	for i, row := range rows {
		if !keep[i] {
			hidden++
			continue
		}
		if hidden > 0 {
			out = append(out, diffRow{hidden: hidden})
			hidden = 0
		}
		out = append(out, row)
	}
	if hidden > 0 {
		out = append(out, diffRow{hidden: hidden})
	}
	return out
}

func (f *diffFile) rows() []diffRow {
	switch {
	case f.tab == tabNew:
		return f.newSide
	case f.tab == tabOld:
		return f.oldSide
	case f.full:
		return f.aligned
	}
	return f.compact
}

func (f *diffFile) scroll(delta, height int) {
	f.top[f.tab] = max(0, min(f.top[f.tab]+delta, len(f.rows())-height))
}

func (f *diffFile) toggleFull(height int) {
	from, top := f.rows(), f.top[tabSplit]
	focus := 0
	if top > 0 {
		focus = min(len(from)-1, top+top*(height-1)/max(1, len(from)-height))
	}
	anchor, bestOutside, bestDistance := -1, 0, 0
	for i, row := range from {
		if !row.changed {
			continue
		}
		outside := max(0, top-i, i-(top+height-1))
		distance := max(i-focus, focus-i)
		closer := distance < bestDistance || distance == bestDistance && top > 0
		if anchor < 0 || outside < bestOutside || outside == bestOutside && closer {
			anchor, bestOutside, bestDistance = i, outside, distance
		}
	}
	f.full = !f.full
	f.top[tabSplit] = 0
	if anchor >= 0 {
		offset := max(0, min(anchor-top, height-1))
		f.scroll(slices.Index(f.rows(), from[anchor])-offset, height)
	}
}

func (f *diffFile) digits() int {
	return len(strconv.Itoa(max(len(f.content.OldLines), len(f.content.NewLines))))
}

func splitColumns(width int) (int, int) {
	left := max(0, (width-1)/2)
	return left, max(0, width-left-1)
}

func (f *diffFile) maxHoriz(width int) int {
	gutter := f.digits() + 3
	overflow := func(widest, cell int) int {
		if cell <= gutter {
			return 0
		}
		return max(0, widest-(cell-gutter))
	}
	switch f.tab {
	case tabNew:
		return overflow(f.newWidth, width)
	case tabOld:
		return overflow(f.oldWidth, width)
	}
	left, right := splitColumns(width)
	return max(overflow(f.oldWidth, left), overflow(f.newWidth, right))
}

func (f *diffFile) pan(delta, width int) {
	f.horiz = max(0, min(f.horiz+delta, f.maxHoriz(width)))
}

func (m *model) viewingDiff() bool {
	return m.diff != nil && (len(m.questions) == 0 || m.chat())
}

func (m *model) diffBodyHeight() int { return max(1, m.height-2) }

func (m *model) closeDiff() {
	close(m.diff.closed)
	m.diff = nil
}

func (m *model) diffKey(key tea.KeyPressMsg) {
	d := m.diff
	switch key.String() {
	case "ctrl+c":
		m.closeDiff()
		return
	case "esc":
		if d.file != nil {
			d.file = nil
			m.clampDiff()
		} else {
			m.closeDiff()
		}
		return
	}
	if d.file != nil {
		m.diffFileKey(key)
		return
	}
	rows := d.visible()
	if len(rows) == 0 {
		return
	}
	node := rows[d.cursor]
	expanded := node.entry == nil && !d.collapsed[node.path]
	switch key.String() {
	case "up":
		d.cursor--
	case "down":
		d.cursor++
	case "pgup":
		d.cursor -= m.diffBodyHeight()
	case "pgdown":
		d.cursor += m.diffBodyHeight()
	case "left":
		if expanded {
			d.collapsed[node.path] = true
		} else if node.parent != d.root {
			d.cursor = slices.Index(rows, node.parent)
		}
	case "right":
		if node.entry == nil {
			delete(d.collapsed, node.path)
		}
	case "enter":
		if node.entry == nil {
			d.collapsed[node.path] = expanded
		} else {
			d.file = loadDiffFile(d.viewer.Load, *node.entry)
		}
	}
	m.clampDiff()
}

func (m *model) diffFileKey(key tea.KeyPressMsg) {
	f, height := m.diff.file, m.diffBodyHeight()
	if f.message != "" {
		return
	}
	switch key.String() {
	case "tab":
		f.tab = (f.tab + 1) % tabCount
		m.clampDiff()
	case "left":
		f.pan(-diffPanStep, m.width)
	case "right":
		f.pan(diffPanStep, m.width)
	case "f":
		if f.tab == tabSplit {
			f.toggleFull(height)
		}
	case "up":
		f.scroll(-1, height)
	case "down":
		f.scroll(1, height)
	case "pgup":
		f.scroll(-height, height)
	case "pgdown":
		f.scroll(height, height)
	}
}

func (m *model) diffWheel(msg tea.MouseWheelMsg) {
	delta := 0
	switch msg.Button {
	case tea.MouseWheelUp:
		delta = -3
	case tea.MouseWheelDown:
		delta = 3
	}
	if f := m.diff.file; f != nil {
		f.scroll(delta, m.diffBodyHeight())
		return
	}
	m.diff.cursor += delta
	m.clampDiff()
}

func (m *model) clampDiff() {
	d, height := m.diff, m.diffBodyHeight()
	if d.file != nil {
		d.file.scroll(0, height)
		d.file.pan(0, m.width)
		return
	}
	count := len(d.visible())
	d.cursor = max(0, min(d.cursor, count-1))
	d.treeTop = max(0, min(d.treeTop, d.cursor, count-height))
	d.treeTop = max(d.treeTop, d.cursor-height+1)
}

func (m *model) diffScreen(width, height int) []string {
	d := m.diff
	title := oneLine(d.viewer.Title)
	var body []string
	var hints string
	if f := d.file; f != nil {
		title += " · " + oneLine(f.content.Path)
		if f.content.OldPath != "" && f.content.OldPath != f.content.Path {
			title += " ← " + oneLine(f.content.OldPath)
		}
		body, hints = f.render(width, m.diffBodyHeight())
	} else {
		body, hints = d.renderTree(width, m.diffBodyHeight()), "↑↓ Navigate · ←→ Collapse/Expand · Enter Open · Esc Chat"
	}
	screen := []string{styleBrightBold.Render(fitCells(" "+title, width))}
	screen = append(screen, body...)
	for len(screen) < height-1 {
		screen = append(screen, "")
	}
	screen = append(screen[:max(0, min(len(screen), height-1))], styleDim.Render(fitCells(" "+hints, width)))
	return screen
}

func (d *diffView) renderTree(width, height int) []string {
	nodes := d.visible()
	if len(nodes) == 0 {
		return []string{styleMuted.Render(fitCells(" No changes.", width))}
	}
	var out []string
	for i := d.treeTop; i < min(len(nodes), d.treeTop+height); i++ {
		node := nodes[i]
		prefix, nameStyle := "  ", stylePrimary
		if i == d.cursor {
			prefix, nameStyle = "› ", stylePickerActive
		}
		indent := prefix + strings.Repeat("  ", node.depth)
		if node.entry == nil {
			marker := "▾ "
			if d.collapsed[node.path] {
				marker = "▸ "
			}
			out = append(out, nameStyle.Render(fitCells(indent+marker+oneLine(node.name)+"/", width)))
			continue
		}
		entry := node.entry
		name := oneLine(node.name)
		if entry.OldPath != "" && entry.OldPath != entry.Path {
			name += " ← " + oneLine(entry.OldPath)
		}
		counts := styleDiffAdd.Render("+"+strconv.Itoa(entry.Added)) + " " + styleDiffDel.Render("-"+strconv.Itoa(entry.Removed))
		switch {
		case entry.Note != "":
			counts = styleDim.Render(clip(oneLine(entry.Note), max(0, width/3)))
		case entry.Binary:
			counts = styleDim.Render("binary")
		}
		status := fitCells(oneLine(entry.Status), 1)
		room := max(0, width-cells(indent)-lipgloss.Width(counts)-4)
		name = strings.TrimRight(fitCells(name, room), " ")
		line := nameStyle.Render(indent) + statusStyle(status).Render(status) + " " + nameStyle.Render(name) + "  " + counts
		out = append(out, lipgloss.NewStyle().MaxWidth(width).Render(line))
	}
	return out
}

func statusStyle(status string) lipgloss.Style {
	switch status {
	case "A":
		return styleDiffAdd
	case "D":
		return styleDiffDel
	case "R":
		return styleOrchLabel
	}
	return styleAmberBold
}

func (f *diffFile) render(width, height int) ([]string, string) {
	if f.message != "" {
		var out []string
		for _, line := range wrapWords(safeText(f.message), max(1, width-2)) {
			out = append(out, styleMuted.Render(fitCells(" "+line, width)))
		}
		return out[:min(len(out), height)], "Esc Tree"
	}
	mode, action := "Changes only", "f Full files"
	if f.full {
		mode, action = "Full files", "f Changes only"
	}
	hints := []string{tabNames[f.tab]}
	if f.tab == tabSplit {
		hints = append(hints, mode, action)
	}
	hints = append(hints, "Tab "+tabNames[(f.tab+1)%tabCount], "↑↓←→ Scroll", "Esc Tree")

	digits := f.digits()
	column, rest := splitColumns(width)
	rows := f.rows()
	var out []string
	for i := f.top[f.tab]; i < min(len(rows), f.top[f.tab]+height); i++ {
		row := rows[i]
		left := func(w int) string {
			return diffCell(f.content.OldLines, row.old, row.changed, "-", styleDiffDel, digits, f.horiz, w)
		}
		right := func(w int) string {
			return diffCell(f.content.NewLines, row.new, row.changed, "+", styleDiffAdd, digits, f.horiz, w)
		}
		switch {
		case row.hidden > 0:
			out = append(out, styleDim.Render(fitCells(fmt.Sprintf(" ⋯ %d unchanged lines ⋯", row.hidden), width)))
		case f.tab == tabNew:
			out = append(out, right(width))
		case f.tab == tabOld:
			out = append(out, left(width))
		default:
			out = append(out, left(column)+styleBorderDim.Render(clip("│", width))+right(rest))
		}
	}
	return out, strings.Join(hints, " · ")
}

func diffCell(lines []string, number int, changed bool, marker string, changedStyle lipgloss.Style, digits, horiz, width int) string {
	if number == 0 {
		return strings.Repeat(" ", width)
	}
	style := stylePrimary
	if changed {
		style = changedStyle
	} else {
		marker = " "
	}
	gutter := fmt.Sprintf("%*d %s ", digits, number, marker)
	if width <= len(gutter) {
		return style.Render(fitCells(gutter, width))
	}
	return style.Render(gutter + panCells(oneLine(lines[number-1]), horiz, width-len(gutter)))
}

func panCells(text string, offset, width int) string {
	size := ansi.StringWidth(text)
	start, end := offset, offset+width
	var left, right string
	if offset > 0 && size > 0 {
		left = "…"
		start++
	}
	if size > end && start < end {
		right = "…"
		end--
	}
	var out strings.Builder
	out.WriteString(left)
	at, used := 0, len(left)/len("…")
	for text != "" && at < end {
		cluster, cell := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		text = text[len(cluster):]
		next := at + cell
		if at >= start && next <= end {
			out.WriteString(cluster)
			used += cell
		} else if overlap := min(next, end) - max(at, start); overlap > 0 {
			out.WriteString(strings.Repeat(" ", overlap))
			used += overlap
		}
		at = next
	}
	out.WriteString(strings.Repeat(" ", max(0, width-used-ansi.StringWidth(right))))
	out.WriteString(right)
	return out.String()
}

func oneLine(text string) string {
	return strings.ReplaceAll(safeText(text), "\n", " ")
}

func fitCells(text string, width int) string {
	text = clip(text, width)
	for lipgloss.Width(text) > width {
		runes := []rune(text)
		text = string(runes[:len(runes)-1])
	}
	return text + strings.Repeat(" ", max(0, width-lipgloss.Width(text)))
}

// Command bottom is a throwaway prototype of the proposed Relay layout.
// It runs on sample data, starts no CLI, and touches no files. Delete it once
// the layout is decided; production code must not import it.
package main

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	measure   = 100
	tickEvery = 500 * time.Millisecond
	noteFor   = 3 * time.Second
	liveSteps = 8
)

var (
	canvas = lipgloss.Color("#12161A")
	raised = lipgloss.Color("#1E252D")

	text   = lipgloss.NewStyle().Foreground(lipgloss.Color("#E6ECF0"))
	strong = text.Bold(true)
	code   = text.Background(raised)
	muted  = lipgloss.NewStyle().Foreground(lipgloss.Color("#94A3B8"))
	dim    = lipgloss.NewStyle().Foreground(lipgloss.Color("#7C8CA2"))
	lime   = lipgloss.NewStyle().Foreground(lipgloss.Color("#B8FF47")).Bold(true)
	amber  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FBBF24")).Bold(true)
	coral  = lipgloss.NewStyle().Foreground(lipgloss.Color("#F87171")).Bold(true)
	fill   = lipgloss.NewStyle().Foreground(raised)
)

type span struct {
	style lipgloss.Style
	text  string
}

type line []span

func (l line) width() int {
	n := 0
	for _, s := range l {
		n += ansi.StringWidth(s.text)
	}
	return n
}

func (l line) render(width int, right line, band bool) string {
	var out strings.Builder
	write := func(s span) {
		if band {
			s.style = s.style.Background(raised)
		}
		out.WriteString(s.style.Render(s.text))
	}
	limit := width
	if keep := width - right.width() - 2; len(right) > 0 && keep >= 6 {
		limit = keep
	}
	for used, i := 0, 0; i < len(l) && used < limit; i++ {
		s := l[i]
		s.text = ansi.Truncate(s.text, limit-used, "…")
		used += ansi.StringWidth(s.text)
		write(s)
	}
	room := width - min(limit, l.width()) - right.width() - 1
	if len(right) > 0 && room >= 1 {
		write(span{text, strings.Repeat(" ", room)})
		for _, s := range right {
			write(s)
		}
		write(span{text, " "})
	} else if gap := width - l.width(); band && gap > 0 {
		write(span{text, strings.Repeat(" ", gap)})
	}
	return ansi.Truncate(out.String(), width, "…")
}

type look int

const (
	lookBand look = iota
	lookPadded
	lookRule
	lookFrame
	lookCount
)

var lookNames = [lookCount]string{"1 band", "2 padded band", "3 rule", "4 frame"}

type step struct {
	verb, detail, file string
	failed             string
	ask                bool
}

var script = []step{
	{verb: "read", detail: "internal/tui/view.go"},
	{verb: "read", detail: "internal/tui/theme.go"},
	{verb: "search", detail: "renderHeader"},
	{verb: "web", detail: "bubble tea v2 window title"},
	{verb: "web", detail: "terminal contrast minimum"},
	{verb: "edit", detail: "internal/tui/view.go", file: "view.go"},
	{verb: "edit", detail: "internal/tui/theme.go", file: "theme.go"},
	{verb: "run", detail: "go test ./internal/tui/ -run 'TestHeader|TestFigures|TestStatus' -count=1 && go vet ./internal/tui/ && git diff --stat", failed: "exit 1"},
	{verb: "edit", detail: "internal/tui/view.go", file: "view.go"},
	{verb: "run", detail: "go test ./internal/tui/"},
	{verb: "run", detail: "rm -rf dist\ngo build -o dist/relay ./cmd/relay", ask: true},
}

type turn struct {
	prompt  string
	steps   []step
	model   string
	stopped bool
	done    bool
}

type modelChoice struct {
	name, effort, quota string
	low                 bool
}

var models = []modelChoice{
	{name: "agy/gemini-pro"},
	{name: "claude/claude-opus-5-6", effort: "high", quota: "5h 8% left", low: true},
	{name: "claude/claude-sonnet-5-6", effort: "high", quota: "5h 8% left", low: true},
	{name: "codex/gpt-6.3-astra", effort: "high", quota: "5h 62% left"},
}

type choice struct{ key, label string }

var approvals = []choice{{"n", "Deny"}, {"y", "Allow once"}, {"s", "Allow for this session"}}

type tickMsg time.Time

type model struct {
	width, height int
	turns         []turn
	draft         []rune
	pos           int
	filter        string
	picking       bool
	asking        bool
	granted       bool
	selected      int
	current       int
	mode          string
	look          look
	working       bool
	ticking       bool
	started, now  time.Time
	beat          int
	next          int
	open          bool
	scroll        int
	note          string
	noteAt        time.Time
	quitting      bool
}

func (m *model) Init() tea.Cmd { return nil }

func (m *model) tick() tea.Cmd {
	if m.ticking {
		return nil
	}
	m.ticking = true
	return tea.Tick(tickEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *model) say(note string) tea.Cmd {
	m.note, m.noteAt = note, time.Now()
	return m.tick()
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tickMsg:
		m.now, m.ticking = time.Time(msg), false
		if m.note != "" && m.now.Sub(m.noteAt) >= noteFor {
			m.note = ""
		}
		if m.working {
			m.beat++
			if m.beat%2 == 0 && !m.asking {
				m.advance()
			}
		}
		if m.working || m.note != "" {
			return m, m.tick()
		}
	case tea.PasteMsg:
		if !m.asking && !m.picking {
			m.insert(strings.ReplaceAll(ansi.Strip(msg.Content), "\t", "    "))
		}
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelUp:
			m.scroll += 3
		case tea.MouseWheelDown:
			m.scroll -= 3
		}
	case tea.KeyPressMsg:
		return m, m.key(msg)
	}
	return m, nil
}

func (m *model) advance() {
	t := &m.turns[len(m.turns)-1]
	if m.next >= len(script) {
		m.finish(false)
		return
	}
	s := script[m.next]
	if s.ask && m.mode == "ask" && !m.granted {
		m.asking, m.selected = true, 0
		return
	}
	t.steps = append(t.steps, s)
	m.next++
}

func (m *model) finish(stopped bool) {
	t := &m.turns[len(m.turns)-1]
	t.done, t.stopped = true, stopped
	m.working, m.asking = false, false
}

func (m *model) key(key tea.KeyPressMsg) tea.Cmd {
	name := key.String()
	if name != "ctrl+c" {
		m.quitting = false
	}
	switch name {
	case "ctrl+c":
		switch {
		case m.quitting:
			return tea.Quit
		case len(m.draft) > 0:
			m.draft, m.pos = nil, 0
		case m.working:
			m.finish(true)
		}
		m.quitting = true
		return m.say("ctrl+c again to quit")
	case "ctrl+t":
		m.look = (m.look + 1) % lookCount
		return m.say("composer: " + lookNames[m.look])
	case "ctrl+o":
		m.open = !m.open
		return nil
	case "pgup":
		m.scroll += max(1, m.height/2)
		return nil
	case "pgdown":
		m.scroll -= max(1, m.height/2)
		return nil
	case "shift+tab":
		modes := []string{"ask", "auto", "yolo"}
		m.mode = modes[(slices.Index(modes, m.mode)+1)%len(modes)]
		return nil
	}
	switch {
	case m.asking:
		m.approvalKey(name)
	case m.picking:
		m.pickerKey(key)
	default:
		return m.editorKey(key)
	}
	return nil
}

func (m *model) approvalKey(name string) {
	switch name {
	case "up":
		m.selected = max(0, m.selected-1)
	case "down":
		m.selected = min(len(approvals)-1, m.selected+1)
	case "n", "y", "s":
		m.selected = slices.IndexFunc(approvals, func(c choice) bool { return c.key == name })
	case "esc":
		m.selected = 0
		m.decide()
	case "enter":
		m.decide()
	}
}

func (m *model) decide() {
	t := &m.turns[len(m.turns)-1]
	s := script[m.next]
	switch approvals[m.selected].key {
	case "n":
		s.failed = "denied"
	case "s":
		m.granted = true
	}
	t.steps = append(t.steps, s)
	m.next++
	m.asking = false
}

func (m *model) matches() []int {
	var out []int
	for i, c := range models {
		if strings.Contains(c.name, strings.ToLower(m.filter)) {
			out = append(out, i)
		}
	}
	return out
}

func (m *model) pickerKey(key tea.KeyPressMsg) {
	found := m.matches()
	switch key.String() {
	case "up":
		m.selected = max(0, m.selected-1)
	case "down":
		m.selected = max(0, min(len(found)-1, m.selected+1))
	case "esc":
		m.picking = false
	case "enter":
		if len(found) > 0 {
			m.current, m.picking = found[m.selected], false
		}
	case "backspace":
		if r := []rune(m.filter); len(r) > 0 {
			m.filter, m.selected = string(r[:len(r)-1]), 0
		}
	default:
		if key.Text != "" {
			m.filter, m.selected = m.filter+key.Text, 0
		}
	}
}

func (m *model) insert(s string) {
	r := []rune(s)
	m.draft = slices.Insert(m.draft, m.pos, r...)
	m.pos += len(r)
}

func (m *model) editorKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "esc":
		if m.working {
			m.finish(true)
		}
	case "f2":
		if !m.working {
			m.picking, m.filter, m.selected = true, "", m.current
		}
	case "enter":
		prompt := strings.TrimSpace(string(m.draft))
		if prompt == "" || m.working {
			return nil
		}
		m.turns = append(m.turns, turn{prompt: prompt, model: models[m.current].name})
		m.draft, m.pos, m.scroll, m.next, m.beat = nil, 0, 0, 0, 0
		m.working, m.started, m.now = true, time.Now(), time.Now()
		return m.tick()
	case "shift+enter", "ctrl+j":
		m.insert("\n")
	case "left":
		m.pos = max(0, m.pos-1)
	case "right":
		m.pos = min(len(m.draft), m.pos+1)
	case "home":
		m.pos = 0
	case "end":
		m.pos = len(m.draft)
	case "up":
		m.scroll++
	case "down":
		m.scroll--
	case "backspace":
		if m.pos > 0 {
			m.draft = slices.Delete(m.draft, m.pos-1, m.pos)
			m.pos--
		}
	default:
		if key.Text != "" {
			m.insert(key.Text)
		}
	}
	return nil
}

func (m *model) View() tea.View {
	width, height := max(1, m.width), max(1, m.height)
	bottom, cursorX, cursorRow := m.bottom(width)
	space := max(0, height-len(bottom))

	var body []string
	if len(m.turns) == 0 {
		body = empty(width, space)
	} else {
		body = m.transcript(width)
	}
	m.scroll = max(0, min(m.scroll, len(body)-space))
	end := len(body) - m.scroll
	body = body[max(0, end-space):end]
	screen := append(slices.Clone(body), make([]string, space-len(body))...)
	screen = append(screen, bottom...)

	view := tea.NewView(strings.Join(screen[max(0, len(screen)-height):], "\n"))
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	view.BackgroundColor = canvas
	mark := "⇄"
	if m.asking {
		mark = "▲"
	}
	view.WindowTitle = mark + " relay prototype"
	if y := height - len(bottom) + cursorRow; cursorRow >= 0 && y >= 0 {
		view.Cursor = tea.NewCursor(min(cursorX, width-1), y)
	}
	return view
}

func empty(width, space int) []string {
	out := make([]string, space)
	rows := []line{
		{{strong, "⇄ Relay"}},
		nil,
		{{dim, "Sample data. Send anything to watch a turn."}},
		nil,
		{{muted, "ctrl+t "}, {dim, "composer style   "}, {muted, "f2 "}, {dim, "model   "}, {muted, "shift+tab "}, {dim, "mode"}},
	}
	top := max(0, (space-len(rows))/2)
	for i, r := range rows {
		if top+i < space {
			pad := max(0, (width-r.width())/2)
			out[top+i] = append(line{{text, strings.Repeat(" ", pad)}}, r...).render(width, nil, false)
		}
	}
	return out
}

func (m *model) transcript(width int) []string {
	var out []string
	add := func(l line, right ...span) { out = append(out, l.render(width, right, false)) }
	blank := func() { out = append(out, "") }
	column := max(1, min(measure, width)-3)
	speaker := ""
	for i, t := range m.turns {
		if i > 0 {
			blank()
		}
		banded := m.look == lookBand || m.look == lookPadded
		if m.look == lookPadded {
			out = append(out, fill.Render(strings.Repeat("▄", width)))
		}
		for n, l := range strings.Split(ansi.Wrap(t.prompt, column, ""), "\n") {
			lead := "  "
			if n == 0 {
				lead = "› "
			}
			out = append(out, line{{dim, lead}, {strong, l}}.render(width, nil, banded))
		}
		if m.look == lookPadded {
			out = append(out, fill.Render(strings.Repeat("▀", width)))
		}
		if len(t.steps) > 0 {
			blank()
			switch {
			case t.done && !m.open:
				l := line{{dim, "  " + plural(len(t.steps), "step")}}
				if files := edited(t.steps); files != "" {
					l = append(l, span{dim, " · "}, span{muted, "edited " + files})
				}
				if n := failures(t.steps); n > 0 {
					l = append(l, span{dim, " · "}, span{coral, fmt.Sprintf("%d failed", n)})
				}
				add(append(l, span{dim, "   ctrl+o"}))
			case t.done:
				for _, s := range t.steps {
					m.stepRows(s, true, width, add)
				}
				add(line{{dim, "  ctrl+o"}})
			default:
				for _, s := range t.steps[max(0, len(t.steps)-liveSteps):] {
					m.stepRows(s, m.open, width, add)
				}
			}
		}
		if !t.done {
			continue
		}
		blank()
		if t.stopped {
			add(line{{coral, "✕ "}, {strong, "Stopped"}})
			continue
		}
		if t.model != speaker {
			add(line{{dim, "  " + t.model}})
			speaker = t.model
		}
		out = append(out, reply(width, column)...)
	}
	return out
}

func (m *model) stepRows(s step, full bool, width int, add func(line, ...span)) {
	lead, right := span{text, "  "}, []span(nil)
	if s.failed != "" {
		lead, right = span{coral, "✕ "}, []span{{coral, s.failed}}
	}
	room := max(1, width-10-ansi.StringWidth(s.failed)-3)
	rows := []string{ansi.Truncate(strings.ReplaceAll(s.detail, "\n", " ⏎ "), room, "…")}
	if full {
		rows = strings.Split(ansi.Wrap(s.detail, room, ""), "\n")
	}
	for i, row := range rows {
		if i == 0 {
			add(line{lead, {dim, fmt.Sprintf("%-8s", s.verb)}, {muted, row}}, right...)
		} else {
			add(line{{muted, strings.Repeat(" ", 10) + row}})
		}
	}
}

func reply(width, column int) []string {
	paragraph := "The header is gone and its facts moved next to where you type. The branch now drops before the folder, and the model and the mode always stay. This paragraph is long on purpose: on a wide terminal it should stop at 100 columns, so check whether that is comfortable to read or feels too narrow for your screen."
	out := []string{line{{strong, "  Done"}}.render(width, nil, false), ""}
	for _, l := range strings.Split(ansi.Wrap(paragraph, column, ""), "\n") {
		out = append(out, line{{text, "  " + l}}.render(width, nil, false))
	}
	return append(out, "",
		line{{dim, "  · "}, {code, "renderHeader"}, {text, " became "}, {code, "renderStatus"}}.render(width, nil, false),
		line{{dim, "  · "}, {text, "One test needed the new column count"}}.render(width, nil, false))
}

func edited(steps []step) string {
	var files []string
	for _, s := range steps {
		if s.file != "" && s.failed == "" && !slices.Contains(files, s.file) {
			files = append(files, s.file)
		}
	}
	if len(files) > 3 {
		files = append(files[:3], fmt.Sprintf("+%d", len(files)-3))
	}
	return strings.Join(files, ", ")
}

func failures(steps []step) int {
	n := 0
	for _, s := range steps {
		if s.failed != "" {
			n++
		}
	}
	return n
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func (m *model) bottom(width int) (rows []string, cursorX, cursorRow int) {
	add := func(l line, right ...span) { rows = append(rows, l.render(width, right, false)) }
	rows = append(rows, "")
	switch {
	case m.asking:
		add(line{{amber, "▲ "}, {strong, "Codex wants to run"}})
		rows = append(rows, "")
		for _, l := range strings.Split(ansi.Wrap(script[m.next].detail, max(1, width-3), ""), "\n") {
			add(line{{text, "  " + l}})
		}
		rows = append(rows, "")
		for i, c := range approvals {
			add(option(i == m.selected, c.key+"  "+c.label))
		}
		rows = append(rows, "", m.hints(width, "↑↓ choose   enter confirm   esc deny"))
		return rows, 0, -1
	case m.picking:
		found := m.matches()
		if len(found) == 0 {
			add(line{{muted, "  No matching models"}})
		}
		for i, index := range found {
			c := models[index]
			l := append(option(i == m.selected, fmt.Sprintf("%-28s", c.name)), span{quotaStyle(c), c.quota})
			if index == m.current {
				l = append(l, span{dim, strings.Repeat(" ", max(0, 14-len(c.quota))) + "current"})
			}
			add(l)
		}
		rows = append(rows, "")
		count := span{dim, fmt.Sprintf("%d of %d", len(found), len(models))}
		x, y := m.composer(&rows, width, []rune(m.filter), len([]rune(m.filter)), "Filter models", dim, count)
		rows = append(rows, m.hints(width, "↑↓ choose   enter switch   esc close"))
		return rows, x, y
	case m.working:
		doing := "Writing the answer"
		if m.next < len(script) {
			doing = map[string]string{"read": "Reading ", "search": "Searching for ", "web": "Searching the web: ", "edit": "Editing ", "run": "Running "}[script[m.next].verb]
			detail, _, _ := strings.Cut(script[m.next].detail, "\n")
			doing = ansi.Truncate(doing+detail, max(1, width-24), "…")
		}
		arrow := [2]string{"→ ", "← "}[m.beat%2]
		add(line{{lime, arrow}, {text, doing}, {dim, "  " + max(0, m.now.Sub(m.started)).Truncate(time.Second).String()}}, span{dim, "esc stop"})
	}
	chevron := lime
	if m.working {
		chevron = dim
	}
	x, y := m.composer(&rows, width, m.draft, m.pos, "Message Relay", chevron)
	rows = append(rows, m.status(width))
	return rows, x, y
}

func option(selected bool, label string) line {
	if selected {
		return line{{lime, "› "}, {strong, label}}
	}
	return line{{muted, "  " + label}}
}

func quotaStyle(c modelChoice) lipgloss.Style {
	if c.low {
		return amber
	}
	return dim
}

func (m *model) composer(rows *[]string, width int, value []rune, pos int, placeholder string, chevron lipgloss.Style, right ...span) (x, y int) {
	inset, inner := 0, width
	switch m.look {
	case lookPadded:
		*rows = append(*rows, fill.Render(strings.Repeat("▄", width)))
	case lookRule:
		*rows = append(*rows, fill.Render(strings.Repeat("─", width)))
	case lookFrame:
		inset, inner = 2, max(1, width-4)
		*rows = append(*rows, dim.Render("╭"+strings.Repeat("─", max(0, width-2))+"╮"))
	}
	room := max(1, inner-3)
	top := len(*rows)
	body, cx, cy := layout(value, pos, room)
	for i, l := range body {
		lead, row, edge := "  ", span{text, l}, line(nil)
		if i == 0 {
			lead, edge = "› ", right
		}
		if len(value) == 0 {
			row = span{dim, placeholder}
		}
		out := line{{chevron, lead}, row}.render(inner, edge, m.look == lookBand || m.look == lookPadded)
		if m.look == lookFrame {
			out = dim.Render("│ ") + out + strings.Repeat(" ", max(0, inner-lipgloss.Width(out))) + dim.Render(" │")
		}
		*rows = append(*rows, out)
	}
	switch m.look {
	case lookPadded:
		*rows = append(*rows, fill.Render(strings.Repeat("▀", width)))
	case lookFrame:
		*rows = append(*rows, dim.Render("╰"+strings.Repeat("─", max(0, width-2))+"╯"))
	}
	return inset + 2 + cx, top + cy
}

func layout(value []rune, pos, room int) (rows []string, x, y int) {
	var row []rune
	width := 0
	for i := 0; ; i++ {
		if i == pos {
			x, y = width, len(rows)
		}
		if i == len(value) {
			return append(rows, string(row)), x, y
		}
		size := ansi.StringWidth(string(value[i]))
		if value[i] == '\n' || width+size > room {
			rows, row, width = append(rows, string(row)), nil, 0
			if value[i] == '\n' {
				continue
			}
			if i == pos {
				x, y = 0, len(rows)
			}
		}
		row, width = append(row, value[i]), width+size
	}
}

func (m *model) modeSpan() span {
	return span{map[string]lipgloss.Style{"ask": dim, "auto": amber, "yolo": coral}[m.mode], m.mode}
}

func (m *model) hints(width int, keys string) string {
	return line{{dim, "  " + cmp.Or(m.note, keys)}}.render(width, line{m.modeSpan()}, false)
}

func (m *model) status(width int) string {
	c := models[m.current]
	right := line{m.modeSpan()}
	if c.low {
		right = append(line{{amber, c.quota}, {dim, "   "}}, right...)
	}
	if m.note != "" {
		return line{{muted, "  " + m.note}}.render(width, right, false)
	}
	facts := []line{
		{{muted, "  " + strings.TrimSpace(c.name+" "+c.effort)}, {dim, "   relay feat/minimal-tui"}},
		{{muted, "  " + strings.TrimSpace(c.name+" "+c.effort)}, {dim, "   relay"}},
		{{muted, "  " + strings.TrimSpace(c.name+" "+c.effort)}},
		{{muted, "  " + c.name}},
	}
	for _, l := range facts {
		if l.width()+right.width()+4 <= width {
			return l.render(width, right, false)
		}
	}
	return facts[len(facts)-1].render(width, right, false)
}

func main() {
	m := &model{current: 3, mode: "ask"}
	if _, err := tea.NewProgram(m).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

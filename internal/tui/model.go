package tui

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

type entryMsg Entry
type statusMsg Status
type modelsMsg []string
type workMsg Work
type tickMsg time.Time
type finishedMsg struct{}
type questionMsg struct {
	prompt Prompt
	reply  chan string
}

type Kind int

const (
	Chat Kind = iota
	Permission
	Confirm
	Question
)

type Prompt struct {
	Kind    Kind
	Text    string
	Secret  bool
	Session bool
}

type Role int

const (
	RoleSystem Role = iota
	RoleUser
	RoleOrchestrator
	RoleSubagent
	RoleError
	RoleDiff
)

type Entry struct {
	Role  Role
	Title string
	Text  string
}

type Status struct {
	Target string
	Repo   string
	State  string
	Mode   string
}

type Work struct {
	Agent  string
	Tool   string
	Cancel func()
}

type UI struct {
	Emit   func(Entry)
	Status func(Status)
	Models func([]string)
	Work   func(Work)
}

func (u UI) Entry(role Role, title, text string) {
	if u.Emit != nil {
		u.Emit(Entry{Role: role, Title: title, Text: text})
	}
}

func (u UI) SetStatus(s Status) {
	if u.Status != nil {
		u.Status(s)
	}
}

func (u UI) SetModels(models []string) {
	if u.Models != nil {
		u.Models(models)
	}
}

func (u UI) SetWork(w Work) {
	if u.Work != nil {
		u.Work(w)
	}
}

type input struct {
	text []rune
	pos  int
}

func (in *input) insert(text string) {
	runes := []rune(text)
	in.text = slices.Insert(in.text, in.pos, runes...)
	in.pos += len(runes)
}

func (in *input) key(key tea.KeyPressMsg) {
	switch key.String() {
	case "left":
		in.pos = max(0, in.pos-1)
	case "right":
		in.pos = min(len(in.text), in.pos+1)
	case "home", "ctrl+a":
		in.pos = 0
	case "end", "ctrl+e":
		in.pos = len(in.text)
	case "ctrl+u":
		*in = input{}
	case "backspace":
		if in.pos > 0 {
			in.text = append(in.text[:in.pos-1], in.text[in.pos:]...)
			in.pos--
		}
	case "delete":
		if in.pos < len(in.text) {
			in.text = append(in.text[:in.pos], in.text[in.pos+1:]...)
		}
	default:
		in.insert(safeText(key.Key().Text))
	}
}

type Config struct {
	PickTrigger string
	FormatPick  func(string) string
}

type model struct {
	ctx       context.Context
	config    Config
	events    <-chan tea.Msg
	questions []questionMsg
	draft     input
	reply     input
	consent   string
	entries   []Entry
	status    Status
	models    []string
	work      Work
	stopping  bool
	started   time.Time
	now       time.Time
	ticking   bool
	picking   bool
	filter    input
	selection int
	width     int
	height    int
	scroll    int
	markdown  markdownCache
}

func Run(ctx context.Context, cfg Config, run func(context.Context, func(Prompt) string, UI) error) error {
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := make(chan tea.Msg, 128)
	emit := func(msg tea.Msg) {
		select {
		case events <- msg:
		case <-ctx.Done():
		}
	}
	done := make(chan error, 1)
	go func() {
		ask := func(prompt Prompt) string {
			reply := make(chan string, 1)
			emit(questionMsg{prompt, reply})
			select {
			case answer := <-reply:
				return answer
			case <-ctx.Done():
				return ""
			}
		}
		ui := UI{
			Emit:   func(e Entry) { emit(entryMsg(e)) },
			Status: func(s Status) { emit(statusMsg(s)) },
			Models: func(list []string) { emit(modelsMsg(slices.Clone(list))) },
			Work:   func(w Work) { emit(workMsg(w)) },
		}
		err := run(ctx, ask, ui)
		done <- err
		emit(finishedMsg{})
	}()
	program := tea.NewProgram(&model{ctx: ctx, config: cfg, events: events, width: 80, height: 24}, tea.WithContext(ctx))
	_, uiErr := program.Run()
	cancel()
	runErr := <-done
	if parent.Err() != nil {
		return parent.Err()
	}
	if uiErr != nil {
		return uiErr
	}
	if runErr == context.Canceled {
		return nil
	}
	return runErr
}

func (m *model) Init() tea.Cmd { return m.next() }

func (m *model) next() tea.Cmd {
	return func() tea.Msg {
		select {
		case msg := <-m.events:
			return msg
		case <-m.ctx.Done():
			return nil
		}
	}
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(now time.Time) tea.Msg { return tickMsg(now) })
}

func (m *model) elapsed() string {
	return max(0, m.now.Sub(m.started)).Truncate(time.Second).String()
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampScroll()
	case entryMsg:
		m.addEntry(Entry(msg))
		return m, m.next()
	case statusMsg:
		m.status = Status{
			Target: safeText(msg.Target),
			Repo:   safeText(msg.Repo),
			State:  safeText(msg.State),
			Mode:   safeText(msg.Mode),
		}
		return m, m.next()
	case modelsMsg:
		list := make([]string, 0, len(msg))
		for _, item := range msg {
			if clean := strings.TrimSpace(safeText(item)); clean != "" {
				list = append(list, clean)
			}
		}
		m.models = list
		if len(m.models) == 0 {
			m.picking = false
		}
		m.selection = max(0, min(m.selection, len(m.matches())-1))
		return m, m.next()
	case workMsg:
		if m.work.Cancel == nil {
			m.started = time.Now()
			m.now = m.started
		}
		m.work = Work{Agent: safeText(msg.Agent), Tool: safeText(msg.Tool), Cancel: msg.Cancel}
		m.stopping = m.stopping && m.work.Cancel != nil
		if m.work.Cancel != nil && !m.ticking {
			m.ticking = true
			return m, tea.Batch(m.next(), tick())
		}
		return m, m.next()
	case tickMsg:
		m.now = time.Time(msg)
		m.ticking = m.work.Cancel != nil
		if m.ticking {
			return m, tick()
		}
	case questionMsg:
		msg.prompt.Text = safeText(msg.prompt.Text)
		m.questions = append(m.questions, msg)
		if msg.prompt.Kind != Chat {
			if text := strings.TrimSpace(msg.prompt.Text); text != "" {
				m.addEntry(Entry{Role: RoleSystem, Text: text})
			}
			m.scroll = 0
		}
		return m, m.next()
	case finishedMsg:
		return m, tea.Quit
	case tea.KeyPressMsg:
		return m, m.key(msg)
	case tea.PasteMsg:
		if m.picking {
			m.filter.insert(strings.ReplaceAll(safeText(msg.Content), "\n", " "))
			m.selection = 0
		} else if !m.permission() {
			m.editor().insert(safeInput(msg.Content))
		}
	}
	return m, nil
}

func (m *model) key(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "ctrl+c":
		return tea.Quit
	case "pgup":
		m.scroll += max(1, m.pageStep())
		m.clampScroll()
		return nil
	case "pgdown":
		m.scroll = max(0, m.scroll-max(1, m.pageStep()))
		return nil
	}
	if m.permission() {
		switch strings.ToLower(key.String()) {
		case "y", "n":
			m.consent = strings.ToLower(key.String())
		case "s":
			if m.questions[0].prompt.Session {
				m.consent = "s"
			}
		case "enter":
			m.decide(cmp.Or(m.consent, "n"))
		case "esc":
			m.decide("n")
		}
		return nil
	}
	if m.question() && key.String() == "esc" {
		m.reply = input{}
		m.answer("", RoleSystem, "Answer cancelled")
		return nil
	}
	if m.picking {
		matches := m.matches()
		switch key.String() {
		case "up":
			m.selection = max(0, m.selection-1)
		case "down":
			m.selection = max(0, min(len(matches)-1, m.selection+1))
		case "home":
			m.selection = 0
		case "end":
			m.selection = max(0, len(matches)-1)
		case "enter":
			if len(matches) > 0 && m.chat() {
				m.picking = false
				command := matches[m.selection]
				if m.config.FormatPick != nil {
					command = m.config.FormatPick(command)
				}
				m.answer(command, RoleUser, command)
			}
		case "esc":
			m.picking = false
		default:
			m.filter.key(key)
			m.selection = 0
		}
		return nil
	}
	editor := m.editor()
	switch key.String() {
	case "esc":
		if m.cancellable() {
			m.stopping = true
			m.work.Cancel()
		}
	case "f2":
		if m.chat() {
			if len(m.models) == 0 {
				m.addEntry(Entry{Role: RoleSystem, Text: "No models available."})
			} else {
				m.pick()
			}
		}
	case "enter":
		if len(m.questions) != 0 {
			value := string(editor.text)
			if m.chat() && m.config.PickTrigger != "" && strings.TrimSpace(value) == m.config.PickTrigger && len(m.models) != 0 {
				*editor = input{}
				m.pick()
				return nil
			}
			if !m.chat() || strings.TrimSpace(value) != "" {
				*editor = input{}
				role, label := RoleUser, value
				if !m.chat() {
					role = RoleSystem
					if m.questions[0].prompt.Secret {
						label = "Hidden answer"
					}
				}
				m.answer(value, role, label)
			}
		}
	default:
		editor.key(key)
	}
	return nil
}

func (m *model) cancellable() bool {
	return len(m.questions) == 0 && m.work.Cancel != nil && !m.stopping
}

func (m *model) pick() {
	m.picking = true
	m.filter = input{}
	m.selection = max(0, slices.Index(m.models, m.status.Target))
}

func (m *model) matches() []string {
	filter := strings.ToLower(strings.TrimSpace(string(m.filter.text)))
	var list []string
	for _, item := range m.models {
		if strings.Contains(strings.ToLower(item), filter) {
			list = append(list, item)
		}
	}
	return list
}

func (m *model) editor() *input {
	if len(m.questions) > 0 && !m.chat() {
		return &m.reply
	}
	return &m.draft
}

func (m *model) kind() Kind {
	if len(m.questions) == 0 {
		return -1
	}
	return m.questions[0].prompt.Kind
}

func (m *model) chat() bool { return m.kind() == Chat }

func (m *model) question() bool { return m.kind() == Question }

func (m *model) permission() bool { return m.kind() == Permission || m.kind() == Confirm }

func (m *model) decide(choice string) {
	label := map[string]string{"y": "Allowed once", "s": "Allowed for this session", "n": "Denied"}[choice]
	if m.kind() == Confirm {
		label = map[string]string{"y": "Yes", "n": "No"}[choice]
	}
	m.answer(choice, RoleSystem, label)
}

func (m *model) answer(value string, role Role, label string) {
	m.addEntry(Entry{Role: role, Text: label})
	m.scroll = 0
	m.consent = ""
	m.questions[0].reply <- value
	m.questions = m.questions[1:]
}

func (m *model) addEntry(e Entry) {
	e.Title = safeText(e.Title)
	e.Text = safeText(e.Text)
	if e.Title == "" && e.Text == "" {
		return
	}
	before := 0
	if m.scroll > 0 {
		before = len(m.rows())
	}
	m.entries = append(m.entries, e)
	if m.scroll > 0 {
		m.scroll += max(0, len(m.rows())-before)
	}
}

func safeText(text string) string {
	return strings.ReplaceAll(safeInput(text), "\t", "    ")
}

func safeInput(text string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\t':
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, strings.ReplaceAll(text, "\r\n", "\n"))
}

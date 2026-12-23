package tui

import (
	"cmp"
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

type entryMsg Entry
type statusMsg Status
type modelsMsg []string
type skillsMsg []Skill
type workMsg Work
type activityMsg struct {
	id    string
	label string
	done  bool
}
type jobsMsg []JobView
type clearMsg struct{}
type tickMsg time.Time
type finishedMsg struct{}
type questionMsg struct {
	prompt Prompt
	reply  chan string
}
type dropQuestionMsg struct{ reply chan string }

type Kind int

const (
	Chat Kind = iota
	Permission
	Confirm
	Question
	Select
)

type SelectOption struct {
	Label  string
	Value  string
	Active bool
}

type Prompt struct {
	Kind    Kind
	Text    string
	Secret  bool
	Session bool
	Options []SelectOption
	Ctx     context.Context
	Title   string
	Action  string
	Detail  string
}

func (p Prompt) heading() string {
	if p.Title != "" && p.Action != "" {
		if p.Kind == Permission {
			return p.Title + " wants to " + p.Action
		}
		return p.Title + " · " + p.Action
	}
	return p.Title + p.Action
}

type Role int

const (
	RoleSystem Role = iota
	RoleUser
	RoleOrchestrator
	RoleSubagent
	RoleError
	RoleDiff
	RolePermission
	RoleQuestion
	RoleActivity
)

type Entry struct {
	Role   Role
	ID     string
	Title  string
	Action string
	Text   string
	Done   bool
}

type Status struct {
	Target        string
	DefaultTarget string
	Repo          string
	Branch        string
	State         string
	Mode          string
	PendingMode   string
}

type Skill struct {
	Name        string
	Description string
}

type JobActivity struct {
	ID    string
	Label string
	Done  bool
}

type JobView struct {
	ID            string
	Target        string
	State         string
	Observed      string
	Result        string
	Error         string
	Denied        []string
	Activity      []JobActivity
	Access        string
	ConflictFiles []string
	WorktreePath  string
	PatchPath     string
}

type Work struct {
	Agent   string
	Tool    string
	Cancel  func()
	Workers int
}

type UI struct {
	Emit      func(Entry)
	Status    func(Status)
	Models    func([]string)
	Skills    func([]Skill)
	Work      func(Work)
	Activity  func(id, label string, done bool)
	Jobs      func([]JobView)
	BindCycle func(func())
	Reset     func()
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

func (u UI) SetSkills(skills []Skill) {
	if u.Skills != nil {
		u.Skills(skills)
	}
}

func (u UI) SetWork(w Work) {
	if u.Work != nil {
		u.Work(w)
	}
}

func (u UI) SetActivity(id, label string, done bool) {
	if u.Activity != nil {
		u.Activity(id, label, done)
	}
}

func (u UI) SetJobs(jobs []JobView) {
	if u.Jobs != nil {
		u.Jobs(jobs)
	}
}

func (u UI) SetCycleMode(fn func()) {
	if u.BindCycle != nil {
		u.BindCycle(fn)
	}
}

func (u UI) Clear() {
	if u.Reset != nil {
		u.Reset()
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

func (in *input) prevWord() int {
	start := in.pos
	for start > 0 && unicode.IsSpace(in.text[start-1]) {
		start--
	}
	for start > 0 && !unicode.IsSpace(in.text[start-1]) {
		start--
	}
	return start
}

func (in *input) nextWord() int {
	end := in.pos
	for end < len(in.text) && unicode.IsSpace(in.text[end]) {
		end++
	}
	for end < len(in.text) && !unicode.IsSpace(in.text[end]) {
		end++
	}
	return end
}

func (in *input) deletePrevWord() {
	start := in.prevWord()
	in.text = slices.Delete(in.text, start, in.pos)
	in.pos = start
}

func (in *input) deleteNextWord() {
	in.text = slices.Delete(in.text, in.pos, in.nextWord())
}

func (in *input) key(key tea.KeyPressMsg) {
	switch key.String() {
	case "left":
		in.pos = max(0, in.pos-1)
	case "right":
		in.pos = min(len(in.text), in.pos+1)
	case "ctrl+left":
		in.pos = in.prevWord()
	case "ctrl+right":
		in.pos = in.nextWord()
	case "home", "ctrl+a":
		in.pos = 0
	case "end", "ctrl+e":
		in.pos = len(in.text)
	case "ctrl+u":
		*in = input{}
	case "ctrl+w", "ctrl+backspace", "alt+backspace":
		in.deletePrevWord()
	case "ctrl+delete":
		in.deleteNextWord()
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

type CommandHint struct {
	Name        string
	Description string
}

type Config struct {
	PickTrigger    string
	FormatPick     func(string) string
	DefaultTrigger string
	FormatDefault  func(string) string
	SkillTrigger   string
	FormatSkill    func(string) string
	Commands       []CommandHint
}

type jobSpan struct {
	start int
	end   int
	id    string
}

type model struct {
	ctx            context.Context
	config         Config
	events         <-chan tea.Msg
	onCycleMode    func()
	questions      []questionMsg
	draft          input
	reply          input
	consent        string
	entries        []Entry
	status         Status
	models         []string
	skills         []Skill
	work           Work
	jobs           []JobView
	selectedJobID  string
	jobCycleSteps  int
	jobScroll      int
	jobBarRow      int
	jobSpans       []jobSpan
	stopping       bool
	started        time.Time
	now            time.Time
	ticking        bool
	picking        bool
	pickingDefault bool
	pickingSkill   bool
	filter         input
	selection      int
	cmdSelection   int
	cmdDismissed   bool
	width          int
	height         int
	scroll         int
	markdown       markdownCache
	quitArmed      bool
	history        []string
	recalled       int
	unsent         input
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
	var cycleMu sync.Mutex
	var cycleFn func()
	done := make(chan error, 1)
	go func() {
		ask := func(prompt Prompt) string { return awaitAnswer(ctx, emit, prompt) }
		ui := UI{
			Emit:     func(e Entry) { emit(entryMsg(e)) },
			Status:   func(s Status) { emit(statusMsg(s)) },
			Models:   func(list []string) { emit(modelsMsg(slices.Clone(list))) },
			Skills:   func(list []Skill) { emit(skillsMsg(slices.Clone(list))) },
			Work:     func(w Work) { emit(workMsg(w)) },
			Activity: func(id, label string, done bool) { emit(activityMsg{id: id, label: label, done: done}) },
			Jobs:     func(list []JobView) { emit(jobsMsg(cloneJobs(list))) },
			BindCycle: func(fn func()) {
				cycleMu.Lock()
				cycleFn = fn
				cycleMu.Unlock()
			},
			Reset: func() { emit(clearMsg{}) },
		}
		err := run(ctx, ask, ui)
		done <- err
		emit(finishedMsg{})
	}()
	onCycle := func() {
		cycleMu.Lock()
		fn := cycleFn
		cycleMu.Unlock()
		if fn != nil {
			fn()
		}
	}
	root, _ := os.Getwd()
	program := tea.NewProgram(&model{ctx: ctx, config: cfg, events: events, onCycleMode: onCycle, width: 80, height: 24, jobBarRow: -1, markdown: markdownCache{root: root}}, tea.WithContext(ctx))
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

func awaitAnswer(ctx context.Context, emit func(tea.Msg), prompt Prompt) string {
	var cancelled <-chan struct{}
	if prompt.Ctx != nil {
		if prompt.Ctx.Err() != nil {
			return ""
		}
		cancelled = prompt.Ctx.Done()
	}
	reply := make(chan string, 1)
	emit(questionMsg{prompt, reply})
	select {
	case answer := <-reply:
		return answer
	case <-cancelled:
		emit(dropQuestionMsg{reply})
		return ""
	case <-ctx.Done():
		return ""
	}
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
			Target:        safeText(msg.Target),
			DefaultTarget: safeText(msg.DefaultTarget),
			Repo:          safeText(msg.Repo),
			Branch:        safeText(msg.Branch),
			State:         safeText(msg.State),
			Mode:          safeText(msg.Mode),
			PendingMode:   safeText(msg.PendingMode),
		}
		return m, m.next()
	case activityMsg:
		m.updateActivity(msg.id, msg.label, msg.done)
		return m, m.next()
	case jobsMsg:
		m.setJobs(msg)
		return m, m.next()
	case clearMsg:
		m.clear()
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
			m.pickingDefault = false
		}
		if m.picking {
			m.selection = max(0, min(m.selection, len(m.matches())-1))
		}
		if m.pickingDefault {
			m.selection = max(0, min(m.selection, len(m.defaultMatches())-1))
		}
		return m, m.next()
	case skillsMsg:
		list := make([]Skill, 0, len(msg))
		for _, item := range msg {
			if name := strings.Join(strings.Fields(safeText(item.Name)), " "); name != "" {
				list = append(list, Skill{
					Name:        name,
					Description: strings.Join(strings.Fields(safeText(item.Description)), " "),
				})
			}
		}
		m.skills = list
		if len(m.skills) == 0 {
			m.pickingSkill = false
		}
		if m.pickingSkill {
			m.selection = max(0, min(m.selection, len(m.skillMatches())-1))
		}
		return m, m.next()
	case workMsg:
		if m.work.Cancel == nil {
			m.started = time.Now()
			m.now = m.started
		}
		m.work = Work{Agent: safeText(msg.Agent), Tool: safeText(msg.Tool), Cancel: msg.Cancel, Workers: msg.Workers}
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
	case dropQuestionMsg:
		m.dropQuestion(msg.reply)
		return m, m.next()
	case questionMsg:
		if msg.prompt.Ctx != nil && msg.prompt.Ctx.Err() != nil {
			return m, m.next()
		}
		msg.prompt.Text = safeText(msg.prompt.Text)
		msg.prompt.Title = safeText(msg.prompt.Title)
		msg.prompt.Action = safeText(msg.prompt.Action)
		msg.prompt.Detail = safeText(msg.prompt.Detail)
		if len(msg.prompt.Options) > 0 {
			opts := make([]SelectOption, len(msg.prompt.Options))
			for i, opt := range msg.prompt.Options {
				opts[i] = SelectOption{
					Label:  safeText(opt.Label),
					Value:  opt.Value,
					Active: opt.Active,
				}
			}
			msg.prompt.Options = opts
		}
		m.questions = append(m.questions, msg)
		if msg.prompt.Kind != Chat {
			m.scroll = 0
			m.selectedJobID = ""
			m.jobCycleSteps = 0
			m.jobScroll = 0
		}
		if msg.prompt.Kind == Select {
			m.picking = false
			m.pickingDefault = false
			m.pickingSkill = false
			if len(m.questions) == 1 {
				m.initSelect()
			}
		}
		return m, m.next()
	case finishedMsg:
		return m, tea.Quit
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelUp:
			m.scrollBy(3)
		case tea.MouseWheelDown:
			m.scrollBy(-3)
		}
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft && m.jobBarRow >= 0 && msg.Y == m.jobBarRow {
			for _, sp := range m.jobSpans {
				if msg.X >= sp.start && msg.X < sp.end {
					if m.selectedJobID == sp.id {
						m.selectedJobID = ""
						m.jobCycleSteps = 0
					} else {
						m.selectedJobID = sp.id
						m.jobCycleSteps = 1
					}
					m.jobScroll = 0
					m.clampScroll()
					break
				}
			}
		}
	case tea.KeyPressMsg:
		return m, m.key(msg)
	case tea.PasteMsg:
		if m.picking || m.pickingDefault || m.pickingSkill || m.selecting() {
			m.filter.insert(strings.ReplaceAll(safeText(msg.Content), "\n", " "))
			m.selection = 0
		} else if !m.permission() {
			editor := m.editor()
			editor.insert(safeInput(msg.Content))
			if editor == &m.draft {
				m.cmdDismissed = false
				m.cmdSelection = 0
			}
		}
	}
	return m, nil
}

func (m *model) key(key tea.KeyPressMsg) tea.Cmd {
	if key.String() == "ctrl+c" {
		return m.interrupt()
	}
	m.quitArmed = false
	switch key.String() {
	case "pgup":
		m.scrollBy(max(1, m.pageStep()))
		return nil
	case "pgdown":
		m.scrollBy(-max(1, m.pageStep()))
		return nil
	}
	if m.permission() {
		switch strings.ToLower(key.String()) {
		case "up":
			m.scrollBy(1)
		case "down":
			m.scrollBy(-1)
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
	if m.selecting() {
		matches := m.selectMatches()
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
			if len(matches) > 0 {
				chosen := matches[m.selection].Value
				m.filter = input{}
				m.selection = 0
				m.answerQuiet(chosen)
			}
		case "esc":
			m.filter = input{}
			m.selection = 0
			m.answerQuiet("")
		default:
			m.filter.key(key)
			m.selection = 0
		}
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
	if m.pickingDefault {
		matches := m.defaultMatches()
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
				m.pickingDefault = false
				command := matches[m.selection].value
				if m.config.FormatDefault != nil {
					command = m.config.FormatDefault(command)
				}
				m.answer(command, RoleUser, command)
			}
		case "esc":
			m.pickingDefault = false
		default:
			m.filter.key(key)
			m.selection = 0
		}
		return nil
	}
	if m.pickingSkill {
		matches := m.skillMatches()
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
				m.pickingSkill = false
				command := matches[m.selection].Name
				if m.config.FormatSkill != nil {
					command = m.config.FormatSkill(command)
				}
				runes := []rune(command)
				m.draft = input{text: runes, pos: len(runes)}
				m.cmdDismissed = false
				m.cmdSelection = 0
			}
		case "esc":
			m.pickingSkill = false
		default:
			m.filter.key(key)
			m.selection = 0
		}
		return nil
	}
	editor := m.editor()
	cmdMatches := m.commandMatches()
	switch key.String() {
	case "shift+tab":
		if !m.question() && m.onCycleMode != nil {
			fn := m.onCycleMode
			return func() tea.Msg {
				fn()
				return nil
			}
		}
	case "esc":
		if len(cmdMatches) > 0 {
			m.cmdDismissed = true
			return nil
		}
		if m.selectedJobIdx() >= 0 {
			m.selectedJobID = ""
			m.jobCycleSteps = 0
			m.jobScroll = 0
			return nil
		}
		if m.cancellable() {
			m.stopping = true
			m.work.Cancel()
		}
	case "f3":
		m.cycleJob()
	case "f2":
		if m.chat() {
			if len(m.models) == 0 {
				m.addEntry(Entry{Role: RoleSystem, Text: "No models available."})
			} else {
				m.pick()
			}
		}
	case "up":
		if len(cmdMatches) > 0 {
			m.cmdSelection = max(0, m.cmdSelection-1)
			return nil
		}
		if m.question() && m.questions[0].prompt.Secret || !moveVertical(editor, m.editorBodyWidth(), -1) {
			if editor == &m.draft && m.selectedJobIdx() < 0 {
				m.recall(1)
			} else {
				m.scrollBy(1)
			}
		}
	case "down":
		if len(cmdMatches) > 0 {
			m.cmdSelection = max(0, min(len(cmdMatches)-1, m.cmdSelection+1))
			return nil
		}
		if m.question() && m.questions[0].prompt.Secret || !moveVertical(editor, m.editorBodyWidth(), 1) {
			if editor == &m.draft && m.selectedJobIdx() < 0 {
				m.recall(-1)
			} else {
				m.scrollBy(-1)
			}
		}
	case "shift+enter", "ctrl+j":
		if !m.question() {
			editor.insert("\n")
			m.cmdDismissed = false
			m.cmdSelection = 0
		}
	case "enter":
		if len(cmdMatches) > 0 {
			idx := max(0, min(m.cmdSelection, len(cmdMatches)-1))
			selected := cmdMatches[idx].Name
			if string(editor.text) != selected {
				editor.text = []rune(selected)
				editor.pos = len(editor.text)
				m.cmdSelection = 0
				return nil
			}
		}
		if len(m.questions) != 0 {
			value := string(editor.text)
			if m.chat() {
				m.remember(value)
			}
			if m.chat() && m.config.PickTrigger != "" && strings.TrimSpace(value) == m.config.PickTrigger && len(m.models) != 0 {
				*editor = input{}
				m.cmdDismissed = false
				m.cmdSelection = 0
				m.pick()
				return nil
			}
			if m.chat() && m.config.DefaultTrigger != "" && strings.TrimSpace(value) == m.config.DefaultTrigger && len(m.models) != 0 {
				*editor = input{}
				m.cmdDismissed = false
				m.cmdSelection = 0
				m.pickDefault()
				return nil
			}
			if m.chat() && m.config.SkillTrigger != "" && strings.TrimSpace(value) == m.config.SkillTrigger && len(m.skills) != 0 {
				*editor = input{}
				m.cmdDismissed = false
				m.cmdSelection = 0
				m.pickSkill()
				return nil
			}
			if !m.chat() || strings.TrimSpace(value) != "" {
				*editor = input{}
				m.cmdDismissed = false
				m.cmdSelection = 0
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
		before := ""
		if editor == &m.draft {
			before = string(editor.text)
		}
		editor.key(key)
		if editor == &m.draft && string(editor.text) != before {
			m.cmdDismissed = false
			m.cmdSelection = 0
		}
	}
	return nil
}

func (m *model) interrupt() tea.Cmd {
	editor := m.editor()
	switch {
	case len(editor.text) != 0:
		*editor = input{}
		m.cmdDismissed = false
		m.cmdSelection = 0
	case m.cancellable():
		m.stopping = true
		m.work.Cancel()
	case m.quitArmed:
		return tea.Quit
	}
	m.quitArmed = true
	return nil
}

func (m *model) remember(prompt string) {
	m.recalled = 0
	if strings.TrimSpace(prompt) == "" || len(m.history) != 0 && m.history[len(m.history)-1] == prompt {
		return
	}
	m.history = append(m.history, prompt)
}

func (m *model) recall(delta int) {
	if m.recalled > 0 && string(m.draft.text) != m.history[len(m.history)-m.recalled] {
		m.recalled = 0
	}
	next := m.recalled + delta
	if next < 0 || next > len(m.history) {
		return
	}
	if m.recalled == 0 {
		m.unsent = m.draft
	}
	m.recalled = next
	if next == 0 {
		m.draft = m.unsent
	} else {
		text := []rune(m.history[len(m.history)-next])
		m.draft = input{text: text, pos: len(text)}
	}
	m.cmdDismissed = true
	m.cmdSelection = 0
}

func (m *model) commandMatches() []CommandHint {
	if !m.chat() || m.picking || m.pickingDefault || m.pickingSkill || m.permission() || m.cmdDismissed || len(m.config.Commands) == 0 {
		return nil
	}
	text := string(m.draft.text)
	if !strings.HasPrefix(text, "/") || strings.ContainsAny(text, " \t\n") {
		return nil
	}
	prefix := strings.ToLower(text)
	var list []CommandHint
	for _, cmd := range m.config.Commands {
		if strings.HasPrefix(strings.ToLower(cmd.Name), prefix) {
			list = append(list, cmd)
		}
	}
	slices.SortFunc(list, func(a, b CommandHint) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return list
}

func (m *model) cancellable() bool {
	return !m.chat() && m.work.Cancel != nil && !m.stopping
}

func (m *model) pick() {
	m.picking = true
	m.pickingDefault = false
	m.pickingSkill = false
	m.filter = input{}
	m.selection = max(0, slices.Index(m.models, m.status.Target))
}

func (m *model) pickDefault() {
	m.pickingDefault = true
	m.picking = false
	m.pickingSkill = false
	m.filter = input{}
	m.selection = 0
	if m.status.DefaultTarget != "" {
		for i, item := range m.defaultMatches() {
			if item.value == m.status.DefaultTarget {
				m.selection = i
				break
			}
		}
	}
}

func (m *model) pickSkill() {
	m.pickingSkill = true
	m.picking = false
	m.pickingDefault = false
	m.filter = input{}
	m.selection = 0
}

func (m *model) initSelect() {
	m.filter = input{}
	m.selection = 0
	for i, opt := range m.questions[0].prompt.Options {
		if opt.Active {
			m.selection = i
			return
		}
	}
}

func (m *model) clear() {
	m.entries = nil
	m.jobs = nil
	m.selectedJobID = ""
	m.jobCycleSteps = 0
	m.jobScroll = 0
	m.scroll = 0
	m.jobBarRow = -1
	m.jobSpans = nil
	m.picking = false
	m.pickingDefault = false
	m.pickingSkill = false
	m.filter = input{}
	m.selection = 0
	m.cmdSelection = 0
	m.cmdDismissed = false
}

const clearDefaultLabel = "(clear default)"

type defaultOption struct {
	label string
	value string
}

func (m *model) defaultMatches() []defaultOption {
	filter := strings.ToLower(strings.TrimSpace(string(m.filter.text)))
	var list []defaultOption
	if m.status.DefaultTarget != "" && strings.Contains(strings.ToLower(clearDefaultLabel), filter) {
		list = append(list, defaultOption{label: clearDefaultLabel, value: "-"})
	}
	for _, item := range m.models {
		if strings.Contains(strings.ToLower(item), filter) {
			list = append(list, defaultOption{label: item, value: item})
		}
	}
	return list
}

func (m *model) selectMatches() []SelectOption {
	if !m.selecting() {
		return nil
	}
	filter := strings.ToLower(strings.TrimSpace(string(m.filter.text)))
	var list []SelectOption
	for _, opt := range m.questions[0].prompt.Options {
		if strings.Contains(strings.ToLower(opt.Label), filter) {
			list = append(list, opt)
		}
	}
	return list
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

func (m *model) skillMatches() []Skill {
	filter := strings.ToLower(strings.TrimSpace(string(m.filter.text)))
	var list []Skill
	for _, item := range m.skills {
		if filter == "" ||
			strings.Contains(strings.ToLower(item.Name), filter) ||
			strings.Contains(strings.ToLower(item.Description), filter) {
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

func (m *model) selecting() bool { return m.kind() == Select }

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
	m.answerQuiet(value)
}

func (m *model) answerQuiet(value string) {
	m.scroll = 0
	m.consent = ""
	m.questions[0].reply <- value
	m.questions = m.questions[1:]
	if m.selecting() {
		m.initSelect()
	}
}

func (m *model) dropQuestion(reply chan string) {
	idx := slices.IndexFunc(m.questions, func(q questionMsg) bool { return q.reply == reply })
	if idx < 0 {
		return
	}
	m.questions = slices.Delete(m.questions, idx, idx+1)
	if idx != 0 {
		return
	}
	m.consent = ""
	m.reply = input{}
	m.filter = input{}
	if m.selecting() {
		m.initSelect()
	}
}

func (m *model) addEntry(e Entry) {
	e.ID = safeText(e.ID)
	e.Title = safeText(e.Title)
	e.Action = safeText(e.Action)
	e.Text = safeText(e.Text)
	if e.Title == "" && e.Action == "" && e.Text == "" {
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

func (m *model) updateActivity(id, label string, done bool) {
	id = safeText(id)
	label = safeText(label)
	if id != "" {
		for i := len(m.entries) - 1; i >= 0; i-- {
			if m.entries[i].Role == RoleActivity && !m.entries[i].Done && m.entries[i].ID == id {
				before := 0
				if m.scroll > 0 {
					before = len(m.rows())
				}
				m.entries[i].Done = done
				if label != "" {
					m.entries[i].Title = label
				}
				if m.scroll > 0 {
					m.scroll += max(0, len(m.rows())-before)
				}
				return
			}
		}
	}
	if label == "" {
		return
	}
	m.addEntry(Entry{Role: RoleActivity, ID: id, Title: label, Done: done})
}

func cloneJobs(jobs []JobView) []JobView {
	out := make([]JobView, len(jobs))
	for i, j := range jobs {
		j.Denied = slices.Clone(j.Denied)
		j.Activity = slices.Clone(j.Activity)
		j.ConflictFiles = slices.Clone(j.ConflictFiles)
		out[i] = j
	}
	return out
}

func (m *model) setJobs(jobs []JobView) {
	sanitized := make([]JobView, len(jobs))
	for i, j := range jobs {
		denied := make([]string, len(j.Denied))
		for k, d := range j.Denied {
			denied[k] = safeText(d)
		}
		activity := make([]JobActivity, len(j.Activity))
		for k, act := range j.Activity {
			activity[k] = JobActivity{
				ID:    safeText(act.ID),
				Label: safeText(act.Label),
				Done:  act.Done,
			}
		}
		conflicts := make([]string, len(j.ConflictFiles))
		for k, file := range j.ConflictFiles {
			conflicts[k] = safeText(file)
		}
		sanitized[i] = JobView{
			ID:       safeText(j.ID),
			Target:   safeText(j.Target),
			State:    safeText(j.State),
			Observed: safeText(j.Observed),
			Result:   safeText(j.Result),
			Error:    safeText(j.Error),
			Denied:   denied,
			Activity: activity,

			Access:        safeText(j.Access),
			ConflictFiles: conflicts,
			WorktreePath:  safeText(j.WorktreePath),
			PatchPath:     safeText(j.PatchPath),
		}
	}
	m.jobs = sanitized
	if m.selectedJobID != "" && m.selectedJobIdx() < 0 {
		m.selectedJobID = ""
		m.jobCycleSteps = 0
		m.jobScroll = 0
	}
	if m.selectedJobIdx() >= 0 {
		m.clampScroll()
	}
}

func (m *model) selectedJobIdx() int {
	if m.selectedJobID == "" {
		return -1
	}
	for i, j := range m.jobs {
		if j.ID == m.selectedJobID {
			return i
		}
	}
	return -1
}

func (m *model) cycleJob() {
	if len(m.jobs) == 0 {
		return
	}
	cur := m.selectedJobIdx()
	if cur < 0 {
		target := len(m.jobs) - 1
		for i := len(m.jobs) - 1; i >= 0; i-- {
			if m.jobs[i].State == "running" {
				target = i
				break
			}
		}
		m.selectedJobID = m.jobs[target].ID
		m.jobCycleSteps = 1
		m.jobScroll = 0
		m.clampScroll()
		return
	}
	if m.jobCycleSteps >= len(m.jobs) {
		m.selectedJobID = ""
		m.jobCycleSteps = 0
		m.jobScroll = 0
		return
	}
	next := (cur + 1) % len(m.jobs)
	m.selectedJobID = m.jobs[next].ID
	m.jobCycleSteps++
	m.jobScroll = 0
	m.clampScroll()
}

func (m *model) scrollBy(delta int) {
	if m.selectedJobIdx() >= 0 {
		m.jobScroll -= delta
	} else {
		m.scroll += delta
	}
	m.clampScroll()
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

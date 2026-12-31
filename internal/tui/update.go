package tui

import (
	"slices"
	"strings"
	"time"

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

type dropQueuedMsg int

type tickMsg time.Time

type finishedMsg struct{}

type questionMsg struct {
	prompt Prompt
	reply  chan string
}

type dropQuestionMsg struct{ reply chan string }

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(now time.Time) tea.Msg { return tickMsg(now) })
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.sidebarWidth(m.width, m.height) == 0 {
			m.unfocusSidebar()
		} else {
			m.clampSidebarScroll()
		}
		m.clampScroll()
		if m.diff != nil {
			m.clampDiff()
		}
	case openDiffMsg:
		m.unfocusSidebar()
		m.diff = newDiffView(msg)
		return m, m.next()
	case closeDiffMsg:
		if m.diff != nil && m.diff.closed == msg.closed {
			m.closeDiff()
		}
		return m, m.next()
	case entryMsg:
		m.addEntry(Entry(msg))
		return m, m.next()
	case statusMsg:
		m.setStatus(msg)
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
	case dropQueuedMsg:
		m.dropQueued(int(msg))
		return m, m.next()
	case modelsMsg:
		m.setModels(msg)
		return m, m.next()
	case skillsMsg:
		m.setSkills(msg)
		return m, m.next()
	case workMsg:
		return m, m.setWork(msg)
	case tickMsg:
		return m, m.onTick(msg)
	case dropQuestionMsg:
		m.dropQuestion(msg.reply)
		return m, m.next()
	case questionMsg:
		m.addQuestion(msg)
		return m, m.next()
	case finishedMsg:
		return m, tea.Quit
	case tea.MouseWheelMsg:
		if m.viewingDiff() {
			m.diffWheel(msg)
		} else {
			m.wheel(msg)
		}
	case tea.MouseClickMsg:
		if !m.viewingDiff() {
			m.click(msg)
		}
	case tea.KeyPressMsg:
		return m, m.key(msg)
	case tea.PasteMsg:
		m.paste(msg.Content)
	}
	return m, nil
}

func (m *model) setStatus(msg statusMsg) {
	previousRoutes := m.status.Routes
	m.status = Status{
		Target:        singleLine(msg.Target),
		DefaultTarget: singleLine(msg.DefaultTarget),
		Repo:          singleLine(msg.Repo),
		Branch:        singleLine(msg.Branch),
		State:         singleLine(msg.State),
		Loading:       singleLine(msg.Loading),
		Mode:          singleLine(msg.Mode),
		PendingMode:   singleLine(msg.PendingMode),
		Context:       msg.Context,
		Quota:         safeQuota(msg.Quota),
		Changes:       safeChanges(msg.Changes),
		Routes:        safeRoutes(msg.Routes),
		Effort:        singleLine(msg.Effort),
		WorkMode:      singleLine(msg.WorkMode),
	}
	m.refreshSidebar(previousRoutes)
	if m.picker == pickerDefault {
		m.selection = max(0, min(m.selection, len(m.defaultMatches())-1))
	}
}

func safeQuota(groups []QuotaGroup) []QuotaGroup {
	clean := slices.Clone(groups)
	for i, group := range clean {
		windows := slices.Clone(group.Windows)
		for j, window := range windows {
			windows[j].Label, windows[j].Resets = singleLine(window.Label), singleLine(window.Resets)
			windows[j].ResetsShort = singleLine(window.ResetsShort)
		}
		clean[i] = QuotaGroup{Name: singleLine(group.Name), Windows: windows}
	}
	return clean
}

func safeChanges(changes ChangesStatus) ChangesStatus {
	changes.Entries = slices.Clone(changes.Entries)
	for i, entry := range changes.Entries {
		changes.Entries[i].Path, changes.Entries[i].Status = singleLine(entry.Path), singleLine(entry.Status)
	}
	return changes
}

func safeRoutes(routes []RouteStatus) []RouteStatus {
	clean := slices.Clone(routes)
	for i, route := range clean {
		clean[i] = RouteStatus{Role: singleLine(route.Role), Target: singleLine(route.Target), Effort: singleLine(route.Effort), DisplayName: singleLine(route.DisplayName), Active: route.Active}
	}
	return clean
}

func singleLine(text string) string {
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\r' || r == '\n' })
	return safeText(strings.Join(lines, " "))
}

func (m *model) setModels(msg modelsMsg) {
	list := make([]string, 0, len(msg))
	for _, item := range msg {
		if clean := strings.TrimSpace(safeText(item)); clean != "" {
			list = append(list, clean)
		}
	}
	m.models = list
	if len(m.models) == 0 && m.picker != pickerSkill {
		m.picker = pickerNone
	}
	if m.picker == pickerModel {
		m.selection = max(0, min(m.selection, len(m.matches())-1))
	}
	if m.picker == pickerDefault {
		m.selection = max(0, min(m.selection, len(m.defaultMatches())-1))
	}
}

func (m *model) setSkills(msg skillsMsg) {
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
	if len(m.skills) == 0 && m.picker == pickerSkill {
		m.picker = pickerNone
	}
	if m.picker == pickerSkill {
		m.selection = max(0, min(m.selection, len(m.skillMatches())-1))
	}
}

func (m *model) setWork(msg workMsg) tea.Cmd {
	if m.work.Cancel == nil {
		m.started = time.Now()
		m.now = m.started
	}
	m.work = Work{Agent: safeText(msg.Agent), Tool: safeText(msg.Tool), Cancel: msg.Cancel, Workers: msg.Workers, CancelFirst: msg.CancelFirst}
	m.stopping = m.stopping && m.work.Cancel != nil
	if m.work.Cancel != nil && !m.ticking {
		m.ticking = true
		return tea.Batch(m.next(), tick())
	}
	return m.next()
}

func (m *model) onTick(msg tickMsg) tea.Cmd {
	m.now = time.Time(msg)
	m.ticking = m.work.Cancel != nil
	if m.ticking {
		return tick()
	}
	return nil
}

func (m *model) wheel(msg tea.MouseWheelMsg) {
	if m.sidebarColumn(msg.X) {
		m.sidebarWheel(msg.Button)
		return
	}
	switch msg.Button {
	case tea.MouseWheelUp:
		m.scrollBy(3)
	case tea.MouseWheelDown:
		m.scrollBy(-3)
	}
}

func (m *model) paste(content string) {
	if m.viewingDiff() || m.sidebarFocused() {
		return
	}
	if m.picker != pickerNone || m.selecting() {
		m.filter.insert(strings.ReplaceAll(safeText(content), "\n", " "))
		m.selection = 0
	} else if !m.permission() {
		editor := m.editor()
		editor.insert(safeInput(content))
		if editor == &m.draft {
			m.resetCommands()
		}
	}
}

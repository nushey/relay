package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

type entryMsg Entry

type statusMsg Status

type modelsMsg []string

type skillsMsg []Skill

type workMsg Work

type stepMsg Step

type jobsMsg []JobView

type clearMsg struct{}

type tickMsg time.Time

type finishedMsg struct{}

type questionMsg struct {
	prompt Prompt
	reply  chan string
}

type dropQuestionMsg struct{ reply chan string }

const beatEvery = 500 * time.Millisecond

func tick() tea.Cmd {
	return tea.Tick(beatEvery, func(now time.Time) tea.Msg { return tickMsg(now) })
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampScroll()
		if m.diff != nil {
			m.clampDiff()
		}
	case openDiffMsg:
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
		return m, tea.Batch(m.next(), m.startTicking())
	case stepMsg:
		m.updateStep(Step(msg))
		return m, m.next()
	case jobsMsg:
		m.setJobs(msg)
		return m, m.next()
	case clearMsg:
		m.clear()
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
		return m, tea.Batch(m.next(), m.addQuestion(msg))
	case finishedMsg:
		return m, tea.Quit
	case tea.FocusMsg:
		m.away = false
	case tea.BlurMsg:
		m.away = true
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
	quotas := make(map[string]Quota, len(msg.Quotas))
	for provider, quota := range msg.Quotas {
		quotas[provider] = Quota{Left: oneLine(quota.Left), Low: quota.Low}
	}
	m.status = Status{
		Target:        safeText(msg.Target),
		DefaultTarget: safeText(msg.DefaultTarget),
		Repo:          safeText(msg.Repo),
		Branch:        safeText(msg.Branch),
		State:         safeText(msg.State),
		Loading:       safeText(msg.Loading),
		Mode:          safeText(msg.Mode),
		PendingMode:   safeText(msg.PendingMode),
		Context:       safeText(msg.Context),
		ContextHigh:   msg.ContextHigh,
		Quota:         safeText(msg.Quota),
		QuotaShort:    safeText(msg.QuotaShort),
		QuotaLow:      msg.QuotaLow,
		Quotas:        quotas,
		Effort:        safeText(msg.Effort),
	}
}

func (m *model) setModels(msg modelsMsg) {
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
	if len(m.skills) == 0 {
		m.pickingSkill = false
	}
	if m.pickingSkill {
		m.selection = max(0, min(m.selection, len(m.skillMatches())-1))
	}
}

func (m *model) setWork(msg workMsg) tea.Cmd {
	wasWorking := m.work.Cancel != nil
	if m.work.Cancel == nil {
		m.started = time.Now()
		m.now = m.started
	}
	m.work = Work{Agent: safeText(msg.Agent), Tool: safeText(msg.Tool), Cancel: msg.Cancel, Workers: msg.Workers}
	m.stopping = m.stopping && m.work.Cancel != nil
	var done tea.Cmd
	if wasWorking && m.work.Cancel == nil {
		done = m.notify("Turn finished")
	}
	return tea.Batch(m.next(), m.startTicking(), done)
}

func (m *model) busy() bool { return m.work.Cancel != nil || m.status.Loading != "" }

func (m *model) startTicking() tea.Cmd {
	if m.ticking || !m.busy() {
		return nil
	}
	m.ticking = true
	return tick()
}

func (m *model) onTick(msg tickMsg) tea.Cmd {
	m.now = time.Time(msg)
	m.beat++
	m.ticking = false
	return m.startTicking()
}

func (m *model) wheel(msg tea.MouseWheelMsg) {
	switch msg.Button {
	case tea.MouseWheelUp:
		m.scrollBy(3)
	case tea.MouseWheelDown:
		m.scrollBy(-3)
	}
}

func (m *model) paste(content string) {
	if m.viewingDiff() {
		return
	}
	if m.picking || m.pickingDefault || m.pickingSkill || m.selecting() {
		m.filter.insert(strings.ReplaceAll(safeText(content), "\n", " "))
		m.selection = 0
	} else if !m.permission() {
		editor := m.editor()
		editor.insert(safeInput(content))
		if editor == &m.draft {
			m.cmdDismissed = false
			m.cmdSelection = 0
		}
	}
}

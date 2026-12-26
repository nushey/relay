package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
)

type model struct {
	ctx            context.Context
	config         Config
	events         <-chan tea.Msg
	onCycleMode    func()
	questions      []questionMsg
	draft          input
	reply          input
	consent        string
	consentScroll  int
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
	diff           *diffView
}

func (m *model) elapsed() string {
	return max(0, m.now.Sub(m.started)).Truncate(time.Second).String()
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

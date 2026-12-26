package tui

import (
	"context"
	"fmt"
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
	entries        []Entry
	status         Status
	models         []string
	skills         []Skill
	work           Work
	jobs           []JobView
	selectedJobID  string
	jobCycleSteps  int
	jobScroll      int
	jobRow         int
	jobIDs         []string
	stopping       bool
	started        time.Time
	now            time.Time
	ticking        bool
	beat           int
	allSteps       bool
	detailTop      int
	detailPage     int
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
	away           bool
	history        []string
	recalled       int
	unsent         input
	diff           *diffView
}

func (m *model) elapsed() string {
	seconds := int(max(0, m.now.Sub(m.started)).Seconds())
	switch {
	case seconds < 60:
		return fmt.Sprintf("%ds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%dm %ds", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%dh %dm", seconds/3600, seconds/60%60)
}

func (m *model) clear() {
	m.entries = nil
	m.jobs = nil
	m.selectedJobID = ""
	m.jobCycleSteps = 0
	m.jobScroll = 0
	m.scroll = 0
	m.jobRow = -1
	m.jobIDs = nil
	m.picking = false
	m.pickingDefault = false
	m.pickingSkill = false
	m.filter = input{}
	m.selection = 0
	m.cmdSelection = 0
	m.cmdDismissed = false
}

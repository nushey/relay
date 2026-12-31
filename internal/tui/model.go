package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
)

type pickerMode int

const (
	pickerNone pickerMode = iota
	pickerModel
	pickerDefault
	pickerSkill
)

type model struct {
	ctx              context.Context
	config           Config
	events           <-chan tea.Msg
	onCycleMode      func()
	onToggleWorkMode func() (publish func())
	onCommand        func(text string, mark int) (run func())
	questions        []questionMsg
	draft            input
	reply            input
	consent          string
	consentScroll    int
	entries          []Entry
	status           Status
	models           []string
	skills           []Skill
	work             Work
	jobs             []JobView
	selectedJobID    string
	jobCycleSteps    int
	jobScroll        int
	jobBarRow        int
	jobSpans         []jobSpan
	stopping         bool
	started          time.Time
	now              time.Time
	ticking          bool
	picker           pickerMode
	filter           input
	selection        int
	cmdSelection     int
	cmdDismissed     bool
	width            int
	height           int
	sidebarHidden    bool
	sidebar          sidebarState
	scroll           int
	markdown         markdownCache
	quitArmed        bool
	history          []string
	recalled         int
	unsent           input
	queue            []queuedMessage
	queued           int
	diff             *diffView
}

func (m *model) elapsed() string {
	return max(0, m.now.Sub(m.started)).Truncate(time.Second).String()
}

func (m *model) clear() {
	m.entries = nil
	m.jobs = nil
	m.clearJobSelection()
	m.scroll = 0
	m.jobBarRow = -1
	m.jobSpans = nil
	m.picker = pickerNone
	m.filter = input{}
	m.selection = 0
	m.resetCommands()
}

func (m *model) resetCommands() {
	m.cmdDismissed = false
	m.cmdSelection = 0
}

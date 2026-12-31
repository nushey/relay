package app

import (
	"context"
	"sync"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

type app struct {
	prompter      prompter
	activity      activity
	limits        limits
	conversation  conversation
	modes         modes
	ui            tui.UI
	repo          string
	branch        string
	workTree      tui.ChangesStatus
	store         *session.Store
	coord         *session.Coordinator
	skills        map[string][]harness.Skill
	unavailable   map[string]registry.Unavailable
	statusMu      sync.Mutex
	publishMu     sync.Mutex
	running       sync.Map
	changes       pending
	options       harness.Options
	defaultTarget string
	defaultEffort string
	loading       string
	principal     func(context.Context, string, string, string) (harness.Agent, error)
	subagent      func(context.Context, harness.Options, string, string, string) (harness.Agent, error)
	discoverAll   func(context.Context) registry.Discovery
	usage         func(context.Context, []string) []harness.ProviderUsage

	recoveryPending bool
	holdQueue       bool
	holdChanged     bool
	quitting        bool
}

func newApp(store *session.Store, ask func(tui.Prompt) string, ui tui.UI) *app {
	a := &app{store: store, ui: ui}
	a.prompter = prompter{ask: ask, ui: ui, agent: a.activity.agent, deny: a.denyJob, slot: make(chan struct{}, 1)}
	a.activity = activity{ui: ui, jobs: a.conversation.jobs}
	a.conversation.load(session.History{})
	closing, stopOpens := context.WithCancel(context.Background())
	a.modes = modes{
		closing: closing, stopOpens: stopOpens,
		store: store, conversation: &a.conversation, openThread: a.openThread, reopen: a.reopen, saveSession: a.saveStarted,
		status: a.updateStatus, system: a.system, fail: a.fail, showWorkers: a.activity.setWorkers,
	}
	return a
}

func (a *app) save() error {
	return a.conversation.save(a.store, a.coord)
}

func (a *app) saveStarted() error {
	if a.conversation.id() == "" {
		return nil
	}
	return a.save()
}

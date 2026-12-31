package app

import (
	"cmp"
	"context"
	"crypto/rand"
	"slices"
	"sync"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
)

type conversation struct {
	saveMu       sync.Mutex
	stateMu      sync.Mutex
	history      session.History
	chat         string
	agent        harness.Agent
	prompts      context.Context
	release      context.CancelFunc
	agentMode    harness.Mode
	fresh        bool
	unproven     bool
	measured     string
	usage        harness.ContextUsage
	switching    bool
	workModeRev  int
	savedModeRev int
}

func (c *conversation) load(h session.History) {
	h.WorkMode = session.NormalizeWorkMode(string(h.WorkMode))
	c.stateMu.Lock()
	c.history, c.chat = h, rand.Text()
	c.workModeRev, c.savedModeRev = 0, 0
	c.stateMu.Unlock()
}

func (c *conversation) Active() session.ActiveHistory {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	active := session.ActiveHistory{Chat: c.chat, History: c.snapshotLocked()}
	if c.agent != nil {
		active.NativeID = c.agent.ID()
	}
	return active
}

func (c *conversation) snapshot() session.History {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.snapshotLocked()
}

func (c *conversation) snapshotLocked() session.History {
	h := c.history
	h.Entries = slices.Clone(h.Entries)
	h.Goals = slices.Clone(h.Goals)
	h.Jobs = slices.Clone(h.Jobs)
	return h
}

func (c *conversation) checkpoint() (restore func()) {
	before := c.snapshot()
	return func() {
		c.stateMu.Lock()
		defer c.stateMu.Unlock()
		for i, entry := range before.Entries {
			c.history.Entries[i].Cancelled = entry.Cancelled
		}
		c.history.Jobs = before.Jobs
		c.history.Paused, c.history.PausedJobs, c.history.Batch = before.Paused, before.PausedJobs, before.Batch
		c.history.Principal, c.history.Handoff = before.Principal, before.Handoff
	}
}

func (c *conversation) cancelRequest() {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for i := len(c.history.Entries) - 1; i >= 0; i-- {
		if c.history.Entries[i].Request() {
			c.history.Entries[i].Cancelled = true
			return
		}
	}
}

func (c *conversation) save(store *session.Store, coord *session.Coordinator) error {
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	c.stateMu.Lock()
	c.refreshNativeIDLocked()
	state := coord.Snapshot()
	if c.history.ID == "" {
		c.history.ID = rand.Text()
	}
	c.history.Paused, c.history.PausedJobs, c.history.Batch = state.Paused, state.PausedJobs, state.Batch
	c.history.Principal, c.history.Handoff = state.Principal, state.Handoff
	saved, rev := c.snapshotLocked(), c.workModeRev
	c.stateMu.Unlock()
	for i, job := range saved.Jobs {
		if current, ok := state.Jobs[job.ID]; ok {
			saved.Jobs[i] = current
		}
	}
	if err := store.Save(&saved); err != nil {
		return err
	}
	c.stateMu.Lock()
	c.savedModeRev = rev
	c.stateMu.Unlock()
	return nil
}

func (c *conversation) id() string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.history.ID
}

func (c *conversation) target() string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return formatTarget(c.history.Harness, c.history.Model, c.history.Observed)
}

func (c *conversation) attempt(actions []session.Activity) session.Attempt {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return session.Attempt{Harness: c.history.Harness, Model: cmp.Or(c.history.Model, c.history.Observed), Activity: actions}
}

func (c *conversation) setTarget(name, model string) {
	c.stateMu.Lock()
	c.history.Harness, c.history.Model = name, model
	c.stateMu.Unlock()
}

func (c *conversation) workMode() session.WorkMode {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return session.NormalizeWorkMode(string(c.history.WorkMode))
}

func (c *conversation) setWorkMode(mode session.WorkMode) (chat string, ok bool) {
	return c.changeWorkMode(func(session.WorkMode) session.WorkMode { return mode })
}

func (c *conversation) workModeDirty() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.workModeRev != c.savedModeRev
}

func (c *conversation) toggleWorkMode() (chat string, ok bool) {
	return c.changeWorkMode(func(current session.WorkMode) session.WorkMode {
		if current == session.WorkModePlan {
			return session.WorkModeCode
		}
		return session.WorkModePlan
	})
}

func (c *conversation) changeWorkMode(next func(session.WorkMode) session.WorkMode) (chat string, ok bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.switching {
		return "", false
	}
	c.history.WorkMode = next(c.history.WorkMode)
	c.workModeRev++
	return c.chat, true
}

func (c *conversation) transition() (done func()) {
	c.setSwitching(true)
	return func() { c.setSwitching(false) }
}

func (c *conversation) setSwitching(switching bool) {
	c.stateMu.Lock()
	c.switching = switching
	c.stateMu.Unlock()
}

func (c *conversation) holds(chat string) bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.chat == chat
}

func (c *conversation) effort() string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.history.Effort
}

func (c *conversation) setEffort(effort string) {
	c.stateMu.Lock()
	c.history.Effort = effort
	c.stateMu.Unlock()
}

func (c *conversation) effectiveEffort() string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.history.Effort == "" && c.agent != nil {
		return c.agent.Effort()
	}
	return c.history.Effort
}

func (c *conversation) active() (string, harness.Agent) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.history.Harness, c.agent
}

func (c *conversation) launched() (harness.Agent, harness.Mode) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.agent, c.agentMode
}

func (c *conversation) thread() (name, model, resume string, unproven bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.refreshNativeIDLocked()
	resume = c.history.NativeID
	if c.fresh {
		resume = ""
	}
	return c.history.Harness, c.history.Model, resume, c.unproven
}

func (c *conversation) refreshNativeIDLocked() {
	if c.agent != nil {
		c.history.NativeID = c.agent.ID()
	}
}

func (c *conversation) swap(agent harness.Agent, release context.CancelFunc, name, model, effort string, mode harness.Mode, fresh bool) {
	c.stateMu.Lock()
	prev, prevRelease := c.agent, c.release
	c.agent, c.release, c.agentMode, c.fresh, c.unproven = agent, release, mode, fresh, fresh
	c.history.Harness, c.history.Model, c.history.Effort, c.history.NativeID, c.history.Observed = name, model, effort, agent.ID(), agent.Model()
	c.stateMu.Unlock()
	closeAgent(prev, prevRelease)
}

func closeAgent(agent harness.Agent, release context.CancelFunc) {
	if agent != nil {
		agent.Close()
	}
	if release != nil {
		release()
	}
}

func (c *conversation) setAgentMode(agent harness.Agent, mode harness.Mode) bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.agent != agent {
		return false
	}
	c.agentMode = mode
	return true
}

func (c *conversation) stop() (reopen bool) {
	c.stateMu.Lock()
	agent, release := c.agent, c.release
	c.release = nil
	reopen = agent != nil || c.history.NativeID != "" || c.history.ID == ""
	c.stateMu.Unlock()
	closeAgent(agent, release)
	return reopen
}

func (c *conversation) close() {
	c.stateMu.Lock()
	prev, release := c.agent, c.release
	c.agent, c.release, c.agentMode, c.fresh, c.unproven = nil, nil, "", false, false
	c.measured, c.usage = "", harness.ContextUsage{}
	c.stateMu.Unlock()
	closeAgent(prev, release)
}

func (c *conversation) contextUsage() (thread string, usage harness.ContextUsage) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.agent == nil {
		return "", harness.ContextUsage{}
	}
	thread = c.history.Harness + "/" + c.agent.ID()
	if usage = c.agent.Context(); usage.Used > 0 {
		c.measured, c.usage = thread, usage
	} else if thread == c.measured {
		usage = c.usage
	}
	return thread, usage
}

func (c *conversation) turn(ctx context.Context, agent harness.Agent, input string) (string, error) {
	prompts, endPrompts := context.WithCancel(ctx)
	defer endPrompts()
	c.stateMu.Lock()
	c.fresh, c.prompts = false, prompts
	c.stateMu.Unlock()
	text, err := agent.Turn(ctx, input)
	c.stateMu.Lock()
	c.unproven = c.unproven && err != nil
	c.stateMu.Unlock()
	return text, err
}

func (c *conversation) promptCtx() context.Context {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.prompts
}

func (c *conversation) observe() (name, model string, changed bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.agent == nil {
		return "", "", false
	}
	model = c.agent.Model()
	if model == "" || model == c.history.Observed {
		return "", "", false
	}
	c.history.Observed = model
	return c.history.Harness, model, true
}

func (c *conversation) addInput(text string, goal bool) {
	c.stateMu.Lock()
	if goal {
		c.history.Goals = append(c.history.Goals, text)
	}
	c.history.Entries = append(c.history.Entries, session.Entry{Role: session.RoleUser, Text: text})
	c.stateMu.Unlock()
}

func (c *conversation) addEntry(entry session.Entry) {
	c.stateMu.Lock()
	c.history.Entries = append(c.history.Entries, entry)
	c.stateMu.Unlock()
}

func (c *conversation) jobs() []session.Job {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return slices.Clone(c.history.Jobs)
}

func (c *conversation) record(job session.Job) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.recordLocked(job)
}

func (c *conversation) refresh(coord *session.Coordinator, id string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if job, err := coord.Lookup(id); err == nil {
		c.recordLocked(job)
	}
}

func (c *conversation) recordLocked(job session.Job) {
	for i := range c.history.Jobs {
		if c.history.Jobs[i].ID == job.ID {
			c.history.Jobs[i] = job
			return
		}
	}
	c.history.Jobs = append(c.history.Jobs, job)
}

func (c *conversation) amend(coord *session.Coordinator, job session.Job) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	coord.Amend(job)
	c.recordLocked(job)
}

func (c *conversation) dropWorktree(coord *session.Coordinator, dir string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for i := range c.history.Jobs {
		if c.history.Jobs[i].WorktreePath == dir {
			c.history.Jobs[i].WorktreePath = ""
			coord.SetWorktree(c.history.Jobs[i].ID, "")
		}
	}
}

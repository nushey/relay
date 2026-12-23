package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/nushey/relay/internal/bridge"
	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const instructions = "For delegation, use only the Relay MCP server's list_models and delegate tools, including when a skill requests native delegation. Choose harness and model from list_models, or honor a user-specified target exactly. Never launch background work. To run work in parallel, queue up to 8 delegations in one turn. Set access to \"read\" for tasks that must not modify files (reviews, research, investigation) and \"write\" otherwise: read delegations run in parallel in the shared tree. Several write delegations, alone or mixed with reads, also run in parallel, each in an isolated Git worktree that Relay merges back after the batch; give them independent tasks. A conflicting or unmergeable job keeps its worktree, reported by agent_result as worktree_path and conflict_files. Outside Git or on Git older than 2.38, a write delegation must be queued alone. After queueing, end the turn immediately without editing, polling, or executing further tools. Relay runs the batch and returns every ID and state in this thread; read agent_result for each and report the outcomes or ask the user when a decision or approval is needed.\n\n"

const principalPaused = "Orchestrator paused on quota. Use /retry to resend the pending input on the same thread, or /model CLI/model to continue on a new thread."
const turnCancelled = "Turn cancelled."
const delegatePaused = "Delegation paused on quota. Choose a target with /retry CLI/model, or retry one job with /retry <job-id> CLI/model."

type app struct {
	prompter      prompter
	activity      activity
	conversation  conversation
	ui            tui.UI
	repo          string
	branch        string
	store         *session.Store
	coord         *session.Coordinator
	skills        map[string][]harness.Skill
	activeWorkers map[string]*workerSlot
	turn          context.Context
	liveModeMu    sync.Mutex
	stateMu       sync.Mutex
	inTurn        bool
	pendingMode   harness.Mode
	options       harness.Options
	defaultTarget string
	principal     func(context.Context, string, string, string) (harness.Agent, error)
	subagent      func(context.Context, harness.Options, string, string, string) (harness.Agent, error)
	usage         func(context.Context, []string) []harness.ProviderUsage
}

type workerSlot struct {
	label string
	mode  harness.Mode
	agent harness.Agent
}

func newApp(store *session.Store, ask func(tui.Prompt) string, ui tui.UI) *app {
	a := &app{store: store, ui: ui}
	a.prompter = prompter{ask: ask, ui: ui, turn: a.turnCtx, cancelled: a.cancelled, agent: a.activity.agent, deny: a.denyJob}
	a.activity = activity{ui: ui, jobs: a.conversation.jobs}
	a.conversation.load(session.History{})
	return a
}

func Run(ctx context.Context, args []string, ask func(tui.Prompt) string, ui tui.UI) error {
	store, err := session.OpenStore(ctx)
	if err != nil {
		return err
	}
	release, err := store.Lock()
	if err != nil {
		return err
	}
	defer release()
	a := newApp(store, ask, ui)
	a.repo, a.branch = repoName(ctx), changes.Branch(ctx)
	a.options.Mode = a.loadMode()
	a.updateStatus()
	if len(args) > 1 {
		return errors.New("usage: relay [resume | CLI/model]")
	}
	var requestedTarget string
	if len(args) == 1 && args[0] == "resume" {
		sessions, skipped, err := store.List()
		if err != nil {
			return err
		}
		for _, path := range skipped {
			a.fail("Warning: skipped unreadable session file " + path)
		}
		if len(sessions) == 0 {
			if len(skipped) != 0 {
				return errors.New("no readable sessions in this project; skipped " + strings.Join(skipped, ", "))
			}
			return errors.New("no saved sessions in this project")
		}
		id := ask(tui.Prompt{Kind: tui.Select, Text: "Resume session", Options: sessionOptions(sessions, "")})
		if ctx.Err() != nil || id == "" {
			return nil
		}
		idx := slices.IndexFunc(sessions, func(h session.History) bool { return h.ID == id })
		if idx < 0 {
			return errors.New("invalid session")
		}
		selected := sessions[idx]
		a.recoverWorktrees(&selected)
		interrupted := markInterrupted(&selected)
		if interrupted > 0 {
			if err := store.Save(&selected); err != nil {
				return err
			}
		}
		a.conversation.load(selected)
		a.replayHistory(selected.Entries, interrupted)
		a.activity.publish()
	} else if len(args) == 1 {
		requestedTarget = args[0]
	}
	a.system("Discovering sessions and models…")
	discovery := registry.DiscoverAll(ctx)
	models, aliases, unavailable := discovery.Models, discovery.Aliases, discovery.Unavailable
	a.skills = discovery.Skills
	for _, name := range slices.Sorted(maps.Keys(unavailable)) {
		a.fail(name + " unavailable · " + unavailable[name])
	}
	if len(models) == 0 {
		if a.conversation.id() != "" {
			ask(tui.Prompt{Kind: tui.Question, Text: "No CLI available. Press Enter to close history."})
			return nil
		}
		return errors.New("no authenticated CLI with available models")
	}
	a.coord = session.New(models)
	a.coord.Aliases = aliases
	restored := a.conversation.snapshot()
	a.coord.Restore(&restored)
	a.prepareWorktrees(ctx)
	a.publishModels()
	a.resolveStartupTarget(requestedTarget)
	path, err := os.Executable()
	if err != nil {
		return err
	}
	channel, stop, err := bridge.Listen(a.coord)
	if err != nil {
		return err
	}
	defer stop()
	a.options = harness.Options{Mode: a.options.Mode, Executable: path, Endpoint: channel.Endpoint, Secret: channel.Secret, GrantRoot: projectRoot(ctx), Host: orchestratorHost{a}}
	a.openSession(ctx)
	defer a.conversation.close()
	a.updateStatus()
	a.publishSkills()
	a.system(help)
	if a.coord.Principal != nil {
		a.system(principalPaused)
	} else if a.coord.Paused != nil {
		a.system(delegatePaused)
	}
	a.ui.SetCycleMode(func() { a.cycleMode(ctx) })
	for ctx.Err() == nil {
		text := strings.TrimSpace(ask(tui.Prompt{Kind: tui.Chat, Text: "> "}))
		if strings.HasPrefix(text+" ", "/exit ") || ctx.Err() != nil {
			return nil
		}
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, "/") {
			handled, err := a.command(ctx, text)
			if err != nil {
				if !handled {
					return err
				}
				a.fail(err.Error())
				continue
			}
			if handled {
				continue
			}
		}
		if _, agent := a.conversation.active(); agent == nil && !(strings.HasPrefix(text, "/retry ") && a.coord.Paused != nil) {
			a.system("Use /model CLI/model")
			continue
		}
		if err := a.chat(ctx, text); err != nil {
			return err
		}
	}
	return nil
}

func repoName(ctx context.Context) string {
	if root, err := changes.Root(ctx); err == nil && root != "" {
		return filepath.Base(root)
	}
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		return filepath.Base(cwd)
	}
	return ""
}

func formatTarget(harnessName, model, observed string) string {
	if observed != "" {
		model = observed
	}
	if harnessName == "" {
		return ""
	}
	if model == "" {
		return harnessName
	}
	return harnessName + "/" + model
}

func (a *app) refreshBranch(ctx context.Context) {
	branch := changes.Branch(ctx)
	a.stateMu.Lock()
	a.branch = branch
	a.stateMu.Unlock()
}

func (a *app) updateStatus() {
	state := ""
	if a.coord != nil && a.coord.IsPaused() {
		state = "Paused: quota"
	}
	a.stateMu.Lock()
	mode := a.options.Mode
	pendingMode := a.pendingMode
	defaultTarget := a.defaultTarget
	branch := a.branch
	a.stateMu.Unlock()
	pending := ""
	if pendingMode != "" && pendingMode != mode {
		pending = string(pendingMode)
	}
	a.ui.SetStatus(tui.Status{Target: a.conversation.target(), DefaultTarget: defaultTarget, Repo: a.repo, Branch: branch, State: state, Mode: string(mode), PendingMode: pending})
}

func (a *app) setDefaultTarget(target string) {
	a.stateMu.Lock()
	a.defaultTarget = target
	a.stateMu.Unlock()
	a.updateStatus()
}

func (a *app) loadDefaultModel() string {
	saved, err := a.store.DefaultModel()
	if err != nil {
		a.fail("Warning: could not read saved default model: " + err.Error())
		return ""
	}
	return saved
}

func (a *app) resolveStartupTarget(requestedTarget string) {
	a.setDefaultTarget(a.loadDefaultModel())
	h := a.conversation.snapshot()
	name, model := h.Harness, h.Model
	if requestedTarget != "" {
		var err error
		if name, model, err = a.coord.Target(requestedTarget); err != nil {
			name, model, _ = strings.Cut(requestedTarget, "/")
		}
	} else if h.ID == "" && a.defaultTarget != "" {
		if defaultName, defaultModel, err := a.coord.Target(a.defaultTarget); err == nil {
			name, model = defaultName, defaultModel
		} else {
			a.fail("Warning: default model " + a.defaultTarget + " unavailable; falling back.")
		}
	}
	if name == "" {
		models := a.coord.Models()
		for _, candidate := range registry.DefaultOrder() {
			if len(models[candidate]) > 0 {
				name = candidate
				break
			}
		}
	}
	a.conversation.setTarget(name, model)
}

func sessionOptions(sessions []session.History, activeID string) []tui.SelectOption {
	opts := make([]tui.SelectOption, len(sessions))
	for i, h := range sessions {
		opts[i] = tui.SelectOption{
			Label:  fmt.Sprintf("%s · %s · %d messages", h.Updated.Local().Format("2006-01-02 15:04"), formatTarget(h.Harness, h.Model, h.Observed), len(h.Entries)),
			Value:  h.ID,
			Active: activeID != "" && h.ID == activeID,
		}
	}
	return opts
}

func (a *app) replayHistory(entries []session.Entry, interrupted int) {
	for _, entry := range entries {
		a.ui.Entry(tuiRole(entry.Role), entry.Title, entry.Text)
	}
	if interrupted > 0 {
		a.system(fmt.Sprintf("Warning: marked %d running job(s) as interrupted; check git status.", interrupted))
	}
}

func (a *app) openSession(ctx context.Context) {
	h := a.conversation.snapshot()
	if h.ID != "" && h.NativeID == "" {
		a.system("No recoverable native session ID. History is loaded; use /model to start another thread.")
	} else if err := a.open(ctx, h.Harness, h.Model, h.NativeID); err != nil {
		a.fail(err.Error() + " · Use /model to start another thread.")
	}
}

func (a *app) resetSessionState() {
	a.prompter.reset()
	a.activity.reset()
	a.stateMu.Lock()
	a.activeWorkers = nil
	a.stateMu.Unlock()
}

func (a *app) resetSession(ctx context.Context) error {
	a.liveModeMu.Lock()
	defer a.liveModeMu.Unlock()
	if a.coord != nil {
		if err := a.coord.Reset(); err != nil {
			return err
		}
	}
	cleaned := 0
	if a.coord != nil {
		cleaned = a.removeWorktrees(ctx, a.sessionWorktrees())
	}
	h := a.conversation.snapshot()
	if cleaned > 0 && h.ID != "" {
		if err := a.store.Save(&h); err != nil {
			return err
		}
	}
	a.conversation.close()
	a.conversation.load(session.History{Harness: h.Harness, Model: h.Model})
	a.resetSessionState()
	a.ui.Clear()
	a.activity.publish()
	a.prepareWorktrees(ctx)
	if cleaned > 0 {
		a.system(fmt.Sprintf("Removed %d preserved worktree(s).", cleaned))
	}
	if err := a.open(ctx, h.Harness, h.Model, ""); err != nil {
		a.fail(err.Error() + " · Use /model to start another thread.")
	}
	a.refreshBranch(ctx)
	a.updateStatus()
	a.publishSkills()
	a.system("Started a new session.")
	return nil
}

func (a *app) resumeSession(ctx context.Context) error {
	sessions, skipped, err := a.store.List()
	if err != nil {
		return err
	}
	for _, path := range skipped {
		a.fail("Warning: skipped unreadable session file " + path)
	}
	if len(sessions) == 0 {
		a.system("No saved sessions in this directory.")
		return nil
	}
	activeID := a.conversation.id()
	id := a.prompter.ask(tui.Prompt{Kind: tui.Select, Text: "Resume session", Options: sessionOptions(sessions, activeID)})
	if id == "" {
		return nil
	}
	if id == activeID {
		a.system("Session is already active.")
		return nil
	}
	idx := slices.IndexFunc(sessions, func(h session.History) bool { return h.ID == id })
	if idx < 0 {
		return errors.New("invalid session")
	}
	selected := sessions[idx]
	a.recoverWorktrees(&selected)
	interrupted := markInterrupted(&selected)
	if interrupted > 0 {
		if err := a.store.Save(&selected); err != nil {
			return err
		}
	}
	a.liveModeMu.Lock()
	defer a.liveModeMu.Unlock()
	if a.coord != nil {
		if err := a.coord.Reset(); err != nil {
			return err
		}
	}
	a.conversation.close()
	a.resetSessionState()
	a.ui.Clear()
	a.conversation.load(selected)
	a.replayHistory(selected.Entries, interrupted)
	if a.coord != nil {
		a.coord.Restore(&selected)
	}
	a.prepareWorktrees(ctx)
	a.activity.publish()
	a.openSession(ctx)
	a.refreshBranch(ctx)
	a.updateStatus()
	a.publishSkills()
	if a.coord != nil {
		if a.coord.Principal != nil {
			a.system(principalPaused)
		} else if a.coord.Paused != nil {
			a.system(delegatePaused)
		}
	}
	return nil
}

func (a *app) modelList() []string {
	if a.coord == nil {
		return nil
	}
	var list []string
	for _, name := range slices.Sorted(maps.Keys(a.coord.Models())) {
		for _, model := range a.coord.Models()[name] {
			list = append(list, name+"/"+model)
		}
	}
	return list
}

func (a *app) publishModels() {
	if a.coord == nil {
		return
	}
	a.ui.SetModels(a.modelList())
}

func (a *app) activeSkills() []harness.Skill {
	harnessName, agent := a.conversation.active()
	skills := a.skills[harnessName]
	if len(skills) == 0 && agent != nil {
		skills = agent.Skills()
	}
	return skills
}

func (a *app) hasActiveSkill(name string) bool {
	for _, s := range a.activeSkills() {
		if s.Name == name {
			return true
		}
	}
	return false
}

func (a *app) publishSkills() {
	skills := a.activeSkills()
	items := make([]tui.Skill, len(skills))
	for i, s := range skills {
		items[i] = tui.Skill{Name: s.Name, Description: s.Description}
	}
	a.ui.SetSkills(items)
}

func (a *app) system(text string) {
	a.ui.Entry(tui.RoleSystem, "", text)
}

func (a *app) fail(text string) {
	a.ui.Entry(tui.RoleError, "", text)
}

func (a *app) diff(title, text string) {
	a.ui.Entry(tui.RoleDiff, title, text)
}

func (a *app) loadMode() harness.Mode {
	saved, err := a.store.Mode()
	if err != nil {
		a.fail("Warning: could not read saved mode; using ask: " + err.Error())
		return harness.ModeAsk
	}
	if mode := harness.Mode(saved); mode.Valid() {
		return mode
	}
	return harness.ModeAsk
}

func tuiRole(role session.Role) tui.Role {
	switch role {
	case session.RoleUser:
		return tui.RoleUser
	case session.RoleOrchestrator:
		return tui.RoleOrchestrator
	case session.RoleSubagent:
		return tui.RoleSubagent
	case session.RoleError:
		return tui.RoleError
	case session.RoleDiff:
		return tui.RoleDiff
	default:
		return tui.RoleSystem
	}
}

func markInterrupted(h *session.History) int {
	count := 0
	for i := range h.Jobs {
		switch h.Jobs[i].State {
		case session.StateRunning, session.StateQueued, session.StateIntegrating:
			h.Jobs[i].State = session.StateInterrupted
			count++
		}
	}
	return count
}

func (a *app) open(ctx context.Context, name, model, resume string) error {
	if a.coord == nil {
		return errors.New("session not initialized")
	}
	if len(a.coord.Models()[name]) == 0 || model != "" && !a.coord.Available(name, model) {
		return fmt.Errorf("target unavailable: %s/%s", name, model)
	}
	a.stateMu.Lock()
	opts := a.options
	a.stateMu.Unlock()
	open := a.principal
	if open == nil {
		open = func(ctx context.Context, name, model, resume string) (harness.Agent, error) {
			return registry.Open(ctx, opts, name, model, resume)
		}
	}
	agent, err := open(ctx, name, model, resume)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	a.conversation.swap(agent, name, model, opts.Mode, resume == "")
	requested := "default"
	if model != "" {
		requested = "requested " + model
	}
	evidence := "unverified model"
	if agent.Model() != "" {
		evidence = "observed " + agent.Model()
	}
	a.system("Orchestrator · " + name + " · " + requested + " · " + evidence)
	a.updateStatus()
	a.publishSkills()
	return nil
}

func (a *app) showWorkers() {
	a.stateMu.Lock()
	count, label := len(a.activeWorkers), ""
	for _, slot := range a.activeWorkers {
		label = slot.label
	}
	a.stateMu.Unlock()
	a.activity.setWorkers(count, label)
}

func nextMode(mode harness.Mode) harness.Mode {
	switch mode {
	case harness.ModeAsk:
		return harness.ModeAuto
	case harness.ModeAuto:
		return harness.ModeYolo
	default:
		return harness.ModeAsk
	}
}

func (a *app) cycleMode(ctx context.Context) {
	a.liveModeMu.Lock()
	if a.coord == nil {
		a.liveModeMu.Unlock()
		return
	}
	a.stateMu.Lock()
	inTurn := a.inTurn
	effective := a.options.Mode
	pending := a.pendingMode
	slots := slices.Collect(maps.Values(a.activeWorkers))
	turnCtx := a.turn
	a.stateMu.Unlock()
	_, principal := a.conversation.active()

	if !inTurn {
		next := nextMode(effective)
		err := a.setModeLocked(ctx, next)
		a.liveModeMu.Unlock()
		if err != nil {
			a.fail(err.Error())
		}
		return
	}

	next := nextMode(cmp.Or(pending, effective))
	isPrincipal := len(slots) == 0
	if isPrincipal {
		if next == effective {
			a.setPendingMode("")
			a.liveModeMu.Unlock()
			a.updateStatus()
			a.system("Mode · " + string(effective) + " (pending change cleared)")
			return
		}
		slots = []*workerSlot{{agent: principal, mode: effective}}
	}

	setCtx := turnCtx
	if setCtx == nil {
		setCtx = ctx
	}
	applied, behind := 0, 0
	var failures, stuck []string
	for _, slot := range slots {
		if slot.mode == next {
			applied++
			continue
		}
		err := setAgentMode(setCtx, slot.agent, next)
		if err == nil && isPrincipal && !a.conversation.setAgentMode(principal, next) {
			err = harness.ErrLiveModeUnsupported
		}
		if setCtx.Err() != nil && errors.Is(err, setCtx.Err()) {
			a.liveModeMu.Unlock()
			return
		}
		if err == nil {
			slot.mode = next
			applied++
			continue
		}
		behind++
		if !errors.Is(err, harness.ErrLiveModeUnsupported) {
			failures = append(failures, err.Error())
		}
		if slot.agent != nil {
			stuck = append(stuck, slot.label+" keeps running in "+string(slot.mode))
		}
	}

	line, save := "", false
	a.stateMu.Lock()
	switch {
	case next == effective:
		a.pendingMode = ""
		line = "Mode · " + string(effective) + " (pending change cleared)"
		failures = append(failures, stuck...)
	case behind == 0:
		a.options.Mode, a.pendingMode = next, ""
		line, save = "Mode · "+string(next)+" (applied live)", true
	case len(failures) > 0 && applied == 0:
		a.pendingMode = ""
	default:
		a.pendingMode = next
		line = "Mode · " + string(next) + " (pending for next turn)"
	}
	a.stateMu.Unlock()
	a.liveModeMu.Unlock()
	a.updateStatus()
	if save {
		if err := a.store.SaveMode(string(next)); err != nil {
			a.fail(err.Error())
		}
	}
	if line != "" {
		a.system(line)
	}
	for _, failure := range failures {
		a.fail(failure)
	}
}

func setAgentMode(ctx context.Context, agent harness.Agent, mode harness.Mode) error {
	if agent == nil {
		return harness.ErrLiveModeUnsupported
	}
	return agent.SetMode(ctx, mode)
}

func (a *app) setPendingMode(mode harness.Mode) {
	a.stateMu.Lock()
	a.pendingMode = mode
	a.stateMu.Unlock()
}

func (a *app) settleModeLocked() {
	a.stateMu.Lock()
	next := a.pendingMode
	settled := next != "" && len(a.activeWorkers) > 0
	for _, slot := range a.activeWorkers {
		settled = settled && slot.agent != nil && slot.mode == next
	}
	if settled {
		a.options.Mode, a.pendingMode = next, ""
	}
	a.stateMu.Unlock()
	if !settled {
		return
	}
	a.updateStatus()
	if err := a.store.SaveMode(string(next)); err != nil {
		a.fail(err.Error())
	}
	a.system("Mode · " + string(next) + " (applied live)")
}

func (a *app) startWorker(ctx context.Context, jobID, label string) harness.Mode {
	a.liveModeMu.Lock()
	a.stateMu.Lock()
	idle := len(a.activeWorkers) == 0
	a.stateMu.Unlock()
	if idle {
		a.applyPendingModeLocked(ctx)
	}
	a.stateMu.Lock()
	mode := cmp.Or(a.pendingMode, a.options.Mode)
	if a.activeWorkers == nil {
		a.activeWorkers = map[string]*workerSlot{}
	}
	a.activeWorkers[jobID] = &workerSlot{label: label, mode: mode}
	a.stateMu.Unlock()
	a.liveModeMu.Unlock()
	a.showWorkers()
	return mode
}

func (a *app) adoptWorker(ctx context.Context, jobID string, agent harness.Agent) {
	a.liveModeMu.Lock()
	defer a.liveModeMu.Unlock()
	a.stateMu.Lock()
	slot := a.activeWorkers[jobID]
	slot.agent = agent
	want := cmp.Or(a.pendingMode, a.options.Mode)
	a.stateMu.Unlock()
	if want != slot.mode {
		if turn := a.turnCtx(); turn != nil {
			ctx = turn
		}
		switch err := setAgentMode(ctx, agent, want); {
		case err == nil:
			slot.mode = want
		case ctx.Err() == nil:
			a.fail("Mode · " + string(want) + " not applied to " + slot.label + ", which runs in " + string(slot.mode) + ": " + err.Error())
		}
	}
	a.settleModeLocked()
}

func (a *app) finishWorker(jobID string) {
	a.liveModeMu.Lock()
	a.stateMu.Lock()
	delete(a.activeWorkers, jobID)
	a.stateMu.Unlock()
	a.settleModeLocked()
	a.liveModeMu.Unlock()
	a.showWorkers()
}

func (a *app) applyPendingModeLocked(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	a.stateMu.Lock()
	pending := a.pendingMode
	effective := a.options.Mode
	a.pendingMode = ""
	a.stateMu.Unlock()
	if pending == "" || pending == effective {
		return
	}
	if err := a.setModeLocked(ctx, pending); err != nil {
		a.fail(err.Error())
	}
}

func (a *app) syncAgentModeLocked(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil
	}
	a.stateMu.Lock()
	pending := a.pendingMode
	effective := a.options.Mode
	a.stateMu.Unlock()
	agent, agentMode := a.conversation.launched()
	if pending != "" && pending != effective {
		a.applyPendingModeLocked(ctx)
		return nil
	}
	if agent != nil && agentMode != "" && agentMode != effective {
		if err := a.switchModeLocked(ctx, effective, agentMode); err != nil {
			if saveErr := a.store.SaveMode(string(agentMode)); saveErr != nil {
				a.fail(saveErr.Error())
			}
			a.fail(err.Error())
			if _, agent = a.conversation.active(); agent != nil && !agent.Alive() {
				return a.reopen(ctx)
			}
		}
	}
	return nil
}

func (a *app) turnCtx() context.Context {
	a.stateMu.Lock()
	ctx := a.turn
	a.stateMu.Unlock()
	return ctx
}

func (a *app) cancelled() bool {
	ctx := a.turnCtx()
	return ctx != nil && ctx.Err() != nil
}

func (a *app) opening(ctx context.Context, open func(context.Context) error) error {
	turn := a.turnCtx()
	if turn == nil {
		return open(ctx)
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(turn, cancel)
	err := open(ctx)
	if err != nil {
		cancel()
	}
	if !stop() {
		return turn.Err()
	}
	return err
}

func (a *app) openThread(ctx context.Context) error {
	harnessName, model, resume, unproven := a.conversation.thread()
	err := a.open(ctx, harnessName, model, resume)
	if unproven && errors.Is(err, harness.ErrSessionNotFound) {
		return a.open(ctx, harnessName, model, "")
	}
	return err
}

func (a *app) reopen(ctx context.Context) error {
	harnessName, _ := a.conversation.active()
	a.system("Restarting " + harnessName + "…")
	err := a.opening(ctx, a.openThread)
	if turn := a.turnCtx(); turn != nil && turn.Err() != nil {
		return turn.Err()
	}
	if err != nil {
		return fmt.Errorf("could not reopen the native thread: %w. Use /model to start another thread", err)
	}
	return nil
}

func (a *app) observe() {
	if name, model, changed := a.conversation.observe(); changed {
		a.systemMessage("Orchestrator · " + name + " · observed " + model)
		a.updateStatus()
	}
}

func (a *app) systemMessage(line string) {
	a.conversation.addEntry(session.Entry{Role: session.RoleSystem, Text: line})
	a.system(line)
}

func (a *app) errorMessage(line string) {
	a.conversation.addEntry(session.Entry{Role: session.RoleError, Text: line})
	a.fail(line)
}

func (a *app) replyMessage(line string) {
	target := a.conversation.target()
	a.conversation.addEntry(session.Entry{Role: session.RoleOrchestrator, Title: target, Text: line})
	a.ui.Entry(tui.RoleOrchestrator, target, line)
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

func (a *app) chat(ctx context.Context, text string) error {
	c := a.coord
	cmd, arg, _ := strings.Cut(text, " ")
	arg = strings.TrimSpace(arg)
	resume := cmd == "/model" || (cmd == "/retry" && arg == "")
	retryID := ""
	switch {
	case resume && c.Principal == nil:
		a.system("Orchestrator is not paused. For a paused delegation use /retry CLI/model.")
		return nil
	case cmd == "/retry" && !resume:
		if fields := strings.Fields(arg); len(fields) == 2 {
			retryID, arg = fields[0], fields[1]
		}
		if _, _, err := c.Target(arg); err != nil {
			a.fail(err.Error())
			return nil
		}
		if c.Paused == nil {
			a.system("No paused delegation.")
			return nil
		}
	case c.Principal != nil && !resume:
		a.system(principalPaused)
		return nil
	case c.Paused != nil && !resume:
		a.system(delegatePaused)
		return nil
	}
	a.liveModeMu.Lock()
	if !resume && cmd != "/retry" {
		a.conversation.addGoal(text)
	}
	a.conversation.addEntry(session.Entry{Role: session.RoleUser, Text: text})
	baseHead, headErr := changes.Head(ctx)
	if err := a.save(); err != nil {
		a.liveModeMu.Unlock()
		return err
	}
	a.applyPendingModeLocked(ctx)
	turnCtx, cancel := context.WithCancel(ctx)
	a.stateMu.Lock()
	a.turn = turnCtx
	a.inTurn = true
	a.stateMu.Unlock()
	a.liveModeMu.Unlock()
	defer func() {
		a.liveModeMu.Lock()
		a.stateMu.Lock()
		a.inTurn = false
		a.turn = nil
		a.stateMu.Unlock()
		a.applyPendingModeLocked(ctx)
		a.liveModeMu.Unlock()
	}()
	defer cancel()
	a.activity.setWork(tui.Work{Agent: "Orchestrator · " + a.conversation.target(), Cancel: cancel})
	defer func() { a.activity.setWork(tui.Work{}) }()
	c.Hooks = batchHooks{a, ctx}
	var persistErr error
	show := func(j session.Job) {
		if ctx.Err() != nil {
			return
		}
		a.conversation.record(j)
		a.activity.publish()
		if j.State != session.StateRunning {
			if err := a.save(); err != nil {
				persistErr = err
				return
			}
		}
		if j.State == session.StateIntegrating {
			return
		}
		label := jobLabel(j)
		a.conversation.addEntry(session.Entry{Role: session.RoleSubagent, Title: label, Text: j.Result})
		a.ui.Entry(tui.RoleSubagent, label, j.Result)
		if j.Error != "" {
			a.errorMessage(j.Error)
		}
	}
	turn := func(_ context.Context, input string) (string, error) {
		if persistErr != nil {
			return "", persistErr
		}
		if err := a.save(); err != nil {
			return "", err
		}
		a.liveModeMu.Lock()
		syncErr := a.syncAgentModeLocked(ctx)
		a.liveModeMu.Unlock()
		if syncErr != nil {
			return "", syncErr
		}
		_, agent := a.conversation.active()
		if agent == nil {
			return "", nil
		}
		if !agent.Alive() {
			if err := a.reopen(ctx); err != nil {
				return "", err
			}
			_, agent = a.conversation.active()
		}
		a.activity.working("Orchestrator · " + a.conversation.target())
		text, err := a.conversation.turn(turnCtx, agent, input)
		a.observe()
		if text != "" {
			a.replyMessage(text)
		}
		if harness.Quota(err) {
			err = fmt.Errorf("%w: %w", session.ErrPrincipal, err)
		}
		return text, err
	}
	var err error
	switch {
	case resume:
		_, err = c.Resume(turnCtx, turn, nil, show)
	case cmd == "/retry":
		gitStatus, _ := changes.Status(ctx)
		h := a.conversation.snapshot()
		h.Paused, h.PausedJobs = nil, nil
		_, err = c.RetryJob(turnCtx, retryID, arg, session.Handoff(&h, gitStatus), turn, nil, show)
	default:
		_, err = c.Chat(turnCtx, instructions+text, turn, nil, show)
	}
	if persistErr != nil {
		return persistErr
	}
	a.conversation.setTurnDiff(recordDiff(ctx, baseHead, headErr))
	a.refreshBranch(ctx)
	a.updateStatus()
	a.publishSkills()
	if a.cancelled() && ctx.Err() == nil {
		a.systemMessage(turnCancelled)
	} else if err != nil {
		a.errorMessage(err.Error())
		if errors.Is(err, session.ErrQuota) {
			a.systemMessage(delegatePaused)
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return a.save()
}

func describe(diff string, err error) string {
	if errors.Is(err, changes.ErrOutsideRepository) {
		return "Not a Git repository: diff unavailable."
	}
	if err != nil {
		return "Diff unavailable: " + err.Error()
	}
	if diff == "" {
		return "No changes."
	}
	return diff
}

func recordDiff(ctx context.Context, baseHead string, headErr error) string {
	if headErr != nil {
		return describe("", headErr)
	}
	diff, diffErr := changes.DiffFrom(ctx, baseHead)
	return describe(diff, diffErr)
}

func (a *app) worker(ctx context.Context, job session.Job, task string, tree *writerTree) (string, string, error) {
	readOnly := job.Access == session.AccessRead
	var baseHead string
	var headErr error
	if !readOnly && tree == nil {
		baseHead, headErr = changes.Head(ctx)
	}
	defer func() {
		if ctx.Err() != nil || tree != nil {
			return
		}
		diff := "Read-only job."
		if !readOnly {
			diff = recordDiff(ctx, baseHead, headErr)
		}
		a.conversation.setDiff(job.ID, diff)
	}()
	root, workDir := projectRoot(ctx), ""
	if tree != nil {
		root, workDir = tree.wt.Dir, tree.workDir
	}
	title := a.jobTitle(job)
	mode := a.startWorker(ctx, job.ID, title)
	var worker harness.Agent
	defer func() {
		a.finishWorker(job.ID)
		if worker != nil {
			worker.Close()
		}
	}()
	open := a.subagent
	if open == nil {
		open = registry.Open
	}
	host := jobHost{a: a, jobID: job.ID, title: title, root: root, workDir: workDir, readOnly: readOnly}
	options := harness.Options{Mode: mode, WorkDir: workDir, GrantRoot: root, ReadOnly: readOnly, Host: host}
	err := a.opening(ctx, func(ctx context.Context) error {
		agent, err := open(ctx, options, job.Harness, job.Model, job.Native)
		if err == nil {
			worker = agent
		}
		return err
	})
	if err != nil {
		if harness.Quota(err) {
			return "", "", session.ErrQuota
		}
		return "", "", err
	}
	a.adoptWorker(ctx, job.ID, worker)
	if id := worker.ID(); id != job.Native {
		if _, err = a.coord.Attach(job.ID, id); err == nil {
			a.conversation.refresh(a.coord, job.ID)
			err = a.save()
		}
		if err != nil {
			return "", "", err
		}
	}
	text, err := worker.Turn(a.turnCtx(), task)
	observed := worker.Model()
	if harness.Quota(err) {
		err = fmt.Errorf("%w: %w", session.ErrQuota, err)
	}
	return text, observed, err
}

func (a *app) jobTitle(job session.Job) string {
	target := formatTarget(job.Harness, job.Model, "")
	if len(a.coord.Snapshot().Batch) < 2 {
		return "Subagent · " + target
	}
	number := slices.IndexFunc(a.conversation.jobs(), func(j session.Job) bool { return j.ID == job.ID }) + 1
	return fmt.Sprintf("Subagent [%d] · %s", number, target)
}

func (a *app) denyJob(id, summary string) {
	a.coord.Deny(id, summary)
	a.conversation.refresh(a.coord, id)
	a.activity.publish()
}

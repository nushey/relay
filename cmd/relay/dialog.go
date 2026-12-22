package main

import (
	"cmp"
	"context"
	"crypto/rand"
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
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const instructions = "For delegation, use only the Relay MCP server's list_models and delegate tools, including when a skill requests native delegation. Choose harness and model from list_models, or honor a user-specified target exactly. Never launch background work. To run work in parallel, queue up to 8 delegations in one turn. Set access to \"read\" for tasks that must not modify files (reviews, research, investigation) and \"write\" otherwise: read delegations run in parallel, and a write delegation must be queued alone. After queueing, end the turn immediately without editing, polling, or executing further tools. Relay runs the batch and returns every ID and state in this thread; read agent_result for each and report the outcomes or ask the user when a decision or approval is needed.\n\n"

const principalPaused = "Orchestrator paused on quota. Use /retry to resend the pending input on the same thread, or /model CLI/model to continue on a new thread."
const turnCancelled = "Turn cancelled."
const delegatePaused = "Delegation paused on quota. Choose a target with /retry CLI/model, or retry one job with /retry <job-id> CLI/model."

type app struct {
	ask           func(tui.Prompt) string
	ui            tui.UI
	repo          string
	branch        string
	store         *session.Store
	history       session.History
	coord         *session.Coordinator
	skills        map[string][]harness.Skill
	agent         harness.Agent
	agentMode     harness.Mode
	activeWorkers map[string]*workerSlot
	fresh         bool
	unproven      bool
	turn          context.Context
	liveModeMu    sync.Mutex
	stateMu       sync.Mutex
	promptMu      sync.Mutex
	saveMu        sync.Mutex
	publishMu     sync.Mutex
	inTurn        bool
	pendingMode   harness.Mode
	workMu        sync.Mutex
	work          tui.Work
	toolJob       string
	jobActivity   map[string][]tui.JobActivity
	grants        map[string]bool
	edits         bool
	options       harness.Options
	defaultTarget string
	principal     func(context.Context, string, string, string) (harness.Agent, error)
	subagent      func(harness.Options, context.Context, string, string, string) (harness.Agent, error)
	usage         func(context.Context, []string) []harness.ProviderUsage
}

type workerSlot struct {
	label string
	mode  harness.Mode
	agent harness.Agent
}

func dialog(ctx context.Context, ask func(tui.Prompt) string, ui tui.UI) error {
	store, err := session.OpenStore(ctx)
	if err != nil {
		return err
	}
	release, err := store.Lock()
	if err != nil {
		return err
	}
	defer release()
	a := app{ask: ask, ui: ui, repo: repoName(ctx), branch: changes.Branch(ctx), store: store}
	a.options.Mode = a.loadMode()
	a.updateStatus()
	if len(os.Args) > 2 {
		return errors.New("usage: relay [resume | CLI/model]")
	}
	var requestedTarget string
	if len(os.Args) == 2 && os.Args[1] == "resume" {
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
		interrupted := markInterrupted(&selected)
		if interrupted > 0 {
			if err := store.Save(&selected); err != nil {
				return err
			}
		}
		a.history = selected
		a.replayHistory(interrupted)
		a.publishJobs()
	} else if len(os.Args) == 2 {
		requestedTarget = os.Args[1]
	}
	a.system("Discovering sessions and models…")
	discovery := harness.DiscoverAll(ctx)
	models, aliases, unavailable := discovery.Models, discovery.Aliases, discovery.Unavailable
	a.skills = discovery.Skills
	for _, name := range slices.Sorted(maps.Keys(unavailable)) {
		a.fail(name + " unavailable · " + unavailable[name])
	}
	if len(models) == 0 {
		if a.history.ID != "" {
			ask(tui.Prompt{Kind: tui.Question, Text: "No CLI available. Press Enter to close history."})
			return nil
		}
		return errors.New("no authenticated CLI with available models")
	}
	if a.history.Diffs == nil {
		a.history.Diffs = map[string]string{}
	}
	a.coord = session.New(models)
	a.coord.Aliases = aliases
	a.coord.Restore(&a.history)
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
	a.options = harness.Options{Mode: a.options.Mode, Executable: path, Endpoint: channel.Endpoint, Secret: channel.Secret, GrantRoot: projectRoot(ctx), Approve: a.approve, Ask: a.questions, Notify: a.system, Progress: a.progress, Activity: a.activity}
	a.openSession(ctx)
	defer func() {
		if a.agent != nil {
			a.agent.Close()
		}
	}()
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
		if a.agent == nil && !(strings.HasPrefix(text, "/retry ") && a.coord.Paused != nil) {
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

func (a *app) activeTarget() string {
	a.stateMu.Lock()
	h, m, obs := a.history.Harness, a.history.Model, a.history.Observed
	a.stateMu.Unlock()
	return formatTarget(h, m, obs)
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
	target := formatTarget(a.history.Harness, a.history.Model, a.history.Observed)
	defaultTarget := a.defaultTarget
	branch := a.branch
	a.stateMu.Unlock()
	pending := ""
	if pendingMode != "" && pendingMode != mode {
		pending = string(pendingMode)
	}
	a.ui.SetStatus(tui.Status{Target: target, DefaultTarget: defaultTarget, Repo: a.repo, Branch: branch, State: state, Mode: string(mode), PendingMode: pending})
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
	if requestedTarget != "" {
		if name, model, err := a.coord.Target(requestedTarget); err == nil {
			a.history.Harness, a.history.Model = name, model
		} else {
			a.history.Harness, a.history.Model, _ = strings.Cut(requestedTarget, "/")
		}
	} else if a.history.ID == "" && a.defaultTarget != "" {
		if name, model, err := a.coord.Target(a.defaultTarget); err == nil {
			a.history.Harness, a.history.Model = name, model
		} else {
			a.fail("Warning: default model " + a.defaultTarget + " unavailable; falling back.")
		}
	}
	if a.history.Harness == "" {
		models := a.coord.Models()
		for _, name := range harness.DefaultOrder() {
			if len(models[name]) > 0 {
				a.history.Harness = name
				break
			}
		}
	}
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

func (a *app) replayHistory(interrupted int) {
	for _, entry := range a.history.Entries {
		a.ui.Entry(tuiRole(entry.Role), entry.Title, entry.Text)
	}
	if interrupted > 0 {
		a.system(fmt.Sprintf("Warning: marked %d running job(s) as interrupted; check git status.", interrupted))
	}
}

func (a *app) openSession(ctx context.Context) {
	if a.history.ID != "" && a.history.NativeID == "" {
		a.system("No recoverable native session ID. History is loaded; use /model to start another thread.")
	} else if err := a.open(ctx, a.history.Harness, a.history.Model, a.history.NativeID); err != nil {
		a.fail(err.Error() + " · Use /model to start another thread.")
	}
}

func (a *app) closeAgent() {
	a.stateMu.Lock()
	prev := a.agent
	a.agent = nil
	a.agentMode = ""
	a.fresh = false
	a.unproven = false
	a.stateMu.Unlock()
	if prev != nil {
		prev.Close()
	}
}

func (a *app) resetSessionState() {
	a.stateMu.Lock()
	a.grants = nil
	a.edits = false
	a.jobActivity = nil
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
	a.closeAgent()
	a.stateMu.Lock()
	curHarness, curModel := a.history.Harness, a.history.Model
	a.history = session.History{Harness: curHarness, Model: curModel, Diffs: map[string]string{}}
	a.stateMu.Unlock()
	a.resetSessionState()
	a.ui.Clear()
	a.publishJobs()
	if err := a.open(ctx, curHarness, curModel, ""); err != nil {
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
	a.stateMu.Lock()
	activeID := a.history.ID
	a.stateMu.Unlock()
	id := a.ask(tui.Prompt{Kind: tui.Select, Text: "Resume session", Options: sessionOptions(sessions, activeID)})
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
	if selected.Diffs == nil {
		selected.Diffs = map[string]string{}
	}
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
	a.closeAgent()
	a.resetSessionState()
	a.ui.Clear()
	a.history = selected
	a.replayHistory(interrupted)
	if a.coord != nil {
		a.coord.Restore(&a.history)
	}
	a.publishJobs()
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
	a.stateMu.Lock()
	harnessName := a.history.Harness
	agent := a.agent
	a.stateMu.Unlock()
	skills := a.skills[harnessName]
	if len(skills) == 0 {
		if live, ok := agent.(interface{ Skills() []harness.Skill }); ok && live != nil {
			skills = live.Skills()
		}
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
	open := a.principal
	if open == nil {
		a.stateMu.Lock()
		opts := a.options
		a.stateMu.Unlock()
		open = opts.Open
	}
	agent, err := open(ctx, name, model, resume)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	a.stateMu.Lock()
	prev := a.agent
	a.agent, a.agentMode, a.fresh, a.unproven = agent, a.options.Mode, resume == "", resume == ""
	a.history.Harness, a.history.Model, a.history.NativeID, a.history.Observed = name, model, agent.ID(), agent.Model()
	a.stateMu.Unlock()
	if prev != nil {
		prev.Close()
	}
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

func (a *app) setWork(w tui.Work) {
	a.workMu.Lock()
	a.work = w
	a.workMu.Unlock()
	a.ui.SetWork(w)
}

func (a *app) working(agent string) {
	a.workMu.Lock()
	a.work.Agent, a.work.Tool, a.work.Workers = agent, "", 0
	w := a.work
	a.workMu.Unlock()
	a.ui.SetWork(w)
}

func (a *app) progress(tool string) { a.progressFor("")(tool) }

func (a *app) progressFor(jobID string) func(string) {
	return func(tool string) {
		a.workMu.Lock()
		if a.work.Cancel == nil || tool == "" && a.work.Workers > 1 && a.toolJob != jobID {
			a.workMu.Unlock()
			return
		}
		a.work.Tool, a.toolJob = tool, jobID
		w := a.work
		a.workMu.Unlock()
		a.ui.SetWork(w)
	}
}

func (a *app) showWorkers() {
	a.stateMu.Lock()
	count, label := len(a.activeWorkers), ""
	for _, slot := range a.activeWorkers {
		label = slot.label
	}
	a.stateMu.Unlock()
	a.workMu.Lock()
	if count == 1 && a.work.Workers == 0 {
		a.work.Tool = ""
	}
	if count > 0 {
		a.work.Agent = label
	}
	a.work.Workers = count
	w := a.work
	a.workMu.Unlock()
	a.ui.SetWork(w)
}

func (a *app) workAgent() string {
	a.workMu.Lock()
	agent := a.work.Agent
	a.workMu.Unlock()
	return agent
}

func (a *app) activity(ev harness.ActivityEvent) {
	if ev.ID != "" || ev.Label != "" {
		a.ui.SetActivity(ev.ID, ev.Label, ev.Done)
	}
}

func (a *app) activityFor(jobID string) func(harness.ActivityEvent) {
	return func(ev harness.ActivityEvent) {
		if ev.ID == "" && ev.Label == "" {
			return
		}
		a.stateMu.Lock()
		if a.jobActivity == nil {
			a.jobActivity = map[string][]tui.JobActivity{}
		}
		list := a.jobActivity[jobID]
		updated := false
		if ev.ID != "" {
			for i := range list {
				if !list[i].Done && list[i].ID == ev.ID {
					list[i].Done = ev.Done
					if ev.Label != "" {
						list[i].Label = ev.Label
					}
					a.jobActivity[jobID] = list
					updated = true
					break
				}
			}
		}
		if !updated && ev.Label != "" {
			a.jobActivity[jobID] = append(list, tui.JobActivity{ID: ev.ID, Label: ev.Label, Done: ev.Done})
		}
		a.stateMu.Unlock()
		a.publishJobs()
	}
}

func (a *app) publishJobs() {
	a.publishMu.Lock()
	defer a.publishMu.Unlock()
	a.stateMu.Lock()
	views := make([]tui.JobView, len(a.history.Jobs))
	for i, j := range a.history.Jobs {
		views[i] = tui.JobView{
			ID:            j.ID,
			Target:        formatTarget(j.Harness, j.Model, ""),
			State:         string(j.State),
			Observed:      j.Observed,
			Result:        j.Result,
			Error:         j.Error,
			Denied:        slices.Clone(j.Denied),
			Activity:      slices.Clone(a.jobActivity[j.ID]),
			Access:        string(j.Access),
			ConflictFiles: slices.Clone(j.ConflictFiles),
			WorktreePath:  j.WorktreePath,
			PatchPath:     j.PatchPath,
		}
	}
	a.stateMu.Unlock()
	a.ui.SetJobs(views)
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
	principal := a.agent
	turnCtx := a.turn
	a.stateMu.Unlock()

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
		if isPrincipal {
			a.agentMode = next
		}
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
	if setter, ok := agent.(harness.ModeSetter); ok {
		return setter.SetMode(ctx, mode)
	}
	return harness.ErrLiveModeUnsupported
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
	agentMode := a.agentMode
	hasAgent := a.agent != nil
	a.stateMu.Unlock()
	if pending != "" && pending != effective {
		a.applyPendingModeLocked(ctx)
		return nil
	}
	if hasAgent && agentMode != "" && agentMode != effective {
		if err := a.switchModeLocked(ctx, effective, agentMode); err != nil {
			if saveErr := a.store.SaveMode(string(agentMode)); saveErr != nil {
				a.fail(saveErr.Error())
			}
			a.fail(err.Error())
			a.stateMu.Lock()
			ag := a.agent
			a.stateMu.Unlock()
			if ag != nil && !ag.Alive() {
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
	a.stateMu.Lock()
	resume := a.history.NativeID
	fresh := a.fresh
	unproven := a.unproven
	harnessName := a.history.Harness
	model := a.history.Model
	a.stateMu.Unlock()
	if fresh {
		resume = ""
	}
	err := a.open(ctx, harnessName, model, resume)
	if unproven && errors.Is(err, harness.ErrSessionNotFound) {
		return a.open(ctx, harnessName, model, "")
	}
	return err
}

func (a *app) reopen(ctx context.Context) error {
	a.stateMu.Lock()
	harnessName := a.history.Harness
	a.stateMu.Unlock()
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
	a.stateMu.Lock()
	agent := a.agent
	prev := a.history.Observed
	harnessName := a.history.Harness
	a.stateMu.Unlock()
	if agent == nil {
		return
	}
	if model := agent.Model(); model != "" && model != prev {
		a.stateMu.Lock()
		a.history.Observed = model
		a.stateMu.Unlock()
		a.systemMessage("Orchestrator · " + harnessName + " · observed " + model)
		a.updateStatus()
	}
}

func (a *app) appendEntry(entry session.Entry) {
	a.stateMu.Lock()
	a.history.Entries = append(a.history.Entries, entry)
	a.stateMu.Unlock()
}

func (a *app) systemMessage(line string) {
	a.appendEntry(session.Entry{Role: session.RoleSystem, Text: line})
	a.system(line)
}

func (a *app) errorMessage(line string) {
	a.appendEntry(session.Entry{Role: session.RoleError, Text: line})
	a.fail(line)
}

func (a *app) replyMessage(line string) {
	target := a.activeTarget()
	a.appendEntry(session.Entry{Role: session.RoleOrchestrator, Title: target, Text: line})
	a.ui.Entry(tui.RoleOrchestrator, target, line)
}

func (a *app) save() error {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	state := a.coord.Snapshot()
	a.stateMu.Lock()
	agent := a.agent
	a.stateMu.Unlock()
	native := ""
	if agent != nil {
		native = agent.ID()
	}
	a.stateMu.Lock()
	if agent != nil {
		a.history.NativeID = native
	}
	if a.history.ID == "" {
		a.history.ID = rand.Text()
	}
	a.history.Paused, a.history.PausedJobs, a.history.Batch = state.Paused, state.PausedJobs, state.Batch
	a.history.Principal, a.history.Handoff = state.Principal, state.Handoff
	saved := a.history
	saved.Entries = slices.Clone(saved.Entries)
	saved.Goals = slices.Clone(saved.Goals)
	saved.Jobs = slices.Clone(saved.Jobs)
	saved.Diffs = maps.Clone(saved.Diffs)
	a.stateMu.Unlock()
	return a.store.Save(&saved)
}

type batchHooks struct {
	a   *app
	ctx context.Context
}

type baseline struct {
	tree string
	err  error
}

func (h batchHooks) Prepare(ctx context.Context, jobs []session.Job) (session.BatchPlan, error) {
	if slices.ContainsFunc(jobs, func(j session.Job) bool { return j.Access != session.AccessRead }) {
		return session.BatchPlan{}, nil
	}
	tree, err := changes.TreeSHA(ctx)
	return session.BatchPlan{Data: baseline{tree, err}}, nil
}

func (h batchHooks) Run(_ context.Context, _ session.BatchPlan, job session.Job, task string) (string, string, error) {
	return h.a.worker(h.ctx, job, task)
}

func (h batchHooks) Integrate(ctx context.Context, plan session.BatchPlan, _ []session.Job) (session.BatchOutcome, error) {
	before, ok := plan.Data.(baseline)
	if !ok {
		return session.BatchOutcome{}, nil
	}
	if errors.Is(before.err, changes.ErrOutsideRepository) {
		h.a.systemMessage("Not a Git repository: read-only drift check skipped.")
		return session.BatchOutcome{}, nil
	}
	tree, err := "", before.err
	if err == nil {
		tree, err = changes.TreeSHA(ctx)
	}
	warning := ""
	switch {
	case err != nil:
		warning = "Warning: read-only drift check failed: " + err.Error()
	case tree != before.tree:
		warning = "Warning: the working tree changed while read-only jobs ran; check git status and /diff."
	default:
		return session.BatchOutcome{}, nil
	}
	h.a.systemMessage(warning)
	return session.BatchOutcome{Warning: warning}, nil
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
		a.history.Goals = append(a.history.Goals, text)
	}
	a.history.Entries = append(a.history.Entries, session.Entry{Role: session.RoleUser, Text: text})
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
	a.setWork(tui.Work{Agent: "Orchestrator · " + a.activeTarget(), Cancel: cancel})
	defer func() { a.setWork(tui.Work{}) }()
	c.Hooks = batchHooks{a, ctx}
	var persistErr error
	show := func(j session.Job) {
		if ctx.Err() != nil {
			return
		}
		a.record(j)
		a.publishJobs()
		if j.State != session.StateRunning {
			if err := a.save(); err != nil {
				persistErr = err
				return
			}
		}
		label := jobLabel(j)
		a.appendEntry(session.Entry{Role: session.RoleSubagent, Title: label, Text: j.Result})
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
		if a.agent == nil {
			return "", nil
		}
		if !a.agent.Alive() {
			if err := a.reopen(ctx); err != nil {
				return "", err
			}
		}
		a.fresh = false
		a.working("Orchestrator · " + a.activeTarget())
		text, err := a.agent.Turn(turnCtx, input)
		a.unproven = a.unproven && err != nil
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
		h := a.history
		h.Paused, h.PausedJobs = nil, nil
		_, err = c.RetryJob(turnCtx, retryID, arg, session.Handoff(&h, gitStatus), turn, nil, show)
	default:
		_, err = c.Chat(turnCtx, instructions+text, turn, nil, show)
	}
	if persistErr != nil {
		return persistErr
	}
	a.history.TurnDiff = recordDiff(ctx, baseHead, headErr)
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

func (a *app) worker(ctx context.Context, job session.Job, task string) (string, string, error) {
	readOnly := job.Access == session.AccessRead
	var baseHead string
	var headErr error
	if !readOnly {
		baseHead, headErr = changes.Head(ctx)
	}
	defer func() {
		if ctx.Err() != nil {
			return
		}
		diff := "Read-only job."
		if !readOnly {
			diff = recordDiff(ctx, baseHead, headErr)
		}
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		if a.history.Diffs == nil {
			a.history.Diffs = map[string]string{}
		}
		a.history.Diffs[job.ID] = diff
	}()
	root := projectRoot(ctx)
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
		open = harness.Options.Open
	}
	options := harness.Options{Mode: mode, GrantRoot: root, ReadOnly: readOnly, Approve: a.approveFor(job.ID, title, root, readOnly), Ask: a.questionsFor(job.ID, title), Notify: a.system, Progress: a.progressFor(job.ID), Activity: a.activityFor(job.ID)}
	err := a.opening(ctx, func(ctx context.Context) error {
		agent, err := open(options, ctx, job.Harness, job.Model, job.Native)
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
			a.refreshJob(job.ID)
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
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	number := slices.IndexFunc(a.history.Jobs, func(j session.Job) bool { return j.ID == job.ID }) + 1
	return fmt.Sprintf("Subagent [%d] · %s", number, target)
}

func (a *app) record(j session.Job) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.recordLocked(j)
}

func (a *app) refreshJob(id string) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if job, err := a.coord.Lookup(id); err == nil {
		a.recordLocked(job)
	}
}

func (a *app) recordLocked(j session.Job) {
	for i := range a.history.Jobs {
		if a.history.Jobs[i].ID == j.ID {
			a.history.Jobs[i] = j
			return
		}
	}
	a.history.Jobs = append(a.history.Jobs, j)
}

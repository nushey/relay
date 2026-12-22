package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/nushey/relay/internal/bridge"
	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const instructions = "For delegation, use only the Relay MCP server's list_models and delegate tools, including when a skill requests native delegation. Set automatic=true and optional role (plan, implement, review) when you choose the model. Honor a user-specified destination exactly with automatic=false. Never launch background work. Queue at most one delegation per turn. When queued, end the turn immediately without editing, polling, or executing further tools. Relay runs it and returns its ID and state in this thread; read agent_result and report the outcome or ask the user when a decision or approval is needed.\n\n"

const principalPaused = "Orchestrator paused on quota. Use /retry to resend the pending input on the same thread, or /model CLI/model to continue on a new thread."
const turnCancelled = "Turn cancelled."
const delegatePaused = "Delegation paused on quota. Choose a target with /retry CLI/model."

type app struct {
	ask       func(tui.Prompt) string
	ui        tui.UI
	repo      string
	store     *session.Store
	history   session.History
	coord     *session.Coordinator
	agent     harness.Agent
	fresh     bool
	unproven  bool
	turn      context.Context
	workMu    sync.Mutex
	work      tui.Work
	job       string
	grants    map[string]bool
	edits     bool
	options   harness.Options
	principal func(context.Context, string, string, string) (harness.Agent, error)
	subagent  func(context.Context, string, string, string) (harness.Agent, error)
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
	a := app{ask: ask, ui: ui, repo: repoName(ctx), store: store}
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
		for i, h := range sessions {
			a.system(fmt.Sprintf("%d  %s · %s · %d messages", i+1, h.Updated.Local().Format("2006-01-02 15:04"), formatTarget(h.Harness, h.Model, h.Observed), len(h.Entries)))
		}
		n, err := strconv.Atoi(strings.TrimSpace(ask(tui.Prompt{Kind: tui.Question, Text: "Session to resume: "})))
		if err != nil || n < 1 || n > len(sessions) {
			return errors.New("invalid session")
		}
		a.history = sessions[n-1]
		for _, entry := range a.history.Entries {
			a.ui.Entry(tuiRole(entry.Role), entry.Title, entry.Text)
		}
		if count := markInterrupted(&a.history); count > 0 {
			if err := store.Save(&a.history); err != nil {
				return err
			}
			a.system(fmt.Sprintf("Warning: marked %d running job(s) as interrupted; check git status.", count))
		}
	} else if len(os.Args) == 2 {
		requestedTarget = os.Args[1]
	}
	a.system("Discovering sessions and models…")
	models, aliases, unavailable := harness.Discover(ctx)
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
	a.coord.Defaults, err = store.Defaults()
	if err != nil {
		return err
	}
	if requestedTarget != "" {
		if name, model, err := a.coord.Target(requestedTarget); err == nil {
			a.history.Harness, a.history.Model = name, model
		} else {
			a.history.Harness, a.history.Model, _ = strings.Cut(requestedTarget, "/")
		}
	}
	if a.history.Harness == "" {
		for _, name := range harness.DefaultOrder() {
			if len(models[name]) > 0 {
				a.history.Harness = name
				break
			}
		}
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	channel, stop, err := bridge.Listen(a.coord)
	if err != nil {
		return err
	}
	defer stop()
	a.options = harness.Options{Mode: a.options.Mode, Executable: path, Endpoint: channel.Endpoint, Secret: channel.Secret, Approve: a.approve, Ask: a.questions, Notify: a.system, Progress: a.progress}
	if a.history.ID != "" && a.history.NativeID == "" {
		a.system("No recoverable native session ID. History is loaded; use /model to start another thread.")
	} else if err := a.open(ctx, a.history.Harness, a.history.Model, a.history.NativeID); err != nil {
		a.fail(err.Error() + " · Use /model to start another thread.")
	}
	defer func() {
		if a.agent != nil {
			a.agent.Close()
		}
	}()
	a.updateStatus()
	a.system(help)
	if a.coord.Principal != nil {
		a.system(principalPaused)
	} else if a.coord.Paused != nil {
		a.system(delegatePaused)
	}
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
	return formatTarget(a.history.Harness, a.history.Model, a.history.Observed)
}

func (a *app) updateStatus() {
	state := ""
	if a.coord != nil && (a.coord.Principal != nil || a.coord.Paused != nil) {
		state = "Paused: quota"
	}
	a.ui.SetStatus(tui.Status{Target: a.activeTarget(), Repo: a.repo, State: state, Mode: string(a.options.Mode)})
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
		if h.Jobs[i].State == session.StateRunning {
			h.Jobs[i].State = session.StateInterrupted
			count++
		}
	}
	return count
}

func (a *app) open(ctx context.Context, name, model, resume string) error {
	if len(a.coord.Models()[name]) == 0 || model != "" && !a.coord.Available(name, model) {
		return fmt.Errorf("target unavailable: %s/%s", name, model)
	}
	open := a.principal
	if open == nil {
		open = a.options.Open
	}
	agent, err := open(ctx, name, model, resume)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if a.agent != nil {
		a.agent.Close()
	}
	a.agent, a.fresh, a.unproven = agent, resume == "", resume == ""
	a.history.Harness, a.history.Model, a.history.NativeID, a.history.Observed = name, model, agent.ID(), agent.Model()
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
	a.work.Agent, a.work.Tool = agent, ""
	w := a.work
	a.workMu.Unlock()
	a.ui.SetWork(w)
}

func (a *app) progress(tool string) {
	a.workMu.Lock()
	if a.work.Cancel == nil {
		a.workMu.Unlock()
		return
	}
	a.work.Tool = tool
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

func (a *app) cancelled() bool { return a.turn != nil && a.turn.Err() != nil }

func (a *app) opening(ctx context.Context, open func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(a.turn, cancel)
	err := open(ctx)
	if err != nil {
		cancel()
	}
	if !stop() {
		return a.turn.Err()
	}
	return err
}

func (a *app) openThread(ctx context.Context) error {
	resume := a.history.NativeID
	if a.fresh {
		resume = ""
	}
	err := a.open(ctx, a.history.Harness, a.history.Model, resume)
	if a.unproven && errors.Is(err, harness.ErrSessionNotFound) {
		return a.open(ctx, a.history.Harness, a.history.Model, "")
	}
	return err
}

func (a *app) reopen(ctx context.Context) error {
	a.system("Restarting " + a.history.Harness + "…")
	err := a.opening(ctx, a.openThread)
	if a.cancelled() {
		return a.turn.Err()
	}
	if err != nil {
		return fmt.Errorf("could not reopen the native thread: %w. Use /model to start another thread", err)
	}
	return nil
}

func (a *app) observe() {
	if model := a.agent.Model(); model != "" && model != a.history.Observed {
		a.history.Observed = model
		a.systemMessage("Orchestrator · " + a.history.Harness + " · observed " + model)
		a.updateStatus()
	}
}

func (a *app) systemMessage(line string) {
	a.history.Entries = append(a.history.Entries, session.Entry{Role: session.RoleSystem, Text: line})
	a.system(line)
}

func (a *app) errorMessage(line string) {
	a.history.Entries = append(a.history.Entries, session.Entry{Role: session.RoleError, Text: line})
	a.fail(line)
}

func (a *app) replyMessage(line string) {
	a.history.Entries = append(a.history.Entries, session.Entry{Role: session.RoleOrchestrator, Title: a.activeTarget(), Text: line})
	a.ui.Entry(tui.RoleOrchestrator, a.activeTarget(), line)
}

func (a *app) save() error {
	if a.agent != nil {
		a.history.NativeID = a.agent.ID()
	}
	a.history.Paused, a.history.Principal, a.history.Handoff = a.coord.Paused, a.coord.Principal, a.coord.Handoff
	return a.store.Save(&a.history)
}

func (a *app) chat(ctx context.Context, text string) error {
	c := a.coord
	cmd, arg, _ := strings.Cut(text, " ")
	arg = strings.TrimSpace(arg)
	resume := cmd == "/model" || (cmd == "/retry" && arg == "")
	switch {
	case resume && c.Principal == nil:
		a.system("Orchestrator is not paused. For a paused delegation use /retry CLI/model.")
		return nil
	case cmd == "/retry" && !resume:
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
	if !resume && cmd != "/retry" {
		a.history.Goals = append(a.history.Goals, text)
	}
	a.history.Entries = append(a.history.Entries, session.Entry{Role: session.RoleUser, Text: text})
	baseHead, headErr := changes.Head(ctx)
	if err := a.save(); err != nil {
		return err
	}
	var cancel context.CancelFunc
	a.turn, cancel = context.WithCancel(ctx)
	defer cancel()
	a.setWork(tui.Work{Agent: "Orchestrator · " + a.activeTarget(), Cancel: cancel})
	defer func() { a.setWork(tui.Work{}) }()
	work := func(_ context.Context, job session.Job, task string) (string, string, error) {
		return a.worker(ctx, job, task)
	}
	var persistErr error
	show := func(j session.Job) {
		if ctx.Err() != nil {
			return
		}
		a.record(j)
		if j.State != session.StateRunning {
			if persistErr = a.save(); persistErr != nil {
				return
			}
		}
		label := jobLabel(j)
		a.history.Entries = append(a.history.Entries, session.Entry{Role: session.RoleSubagent, Title: label, Text: j.Result})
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
		text, err := a.agent.Turn(a.turn, input)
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
		_, err = c.Resume(a.turn, turn, work, show)
	case cmd == "/retry":
		gitStatus, _ := changes.Status(ctx)
		h := a.history
		h.Paused = nil
		_, err = c.Retry(a.turn, arg, session.Handoff(&h, gitStatus), turn, work, show)
	default:
		_, err = c.Chat(a.turn, instructions+text, turn, work, show)
	}
	if persistErr != nil {
		return persistErr
	}
	a.history.TurnDiff = recordDiff(ctx, baseHead, headErr)
	a.updateStatus()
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
	baseHead, headErr := changes.Head(ctx)
	defer func() {
		if ctx.Err() == nil {
			if a.history.Diffs == nil {
				a.history.Diffs = map[string]string{}
			}
			a.history.Diffs[job.ID] = recordDiff(ctx, baseHead, headErr)
		}
	}()
	a.working("Subagent · " + formatTarget(job.Harness, job.Model, ""))
	a.job = job.ID
	defer func() { a.job = "" }()
	open := a.subagent
	if open == nil {
		open = harness.Options{Mode: a.options.Mode, Approve: a.approve, Ask: a.questions, Notify: a.system, Progress: a.progress}.Open
	}
	var worker harness.Agent
	err := a.opening(ctx, func(ctx context.Context) error {
		agent, err := open(ctx, job.Harness, job.Model, job.Native)
		if err == nil {
			worker = agent
		}
		return err
	})
	if worker != nil {
		defer worker.Close()
	}
	if err != nil {
		if harness.Quota(err) {
			return "", "", session.ErrQuota
		}
		return "", "", err
	}
	if id := worker.ID(); id != job.Native {
		if job, err = a.coord.Attach(job.ID, id); err == nil {
			a.record(job)
			err = a.save()
		}
		if err != nil {
			return "", "", err
		}
	}
	text, err := worker.Turn(a.turn, task)
	observed := worker.Model()
	if harness.Quota(err) {
		err = fmt.Errorf("%w: %w", session.ErrQuota, err)
	}
	return text, observed, err
}

func (a *app) record(j session.Job) {
	for i := range a.history.Jobs {
		if a.history.Jobs[i].ID == j.ID {
			a.history.Jobs[i] = j
			return
		}
	}
	a.history.Jobs = append(a.history.Jobs, j)
}

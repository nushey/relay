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

	"github.com/nushey/relay/internal/bridge"
	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const instructions = "For delegation, use only the Relay MCP server's list_models and delegate tools, including when a skill requests native delegation. Set automatic=true and optional role (plan, implement, review) when you choose the model. Honor a user-specified destination exactly with automatic=false. Never launch background work. Queue at most one delegation per turn. When queued, end the turn immediately without editing, polling, or executing further tools. Relay runs it and returns its ID and state in this thread; read agent_result and report the outcome or ask the user when a decision or approval is needed.\n\n"

const help = `/models · /model [CLI/model] · /default [plan|implement|review|*] CLI/model|-
/mode [ask|auto|yolo] · /jobs · /diff [id] · /retry [CLI/model] · /help · /exit`

var commands = []string{"/model", "/models", "/default", "/mode", "/jobs", "/diff", "/retry", "/help", "/exit"}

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
	if a.options.Mode = harness.Mode(store.Mode()); !a.options.Mode.Valid() {
		a.options.Mode = harness.ModeAsk
	}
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
			model := h.Model
			if model == "" {
				model = h.Observed
			}
			a.system(fmt.Sprintf("%d  %s · %s/%s · %d messages", i+1, h.Updated.Local().Format("2006-01-02 15:04"), h.Harness, model, len(h.Messages)))
		}
		n, err := strconv.Atoi(strings.TrimSpace(ask(tui.Prompt{Kind: tui.Question, Text: "Session to resume: "})))
		if err != nil || n < 1 || n > len(sessions) {
			return errors.New("invalid session")
		}
		a.history = sessions[n-1]
		for _, line := range a.history.Messages {
			a.replay(line)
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
		for _, name := range []string{"codex", "claude", "agy"} {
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

func (a *app) activeTarget() string {
	model := a.history.Observed
	if model == "" {
		model = a.history.Model
	}
	if a.history.Harness == "" {
		return ""
	}
	if model == "" {
		return a.history.Harness
	}
	return a.history.Harness + "/" + model
}

func (a *app) updateStatus() {
	state := ""
	if a.coord != nil && (a.coord.Principal != nil || a.coord.Paused != nil) {
		state = "Paused: quota"
	}
	a.ui.SetStatus(tui.Status{Target: a.activeTarget(), Repo: a.repo, State: state, Mode: string(a.options.Mode)})
}

func (a *app) publishModels() {
	if a.coord == nil {
		return
	}
	var list []string
	for _, name := range slices.Sorted(maps.Keys(a.coord.Models())) {
		for _, model := range a.coord.Models()[name] {
			list = append(list, name+"/"+model)
		}
	}
	a.ui.SetModels(list)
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

func (a *app) replay(line string) {
	switch {
	case strings.HasPrefix(line, "> "):
		a.ui.Entry(tui.RoleUser, "", strings.TrimPrefix(line, "> "))
	case strings.HasPrefix(line, "["):
		a.ui.Entry(tui.RoleSubagent, "", line)
	case strings.HasPrefix(line, "Orchestrator · "), strings.HasPrefix(line, "Switched to "), line == turnCancelled:
		a.system(line)
	default:
		a.ui.Entry(tui.RoleOrchestrator, a.activeTarget(), line)
	}
}

func markInterrupted(h *session.History) int {
	count := 0
	for i := range h.Jobs {
		if h.Jobs[i].State == "running" {
			h.Jobs[i].State = "interrupted"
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

func (a *app) working(agent string) {
	a.work.Agent, a.work.Tool = agent, ""
	a.ui.SetWork(a.work)
}

func (a *app) progress(tool string) {
	a.work.Tool = tool
	a.ui.SetWork(a.work)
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

func (a *app) command(ctx context.Context, text string) (bool, error) {
	cmd, args, _ := strings.Cut(text, " ")
	args = strings.TrimSpace(args)
	c := a.coord
	switch cmd {
	case "/help":
		a.system(help)
	case "/models":
		a.publishModels()
		var lines []string
		for _, name := range slices.Sorted(maps.Keys(c.Models())) {
			for _, model := range c.Models()[name] {
				lines = append(lines, name+"/"+model)
			}
		}
		if len(lines) > 0 {
			a.system(strings.Join(lines, "\n"))
		}
	case "/model":
		if args == "" {
			model := a.history.Model
			if model == "" {
				model = a.history.Observed
			}
			a.system("Orchestrator · " + a.history.Harness + "/" + model)
			return true, nil
		}
		name, model, err := c.Target(args)
		if err != nil {
			return true, err
		}
		a.history.Paused, a.history.Principal = c.Paused, c.Principal
		gitStatus, _ := changes.Status(ctx)
		handoff := session.Handoff(&a.history, gitStatus)
		if err = a.open(ctx, name, model, ""); err != nil {
			return true, err
		}
		c.Handoff = handoff
		a.systemMessage("Switched to " + name + "/" + model + ". Previous history remains available in Relay.")
		if c.Principal != nil {
			return false, nil
		}
		if a.history.ID != "" {
			return true, a.save()
		}
	case "/mode":
		if args == "" {
			a.system("Mode · " + string(a.options.Mode))
			return true, nil
		}
		return true, a.setMode(ctx, harness.Mode(args))
	case "/default":
		if args == "" {
			if len(c.Defaults) == 0 {
				a.system("No defaults configured.")
			} else {
				for _, key := range slices.Sorted(maps.Keys(c.Defaults)) {
					a.system(key + " → " + c.Defaults[key])
				}
			}
			return true, nil
		}
		key, value, _ := strings.Cut(args, " ")
		value = strings.TrimSpace(value)
		if !session.ValidDefaultKey(key) {
			return true, errors.New("usage: /default [plan|implement|review|*] CLI/model|-")
		}
		if value == "" {
			if v := c.Defaults[key]; v != "" {
				a.system(key + " → " + v)
			} else {
				a.system("No default for " + key)
			}
			return true, nil
		}
		if value == "-" {
			delete(c.Defaults, key)
		} else {
			name, model, err := c.Target(value)
			if err != nil {
				return true, err
			}
			value = name + "/" + model
			c.Defaults[key] = value
		}
		if err := a.store.SaveDefaults(c.Defaults); err != nil {
			return true, err
		}
		a.system("/default · " + key + " → " + value)
	case "/jobs":
		if len(a.history.Jobs) == 0 {
			a.system("No delegations yet.")
			return true, nil
		}
		for _, job := range a.history.Jobs {
			body := strings.TrimRight(job.Result+"\n"+job.Error, "\n")
			a.ui.Entry(tui.RoleSubagent, jobLabel(job), body)
		}
	case "/diff":
		if args == "" {
			head, err := changes.Head(ctx)
			if errors.Is(err, changes.ErrOutsideRepository) {
				a.system("Not a Git repository: diff unavailable.")
				return true, nil
			}
			if err != nil {
				return true, err
			}
			current, err := changes.DiffFrom(ctx, head)
			if err != nil {
				return true, err
			}
			a.diff("Current state", describe(current, nil))
			if a.history.TurnDiff != "" {
				a.diff("Changes during the last turn", a.history.TurnDiff)
			}
		} else if diff, ok := a.history.Diffs[args]; ok {
			a.diff("Changes during delegation "+args, diff)
		} else {
			return true, errors.New("unknown delegation")
		}
	case "/retry":
		return false, nil
	default:
		name := strings.Fields(cmd)[0]
		if strings.ContainsAny(name[1:], `/\.`) {
			return false, nil
		}
		message := "unknown command " + name + ". "
		if match := closest(name); match != "" {
			message += "Did you mean " + match + "? "
		}
		return true, errors.New(message + "See /help")
	}
	return true, nil
}

func (a *app) setMode(ctx context.Context, mode harness.Mode) error {
	if !mode.Valid() {
		return errors.New("usage: /mode [ask|auto|yolo]")
	}
	previous := a.options.Mode
	a.options.Mode = mode
	if a.agent != nil {
		a.agent.Close()
	}
	if a.agent != nil || a.history.NativeID != "" || a.history.ID == "" {
		if err := a.openThread(ctx); err != nil {
			a.options.Mode = previous
			return fmt.Errorf("mode is still %s: %w", previous, err)
		}
	}
	a.updateStatus()
	a.system("Mode · " + string(mode) + " · " + map[harness.Mode]string{
		harness.ModeAsk:  "commands and file edits need your approval",
		harness.ModeAuto: "each CLI decides what needs your approval",
		harness.ModeYolo: "commands and file edits run without approval",
	}[mode])
	if a.history.ID != "" {
		if err := a.save(); err != nil {
			return err
		}
	}
	return a.store.SaveMode(string(mode))
}

func closest(name string) string {
	best, found := 3, ""
	for _, command := range commands {
		if d := distance(name, command); d < best {
			best, found = d, command
		}
	}
	return found
}

func distance(a, b string) int {
	rows := make([][]int, len(a)+1)
	for i := range rows {
		rows[i] = make([]int, len(b)+1)
		rows[i][0] = i
		for j := 1; j <= len(b); j++ {
			if i == 0 {
				rows[i][j] = j
				continue
			}
			cost := rows[i-1][j-1]
			if a[i-1] != b[j-1] {
				cost++
			}
			rows[i][j] = min(cost, rows[i-1][j]+1, rows[i][j-1]+1)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				rows[i][j] = min(rows[i][j], rows[i-2][j-2]+1)
			}
		}
	}
	return rows[len(a)][len(b)]
}

func jobLabel(j session.Job) string {
	label := fmt.Sprintf("[%s] %s/%s · %s", j.ID, j.Harness, j.Model, j.State)
	if j.State != "running" {
		if j.Observed == "" {
			return label + " · unverified model"
		}
		label += " · observed " + j.Observed
	}
	return label
}

func (a *app) systemMessage(line string) {
	a.history.Messages = append(a.history.Messages, line)
	a.system(line)
}

func (a *app) errorMessage(line string) {
	a.history.Messages = append(a.history.Messages, line)
	a.fail(line)
}

func (a *app) replyMessage(line string) {
	a.history.Messages = append(a.history.Messages, line)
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
	a.history.Messages = append(a.history.Messages, "> "+text)
	baseHead, headErr := changes.Head(ctx)
	if err := a.save(); err != nil {
		return err
	}
	var cancel context.CancelFunc
	a.turn, cancel = context.WithCancel(ctx)
	defer cancel()
	a.work.Cancel = cancel
	a.working("Orchestrator · " + a.activeTarget())
	defer func() {
		a.work = tui.Work{}
		a.ui.SetWork(a.work)
	}()
	work := func(_ context.Context, job session.Job, task string) (string, string, error) {
		return a.worker(ctx, job, task)
	}
	var persistErr error
	show := func(j session.Job) {
		if ctx.Err() != nil {
			return
		}
		a.record(j)
		if j.State != "running" {
			if persistErr = a.save(); persistErr != nil {
				return
			}
		}
		label := jobLabel(j)
		a.history.Messages = append(a.history.Messages, label)
		if j.Result != "" {
			a.history.Messages = append(a.history.Messages, j.Result)
		}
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
	if headErr == nil {
		diff, diffErr := changes.DiffFrom(ctx, baseHead)
		a.history.TurnDiff = describe(diff, diffErr)
	} else if errors.Is(headErr, changes.ErrOutsideRepository) {
		a.history.TurnDiff = "Not a Git repository: diff unavailable."
	} else {
		a.history.TurnDiff = describe("", headErr)
	}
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

func (a *app) worker(ctx context.Context, job session.Job, task string) (string, string, error) {
	baseHead, headErr := changes.Head(ctx)
	defer func() {
		if ctx.Err() == nil {
			if a.history.Diffs == nil {
				a.history.Diffs = map[string]string{}
			}
			if headErr == nil {
				diff, diffErr := changes.DiffFrom(ctx, baseHead)
				a.history.Diffs[job.ID] = describe(diff, diffErr)
			} else {
				a.history.Diffs[job.ID] = describe("", headErr)
			}
		}
	}()
	a.working(strings.TrimSuffix("Subagent · "+job.Harness+"/"+job.Model, "/"))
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

func (a *app) approve(p harness.Permission) bool {
	if a.cancelled() {
		return false
	}
	edit := len(p.Paths) != 0 && inProject(p.Paths)
	summary := p.Action + ": " + p.Detail
	if p.Grant != "" && a.grants[p.Grant] || edit && a.edits {
		a.system("Allowed for this session · " + summary)
		return true
	}
	a.system(a.work.Agent + " wants to " + p.Action + ":\n" + p.Detail)
	prompt := tui.Prompt{Kind: tui.Permission, Text: "Allow? [y once/N] ", Session: p.Grant != "" || edit}
	if prompt.Session {
		prompt.Text = "Allow? [y once/s session/N] "
	}
	answer := strings.ToLower(strings.TrimSpace(a.ask(prompt)))
	if a.cancelled() {
		return false
	}
	switch {
	case answer == "y":
		return true
	case answer == "s" && prompt.Session:
		if edit {
			a.edits = true
		} else {
			if a.grants == nil {
				a.grants = map[string]bool{}
			}
			a.grants[p.Grant] = true
		}
		return true
	}
	if a.job != "" {
		a.coord.Deny(a.job, summary)
	}
	return false
}

func inProject(paths []string) bool {
	root, err := changes.Root(context.Background())
	if err != nil || root == "" {
		root, err = os.Getwd()
	}
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	return err == nil && !slices.ContainsFunc(paths, func(path string) bool { return !inside(root, path) })
}

func inside(root, path string) bool {
	path, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	missing := ""
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			path = filepath.Join(resolved, missing)
			break
		}
		if _, linkErr := os.Lstat(path); linkErr == nil || !errors.Is(err, os.ErrNotExist) || filepath.Dir(path) == path {
			return false
		}
		path, missing = filepath.Dir(path), filepath.Join(filepath.Base(path), missing)
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(relative) {
		return false
	}
	for ; relative != "."; relative = filepath.Dir(relative) {
		if info, err := os.Lstat(filepath.Join(root, relative)); err == nil && info.Mode()&os.ModeIrregular != 0 {
			return false
		}
	}
	return true
}

func (a *app) questions(questions []harness.Question) (map[string][]string, bool) {
	if a.cancelled() {
		return nil, false
	}
	answers := map[string][]string{}
	for i, q := range questions {
		a.system(strings.TrimSuffix(fmt.Sprintf("Question %d/%d · %s", i+1, len(questions), q.Header), " · "))
		a.system(q.Text)
		for n, c := range q.Choices {
			a.system(strings.TrimSuffix(fmt.Sprintf("%d. %s: %s", n+1, c.Label, c.Description), ": "))
		}
		hint := "Answer"
		if len(q.Choices) > 0 {
			hint = "Option number"
			if q.Multiple {
				hint = "Comma-separated option numbers"
			}
			if q.Other {
				hint += " or custom answer"
			}
		}
		for {
			text := strings.TrimSpace(a.ask(tui.Prompt{Kind: tui.Question, Text: hint + " (empty or Esc cancels): ", Secret: q.Secret}))
			if text == "" {
				return nil, false
			}
			if values, ok := choose(q, text); ok {
				answers[q.ID] = values
				break
			}
			a.fail("Invalid answer")
		}
	}
	return answers, true
}

func choose(q harness.Question, text string) ([]string, bool) {
	var picked []string
	for _, part := range strings.Split(text, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 1 || n > len(q.Choices) {
			picked = nil
			break
		}
		picked = append(picked, q.Choices[n-1].Label)
	}
	if len(picked) == 1 || len(picked) > 1 && q.Multiple {
		return picked, true
	}
	if q.Other || len(q.Choices) == 0 {
		return []string{text}, true
	}
	return nil, false
}

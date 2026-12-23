package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const help = `/models · /model [CLI/model] · /default [CLI/model|-] · /new · /clear · /resume · /clean
/mode [ask|auto|yolo] · /skill [filter] · /jobs · /diff [id] · /retry [[job-id] CLI/model] · /usage · /help · /exit`

var commandHints = []tui.CommandHint{
	{Name: "/clean", Description: "Remove preserved conflict worktrees"},
	{Name: "/clear", Description: "Start a new conversation on the current model"},
	{Name: "/default", Description: "View, set, or clear the default startup model"},
	{Name: "/diff", Description: "Show Git diff for current state or a job"},
	{Name: "/exit", Description: "Quit Relay"},
	{Name: "/help", Description: "Show available commands"},
	{Name: "/jobs", Description: "List delegated jobs"},
	{Name: "/mode", Description: "View or set permission mode (ask|auto|yolo)"},
	{Name: "/model", Description: "Show or switch orchestrator model"},
	{Name: "/models", Description: "List available models"},
	{Name: "/new", Description: "Start a new conversation on the current model"},
	{Name: "/resume", Description: "Resume a saved session for this directory"},
	{Name: "/retry", Description: "Retry a paused turn or delegation"},
	{Name: "/skill", Description: "List or insert a skill for the active CLI"},
	{Name: "/usage", Description: "Show provider rate limits and usage"},
}

func TUIConfig() tui.Config {
	return tui.Config{
		PickTrigger:    "/model",
		FormatPick:     func(target string) string { return "/model " + target },
		DefaultTrigger: "/default",
		FormatDefault:  func(target string) string { return "/default " + target },
		SkillTrigger:   "/skill",
		FormatSkill:    func(name string) string { return "/" + name + " " },
		Commands:       commandHints,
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
		if a.coord != nil {
			lines := a.modelList()
			a.ui.SetModels(lines)
			if len(lines) > 0 {
				a.system(strings.Join(lines, "\n"))
			}
		}
	case "/model":
		if args == "" {
			a.system("Orchestrator · " + a.activeTarget())
			return true, nil
		}
		name, model, err := c.Target(args)
		if err != nil {
			return true, err
		}
		a.liveModeMu.Lock()
		defer a.liveModeMu.Unlock()
		state := c.Snapshot()
		a.history.Paused, a.history.PausedJobs, a.history.Principal = state.Paused, state.PausedJobs, state.Principal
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
			a.stateMu.Lock()
			mode, pending := a.options.Mode, a.pendingMode
			a.stateMu.Unlock()
			line := "Mode · " + string(mode)
			if pending != "" && pending != mode {
				line += " (pending: " + string(pending) + ")"
			}
			a.system(line)
			return true, nil
		}
		return true, a.setMode(ctx, harness.Mode(args))
	case "/default":
		if args == "" {
			if a.defaultTarget == "" {
				a.system("No default model configured.")
			} else {
				a.system("Default · " + a.defaultTarget)
			}
			return true, nil
		}
		if args == "-" {
			if err := a.store.SaveDefaultModel(""); err != nil {
				return true, err
			}
			a.setDefaultTarget("")
			a.system("Default model cleared.")
			return true, nil
		}
		name, model, err := c.Target(args)
		if err != nil {
			return true, err
		}
		target := name + "/" + model
		if err := a.store.SaveDefaultModel(target); err != nil {
			return true, err
		}
		a.setDefaultTarget(target)
		a.system("Default · " + target + " (used on next startup)")
	case "/new", "/clear":
		return true, a.resetSession(ctx)
	case "/resume":
		return true, a.resumeSession(ctx)
	case "/clean":
		removed := a.removeWorktrees(ctx, a.cleanableWorktrees())
		if removed == 0 {
			a.system("No preserved worktrees to clean.")
			return true, nil
		}
		a.system(fmt.Sprintf("Removed %d preserved worktree(s).", removed))
		a.activity.publish()
		if a.history.ID != "" {
			return true, a.save()
		}
	case "/skill":
		skills := a.activeSkills()
		if len(skills) > 0 {
			a.publishSkills()
		}
		if len(skills) == 0 {
			if a.history.Harness != "" {
				a.system("No skills available for " + a.history.Harness + ".")
			} else {
				a.system("No skills available.")
			}
			return true, nil
		}
		if args != "" {
			needle := strings.ToLower(args)
			var filtered []harness.Skill
			for _, s := range skills {
				if strings.Contains(strings.ToLower(s.Name), needle) || strings.Contains(strings.ToLower(s.Description), needle) {
					filtered = append(filtered, s)
				}
			}
			skills = filtered
			if len(skills) == 0 {
				a.system("No matching skills.")
				return true, nil
			}
		}
		lines := make([]string, 0, len(skills))
		for _, s := range skills {
			if s.Description != "" {
				lines = append(lines, "/"+s.Name+" · "+s.Description)
			} else {
				lines = append(lines, "/"+s.Name)
			}
		}
		a.system(strings.Join(lines, "\n"))
	case "/jobs":
		if len(a.history.Jobs) == 0 {
			a.system("No delegations yet.")
			return true, nil
		}
		for _, job := range a.history.Jobs {
			a.ui.Entry(tui.RoleSubagent, jobLabel(job), jobBody(job))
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
	case "/usage":
		return true, a.showUsage(ctx)
	default:
		name := strings.Fields(cmd)[0]
		if strings.ContainsAny(name[1:], `/\.`) {
			return false, nil
		}
		if a.hasActiveSkill(name[1:]) {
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
	a.liveModeMu.Lock()
	defer a.liveModeMu.Unlock()
	return a.setModeLocked(ctx, mode)
}

func (a *app) setModeLocked(ctx context.Context, mode harness.Mode) error {
	a.stateMu.Lock()
	previous := a.options.Mode
	a.stateMu.Unlock()
	return a.switchModeLocked(ctx, mode, previous)
}

func (a *app) switchModeLocked(ctx context.Context, mode, fallback harness.Mode) error {
	if !mode.Valid() {
		return errors.New("usage: /mode [ask|auto|yolo]")
	}
	if a.coord == nil {
		return errors.New("session not initialized")
	}
	a.stateMu.Lock()
	a.options.Mode = mode
	a.pendingMode = ""
	agent := a.agent
	hasThread := agent != nil || a.history.NativeID != "" || a.history.ID == ""
	a.stateMu.Unlock()
	if agent != nil {
		agent.Close()
	}
	if hasThread {
		if err := a.openThread(ctx); err != nil {
			a.stateMu.Lock()
			a.options.Mode = fallback
			a.stateMu.Unlock()
			a.updateStatus()
			return fmt.Errorf("mode is still %s: %w", fallback, err)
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
	best, bestDiff, found := 3, 0, ""
	for _, cmd := range commandHints {
		d := distance(name, cmd.Name)
		diff := max(len(name)-len(cmd.Name), len(cmd.Name)-len(name))
		if d < best || found != "" && d == best && diff < bestDiff {
			best, bestDiff, found = d, diff, cmd.Name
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

func (a *app) showUsage(ctx context.Context) error {
	if a.coord == nil {
		a.system("No authenticated providers available.")
		return nil
	}
	models := a.coord.Models()
	var names []string
	for _, name := range slices.Sorted(maps.Keys(models)) {
		if len(models[name]) > 0 {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		a.system("No authenticated providers available.")
		return nil
	}
	usageFn := a.usage
	if usageFn == nil {
		usageFn = registry.UsageAll
	}
	queryCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.activity.setWork(tui.Work{Agent: "Usage", Tool: "Checking provider limits…", Cancel: cancel})
	defer a.activity.setWork(tui.Work{})
	results := usageFn(queryCtx, names)
	if queryCtx.Err() != nil && ctx.Err() == nil {
		a.system("Usage check cancelled.")
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(results) == 0 {
		a.system("No usage information reported.")
		return nil
	}
	a.system(formatUsage(results, time.Now()))
	return nil
}

func formatUsage(results []harness.ProviderUsage, now time.Time) string {
	blocks := make([]string, 0, len(results))
	for _, u := range results {
		header := u.Provider
		if u.Plan != "" {
			header += " (" + u.Plan + ")"
		}
		lines := []string{header}
		for _, g := range u.Groups {
			indent := "  "
			if g.Name != "" {
				lines = append(lines, "  "+g.Name)
				indent = "    "
			}
			for _, w := range g.Windows {
				lines = append(lines, indent+formatUsageWindow(w, now))
			}
		}
		if u.Note != "" {
			lines = append(lines, "  "+u.Note)
		}
		if u.Err != "" {
			lines = append(lines, "  error: "+u.Err)
		}
		if len(u.Groups) == 0 && u.Note == "" && u.Err == "" {
			lines = append(lines, "  no usage limits reported")
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	return strings.Join(blocks, "\n\n")
}

func formatUsageWindow(w harness.UsageWindow, now time.Time) string {
	used := int(math.Round(w.UsedPercent))
	if used < 0 {
		used = 0
	} else if used > 100 {
		used = 100
	}
	left := 100 - used
	s := fmt.Sprintf("%d%% used (%d%% left)", used, left)
	if w.Label != "" {
		s = w.Label + ": " + s
	}
	if !w.ResetsAt.IsZero() {
		r, n := w.ResetsAt.Local(), now.Local()
		layout := "Jan 2 15:04"
		if r.Year() == n.Year() && r.YearDay() == n.YearDay() {
			layout = "15:04"
		}
		s += " · resets " + r.Format(layout)
	}
	return s
}

func jobLabel(j session.Job) string {
	label := fmt.Sprintf("[%s] %s/%s · %s", j.ID, j.Harness, j.Model, j.State)
	if j.State != session.StateRunning {
		if j.Observed == "" {
			return label + " · unverified model"
		}
		label += " · observed " + j.Observed
	}
	return label
}

func jobBody(j session.Job) string {
	var parts []string
	if j.Result != "" {
		parts = append(parts, j.Result)
	}
	if j.Error != "" {
		parts = append(parts, j.Error)
	}
	if len(j.ConflictFiles) > 0 {
		parts = append(parts, "Conflicts: "+strings.Join(j.ConflictFiles, ", "))
	}
	if j.WorktreePath != "" {
		parts = append(parts, "Preserved worktree: "+j.WorktreePath)
	}
	if j.PatchPath != "" {
		parts = append(parts, "Saved patch: "+j.PatchPath)
	}
	return strings.Join(parts, "\n")
}

package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const help = `/models · /model [CLI/model] · /default [plan|implement|review|*] CLI/model|-
/mode [ask|auto|yolo] · /skill [filter] · /jobs · /diff [id] · /retry [CLI/model] · /help · /exit`

var commandHints = []tui.CommandHint{
	{Name: "/default", Description: "View or set default role target"},
	{Name: "/diff", Description: "Show Git diff for current state or a job"},
	{Name: "/exit", Description: "Quit Relay"},
	{Name: "/help", Description: "Show available commands"},
	{Name: "/jobs", Description: "List delegated jobs"},
	{Name: "/mode", Description: "View or set permission mode (ask|auto|yolo)"},
	{Name: "/model", Description: "Show or switch orchestrator model"},
	{Name: "/models", Description: "List available models"},
	{Name: "/retry", Description: "Retry a paused turn or delegation"},
	{Name: "/skill", Description: "List or insert a skill for the active CLI"},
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

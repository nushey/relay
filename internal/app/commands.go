package app

import (
	"context"
	"errors"
	"strings"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/tui"
)

const help = `/models · /model [CLI/model] · /effort · /default [CLI/model|-] · /route [role] · /new · /clear · /renew · /resume · /clean
/mode [code|plan] · /permission [ask|auto|yolo] · /skill [filter] · /jobs · /base [branch|-] · /diff · /recover · /retry [[job-id] CLI/model] · /context · /mcp · /usage · /help · /exit`

var commandHints = []tui.CommandHint{
	{Name: "/base", Description: "View, set, or reset the /diff base branch"},
	{Name: "/clean", Description: "Remove preserved conflict worktrees"},
	{Name: "/clear", Description: "Start a new conversation on the current model"},
	{Name: "/context", Description: "Show how full the conversation context is"},
	{Name: "/default", Description: "View, set, or clear the default startup model"},
	{Name: "/diff", Description: "Review branch changes file by file"},
	{Name: "/effort", Description: "Choose the reasoning effort of the active model"},
	{Name: "/exit", Description: "Quit Relay"},
	{Name: "/help", Description: "Show available commands"},
	{Name: "/jobs", Description: "List delegated jobs"},
	{Name: "/mcp", Description: "List MCP servers of the active CLI"},
	{Name: "/mode", Description: "Choose the work mode (code|plan)"},
	{Name: "/model", Description: "Show or switch orchestrator model"},
	{Name: "/models", Description: "List available models"},
	{Name: "/new", Description: "Start a new conversation on the current model"},
	{Name: "/permission", Description: "View or set permission mode (ask|auto|yolo)"},
	{Name: "/recover", Description: "Choose how to continue after a quota pause"},
	{Name: "/renew", Description: "Start a clean chat that keeps the context"},
	{Name: "/resume", Description: "Resume a saved session for this directory"},
	{Name: "/retry", Description: "Retry a paused turn or delegation"},
	{Name: "/route", Description: "View, set, or clear delegation routes by role"},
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
	switch cmd {
	case "/help":
		a.system(help)
	case "/models":
		a.modelsCommand()
	case "/model":
		return a.modelCommand(ctx, args)
	case "/effort":
		return true, a.effortCommand(ctx, args)
	case "/mcp":
		return true, a.mcpCommand(ctx, args)
	case "/mode":
		return true, a.workModeCommand(args)
	case "/permission":
		return true, a.permissionCommand(ctx, args)
	case "/default":
		return true, a.defaultCommand(args)
	case "/route":
		return true, a.routeCommand(args)
	case "/new", "/clear":
		return true, a.startSession(ctx, false)
	case "/renew":
		return true, a.startSession(ctx, true)
	case "/resume":
		return true, a.resumeSession(ctx)
	case "/clean":
		return true, a.cleanCommand(ctx)
	case "/skill":
		a.skillCommand(args)
	case "/jobs":
		a.jobsCommand()
	case "/base":
		return true, a.baseCommand(ctx, args)
	case "/diff":
		return true, a.diffCommand(ctx)
	case "/recover":
		if args != "" {
			return true, errors.New("unknown command /recover " + args + ". /recover takes no arguments")
		}
		return a.recoverCommand(ctx)
	case "/retry":
		return false, nil
	case "/context":
		a.contextCommand()
	case "/usage":
		return true, a.usageCommand(ctx)
	default:
		return a.unknownCommand(cmd)
	}
	return true, nil
}

func (a *app) permissionCommand(ctx context.Context, args string) error {
	if args != "" {
		return a.modes.set(ctx, harness.Mode(args))
	}
	mode, pending := a.modes.state()
	line := "Permission · " + string(mode)
	if pending != "" && pending != mode {
		line += " (pending: " + string(pending) + ")"
	}
	a.system(line)
	return nil
}

func (a *app) unknownCommand(cmd string) (bool, error) {
	name := strings.Fields(cmd)[0]
	if strings.ContainsAny(name[1:], `/\.`) || a.hasActiveSkill(name[1:]) {
		return false, nil
	}
	message := "unknown command " + name + ". "
	if match := closest(name); match != "" {
		message += "Did you mean " + match + "? "
	}
	return true, errors.New(message + "See /help")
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

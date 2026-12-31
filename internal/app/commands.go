package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/tui"
)

type scope int

const (
	scopeNone scope = iota
	scopeTurn
	scopeConversation
)

type effect struct {
	scope scope
	apply func(context.Context) (handled bool, err error)
}

type invocation struct {
	args   string
	live   bool
	paused bool
}

type command struct {
	name, args, description string
	nonBlocking             bool
	run                     func(*app, context.Context, invocation) (effect, error)
}

var commandLines = [][]command{
	{
		{name: "/models", description: "List available models", run: func(a *app, _ context.Context, _ invocation) (effect, error) {
			a.modelsCommand()
			return effect{}, nil
		}},
		{name: "/model", args: "[CLI/model]", description: "Show or switch orchestrator model", run: (*app).modelRun},
		{name: "/effort", description: "Choose the reasoning effort of the active model", run: (*app).effortRun},
		{name: "/default", args: "[CLI/model|-]", description: "View, set, or clear the default startup model", run: func(a *app, _ context.Context, in invocation) (effect, error) {
			return effect{}, a.defaultCommand(in.args)
		}},
		{name: "/route", args: "[role]", description: "View, set, or clear delegation routes by role", run: func(a *app, _ context.Context, in invocation) (effect, error) {
			return effect{}, a.routeCommand(in.args)
		}},
		{name: "/new", description: "Start a new conversation on the current model", run: (*app).newRun},
		{name: "/clear", description: "Start a new conversation on the current model", run: (*app).newRun},
		{name: "/renew", description: "Start a clean chat that keeps the context", run: func(a *app, _ context.Context, _ invocation) (effect, error) {
			return change(scopeConversation, func(ctx context.Context) error { return a.startSession(ctx, true) }), nil
		}},
		{name: "/resume", description: "Resume a saved session for this directory", run: (*app).resumeRun},
		{name: "/clean", description: "Remove preserved conflict worktrees", run: func(a *app, _ context.Context, _ invocation) (effect, error) {
			return change(scopeTurn, a.cleanCommand), nil
		}},
	},
	{
		{name: "/mode", args: "[code|plan]", description: "Choose the work mode (code|plan)", run: func(a *app, _ context.Context, in invocation) (effect, error) {
			return effect{}, a.workModeCommand(in.args)
		}},
		{name: "/permission", args: "[ask|auto|yolo]", description: "View or set permission mode (ask|auto|yolo)", run: func(a *app, ctx context.Context, in invocation) (effect, error) {
			return effect{}, a.permissionCommand(ctx, in)
		}},
		{name: "/skill", args: "[filter]", description: "List or insert a skill for the active CLI", run: func(a *app, _ context.Context, in invocation) (effect, error) {
			a.skillCommand(in.args)
			return effect{}, nil
		}},
		{name: "/jobs", description: "List delegated jobs", run: func(a *app, _ context.Context, _ invocation) (effect, error) {
			a.jobsCommand()
			return effect{}, nil
		}},
		{name: "/base", args: "[branch|-]", description: "View, set, or reset the /diff base branch", run: func(a *app, ctx context.Context, in invocation) (effect, error) {
			return effect{}, a.baseCommand(ctx, in.args)
		}},
		{name: "/diff", description: "Review branch changes file by file", nonBlocking: true, run: func(a *app, ctx context.Context, _ invocation) (effect, error) {
			return effect{}, a.diffCommand(ctx)
		}},
		{name: "/recover", description: "Choose how to continue after a quota pause", run: (*app).recoverRun},
		{name: "/retry", args: "[[job-id] CLI/model]", description: "Retry a paused turn or delegation", run: (*app).retryRun},
		{name: "/context", description: "Show how full the conversation context is", run: func(a *app, _ context.Context, _ invocation) (effect, error) {
			a.contextCommand()
			return effect{}, nil
		}},
		{name: "/mcp", description: "List MCP servers of the active CLI", nonBlocking: true, run: func(a *app, ctx context.Context, in invocation) (effect, error) {
			return effect{}, a.mcpCommand(ctx, in)
		}},
		{name: "/usage", description: "Show provider rate limits and usage", nonBlocking: true, run: func(a *app, ctx context.Context, in invocation) (effect, error) {
			return effect{}, a.usageCommand(ctx, in.live)
		}},
		{name: "/help", description: "Show available commands", run: func(a *app, _ context.Context, _ invocation) (effect, error) {
			a.system(help)
			return effect{}, nil
		}},
		{name: "/exit", description: "Quit Relay", run: func(a *app, _ context.Context, _ invocation) (effect, error) {
			return change(scopeConversation, func(context.Context) error {
				a.quitting = true
				return nil
			}), nil
		}},
	},
}

var commands = slices.Concat(commandLines...)

var help string

func init() {
	lines := make([]string, len(commandLines))
	for i, line := range commandLines {
		usages := make([]string, len(line))
		for j, c := range line {
			usages[j] = strings.TrimSpace(c.name + " " + c.args)
		}
		lines[i] = strings.Join(usages, " · ")
	}
	help = strings.Join(lines, "\n")
}

func change(s scope, apply func(context.Context) error) effect {
	return effect{s, func(ctx context.Context) (bool, error) { return true, apply(ctx) }}
}

func (e effect) perform(ctx context.Context, err error) (handled bool, fatal error) {
	if err != nil || e.apply == nil {
		return true, err
	}
	return e.apply(ctx)
}

func findCommand(name string) (command, bool) {
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == name })
	if i < 0 {
		return command{}, false
	}
	return commands[i], true
}

func commandHints() []tui.CommandHint {
	hints := make([]tui.CommandHint, len(commands))
	for i, c := range commands {
		hints[i] = tui.CommandHint{Name: c.name, Description: c.description}
	}
	slices.SortFunc(hints, func(a, b tui.CommandHint) int { return strings.Compare(a.Name, b.Name) })
	return hints
}

func TUIConfig() tui.Config {
	return tui.Config{
		PickTrigger:    "/model",
		FormatPick:     func(target string) string { return "/model " + target },
		DefaultTrigger: "/default",
		FormatDefault:  func(target string) string { return "/default " + target },
		SkillTrigger:   "/skill",
		FormatSkill:    func(name string) string { return "/" + name + " " },
		Commands:       commandHints(),
	}
}

func splitCommand(text string) (name, args string) {
	at := strings.IndexFunc(text, unicode.IsSpace)
	if at < 0 {
		return text, ""
	}
	return text[:at], strings.TrimSpace(text[at:])
}

func (a *app) command(ctx context.Context, text string) (bool, error) {
	name, args := splitCommand(text)
	c, ok := findCommand(name)
	if !ok {
		return a.unknownCommand(name)
	}
	e, err := a.runCommand(ctx, c, invocation{args: args})
	return e.perform(ctx, err)
}

func (a *app) acceptCommand(ctx context.Context, text string, replaced func()) (run func()) {
	text = strings.TrimSpace(text)
	name, args := splitCommand(text)
	c, ok := findCommand(name)
	if !ok {
		return func() {
			if _, err := a.unknownCommand(name); err != nil {
				a.fail(err.Error())
			}
		}
	}
	w := waiting{name: c.name, text: text, order: a.changes.enter(), paused: !a.turnRunning() && a.coord.IsPaused(), replaced: replaced}
	release := func() {}
	if !c.nonBlocking {
		release = a.changes.hold()
	}
	return func() {
		defer release()
		e, err := a.runCommand(ctx, c, invocation{args: args, live: true, paused: w.paused})
		switch {
		case ctx.Err() != nil:
		case err != nil:
			a.fail(err.Error())
		case e.scope != scopeNone:
			notice := " applies when the turn ends."
			if e.scope == scopeConversation {
				notice = " stops the turn."
			}
			a.system(c.name + notice)
			w.effect = e
			a.changes.add(w)
		}
	}
}

func (a *app) turnRunning() bool { return a.modes.turnCtx() != nil }

func (a *app) runCommand(ctx context.Context, c command, in invocation) (effect, error) {
	if _, busy := a.running.LoadOrStore(c.name, true); busy {
		a.system(c.name + " is already running.")
		return effect{}, nil
	}
	defer a.running.Delete(c.name)
	return c.run(a, ctx, in)
}

func (a *app) progress(ctx context.Context, live bool, work tui.Work) (query context.Context, done func()) {
	query, cancel := context.WithCancel(ctx)
	if live {
		a.system(work.Tool)
		return query, cancel
	}
	work.Cancel = cancel
	a.activity.setWork(work)
	stopped := a.changes.stoppable(cancel)
	return query, func() {
		stopped()
		a.activity.setWork(tui.Work{})
		cancel()
	}
}

func (a *app) permissionCommand(ctx context.Context, in invocation) error {
	switch {
	case in.args == "":
	case in.live:
		return a.modes.change(ctx, harness.Mode(in.args))
	default:
		return a.modes.set(ctx, harness.Mode(in.args))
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
	for _, c := range commands {
		d := distance(name, c.name)
		diff := max(len(name)-len(c.name), len(c.name)-len(name))
		if d < best || found != "" && d == best && (diff < bestDiff || diff == bestDiff && c.name < found) {
			best, bestDiff, found = d, diff, c.name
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

package app

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/nushey/relay/internal/bridge"
	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func Run(ctx context.Context, args []string, ask func(tui.Prompt) string, ui tui.UI) error {
	if len(args) > 1 {
		return errors.New("usage: relay [resume | version | CLI/model]")
	}
	resuming := len(args) == 1 && args[0] == "resume"
	if !resuming {
		ui.SetStatus(tui.Status{Loading: "Starting…"})
	}
	fail := func(err error) error {
		if !resuming {
			ui.SetStatus(tui.Status{})
		}
		return err
	}
	store, err := session.OpenStore(ctx)
	if err != nil {
		return fail(err)
	}
	release, err := store.Lock()
	if err != nil {
		return fail(err)
	}
	defer release()
	a := newApp(store, ask, ui)
	a.usage = registry.UsageAll
	configureDemo(a)
	if !resuming {
		a.loading = "Starting…"
	}
	return a.start(ctx, args)
}

func (a *app) start(ctx context.Context, args []string) error {
	resuming := len(args) == 1 && args[0] == "resume"
	defer func() {
		a.statusMu.Lock()
		active := a.loading != ""
		a.statusMu.Unlock()
		if active {
			a.setLoading("")
		}
	}()
	var flush func()
	if !resuming && a.interactive() && a.ui.Emit != nil {
		origEmit := a.ui.Emit
		var deferMu sync.Mutex
		var deferred []tui.Entry
		buffering := true
		flush = func() {
			deferMu.Lock()
			if !buffering {
				deferMu.Unlock()
				return
			}
			buffering = false
			pending := deferred
			deferred = nil
			deferMu.Unlock()
			for _, e := range pending {
				origEmit(e)
			}
		}
		a.ui.Emit = func(e tui.Entry) {
			deferMu.Lock()
			if buffering {
				deferred = append(deferred, e)
				deferMu.Unlock()
				return
			}
			deferMu.Unlock()
			origEmit(e)
		}
		defer flush()
	}
	if !resuming && a.loading == "" {
		a.setLoading("Starting…")
	}
	a.repo, a.branch = repoName(ctx), changes.Branch(ctx)
	a.modes.load()
	a.refreshChanges(ctx, syncTimeout)
	a.updateStatus()
	var requestedTarget string
	if resuming {
		if resumed, err := a.resumeAtStartup(ctx); err != nil || !resumed {
			return err
		}
	} else if len(args) == 1 {
		requestedTarget = args[0]
	}
	if found, err := a.discover(ctx); err != nil || !found {
		return err
	}
	a.resolveStartupTarget(requestedTarget)
	a.setLoading("Starting session…")
	path, err := os.Executable()
	if err != nil {
		return err
	}
	channel, stop, err := bridge.Listen(a.coord)
	if err != nil {
		return err
	}
	defer stop()
	a.options = harness.Options{Executable: path, Endpoint: channel.Endpoint, Secret: channel.Secret, GrantRoot: projectRoot(ctx), Host: orchestratorHost{a}, ReportContext: true}
	a.openSession(ctx)
	defer a.modes.close()
	defer a.limits.start(ctx)()
	defer a.watchBranch(ctx)()
	if flush != nil {
		flush()
	}
	a.setLoading("")
	a.publishSkills()
	if !a.interactive() {
		a.system(help)
	}
	a.announcePause()
	a.warmQuota()
	a.ui.SetCycleMode(func() { a.modes.cycle(ctx) })
	a.ui.SetToggleWorkMode(a.toggleWorkMode)
	a.ui.SetCommand(func(text string, replaced func()) func() { return a.acceptCommand(ctx, text, replaced) })
	return a.converse(ctx)
}

func (a *app) resumeAtStartup(ctx context.Context) (bool, error) {
	sessions, skipped, err := a.listSessions()
	if err != nil {
		return false, err
	}
	if len(sessions) == 0 {
		if len(skipped) != 0 {
			return false, errors.New("no readable sessions in this project; skipped " + strings.Join(skipped, ", "))
		}
		return false, errors.New("no saved sessions in this project")
	}
	id := a.prompter.ask(tui.Prompt{Kind: tui.Select, Text: "Resume session", Options: sessionOptions(sessions, "")})
	if ctx.Err() != nil || id == "" {
		return false, nil
	}
	selected, interrupted, err := a.selectSession(sessions, id)
	if err != nil {
		return false, err
	}
	a.conversation.load(selected)
	a.updateStatus()
	a.replayHistory(selected.Entries, interrupted)
	a.activity.publish()
	return true, nil
}

func (a *app) discover(ctx context.Context) (bool, error) {
	a.setLoading("Discovering models…")
	if !a.interactive() {
		a.system("Discovering sessions and models…")
	}
	discover := a.discoverAll
	if discover == nil {
		discover = registry.DiscoverAll
	}
	discovery := discover(ctx)
	a.skills = discovery.Skills
	a.unavailable = discovery.Unavailable
	if len(discovery.Models) == 0 {
		a.setLoading("")
		if a.conversation.id() != "" {
			for _, name := range slices.Sorted(maps.Keys(a.unavailable)) {
				a.fail(name + " unavailable · " + unavailableReason(a.unavailable[name]))
			}
			a.prompter.ask(tui.Prompt{Kind: tui.Question, Text: "No CLI available. Press Enter to close history."})
			return false, nil
		}
		return false, setupError(a.unavailable)
	}
	a.coord = session.New(discovery.Models)
	a.coord.SetModelSpecs(modelSpecs(discovery.Specs))
	a.coord.Aliases = discovery.Aliases
	a.coord.Source = historySource{&a.conversation, a.store}
	a.coord.SetRoutes(a.loadRoutes())
	a.coord.Runtime = a.routingState
	a.coord.OnQueued = a.showQueuedJob
	restored := a.conversation.snapshot()
	a.coord.Restore(&restored)
	a.prepareWorktrees(ctx)
	a.publishModels()
	return true, nil
}

func setupError(unavailable map[string]registry.Unavailable) error {
	groups := map[registry.Reason][]string{}
	for _, name := range slices.Sorted(maps.Keys(unavailable)) {
		u := unavailable[name]
		line := "\n  " + name
		if u.Reason != registry.ReasonNotInstalled {
			line += " · " + unavailableReason(u)
		}
		groups[u.Reason] = append(groups[u.Reason], line)
	}
	text := "no CLI with available models"
	for _, group := range []struct {
		reason registry.Reason
		title  string
	}{
		{registry.ReasonAuth, "Authentication required:"},
		{registry.ReasonError, "Installed but failed to report models:"},
		{registry.ReasonNotInstalled, "Not installed (install at least one of " + strings.Join(registry.DefaultOrder(), ", ") + " and sign in):"},
	} {
		if lines := groups[group.reason]; len(lines) > 0 {
			text += "\n\n" + group.title + strings.Join(lines, "")
		}
	}
	return errors.New(text)
}

type historySource struct {
	*conversation
	*session.Store
}

func (a *app) converse(ctx context.Context) error {
	text, queued := "", false
	for ctx.Err() == nil && !a.quitting {
		a.changes.settle(ctx)
		if w, ok := a.changes.next(text != ""); ok {
			if err := a.applyWaiting(ctx, w); err != nil {
				return err
			}
			continue
		}
		if text == "" {
			if a.recoveryPending {
				a.recoveryPending = false
				if a.interactive() && a.coord.IsPaused() {
					if handled, err := a.recoverCommand(ctx); err != nil {
						if !handled {
							return err
						}
						a.fail(err.Error())
					}
					continue
				}
			}
			text, queued = a.askChat()
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		input := text
		text = ""
		if !queued && strings.HasPrefix(input, "/") {
			handled, err := a.command(ctx, input)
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
		if err := a.sendMessage(ctx, input); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) askChat() (text string, queued bool) {
	hold := a.holdQueue || a.holdChanged || a.coord.IsPaused()
	prompts, done := a.changes.wakeable()
	defer done()
	var fromQueue atomic.Bool
	text = strings.TrimSpace(a.prompter.ask(tui.Prompt{Kind: tui.Chat, Text: "> ", Hold: hold, Ctx: prompts, Queued: func() { fromQueue.Store(true) }}))
	if text != "" || prompts.Err() == nil {
		a.holdQueue, a.holdChanged = false, false
	}
	return text, fromQueue.Load()
}

func (a *app) sendMessage(ctx context.Context, text string) error {
	name, args := splitCommand(text)
	if _, agent := a.conversation.active(); agent == nil && !(name == "/retry" && args != "" && len(a.coord.PausedJobs) > 0) {
		a.system("Use /model CLI/model")
		return nil
	}
	return a.chat(ctx, text)
}

func (a *app) applyWaiting(ctx context.Context, w waiting) error {
	if w.effect.scope == scopeTurn && !w.paused && a.coord.IsPaused() {
		a.system(w.name + " was not applied: Relay is paused on quota.")
		return nil
	}
	chat := a.conversation.Active().Chat
	handled, err := w.effect.apply(ctx)
	if w.replaced != nil && !a.conversation.holds(chat) {
		w.replaced()
	}
	if w.effect.scope == scopeConversation {
		a.holdChanged = true
	}
	switch {
	case err != nil && !handled:
		return err
	case err != nil:
		a.fail(err.Error())
		a.holdChanged = true
	case !handled:
		return a.sendMessage(ctx, w.text)
	}
	return nil
}

func repoName(ctx context.Context) string {
	if root := projectRoot(ctx); root != "" {
		return filepath.Base(root)
	}
	return ""
}

func (a *app) loadDefault() (model, effort string) {
	model, effort, err := a.store.Default()
	if err != nil {
		a.fail("Warning: could not read saved default model: " + err.Error())
		return "", ""
	}
	return model, effort
}

func (a *app) resolveStartupTarget(requestedTarget string) {
	savedTarget, savedEffort := a.loadDefault()
	a.setDefault(savedTarget, savedEffort)
	h := a.conversation.snapshot()
	name, model, effort := h.Harness, h.Model, h.Effort
	if requestedTarget != "" {
		var err error
		if name, model, err = a.coord.Target(requestedTarget); err != nil {
			name, model, _ = strings.Cut(requestedTarget, "/")
		}
	} else if h.ID == "" && a.defaultTarget != "" {
		if defaultName, defaultModel, err := a.coord.Target(a.defaultTarget); err == nil {
			name, model, effort = defaultName, defaultModel, savedEffort
		} else {
			reason := ""
			cli, _, _ := strings.Cut(a.defaultTarget, "/")
			if u, ok := a.unavailable[cli]; ok {
				reason = " (" + unavailableReason(u) + ")"
			}
			a.fail("Warning: default model " + a.defaultTarget + " unavailable" + reason + "; falling back.")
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
	a.conversation.setEffort(a.supportedEffort(name, cmp.Or(model, h.Observed), effort))
}

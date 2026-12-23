package app

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/bridge"
	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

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
	a.modes.load()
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
	a.options = harness.Options{Executable: path, Endpoint: channel.Endpoint, Secret: channel.Secret, GrantRoot: projectRoot(ctx), Host: orchestratorHost{a}}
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
	a.ui.SetCycleMode(func() { a.modes.cycle(ctx) })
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

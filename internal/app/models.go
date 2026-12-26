package app

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/session"
)

func (a *app) modelList() []string {
	var list []string
	for _, name := range slices.Sorted(maps.Keys(a.coord.Models())) {
		for _, model := range a.coord.Models()[name] {
			list = append(list, name+"/"+model)
		}
	}
	return list
}

func (a *app) publishModels() {
	a.ui.SetModels(a.modelList())
}

func (a *app) modelsCommand() {
	lines := a.modelList()
	a.ui.SetModels(lines)
	if len(lines) > 0 {
		a.system(strings.Join(lines, "\n"))
	}
}

func (a *app) modelCommand(ctx context.Context, args string) (bool, error) {
	if args == "" {
		a.system("Orchestrator · " + a.conversation.target())
		return true, nil
	}
	c := a.coord
	name, model, err := c.Target(args)
	if err != nil {
		return true, err
	}
	effort, ok := a.chooseEffort(name, model, a.conversation.effectiveEffort())
	if !ok {
		return true, nil
	}
	defer a.modes.hold()()
	state := c.Snapshot()
	h := a.conversation.snapshot()
	h.Paused, h.PausedJobs, h.Principal = state.Paused, state.PausedJobs, state.Principal
	gitStatus, _ := changes.Status(ctx)
	handoff := session.Handoff(&h, gitStatus)
	if err = a.openOrchestrator(ctx, name, model, "", effort, true); err != nil {
		return true, err
	}
	c.Handoff = handoff
	a.systemMessage("Switched to " + name + "/" + model + ". Previous history remains available in Relay.")
	a.checkQuota(name)
	if c.Principal != nil {
		return false, nil
	}
	return true, a.saveStarted()
}

func (a *app) defaultCommand(args string) error {
	if args == "" {
		switch {
		case a.defaultTarget == "":
			a.system("No default model configured.")
		case a.defaultEffort == "":
			a.system("Default · " + a.defaultTarget)
		default:
			a.system("Default · " + a.defaultTarget + " (" + a.defaultEffort + ")")
		}
		return nil
	}
	if args == "-" {
		if err := a.store.SaveDefault("", ""); err != nil {
			return err
		}
		a.setDefault("", "")
		a.system("Default model cleared.")
		return nil
	}
	name, model, err := a.coord.Target(args)
	if err != nil {
		return err
	}
	effort, ok := a.chooseEffort(name, model, a.defaultEffort)
	if !ok {
		return nil
	}
	target := name + "/" + model
	if err := a.store.SaveDefault(target, effort); err != nil {
		return err
	}
	a.setDefault(target, effort)
	if effort != "" {
		target += " (" + effort + ")"
	}
	a.system("Default · " + target + " (used on next startup)")
	return nil
}

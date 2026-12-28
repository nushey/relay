package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/harness/registry"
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
	if len(a.unavailable) > 0 {
		lines = append(lines, "", "Unavailable at startup:")
		for _, name := range slices.Sorted(maps.Keys(a.unavailable)) {
			lines = append(lines, name+" · "+unavailableReason(a.unavailable[name]))
		}
	}
	if len(lines) > 0 {
		a.system(strings.Join(lines, "\n"))
	}
}

func unavailableReason(u registry.Unavailable) string {
	if u.Reason == registry.ReasonNotInstalled {
		return "not installed"
	}
	reason := strings.Join(strings.Fields(u.Message), " ")
	if u.Reason == registry.ReasonAuth {
		reason += " · run " + u.Login
	}
	return reason
}

func (a *app) resolveTarget(args string) (name, model string, err error) {
	name, model, err = a.coord.Target(args)
	if err != nil {
		cli, _, _ := strings.Cut(args, "/")
		if u, ok := a.unavailable[cli]; ok {
			err = fmt.Errorf("%w · %s", err, unavailableReason(u))
		}
	}
	return name, model, err
}

func (a *app) modelCommand(ctx context.Context, args string) (bool, error) {
	if args == "" {
		a.system("Orchestrator · " + a.conversation.target())
		return true, nil
	}
	c := a.coord
	name, model, err := a.resolveTarget(args)
	if err != nil {
		return true, err
	}
	effort, ok := a.chooseEffort(name, model, a.conversation.effectiveEffort())
	if !ok {
		return true, nil
	}
	defer a.modes.hold()()
	h := c.Current(a.conversation.snapshot())
	handoff := session.Handoff(&h)
	if err = a.openOrchestrator(ctx, name, model, "", effort, true); err != nil {
		return true, err
	}
	c.SetHandoff(handoff)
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
	name, model, err := a.resolveTarget(args)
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

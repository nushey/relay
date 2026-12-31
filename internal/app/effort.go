package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func modelSpecs(discovered map[string][]harness.ModelSpec) map[string][]session.ModelSpec {
	specs := make(map[string][]session.ModelSpec, len(discovered))
	for name, models := range discovered {
		for _, model := range models {
			specs[name] = append(specs[name], session.ModelSpec{ID: model.ID, DisplayName: model.DisplayName, Aliases: model.Aliases, Effort: session.EffortSpec(model.Effort)})
		}
	}
	return specs
}

func (a *app) effortRun(_ context.Context, in invocation) (effect, error) {
	if in.args != "" {
		return effect{}, errors.New("/effort takes no arguments; run /effort to choose a level")
	}
	h := a.conversation.snapshot()
	spec := a.coord.Efforts(h.Harness, cmp.Or(h.Model, h.Observed))
	target := a.conversation.target()
	if len(spec.Levels) == 0 {
		a.system("Effort · not supported by " + target)
		return effect{}, nil
	}
	if _, agent := a.conversation.active(); agent == nil {
		a.system("Use /model CLI/model")
		return effect{}, nil
	}
	chosen := a.askEffort(target, spec, a.conversation.effectiveEffort())
	if chosen == "" {
		return effect{}, nil
	}
	return change(scopeTurn, func(ctx context.Context) error { return a.applyEffort(ctx, chosen) }), nil
}

func (a *app) applyEffort(ctx context.Context, chosen string) error {
	defer a.modes.hold()()
	_, agent := a.conversation.active()
	if agent == nil {
		a.holdChanged = true
		a.system("Use /model CLI/model")
		return nil
	}
	h := a.conversation.snapshot()
	if err := a.coord.ValidateEffort(h.Harness, cmp.Or(h.Model, h.Observed), chosen); err != nil {
		return err
	}
	err := agent.SetEffort(ctx, chosen)
	switch {
	case errors.Is(err, harness.ErrLiveEffortUnsupported):
		if err := a.openThreadWithEffort(ctx, chosen); err != nil {
			a.updateStatus()
			return fmt.Errorf("effort unchanged: %w", err)
		}
	case err != nil:
		return err
	default:
		a.conversation.setEffort(chosen)
	}
	a.updateStatus()
	a.system("Effort · " + chosen)
	return a.saveStarted()
}

func (a *app) chooseEffort(name, model, current string) (effort string, ok bool) {
	spec := a.coord.Efforts(name, model)
	if len(spec.Levels) == 0 {
		return "", true
	}
	effort = a.askEffort(name+"/"+model, spec, current)
	return effort, effort != ""
}

func (a *app) askEffort(target string, spec session.EffortSpec, current string) string {
	active := spec.Levels[0]
	for _, level := range []string{current, spec.Default} {
		if slices.Contains(spec.Levels, level) {
			active = level
			break
		}
	}
	options := make([]tui.SelectOption, len(spec.Levels))
	for i, level := range spec.Levels {
		options[i] = tui.SelectOption{Label: level, Value: level, Active: level == active}
	}
	chosen := a.prompter.ask(tui.Prompt{Kind: tui.Select, Text: "Effort · " + target, Options: options})
	if chosen != "" && !slices.Contains(spec.Levels, chosen) {
		a.fail("Invalid effort choice.")
		return ""
	}
	return chosen
}

func (a *app) supportedEffort(name, model, effort string) string {
	if a.coord.ValidateEffort(name, model, effort) != nil {
		a.fail(fmt.Sprintf("Warning: effort %q is not supported by %s; using the default effort.", effort, formatTarget(name, model, "")))
		return ""
	}
	return effort
}

func (a *app) droppedEffortNotices(jobID, target string) map[string]string {
	var name, model string
	if target != "" {
		var err error
		if name, model, err = a.coord.Target(target); err != nil {
			return nil
		}
	}
	notices := map[string]string{}
	state := a.coord.Snapshot()
	for _, pause := range state.PausedJobs {
		job := state.Jobs[pause.Job]
		if target == "" {
			name, model = job.Harness, job.Model
		}
		if (jobID == "" || jobID == job.ID) && job.State == session.StatePaused && a.coord.ValidateEffort(name, model, job.Effort) != nil {
			notices[job.ID] = fmt.Sprintf("Effort %q is not supported by %s/%s; delegation %s uses the default effort.", job.Effort, name, model, job.ID)
		}
	}
	return notices
}

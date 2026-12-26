package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
)

func (a *app) open(ctx context.Context, name, model, resume string) error {
	return a.openOrchestrator(ctx, name, model, resume, a.conversation.effort(), true)
}

func (a *app) openOrchestrator(ctx context.Context, name, model, resume, effort string, announce bool) error {
	if a.coord == nil {
		return errors.New("session not initialized")
	}
	if len(a.coord.Models()[name]) == 0 || model != "" && !a.coord.Available(name, model) {
		return fmt.Errorf("target unavailable: %s/%s", name, model)
	}
	opts := a.options
	opts.Mode, _ = a.modes.state()
	opts.Effort = effort
	open := a.principal
	if open == nil {
		open = func(ctx context.Context, name, model, resume string) (harness.Agent, error) {
			return registry.Open(ctx, opts, name, model, resume)
		}
	}
	var agent harness.Agent
	release, err := a.opening(ctx, func(ctx context.Context) error {
		opened, err := open(ctx, name, model, resume)
		if err == nil {
			agent = opened
		}
		return err
	})
	if err != nil {
		if agent != nil {
			agent.Close()
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	a.conversation.swap(agent, release, name, model, effort, opts.Mode, resume == "")
	if announce {
		requested := "default"
		if model != "" {
			requested = "requested " + model
		}
		evidence := "unverified model"
		if agent.Model() != "" {
			evidence = "observed " + agent.Model()
		}
		a.system("Orchestrator · " + name + " · " + requested + " · " + evidence)
	}
	a.updateStatus()
	a.publishSkills()
	return nil
}

func (a *app) opening(ctx context.Context, open func(context.Context) error) (context.CancelFunc, error) {
	ctx, release := context.WithCancel(ctx)
	turn := a.modes.turnCtx()
	stop := func() bool { return true }
	if turn != nil {
		stop = context.AfterFunc(turn, release)
	}
	stopClosing := context.AfterFunc(a.modes.closing, release)
	err := open(ctx)
	if !stop() {
		err = turn.Err()
	}
	if !stopClosing() {
		err = a.modes.closing.Err()
	}
	if err != nil {
		release()
	}
	return release, err
}

func (a *app) openThread(ctx context.Context) error {
	return a.openThreadWithEffort(ctx, a.conversation.effort())
}

func (a *app) openThreadWithEffort(ctx context.Context, effort string) error {
	harnessName, model, resume, unproven := a.conversation.thread()
	err := a.openOrchestrator(ctx, harnessName, model, resume, effort, true)
	if unproven && errors.Is(err, harness.ErrSessionNotFound) {
		return a.openOrchestrator(ctx, harnessName, model, "", effort, true)
	}
	return err
}

func (a *app) reopen(ctx context.Context) error {
	harnessName, _ := a.conversation.active()
	a.system("Restarting " + harnessName + "…")
	err := a.openThread(ctx)
	if turn := a.modes.turnCtx(); turn != nil && turn.Err() != nil {
		return turn.Err()
	}
	if err != nil {
		return fmt.Errorf("could not reopen the native thread: %w. Use /model to start another thread", err)
	}
	return nil
}

func (a *app) observe() {
	if name, model, changed := a.conversation.observe(); changed {
		a.systemMessage("Orchestrator · " + name + " · observed " + model)
		a.updateStatus()
	}
}

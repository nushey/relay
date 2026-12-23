package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
)

func (a *app) open(ctx context.Context, name, model, resume string) error {
	if a.coord == nil {
		return errors.New("session not initialized")
	}
	if len(a.coord.Models()[name]) == 0 || model != "" && !a.coord.Available(name, model) {
		return fmt.Errorf("target unavailable: %s/%s", name, model)
	}
	opts := a.options
	opts.Mode, _ = a.modes.state()
	open := a.principal
	if open == nil {
		open = func(ctx context.Context, name, model, resume string) (harness.Agent, error) {
			return registry.Open(ctx, opts, name, model, resume)
		}
	}
	agent, err := open(ctx, name, model, resume)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	a.conversation.swap(agent, name, model, opts.Mode, resume == "")
	requested := "default"
	if model != "" {
		requested = "requested " + model
	}
	evidence := "unverified model"
	if agent.Model() != "" {
		evidence = "observed " + agent.Model()
	}
	a.system("Orchestrator · " + name + " · " + requested + " · " + evidence)
	a.updateStatus()
	a.publishSkills()
	return nil
}

func (a *app) opening(ctx context.Context, open func(context.Context) error) error {
	turn := a.modes.turnCtx()
	if turn == nil {
		return open(ctx)
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(turn, cancel)
	err := open(ctx)
	if err != nil {
		cancel()
	}
	if !stop() {
		return turn.Err()
	}
	return err
}

func (a *app) openThread(ctx context.Context) error {
	harnessName, model, resume, unproven := a.conversation.thread()
	err := a.open(ctx, harnessName, model, resume)
	if unproven && errors.Is(err, harness.ErrSessionNotFound) {
		return a.open(ctx, harnessName, model, "")
	}
	return err
}

func (a *app) reopen(ctx context.Context) error {
	harnessName, _ := a.conversation.active()
	a.system("Restarting " + harnessName + "…")
	err := a.opening(ctx, a.openThread)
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

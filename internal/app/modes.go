package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/nushey/relay/internal/harness"
)

type workerSlot struct {
	label string
	mode  harness.Mode
	agent harness.Agent
}

func (a *app) loadMode() harness.Mode {
	saved, err := a.store.Mode()
	if err != nil {
		a.fail("Warning: could not read saved mode; using ask: " + err.Error())
		return harness.ModeAsk
	}
	if mode := harness.Mode(saved); mode.Valid() {
		return mode
	}
	return harness.ModeAsk
}

func nextMode(mode harness.Mode) harness.Mode {
	switch mode {
	case harness.ModeAsk:
		return harness.ModeAuto
	case harness.ModeAuto:
		return harness.ModeYolo
	default:
		return harness.ModeAsk
	}
}

func (a *app) cycleMode(ctx context.Context) {
	a.liveModeMu.Lock()
	if a.coord == nil {
		a.liveModeMu.Unlock()
		return
	}
	a.stateMu.Lock()
	inTurn := a.inTurn
	effective := a.options.Mode
	pending := a.pendingMode
	slots := slices.Collect(maps.Values(a.activeWorkers))
	turnCtx := a.turn
	a.stateMu.Unlock()
	_, principal := a.conversation.active()

	if !inTurn {
		next := nextMode(effective)
		err := a.setModeLocked(ctx, next)
		a.liveModeMu.Unlock()
		if err != nil {
			a.fail(err.Error())
		}
		return
	}

	next := nextMode(cmp.Or(pending, effective))
	isPrincipal := len(slots) == 0
	if isPrincipal {
		if next == effective {
			a.setPendingMode("")
			a.liveModeMu.Unlock()
			a.updateStatus()
			a.system("Mode · " + string(effective) + " (pending change cleared)")
			return
		}
		slots = []*workerSlot{{agent: principal, mode: effective}}
	}

	setCtx := turnCtx
	if setCtx == nil {
		setCtx = ctx
	}
	applied, behind := 0, 0
	var failures, stuck []string
	for _, slot := range slots {
		if slot.mode == next {
			applied++
			continue
		}
		err := setAgentMode(setCtx, slot.agent, next)
		if err == nil && isPrincipal && !a.conversation.setAgentMode(principal, next) {
			err = harness.ErrLiveModeUnsupported
		}
		if setCtx.Err() != nil && errors.Is(err, setCtx.Err()) {
			a.liveModeMu.Unlock()
			return
		}
		if err == nil {
			slot.mode = next
			applied++
			continue
		}
		behind++
		if !errors.Is(err, harness.ErrLiveModeUnsupported) {
			failures = append(failures, err.Error())
		}
		if slot.agent != nil {
			stuck = append(stuck, slot.label+" keeps running in "+string(slot.mode))
		}
	}

	line, save := "", false
	a.stateMu.Lock()
	switch {
	case next == effective:
		a.pendingMode = ""
		line = "Mode · " + string(effective) + " (pending change cleared)"
		failures = append(failures, stuck...)
	case behind == 0:
		a.options.Mode, a.pendingMode = next, ""
		line, save = "Mode · "+string(next)+" (applied live)", true
	case len(failures) > 0 && applied == 0:
		a.pendingMode = ""
	default:
		a.pendingMode = next
		line = "Mode · " + string(next) + " (pending for next turn)"
	}
	a.stateMu.Unlock()
	a.liveModeMu.Unlock()
	a.updateStatus()
	if save {
		if err := a.store.SaveMode(string(next)); err != nil {
			a.fail(err.Error())
		}
	}
	if line != "" {
		a.system(line)
	}
	for _, failure := range failures {
		a.fail(failure)
	}
}

func setAgentMode(ctx context.Context, agent harness.Agent, mode harness.Mode) error {
	if agent == nil {
		return harness.ErrLiveModeUnsupported
	}
	return agent.SetMode(ctx, mode)
}

func (a *app) setPendingMode(mode harness.Mode) {
	a.stateMu.Lock()
	a.pendingMode = mode
	a.stateMu.Unlock()
}

func (a *app) settleModeLocked() {
	a.stateMu.Lock()
	next := a.pendingMode
	settled := next != "" && len(a.activeWorkers) > 0
	for _, slot := range a.activeWorkers {
		settled = settled && slot.agent != nil && slot.mode == next
	}
	if settled {
		a.options.Mode, a.pendingMode = next, ""
	}
	a.stateMu.Unlock()
	if !settled {
		return
	}
	a.updateStatus()
	if err := a.store.SaveMode(string(next)); err != nil {
		a.fail(err.Error())
	}
	a.system("Mode · " + string(next) + " (applied live)")
}

func (a *app) startWorker(ctx context.Context, jobID, label string) harness.Mode {
	a.liveModeMu.Lock()
	a.stateMu.Lock()
	idle := len(a.activeWorkers) == 0
	a.stateMu.Unlock()
	if idle {
		a.applyPendingModeLocked(ctx)
	}
	a.stateMu.Lock()
	mode := cmp.Or(a.pendingMode, a.options.Mode)
	if a.activeWorkers == nil {
		a.activeWorkers = map[string]*workerSlot{}
	}
	a.activeWorkers[jobID] = &workerSlot{label: label, mode: mode}
	a.stateMu.Unlock()
	a.liveModeMu.Unlock()
	a.showWorkers()
	return mode
}

func (a *app) adoptWorker(ctx context.Context, jobID string, agent harness.Agent) {
	a.liveModeMu.Lock()
	defer a.liveModeMu.Unlock()
	a.stateMu.Lock()
	slot := a.activeWorkers[jobID]
	slot.agent = agent
	want := cmp.Or(a.pendingMode, a.options.Mode)
	a.stateMu.Unlock()
	if want != slot.mode {
		if turn := a.turnCtx(); turn != nil {
			ctx = turn
		}
		switch err := setAgentMode(ctx, agent, want); {
		case err == nil:
			slot.mode = want
		case ctx.Err() == nil:
			a.fail("Mode · " + string(want) + " not applied to " + slot.label + ", which runs in " + string(slot.mode) + ": " + err.Error())
		}
	}
	a.settleModeLocked()
}

func (a *app) finishWorker(jobID string) {
	a.liveModeMu.Lock()
	a.stateMu.Lock()
	delete(a.activeWorkers, jobID)
	a.stateMu.Unlock()
	a.settleModeLocked()
	a.liveModeMu.Unlock()
	a.showWorkers()
}

func (a *app) showWorkers() {
	a.stateMu.Lock()
	count, label := len(a.activeWorkers), ""
	for _, slot := range a.activeWorkers {
		label = slot.label
	}
	a.stateMu.Unlock()
	a.activity.setWorkers(count, label)
}

func (a *app) applyPendingModeLocked(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	a.stateMu.Lock()
	pending := a.pendingMode
	effective := a.options.Mode
	a.pendingMode = ""
	a.stateMu.Unlock()
	if pending == "" || pending == effective {
		return
	}
	if err := a.setModeLocked(ctx, pending); err != nil {
		a.fail(err.Error())
	}
}

func (a *app) syncAgentModeLocked(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil
	}
	a.stateMu.Lock()
	pending := a.pendingMode
	effective := a.options.Mode
	a.stateMu.Unlock()
	agent, agentMode := a.conversation.launched()
	if pending != "" && pending != effective {
		a.applyPendingModeLocked(ctx)
		return nil
	}
	if agent != nil && agentMode != "" && agentMode != effective {
		if err := a.switchModeLocked(ctx, effective, agentMode); err != nil {
			if saveErr := a.store.SaveMode(string(agentMode)); saveErr != nil {
				a.fail(saveErr.Error())
			}
			a.fail(err.Error())
			if _, agent = a.conversation.active(); agent != nil && !agent.Alive() {
				return a.reopen(ctx)
			}
		}
	}
	return nil
}

func (a *app) turnCtx() context.Context {
	a.stateMu.Lock()
	ctx := a.turn
	a.stateMu.Unlock()
	return ctx
}

func (a *app) cancelled() bool {
	ctx := a.turnCtx()
	return ctx != nil && ctx.Err() != nil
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
	a.stateMu.Unlock()
	if a.conversation.stop() {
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
	if err := a.saveStarted(); err != nil {
		return err
	}
	return a.store.SaveMode(string(mode))
}

func (a *app) yolo() bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.options.Mode == harness.ModeYolo && (a.pendingMode == "" || a.pendingMode == harness.ModeYolo)
}

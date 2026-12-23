package agy

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/process"
)

func (a *agent) setMode(ctx context.Context, state acpModelState) error {
	id := map[harness.Mode]string{harness.ModeAsk: "default", harness.ModeAuto: "auto"}[a.options.Mode]
	if a.options.ReadOnly && id == "" {
		id = "default"
	}
	if id == "" {
		return nil
	}
	var offered []string
	for _, mode := range state.Modes.Available {
		offered = append(offered, mode.ID)
	}
	if !slices.Contains(offered, id) {
		return a.options.Mode.Rejected("agy", "Antigravity", "available: "+strings.Join(offered, ", "))
	}
	if err := a.call(ctx, "session/set_mode", map[string]string{"sessionId": a.ID(), "modeId": id}, nil); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return harness.NewError("agy", harness.KindModeRejected, fmt.Sprintf("Antigravity did not apply the %s mode: %s", a.options.Mode, err), err)
	}
	return nil
}

func (a *agent) SetMode(ctx context.Context, mode harness.Mode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !mode.Valid() {
		return mode.Rejected("agy", "Antigravity", "invalid mode")
	}
	if a.launchedYolo || a.options.Mode == harness.ModeYolo || mode == harness.ModeYolo {
		return harness.ErrLiveModeUnsupported
	}
	target := map[harness.Mode]string{harness.ModeAsk: "default", harness.ModeAuto: "auto"}[mode]
	a.stateMu.RLock()
	offered := slices.Clone(a.availableModes)
	sessionID := a.id
	a.stateMu.RUnlock()
	if sessionID == "" {
		return harness.ErrLiveModeUnsupported
	}
	if !slices.Contains(offered, target) {
		return mode.Rejected("agy", "Antigravity", "available: "+strings.Join(offered, ", "))
	}
	wait, done := process.Grace(ctx, a.grace)
	defer done()
	if err := a.call(wait, "session/set_mode", map[string]string{"sessionId": sessionID, "modeId": target}, nil); err != nil {
		if wait.Err() != nil {
			a.Cancel()
		}
		if ctx.Err() != nil && !a.Alive() {
			return ctx.Err()
		}
		return harness.NewError("agy", harness.KindModeRejected, fmt.Sprintf("Antigravity did not apply the %s mode: %s", mode, err), err)
	}
	return nil
}

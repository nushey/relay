package agy

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/nushey/relay/internal/harness"
)

var commandsTimeout = 1500 * time.Millisecond

func discover(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, wait time.Duration) (harness.Models, error) {
	agy, err := open(ctx, command, harness.Options{}, "", "")
	if err != nil {
		return harness.Models{}, err
	}
	defer agy.Close()
	if len(agy.models) == 0 {
		return harness.Models{}, errors.New("Antigravity did not report available models")
	}
	items, err := modelSpecs(ctx, agy)
	if err != nil {
		return harness.Models{}, err
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-agy.commandsReady:
		case <-agy.done:
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	return harness.Models{Items: items, Skills: agy.Skills()}, nil
}

func modelSpecs(ctx context.Context, agy *agent) ([]harness.ModelSpec, error) {
	initial, initialSpec := agy.Model(), agy.effortSpec()
	items := make([]harness.ModelSpec, len(agy.models))
	for i, id := range agy.models {
		items[i].ID = id
		switch {
		case agy.modelConfig == "":
		case id == initial:
			items[i].Effort = initialSpec
		default:
			var state acpModelState
			err := agy.call(ctx, "session/set_config_option", map[string]string{"sessionId": agy.ID(), "configId": agy.modelConfig, "value": id}, &state)
			var rpcErr *acpRPCError
			if errors.As(err, &rpcErr) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if _, observed, _ := state.modelOptions(); observed == "" || observed == id {
				_, current, levels := state.thoughtLevelOptions()
				items[i].Effort = harness.EffortSpec{Levels: levels, Default: current}
			}
		}
	}
	return items, nil
}

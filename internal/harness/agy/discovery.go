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
	return harness.Models{IDs: agy.models, Skills: agy.Skills()}, nil
}

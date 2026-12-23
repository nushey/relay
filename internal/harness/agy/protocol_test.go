package agy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/process"
)

type lateContext struct {
	context.Context
	beforeSelect func()
}

func (c lateContext) Done() <-chan struct{} {
	c.beforeSelect()
	return c.Context.Done()
}

func TestAgyReplyBeforeShutdown(t *testing.T) {
	for name, cancelled := range map[string]bool{"shutdown": false, "cancellation": true} {
		t.Run(name, func(t *testing.T) {
			for attempt := range 20 {
				bounded, stop := context.WithTimeout(t.Context(), 15*time.Second)
				p, err := process.Start[acpFrame](bounded, process.Spec{Name: "Antigravity", Command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
					cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
					cmd.Env = append(os.Environ(), "RELAY_TEST_AGY=reply-and-exit", "GORACE=atexit_sleep_ms=0")
					return cmd
				}})
				if err != nil {
					t.Fatal(err)
				}
				a := &agent{Process: p, done: make(chan struct{}), pending: map[string]acpPending{}}
				go a.dispatch()
				ctx, cancel := context.WithCancel(bounded)
				err = a.call(lateContext{ctx, func() {
					<-a.done
					if cancelled {
						cancel()
					}
				}}, "session/prompt", nil, nil)
				cancel()
				a.Close()
				stop()
				var failure *harness.Error
				if !errors.As(err, &failure) || failure.Kind != harness.KindQuota {
					t.Fatalf("attempt %d: delivered quota reply was lost: %v", attempt, err)
				}
			}
		})
	}
}

package process

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/testkit"
)

func TestBlockedReader(t *testing.T) {
	if os.Getenv("RELAY_TEST_BLOCKED") != "" {
		_, _ = os.Stdin.Read(make([]byte, 1))
		testkit.HangWithChild()
	}
}

func TestGraceReleasesBlockedSend(t *testing.T) {
	t.Setenv("RELAY_TEST_BLOCKED", "1")
	testkit.CancelWithChild(t, func(ctx context.Context) error {
		p, err := Start[any](t.Context(), Spec{Name: "blocked", Command: exec.CommandContext, Executable: os.Args[0], Args: []string{"-test.run=^TestBlockedReader$"}})
		if err != nil {
			return err
		}
		t.Cleanup(p.Close)
		_, done := p.Grace(ctx, 200*time.Millisecond)
		defer done()
		if err := p.Send(strings.Repeat("a", 4<<20)); ctx.Err() == nil {
			return err
		}
		return ctx.Err()
	})
}

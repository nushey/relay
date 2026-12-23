package process

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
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

func TestGraceNeverCancelsAfterDone(t *testing.T) {
	const limit = time.Millisecond
	processes, alive := make([]*Process[any], 2000), make([]bool, 2000)
	var turns sync.WaitGroup
	for i := range processes {
		turns.Go(func() {
			ctx, cancel := context.WithCancel(t.Context())
			p := &Process[any]{}
			p.ctx, p.cancel = context.WithCancel(t.Context())
			_, done := p.Grace(ctx, limit)
			cancel()
			time.Sleep(limit)
			done()
			processes[i], alive[i] = p, p.Alive()
		})
	}
	turns.Wait()
	time.Sleep(100 * limit)
	late := 0
	for i, p := range processes {
		if alive[i] && !p.Alive() {
			late++
		}
	}
	if late != 0 {
		t.Fatalf("%d of %d processes were cancelled after done returned", late, len(processes))
	}
}

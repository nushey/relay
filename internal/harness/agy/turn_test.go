package agy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/testkit"
)

func TestAgyCancel(t *testing.T) {
	start := func(t *testing.T, mode string) *agent {
		command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
			return cmd
		}
		agy, err := open(t.Context(), command, harness.Options{}, "chosen", "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(agy.Close)
		return agy
	}
	t.Run("keeps the session", func(t *testing.T) {
		agy := start(t, "cancel")
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)
		if _, err := agy.Turn(ctx, "first"); !errors.Is(err, context.Canceled) || !agy.Alive() {
			t.Fatalf("cancelled turn = %v, alive = %t", err, agy.Alive())
		}
		if answer, err := agy.Turn(t.Context(), "second"); err != nil || answer != "hello world" {
			t.Fatalf("next turn = %q, %v", answer, err)
		}
	})
	t.Run("ends a stuck process", func(t *testing.T) {
		var agy *agent
		testkit.CancelWithChild(t, func(ctx context.Context) error {
			agy = start(t, "stuck")
			agy.grace = 200 * time.Millisecond
			_, err := agy.Turn(ctx, "first")
			return err
		})
		if agy.Alive() {
			t.Fatal("stuck process reported alive")
		}
	})
	t.Run("releases a blocked prompt", func(t *testing.T) {
		var agy *agent
		testkit.CancelWithChild(t, func(ctx context.Context) error {
			agy = start(t, "blocked")
			agy.grace = 200 * time.Millisecond
			_, err := agy.Turn(ctx, strings.Repeat("a", 4<<20))
			return err
		})
		if agy.Alive() {
			t.Fatal("blocked process reported alive")
		}
	})
}

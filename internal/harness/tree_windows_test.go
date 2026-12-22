package harness

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

func TestTreeKillsOrphansOutsideTheJob(t *testing.T) {
	t.Setenv("RELAY_TEST_PARENT", "1")
	cancelWithChild(t, func(ctx context.Context) error {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHangingParent$")
		family := trackTree(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		defer family.release()
		<-ctx.Done()
		family.hold()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = family.kill()
		return ctx.Err()
	})
}

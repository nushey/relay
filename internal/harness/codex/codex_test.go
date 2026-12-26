package codex

import (
	"errors"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
)

func TestCodexModes(t *testing.T) {
	for mode, policy := range map[harness.Mode]string{
		harness.ModeAsk:  "untrusted user danger-full-access",
		harness.ModeAuto: "on-request auto_review workspace-write",
		harness.ModeYolo: "never user danger-full-access",
	} {
		c, err := openTest(t, "policy:"+policy, harness.Options{Mode: mode})
		if err != nil {
			t.Fatal(mode, err)
		}
		c.Close()
	}
	if c, err := openTest(t, "permissive", harness.Options{Mode: harness.ModeAsk}); err == nil || !strings.Contains(err.Error(), "did not apply the ask mode") {
		t.Fatal(c, err)
	}
}

func TestCodexEffort(t *testing.T) {
	turn := func(t *testing.T, c *agent, want, effort string) {
		t.Helper()
		if answer, err := c.Turn(t.Context(), "delegate"); err != nil || answer != want || c.Effort() != effort {
			t.Fatalf("turn = %q, %v with effort %q, want %q with %q", answer, err, c.Effort(), want, effort)
		}
	}
	t.Run("configures a subagent without Relay MCP", func(t *testing.T) {
		command, _ := testCommand(t, "effort")
		c, err := open(t.Context(), command, harness.Options{Effort: "persistent"}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		turn(t, c, "1 persistent <nil>", "persistent")
	})
	t.Run("merges effort with Relay MCP on resume", func(t *testing.T) {
		c, err := openTest(t, "effort-resume", harness.Options{Effort: "high"})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if c.ID() != "thread-1" {
			t.Fatalf("resumed ID = %q", c.ID())
		}
	})
	t.Run("rejects a mismatched effort", func(t *testing.T) {
		c, err := openTest(t, "effort-mismatch", harness.Options{Effort: "high"})
		if c != nil {
			c.Close()
		}
		if !errors.Is(err, harness.ErrEffortRejected) {
			t.Fatalf("open error = %v", err)
		}
	})
	t.Run("overrides the effort on the next turn only", func(t *testing.T) {
		c, err := openTest(t, "effort", harness.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		turn(t, c, "1 <nil> <nil>", "medium")
		if err := c.SetEffort(t.Context(), "ultra"); err != nil || c.Effort() != "ultra" {
			t.Fatalf("SetEffort = %v, effort %q", err, c.Effort())
		}
		if err := c.SetEffort(t.Context(), ""); !errors.Is(err, harness.ErrLiveEffortUnsupported) || c.Effort() != "ultra" {
			t.Fatalf("SetEffort empty = %v, effort %q", err, c.Effort())
		}
		turn(t, c, "1 <nil> ultra", "ultra")
		turn(t, c, "1 <nil> <nil>", "ultra")
	})
}

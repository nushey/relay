package codex

import (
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

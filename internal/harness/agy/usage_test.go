package agy

import (
	"context"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
)

func TestAgyUsage(t *testing.T) {
	command := func(mode string) func(context.Context, string, ...string) *exec.Cmd {
		return func(ctx context.Context, name string, args ...string) *exec.Cmd {
			if name != "agy" || !reflect.DeepEqual(args, []string{"usage", "--json"}) {
				t.Fatalf("unexpected command %s %v", name, args)
			}
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
			return cmd
		}
	}

	t.Run("normalizes remaining_fraction and parses reset_time", func(t *testing.T) {
		got := usage(t.Context(), command("usage-ok"))
		t1, _ := time.Parse(time.RFC3339, "2026-12-22T21:00:00Z")
		t2, _ := time.Parse(time.RFC3339, "2026-12-31T00:00:00Z")
		want := harness.ProviderUsage{
			Provider: "agy",
			Groups: []harness.UsageGroup{
				{
					Name: "Gemini",
					Windows: []harness.UsageWindow{
						{Label: "5h", UsedPercent: 75, ResetsAt: t1},
						{Label: "weekly", UsedPercent: 0},
					},
				},
				{
					Name: "Claude",
					Windows: []harness.UsageWindow{
						{Label: "Monthly", UsedPercent: 100, ResetsAt: t2},
					},
				},
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("usage = %+v, want %+v", got, want)
		}
	})

	t.Run("reports note when no groups returned", func(t *testing.T) {
		got := usage(t.Context(), command("usage-empty"))
		if got.Err != "" || got.Note == "" || len(got.Groups) != 0 {
			t.Fatalf("usage-empty = %+v", got)
		}
	})

	t.Run("reports status, stderr, and decode errors", func(t *testing.T) {
		if got := usage(t.Context(), command("usage-fail")); !strings.Contains(got.Err, "not signed in") {
			t.Fatalf("usage-fail = %+v", got)
		}
		if got := usage(t.Context(), command("usage-stderr")); !strings.Contains(got.Err, "usage command failed") {
			t.Fatalf("usage-stderr = %+v", got)
		}
		if got := usage(t.Context(), command("usage-invalid")); !strings.Contains(got.Err, "decode Antigravity usage") {
			t.Fatalf("usage-invalid = %+v", got)
		}
	})
}

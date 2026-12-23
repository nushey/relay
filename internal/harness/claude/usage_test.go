package claude

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
)

func TestClaudeUsage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	t.Run("parses five_hour, seven_day, and model-scoped limits skipping unrelated frames", func(t *testing.T) {
		got := usage(ctx, fakeClaude(t, "usage"))
		t5h, _ := time.Parse(time.RFC3339, "2026-12-22T20:00:00Z")
		t7d, _ := time.Parse(time.RFC3339, "2026-12-28T00:00:00Z")
		want := harness.ProviderUsage{
			Provider: "claude",
			Plan:     "max",
			Groups: []harness.UsageGroup{
				{
					Windows: []harness.UsageWindow{
						{Label: "5h", UsedPercent: 21.5, ResetsAt: t5h},
						{Label: "weekly", UsedPercent: 64, ResetsAt: t7d},
					},
				},
				{
					Name: "opus",
					Windows: []harness.UsageWindow{
						{Label: "weekly", UsedPercent: 12.5, ResetsAt: t7d},
					},
				},
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("usage = %+v, want %+v", got, want)
		}
	})

	t.Run("handles rate_limits_available false as non-fatal note", func(t *testing.T) {
		got := usage(ctx, fakeClaude(t, "usage-unavailable"))
		if got.Err != "" || got.Plan != "pro" || got.Note == "" || len(got.Groups) != 0 {
			t.Fatalf("usage-unavailable = %+v", got)
		}
	})

	t.Run("handles unsupported get_usage control_response as non-fatal note", func(t *testing.T) {
		got := usage(ctx, fakeClaude(t, "usage-error"))
		if got.Err != "" || !strings.Contains(got.Note, "get_usage unsupported") || len(got.Groups) != 0 {
			t.Fatalf("usage-error = %+v", got)
		}
	})

	t.Run("reports auth error when not on Claude subscription", func(t *testing.T) {
		got := usage(ctx, fakeClaude(t, "api-key"))
		if !strings.Contains(got.Err, "without a Claude subscription") {
			t.Fatalf("api-key usage = %+v", got)
		}
	})
}

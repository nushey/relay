package codex

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
)

func TestCodexUsage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	t.Run("parses rateLimits and deduplicates rateLimitsByLimitId", func(t *testing.T) {
		cmd, _ := testCommand(t, "usage")
		got := usage(ctx, cmd)
		want := harness.ProviderUsage{
			Provider: "codex",
			Plan:     "pro",
			Groups: []harness.UsageGroup{
				{
					Name: "Codex",
					Windows: []harness.UsageWindow{
						{Label: "5h", UsedPercent: 42.5, ResetsAt: time.Unix(1766422800, 0).UTC()},
						{Label: "weekly", UsedPercent: 100, ResetsAt: time.Unix(1766937600, 0).UTC()},
					},
				},
				{
					Name: "Codex Spark",
					Windows: []harness.UsageWindow{
						{Label: "1d", UsedPercent: 0},
						{Label: "90m", UsedPercent: 10},
					},
				},
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("usage = %+v, want %+v", got, want)
		}
	})

	t.Run("reports note when no limits returned", func(t *testing.T) {
		cmd, _ := testCommand(t, "usage-empty")
		got := usage(ctx, cmd)
		if got.Err != "" || got.Note == "" || len(got.Groups) != 0 {
			t.Fatalf("usage = %+v", got)
		}
	})

	t.Run("reports RPC and auth errors", func(t *testing.T) {
		errCmd, _ := testCommand(t, "usage-error")
		if got := usage(ctx, errCmd); !strings.Contains(got.Err, "rate limits unavailable") {
			t.Fatalf("usage-error = %+v", got)
		}
		authCmd, _ := testCommand(t, "apiKey")
		if got := usage(ctx, authCmd); !strings.Contains(got.Err, "ChatGPT sign-in") {
			t.Fatalf("apiKey usage = %+v", got)
		}
	})
}

package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestUsageCommand(t *testing.T) {
	t.Run("no authenticated providers", func(t *testing.T) {
		var out strings.Builder
		a := &app{ui: captureUI(&out), coord: session.New(nil)}
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage = %v, %v", handled, err)
		}
		if !strings.Contains(out.String(), "No authenticated providers available.") {
			t.Fatalf("unexpected output: %q", out.String())
		}

		out.Reset()
		a.coord = session.New(map[string][]string{"empty": {}})
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage empty = %v, %v", handled, err)
		}
		if !strings.Contains(out.String(), "No authenticated providers available.") {
			t.Fatalf("unexpected empty-models output: %q", out.String())
		}
	})

	t.Run("formats groups plan percentages reset times errors and notes", func(t *testing.T) {
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.Local)
		sameDay := time.Date(2026, 12, 22, 17, 30, 0, 0, time.Local)
		otherDay := time.Date(2026, 12, 27, 9, 15, 0, 0, time.Local)

		got := formatUsage([]harness.ProviderUsage{
			{
				Provider: "codex",
				Plan:     "plus",
				Groups: []harness.UsageGroup{
					{
						Windows: []harness.UsageWindow{
							{Label: "5h", UsedPercent: 16.4, ResetsAt: sameDay},
							{Label: "weekly", UsedPercent: 42, ResetsAt: otherDay},
						},
					},
				},
			},
			{
				Provider: "claude",
				Plan:     "pro",
				Note:     "rate limits unavailable in this CLI version",
			},
			{
				Provider: "agy",
				Groups: []harness.UsageGroup{
					{
						Name: "Gemini Models",
						Windows: []harness.UsageWindow{
							{Label: "5h", UsedPercent: 25, ResetsAt: sameDay},
						},
					},
					{
						Name: "Claude and GPT models",
						Windows: []harness.UsageWindow{
							{Label: "5h", UsedPercent: 0},
						},
					},
				},
			},
			{
				Provider: "broken",
				Err:      "connection timed out",
			},
		}, now)

		want := strings.Join([]string{
			"codex (plus)\n  5h: 16% used (84% left) · resets 17:30\n  weekly: 42% used (58% left) · resets Dec 27 09:15",
			"claude (pro)\n  rate limits unavailable in this CLI version",
			"agy\n  Gemini Models\n    5h: 25% used (75% left) · resets 17:30\n  Claude and GPT models\n    5h: 0% used (100% left)",
			"broken\n  error: connection timed out",
		}, "\n\n")
		if got != want {
			t.Fatalf("formatUsage mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("queries available providers and sets work state", func(t *testing.T) {
		var out strings.Builder
		var works []tui.Work
		var gotNames []string
		a := newApp(nil, nil, tui.UI{
			Emit: captureUI(&out).Emit,
			Work: func(w tui.Work) { works = append(works, w) },
		})
		a.coord = session.New(map[string][]string{"codex": {"gpt"}, "claude": {"sonnet"}, "empty": {}})
		a.usage = func(ctx context.Context, names []string) []harness.ProviderUsage {
			gotNames = slices.Clone(names)
			return []harness.ProviderUsage{
				{
					Provider: "codex",
					Plan:     "plus",
					Groups: []harness.UsageGroup{
						{Windows: []harness.UsageWindow{{Label: "5h", UsedPercent: 10}}},
					},
				},
				{
					Provider: "claude",
					Err:      "timeout",
				},
			}
		}
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage = %v, %v", handled, err)
		}
		if !slices.Equal(gotNames, []string{"claude", "codex"}) {
			t.Fatalf("queried providers = %v, want [claude codex]", gotNames)
		}
		if len(works) != 2 || works[0].Agent != "Usage" || works[0].Cancel == nil || works[1].Agent != "" {
			t.Fatalf("unexpected work lifecycle: %+v", works)
		}
		if !strings.Contains(out.String(), "codex (plus)") || !strings.Contains(out.String(), "5h: 10% used (90% left)") || !strings.Contains(out.String(), "claude\n  error: timeout") {
			t.Fatalf("unexpected output:\n%s", out.String())
		}
	})

	t.Run("cancel via Work.Cancel", func(t *testing.T) {
		var out strings.Builder
		var works []tui.Work
		a := newApp(nil, nil, tui.UI{
			Emit: captureUI(&out).Emit,
			Work: func(w tui.Work) {
				works = append(works, w)
				if w.Cancel != nil {
					w.Cancel()
				}
			},
		})
		a.coord = session.New(map[string][]string{"codex": {"gpt"}})
		a.usage = func(ctx context.Context, names []string) []harness.ProviderUsage {
			<-ctx.Done()
			return []harness.ProviderUsage{{Provider: "codex", Err: ctx.Err().Error()}}
		}
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage cancel = %v, %v", handled, err)
		}
		if len(works) != 2 || works[1].Cancel != nil {
			t.Fatalf("work not cleared after cancel: %+v", works)
		}
		if strings.TrimSpace(out.String()) != "Usage check cancelled." {
			t.Fatalf("unexpected cancel output: %q", out.String())
		}
	})
}

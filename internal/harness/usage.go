package harness

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

type UsageWindow struct {
	Label       string
	UsedPercent float64
	ResetsAt    time.Time
}

type UsageGroup struct {
	Name    string
	Windows []UsageWindow
}

type ProviderUsage struct {
	Provider string
	Plan     string
	Groups   []UsageGroup
	Note     string
	Err      string
}

func UsageAll(ctx context.Context, names []string) []ProviderUsage {
	return usageAll(ctx, providers, names)
}

func usageAll(ctx context.Context, list []provider, names []string) []ProviderUsage {
	if len(names) == 0 {
		return nil
	}
	selected := make([]provider, 0, len(list))
	for _, p := range list {
		if p.usage != nil && slices.Contains(names, p.name) {
			selected = append(selected, p)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	results := make([]ProviderUsage, len(selected))
	var wg sync.WaitGroup
	for i, p := range selected {
		wg.Go(func() {
			u := p.usage(ctx)
			u.Provider = p.name
			results[i] = u
		})
	}
	wg.Wait()
	return results
}

func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func formatWindowMinutes(mins int) string {
	switch {
	case mins <= 0:
		return ""
	case mins == 10080:
		return "weekly"
	case mins%(24*60) == 0:
		return fmt.Sprintf("%dd", mins/(24*60))
	case mins%60 == 0:
		return fmt.Sprintf("%dh", mins/60)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

func parseResetTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

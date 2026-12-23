package app

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/tui"
)

func (a *app) showUsage(ctx context.Context) error {
	if a.coord == nil {
		a.system("No authenticated providers available.")
		return nil
	}
	models := a.coord.Models()
	var names []string
	for _, name := range slices.Sorted(maps.Keys(models)) {
		if len(models[name]) > 0 {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		a.system("No authenticated providers available.")
		return nil
	}
	usageFn := a.usage
	if usageFn == nil {
		usageFn = registry.UsageAll
	}
	queryCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.activity.setWork(tui.Work{Agent: "Usage", Tool: "Checking provider limits…", Cancel: cancel})
	defer a.activity.setWork(tui.Work{})
	results := usageFn(queryCtx, names)
	if queryCtx.Err() != nil && ctx.Err() == nil {
		a.system("Usage check cancelled.")
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(results) == 0 {
		a.system("No usage information reported.")
		return nil
	}
	a.system(formatUsage(results, time.Now()))
	return nil
}

func formatUsage(results []harness.ProviderUsage, now time.Time) string {
	blocks := make([]string, 0, len(results))
	for _, u := range results {
		header := u.Provider
		if u.Plan != "" {
			header += " (" + u.Plan + ")"
		}
		lines := []string{header}
		for _, g := range u.Groups {
			indent := "  "
			if g.Name != "" {
				lines = append(lines, "  "+g.Name)
				indent = "    "
			}
			for _, w := range g.Windows {
				lines = append(lines, indent+formatUsageWindow(w, now))
			}
		}
		if u.Note != "" {
			lines = append(lines, "  "+u.Note)
		}
		if u.Err != "" {
			lines = append(lines, "  error: "+u.Err)
		}
		if len(u.Groups) == 0 && u.Note == "" && u.Err == "" {
			lines = append(lines, "  no usage limits reported")
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	return strings.Join(blocks, "\n\n")
}

func formatUsageWindow(w harness.UsageWindow, now time.Time) string {
	used := int(math.Round(w.UsedPercent))
	if used < 0 {
		used = 0
	} else if used > 100 {
		used = 100
	}
	left := 100 - used
	s := fmt.Sprintf("%d%% used (%d%% left)", used, left)
	if w.Label != "" {
		s = w.Label + ": " + s
	}
	if !w.ResetsAt.IsZero() {
		r, n := w.ResetsAt.Local(), now.Local()
		layout := "Jan 2 15:04"
		if r.Year() == n.Year() && r.YearDay() == n.YearDay() {
			layout = "15:04"
		}
		s += " · resets " + r.Format(layout)
	}
	return s
}

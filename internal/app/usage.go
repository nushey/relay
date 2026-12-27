package app

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const (
	contextLimit  = 400_000
	contextShare  = 80
	quotaFloor    = 10
	quotaInterval = 5 * time.Minute
)

type limits struct {
	mu      sync.Mutex
	ctx     context.Context
	checks  sync.WaitGroup
	busy    map[string]bool
	checked map[string]time.Time
	windows map[string][]harness.UsageWindow
	general map[string]bool
	warned  map[string]time.Time
	full    map[string]bool
	used    map[string]bool
}

func (l *limits) start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	l.mu.Lock()
	l.ctx = ctx
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		l.ctx = nil
		l.mu.Unlock()
		cancel()
		l.checks.Wait()
	}
}

func (l *limits) check(provider string, query func(context.Context)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ctx := l.ctx
	if ctx == nil || l.busy[provider] || time.Since(l.checked[provider]) < quotaInterval {
		return
	}
	if l.busy == nil {
		l.busy = map[string]bool{}
	}
	l.busy[provider] = true
	l.markLocked(provider)
	l.checks.Go(func() {
		defer func() {
			l.mu.Lock()
			l.busy[provider] = false
			l.mu.Unlock()
		}()
		query(ctx)
	})
}

func (l *limits) mark(provider string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.markLocked(provider)
}

func (l *limits) markLocked(provider string) {
	if l.checked == nil {
		l.checked = map[string]time.Time{}
	}
	l.checked[provider] = time.Now()
}

func (l *limits) invalidate(provider string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.checked, provider)
}

func (l *limits) keep(provider string, groups []harness.UsageGroup) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keepLocked(provider, groups)
}

func (l *limits) keepLocked(provider string, groups []harness.UsageGroup) {
	if l.windows == nil {
		l.windows, l.general = map[string][]harness.UsageWindow{}, map[string]bool{}
	}
	var windows []harness.UsageWindow
	for _, g := range groups {
		windows = append(windows, g.Windows...)
	}
	l.windows[provider] = windows
	l.general[provider] = len(groups) == 1 && (groups[0].Name == "" || strings.EqualFold(groups[0].Name, provider))
}

func (l *limits) record(provider string, groups []harness.UsageGroup, now time.Time) (warnings []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.warned == nil {
		l.warned = map[string]time.Time{}
	}
	for _, g := range groups {
		for _, w := range g.Windows {
			key := provider + "/" + g.Name + "/" + w.Label
			if expired(w, now) {
				continue
			}
			left := percentLeft(w)
			if left > quotaFloor {
				if w.ResetsAt.IsZero() {
					delete(l.warned, key)
				}
				continue
			}
			if at, ok := l.warned[key]; ok && w.ResetsAt.Sub(at).Abs() < time.Minute {
				continue
			}
			l.warned[key] = w.ResetsAt
			name := strings.Join(strings.Fields(provider+" "+g.Name+" "+w.Label), " ")
			warning := fmt.Sprintf("Warning: %s quota has %d%% left", name, left)
			if !w.ResetsAt.IsZero() {
				warning += " · resets " + formatReset(w.ResetsAt, now)
			}
			warnings = append(warnings, warning+". Use /model to switch.")
		}
	}
	l.keepLocked(provider, groups)
	return warnings
}

func (l *limits) lowest(provider string, now time.Time) map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lowestLocked(provider, now)
}

func (l *limits) lowestLocked(provider string, now time.Time) map[string]int {
	lowest := map[string]int{}
	for _, w := range l.windows[provider] {
		if expired(w, now) {
			continue
		}
		label := cmp.Or(w.Label, "quota")
		if left, known := lowest[label]; !known || percentLeft(w) < left {
			lowest[label] = percentLeft(w)
		}
	}
	return lowest
}

func (l *limits) exhaustedReset(provider string, now time.Time) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.general[provider] {
		return time.Time{}, false
	}
	var resets []time.Time
	for _, w := range l.windows[provider] {
		if w.UsedPercent >= 100 && !expired(w, now) {
			resets = append(resets, w.ResetsAt)
		}
	}
	if len(resets) != 1 || resets[0].IsZero() {
		return time.Time{}, false
	}
	return resets[0], true
}

func (l *limits) quotaSnapshot(now time.Time) map[string]session.Quota {
	l.mu.Lock()
	defer l.mu.Unlock()
	snapshot := map[string]session.Quota{}
	for provider, windows := range l.windows {
		quota := session.Quota{Remaining: l.lowestLocked(provider, now)}
		unknownReset := false
		for _, w := range windows {
			if !l.general[provider] || w.UsedPercent < 100 || expired(w, now) {
				continue
			}
			quota.Exhausted = true
			unknownReset = unknownReset || w.ResetsAt.IsZero()
			if w.ResetsAt.After(quota.ResetsAt) {
				quota.ResetsAt = w.ResetsAt
			}
		}
		if unknownReset {
			quota.ResetsAt = time.Time{}
		}
		snapshot[provider] = quota
	}
	return snapshot
}

func (l *limits) crossed(thread string, full bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !full {
		delete(l.full, thread)
		return false
	}
	if l.full[thread] {
		return false
	}
	if l.full == nil {
		l.full = map[string]bool{}
	}
	l.full[thread] = true
	return true
}

func (l *limits) use(provider string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.used == nil {
		l.used = map[string]bool{}
	}
	l.used[provider] = true
}

func (l *limits) takeUsed() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	used := slices.Sorted(maps.Keys(l.used))
	l.used = nil
	return used
}

func (a *app) checkQuota(providers ...string) {
	for _, name := range providers {
		a.queryQuota(name, func(results []harness.ProviderUsage) {
			for _, u := range results {
				if u.Err == "" {
					a.recordAndWarn(name, u.Groups)
				}
			}
		})
	}
}

func (a *app) warmQuota() {
	for name, models := range a.coord.Models() {
		if len(models) == 0 {
			continue
		}
		a.queryQuota(name, func(results []harness.ProviderUsage) {
			active, _ := a.conversation.active()
			for _, u := range results {
				switch {
				case u.Err != "":
				case name == active:
					a.recordAndWarn(name, u.Groups)
				default:
					a.limits.keep(name, u.Groups)
				}
			}
			if name != active {
				a.limits.invalidate(name)
			}
		})
	}
}

func (a *app) queryQuota(name string, apply func([]harness.ProviderUsage)) {
	usageFn := a.usage
	if usageFn == nil {
		return
	}
	a.limits.check(name, func(ctx context.Context) {
		results := usageFn(ctx, []string{name})
		if ctx.Err() != nil {
			return
		}
		apply(results)
		a.updateStatus()
	})
}

func (a *app) recordAndWarn(provider string, groups []harness.UsageGroup) {
	for _, warning := range a.limits.record(provider, groups, time.Now()) {
		a.system(warning)
	}
}

func (a *app) checkActiveQuota() {
	if name, _ := a.conversation.active(); len(a.coord.Models()[name]) > 0 {
		a.checkQuota(name)
	}
}

func expired(w harness.UsageWindow, now time.Time) bool {
	return !w.ResetsAt.IsZero() && !w.ResetsAt.After(now)
}

func (a *app) recordUsage(results []harness.ProviderUsage) {
	for _, u := range results {
		a.limits.mark(u.Provider)
		if u.Err == "" {
			a.limits.record(u.Provider, u.Groups, time.Now())
		}
	}
	a.updateStatus()
}

func nearContextLimit(u harness.ContextUsage) bool {
	return u.Used >= contextLimit || u.Window > 0 && u.Used*100 >= u.Window*contextShare
}

func formatContext(u harness.ContextUsage) string {
	if u.Window <= 0 {
		return fmt.Sprintf("%d tokens", u.Used)
	}
	return fmt.Sprintf("%d of %d tokens (%d%%)", u.Used, u.Window, u.Used*100/u.Window)
}

func (a *app) contextCommand() {
	line := "Context · " + cmp.Or(a.conversation.target(), "no active thread") + " · "
	_, u := a.conversation.contextUsage()
	switch {
	case u.Used <= 0:
		line += "not reported by the CLI for this thread yet"
	case u.Window <= 0:
		line += formatContext(u) + " (window size unknown)"
	default:
		line += formatContext(u)
	}
	a.system(line)
}

func (a *app) warnContext() {
	thread, u := a.conversation.contextUsage()
	if u.Used > 0 && a.limits.crossed(thread, nearContextLimit(u)) {
		a.system("Warning: context is at " + formatContext(u) + ". Use /renew to continue in a clean chat.")
	}
}

func (a *app) usageCommand(ctx context.Context) error {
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
	queryCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.activity.setWork(tui.Work{Agent: "Usage", Tool: "Checking provider limits…", Cancel: cancel})
	defer a.activity.setWork(tui.Work{})
	results := a.usage(queryCtx, names)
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
	a.recordUsage(results)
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

func percentLeft(w harness.UsageWindow) int {
	return 100 - int(math.Round(harness.ClampPercent(w.UsedPercent)))
}

func formatReset(at, now time.Time) string {
	r, n := at.Local(), now.Local()
	layout := "Jan 2 15:04"
	if r.Year() == n.Year() && r.YearDay() == n.YearDay() {
		layout = "15:04"
	}
	return r.Format(layout)
}

func formatUsageWindow(w harness.UsageWindow, now time.Time) string {
	left := percentLeft(w)
	s := fmt.Sprintf("%d%% used (%d%% left)", 100-left, left)
	if w.Label != "" {
		s = w.Label + ": " + s
	}
	if !w.ResetsAt.IsZero() {
		s += " · resets " + formatReset(w.ResetsAt, now)
	}
	return s
}

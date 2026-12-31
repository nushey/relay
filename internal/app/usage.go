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
	mu          sync.Mutex
	ctx         context.Context
	checks      sync.WaitGroup
	busy        map[string]bool
	checked     map[string]time.Time
	stale       map[string]bool
	refresh     map[string]bool
	warnPending map[string]bool
	groups      map[string][]harness.UsageGroup
	recorded    map[string]time.Time
	warned      map[string]time.Time
	full        map[string]bool
	used        map[string]bool
	expiry      *time.Timer
}

func (l *limits) start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	l.mu.Lock()
	l.ctx = ctx
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		l.ctx = nil
		l.stopExpiryLocked()
		l.mu.Unlock()
		cancel()
		l.checks.Wait()
	}
}

func (l *limits) stopExpiryLocked() {
	if l.expiry != nil {
		l.expiry.Stop()
		l.expiry = nil
	}
}

func (l *limits) onNextReset(provider string, now time.Time, publish func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopExpiryLocked()
	ctx := l.ctx
	if ctx == nil {
		return
	}
	var next time.Time
	for _, g := range l.groups[provider] {
		for _, w := range g.Windows {
			if w.ResetsAt.After(now) && (next.IsZero() || w.ResetsAt.Before(next)) {
				next = w.ResetsAt
			}
		}
	}
	if next.IsZero() {
		return
	}
	l.expiry = time.AfterFunc(next.Sub(now), func() {
		l.mu.Lock()
		if l.ctx != ctx {
			l.mu.Unlock()
			return
		}
		l.checks.Add(1)
		l.mu.Unlock()
		defer l.checks.Done()
		publish()
	})
}

func (l *limits) check(provider string, query, refresh func(context.Context), warn func([]string)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ctx := l.ctx
	if ctx == nil {
		return
	}
	if l.busy[provider] {
		if l.stale[provider] {
			delete(l.stale, provider)
			setFlag(&l.refresh, provider)
		} else {
			setFlag(&l.warnPending, provider)
		}
		return
	}
	if !l.stale[provider] && time.Since(l.checked[provider]) < quotaInterval {
		return
	}
	delete(l.stale, provider)
	if l.busy == nil {
		l.busy = map[string]bool{}
	}
	l.busy[provider] = true
	l.markLocked(provider)
	l.checks.Go(func() {
		for next := query; next != nil; {
			next(ctx)
			var warnings []string
			next, warnings = l.finish(provider, refresh)
			warn(warnings)
		}
	})
}

func setFlag(flags *map[string]bool, provider string) {
	if *flags == nil {
		*flags = map[string]bool{}
	}
	(*flags)[provider] = true
}

func (l *limits) finish(provider string, refresh func(context.Context)) (next func(context.Context), warnings []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	pending := l.refresh[provider] && l.ctx != nil
	delete(l.refresh, provider)
	if !pending {
		l.busy[provider] = false
		if l.warnPending[provider] && l.ctx != nil {
			warnings = l.warnLocked(provider, time.Now())
		}
		delete(l.warnPending, provider)
		return nil, warnings
	}
	l.markLocked(provider)
	return refresh, nil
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
	setFlag(&l.stale, provider)
}

func (l *limits) keep(provider string, groups []harness.UsageGroup) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keepLocked(provider, groups, time.Now())
}

func (l *limits) keepLocked(provider string, groups []harness.UsageGroup, now time.Time) {
	if l.groups == nil {
		l.groups, l.recorded = map[string][]harness.UsageGroup{}, map[string]time.Time{}
	}
	l.groups[provider], l.recorded[provider] = groups, now
}

func (l *limits) record(provider string, groups []harness.UsageGroup, now time.Time) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keepLocked(provider, groups, now)
	return l.warnLocked(provider, now)
}

func (l *limits) warnCached(provider string, now time.Time) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy[provider] {
		return nil
	}
	return l.warnLocked(provider, now)
}

func (l *limits) warnLocked(provider string, now time.Time) (warnings []string) {
	if l.warned == nil {
		l.warned = map[string]time.Time{}
	}
	for _, g := range l.groups[provider] {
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
	return warnings
}

func (l *limits) quotaGroups(provider string, now time.Time) (groups []tui.QuotaGroup) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, g := range l.groups[provider] {
		var group tui.QuotaGroup
		if !generalGroup(provider, g) {
			group.Name = g.Name
		}
		for _, w := range g.Windows {
			if expired(w, now) {
				continue
			}
			left := percentLeft(w)
			window := tui.QuotaWindow{Label: quotaLabel(w.Label), LeftPercent: left, Low: left <= quotaFloor}
			if !w.ResetsAt.IsZero() {
				window.Resets = formatReset(w.ResetsAt, now)
				window.ResetsShort = formatResetShort(w.ResetsAt, now)
			}
			group.Windows = append(group.Windows, window)
		}
		if len(group.Windows) > 0 {
			groups = append(groups, group)
		}
	}
	return groups
}

func quotaLabel(label string) string {
	switch label {
	case "5h":
		return "5-hour"
	case "weekly":
		return "Weekly"
	}
	return cmp.Or(label, "Quota")
}

func keepLowest(lowest map[string]int, w harness.UsageWindow) {
	label := cmp.Or(w.Label, "quota")
	if left, known := lowest[label]; !known || percentLeft(w) < left {
		lowest[label] = percentLeft(w)
	}
}

func generalGroup(provider string, g harness.UsageGroup) bool {
	return g.Name == "" || strings.EqualFold(g.Name, provider)
}

func (l *limits) exhaustedReset(provider string, now time.Time) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	groups := l.groups[provider]
	if len(groups) != 1 || !generalGroup(provider, groups[0]) {
		return time.Time{}, false
	}
	var resets []time.Time
	for _, w := range groups[0].Windows {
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
	for provider := range l.groups {
		snapshot[provider] = l.quotaLocked(provider, now)
	}
	return snapshot
}

func (l *limits) quotaLocked(provider string, now time.Time) session.Quota {
	quota := session.Quota{Remaining: map[string]int{}}
	stale := now.Sub(l.recorded[provider]) >= quotaInterval
	unknownReset := false
	for _, g := range l.groups[provider] {
		general := generalGroup(provider, g)
		for _, w := range g.Windows {
			full := general && w.UsedPercent >= 100
			if expired(w, now) || full && w.ResetsAt.IsZero() && stale {
				continue
			}
			if !general {
				if quota.Groups == nil {
					quota.Groups = map[string]map[string]int{}
				}
				if quota.Groups[g.Name] == nil {
					quota.Groups[g.Name] = map[string]int{}
				}
				keepLowest(quota.Groups[g.Name], w)
				continue
			}
			keepLowest(quota.Remaining, w)
			if !full {
				continue
			}
			quota.Exhausted = true
			unknownReset = unknownReset || w.ResetsAt.IsZero()
			if w.ResetsAt.After(quota.ResetsAt) {
				quota.ResetsAt = w.ResetsAt
			}
		}
	}
	if unknownReset {
		quota.ResetsAt = time.Time{}
	}
	return quota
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
		a.queryQuota(name, a.warnResults(name))
		a.warnAll(a.limits.warnCached(name, time.Now()))
	}
}

func (a *app) warnResults(name string) func([]harness.ProviderUsage) {
	return func(results []harness.ProviderUsage) {
		for _, u := range results {
			if u.Err == "" {
				a.warnAll(a.limits.record(name, u.Groups, time.Now()))
			}
		}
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
					a.warnAll(a.limits.record(name, u.Groups, time.Now()))
				default:
					a.limits.keep(name, u.Groups)
				}
			}
		})
	}
}

func (a *app) queryQuota(name string, apply func([]harness.ProviderUsage)) {
	usageFn := a.usage
	if usageFn == nil {
		return
	}
	run := func(apply func([]harness.ProviderUsage)) func(context.Context) {
		return func(ctx context.Context) {
			results := usageFn(ctx, []string{name})
			if ctx.Err() != nil {
				return
			}
			apply(results)
			a.updateStatus()
		}
	}
	a.limits.check(name, run(apply), run(a.warnResults(name)), a.warnAll)
}

func (a *app) warnAll(warnings []string) {
	for _, warning := range warnings {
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

func (a *app) usageCommand(ctx context.Context, live bool) error {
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
	queryCtx, done := a.progress(ctx, live, tui.Work{Agent: "Usage", Tool: "Checking provider limits…"})
	defer done()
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

func formatResetShort(at, now time.Time) string {
	r, n := at.Local(), now.Local()
	if r.Year() == n.Year() && r.YearDay() == n.YearDay() {
		return r.Format("15:04")
	}
	return r.Format("Jan 2")
}

func formatUsageWindow(w harness.UsageWindow, now time.Time) string {
	left := percentLeft(w)
	s := fmt.Sprintf("%d%% left (%d%% used)", left, 100-left)
	if w.Label != "" {
		s = w.Label + ": " + s
	}
	if !w.ResetsAt.IsZero() {
		s += " · resets " + formatReset(w.ResetsAt, now)
	}
	return s
}

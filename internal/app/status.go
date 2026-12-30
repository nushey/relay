package app

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/tui"
)

const branchInterval = 2 * time.Second

var branchTicks = func() (<-chan time.Time, func()) {
	ticker := time.NewTicker(branchInterval)
	return ticker.C, ticker.Stop
}

func formatTarget(harnessName, model, observed string) string {
	if observed != "" {
		model = observed
	}
	if harnessName == "" {
		return ""
	}
	if model == "" {
		return harnessName
	}
	return harnessName + "/" + model
}

func (a *app) refreshBranch(ctx context.Context) (changed bool) {
	branch := changes.Branch(ctx)
	if ctx.Err() != nil {
		return false
	}
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	changed = a.branch != branch
	a.branch = branch
	return changed
}

func (a *app) syncBranch(ctx context.Context) {
	if a.refreshBranch(ctx) {
		a.updateStatus()
	}
}

func (a *app) watchBranch(ctx context.Context) (stop func()) {
	if !a.interactive() {
		return func() {}
	}
	if _, err := changes.Root(ctx); err != nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	ticks, stopTicks := branchTicks()
	var watcher sync.WaitGroup
	watcher.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
				a.syncBranch(ctx)
			}
		}
	})
	return func() {
		cancel()
		watcher.Wait()
		stopTicks()
	}
}

func (a *app) interactive() bool {
	return a.ui.Status != nil
}

func (a *app) updateStatus() {
	a.publishMu.Lock()
	defer a.publishMu.Unlock()
	state := ""
	if a.coord != nil && a.coord.IsPaused() {
		state = "Paused: quota"
		if p := a.coord.Snapshot().Principal; p != nil && p.Undelivered() {
			state = "Paused: report pending"
		}
	}
	mode, pendingMode := a.modes.state()
	a.statusMu.Lock()
	defaultTarget := a.defaultTarget
	branch := a.branch
	loading := a.loading
	a.statusMu.Unlock()
	pending := ""
	if pendingMode != "" && pendingMode != mode {
		pending = string(pendingMode)
	}
	status := tui.Status{Target: a.conversation.target(), DefaultTarget: defaultTarget, Repo: a.repo, Branch: branch, State: state, Loading: loading, Mode: string(mode), PendingMode: pending, WorkMode: string(a.conversation.workMode())}
	status.Effort = a.conversation.effectiveEffort()
	a.addFigures(&status)
	a.ui.SetStatus(status)
}

func (a *app) addFigures(status *tui.Status) {
	if _, u := a.conversation.contextUsage(); u.Used > 0 {
		switch {
		case u.Window > 0:
			status.Context = fmt.Sprintf("ctx %d%%", u.Used*100/u.Window)
		case u.Used >= 1000:
			status.Context = fmt.Sprintf("ctx %dk", u.Used/1000)
		default:
			status.Context = fmt.Sprintf("ctx %d", u.Used)
		}
		status.ContextHigh = nearContextLimit(u)
	}
	name, _ := a.conversation.active()
	addQuota(status, a.limits.lowest(name, time.Now()))
}

func addQuota(status *tui.Status, lowest map[string]int) {
	if len(lowest) == 0 {
		return
	}
	labels := slices.Sorted(maps.Keys(lowest))
	worst := slices.MinFunc(labels, func(x, y string) int { return cmp.Compare(lowest[x], lowest[y]) })
	short := map[string]string{"weekly": "wk"}
	status.QuotaShort = fmt.Sprintf("%s %d%% left", cmp.Or(short[worst], worst), lowest[worst])
	status.Quota = status.QuotaShort
	status.QuotaLow = lowest[worst] <= quotaFloor
	var full []string
	worstShown := false
	for _, label := range []string{"5h", "weekly"} {
		if left, known := lowest[label]; known {
			full = append(full, fmt.Sprintf("%s %d%%", cmp.Or(short[label], label), left))
			worstShown = worstShown || left == lowest[worst]
		}
	}
	if len(full) > 0 && (worstShown || !status.QuotaLow) {
		status.Quota = strings.Join(full, " ") + " left"
	}
}

func (a *app) setLoading(label string) {
	a.statusMu.Lock()
	a.loading = label
	a.statusMu.Unlock()
	a.updateStatus()
}

func (a *app) setDefault(target, effort string) {
	a.statusMu.Lock()
	a.defaultTarget, a.defaultEffort = target, effort
	a.statusMu.Unlock()
	a.updateStatus()
}

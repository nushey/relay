package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const (
	branchInterval   = 2 * time.Second
	changesTimeout   = 10 * time.Second
	syncTimeout      = 2 * time.Second
	changesEveryTick = 2
	maxChangeEntries = 100
)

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

func (a *app) refreshChanges(ctx context.Context, timeout time.Duration) (changed bool) {
	if !a.interactive() {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	files, err := changes.ListWorkingChanges(ctx)
	if ctx.Err() != nil || err != nil && !errors.Is(err, changes.ErrOutsideRepository) {
		return false
	}
	summary := summarizeChanges(files)
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	old := a.workTree
	changed = old.Files != summary.Files || old.Added != summary.Added || old.Removed != summary.Removed || old.Partial != summary.Partial || !slices.Equal(old.Entries, summary.Entries)
	a.workTree = summary
	return changed
}

func summarizeChanges(files []changes.ChangedFile) tui.ChangesStatus {
	summary := tui.ChangesStatus{Files: len(files)}
	for _, file := range files {
		summary.Added += file.Added
		summary.Removed += file.Removed
		unmeasured := !file.Binary && file.Note != ""
		summary.Partial = summary.Partial || unmeasured
		if len(summary.Entries) == maxChangeEntries {
			continue
		}
		status := string(file.Status)
		if file.Untracked {
			status = "?"
		}
		summary.Entries = append(summary.Entries, tui.ChangeItem{Path: file.Path, Status: status, Added: file.Added, Removed: file.Removed, Binary: file.Binary, Unmeasured: unmeasured})
	}
	return summary
}

func (a *app) refreshWorkspace(ctx context.Context) (changed bool) {
	branch := a.refreshBranch(ctx)
	tree := a.refreshChanges(ctx, syncTimeout)
	return branch || tree
}

func (a *app) syncWorkspace(ctx context.Context) {
	if a.refreshWorkspace(ctx) {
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
		for tick := 1; ; tick++ {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
				changed := a.refreshBranch(ctx)
				if tick%changesEveryTick == 0 && a.refreshChanges(ctx, changesTimeout) {
					changed = true
				}
				if changed {
					a.updateStatus()
				}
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
	workTree := a.workTree
	a.statusMu.Unlock()
	pending := ""
	if pendingMode != "" && pendingMode != mode {
		pending = string(pendingMode)
	}
	status := tui.Status{Target: a.conversation.target(), DefaultTarget: defaultTarget, Repo: a.repo, Branch: branch, State: state, Loading: loading, Mode: string(mode), PendingMode: pending, WorkMode: string(a.conversation.workMode())}
	status.Effort = a.conversation.effectiveEffort()
	status.Changes, status.Routes = workTree, a.configuredRoutes()
	a.addFigures(&status)
	a.ui.SetStatus(status)
}

func (a *app) addFigures(status *tui.Status) {
	if _, u := a.conversation.contextUsage(); u.Used > 0 {
		status.Context = tui.ContextStatus{Used: u.Used, Window: u.Window, High: nearContextLimit(u)}
	}
	name, _ := a.conversation.active()
	now := time.Now()
	status.Quota = a.limits.quotaGroups(name, now)
	a.limits.onNextReset(name, now, a.updateStatus)
}

func (a *app) configuredRoutes() (routes []tui.RouteStatus) {
	if a.coord == nil {
		return nil
	}
	configured := a.coord.Routes()
	active := make(map[session.RouteRole]bool)
	for _, job := range a.conversation.jobs() {
		if isActiveJob(job.State) {
			active[job.Role] = true
		}
	}
	for _, role := range session.RouteRoles() {
		if route, ok := configured[role]; ok {
			name, model, _ := a.coord.Target(route.Model)
			routes = append(routes, tui.RouteStatus{
				Role: string(role), Target: route.Model, Effort: route.Effort,
				DisplayName: a.coord.DisplayName(name, model), Active: active[role],
			})
		}
	}
	return routes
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

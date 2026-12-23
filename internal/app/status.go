package app

import (
	"context"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/tui"
)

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

func (a *app) refreshBranch(ctx context.Context) {
	branch := changes.Branch(ctx)
	a.statusMu.Lock()
	a.branch = branch
	a.statusMu.Unlock()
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
	a.ui.SetStatus(tui.Status{Target: a.conversation.target(), DefaultTarget: defaultTarget, Repo: a.repo, Branch: branch, State: state, Loading: loading, Mode: string(mode), PendingMode: pending})
}

func (a *app) setLoading(label string) {
	a.statusMu.Lock()
	a.loading = label
	a.statusMu.Unlock()
	a.updateStatus()
}

func (a *app) setDefaultTarget(target string) {
	a.statusMu.Lock()
	a.defaultTarget = target
	a.statusMu.Unlock()
	a.updateStatus()
}

package app

import (
	"context"
	"fmt"
	"time"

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
	status := tui.Status{Target: a.conversation.target(), DefaultTarget: defaultTarget, Repo: a.repo, Branch: branch, State: state, Loading: loading, Mode: string(mode), PendingMode: pending}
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
	if left, known := a.limits.lowest(name, time.Now()); known {
		status.Quota = fmt.Sprintf("quota %d%% left", left)
		status.QuotaLow = left <= quotaFloor
	}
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

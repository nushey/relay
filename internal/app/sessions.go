package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func sessionOptions(sessions []session.History, activeID string) []tui.SelectOption {
	opts := make([]tui.SelectOption, len(sessions))
	for i, h := range sessions {
		opts[i] = tui.SelectOption{
			Label:  fmt.Sprintf("%s · %s · %d messages", h.Updated.Local().Format("2006-01-02 15:04"), formatTarget(h.Harness, h.Model, h.Observed), len(h.Entries)),
			Value:  h.ID,
			Active: activeID != "" && h.ID == activeID,
		}
	}
	return opts
}

func (a *app) replayHistory(entries []session.Entry, interrupted int) {
	for _, entry := range entries {
		a.ui.Entry(tuiRole(entry.Role), entry.Title, entry.Text)
	}
	if interrupted > 0 {
		a.system(fmt.Sprintf("Warning: marked %d running job(s) as interrupted; check git status.", interrupted))
	}
}

func (a *app) openSession(ctx context.Context) {
	h := a.conversation.snapshot()
	if h.ID != "" && h.NativeID == "" {
		a.system("No recoverable native session ID. History is loaded; use /model to start another thread.")
	} else if err := a.openOrchestrator(ctx, h.Harness, h.Model, h.NativeID, h.Effort, h.ID != "" || !a.interactive()); err != nil {
		a.fail(err.Error() + " · Use /model to start another thread.")
	}
}

func (a *app) resetSessionState() {
	a.prompter.reset()
	a.activity.reset()
	a.modes.resetWorkers()
	a.recoveryPending = false
}

func (a *app) newRun(context.Context, invocation) (effect, error) {
	return change(scopeConversation, func(ctx context.Context) error { return a.startSession(ctx, false) }), nil
}

func (a *app) startSession(ctx context.Context, renew bool) error {
	defer a.modes.hold()()
	defer a.conversation.transition()()
	if err := a.coord.Idle(); err != nil {
		return err
	}
	var carried, handoff string
	var renewal *session.Renewal
	var truncated bool
	if renew {
		if a.coord.IsPaused() {
			if p := a.coord.Snapshot().Principal; p != nil && p.Undelivered() {
				a.system(reportPending)
				return nil
			}
			a.system("Paused on quota. Use /recover, /retry or /model CLI/model first.")
			return nil
		}
		h := a.conversation.snapshot()
		h.Paused, h.PausedJobs, h.Principal = nil, nil, nil
		chat := h
		chat.Jobs = nil
		carried, truncated = session.CarryOverWithStatus(&chat)
		if carried == session.CarryOver(&session.History{Carried: h.Carried}) {
			a.system("Nothing to renew yet.")
			return nil
		}
		handoff = session.Handoff(&h)
	}
	a.setLoading("Starting session…")
	clearLoading := sync.OnceFunc(func() { a.setLoading("") })
	defer clearLoading()
	dirs := a.sessionWorktrees()
	if renew || len(dirs) > 0 || a.conversation.workModeDirty() {
		save := a.saveStarted
		if renew {
			save = a.save
		}
		if err := save(); err != nil {
			return err
		}
	}
	var kept []string
	if renew {
		kept, dirs = dirs, nil
	}
	cleaned, warnings := a.removeWorktrees(ctx, dirs)
	if cleaned > 0 {
		if err := a.saveStarted(); err != nil {
			a.failAll(warnings)
			return err
		}
	}
	h := a.conversation.snapshot()
	if err := a.coord.Reset(); err != nil {
		a.failAll(warnings)
		return err
	}
	var workMode session.WorkMode
	if renew {
		workMode = h.WorkMode
		renewal = &session.Renewal{Previous: h.ID, Entries: len(h.Entries), Truncated: truncated}
	}
	a.conversation.close()
	a.conversation.load(session.History{Harness: h.Harness, Model: h.Model, Effort: h.Effort, Carried: carried, Renewal: renewal, WorkMode: workMode})
	a.coord.SetHandoff(handoff)
	a.updateStatus()
	a.resetSessionState()
	a.ui.Clear()
	a.activity.publish()
	a.prepareWorktrees(ctx)
	openErr := a.openOrchestrator(ctx, h.Harness, h.Model, "", h.Effort, !a.interactive())
	if openErr != nil {
		a.fail(openErr.Error() + " · Use /model to start another thread.")
	}
	a.refreshWorkspace(ctx)
	a.failAll(warnings)
	if cleaned > 0 && !a.interactive() {
		a.system(fmt.Sprintf("Removed %d preserved worktree(s).", cleaned))
	}
	clearLoading()
	a.publishSkills()
	switch {
	case renew:
		message := "Conversation renewed. The previous one is saved; use /resume to go back."
		if openErr != nil {
			message = "The previous conversation is saved; use /resume to go back."
		}
		if len(kept) > 0 {
			message += "\nKept conflict worktrees:\n" + strings.Join(kept, "\n")
		}
		a.systemMessage(message)
	case !a.interactive():
		a.system("Started a new session.")
	}
	return nil
}

func (a *app) listSessions() (sessions []session.History, skipped []string, err error) {
	sessions, skipped, err = a.store.List()
	if err != nil {
		return nil, nil, err
	}
	for _, path := range skipped {
		a.fail("Warning: skipped unreadable session file " + path)
	}
	return sessions, skipped, nil
}

func (a *app) selectSession(sessions []session.History, id string) (selected session.History, interrupted int, err error) {
	idx := slices.IndexFunc(sessions, func(h session.History) bool { return h.ID == id })
	if idx < 0 {
		return session.History{}, 0, errors.New("invalid session")
	}
	selected = sessions[idx]
	a.recoverWorktrees(&selected)
	interrupted = markInterrupted(&selected)
	if interrupted > 0 {
		if err := a.store.Save(&selected); err != nil {
			return session.History{}, 0, err
		}
	}
	return selected, interrupted, nil
}

func (a *app) resumeRun(context.Context, invocation) (effect, error) {
	sessions, _, err := a.listSessions()
	if err != nil {
		return effect{}, err
	}
	if len(sessions) == 0 {
		a.system("No saved sessions in this directory.")
		return effect{}, nil
	}
	activeID := a.conversation.id()
	id := a.prompter.ask(tui.Prompt{Kind: tui.Select, Text: "Resume session", Options: sessionOptions(sessions, activeID)})
	if id == "" {
		return effect{}, nil
	}
	if id == activeID {
		a.system("Session is already active.")
		return effect{}, nil
	}
	return change(scopeConversation, func(ctx context.Context) error { return a.switchSession(ctx, sessions, id) }), nil
}

func (a *app) switchSession(ctx context.Context, sessions []session.History, id string) error {
	selected, interrupted, err := a.selectSession(sessions, id)
	if err != nil {
		return err
	}
	defer a.modes.hold()()
	defer a.conversation.transition()()
	if a.conversation.workModeDirty() {
		if err := a.saveStarted(); err != nil {
			return err
		}
	}
	if err := a.coord.Reset(); err != nil {
		return err
	}
	a.conversation.close()
	a.resetSessionState()
	a.setLoading("Resuming session…")
	a.ui.Clear()
	a.conversation.load(selected)
	a.updateStatus()
	a.replayHistory(selected.Entries, interrupted)
	a.coord.Restore(&selected)
	a.conversation.setEffort(a.supportedEffort(selected.Harness, cmp.Or(selected.Model, selected.Observed), selected.Effort))
	a.prepareWorktrees(ctx)
	a.activity.publish()
	a.openSession(ctx)
	a.checkActiveQuota()
	a.refreshWorkspace(ctx)
	a.setLoading("")
	a.publishSkills()
	a.announcePause()
	return nil
}

func (a *app) announcePause() {
	a.recoveryPending = a.coord.IsPaused()
	if a.coord.Principal != nil {
		a.system(principalNotice(a.coord.Principal))
	} else if len(a.coord.PausedJobs) > 0 {
		a.system(delegatePaused)
	}
}

func markInterrupted(h *session.History) int {
	count := 0
	for i := range h.Jobs {
		if isActiveJob(h.Jobs[i].State) {
			h.Jobs[i].State = session.StateInterrupted
			count++
		}
	}
	return count
}

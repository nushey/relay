package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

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
	} else if err := a.open(ctx, h.Harness, h.Model, h.NativeID); err != nil {
		a.fail(err.Error() + " · Use /model to start another thread.")
	}
}

func (a *app) resetSessionState() {
	a.prompter.reset()
	a.activity.reset()
	a.modes.resetWorkers()
}

func (a *app) resetSession(ctx context.Context) error {
	defer a.modes.hold()()
	if err := a.coord.Idle(); err != nil {
		return err
	}
	h := a.conversation.snapshot()
	dirs := a.sessionWorktrees()
	if len(dirs) > 0 && h.ID != "" {
		if err := a.store.Save(&h); err != nil {
			return err
		}
	}
	cleaned := a.removeWorktrees(ctx, dirs)
	h = a.conversation.snapshot()
	if cleaned > 0 && h.ID != "" {
		if err := a.store.Save(&h); err != nil {
			return err
		}
	}
	if err := a.coord.Reset(); err != nil {
		return err
	}
	a.conversation.close()
	a.conversation.load(session.History{Harness: h.Harness, Model: h.Model})
	a.resetSessionState()
	a.ui.Clear()
	a.activity.publish()
	a.prepareWorktrees(ctx)
	if cleaned > 0 {
		a.system(fmt.Sprintf("Removed %d preserved worktree(s).", cleaned))
	}
	if err := a.open(ctx, h.Harness, h.Model, ""); err != nil {
		a.fail(err.Error() + " · Use /model to start another thread.")
	}
	a.refreshBranch(ctx)
	a.updateStatus()
	a.publishSkills()
	a.system("Started a new session.")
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

func (a *app) resumeSession(ctx context.Context) error {
	sessions, _, err := a.listSessions()
	if err != nil {
		return err
	}
	if len(sessions) == 0 {
		a.system("No saved sessions in this directory.")
		return nil
	}
	activeID := a.conversation.id()
	id := a.prompter.ask(tui.Prompt{Kind: tui.Select, Text: "Resume session", Options: sessionOptions(sessions, activeID)})
	if id == "" {
		return nil
	}
	if id == activeID {
		a.system("Session is already active.")
		return nil
	}
	for i := range sessions {
		if sessions[i].Diffs == nil {
			sessions[i].Diffs = map[string]string{}
		}
	}
	selected, interrupted, err := a.selectSession(sessions, id)
	if err != nil {
		return err
	}
	defer a.modes.hold()()
	if err := a.coord.Reset(); err != nil {
		return err
	}
	a.conversation.close()
	a.resetSessionState()
	a.ui.Clear()
	a.conversation.load(selected)
	a.replayHistory(selected.Entries, interrupted)
	a.coord.Restore(&selected)
	a.prepareWorktrees(ctx)
	a.activity.publish()
	a.openSession(ctx)
	a.refreshBranch(ctx)
	a.updateStatus()
	a.publishSkills()
	a.announcePause()
	return nil
}

func (a *app) announcePause() {
	if a.coord.Principal != nil {
		a.system(principalPaused)
	} else if a.coord.Paused != nil {
		a.system(delegatePaused)
	}
}

func markInterrupted(h *session.History) int {
	count := 0
	for i := range h.Jobs {
		switch h.Jobs[i].State {
		case session.StateRunning, session.StateQueued, session.StateIntegrating:
			h.Jobs[i].State = session.StateInterrupted
			count++
		}
	}
	return count
}

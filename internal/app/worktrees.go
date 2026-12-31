package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/session"
)

func worktreeName(sessionID, jobID string) string {
	name := jobID[:min(len(jobID), 12)]
	if sessionID == "" {
		return name
	}
	sum := sha256.Sum256([]byte(sessionID))
	return fmt.Sprintf("%x-%s", sum[:6], name)
}

func integratingWorktreeNames(sessionID, jobID string) []string {
	names := []string{worktreeName(sessionID, jobID)}
	if sessionID != "" {
		names = append(names, sessionID+"-"+jobID[:min(len(jobID), 12)])
		if !strings.HasPrefix(jobID, "job-") {
			names = append(names, worktreeName("", jobID))
		}
	}
	return names
}

func (a *app) prepareWorktrees(ctx context.Context) {
	a.coord.WorktreesSupported = false
	root, err := changes.Root(ctx)
	if err != nil {
		return
	}
	a.coord.WorktreesSupported = changes.CheckMergeTreeSupport(ctx) == nil
	sessions, err := a.projectSessions()
	if err != nil {
		a.fail("Warning: could not prune worktrees: " + err.Error())
		return
	}
	var keep []string
	for _, h := range append(sessions, a.conversation.snapshot()) {
		for _, job := range h.Jobs {
			if job.State == session.StateIntegrating {
				keep = append(keep, integratingWorktreeNames(h.ID, job.ID)...)
			}
			if job.WorktreePath != "" {
				keep = append(keep, filepath.Base(job.WorktreePath))
			}
		}
	}
	if err := changes.PruneWorktrees(ctx, root, a.store.WorktreesDir(), keep); err != nil {
		a.fail("Warning: could not prune worktrees: " + err.Error())
	}
}

func (a *app) projectSessions() ([]session.History, error) {
	sessions, skipped, err := a.store.ListProject()
	if err == nil && len(skipped) > 0 {
		err = errors.New(strings.Join(skipped, ", "))
	}
	return sessions, err
}

func (a *app) recoverWorktrees(h *session.History) {
	for i, job := range h.Jobs {
		if job.State != session.StateIntegrating {
			continue
		}
		if job.WorktreePath != "" {
			continue
		}
		for _, name := range integratingWorktreeNames(h.ID, job.ID) {
			dir := filepath.Join(a.store.WorktreesDir(), name)
			if info, err := os.Lstat(dir); err == nil && info.IsDir() {
				h.Jobs[i].WorktreePath = dir
				break
			}
		}
	}
}

func (a *app) preservedWorktrees() []string {
	entries, err := os.ReadDir(a.store.WorktreesDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		a.fail("Warning: could not list worktrees: " + err.Error())
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, filepath.Join(a.store.WorktreesDir(), entry.Name()))
		}
	}
	return dirs
}

func (a *app) cleanableWorktrees() []string {
	sessions, err := a.projectSessions()
	if err != nil {
		a.fail("Warning: kept orphaned worktrees because saved sessions could not be read: " + err.Error())
		return a.sessionWorktrees()
	}
	activeID := a.conversation.id()
	var dirs, names []string
	for _, h := range sessions {
		if h.ID == activeID {
			continue
		}
		for _, job := range h.Jobs {
			if job.WorktreePath != "" {
				dirs = append(dirs, job.WorktreePath)
			}
			if job.State == session.StateIntegrating {
				names = append(names, integratingWorktreeNames(h.ID, job.ID)...)
			}
		}
	}
	return slices.DeleteFunc(a.preservedWorktrees(), func(dir string) bool {
		return slices.Contains(dirs, dir) || slices.Contains(names, filepath.Base(dir))
	})
}

func (a *app) sessionWorktrees() []string {
	var dirs []string
	for _, job := range a.conversation.jobs() {
		if job.WorktreePath == "" {
			continue
		}
		if _, err := os.Lstat(job.WorktreePath); err == nil {
			dirs = append(dirs, job.WorktreePath)
		}
	}
	return dirs
}

func (a *app) removeWorktrees(ctx context.Context, dirs []string) (int, []string) {
	root := projectRoot(ctx)
	removed := 0
	var warnings []string
	for _, dir := range dirs {
		if filepath.Dir(dir) != a.store.WorktreesDir() {
			continue
		}
		if err := changes.RemoveWorktree(ctx, root, dir); err != nil {
			warnings = append(warnings, "Warning: could not remove worktree "+dir+": "+err.Error())
			continue
		}
		removed++
		a.conversation.dropWorktree(a.coord, dir)
	}
	return removed, warnings
}

func (a *app) cleanCommand(ctx context.Context) error {
	removed, warnings := a.removeWorktrees(ctx, a.cleanableWorktrees())
	a.failAll(warnings)
	a.syncWorkspace(ctx)
	if removed == 0 {
		a.system("No preserved worktrees to clean.")
		return nil
	}
	a.system(fmt.Sprintf("Removed %d preserved worktree(s).", removed))
	a.activity.publish()
	return a.saveStarted()
}

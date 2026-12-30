package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/process"
	"github.com/nushey/relay/internal/session"
)

const setupTimeout = 10 * time.Minute

func (a *app) newWorktreeDir(jobID string) string {
	name := filepath.Join(a.store.WorktreesDir(), worktreeName(a.conversation.id(), jobID))
	dir := name
	for i := 2; ; i++ {
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			return dir
		}
		dir = fmt.Sprintf("%s-%d", name, i)
	}
}

func (a *app) provision(ctx context.Context, data *batchData, cfg changes.WorktreeConfig, job session.Job, tree *writerTree) error {
	prepared := a.announce("provision-wt-"+job.ID, "Preparing worktrees…")
	defer prepared()
	if err := os.MkdirAll(a.store.WorktreesDir(), 0700); err != nil {
		return err
	}
	wt, warnings, err := changes.PrepareWorktree(ctx, data.root, data.base.SHA, a.newWorktreeDir(job.ID), cfg)
	if err != nil {
		return fmt.Errorf("prepare worktree: %w", err)
	}
	prepared()
	tree.wt, tree.workDir = wt, launchDir(data.root, wt.Dir)
	for _, warning := range warnings {
		a.systemMessage("Warning: " + warning)
	}
	if cfg.Setup == "" {
		return nil
	}
	defer a.announce("provision-setup-"+job.ID, "Running worktree setup…")()
	if output, err := process.RunCommand(ctx, wt.Dir, cfg.Setup, setupTimeout); err != nil {
		return fmt.Errorf("worktree setup failed: %w\n%s", err, strings.TrimSpace(output))
	}
	tree.workDir = launchDir(data.root, wt.Dir)
	return nil
}

func (a *app) announce(id, label string) (done func()) {
	ev := harness.ActivityEvent{ID: id, Label: label}
	a.activity.report("", ev)
	return sync.OnceFunc(func() {
		ev.Done = true
		a.activity.report("", ev)
	})
}

func launchDir(root, dir string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return dir
	}
	if cwd, err = filepath.EvalSymlinks(cwd); err != nil {
		return dir
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return dir
	}
	relative, err := filepath.Rel(root, cwd)
	if err != nil || !filepath.IsLocal(relative) {
		return dir
	}
	target := filepath.Join(dir, relative)
	if info, err := os.Stat(target); err != nil || !info.IsDir() || !changes.Contains(dir, target) {
		return dir
	}
	return target
}

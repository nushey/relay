package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/process"
	"github.com/nushey/relay/internal/session"
)

const setupTimeout = 10 * time.Minute

type batchHooks struct {
	a   *app
	ctx context.Context
}

type batchData struct {
	root    string
	base    changes.Commit
	err     error
	reads   bool
	writers map[string]*writerTree
}

type writerTree struct {
	wt       changes.Worktree
	workDir  string
	previous string
	err      error
}

type writerResult struct {
	job     session.Job
	before  session.Job
	tree    *writerTree
	capture changes.CaptureResult
	keep    bool
	reason  string
}

func (h batchHooks) Prepare(ctx context.Context, jobs []session.Job) (session.BatchPlan, error) {
	writes := 0
	for _, job := range jobs {
		if job.Access != session.AccessRead {
			writes++
		}
	}
	data := &batchData{reads: writes < len(jobs)}
	switch {
	case writes == 0:
		data.base.Tree, data.err = changes.TreeSHA(ctx)
	case len(jobs) > 1:
		return h.isolate(ctx, data, jobs)
	}
	return session.BatchPlan{Data: data}, nil
}

func (h batchHooks) isolate(ctx context.Context, data *batchData, jobs []session.Job) (session.BatchPlan, error) {
	a := h.a
	var err error
	if data.root, err = changes.Root(ctx); err != nil {
		return session.BatchPlan{}, err
	}
	if data.base, err = changes.Snapshot(ctx, data.root, ""); err != nil {
		return session.BatchPlan{}, err
	}
	cfg, digest, err := changes.LoadWorktreeConfig(data.root)
	if err != nil {
		return session.BatchPlan{}, err
	}
	approved := cfg.Setup == "" || a.yolo() || a.prompter.approve("", "Worktree setup", data.root, false, harness.Permission{
		Action: "run worktree setup",
		Detail: cfg.Setup,
		Grant:  "setup:" + digest,
	})
	data.writers = map[string]*writerTree{}
	for _, job := range jobs {
		if job.Access == session.AccessRead {
			continue
		}
		tree := &writerTree{previous: job.WorktreePath}
		data.writers[job.ID] = tree
		switch {
		case ctx.Err() != nil:
			tree.err = ctx.Err()
		case !approved:
			a.coord.Deny(job.ID, "run worktree setup: "+cfg.Setup)
			tree.err = errors.New("worktree setup was not approved")
		default:
			tree.err = a.provision(ctx, data, cfg, job, tree)
		}
	}
	return session.BatchPlan{Isolated: true, Data: data}, nil
}

func (a *app) yolo() bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.options.Mode == harness.ModeYolo && (a.pendingMode == "" || a.pendingMode == harness.ModeYolo)
}

func worktreeName(jobID string) string {
	return jobID[:min(len(jobID), 12)]
}

func (a *app) newWorktreeDir(jobID string) string {
	name := filepath.Join(a.store.WorktreesDir(), worktreeName(jobID))
	dir := name
	for i := 2; ; i++ {
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			return dir
		}
		dir = fmt.Sprintf("%s-%d", name, i)
	}
}

func (a *app) provision(ctx context.Context, data *batchData, cfg changes.WorktreeConfig, job session.Job, tree *writerTree) error {
	a.activity.progress("", "Preparing worktrees…")
	defer a.activity.progress("", "")
	if err := os.MkdirAll(a.store.WorktreesDir(), 0700); err != nil {
		return err
	}
	wt, warnings, err := changes.PrepareWorktree(ctx, data.root, data.base.SHA, a.newWorktreeDir(job.ID), cfg)
	if err != nil {
		return fmt.Errorf("prepare worktree: %w", err)
	}
	tree.wt, tree.workDir = wt, launchDir(data.root, wt.Dir)
	for _, warning := range warnings {
		a.systemMessage("Warning: " + warning)
	}
	if cfg.Setup == "" {
		return nil
	}
	a.activity.progress("", "Running worktree setup…")
	if output, err := process.RunCommand(ctx, wt.Dir, cfg.Setup, setupTimeout); err != nil {
		return fmt.Errorf("worktree setup failed: %w\n%s", err, strings.TrimSpace(output))
	}
	tree.workDir = launchDir(data.root, wt.Dir)
	return nil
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

func (h batchHooks) Run(_ context.Context, plan session.BatchPlan, job session.Job, task string) (string, string, error) {
	data, _ := plan.Data.(*batchData)
	var tree *writerTree
	if data != nil {
		tree = data.writers[job.ID]
	}
	if tree == nil {
		return h.a.worker(h.ctx, job, task, nil)
	}
	if tree.err != nil {
		return "", "", tree.err
	}
	result, observed, err := h.a.worker(h.ctx, job, task, tree)
	if err == nil && !h.a.cancelled() {
		if err = changes.KeepWorktree(tree.wt.Dir); err == nil {
			h.a.coord.SetWorktree(job.ID, tree.wt.Dir)
		}
	}
	return result, observed, err
}

func (h batchHooks) Integrate(ctx context.Context, plan session.BatchPlan, jobs []session.Job) (session.BatchOutcome, error) {
	data, ok := plan.Data.(*batchData)
	if !ok {
		return session.BatchOutcome{}, nil
	}
	ctx = context.WithoutCancel(ctx)
	if !plan.Isolated {
		if !data.reads {
			return session.BatchOutcome{}, nil
		}
		return h.a.batchOutcome(nil, h.a.drift(ctx, data)), nil
	}
	var results []*writerResult
	for _, job := range jobs {
		if tree := data.writers[job.ID]; tree != nil && tree.wt.Dir != "" {
			results = append(results, &writerResult{job: job, before: job, tree: tree})
		}
	}
	warnings := h.a.merge(ctx, data, results)
	var updated []session.Job
	for _, r := range results {
		if r.job.State == session.StateIntegrating {
			r.job.State = session.StateCompleted
		}
		if !r.keep {
			r.job.WorktreePath = r.tree.previous
		}
		if r.keep {
			r.job.WorktreePath = r.tree.wt.Dir
			if err := changes.KeepWorktree(r.tree.wt.Dir); err != nil {
				warnings = append(warnings, "Warning: could not mark preserved worktree: "+err.Error())
			}
			reason, _, _ := strings.Cut(r.reason, "\n")
			if reason != "" {
				reason = " (" + reason + ")"
			}
			warnings = append(warnings, fmt.Sprintf("Job %s was not integrated%s; its worktree is preserved at %s (remove it with /clean).", r.job.ID, reason, r.tree.wt.Dir))
		} else if err := changes.RemoveWorktree(ctx, data.root, r.tree.wt.Dir); err != nil {
			warnings = append(warnings, "Warning: could not remove worktree: "+err.Error())
		}
		if r.job.State == r.before.State {
			h.a.record(r.job)
		}
		updated = append(updated, r.job)
	}
	h.a.activity.publish()
	return h.a.batchOutcome(updated, warnings...), nil
}

func (a *app) batchOutcome(jobs []session.Job, warnings ...string) session.BatchOutcome {
	warnings = slices.DeleteFunc(warnings, func(w string) bool { return w == "" })
	for _, warning := range warnings {
		a.systemMessage(warning)
	}
	return session.BatchOutcome{Jobs: jobs, Warning: strings.Join(warnings, "\n")}
}

func (a *app) drift(ctx context.Context, data *batchData) string {
	if errors.Is(data.err, changes.ErrOutsideRepository) {
		a.systemMessage("Not a Git repository: read-only drift check skipped.")
		return ""
	}
	tree, err := "", data.err
	if err == nil {
		tree, err = changes.TreeSHA(ctx)
	}
	return driftWarning(data.base.Tree, tree, err)
}

func driftWarning(before, after string, err error) string {
	switch {
	case err != nil:
		return "Warning: read-only drift check failed: " + err.Error()
	case before != after:
		return "Warning: the working tree changed while read-only jobs ran; check git status and /diff."
	}
	return ""
}

func (r *writerResult) reject(reason string, err error) {
	r.keep, r.reason = true, reason
	r.job.Error = strings.TrimPrefix(r.job.Error+"\nnot integrated: "+reason, "\n")
	if err != nil {
		r.job.Error += ": " + err.Error()
	}
}

func (a *app) capture(ctx context.Context, r *writerResult) {
	capture, err := changes.CaptureCommit(ctx, r.tree.wt)
	if err != nil {
		r.reject("could not capture changes", err)
		return
	}
	r.capture = capture
	diff := capture.Diff
	if capture.Blocked != "" {
		r.reject(capture.Blocked, nil)
		if diff == "" {
			diff = "Diff unavailable: " + capture.Blocked
		}
	}
	a.stateMu.Lock()
	if a.history.Diffs == nil {
		a.history.Diffs = map[string]string{}
	}
	a.history.Diffs[r.job.ID] = describe(diff, nil)
	a.stateMu.Unlock()
	if len(capture.Patch) == 0 {
		return
	}
	if r.job.PatchPath, err = a.savePatch(r.job.ID, capture.Patch); err != nil {
		r.reject("could not save the patch", err)
	}
}

func (a *app) savePatch(jobID string, patch []byte) (string, error) {
	dir := a.store.PatchesDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, jobID+".patch")
	for i := 2; ; i++ {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			path = filepath.Join(dir, fmt.Sprintf("%s-%d.patch", jobID, i))
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = file.Write(patch)
		if err = errors.Join(err, file.Close()); err != nil {
			return "", err
		}
		return path, nil
	}
}

func (a *app) merge(ctx context.Context, data *batchData, results []*writerResult) []string {
	var eligible []*writerResult
	for _, r := range results {
		a.capture(ctx, r)
		if r.before.State == session.StateIntegrating && !r.keep && r.capture.Changed {
			eligible = append(eligible, r)
		}
	}
	if !data.reads && len(eligible) == 0 {
		return nil
	}
	current, err := changes.Snapshot(ctx, data.root, data.base.SHA)
	if err != nil {
		for _, r := range eligible {
			r.reject("could not snapshot the working tree", err)
		}
		return []string{"Warning: could not snapshot the working tree: " + err.Error()}
	}
	var warnings []string
	if data.reads {
		warnings = append(warnings, driftWarning(data.base.Tree, current.Tree, nil))
	}
	merged := current.SHA
	var clean []*writerResult
	for _, r := range eligible {
		next, conflicts, err := changes.MergeCommits(ctx, data.root, data.base.SHA, merged, r.capture.CommitSHA)
		if err == nil && len(conflicts) == 0 {
			err = changes.CheckCaseCollision(ctx, data.root, merged, next)
		}
		switch {
		case len(conflicts) > 0:
			r.keep, r.job.ConflictFiles = true, conflicts
			warnings = append(warnings, fmt.Sprintf("Job %s conflicts in: %s", r.job.ID, strings.Join(conflicts, ", ")))
		case errors.Is(err, changes.ErrCaseCollision):
			r.reject("case collision", err)
		case err != nil:
			r.reject("merge failed", err)
		default:
			merged = next
			clean = append(clean, r)
		}
	}
	if merged == current.SHA {
		return warnings
	}
	if err := changes.ApplyTreeDelta(ctx, data.root, current.SHA, merged); err != nil {
		for _, r := range clean {
			r.reject("could not apply the merged changes", err)
		}
		for _, r := range results {
			r.keep = r.keep || r.capture.Changed
		}
		warnings = append(warnings, "Warning: could not apply the merged changes: "+err.Error())
	}
	return warnings
}

func (a *app) prepareWorktrees(ctx context.Context) {
	if a.coord == nil {
		return
	}
	a.coord.WorktreesSupported = false
	root, err := changes.Root(ctx)
	if err != nil {
		return
	}
	a.coord.WorktreesSupported = changes.CheckMergeTreeSupport(ctx) == nil
	sessions, _, err := a.store.List()
	if err != nil {
		a.fail("Warning: could not prune worktrees: " + err.Error())
		return
	}
	var keep []string
	for _, h := range append(sessions, a.history) {
		for _, job := range h.Jobs {
			if job.State == session.StateIntegrating {
				keep = append(keep, worktreeName(job.ID))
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

func (a *app) recoverWorktrees(h *session.History) {
	for i, job := range h.Jobs {
		if job.State != session.StateIntegrating {
			continue
		}
		if job.WorktreePath != "" {
			continue
		}
		dir := filepath.Join(a.store.WorktreesDir(), worktreeName(job.ID))
		if info, err := os.Lstat(dir); err == nil && info.IsDir() {
			h.Jobs[i].WorktreePath = dir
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
	sessions, skipped, err := a.store.ListProject()
	if err != nil || len(skipped) > 0 {
		reason := strings.Join(skipped, ", ")
		if err != nil {
			reason = err.Error()
		}
		a.fail("Warning: kept orphaned worktrees because saved sessions could not be read: " + reason)
		return a.sessionWorktrees()
	}
	var dirs, names []string
	for _, h := range sessions {
		if h.ID == a.history.ID {
			continue
		}
		for _, job := range h.Jobs {
			if job.WorktreePath != "" {
				dirs = append(dirs, job.WorktreePath)
			}
			if job.State == session.StateIntegrating {
				names = append(names, worktreeName(job.ID))
			}
		}
	}
	return slices.DeleteFunc(a.preservedWorktrees(), func(dir string) bool {
		return slices.Contains(dirs, dir) || slices.Contains(names, filepath.Base(dir))
	})
}

func (a *app) sessionWorktrees() []string {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	var dirs []string
	for _, job := range a.history.Jobs {
		if job.WorktreePath == "" {
			continue
		}
		if _, err := os.Lstat(job.WorktreePath); err == nil {
			dirs = append(dirs, job.WorktreePath)
		}
	}
	return dirs
}

func (a *app) removeWorktrees(ctx context.Context, dirs []string) int {
	root := projectRoot(ctx)
	removed := 0
	for _, dir := range dirs {
		if filepath.Dir(dir) != a.store.WorktreesDir() {
			continue
		}
		if err := changes.RemoveWorktree(ctx, root, dir); err != nil {
			a.fail("Warning: could not remove worktree " + dir + ": " + err.Error())
			continue
		}
		removed++
		a.stateMu.Lock()
		for i := range a.history.Jobs {
			if a.history.Jobs[i].WorktreePath == dir {
				a.history.Jobs[i].WorktreePath = ""
				a.coord.SetWorktree(a.history.Jobs[i].ID, "")
			}
		}
		a.stateMu.Unlock()
	}
	return removed
}

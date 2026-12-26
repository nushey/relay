package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
)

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
	approved := cfg.Setup == "" || a.modes.yolo() || a.prompter.approve(a.promptCtx(), "", "Worktree setup", data.root, false, harness.Permission{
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
	if err == nil && !h.a.modes.cancelled() {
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
			h.a.conversation.amend(h.a.coord, r.job)
		}
		updated = append(updated, r.job)
	}
	h.a.refreshHandoff()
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

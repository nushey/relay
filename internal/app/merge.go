package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/session"
)

type writerResult struct {
	job     session.Job
	before  session.Job
	tree    *writerTree
	capture changes.CaptureResult
	keep    bool
	reason  string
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
	a.conversation.setDiff(r.job.ID, describe(diff, nil))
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

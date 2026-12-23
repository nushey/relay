package app

import (
	"context"
	"fmt"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
)

func (a *app) worker(ctx context.Context, job session.Job, task string, tree *writerTree) (string, string, error) {
	readOnly := job.Access == session.AccessRead
	var baseHead string
	var headErr error
	if !readOnly && tree == nil {
		baseHead, headErr = changes.Head(ctx)
	}
	defer func() {
		if ctx.Err() != nil || tree != nil {
			return
		}
		diff := "Read-only job."
		if !readOnly {
			diff = recordDiff(ctx, baseHead, headErr)
		}
		a.conversation.setDiff(job.ID, diff)
	}()
	root, workDir := projectRoot(ctx), ""
	if tree != nil {
		root, workDir = tree.wt.Dir, tree.workDir
	}
	title := a.jobTitle(job)
	mode := a.modes.startWorker(ctx, job.ID, title)
	var worker harness.Agent
	var release context.CancelFunc
	defer func() {
		a.modes.finishWorker(job.ID)
		closeAgent(worker, release)
	}()
	open := a.subagent
	if open == nil {
		open = registry.Open
	}
	turn, endTurn := context.WithCancel(a.promptCtx())
	defer endTurn()
	host := jobHost{ctx: turn, a: a, jobID: job.ID, title: title, root: root, workDir: workDir, readOnly: readOnly}
	options := harness.Options{Mode: mode, WorkDir: workDir, GrantRoot: root, ReadOnly: readOnly, Host: host}
	var err error
	for {
		release, err = a.opening(ctx, func(ctx context.Context) error {
			agent, err := open(ctx, options, job.Harness, job.Model, job.Native)
			if err == nil {
				worker = agent
			}
			return err
		})
		if err != nil {
			if harness.Quota(err) {
				return "", "", session.ErrQuota
			}
			return "", "", err
		}
		if options.Mode, err = a.modes.adoptWorker(ctx, job.ID, worker); err != nil {
			return "", "", err
		}
		if options.Mode == "" {
			break
		}
		closeAgent(worker, release)
		worker, release = nil, nil
	}
	if id := worker.ID(); id != job.Native {
		if _, err = a.coord.Attach(job.ID, id); err == nil {
			a.conversation.refresh(a.coord, job.ID)
			err = a.save()
		}
		if err != nil {
			return "", "", err
		}
	}
	text, err := worker.Turn(turn, task)
	observed := worker.Model()
	if harness.Quota(err) {
		err = fmt.Errorf("%w: %w", session.ErrQuota, err)
	}
	return text, observed, err
}

func (a *app) denyJob(id, summary string) {
	a.coord.Deny(id, summary)
	a.conversation.refresh(a.coord, id)
	a.activity.publish()
}

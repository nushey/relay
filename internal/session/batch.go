package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type BatchPlan struct {
	Isolated bool
	Data     any
}

type BatchOutcome struct {
	Jobs    []Job
	Warning string
}

type BatchHooks interface {
	Prepare(ctx context.Context, jobs []Job) (BatchPlan, error)
	Run(ctx context.Context, plan BatchPlan, job Job, task string) (result, observed string, err error)
	Integrate(ctx context.Context, plan BatchPlan, jobs []Job) (BatchOutcome, error)
}

type workerHooks Worker

func (workerHooks) Prepare(context.Context, []Job) (BatchPlan, error) { return BatchPlan{}, nil }

func (w workerHooks) Run(ctx context.Context, _ BatchPlan, job Job, task string) (string, string, error) {
	return w(ctx, job, task)
}

func (workerHooks) Integrate(context.Context, BatchPlan, []Job) (BatchOutcome, error) {
	return BatchOutcome{}, nil
}

func (c *Coordinator) execute(ctx context.Context, hooks BatchHooks, limit int, ids []string, retry *retryContext, show func(Job)) {
	plan, err := hooks.Prepare(ctx, c.batch(ids))
	if ctx.Err() == nil && err != nil {
		for _, id := range ids {
			show(c.update(id, func(job *Job) { job.State, job.Error = StateFailed, err.Error() }))
		}
		return
	}
	type outcome struct {
		id, result, observed string
		err                  error
	}
	done := make(chan outcome)
	next, active := 0, 0
	for {
		for active < limit && next < len(ids) && ctx.Err() == nil {
			job := c.update(ids[next], func(job *Job) { job.State = StateRunning })
			next++
			active++
			show(job)
			task := job.Task
			if retry != nil {
				if handoff := jobHandoff(c.Current(retry.history), job, retry.attempts[job.ID]); handoff != "" {
					task = handoff + "\n\n" + task
				}
			}
			go func() {
				result, observed, err := hooks.Run(ctx, plan, job, task)
				done <- outcome{job.ID, result, observed, err}
			}()
		}
		if active == 0 {
			break
		}
		o := <-done
		active--
		show(c.update(o.id, func(job *Job) {
			job.Observed, job.Error, job.Result = o.observed, "", o.result
			switch {
			case ctx.Err() != nil:
				job.State = StateCancelled
			case errors.Is(o.err, ErrQuota):
				job.State, job.Error = StatePaused, o.err.Error()
				attempt := interrupted(o.err)
				attempt.Harness, attempt.Model = job.Harness, cmp.Or(job.Model, job.Observed)
				attempt.Isolated = plan.Isolated && job.Access != AccessRead
				var earlier []Attempt
				if retry != nil {
					earlier = retry.attempts[job.ID]
				}
				attempts := append(slices.Clip(earlier), attempt)
				c.PausedJobs = append(c.PausedJobs, Pause{Input: job.Task, Job: job.ID, Attempts: attempts})
				c.syncPaused()
			case o.err != nil:
				job.State, job.Error = StateFailed, o.err.Error()
			case plan.Isolated && job.Access == AccessWrite:
				job.State = StateIntegrating
			default:
				job.State = StateCompleted
			}
		}))
	}
	for _, id := range ids[next:] {
		show(c.update(id, func(job *Job) { job.State = StateCancelled }))
	}
	c.integrate(ctx, hooks, plan, ids, show)
}

func (c *Coordinator) integrate(ctx context.Context, hooks BatchHooks, plan BatchPlan, ids []string, show func(Job)) {
	if ctx.Err() != nil {
		for _, job := range c.batch(ids) {
			if job.State == StateIntegrating {
				show(c.update(job.ID, func(job *Job) { job.State = StateCancelled }))
			}
		}
	}
	jobs := c.batch(ids)
	cleanup := ctx
	if ctx.Err() != nil {
		cleanup = context.WithoutCancel(ctx)
	}
	outcome, err := hooks.Integrate(cleanup, plan, jobs)
	updated := make(map[string]Job)
	for _, job := range outcome.Jobs {
		updated[job.ID] = job
	}
	for _, before := range jobs {
		after, reported := updated[before.ID]
		if !reported && before.State != StateIntegrating {
			continue
		}
		job := c.update(before.ID, func(job *Job) {
			if reported {
				job.State, job.Error = after.State, after.Error
				job.ConflictFiles, job.WorktreePath, job.PatchPath = after.ConflictFiles, after.WorktreePath, after.PatchPath
			}
			switch {
			case job.State != StateIntegrating:
			case ctx.Err() != nil:
				job.State = StateCancelled
			case err != nil:
				job.State, job.Error = StateFailed, err.Error()
			default:
				job.State, job.Error = StateFailed, "not integrated"
			}
		})
		if job.State != before.State {
			show(job)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if outcome.Warning != "" {
		c.warnings = append(c.warnings, outcome.Warning)
	}
	if err != nil {
		c.warnings = append(c.warnings, "Integration failed: "+err.Error())
		c.blocked = true
	}
}

func (c *Coordinator) abort(ids []string, err error, show func(Job)) {
	for _, id := range ids {
		show(c.update(id, func(job *Job) {
			job.State = StateCancelled
			if !errors.Is(err, context.Canceled) {
				job.Error = err.Error()
			}
		}))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeBatch()
}

func (c *Coordinator) CancelJobs(id string) ([]Job, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.idle(); err != nil {
		return nil, nil, err
	}
	var cancelled, previous []Job
	var kept []Pause
	for _, pause := range c.PausedJobs {
		job := c.jobs[pause.Job]
		if id != "" && pause.Job != id || job.State != StatePaused {
			kept = append(kept, pause)
			continue
		}
		previous = append(previous, job)
		job.State = StateCancelled
		c.jobs[job.ID] = job
		cancelled = append(cancelled, job)
	}
	if len(cancelled) == 0 {
		if id != "" {
			return nil, nil, fmt.Errorf("no paused delegation %s", id)
		}
		return nil, nil, errors.New("no paused delegation")
	}
	paused, pausedJobs, handoff := c.Paused, c.PausedJobs, c.Handoff
	batch, warnings, blocked := c.Batch, c.warnings, c.blocked
	c.PausedJobs = kept
	c.syncPaused()
	c.closeBatch()
	return cancelled, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, job := range previous {
			c.jobs[job.ID] = job
		}
		c.Paused, c.PausedJobs, c.Handoff = paused, pausedJobs, handoff
		c.Batch, c.warnings, c.blocked = batch, warnings, blocked
	}, nil
}

func (c *Coordinator) closeBatch() {
	if len(c.PausedJobs) == 0 {
		c.Batch, c.warnings, c.blocked = nil, nil, false
	}
}

func (c *Coordinator) report() Pause {
	allowed := !c.blocked
	lines := []string{"Relay delegation batch finished:"}
	for _, id := range c.Batch {
		job := c.jobs[id]
		access := job.Access
		if access == "" {
			access = AccessWrite
		}
		line := fmt.Sprintf("- %s · %s/%s · %s · %s", job.ID, job.Harness, job.Model, access, job.State)
		if len(job.ConflictFiles) > 0 {
			line += " · conflicts: " + strings.Join(job.ConflictFiles, ", ")
		}
		lines = append(lines, line)
		allowed = allowed && job.State == StateCompleted && len(job.ConflictFiles) == 0 && job.WorktreePath == ""
	}
	lines = append(lines, c.warnings...)
	if allowed {
		lines = append(lines, "Read agent_result for each ID and evaluate the outcomes. If the goal the user already authorized needs further work, you may queue the next delegations and end your turn. If it needs a decision or approval from the user, end your turn and ask. Otherwise report the outcomes. Do not rerun these delegations.")
	} else {
		lines = append(lines, "Read agent_result for each ID and report the outcomes to the user. Delegation is disabled for this turn: end your turn and ask the user how to continue.")
	}
	pause := Pause{Input: strings.Join(lines, "\n"), Batch: c.Batch, DelegationAllowed: allowed}
	if len(c.Batch) > 0 {
		pause.Job = c.Batch[len(c.Batch)-1]
	}
	c.closeBatch()
	return pause
}

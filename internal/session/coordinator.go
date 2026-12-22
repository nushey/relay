package session

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

type Access string

const (
	AccessRead  Access = "read"
	AccessWrite Access = "write"
)

const (
	batchLimit  = 8
	workerLimit = 4
)

type Request struct {
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Task    string `json:"task"`
	Context string `json:"context,omitempty"`
	Access  Access `json:"access,omitempty"`
}

type JobState string

const (
	StateQueued      JobState = "queued"
	StateRunning     JobState = "running"
	StateIntegrating JobState = "integrating"
	StateCompleted   JobState = "completed"
	StateFailed      JobState = "failed"
	StatePaused      JobState = "paused"
	StateInterrupted JobState = "interrupted"
	StateCancelled   JobState = "cancelled"
)

type Job struct {
	ID            string   `json:"id"`
	Harness       string   `json:"harness"`
	Model         string   `json:"model,omitempty"`
	Observed      string   `json:"observed_model,omitempty"`
	State         JobState `json:"state"`
	Result        string   `json:"result,omitempty"`
	Error         string   `json:"error,omitempty"`
	Task          string   `json:"task,omitempty"`
	Native        string   `json:"native_id,omitempty"`
	Denied        []string `json:"denied_actions,omitempty"`
	Access        Access   `json:"access,omitempty"`
	ConflictFiles []string `json:"conflict_files,omitempty"`
	WorktreePath  string   `json:"worktree_path,omitempty"`
	PatchPath     string   `json:"patch_path,omitempty"`
}

type Pause struct {
	Input             string   `json:"input"`
	Job               string   `json:"job,omitempty"`
	Batch             []string `json:"batch,omitempty"`
	DelegationAllowed bool     `json:"delegation_allowed,omitempty"`
}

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

type Snapshot struct {
	Paused     *Pause
	PausedJobs []Pause
	Principal  *Pause
	Handoff    string
	Batch      []string
}

type Coordinator struct {
	Paused             *Pause
	PausedJobs         []Pause
	Principal          *Pause
	Batch              []string
	Handoff            string
	Aliases            map[string][]string
	Hooks              BatchHooks
	WorktreesSupported bool
	models             map[string][]string
	mu                 sync.Mutex
	jobs               map[string]Job
	busy               bool
	accepting          bool
	queue              []string
	warnings           []string
	blocked            bool
}

var ErrPrincipal = errors.New("orchestrator paused on quota: use /retry to resend on the same thread or /model CLI/model to continue on a new thread")

func New(models map[string][]string) *Coordinator {
	return &Coordinator{models: models, jobs: make(map[string]Job)}
}

func (c *Coordinator) Reset() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.busy {
		return errors.New("session busy")
	}
	clear(c.jobs)
	c.Paused, c.PausedJobs = nil, nil
	c.Principal = nil
	c.Handoff = ""
	c.Batch, c.queue = nil, nil
	c.warnings, c.blocked = nil, false
	c.accepting = false
	return nil
}

func (c *Coordinator) Models() map[string][]string { return c.models }

func (c *Coordinator) IsPaused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Principal != nil || c.Paused != nil
}

func (c *Coordinator) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	clone := func(p *Pause) *Pause {
		if p == nil {
			return nil
		}
		copied := *p
		copied.Batch = slices.Clone(p.Batch)
		return &copied
	}
	return Snapshot{clone(c.Paused), slices.Clone(c.PausedJobs), clone(c.Principal), c.Handoff, slices.Clone(c.Batch)}
}

func (c *Coordinator) syncPaused() {
	c.Paused = nil
	if len(c.PausedJobs) > 0 {
		first := c.PausedJobs[0]
		c.Paused = &first
	}
}

func (c *Coordinator) Delegate(r Request) (Job, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.accepting {
		return Job{}, errors.New("end the current turn and wait for Relay before delegating again")
	}
	if len(c.queue) >= batchLimit {
		return Job{}, fmt.Errorf("batch is full: at most %d delegations per turn; end your turn", batchLimit)
	}
	if strings.TrimSpace(r.Task) == "" {
		return Job{}, errors.New("empty task")
	}
	switch r.Access {
	case "":
		r.Access = AccessWrite
	case AccessRead, AccessWrite:
	default:
		return Job{}, fmt.Errorf("invalid access %q: use %q or %q", r.Access, AccessRead, AccessWrite)
	}
	if !c.WorktreesSupported && len(c.queue) > 0 && (r.Access == AccessWrite || slices.ContainsFunc(c.queue, func(id string) bool { return c.jobs[id].Access == AccessWrite })) {
		return Job{}, errors.New("parallel writers need a Git repository and Git 2.38 or newer: queue one write delegation alone or only read delegations, then end your turn")
	}
	name, model, err := c.resolve(r)
	if err != nil {
		return Job{}, err
	}
	task := r.Task
	if r.Context != "" {
		task += "\n\nContext:\n" + r.Context
	}
	job := Job{ID: rand.Text(), Harness: name, Model: model, State: StateQueued, Task: task, Access: r.Access}
	c.jobs[job.ID] = job
	if len(c.queue) == 0 {
		c.Batch, c.warnings, c.blocked = nil, nil, false
	}
	c.queue = append(c.queue, job.ID)
	c.Batch = append(c.Batch, job.ID)
	return job, nil
}

func (c *Coordinator) Attach(id, native string) (Job, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	job, ok := c.jobs[id]
	if !ok {
		return Job{}, errors.New("unknown delegation in this session")
	}
	job.Native = native
	c.jobs[id] = job
	return job, nil
}

func (c *Coordinator) ClearWorktree(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if job, ok := c.jobs[id]; ok {
		job.WorktreePath = ""
		c.jobs[id] = job
	}
}

func (c *Coordinator) Deny(id, action string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if job, ok := c.jobs[id]; ok {
		job.Denied = append(slices.Clip(job.Denied), action)
		c.jobs[id] = job
	}
}

func (c *Coordinator) Lookup(id string) (Job, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	job, ok := c.jobs[id]
	if !ok {
		return Job{}, errors.New("unknown delegation in this session")
	}
	return job, nil
}

type Turn func(context.Context, string) (string, error)
type Worker func(context.Context, Job, string) (string, string, error)

func (c *Coordinator) Chat(ctx context.Context, input string, turn Turn, work Worker, show func(Job)) (string, error) {
	return c.run(ctx, func() (Pause, error) {
		if c.Principal != nil {
			return Pause{}, ErrPrincipal
		}
		if c.Paused != nil {
			return Pause{}, ErrQuota
		}
		c.accepting = true
		return Pause{Input: input}, nil
	}, "", turn, work, show)
}

func (c *Coordinator) Resume(ctx context.Context, turn Turn, work Worker, show func(Job)) (string, error) {
	return c.run(ctx, func() (Pause, error) {
		if c.Principal == nil {
			return Pause{}, errors.New("orchestrator is not paused")
		}
		pause := *c.Principal
		if len(pause.Batch) > 0 {
			c.accepting = pause.DelegationAllowed
		} else {
			job, ok := c.jobs[pause.Job]
			c.accepting = !ok || job.State == StateCompleted
		}
		return pause, nil
	}, "", turn, work, show)
}

func (c *Coordinator) Retry(ctx context.Context, target, handoff string, turn Turn, work Worker, show func(Job)) (string, error) {
	return c.RetryJob(ctx, "", target, handoff, turn, work, show)
}

func (c *Coordinator) RetryJob(ctx context.Context, id, target, handoff string, turn Turn, work Worker, show func(Job)) (string, error) {
	if target == "" {
		return "", ErrQuota
	}
	return c.run(ctx, func() (Pause, error) {
		if len(c.PausedJobs) == 0 {
			return Pause{}, errors.New("no paused delegation")
		}
		name, model, err := c.Target(target)
		if err != nil {
			return Pause{}, err
		}
		var ids []string
		var kept []Pause
		for _, pause := range c.PausedJobs {
			switch {
			case id != "" && pause.Job != id:
				kept = append(kept, pause)
			case c.jobs[pause.Job].State != StatePaused:
				return Pause{}, errors.New("no paused delegation")
			default:
				ids = append(ids, pause.Job)
			}
		}
		if len(ids) == 0 {
			return Pause{}, fmt.Errorf("no paused delegation %s", id)
		}
		for _, id := range ids {
			job := c.jobs[id]
			job.Harness, job.Model, job.Native, job.Observed, job.Denied = name, model, "", "", nil
			job.ConflictFiles, job.WorktreePath, job.PatchPath = nil, "", ""
			job.State = StateQueued
			c.jobs[id] = job
		}
		c.queue, c.PausedJobs = ids, kept
		c.syncPaused()
		return Pause{}, nil
	}, handoff, turn, work, show)
}

func (c *Coordinator) run(ctx context.Context, start func() (Pause, error), handoff string, turn Turn, work Worker, show func(Job)) (string, error) {
	c.mu.Lock()
	if c.busy {
		c.mu.Unlock()
		return "", errors.New("session busy")
	}
	c.accepting = false
	pause, err := start()
	if err != nil {
		c.mu.Unlock()
		return "", err
	}
	direct := len(c.queue) > 0
	c.busy = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.busy = false
		c.mu.Unlock()
	}()
	var hooks BatchHooks = workerHooks(work)
	limit := 1
	if c.Hooks != nil {
		hooks, limit = c.Hooks, workerLimit
	}
	var answer string
	if !direct {
		answer, err = c.ask(ctx, turn, pause)
	}
	for {
		c.mu.Lock()
		c.accepting = false
		ids := c.queue
		c.queue = nil
		c.mu.Unlock()
		if len(ids) == 0 {
			return answer, err
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			c.abort(ids, err, show)
			return answer, err
		}
		c.execute(ctx, hooks, limit, ids, handoff, show)
		handoff = ""
		c.mu.Lock()
		if ctx.Err() != nil {
			c.closeBatch()
			c.mu.Unlock()
			return "", ctx.Err()
		}
		if len(c.PausedJobs) > 0 {
			c.mu.Unlock()
			return "", ErrQuota
		}
		pause = c.report()
		c.accepting = pause.DelegationAllowed
		c.mu.Unlock()
		answer, err = c.ask(ctx, turn, pause)
	}
}

type workerHooks Worker

func (workerHooks) Prepare(context.Context, []Job) (BatchPlan, error) { return BatchPlan{}, nil }

func (w workerHooks) Run(ctx context.Context, _ BatchPlan, job Job, task string) (string, string, error) {
	return w(ctx, job, task)
}

func (workerHooks) Integrate(context.Context, BatchPlan, []Job) (BatchOutcome, error) {
	return BatchOutcome{}, nil
}

func (c *Coordinator) execute(ctx context.Context, hooks BatchHooks, limit int, ids []string, handoff string, show func(Job)) {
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
			if handoff != "" {
				task = handoff + "\n\n" + task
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
				c.PausedJobs = append(c.PausedJobs, Pause{Input: job.Task, Job: job.ID})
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

func (c *Coordinator) batch(ids []string) []Job {
	c.mu.Lock()
	defer c.mu.Unlock()
	jobs := make([]Job, 0, len(ids))
	for _, id := range ids {
		jobs = append(jobs, c.jobs[id])
	}
	return jobs
}

func (c *Coordinator) update(id string, change func(*Job)) Job {
	c.mu.Lock()
	defer c.mu.Unlock()
	job := c.jobs[id]
	change(&job)
	c.jobs[id] = job
	return job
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

func (c *Coordinator) closeBatch() {
	if len(c.PausedJobs) == 0 {
		c.Batch, c.warnings, c.blocked = nil, nil, false
	}
}

func (c *Coordinator) ask(ctx context.Context, turn Turn, pause Pause) (string, error) {
	c.mu.Lock()
	text := pause.Input
	if c.Handoff != "" {
		text = c.Handoff + "\n\n" + text
	}
	c.mu.Unlock()
	answer, err := turn(ctx, text)
	c.mu.Lock()
	defer c.mu.Unlock()
	if errors.Is(err, ErrPrincipal) {
		c.Principal = &pause
		return answer, err
	}
	c.Principal = nil
	if err == nil && ctx.Err() == nil {
		c.Handoff = ""
	}
	return answer, err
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

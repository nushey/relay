package session

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const contextSeparator = "\n\nContext:\n"

func (c *Coordinator) Delegate(r Request) (Job, error) {
	job, err := c.enqueue(r, c.runtimeState().Quota)
	if err == nil && c.OnQueued != nil {
		c.OnQueued(job)
	}
	return job, err
}

func (c *Coordinator) enqueue(r Request, quota map[string]Quota) (Job, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.accepting {
		return Job{}, errors.New("end the current turn and wait for Relay before delegating again")
	}
	if len(c.queue) >= BatchLimit {
		return Job{}, fmt.Errorf("batch is full: at most %d delegations per turn; end your turn", BatchLimit)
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
	name, model, effort, err := c.resolve(r)
	if errors.Is(err, errUnavailable) {
		return Job{}, c.rejection(err, quota)
	}
	if err != nil {
		return Job{}, err
	}
	if quota[name].Exhausted {
		return Job{}, c.rejection(exhausted(name, model, quota[name]), quota)
	}
	if err := c.ValidateEffort(name, model, effort); err != nil {
		return Job{}, err
	}
	task := r.Task
	if r.Context != "" {
		task += contextSeparator + r.Context
	}
	var id string
	if c.NewID != nil {
		id = c.NewID()
	} else {
		id = c.nextJobID()
	}
	job := Job{ID: id, Harness: name, Model: model, Effort: effort, State: StateQueued, Task: task, TaskLength: len(r.Task), Access: r.Access}
	if r.Harness == "" && r.Model == "" && r.Role != "" {
		job.Role = r.Role
	}
	c.jobs[job.ID] = job
	if len(c.queue) == 0 {
		c.Batch, c.warnings, c.blocked = nil, nil, false
	}
	c.queue = append(c.queue, job.ID)
	c.Batch = append(c.Batch, job.ID)
	c.noteDroppedEffort(r, job)
	return job, nil
}

func (c *Coordinator) nextJobID() string {
	last := 0
	for id := range c.jobs {
		if suffix, ok := strings.CutPrefix(id, "job-"); ok {
			if n, err := strconv.Atoi(suffix); err == nil {
				last = max(last, n)
			}
		}
	}
	return fmt.Sprintf("job-%d", last+1)
}

func (c *Coordinator) noteDroppedEffort(r Request, job Job) {
	saved := c.routes[r.Role].Effort
	if r.Harness != "" || r.Model != "" || r.Effort != "" || job.Effort != "" || saved == "" {
		return
	}
	notice := fmt.Sprintf("Warning: effort %q is not supported by %s/%s; delegation %s uses the default effort.", saved, job.Harness, job.Model, job.ID)
	if c.effortNotices == nil {
		c.effortNotices = map[string]string{}
	}
	c.effortNotices[job.ID] = notice
	c.warnings = append(c.warnings, notice)
}

func (c *Coordinator) TakeEffortNotice(id string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	notice, ok := c.effortNotices[id]
	delete(c.effortNotices, id)
	return notice, ok
}

func (c *Coordinator) Attach(id, native string) (Job, error) {
	job, ok := c.amend(id, func(job *Job) { job.Native = native })
	if !ok {
		return Job{}, errors.New("unknown delegation in this session")
	}
	return job, nil
}

func (c *Coordinator) SetWorktree(id, path string) {
	c.amend(id, func(job *Job) { job.WorktreePath = path })
}

func (c *Coordinator) Deny(id, action string) {
	c.amend(id, func(job *Job) { job.Denied = append(slices.Clip(job.Denied), action) })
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

func (c *Coordinator) amend(id string, change func(*Job)) (Job, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	job, ok := c.jobs[id]
	if !ok {
		return Job{}, false
	}
	change(&job)
	c.jobs[id] = job
	return job, true
}

package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

var ErrPrincipal = errors.New("orchestrator paused on quota: use /retry to resend on the same thread or /model CLI/model to continue on a new thread")

var ErrNoOrchestrator = errors.New("no orchestrator is active")

type Turn func(context.Context, string) (string, error)

type retryContext struct {
	history  History
	attempts map[string][]Attempt
}

func (c *Coordinator) Chat(ctx context.Context, input string, turn Turn, show func(Job)) (string, error) {
	return c.run(ctx, func() (Pause, error) {
		if c.Principal != nil {
			return Pause{}, ErrPrincipal
		}
		if len(c.PausedJobs) > 0 {
			return Pause{}, ErrQuota
		}
		c.accepting = true
		return Pause{Input: input}, nil
	}, nil, turn, show)
}

func (c *Coordinator) Resume(ctx context.Context, turn Turn, show func(Job)) (string, error) {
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
	}, nil, turn, show)
}

func (c *Coordinator) CancelPrincipal() (Pause, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.idle(); err != nil {
		return Pause{}, nil, err
	}
	if c.Principal == nil {
		return Pause{}, nil, errors.New("orchestrator is not paused")
	}
	principal, handoff := c.Principal, c.Handoff
	c.Principal = nil
	return principal.clone(), func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.Principal, c.Handoff = principal, handoff
	}, nil
}

func (c *Coordinator) SetPrincipalInput(input string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Principal != nil {
		c.Principal.Input = input
	}
}

func (c *Coordinator) RetryJob(ctx context.Context, id, target string, history History, turn Turn, show func(Job)) (string, error) {
	retry := &retryContext{history: history, attempts: map[string][]Attempt{}}
	return c.run(ctx, func() (Pause, error) {
		if len(c.PausedJobs) == 0 {
			return Pause{}, errors.New("no paused delegation")
		}
		var name, model string
		if target != "" {
			var err error
			if name, model, err = c.Target(target); err != nil {
				return Pause{}, err
			}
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
				if target == "" {
					job := c.jobs[pause.Job]
					if _, _, err := c.Target(job.Harness + "/" + job.Model); err != nil {
						return Pause{}, fmt.Errorf("delegation %s: %w", job.ID, err)
					}
				}
				ids = append(ids, pause.Job)
				retry.attempts[pause.Job] = pause.Attempts
			}
		}
		if len(ids) == 0 {
			return Pause{}, fmt.Errorf("no paused delegation %s", id)
		}
		for _, id := range ids {
			job := c.jobs[id]
			if target != "" {
				job.Harness, job.Model = name, model
			}
			job.Native, job.Observed, job.Denied = "", "", nil
			job.ConflictFiles = nil
			if c.ValidateEffort(job.Harness, job.Model, job.Effort) != nil {
				c.warnings = append(c.warnings, fmt.Sprintf("Warning: effort %q is not supported by %s/%s; delegation %s uses the default effort.", job.Effort, job.Harness, job.Model, job.ID))
				job.Effort = ""
			}
			job.State = StateQueued
			c.jobs[id] = job
		}
		c.queue, c.PausedJobs = ids, kept
		return Pause{}, nil
	}, retry, turn, show)
}

func (c *Coordinator) RefreshHandoff(h History) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Handoff == "" || c.Principal != nil {
		return
	}
	h = c.current(h)
	c.Handoff = Handoff(&h)
}

func (c *Coordinator) Current(h History) History {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current(h)
}

func (c *Coordinator) current(h History) History {
	h.Paused, h.PausedJobs, h.Principal = firstPause(c.PausedJobs), clonePauses(c.PausedJobs), clonePause(c.Principal)
	h.Jobs = slices.Clone(h.Jobs)
	for i, job := range h.Jobs {
		if current, ok := c.jobs[job.ID]; ok {
			h.Jobs[i] = current
		}
	}
	return h
}

func (c *Coordinator) run(ctx context.Context, start func() (Pause, error), retry *retryContext, turn Turn, show func(Job)) (string, error) {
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
	hooks := c.Hooks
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
		if retry != nil && c.OnQueued != nil {
			for _, job := range c.batch(ids) {
				c.OnQueued(job)
			}
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			c.abort(ids, err, show)
			return answer, err
		}
		c.execute(ctx, hooks, ids, retry, show)
		if retry != nil {
			*retry, retry = retryContext{}, nil
		}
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
		pause.Attempts = append(slices.Clip(pause.Attempts), interrupted(err))
		c.Principal = &pause
		return answer, err
	}
	if errors.Is(err, ErrNoOrchestrator) {
		c.Principal = &pause
		return answer, err
	}
	if err == nil || ctx.Err() != nil {
		c.Principal = nil
	}
	if err == nil && ctx.Err() == nil {
		c.Handoff = ""
	}
	return answer, err
}

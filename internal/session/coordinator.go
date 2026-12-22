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

type Request struct {
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Task    string `json:"task"`
	Context string `json:"context,omitempty"`
}

type JobState string

const (
	StateQueued      JobState = "queued"
	StateRunning     JobState = "running"
	StateCompleted   JobState = "completed"
	StateFailed      JobState = "failed"
	StatePaused      JobState = "paused"
	StateInterrupted JobState = "interrupted"
	StateCancelled   JobState = "cancelled"
)

type Job struct {
	ID       string   `json:"id"`
	Harness  string   `json:"harness"`
	Model    string   `json:"model,omitempty"`
	Observed string   `json:"observed_model,omitempty"`
	State    JobState `json:"state"`
	Result   string   `json:"result,omitempty"`
	Error    string   `json:"error,omitempty"`
	Task     string   `json:"task,omitempty"`
	Native   string   `json:"native_id,omitempty"`
	Denied   []string `json:"denied_actions,omitempty"`
}

type Pause struct {
	Input string `json:"input"`
	Job   string `json:"job,omitempty"`
}

type Coordinator struct {
	Paused    *Pause
	Principal *Pause
	Handoff   string
	Aliases   map[string][]string
	models    map[string][]string
	mu        sync.Mutex
	jobs      map[string]Job
	busy      bool
	accepting bool
	pending   *Request
	current   string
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
	c.Paused = nil
	c.Principal = nil
	c.Handoff = ""
	c.pending = nil
	c.current = ""
	c.accepting = false
	return nil
}

func (c *Coordinator) Models() map[string][]string { return c.models }

func (c *Coordinator) IsPaused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Principal != nil || c.Paused != nil
}

func (c *Coordinator) Delegate(r Request) (Job, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.accepting || c.pending != nil {
		return Job{}, errors.New("end the current turn and wait for Relay before delegating again")
	}
	if strings.TrimSpace(r.Task) == "" {
		return Job{}, errors.New("empty task")
	}
	name, model, err := c.resolve(r)
	if err != nil {
		return Job{}, err
	}
	r.Harness, r.Model = name, model
	task := r.Task
	if r.Context != "" {
		task += "\n\nContext:\n" + r.Context
	}
	job := Job{ID: rand.Text(), Harness: r.Harness, Model: r.Model, State: StateQueued, Task: task}
	c.jobs[job.ID] = job
	c.current = job.ID
	c.pending = &r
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
	return c.run(ctx, func() (string, string, error) {
		if c.Principal != nil {
			return "", "", ErrPrincipal
		}
		if c.Paused != nil {
			return "", "", ErrQuota
		}
		c.accepting = true
		return input, "", nil
	}, "", turn, work, show)
}

func (c *Coordinator) Resume(ctx context.Context, turn Turn, work Worker, show func(Job)) (string, error) {
	return c.run(ctx, func() (string, string, error) {
		if c.Principal == nil {
			return "", "", errors.New("orchestrator is not paused")
		}
		job, ok := c.jobs[c.Principal.Job]
		c.accepting = !ok || job.State == StateCompleted
		return c.Principal.Input, c.Principal.Job, nil
	}, "", turn, work, show)
}

func (c *Coordinator) Retry(ctx context.Context, target, handoff string, turn Turn, work Worker, show func(Job)) (string, error) {
	if target == "" {
		return "", ErrQuota
	}
	return c.run(ctx, func() (string, string, error) {
		if c.Paused == nil {
			return "", "", errors.New("no paused delegation")
		}
		name, model, err := c.Target(target)
		if err != nil {
			return "", "", err
		}
		job, ok := c.jobs[c.Paused.Job]
		if !ok || job.State != StatePaused {
			return "", "", errors.New("no paused delegation")
		}
		job.Harness, job.Model, job.Native, job.Observed, job.Denied = name, model, "", "", nil
		c.jobs[job.ID] = job
		c.current = job.ID
		c.pending = &Request{Harness: name, Model: model, Task: job.Task}
		c.Paused = nil
		return "", "", nil
	}, handoff, turn, work, show)
}

func (c *Coordinator) run(ctx context.Context, start func() (string, string, error), handoff string, turn Turn, work Worker, show func(Job)) (string, error) {
	c.mu.Lock()
	if c.busy {
		c.mu.Unlock()
		return "", errors.New("session busy")
	}
	c.accepting = false
	input, from, err := start()
	if err != nil {
		c.mu.Unlock()
		return "", err
	}
	direct := c.pending != nil
	c.busy = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.busy = false
		c.mu.Unlock()
	}()
	var answer string
	if !direct {
		answer, err = c.ask(ctx, turn, input, from)
	}
	for {
		c.mu.Lock()
		c.accepting = false
		request := c.pending
		if request == nil {
			c.mu.Unlock()
			return answer, err
		}
		job := c.jobs[c.current]
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			c.pending = nil
			job.State = StateCancelled
			if !errors.Is(err, context.Canceled) {
				job.Error = err.Error()
			}
			c.jobs[job.ID] = job
			c.mu.Unlock()
			show(job)
			return answer, err
		}
		job.State = StateRunning
		c.jobs[job.ID] = job
		c.mu.Unlock()
		show(job)

		task := job.Task
		if handoff != "" {
			task = handoff + "\n\n" + task
			handoff = ""
		}
		var result, observed string
		result, observed, err = work(ctx, job, task)
		c.mu.Lock()
		job = c.jobs[job.ID]
		job.Observed, job.Error, job.Result = observed, "", result
		switch {
		case ctx.Err() != nil:
			job.State = StateCancelled
		case errors.Is(err, ErrQuota):
			job.State = StatePaused
			job.Error = err.Error()
			c.Paused = &Pause{Input: job.Task, Job: job.ID}
		case err != nil:
			job.State = StateFailed
			job.Error = err.Error()
		default:
			job.State = StateCompleted
		}
		c.jobs[job.ID] = job
		c.pending = nil
		c.accepting = job.State == StateCompleted
		c.mu.Unlock()
		show(job)
		if job.State == StatePaused {
			return "", ErrQuota
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		answer, err = c.ask(ctx, turn, returned(job), job.ID)
	}
}

func (c *Coordinator) ask(ctx context.Context, turn Turn, input, job string) (string, error) {
	c.mu.Lock()
	text := input
	if c.Handoff != "" {
		text = c.Handoff + "\n\n" + input
	}
	c.mu.Unlock()
	answer, err := turn(ctx, text)
	c.mu.Lock()
	defer c.mu.Unlock()
	if errors.Is(err, ErrPrincipal) {
		c.Principal = &Pause{Input: input, Job: job}
		return answer, err
	}
	c.Principal = nil
	if err == nil && ctx.Err() == nil {
		c.Handoff = ""
	}
	return answer, err
}

func returned(job Job) string {
	if job.State == StateCompleted {
		return fmt.Sprintf("Relay delegation %s is completed. Read agent_result for this ID and evaluate the outcome. If the goal the user already authorized needs further work, you may queue one next delegation and end your turn. If it needs a decision or approval from the user, end your turn and ask. Otherwise report the outcome. Do not rerun this delegation.", job.ID)
	}
	return fmt.Sprintf("Relay delegation %s is %s. Read agent_result for this ID and report the outcome to the user. Delegation is disabled for this turn: end your turn and ask the user how to continue.", job.ID, job.State)
}

package session

import (
	"crypto/rand"
	"errors"
	"maps"
	"slices"
	"sync"
)

type Snapshot struct {
	Paused     *Pause
	PausedJobs []Pause
	Principal  *Pause
	Handoff    string
	Batch      []string
	Jobs       map[string]Job
}

type Coordinator struct {
	PausedJobs         []Pause
	Principal          *Pause
	Batch              []string
	Handoff            string
	Aliases            map[string][]string
	Hooks              BatchHooks
	Source             HistorySource
	Runtime            func() RuntimeState
	NewID              func() string
	OnQueued           func(Job)
	cursorKey          []byte
	WorktreesSupported bool
	models             map[string][]string
	modelSpecs         map[string]map[string]ModelSpec
	routes             map[RouteRole]Route
	effortNotices      map[string]string
	mu                 sync.Mutex
	jobs               map[string]Job
	busy               bool
	accepting          bool
	queue              []string
	warnings           []string
	blocked            bool
}

func New(models map[string][]string) *Coordinator {
	return &Coordinator{models: models, jobs: make(map[string]Job), cursorKey: []byte(rand.Text())}
}

func (c *Coordinator) Reset() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.idle(); err != nil {
		return err
	}
	clear(c.jobs)
	c.PausedJobs = nil
	c.Principal = nil
	c.Handoff = ""
	c.Batch, c.queue = nil, nil
	c.warnings, c.blocked, c.effortNotices = nil, false, nil
	c.accepting = false
	return nil
}

func (c *Coordinator) Idle() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.idle()
}

func (c *Coordinator) idle() error {
	if c.busy {
		return errors.New("session busy")
	}
	return nil
}

func (c *Coordinator) Models() map[string][]string { return c.models }

func (c *Coordinator) IsPaused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Principal != nil || len(c.PausedJobs) > 0
}

func (c *Coordinator) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Snapshot{firstPause(c.PausedJobs), clonePauses(c.PausedJobs), clonePause(c.Principal), c.Handoff, slices.Clone(c.Batch), maps.Clone(c.jobs)}
}

func (c *Coordinator) SetHandoff(handoff string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Handoff = handoff
}

func (c *Coordinator) Amend(job Job) {
	c.amend(job.ID, func(current *Job) { *current = job })
}

func (c *Coordinator) Restore(h *History) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Principal, c.Handoff = clonePause(h.Principal), h.Handoff
	c.PausedJobs, c.Batch = clonePauses(h.PausedJobs), slices.Clone(h.Batch)
	if len(c.PausedJobs) == 0 && h.Paused != nil {
		c.PausedJobs = []Pause{h.Paused.clone()}
	}
	if len(c.Batch) == 0 {
		for _, pause := range c.PausedJobs {
			c.Batch = append(c.Batch, pause.Job)
		}
	}
	for _, j := range h.Jobs {
		c.jobs[j.ID] = j
	}
}

func firstPause(list []Pause) *Pause {
	if len(list) == 0 {
		return nil
	}
	first := list[0].clone()
	return &first
}

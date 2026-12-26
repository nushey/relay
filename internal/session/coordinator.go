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
	Paused             *Pause
	PausedJobs         []Pause
	Principal          *Pause
	Batch              []string
	Handoff            string
	Aliases            map[string][]string
	Hooks              BatchHooks
	Source             HistorySource
	NewID              func() string
	cursorKey          []byte
	WorktreesSupported bool
	models             map[string][]string
	efforts            map[string]map[string]EffortSpec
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
	c.Paused, c.PausedJobs = nil, nil
	c.Principal = nil
	c.Handoff = ""
	c.Batch, c.queue = nil, nil
	c.warnings, c.blocked = nil, false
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
	return c.Principal != nil || c.Paused != nil
}

func (c *Coordinator) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Snapshot{clonePause(c.Paused), clonePauses(c.PausedJobs), clonePause(c.Principal), c.Handoff, slices.Clone(c.Batch), maps.Clone(c.jobs)}
}

func (c *Coordinator) Amend(job Job) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.jobs[job.ID]; ok {
		c.jobs[job.ID] = job
	}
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
	c.syncPaused()
	for _, j := range h.Jobs {
		c.jobs[j.ID] = j
	}
}

func (c *Coordinator) syncPaused() {
	c.Paused = nil
	if len(c.PausedJobs) > 0 {
		first := c.PausedJobs[0]
		c.Paused = &first
	}
}

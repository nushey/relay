package session

import (
	"errors"
	"slices"
)

type Access string

const (
	AccessRead  Access = "read"
	AccessWrite Access = "write"
)

const (
	BatchLimit  = 8
	workerLimit = 4
)

type Request struct {
	Role    RouteRole `json:"role,omitempty" jsonschema:"implementation, code-review, acceptance-review or research: use the route configured for that role; ignored when harness or model is set"`
	Harness string    `json:"harness,omitempty"`
	Model   string    `json:"model,omitempty"`
	Effort  string    `json:"effort,omitempty" jsonschema:"reasoning effort level supported by the target model; omit for the model default or the configured role effort"`
	Task    string    `json:"task"`
	Context string    `json:"context,omitempty"`
	Access  Access    `json:"access,omitempty" jsonschema:"read for work that changes no files, write (default) otherwise"`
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
	Role          RouteRole `json:"role,omitempty"`
	ID            string    `json:"id"`
	Harness       string    `json:"harness"`
	Model         string    `json:"model,omitempty"`
	Effort        string    `json:"effort,omitempty"`
	Observed      string    `json:"observed_model,omitempty"`
	State         JobState  `json:"state"`
	Result        string    `json:"result,omitempty"`
	Error         string    `json:"error,omitempty"`
	Task          string    `json:"task,omitempty"`
	TaskLength    int       `json:"task_length,omitempty"`
	Native        string    `json:"native_id,omitempty"`
	Denied        []string  `json:"denied_actions,omitempty"`
	Access        Access    `json:"access,omitempty"`
	ConflictFiles []string  `json:"conflict_files,omitempty"`
	WorktreePath  string    `json:"worktree_path,omitempty"`
	PatchPath     string    `json:"patch_path,omitempty"`
}

type Activity struct {
	Action string   `json:"action"`
	Done   bool     `json:"done,omitempty"`
	Paths  []string `json:"paths,omitempty"`
}

type Attempt struct {
	Harness  string     `json:"harness,omitempty"`
	Model    string     `json:"model,omitempty"`
	Activity []Activity `json:"activity,omitempty"`
	Isolated bool       `json:"isolated,omitempty"`
}

// AttemptError carries what an interrupted Turn or BatchHooks.Run call observed, so the coordinator stores it
// with the pause it records. For workers the coordinator fills in the target from the job.
type AttemptError struct {
	Attempt Attempt
	Err     error
}

func (e *AttemptError) Error() string { return e.Err.Error() }

func (e *AttemptError) Unwrap() error { return e.Err }

func interrupted(err error) Attempt {
	var carried *AttemptError
	if errors.As(err, &carried) {
		return carried.Attempt
	}
	return Attempt{}
}

type Pause struct {
	Input             string    `json:"input"`
	Job               string    `json:"job,omitempty"`
	Batch             []string  `json:"batch,omitempty"`
	DelegationAllowed bool      `json:"delegation_allowed,omitempty"`
	Attempts          []Attempt `json:"attempts,omitempty"`
}

func (p Pause) Undelivered() bool {
	return len(p.Batch) > 0 && len(p.Attempts) == 0
}

func (p Pause) clone() Pause {
	p.Batch = slices.Clone(p.Batch)
	p.Attempts = slices.Clone(p.Attempts)
	for i := range p.Attempts {
		p.Attempts[i].Activity = slices.Clone(p.Attempts[i].Activity)
		for j := range p.Attempts[i].Activity {
			p.Attempts[i].Activity[j].Paths = slices.Clone(p.Attempts[i].Activity[j].Paths)
		}
	}
	return p
}

func clonePause(p *Pause) *Pause {
	if p == nil {
		return nil
	}
	copied := p.clone()
	return &copied
}

func clonePauses(list []Pause) []Pause {
	list = slices.Clone(list)
	for i := range list {
		list[i] = list[i].clone()
	}
	return list
}

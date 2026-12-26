package session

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
	Effort  string `json:"effort,omitempty"`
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
	Effort        string   `json:"effort,omitempty"`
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

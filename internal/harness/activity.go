package harness

import (
	"os"
	"path/filepath"
	"strings"
)

type StepKind string

const (
	StepRun    StepKind = "run"
	StepRead   StepKind = "read"
	StepEdit   StepKind = "edit"
	StepSearch StepKind = "search"
	StepWeb    StepKind = "web"
	StepMCP    StepKind = "mcp"
	StepTool   StepKind = "tool"
)

// Step describes one thing an agent does. Files replace Detail when set.
type Step struct {
	Kind   StepKind
	Detail string
	Files  []string
}

func (s Step) String() string {
	texts := map[StepKind][2]string{
		StepRun:    {"Running ", "Running a command"},
		StepRead:   {"Reading ", "Reading"},
		StepEdit:   {"Editing ", "Editing"},
		StepSearch: {"Searching for ", "Searching"},
		StepWeb:    {"Searching the web: ", "Searching the web"},
		StepMCP:    {"Using ", "Using a tool"},
		StepTool:   {"", "Using a tool"},
	}[s.Kind]
	if s.Detail == "" {
		return texts[1]
	}
	return texts[0] + s.Detail
}

// Outcome closes a step. Detail replaces the one given at the start when set.
type Outcome struct {
	Detail  string
	Failure string
}

type ActivityEvent struct {
	ID      string
	Step    Step
	Failure string
	Done    bool
}

type Tracker struct {
	options Options
	id      string
	steps   map[string]Step
}

func NewTracker(options Options) Tracker { return Tracker{options: options} }

func (t *Tracker) clean(text string) string {
	return t.options.Redact(strings.Join(strings.Fields(text), " "))
}

func (t *Tracker) Start(id string, step Step) {
	if len(step.Files) > 0 {
		files := make([]string, len(step.Files))
		for i, file := range step.Files {
			files[i] = t.clean(t.relative(file))
		}
		step.Files, step.Detail = files, strings.Join(files, ", ")
	}
	step.Detail = t.clean(step.Detail)
	t.id = id
	t.options.host().Progress(step.String())
	if t.steps == nil {
		t.steps = make(map[string]Step)
	}
	t.steps[id] = step
	t.options.host().Activity(ActivityEvent{ID: id, Step: step})
}

func (t *Tracker) Finish(id string, outcome Outcome) {
	if t.id != "" && t.id == id {
		t.id = ""
		t.options.host().Progress("")
	}
	step, ok := t.steps[id]
	if !ok {
		return
	}
	delete(t.steps, id)
	if detail := t.clean(outcome.Detail); detail != "" {
		step.Detail = detail
	}
	t.options.host().Activity(ActivityEvent{ID: id, Step: step, Failure: t.clean(outcome.Failure), Done: true})
}

func (t *Tracker) relative(path string) string {
	root := t.options.WorkDir
	if root == "" {
		root, _ = os.Getwd()
	}
	if !filepath.IsAbs(path) || root == "" {
		return path
	}
	if short, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(short) {
		return filepath.ToSlash(short)
	}
	return path
}

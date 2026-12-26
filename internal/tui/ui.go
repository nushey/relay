package tui

import (
	"context"
)

type Kind int

const (
	Chat Kind = iota
	Permission
	Confirm
	Question
	Select
)

type SelectOption struct {
	Label  string
	Value  string
	Active bool
}

type Prompt struct {
	Kind    Kind
	Text    string
	Secret  bool
	Session bool
	Options []SelectOption
	Ctx     context.Context
	Title   string
	Action  string
	Detail  string
}

func (p Prompt) heading() string {
	if p.Title != "" && p.Action != "" {
		if p.Kind == Permission {
			return p.Title + " wants to " + p.Action
		}
		return p.Title + " · " + p.Action
	}
	return p.Title + p.Action
}

type Role int

const (
	RoleSystem Role = iota
	RoleUser
	RoleOrchestrator
	RoleSubagent
	RoleError
	RoleDiff
	RolePermission
	RoleQuestion
	RoleActivity
)

type Entry struct {
	Role   Role
	Title  string
	Action string
	Text   string
	Step   Step
	Fold   bool
}

type Step struct {
	ID      string
	Verb    string
	Detail  string
	Files   []string
	Failure string
	Done    bool
}

type Status struct {
	Target        string
	DefaultTarget string
	Repo          string
	Branch        string
	State         string
	Loading       string
	Mode          string
	PendingMode   string
	Context       string
	ContextHigh   bool
	Quota         string
	QuotaShort    string
	QuotaLow      bool
	Quotas        map[string]Quota
	Effort        string
}

type Quota struct {
	Left string
	Low  bool
}

type Skill struct {
	Name        string
	Description string
}

type JobView struct {
	ID            string
	Target        string
	State         string
	Observed      string
	Result        string
	Error         string
	Denied        []string
	Activity      []Step
	Access        string
	ConflictFiles []string
	WorktreePath  string
	PatchPath     string
	Effort        string
}

type Work struct {
	Agent   string
	Tool    string
	Cancel  func()
	Workers int
}

type DiffHunk struct {
	OldStart, OldCount, NewStart, NewCount int
}

type DiffFileEntry struct {
	Path, OldPath, Status string
	Added, Removed        int
	Binary                bool
	Note                  string
}

type DiffFileContent struct {
	Path, OldPath, Status string
	OldLines, NewLines    []string
	Hunks                 []DiffHunk
	Binary                bool
	Note                  string
}

type DiffViewer struct {
	Title string
	Files []DiffFileEntry
	Load  func(DiffFileEntry) (DiffFileContent, error)
}

type UI struct {
	Emit      func(Entry)
	Status    func(Status)
	Models    func([]string)
	Skills    func([]Skill)
	Work      func(Work)
	Activity  func(Step)
	Jobs      func([]JobView)
	BindCycle func(func())
	Reset     func()
	OpenDiff  func(context.Context, DiffViewer)
}

func (u UI) Entry(role Role, title, text string) {
	if u.Emit != nil {
		u.Emit(Entry{Role: role, Title: title, Text: text})
	}
}

// Note emits a system line that folds away with the steps around it.
func (u UI) Note(text string) {
	if u.Emit != nil {
		u.Emit(Entry{Role: RoleSystem, Text: text, Fold: true})
	}
}

func (u UI) SetStatus(s Status) {
	if u.Status != nil {
		u.Status(s)
	}
}

func (u UI) SetModels(models []string) {
	if u.Models != nil {
		u.Models(models)
	}
}

func (u UI) SetSkills(skills []Skill) {
	if u.Skills != nil {
		u.Skills(skills)
	}
}

func (u UI) SetWork(w Work) {
	if u.Work != nil {
		u.Work(w)
	}
}

func (u UI) SetActivity(s Step) {
	if u.Activity != nil {
		u.Activity(s)
	}
}

func (u UI) SetJobs(jobs []JobView) {
	if u.Jobs != nil {
		u.Jobs(jobs)
	}
}

func (u UI) SetCycleMode(fn func()) {
	if u.BindCycle != nil {
		u.BindCycle(fn)
	}
}

func (u UI) ShowDiff(ctx context.Context, v DiffViewer) bool {
	if u.OpenDiff == nil {
		return false
	}
	u.OpenDiff(ctx, v)
	return true
}

func (u UI) Clear() {
	if u.Reset != nil {
		u.Reset()
	}
}

type CommandHint struct {
	Name        string
	Description string
}

type Config struct {
	PickTrigger    string
	FormatPick     func(string) string
	DefaultTrigger string
	FormatDefault  func(string) string
	SkillTrigger   string
	FormatSkill    func(string) string
	Commands       []CommandHint
}

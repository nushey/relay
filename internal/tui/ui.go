package tui

import (
	"context"
)

type Kind int

const (
	Chat Kind = iota
	Permission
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
	Hold    bool
	Queued  func()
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
	RoleCommentary
)

type Entry struct {
	Role   Role
	ID     string
	Title  string
	Action string
	Text   string
	Done   bool
	Turn   int
}

type ContextStatus struct {
	Used   int
	Window int
	High   bool
}

type QuotaWindow struct {
	Label       string
	LeftPercent int
	Resets      string
	ResetsShort string
	Low         bool
}

type QuotaGroup struct {
	Name    string
	Windows []QuotaWindow
}

type ChangeItem struct {
	Path       string
	Status     string
	Added      int
	Removed    int
	Binary     bool
	Unmeasured bool
}

type ChangesStatus struct {
	Files   int
	Added   int
	Removed int
	Partial bool
	Entries []ChangeItem
}

type RouteStatus struct {
	DisplayName string
	Active      bool
	Role        string
	Target      string
	Effort      string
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
	Context       ContextStatus
	Quota         []QuotaGroup
	Changes       ChangesStatus
	Routes        []RouteStatus
	Effort        string
	WorkMode      string
}

type Skill struct {
	Name        string
	Description string
}

type JobActivity struct {
	ID    string
	Label string
	Done  bool
	Text  string
}

type JobView struct {
	ID            string
	Target        string
	State         string
	Observed      string
	Result        string
	ReplyPrefix   string
	Error         string
	Denied        []string
	Activity      []JobActivity
	Access        string
	ConflictFiles []string
	WorktreePath  string
	PatchPath     string
	Effort        string
}

type Work struct {
	Agent       string
	Tool        string
	Cancel      func()
	Workers     int
	CancelFirst bool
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
	Path, OldPath      string
	OldLines, NewLines []string
	Hunks              []DiffHunk
	Binary             bool
	Note               string
}

type DiffViewer struct {
	Title string
	Files []DiffFileEntry
	Load  func(DiffFileEntry) (DiffFileContent, error)
}

type UI struct {
	Emit               func(Entry)
	Status             func(Status)
	Models             func([]string)
	Skills             func([]Skill)
	Work               func(Work)
	Activity           func(id, label string, done bool)
	Jobs               func([]JobView)
	BindCycle          func(func())
	BindToggleWorkMode func(func() (publish func()))
	BindCommand        func(func(text string, replaced func()) (run func()))
	Reset              func()
	OpenDiff           func(context.Context, DiffViewer)
}

func (u UI) Entry(role Role, title, text string) {
	u.Add(Entry{Role: role, Title: title, Text: text})
}

func (u UI) Add(e Entry) {
	if u.Emit != nil {
		u.Emit(e)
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

func (u UI) SetActivity(id, label string, done bool) {
	if u.Activity != nil {
		u.Activity(id, label, done)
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

func (u UI) SetToggleWorkMode(fn func() (publish func())) {
	if u.BindToggleWorkMode != nil {
		u.BindToggleWorkMode(fn)
	}
}

func (u UI) SetCommand(fn func(text string, replaced func()) (run func())) {
	if u.BindCommand != nil {
		u.BindCommand(fn)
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

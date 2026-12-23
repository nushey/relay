package harness

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

type Provider interface {
	Name() string
	Open(ctx context.Context, options Options, model, resume string) (Agent, error)
	Discover(context.Context) (Models, error)
	Usage(context.Context) ProviderUsage
}

type Models struct {
	IDs     []string
	Aliases []string
	Skills  []Skill
}

type Agent interface {
	Turn(context.Context, string) (string, error)
	SetMode(context.Context, Mode) error
	Skills() []Skill
	Model() string
	ID() string
	Alive() bool
	Close()
}

type Host interface {
	Approve(Permission) bool
	Ask([]Question) (map[string][]string, bool)
	Notify(string)
	Progress(string)
	Activity(ActivityEvent)
}

type noHost struct{}

func (noHost) Approve(Permission) bool { return false }

func (noHost) Ask([]Question) (map[string][]string, bool) { return nil, false }

func (noHost) Notify(string) {}

func (noHost) Progress(string) {}

func (noHost) Activity(ActivityEvent) {}

type ErrorKind string

const (
	KindQuota           ErrorKind = "quota"
	KindSessionNotFound ErrorKind = "session_not_found"
	KindAuth            ErrorKind = "auth"
	KindModeRejected    ErrorKind = "mode_rejected"
	KindProtocol        ErrorKind = "protocol"
)

var (
	ErrQuota               = errors.New("quota exhausted")
	ErrSessionNotFound     = errors.New("native session not found")
	ErrAuth                = errors.New("authentication required")
	ErrModeRejected        = errors.New("mode rejected")
	ErrLiveModeUnsupported = errors.New("live mode switching unsupported")
)

type Error struct {
	Harness string
	Kind    ErrorKind
	Message string
	Cause   error
}

func (e *Error) Error() string { return e.Message }

func (e *Error) Unwrap() error { return e.Cause }

func (e *Error) Is(target error) bool {
	switch target {
	case ErrQuota:
		return e.Kind == KindQuota
	case ErrSessionNotFound:
		return e.Kind == KindSessionNotFound
	case ErrAuth:
		return e.Kind == KindAuth
	case ErrModeRejected:
		return e.Kind == KindModeRejected
	}
	return false
}

func NewError(harness string, kind ErrorKind, message string, cause error) error {
	return &Error{Harness: harness, Kind: kind, Message: message, Cause: cause}
}

func MCPServerName() string {
	return "relay_" + strings.ToLower(rand.Text())
}

func MCPEnv(o Options) map[string]string {
	return map[string]string{"RELAY_ENDPOINT": o.Endpoint, "RELAY_SECRET": o.Secret}
}

func AllowedCommandFields(fields map[string]json.RawMessage, allowed ...string) bool {
	for name := range fields {
		if !slices.Contains(allowed, name) {
			return false
		}
	}
	return true
}

type Question struct {
	ID, Header, Text        string
	Choices                 []Choice
	Multiple, Other, Secret bool
}

type Choice struct {
	Label, Description string
}

// Permission describes one request to the user. Grant identifies an exact command and Paths lists
// every file of an edit; a request without either can only be approved once.
type Permission struct {
	Action, Detail, Grant string
	Paths                 []string
}

func ToolPermission(name string, input json.RawMessage) Permission {
	var text bytes.Buffer
	if json.Indent(&text, input, "", "  ") != nil {
		text.Reset()
		text.Write(input)
	}
	return Permission{Action: "use the tool " + name, Detail: text.String()}
}

func CommandPermission(command string, scope ...string) Permission {
	return Permission{Action: "run a command", Detail: command, Grant: strings.Join(append(scope, command), "\x00")}
}

func EditPermission(paths []string) Permission {
	return Permission{Action: "edit files", Detail: strings.Join(paths, "\n"), Paths: paths}
}

func GrantDir(root, dir string) string {
	if root == "" || dir == "" {
		return dir
	}
	relative, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(relative) {
		return dir
	}
	return filepath.ToSlash(relative)
}

func (o Options) host() Host {
	if o.Host == nil {
		return noHost{}
	}
	return o.Host
}

func (o Options) Redact(text string) string {
	if o.Secret == "" {
		return text
	}
	return strings.ReplaceAll(text, o.Secret, "[redacted]")
}

func (o Options) Approve(p Permission) bool {
	p.Action, p.Detail = o.Redact(p.Action), o.Redact(p.Detail)
	return o.host().Approve(p)
}

func (o Options) Ask(questions []Question) (map[string][]string, bool) {
	return o.host().Ask(questions)
}

func (o Options) Notify(message string) { o.host().Notify(message) }

type Mode string

const (
	ModeAsk  Mode = "ask"
	ModeAuto Mode = "auto"
	ModeYolo Mode = "yolo"
)

func (m Mode) Valid() bool { return m == ModeAsk || m == ModeAuto || m == ModeYolo }

func (m Mode) Rejected(harness, cli, reported string) error {
	if m == ModeAsk {
		return NewError(harness, KindModeRejected, fmt.Sprintf("%s did not apply the ask mode (reported %q)", cli, reported), nil)
	}
	return NewError(harness, KindModeRejected, fmt.Sprintf("%s did not apply the %s mode (reported %q). Use /mode ask", cli, m, reported), nil)
}

type ActivityEvent struct {
	ID    string
	Label string
	Done  bool
}

type Skill struct {
	Name        string
	Description string
}

func CleanSkillText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

type Options struct {
	Mode                         Mode
	Executable, Endpoint, Secret string
	WorkDir, GrantRoot           string
	ReadOnly                     bool
	Host                         Host
}

type Tracker struct {
	options Options
	id      string
	labels  map[string]string
}

func NewTracker(options Options) Tracker { return Tracker{options: options} }

func (t *Tracker) Start(id, label string) {
	clean := t.options.Redact(strings.Join(strings.Fields(label), " "))
	t.id = id
	t.options.host().Progress(clean)
	if t.labels == nil {
		t.labels = make(map[string]string)
	}
	t.labels[id] = clean
	t.options.host().Activity(ActivityEvent{ID: id, Label: clean, Done: false})
}

func (t *Tracker) Finish(id string) {
	if t.id != "" && t.id == id {
		t.id = ""
		t.options.host().Progress("")
	}
	if label, ok := t.labels[id]; ok {
		delete(t.labels, id)
		t.options.host().Activity(ActivityEvent{ID: id, Label: label, Done: true})
	}
}

func Quota(err error) bool {
	return errors.Is(err, ErrQuota)
}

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
	"sync"
	"time"
)

type Agent interface {
	Turn(context.Context, string) (string, error)
	Model() string
	ID() string
	Alive() bool
	Close()
}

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

type ModeSetter interface {
	SetMode(context.Context, Mode) error
}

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

func harnessError(harness string, kind ErrorKind, message string, cause error) error {
	return &Error{Harness: harness, Kind: kind, Message: message, Cause: cause}
}

func relayServerName() string {
	return "relay_" + strings.ToLower(rand.Text())
}

func mcpEnvMap(o Options) map[string]string {
	return map[string]string{"RELAY_ENDPOINT": o.Endpoint, "RELAY_SECRET": o.Secret}
}

func mcpEnvList(o Options) []map[string]string {
	return []map[string]string{
		{"name": "RELAY_ENDPOINT", "value": o.Endpoint},
		{"name": "RELAY_SECRET", "value": o.Secret},
	}
}

func allowedCommandFields(fields map[string]json.RawMessage, allowed ...string) bool {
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

func toolPermission(name string, input json.RawMessage) Permission {
	var text bytes.Buffer
	if json.Indent(&text, input, "", "  ") != nil {
		text.Reset()
		text.Write(input)
	}
	return Permission{Action: "use the tool " + name, Detail: text.String()}
}

func commandPermission(command string, scope ...string) Permission {
	return Permission{Action: "run a command", Detail: command, Grant: strings.Join(append(scope, command), "\x00")}
}

func editPermission(paths []string) Permission {
	return Permission{Action: "edit files", Detail: strings.Join(paths, "\n"), Paths: paths}
}

func grantDir(root, dir string) string {
	if root == "" || dir == "" {
		return dir
	}
	relative, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(relative) {
		return dir
	}
	return filepath.ToSlash(relative)
}

func (o Options) approve(p Permission) bool {
	p.Action, p.Detail = redact(p.Action, o.Secret), redact(p.Detail, o.Secret)
	return o.Approve != nil && o.Approve(p)
}

type Mode string

const (
	ModeAsk  Mode = "ask"
	ModeAuto Mode = "auto"
	ModeYolo Mode = "yolo"
)

func (m Mode) Valid() bool { return m == ModeAsk || m == ModeAuto || m == ModeYolo }

func (m Mode) rejected(harness, cli, reported string) error {
	if m == ModeAsk {
		return harnessError(harness, KindModeRejected, fmt.Sprintf("%s did not apply the ask mode (reported %q)", cli, reported), nil)
	}
	return harnessError(harness, KindModeRejected, fmt.Sprintf("%s did not apply the %s mode (reported %q). Use /mode ask", cli, m, reported), nil)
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

func cleanSkillText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

type Discovery struct {
	Models      map[string][]string
	Aliases     map[string][]string
	Skills      map[string][]Skill
	Unavailable map[string]string
}

type Options struct {
	Mode                         Mode
	Executable, Endpoint, Secret string
	WorkDir, GrantRoot           string
	ReadOnly                     bool
	Approve                      func(Permission) bool
	Ask                          func([]Question) (map[string][]string, bool)
	Notify                       func(string)
	Progress                     func(string)
	Activity                     func(ActivityEvent)
}

type tracker struct {
	report   func(string)
	activity func(ActivityEvent)
	secret   string
	id       string
	labels   map[string]string
}

func (t *tracker) start(id, label string) {
	if t.report == nil && t.activity == nil {
		return
	}
	clean := redact(strings.Join(strings.Fields(label), " "), t.secret)
	if t.report != nil {
		t.id = id
		t.report(clean)
	}
	if t.activity != nil {
		if t.labels == nil {
			t.labels = make(map[string]string)
		}
		t.labels[id] = clean
		t.activity(ActivityEvent{ID: id, Label: clean, Done: false})
	}
}

func (t *tracker) finish(id string) {
	if t.report != nil && t.id != "" && t.id == id {
		t.id = ""
		t.report("")
	}
	if t.activity != nil {
		if label, ok := t.labels[id]; ok {
			delete(t.labels, id)
			t.activity(ActivityEvent{ID: id, Label: label, Done: true})
		}
	}
}

type discovery func(context.Context) (models, aliases []string, skills []Skill, err error)

type provider struct {
	name     string
	open     func(context.Context, Options, string, string) (Agent, error)
	discover discovery
	usage    func(context.Context) ProviderUsage
}

var providers = []provider{
	{
		name: "codex",
		open: func(ctx context.Context, o Options, model, resume string) (Agent, error) {
			return OpenCodex(ctx, o, model, resume)
		},
		discover: withoutAliases(codexDiscover),
		usage:    codexUsageProbe,
	},
	{
		name: "claude",
		open: func(ctx context.Context, o Options, model, resume string) (Agent, error) {
			return StartClaude(ctx, o, model, resume)
		},
		discover: claudeDiscover,
		usage:    claudeUsageProbe,
	},
	{
		name: "agy",
		open: func(ctx context.Context, o Options, model, resume string) (Agent, error) {
			return StartAgy(ctx, o, model, resume)
		},
		discover: withoutAliases(agyDiscover),
		usage:    agyUsageProbe,
	},
}

func DefaultOrder() []string {
	order := make([]string, len(providers))
	for i, p := range providers {
		order[i] = p.name
	}
	return order
}

func (o Options) Open(ctx context.Context, name, model, resume string) (Agent, error) {
	for _, p := range providers {
		if p.name == name {
			return p.open(ctx, o, model, resume)
		}
	}
	return nil, fmt.Errorf("unknown CLI: %s", name)
}

func DiscoverAll(ctx context.Context) Discovery {
	return discoverAll(ctx, providers)
}

func Discover(ctx context.Context) (models, aliases map[string][]string, unavailable map[string]string) {
	d := DiscoverAll(ctx)
	return d.Models, d.Aliases, d.Unavailable
}

func withoutAliases(probe func(context.Context) ([]string, []Skill, error)) discovery {
	return func(ctx context.Context) ([]string, []string, []Skill, error) {
		models, skills, err := probe(ctx)
		return models, nil, skills, err
	}
}

func discoverAll(ctx context.Context, list []provider) Discovery {
	d := Discovery{
		Models:      map[string][]string{},
		Aliases:     map[string][]string{},
		Skills:      map[string][]Skill{},
		Unavailable: map[string]string{},
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var mu sync.Mutex
	var probes sync.WaitGroup
	for _, p := range list {
		probes.Go(func() {
			ids, short, skills, err := p.discover(ctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				d.Unavailable[p.name] = err.Error()
			} else if len(ids) == 0 {
				d.Unavailable[p.name] = "no models available"
			} else {
				d.Models[p.name], d.Aliases[p.name] = ids, short
				if len(skills) > 0 {
					d.Skills[p.name] = skills
				}
			}
		})
	}
	probes.Wait()
	return d
}

func Quota(err error) bool {
	return errors.Is(err, ErrQuota)
}

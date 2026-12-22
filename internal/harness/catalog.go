package harness

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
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
	ErrQuota           = errors.New("quota exhausted")
	ErrSessionNotFound = errors.New("native session not found")
	ErrAuth            = errors.New("authentication required")
	ErrModeRejected    = errors.New("mode rejected")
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

type Options struct {
	Mode                         Mode
	Executable, Endpoint, Secret string
	Approve                      func(Permission) bool
	Ask                          func([]Question) (map[string][]string, bool)
	Notify                       func(string)
	Progress                     func(string)
}

type tracker struct {
	report func(string)
	secret string
	id     string
}

func (t *tracker) start(id, label string) {
	if t.report != nil {
		t.id = id
		t.report(redact(strings.Join(strings.Fields(label), " "), t.secret))
	}
}

func (t *tracker) finish(id string) {
	if t.id != "" && t.id == id {
		t.id = ""
		t.report("")
	}
}

type discovery func(context.Context) (models, aliases []string, err error)

type provider struct {
	name     string
	open     func(context.Context, Options, string, string) (Agent, error)
	discover discovery
}

var providers = []provider{
	{
		name:     "codex",
		open:     func(ctx context.Context, o Options, model, resume string) (Agent, error) { return OpenCodex(ctx, o, model, resume) },
		discover: withoutAliases(CodexModels),
	},
	{
		name:     "claude",
		open:     func(ctx context.Context, o Options, model, resume string) (Agent, error) { return StartClaude(ctx, o, model, resume) },
		discover: ClaudeModels,
	},
	{
		name:     "agy",
		open:     func(ctx context.Context, o Options, model, resume string) (Agent, error) { return StartAgy(ctx, o, model, resume) },
		discover: withoutAliases(AgyModels),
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

func Discover(ctx context.Context) (models, aliases map[string][]string, unavailable map[string]string) {
	return discover(ctx, providers)
}

func withoutAliases(probe func(context.Context) ([]string, error)) discovery {
	return func(ctx context.Context) ([]string, []string, error) {
		models, err := probe(ctx)
		return models, nil, err
	}
}

func discover(ctx context.Context, list []provider) (models, aliases map[string][]string, unavailable map[string]string) {
	models, aliases, unavailable = map[string][]string{}, map[string][]string{}, map[string]string{}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var mu sync.Mutex
	var probes sync.WaitGroup
	for _, p := range list {
		probes.Go(func() {
			ids, short, err := p.discover(ctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				unavailable[p.name] = err.Error()
			} else if len(ids) == 0 {
				unavailable[p.name] = "no models available"
			} else {
				models[p.name], aliases[p.name] = ids, short
			}
		})
	}
	probes.Wait()
	return models, aliases, unavailable
}

func Quota(err error) bool {
	return errors.Is(err, ErrQuota)
}

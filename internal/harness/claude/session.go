package claude

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nushey/relay/internal/harness"
)

type agent struct {
	lifetime context.Context
	cancel   context.CancelFunc
	command  launcher
	options  harness.Options
	server   string
	config   []byte
	model    string
	started  bool
	unsure   bool

	turnMu   sync.Mutex
	stateMu  sync.RWMutex
	id       string
	observed string
	usage    harness.ContextUsage
	mode     harness.Mode
	effort   string
	previous string
	active   *activeTurn
}

func open(ctx context.Context, command launcher, options harness.Options, model, resume string) (*agent, error) {
	if err := checkSubscription(ctx, command); err != nil {
		return nil, err
	}
	var server string
	var config []byte
	if options.Executable != "" {
		server = harness.MCPServerName()
		var err error
		config, err = json.Marshal(map[string]any{
			"mcpServers": map[string]any{server: map[string]any{
				"type": "stdio", "command": options.Executable, "args": []string{"mcp"},
				"env": harness.MCPEnv(options),
			}},
		})
		if err != nil {
			return nil, err
		}
	}
	id := resume
	if resume == "" {
		id = newSessionID()
	} else if err := checkResumable(ctx, command, resume, options); err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	return &agent{lifetime: lifetime, cancel: cancel, command: command, options: options, server: server, config: config, model: model, id: id, started: resume != "", mode: options.Mode, effort: options.Effort}, nil
}

func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func initialize(in *json.Encoder, out *json.Decoder, redact func(string) string, inspect func(frame) error) (json.RawMessage, error) {
	response, err := control(in, out, "relay-init", "initialize", inspect)
	if err != nil {
		return nil, err
	}
	if response.Subtype != "success" {
		return nil, initializeFailed(redact(cmp.Or(response.Error, response.Subtype)))
	}
	return response.Response, nil
}

func control(in *json.Encoder, out *json.Decoder, id, subtype string, inspect func(frame) error) (controlResponse, error) {
	if err := in.Encode(map[string]any{
		"type": "control_request", "request_id": id,
		"request": map[string]string{"subtype": subtype},
	}); err != nil {
		return controlResponse{}, err
	}
	for {
		var event frame
		if err := out.Decode(&event); err != nil {
			return controlResponse{}, err
		}
		if inspect != nil {
			if err := inspect(event); err != nil {
				return controlResponse{}, err
			}
		}
		switch event.Type {
		case "control_request":
			if err := answerRequest(in, event, harness.Options{}, ""); err != nil {
				return controlResponse{}, err
			}
		case "control_response":
			var response controlResponse
			if err := json.Unmarshal(event.Response, &response); err != nil {
				return controlResponse{}, err
			}
			if response.RequestID == id {
				return response, nil
			}
		}
	}
}

func initializeFailed(detail string) error {
	return harness.NewError("claude", harness.KindProtocol, "Claude Code initialize failed: "+detail, nil)
}

func checkResumable(ctx context.Context, command launcher, id string, options harness.Options) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return stream(ctx, command, options.WorkDir, []string{"--no-session-persistence", "--resume=" + id}, options.Redact, func(in *json.Encoder, out *json.Decoder) error {
		_, err := initialize(in, out, options.Redact, func(event frame) error {
			if event.SessionID != "" && event.SessionID != id {
				return harness.NewError("claude", harness.KindSessionNotFound, "Claude Code returned a different conversation ID", nil)
			}
			if event.Type != "result" {
				return nil
			}
			if event.missing() {
				return harness.NewError("claude", harness.KindSessionNotFound, "native session not found: "+id, nil)
			}
			detail := event.Result
			if len(event.Errors) != 0 {
				detail = event.Errors[0]
			}
			return initializeFailed(options.Redact(cmp.Or(detail, event.Subtype)))
		})
		return err
	}, nil)
}

func (f frame) missing() bool {
	return f.StartupFailure == "resume_target_not_found" ||
		(len(f.Errors) != 0 && strings.HasPrefix(f.Errors[0], "No conversation found with session ID"))
}

func (c *agent) Close() {
	c.cancel()
	c.turnMu.Lock()
	defer c.turnMu.Unlock()
}

func (c *agent) Alive() bool { return c.lifetime.Err() == nil }

func (c *agent) SetEffort(_ context.Context, effort string) error {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if effort != c.effort {
		c.previous, c.effort = c.effort, effort
	}
	return nil
}

func (c *agent) Effort() string {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.effort
}

func (c *agent) Model() string {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.observed
}

func (c *agent) Context() harness.ContextUsage {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.usage
}

func (c *agent) ID() string {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.id
}

func (c *agent) Skills() []harness.Skill { return nil }

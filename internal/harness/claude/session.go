package claude

import (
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
	mode     harness.Mode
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
	} else if err := checkResumable(ctx, command, resume, options.WorkDir); err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	return &agent{lifetime: lifetime, cancel: cancel, command: command, options: options, server: server, config: config, model: model, id: id, started: resume != "", mode: options.Mode}, nil
}

func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func checkResumable(ctx context.Context, command launcher, id, workDir string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return stream(ctx, command, workDir, []string{"--no-session-persistence", "--resume=" + id}, nil, func(in *json.Encoder, out *json.Decoder) error {
		if err := in.Encode(map[string]any{
			"type": "control_request", "request_id": "relay-init",
			"request": map[string]string{"subtype": "initialize"},
		}); err != nil {
			return err
		}
		for {
			var event frame
			if err := out.Decode(&event); err != nil {
				return err
			}
			if event.SessionID != "" && event.SessionID != id {
				return harness.NewError("claude", harness.KindSessionNotFound, "Claude Code returned a different conversation ID", nil)
			}
			switch event.Type {
			case "control_request":
				if err := answerRequest(in, event, harness.Options{}, ""); err != nil {
					return err
				}
			case "control_response":
				return nil
			case "result":
				if event.missing() {
					return harness.NewError("claude", harness.KindSessionNotFound, "native session not found: "+id, nil)
				}
				return nil
			}
		}
	})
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

func (c *agent) Model() string {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.observed
}

func (c *agent) ID() string {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.id
}

func (c *agent) Skills() []harness.Skill { return nil }

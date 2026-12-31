package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/process"
)

var policies = map[harness.Mode]struct{ approval, reviewer, sandbox, applied string }{
	harness.ModeAsk:  {"untrusted", "user", "danger-full-access", "dangerFullAccess"},
	harness.ModeAuto: {"on-request", "auto_review", "workspace-write", "workspaceWrite"},
	harness.ModeYolo: {"never", "user", "danger-full-access", "dangerFullAccess"},
}

type Provider struct{}

func (Provider) Name() string { return "codex" }

func (Provider) Open(ctx context.Context, options harness.Options, model, resume string) (harness.Agent, error) {
	return open(ctx, exec.CommandContext, options, model, resume)
}

func (Provider) Discover(ctx context.Context) (harness.Models, error) {
	return discover(ctx, exec.CommandContext)
}

func (Provider) Usage(ctx context.Context) harness.ProviderUsage {
	return usage(ctx, exec.CommandContext)
}

type agent struct {
	*process.Process[rpcMessage]
	options  harness.Options
	threadID string
	model    string
	server   string
	nextID   atomic.Int64
	stream   chan struct{}
	mu       sync.Mutex
	pending  map[string]chan rpcMessage
	span     *turnSpan
	early    []earlyEvent
	said     spoken
	progress harness.Tracker
	edits    map[string][]string
	grace    time.Duration
	usage    atomic.Value

	effortMu      sync.Mutex
	effort        string
	pendingEffort string
}

func open(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, options harness.Options, model, resume string) (*agent, error) {
	c, err := start(ctx, command, options)
	if err != nil {
		return nil, err
	}
	if err := c.openThread(ctx, model, resume); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func start(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, options harness.Options) (*agent, error) {
	p, err := process.Start[rpcMessage](ctx, process.Spec{
		Command: command, Name: "Codex", Executable: "codex", Args: []string{"app-server", "--stdio"}, WorkDir: options.WorkDir, Redact: options.Redact,
	})
	if err != nil {
		return nil, err
	}
	c := &agent{
		Process: p, options: options, progress: harness.NewTracker(options), grace: process.DefaultGrace,
		stream: make(chan struct{}, 1), pending: make(map[string]chan rpcMessage), span: newTurnSpan(),
	}
	if err := c.initialize(ctx); err != nil {
		c.Close()
		if strings.Contains(p.Stderr(), "failed to initialize sqlite state runtime") {
			return nil, errors.New("Codex App Server could not initialize SQLite. Check write access to the Codex state directory")
		}
		return nil, err
	}
	return c, nil
}

func (c *agent) initialize(ctx context.Context) error {
	if err := c.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]string{"name": "relay", "title": "Relay", "version": "0.1.0"},
	}, nil); err != nil {
		return err
	}
	if err := c.Send(map[string]any{"method": "initialized"}); err != nil {
		return err
	}
	var account struct {
		Account struct {
			Type string `json:"type"`
		} `json:"account"`
	}
	if err := c.call(ctx, "account/read", map[string]bool{"refreshToken": false}, &account); err != nil {
		return err
	}
	if account.Account.Type != "chatgpt" {
		return harness.NewError("codex", harness.KindAuth, "Codex requires an active ChatGPT sign-in", nil)
	}
	return nil
}

func (c *agent) openThread(ctx context.Context, model, resume string) error {
	method := "thread/start"
	params := make(map[string]any)
	if resume != "" {
		method = "thread/resume"
		params["threadId"] = resume
		c.threadID = resume
		params["excludeTurns"] = true
	}
	config := map[string]any{}
	if c.options.Executable != "" {
		c.server = harness.MCPServerName()
		config["mcp_servers."+c.server] = map[string]any{
			"command":  c.options.Executable,
			"args":     []string{"mcp"},
			"env":      harness.MCPEnv(c.options),
			"required": true,
		}
	}
	if c.options.Effort != "" {
		config["model_reasoning_effort"] = c.options.Effort
	}
	if len(config) > 0 {
		params["config"] = config
	}
	if model != "" {
		params["model"] = model
	}
	if c.options.WorkDir != "" {
		params["cwd"] = c.options.WorkDir
	}
	policy, managed := policies[c.options.Mode]
	if c.options.ReadOnly {
		if c.options.Mode != harness.ModeAsk {
			policy.approval = "never"
		} else {
			policy.approval = "untrusted"
		}
		policy.reviewer, policy.sandbox, policy.applied, managed = "user", "read-only", "readOnly", true
	}
	if managed {
		params["approvalPolicy"], params["approvalsReviewer"], params["sandbox"] = policy.approval, policy.reviewer, policy.sandbox
	}
	var thread struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model    string          `json:"model"`
		Approval json.RawMessage `json:"approvalPolicy"`
		Reviewer string          `json:"approvalsReviewer"`
		Sandbox  struct {
			Type string `json:"type"`
		} `json:"sandbox"`
		Effort string `json:"reasoningEffort"`
	}
	if err := c.call(ctx, method, params, &thread); err != nil {
		return err
	}
	if resume != "" && thread.Thread.ID != resume {
		return harness.NewError("codex", harness.KindSessionNotFound, "Codex did not return the requested thread ID", nil)
	}
	if thread.Thread.ID == "" {
		return harness.NewError("codex", harness.KindProtocol, "Codex did not return a thread ID", nil)
	}
	if model != "" && thread.Model != "" && thread.Model != model {
		return fmt.Errorf("Codex selected %q for requested model %q", thread.Model, model)
	}
	if managed && (string(thread.Approval) != strconv.Quote(policy.approval) || thread.Reviewer != policy.reviewer || thread.Sandbox.Type != policy.applied) {
		return c.options.Mode.Rejected("codex", "Codex", fmt.Sprintf("%s, %s, %s", thread.Approval, thread.Reviewer, thread.Sandbox.Type))
	}
	if c.options.Effort != "" && thread.Effort != c.options.Effort {
		return harness.NewError("codex", harness.KindEffortRejected, fmt.Sprintf("Codex did not apply effort %q, it reported %q", c.options.Effort, thread.Effort), nil)
	}
	c.threadID = thread.Thread.ID
	c.model = thread.Model
	c.effort = thread.Effort
	return nil
}

func (c *agent) ID() string {
	return c.threadID
}

func (c *agent) Context() harness.ContextUsage {
	usage, _ := c.usage.Load().(harness.ContextUsage)
	return usage
}

func (c *agent) SetEffort(_ context.Context, effort string) error {
	if effort == "" {
		return harness.ErrLiveEffortUnsupported
	}
	c.effortMu.Lock()
	defer c.effortMu.Unlock()
	c.pendingEffort = effort
	return nil
}

func (c *agent) Effort() string {
	c.effortMu.Lock()
	defer c.effortMu.Unlock()
	return cmp.Or(c.pendingEffort, c.effort)
}

func (c *agent) requestedEffort() string {
	c.effortMu.Lock()
	defer c.effortMu.Unlock()
	return c.pendingEffort
}

func (c *agent) settleEffort(sent string, applied bool) {
	c.effortMu.Lock()
	defer c.effortMu.Unlock()
	if applied {
		c.effort = sent
	}
	if c.pendingEffort == sent {
		c.pendingEffort = ""
	}
}

func (c *agent) Model() string {
	return c.model
}

func (c *agent) SetMode(context.Context, harness.Mode) error {
	return harness.ErrLiveModeUnsupported
}

func (c *agent) Skills() []harness.Skill { return nil }

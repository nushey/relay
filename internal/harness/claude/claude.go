package claude

import (
	"context"
	"encoding/json"
	"os/exec"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/process"
)

type launcher func(context.Context, string, ...string) *exec.Cmd

type Provider struct{}

func (Provider) Name() string { return "claude" }

func (Provider) Open(ctx context.Context, options harness.Options, model, resume string) (harness.Agent, error) {
	return open(ctx, exec.CommandContext, options, model, resume)
}

func (Provider) Discover(ctx context.Context) (harness.Models, error) {
	return discover(ctx, exec.CommandContext)
}

func (Provider) Usage(ctx context.Context) harness.ProviderUsage {
	return usage(ctx, exec.CommandContext)
}

type frame struct {
	Type            string                     `json:"type"`
	Subtype         string                     `json:"subtype"`
	PermissionMode  string                     `json:"permissionMode"`
	SessionID       string                     `json:"session_id"`
	RequestID       string                     `json:"request_id"`
	Request         json.RawMessage            `json:"request"`
	Response        json.RawMessage            `json:"response"`
	ParentToolUseID string                     `json:"parent_tool_use_id"`
	Error           string                     `json:"error"`
	IsError         bool                       `json:"is_error"`
	Result          string                     `json:"result"`
	Errors          []string                   `json:"errors"`
	StartupFailure  string                     `json:"startup_failure_reason"`
	ModelUsage      map[string]json.RawMessage `json:"modelUsage"`
	Message         frameMessage               `json:"message"`
	RateLimit       struct {
		Status string `json:"status"`
	} `json:"rate_limit_info"`
}

type frameMessage struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
}

func (m *frameMessage) UnmarshalJSON(data []byte) error {
	if data[0] == '"' {
		*m = frameMessage{}
		return nil
	}
	type object frameMessage
	return json.Unmarshal(data, (*object)(m))
}

type controlResponse struct {
	RequestID string          `json:"request_id"`
	Subtype   string          `json:"subtype"`
	Error     string          `json:"error"`
	Response  json.RawMessage `json:"response"`
}

func stream(ctx context.Context, command launcher, workDir string, args []string, redact func(string) string, exchange func(*json.Encoder, *json.Decoder) error, inspect func(string) error) error {
	return process.Stream(ctx, process.Spec{
		Command: command, Name: "Claude Code", Executable: "claude", WorkDir: workDir, Redact: redact,
		Args: append([]string{"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--permission-prompt-tool=stdio"}, args...),
	}, process.DefaultGrace, exchange, inspect)
}

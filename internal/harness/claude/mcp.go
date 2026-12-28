package claude

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nushey/relay/internal/harness"
)

var (
	mcpPollInterval = 250 * time.Millisecond
	mcpSettleLimit  = 5 * time.Second
	errMCPSettled   = errors.New("MCP settle limit reached")
)

type mcpStatus struct {
	Servers []struct {
		Name      string            `json:"name"`
		Status    string            `json:"status"`
		Transport string            `json:"transport"`
		Error     string            `json:"error"`
		Tools     []json.RawMessage `json:"tools"`
	} `json:"mcpServers"`
	ConnectorsPending bool `json:"connectorsPending"`
}

func (s mcpStatus) pending() bool {
	if s.ConnectorsPending {
		return true
	}
	for _, server := range s.Servers {
		if server.Status == "pending" {
			return true
		}
	}
	return false
}

func (c *agent) MCPServers(ctx context.Context) ([]harness.MCPServer, error) {
	if err := c.lifetime.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.lifetime, cancel)
	defer stop()

	streamCtx, expire := context.WithCancelCause(ctx)
	defer expire(nil)
	var settle *time.Timer
	defer func() {
		if settle != nil {
			settle.Stop()
		}
	}()

	var status mcpStatus
	err := stream(streamCtx, c.command, c.options.WorkDir, []string{"--no-session-persistence"}, c.options.Redact, func(in *json.Encoder, out *json.Decoder) error {
		if _, err := initialize(in, out, c.options.Redact, nil); err != nil {
			return err
		}
		for {
			response, err := control(in, out, "relay-mcp", "mcp_status", nil)
			if err != nil {
				return err
			}
			if response.Subtype != "success" {
				return errors.New(response.Subtype)
			}
			var latest mcpStatus
			if err := json.Unmarshal(response.Response, &latest); err != nil {
				return err
			}
			status = latest
			if !status.pending() {
				return nil
			}
			if settle == nil {
				settle = time.AfterFunc(mcpSettleLimit, func() { expire(errMCPSettled) })
			}
			select {
			case <-streamCtx.Done():
				return streamCtx.Err()
			case <-time.After(mcpPollInterval):
			}
		}
	}, nil)
	if err != nil && !errors.Is(context.Cause(streamCtx), errMCPSettled) {
		return nil, harness.MCPError("claude", "Claude Code MCP status failed", err)
	}
	servers := make([]harness.MCPServer, 0, len(status.Servers))
	for _, server := range status.Servers {
		detail := ""
		if server.Error != "" {
			detail = "connection error"
		}
		servers = append(servers, harness.MCPServer{
			Name: server.Name, Status: server.Status, Transport: server.Transport,
			Tools: len(server.Tools), ToolsKnown: server.Tools != nil,
			Error: detail,
		})
	}
	return harness.NormalizeMCPServers(servers), nil
}

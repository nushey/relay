package codex

import (
	"context"
	"errors"

	"github.com/nushey/relay/internal/harness"
)

func (c *agent) MCPServers(ctx context.Context) ([]harness.MCPServer, error) {
	params := map[string]any{"detail": "toolsAndAuthOnly", "threadId": c.threadID}
	cursors := make(map[string]bool)
	var servers []harness.MCPServer
	for {
		var page struct {
			Data []struct {
				Name          string              `json:"name"`
				RuntimeStatus string              `json:"runtimeStatus"`
				HTTPOrigin    string              `json:"httpOrigin"`
				Tools         map[string]struct{} `json:"tools"`
				ToolsError    string              `json:"toolsError"`
			} `json:"data"`
			NextCursor string `json:"nextCursor"`
		}
		if err := c.query(ctx, "mcpServerStatus/list", params, &page); err != nil {
			return nil, harness.MCPError("codex", "Codex MCP server list failed", err)
		}
		for _, entry := range page.Data {
			if c.server != "" && entry.Name == c.server {
				continue
			}
			server := harness.MCPServer{
				Name:       entry.Name,
				Status:     entry.RuntimeStatus,
				Tools:      len(entry.Tools),
				ToolsKnown: entry.Tools != nil && entry.ToolsError == "",
			}
			if entry.ToolsError != "" {
				server.Error = "tool discovery failed"
			}
			if entry.HTTPOrigin != "" {
				server.Transport = "http"
			}
			servers = append(servers, server)
		}
		if page.NextCursor == "" {
			return harness.NormalizeMCPServers(servers), nil
		}
		if cursors[page.NextCursor] {
			return nil, errors.New("Codex repeated an MCP server list cursor")
		}
		cursors[page.NextCursor] = true
		params["cursor"] = page.NextCursor
	}
}

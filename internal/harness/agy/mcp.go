package agy

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nushey/relay/internal/harness"
)

func (a *agent) MCPServers(ctx context.Context) ([]harness.MCPServer, error) {
	cmd := a.command(ctx, "agy", "mcp", "list")
	cmd.Dir = a.options.WorkDir
	cmd.WaitDelay = 5 * time.Second
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, harness.MCPError("agy", "Antigravity MCP list failed", err)
	}
	return parseMCPServers(string(data))
}

func parseMCPServers(output string) ([]harness.MCPServer, error) {
	output = strings.TrimSpace(output)
	if output == "No MCP servers configured." {
		return nil, nil
	}
	lines := strings.Split(output, "\n")
	if !slices.Equal(strings.Fields(lines[0]), []string{"NAME", "TYPE", "STATUS", "COMMAND/URL"}) {
		return nil, errors.New("Antigravity MCP list returned unexpected output")
	}
	var servers []harness.MCPServer
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) < 3 || (fields[2] != "enabled" && fields[2] != "disabled") {
			return nil, errors.New("Antigravity MCP list returned a malformed row")
		}
		servers = append(servers, harness.MCPServer{Name: fields[0], Transport: fields[1], Status: fields[2]})
	}
	return harness.NormalizeMCPServers(servers), nil
}

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/tui"
)

var mcpTimeout = 30 * time.Second

func (a *app) mcpCommand(ctx context.Context, in invocation) error {
	if in.args != "" {
		return errors.New("unknown command /mcp " + in.args + ". /mcp takes no arguments")
	}
	_, agent := a.conversation.active()
	if agent == nil {
		a.system("No active model thread. Use /model CLI/model.")
		return nil
	}
	target := a.conversation.target()
	queryCtx, done := a.progress(ctx, in.live, tui.Work{Agent: "MCP", Tool: "Checking MCP servers…", CancelFirst: true})
	defer done()
	if in.live {
		var stop context.CancelFunc
		queryCtx, stop = context.WithTimeout(queryCtx, mcpTimeout)
		defer stop()
	}
	servers, err := agent.MCPServers(queryCtx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && errors.Is(queryCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("MCP check timed out after %s", mcpTimeout)
	}
	if queryCtx.Err() != nil {
		a.system("MCP check cancelled.")
		return nil
	}
	if err != nil {
		return err
	}
	a.system(formatMCPServers(target, servers))
	return nil
}

func formatMCPServers(target string, servers []harness.MCPServer) string {
	lines := []string{"MCP · " + target}
	if len(servers) == 0 {
		lines = append(lines, "  no MCP servers reported")
	}
	for _, s := range servers {
		fields := []string{s.Name}
		if s.Status != "" {
			fields = append(fields, s.Status)
		}
		if s.Transport != "" {
			fields = append(fields, s.Transport)
		}
		if s.ToolsKnown {
			unit := "tools"
			if s.Tools == 1 {
				unit = "tool"
			}
			fields = append(fields, fmt.Sprintf("%d %s", s.Tools, unit))
		}
		lines = append(lines, "  "+strings.Join(fields, " · "))
		if s.Error != "" {
			lines = append(lines, "    error: "+s.Error)
		}
	}
	return strings.Join(lines, "\n")
}

package codex

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
)

var mcpExpected = []harness.MCPServer{
	{Name: "broken", Status: "failed", Error: "tool discovery failed"},
	{Name: "cached", Status: "starting", Tools: 1, Error: "tool discovery failed"},
	{Name: "idle", ToolsKnown: true},
	{Name: "login", ToolsKnown: true},
	{Name: "omitted", Status: "connected"},
	{Name: "web", Status: "connected", Transport: "http", Tools: 2, ToolsKnown: true},
}

func TestMCPServers(t *testing.T) {
	agent, err := openTest(t, "mcp", harness.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if !strings.HasPrefix(agent.server, "relay_") {
		t.Fatalf("bridge server = %q", agent.server)
	}
	servers, err := agent.MCPServers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(servers, mcpExpected) {
		t.Fatalf("MCP servers = %+v, want %+v", servers, mcpExpected)
	}
}

func TestMCPServersErrors(t *testing.T) {
	for mode, want := range map[string]string{
		"mcp-cycle":      "Codex repeated an MCP server list cursor",
		"mcp-fail":       "Codex MCP server list failed",
		"mcp-leaky-fail": "Codex MCP server list failed",
	} {
		t.Run(mode, func(t *testing.T) {
			agent, err := openTest(t, mode, harness.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close()
			if servers, err := agent.MCPServers(t.Context()); err == nil || err.Error() != want || servers != nil {
				t.Fatalf("MCP servers = %+v, %v", servers, err)
			}
		})
	}
}

func TestMCPServersSuppressesDiagnostics(t *testing.T) {
	agent, err := openTest(t, "mcp-leaky", harness.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	servers, err := agent.MCPServers(t.Context())
	if err != nil || len(servers) != 1 || servers[0].Error != "tool discovery failed" {
		t.Fatalf("MCP servers = %+v, %v", servers, err)
	}
}

func TestMCPServersCancelKeepsAgent(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	agent, err := openTest(t, "mcp-cancel", harness.Options{Host: harnesstest.Host{OnProgress: func(string) { cancel() }}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if _, err := agent.MCPServers(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query error = %v", err)
	}
	if !agent.Alive() {
		t.Fatal("cancelling the query stopped the app-server")
	}
	servers, err := agent.MCPServers(t.Context())
	if want := []harness.MCPServer{{Name: "current", Status: "connected"}}; err != nil || !slices.Equal(servers, want) {
		t.Fatalf("query after cancel = %+v, %v", servers, err)
	}
}

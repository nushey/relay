package claude

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/testkit"
)

func fastMCPPolling(t *testing.T, interval, limit time.Duration) {
	oldInterval, oldLimit := mcpPollInterval, mcpSettleLimit
	mcpPollInterval, mcpSettleLimit = interval, limit
	t.Cleanup(func() { mcpPollInterval, mcpSettleLimit = oldInterval, oldLimit })
}

func openMCP(t *testing.T, command launcher, options harness.Options) *agent {
	t.Helper()
	options.Secret = "test-secret"
	c, err := open(t.Context(), command, options, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestMCPServersSettled(t *testing.T) {
	workDir := t.TempDir()
	fake := fakeClaude(t, "mcp-settled")
	var last *exec.Cmd
	c := openMCP(t, func(ctx context.Context, name string, args ...string) *exec.Cmd {
		last = fake(ctx, name, args...)
		return last
	}, harness.Options{WorkDir: workDir, Executable: "relay"})

	servers, err := c.MCPServers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []harness.MCPServer{
		{Name: "docs", Status: "connected", Transport: "stdio", Tools: 2, ToolsKnown: true},
		{Name: "empty", Status: "connected", ToolsKnown: true},
		{Name: "web", Status: "failed", Transport: "http", Error: "connection error"},
	}
	if !slices.Equal(servers, want) {
		t.Fatalf("servers = %+v, want %+v", servers, want)
	}
	if last.Dir != workDir {
		t.Fatalf("work dir = %q, want %q", last.Dir, workDir)
	}
}

func TestMCPServersPollsUntilSettled(t *testing.T) {
	for _, scenario := range []string{"mcp-server-pending", "mcp-connectors-pending"} {
		t.Run(scenario, func(t *testing.T) {
			fastMCPPolling(t, time.Millisecond, time.Minute)
			c := openMCP(t, fakeClaude(t, scenario), harness.Options{})
			servers, err := c.MCPServers(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want := []harness.MCPServer{{Name: "docs", Status: "connected", Tools: 3, ToolsKnown: true}}
			if !slices.Equal(servers, want) {
				t.Fatalf("servers = %+v, want %+v", servers, want)
			}
		})
	}
}

func TestMCPServersSettleCapReturnsLatestSnapshot(t *testing.T) {
	fastMCPPolling(t, time.Millisecond, 200*time.Millisecond)
	c := openMCP(t, fakeClaude(t, "mcp-stuck"), harness.Options{})
	servers, err := c.MCPServers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].Status != "pending" || servers[0].Tools < 2 {
		t.Fatalf("servers = %+v", servers)
	}
}

func TestMCPServersSettleCapInterruptsBlockedPoll(t *testing.T) {
	fastMCPPolling(t, time.Millisecond, 50*time.Millisecond)
	c := openMCP(t, fakeClaude(t, "mcp-waiting"), harness.Options{})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	servers, err := c.MCPServers(ctx)
	want := []harness.MCPServer{{Name: "docs", Status: "pending"}}
	if err != nil || ctx.Err() != nil || !slices.Equal(servers, want) {
		t.Fatalf("MCPServers() = %+v, %v", servers, err)
	}
}

func TestMCPServersSuppressesDiagnostics(t *testing.T) {
	c := openMCP(t, fakeClaude(t, "mcp-leaky"), harness.Options{})
	servers, err := c.MCPServers(t.Context())
	if err != nil || len(servers) != 1 || servers[0].Error != "connection error" {
		t.Fatalf("MCPServers() = %+v, %v", servers, err)
	}
}

func TestMCPServersErrors(t *testing.T) {
	for _, scenario := range []string{
		"mcp-error", "mcp-malformed", "mcp-exit", "init-error",
		"mcp-leaky-error", "mcp-leaky-exit", "mcp-leaky-init",
	} {
		t.Run(scenario, func(t *testing.T) {
			c := openMCP(t, fakeClaude(t, scenario), harness.Options{})
			servers, err := c.MCPServers(t.Context())
			if servers != nil || err == nil || err.Error() != "Claude Code MCP status failed" {
				t.Fatalf("MCPServers() = %+v, %v", servers, err)
			}
		})
	}
}

func TestMCPServersCancel(t *testing.T) {
	for _, scenario := range []string{"mcp-silent", "mcp-waiting"} {
		t.Run(scenario, func(t *testing.T) {
			fastMCPPolling(t, time.Hour, time.Hour)
			c := openMCP(t, fakeClaude(t, scenario), harness.Options{})
			testkit.CancelWithChild(t, func(ctx context.Context) error {
				_, err := c.MCPServers(ctx)
				return err
			})
			if !c.Alive() {
				t.Fatal("cancelling the query closed the agent")
			}
		})
	}
}

func TestMCPServersAfterClose(t *testing.T) {
	c := openMCP(t, fakeClaude(t, "mcp-settled"), harness.Options{})
	c.Close()
	if _, err := c.MCPServers(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatalf("MCPServers() after Close = %v", err)
	}
}

func TestMCPServersCloseStopsQuery(t *testing.T) {
	fastMCPPolling(t, time.Hour, time.Hour)
	listener := testkit.ListenForChild(t)
	c := openMCP(t, fakeClaude(t, "mcp-waiting"), harness.Options{})
	result := make(chan error, 1)
	go func() {
		_, err := c.MCPServers(t.Context())
		result <- err
	}()
	conn := listener.Accept(t)
	c.Close()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("MCPServers() = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("query did not stop")
	}
	testkit.ExpectChildKilled(t, conn, 5*time.Second)
}

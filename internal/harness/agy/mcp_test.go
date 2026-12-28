package agy

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
)

func TestAgyMCPServers(t *testing.T) {
	list := func(ctx context.Context, t *testing.T, scenario string) ([]harness.MCPServer, error) {
		t.Helper()
		a := &agent{options: harness.Options{Secret: "sensitive"}, command: mcpCLI(scenario)}
		return a.MCPServers(ctx)
	}

	t.Run("runs mcp list in the work directory", func(t *testing.T) {
		var cmd *exec.Cmd
		a := &agent{options: harness.Options{WorkDir: t.TempDir()}, command: func(ctx context.Context, name string, args ...string) *exec.Cmd {
			if name != "agy" || !reflect.DeepEqual(args, []string{"mcp", "list"}) {
				t.Fatalf("unexpected command %s %v", name, args)
			}
			cmd = mcpCLI("mcp-empty")(ctx, name, args...)
			return cmd
		}}
		servers, err := a.MCPServers(t.Context())
		if err != nil || servers != nil {
			t.Fatalf("servers = %+v, %v", servers, err)
		}
		if cmd.Dir != a.options.WorkDir || cmd.WaitDelay != 5*time.Second {
			t.Fatalf("dir = %q, wait delay = %v", cmd.Dir, cmd.WaitDelay)
		}
	})

	t.Run("parses servers without command or URL", func(t *testing.T) {
		got, err := list(t.Context(), t, "mcp-ok")
		want := []harness.MCPServer{
			{Name: "context-manager", Status: "enabled", Transport: "stdio"},
			{Name: "web", Status: "disabled", Transport: "http"},
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("servers = %+v, %v", got, err)
		}
	})

	t.Run("rejects unexpected output without echoing it", func(t *testing.T) {
		for _, scenario := range []string{"mcp-silent", "mcp-header", "mcp-row", "mcp-status"} {
			got, err := list(t.Context(), t, scenario)
			if got != nil || err == nil || !strings.Contains(err.Error(), "Antigravity MCP list returned") || strings.Contains(err.Error(), "sensitive") {
				t.Fatalf("%s = %+v, %v", scenario, got, err)
			}
		}
	})

	t.Run("suppresses command failure diagnostics", func(t *testing.T) {
		for _, scenario := range []string{"mcp-fail", "mcp-leaky-fail"} {
			_, err := list(t.Context(), t, scenario)
			if err == nil || err.Error() != "Antigravity MCP list failed" {
				t.Fatalf("%s error = %v", scenario, err)
			}
		}
	})

	t.Run("returns the context error on cancellation", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if _, err := list(ctx, t, "mcp-hang"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v", err)
		}
		ctx, cancel = context.WithCancel(t.Context())
		cancel()
		if _, err := list(ctx, t, "mcp-ok"); !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v", err)
		}
	})
}

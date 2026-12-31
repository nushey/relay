package claude

import (
	"context"
	"net"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/testkit"
)

func TestAgentConformance(t *testing.T) {
	harnesstest.Conformance{
		Name: "claude", Prompt: "delegate", Secret: "test-secret",
		RedactsProgress: true,
		Context:         harness.ContextUsage{Used: 1200, Window: 200000},
		Effort:          "low", NextEffort: "high",
		OpenEffort: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return open(t.Context(), fakeClaude(t, "effort"), options, "", "")
		},
		RejectEffort: func(t *testing.T) (harness.Agent, error) {
			return open(t.Context(), fakeClaude(t, "unknown-effort"), harness.Options{Effort: "bogus"}, "", "")
		},
		Open: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			options.ReportContext = true
			return open(t.Context(), fakeClaude(t, "deny"), options, "detected-provider-model", "")
		},
		Flood: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return open(t.Context(), fakeClaude(t, "flood"), options, "detected-provider-model", "")
		},
		Quota: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return open(t.Context(), fakeClaude(t, "quota"), options, "detected-provider-model", "")
		},
		FailWithSecret: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return open(t.Context(), fakeClaude(t, "failed-secret-result"), options, "", "")
		},
		MissingSession: func(t *testing.T) (harness.Agent, error) {
			agent, err := open(t.Context(), fakeClaude(t, "orchestrator"), harness.Options{}, "", "missing-id")
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		RejectMode: func(t *testing.T) (harness.Agent, error) {
			t.Setenv("RELAY_TEST_MODE", "bypassPermissions")
			agent, err := open(t.Context(), fakeClaude(t, "orchestrator"), harness.Options{Mode: harness.ModeAsk}, "", "")
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		Cancel: func(t *testing.T, options harness.Options) (harness.Agent, func(*testing.T, string), error) {
			listener := testkit.ListenForChild(t)
			var accept sync.Once
			var conn net.Conn
			var acceptErr error
			host := options.Host.(harnesstest.Host)
			forward := host.OnProgress
			host.OnProgress = func(tool string) {
				accept.Do(func() { conn, acceptErr = listener.TryAccept() })
				forward(tool)
			}
			options.Host = host
			agent, err := open(t.Context(), fakeClaude(t, "hang"), options, "", "")
			return agent, func(t *testing.T, _ string) {
				if acceptErr != nil || conn == nil {
					t.Fatalf("child command did not connect: %v", acceptErr)
				}
				t.Cleanup(func() { _ = conn.Close() })
				testkit.ExpectChildKilled(t, conn, 5*time.Second)
			}, err
		},
		MCPServers: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return open(t.Context(), fakeClaude(t, "mcp-settled"), options, "", "")
		},
		MCPExpected: []harness.MCPServer{
			{Name: "docs", Status: "connected", Transport: "stdio", Tools: 2, ToolsKnown: true},
			{Name: "empty", Status: "connected", ToolsKnown: true},
			{Name: "web", Status: "failed", Transport: "http", Error: "connection error"},
		},
		FailMCPServers: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return open(t.Context(), fakeClaude(t, "mcp-error"), options, "", "")
		},
		MCPDuringTurn: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			turn, list := fakeClaude(t, "mcp-turn"), fakeClaude(t, "mcp-settled")
			return open(t.Context(), func(ctx context.Context, name string, args ...string) *exec.Cmd {
				if slices.Contains(args, "--no-session-persistence") {
					return list(ctx, name, args...)
				}
				return turn(ctx, name, args...)
			}, options, "", "")
		},
	}.Run(t)
}

package codex

import (
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
)

func TestAgentConformance(t *testing.T) {
	harnesstest.Conformance{
		Name: "codex", Prompt: "delegate", Secret: "bridge-secret",
		RedactsApproval: true,
		Context:         harness.ContextUsage{Used: 1200, Window: 272000},
		Effort:          "high",
		NextEffort:      "ultra",
		OpenEffort: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return openTest(t, "effort", options)
		},
		RejectEffort: func(t *testing.T) (harness.Agent, error) {
			agent, err := openTest(t, "effort-mismatch", harness.Options{Effort: "high"})
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		Open: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return openTest(t, "chatgpt", options)
		},
		Flood: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return openTest(t, "flood", options)
		},
		Quota: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return openTest(t, "quota", options)
		},
		FailWithSecret: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return openTest(t, "exit", options)
		},
		MissingSession: func(t *testing.T) (harness.Agent, error) {
			agent, err := openTest(t, "missing", harness.Options{})
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		RejectMode: func(t *testing.T) (harness.Agent, error) {
			command, program := testCommand(t, "permissive")
			agent, err := open(t.Context(), command, harness.Options{Mode: harness.ModeAsk, Executable: program, Endpoint: "bridge-endpoint", Secret: "bridge-secret"}, "requested-model", "")
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		Cancel: func(t *testing.T, options harness.Options) (harness.Agent, func(*testing.T, string), error) {
			agent, err := openTest(t, "cancel", options)
			return agent, func(t *testing.T, reply string) {
				if reply != "partial" {
					t.Fatalf("interrupt did not reach the CLI: reply = %q", reply)
				}
			}, err
		},
		MCPServers: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return openTest(t, "mcp", options)
		},
		FailMCPServers: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return openTest(t, "mcp-fail", options)
		},
		MCPDuringTurn: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return openTest(t, "mcp-turn", options)
		},
		MCPExpected: mcpExpected,
	}.Run(t)
}

package agy

import (
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
)

func TestAgentConformance(t *testing.T) {
	command := func(mode string) func(context.Context, string, ...string) *exec.Cmd {
		return func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
			return cmd
		}
	}
	openEffort := func(t *testing.T, options harness.Options) (harness.Agent, error) {
		agent, err := open(t.Context(), command("effort"), options, "chosen", "")
		if err != nil {
			return nil, err
		}
		return agent, nil
	}
	harnesstest.Conformance{
		Name: "agy", Prompt: "hello", Secret: "sensitive",
		Approve: true, RedactsApproval: true,
		Context: harness.ContextUsage{Used: 1200, Window: 1000000},
		Effort:  "high", NextEffort: "low",
		OpenEffort: openEffort,
		RejectEffort: func(t *testing.T) (harness.Agent, error) {
			return openEffort(t, harness.Options{Effort: "denied"})
		},
		Open: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			options.Executable, options.Endpoint = "relay", "localhost:8080"
			return open(t.Context(), command("orchestrator"), options, "chosen", "")
		},
		Flood: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return open(t.Context(), command("flood"), options, "chosen", "")
		},
		Quota: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return open(t.Context(), command("quota"), options, "chosen", "")
		},
		FailWithSecret: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return open(t.Context(), command("exit"), options, "chosen", "")
		},
		MissingSession: func(t *testing.T) (harness.Agent, error) {
			agent, err := open(t.Context(), command("missing"), harness.Options{}, "chosen", "missing-session")
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		RejectMode: func(t *testing.T) (harness.Agent, error) {
			agent, err := open(t.Context(), command("worker"), harness.Options{Mode: harness.ModeAuto}, "chosen", "")
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		Cancel: func(t *testing.T, options harness.Options) (harness.Agent, func(*testing.T, string), error) {
			agent, err := open(t.Context(), command("cancel"), options, "chosen", "")
			return agent, func(t *testing.T, _ string) {
				if !agent.Alive() {
					t.Fatal("cancellation did not reach the CLI: process killed")
				}
			}, err
		},
	}.Run(t)
}

package claude

import (
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/testkit"
)

func TestAgentConformance(t *testing.T) {
	harnesstest.Conformance{
		Name: "claude", Prompt: "delegate", Secret: "test-secret",
		RedactsProgress: true,
		Open: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return startClaude(t.Context(), fakeClaude(t, "deny"), options, "detected-provider-model", "")
		},
		Quota: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return startClaude(t.Context(), fakeClaude(t, "quota"), options, "detected-provider-model", "")
		},
		FailWithSecret: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return startClaude(t.Context(), fakeClaude(t, "failed-secret-result"), options, "", "")
		},
		MissingSession: func(t *testing.T) (harness.Agent, error) {
			agent, err := startClaude(t.Context(), fakeClaude(t, "orchestrator"), harness.Options{}, "", "missing-id")
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		RejectMode: func(t *testing.T) (harness.Agent, error) {
			t.Setenv("RELAY_TEST_MODE", "bypassPermissions")
			agent, err := startClaude(t.Context(), fakeClaude(t, "orchestrator"), harness.Options{Mode: harness.ModeAsk}, "", "")
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		Cancel: func(t *testing.T) (harness.Agent, error) {
			testkit.ListenForChild(t)
			return startClaude(t.Context(), fakeClaude(t, "hang"), harness.Options{}, "", "")
		},
	}.Run(t)
}

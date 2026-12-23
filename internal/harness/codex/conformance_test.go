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
		Open: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return startCodexTest(t, "chatgpt", options)
		},
		Quota: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return startCodexTest(t, "quota", options)
		},
		FailWithSecret: func(t *testing.T, options harness.Options) (harness.Agent, error) {
			return startCodexTest(t, "exit", options)
		},
		MissingSession: func(t *testing.T) (harness.Agent, error) {
			agent, err := startCodexTest(t, "missing", harness.Options{})
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		RejectMode: func(t *testing.T) (harness.Agent, error) {
			command, program := codexTestCommand(t, "permissive")
			agent, err := openCodex(t.Context(), command, harness.Options{Mode: harness.ModeAsk, Executable: program, Endpoint: "bridge-endpoint", Secret: "bridge-secret"}, "requested-model", "")
			if err != nil {
				return nil, err
			}
			return agent, nil
		},
		Cancel: func(t *testing.T) (harness.Agent, error) {
			return startCodexTest(t, "cancel", harness.Options{})
		},
	}.Run(t)
}

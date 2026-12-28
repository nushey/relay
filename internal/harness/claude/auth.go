package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/process"
)

func checkSubscription(ctx context.Context, command launcher) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := command(ctx, "claude", "auth", "status")
	if errors.Is(cmd.Err, exec.ErrNotFound) {
		return fmt.Errorf("start Claude Code: %w", cmd.Err)
	}
	for _, name := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	} {
		if os.Getenv(name) != "" {
			return fmt.Errorf("Claude Code subscription cannot be confirmed with %s set (unset %s to use a Claude subscription)", name, name)
		}
	}
	var stderr process.StderrTail
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var status struct {
		LoggedIn   *bool  `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if decodeErr := json.Unmarshal(data, &status); decodeErr != nil || status.LoggedIn == nil {
		if err != nil {
			return stderr.Explain(fmt.Errorf("Claude Code authentication check failed: %w", err))
		}
		return errors.New("Claude Code returned an invalid authentication status")
	}
	if !*status.LoggedIn {
		return harness.NewError("claude", harness.KindAuth, "Claude Code requires a Claude subscription login", nil)
	}
	if err != nil {
		return stderr.Explain(fmt.Errorf("Claude Code authentication check failed: %w", err))
	}
	if status.AuthMethod != "claude.ai" {
		return harness.NewError("claude", harness.KindAuth, "Claude Code is authenticated without a Claude subscription", nil)
	}
	return nil
}

package harnesstest

import (
	"context"

	"github.com/nushey/relay/internal/harness"
)

type Agent struct {
	NativeID, ModelName string
	EffortValue         string
	Closed              bool
	Usage               harness.ContextUsage
	OnTurn              func(context.Context, string) (string, error)
	OnSetMode           func(context.Context, harness.Mode) error
	OnSetEffort         func(context.Context, string) error
	OnSkills            func() []harness.Skill
	OnMCPServers        func(context.Context) ([]harness.MCPServer, error)
}

func (a *Agent) Turn(ctx context.Context, input string) (string, error) { return a.OnTurn(ctx, input) }

func (a *Agent) SetMode(ctx context.Context, mode harness.Mode) error {
	if a.OnSetMode == nil {
		return harness.ErrLiveModeUnsupported
	}
	return a.OnSetMode(ctx, mode)
}

func (a *Agent) SetEffort(ctx context.Context, effort string) error {
	if a.OnSetEffort == nil {
		return harness.ErrLiveEffortUnsupported
	}
	return a.OnSetEffort(ctx, effort)
}

func (a *Agent) Effort() string { return a.EffortValue }

func (a *Agent) Skills() []harness.Skill {
	if a.OnSkills == nil {
		return nil
	}
	return a.OnSkills()
}

func (a *Agent) MCPServers(ctx context.Context) ([]harness.MCPServer, error) {
	if a.OnMCPServers == nil {
		return nil, nil
	}
	return a.OnMCPServers(ctx)
}

func (a *Agent) Model() string { return a.ModelName }

func (a *Agent) Context() harness.ContextUsage { return a.Usage }

func (a *Agent) ID() string { return a.NativeID }

func (a *Agent) Alive() bool { return !a.Closed }

func (a *Agent) Close() { a.Closed = true }

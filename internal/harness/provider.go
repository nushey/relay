package harness

import (
	"context"
	"strings"
)

type Provider interface {
	Name() string
	Open(ctx context.Context, options Options, model, resume string) (Agent, error)
	Discover(context.Context) (Models, error)
	Usage(context.Context) ProviderUsage
}

type Models struct {
	IDs     []string
	Aliases []string
	Skills  []Skill
}

type Skill struct {
	Name        string
	Description string
}

type Agent interface {
	Turn(context.Context, string) (string, error)
	SetMode(context.Context, Mode) error
	Skills() []Skill
	Model() string
	Context() ContextUsage
	ID() string
	Alive() bool
	Close()
}

func CleanSkillText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

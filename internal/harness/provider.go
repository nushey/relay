package harness

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

type Provider interface {
	Name() string
	Open(ctx context.Context, options Options, model, resume string) (Agent, error)
	Discover(context.Context) (Models, error)
	Usage(context.Context) ProviderUsage
}

type EffortSpec struct {
	Levels  []string
	Default string
}

type ModelSpec struct {
	ID          string
	DisplayName string
	Aliases     []string
	Effort      EffortSpec
}

type Models struct {
	Items  []ModelSpec
	Skills []Skill
}

type Skill struct {
	Name        string
	Description string
}

type Agent interface {
	Turn(context.Context, string) (string, error)
	SetMode(context.Context, Mode) error
	SetEffort(context.Context, string) error
	Effort() string
	Skills() []Skill
	MCPServers(context.Context) ([]MCPServer, error)
	Model() string
	Context() ContextUsage
	ID() string
	Alive() bool
	Close()
}

func NormalizeSkills(skills []Skill) []Skill {
	seen := make(map[string]bool)
	var normalized []Skill
	for _, skill := range skills {
		skill.Name = CleanSkillText(skill.Name)
		if skill.Name == "" || seen[skill.Name] {
			continue
		}
		seen[skill.Name] = true
		normalized = append(normalized, skill)
	}
	slices.SortFunc(normalized, func(a, b Skill) int { return cmp.Compare(a.Name, b.Name) })
	return normalized
}

func CleanSkillText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

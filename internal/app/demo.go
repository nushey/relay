//go:build demo

package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
)

func configureDemo(a *app) {
	var jobSeq atomic.Int64
	var initID sync.Once
	a.discoverAll = demoDiscovery
	a.usage = demoUsage
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		initID.Do(func() {
			if a.coord != nil {
				a.coord.NewID = func() string { return fmt.Sprintf("job-%d", jobSeq.Add(1)) }
			}
		})
		if model == "" {
			model = a.coord.Models()[name][0]
		}
		native := resume
		if native == "" {
			native = "demo-" + name
		}
		effort := a.conversation.effort()
		return &demoAgent{
			id:     native,
			model:  model,
			effort: effort,
			host:   orchestratorHost{a},
			onTurn: func(ctx context.Context, agent *demoAgent, input string) (string, error) {
				if strings.HasPrefix(input, "Relay delegation batch finished:") {
					return demoBatchSummary(ctx, agent)
				}
				prompt := input
				if _, request, framed := strings.Cut(input, instructions); framed {
					prompt = request
				}
				lower := strings.ToLower(prompt)
				if strings.Contains(lower, "delegate") {
					return demoQueueBatch(ctx, a, agent)
				}
				return demoReply(ctx, agent, name, model)
			},
		}, nil
	}
	a.subagent = func(_ context.Context, opts harness.Options, name, model, resume string) (harness.Agent, error) {
		native := resume
		if native == "" {
			native = "demo-worker-" + name
		}
		return &demoAgent{
			id:     native,
			model:  model,
			effort: opts.Effort,
			host:   opts.Host,
			onTurn: func(ctx context.Context, agent *demoAgent, task string) (string, error) {
				return demoWorkerTurn(ctx, agent, name, task)
			},
		}, nil
	}
}

func demoDiscovery(context.Context) registry.Discovery {
	efforts := harness.EffortSpec{Levels: []string{"low", "medium", "high"}, Default: "medium"}
	return registry.Discovery{
		Models: map[string][]string{
			"codex":  {"gpt-6.2-sol", "gpt-6.3-astra", "gpt-6.1-terra"},
			"claude": {"claude-sonnet-5-6", "claude-opus-5-6", "claude-haiku-5-5"},
			"agy":    {"gemini-helium", "gemini-4-neon", "gemini-4-hydrogen"},
		},
		Specs: map[string][]harness.ModelSpec{
			"codex": {
				{ID: "gpt-6.2-sol", Effort: efforts},
				{ID: "gpt-6.3-astra", Effort: efforts},
				{ID: "gpt-6.1-terra", Effort: efforts},
			},
			"claude": {
				{ID: "claude-sonnet-5-6", Effort: efforts},
				{ID: "claude-opus-5-6", Effort: efforts},
				{ID: "claude-haiku-5-5", Effort: efforts},
			},
			"agy": {
				{ID: "gemini-helium", Effort: efforts},
				{ID: "gemini-4-neon", Effort: efforts},
				{ID: "gemini-4-hydrogen", Effort: efforts},
			},
		},
		Skills: map[string][]harness.Skill{
			"codex":  {{Name: "review", Description: "Review uncommitted changes for bugs"}},
			"claude": {{Name: "review", Description: "Review uncommitted changes for bugs"}},
			"agy":    {{Name: "review", Description: "Review uncommitted changes for bugs"}},
		},
	}
}

func demoUsage(_ context.Context, names []string) []harness.ProviderUsage {
	catalog := map[string]harness.ProviderUsage{
		"codex":  demoProvider("codex", "Pro", 28, 14),
		"claude": demoProvider("claude", "Max", 39, 13),
		"agy":    demoProvider("agy", "Pro", 18, 9),
	}
	var out []harness.ProviderUsage
	for _, name := range names {
		if u, ok := catalog[name]; ok {
			out = append(out, u)
		}
	}
	return out
}

func demoProvider(name, plan string, fiveHour, weekly float64) harness.ProviderUsage {
	return harness.ProviderUsage{
		Provider: name,
		Plan:     plan,
		Groups: []harness.UsageGroup{{
			Windows: []harness.UsageWindow{
				{Label: "5h", UsedPercent: fiveHour},
				{Label: "weekly", UsedPercent: weekly},
			},
		}},
	}
}

func demoWait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func demoReply(ctx context.Context, agent *demoAgent, name, model string) (string, error) {
	agent.host.Activity(harness.ActivityEvent{ID: "r1", Action: harness.ActionRead, Label: "Inspecting limiter/bucket.go", Paths: []string{"limiter/bucket.go"}})
	if err := demoWait(ctx, 450*time.Millisecond); err != nil {
		return "", err
	}
	agent.host.Activity(harness.ActivityEvent{ID: "r1", Action: harness.ActionRead, Label: "Inspected limiter/bucket.go", Paths: []string{"limiter/bucket.go"}, Done: true})
	agent.context = harness.ContextUsage{Used: 42_000, Window: 200_000}
	return fmt.Sprintf("Switched to **%s/%s** with prior context intact.\n\n`Allow` in `limiter/bucket.go` is missing a lock around `tokens` and `lastRefill`, which can race under concurrent requests.", name, model), nil
}

func demoQueueBatch(ctx context.Context, a *app, agent *demoAgent) (string, error) {
	if err := demoWait(ctx, 350*time.Millisecond); err != nil {
		return "", err
	}
	if _, err := a.coord.Delegate(session.Request{
		Harness: "claude",
		Model:   "claude-sonnet-5-6",
		Access:  session.AccessWrite,
		Task:    "Implementer: fix the race in limiter/bucket.go and round Retry-After up in limiter/middleware.go.",
	}); err != nil {
		return "", err
	}
	if _, err := a.coord.Delegate(session.Request{
		Harness: "agy",
		Model:   "gemini-helium",
		Access:  session.AccessRead,
		Task:    "Reviewer: audit limiter/bucket_test.go and identify missing test coverage without editing files.",
	}); err != nil {
		return "", err
	}
	agent.context = harness.ContextUsage{Used: 56_000, Window: 200_000}
	return "Queued 2 parallel delegations:\n\n- **job-1 · Implementer** (`claude/claude-sonnet-5-6`, isolated write): fix race in `Allow()`\n- **job-2 · Reviewer** (`agy/gemini-helium`, read-only): audit test coverage", nil
}

type demoStep struct {
	id, start, done, path string
	action                harness.Action
	wait                  time.Duration
}

func demoWorkerTurn(ctx context.Context, agent *demoAgent, name, _ string) (string, error) {
	steps := []demoStep{
		{"a1", "Implementer · Reading limiter/bucket.go", "Implementer · Read limiter/bucket.go", "limiter/bucket.go", harness.ActionRead, 2200 * time.Millisecond},
		{"a2", "Implementer · Adding sync.Mutex to Allow()", "Implementer · Added sync.Mutex to Allow()", "limiter/bucket.go", harness.ActionEdit, 2300 * time.Millisecond},
		{"a3", "Implementer · Rounding Retry-After in middleware.go", "Implementer · Rounded Retry-After in middleware.go", "limiter/middleware.go", harness.ActionEdit, 2400 * time.Millisecond},
	}
	if name == "agy" {
		steps = []demoStep{
			{"b1", "Reviewer · Reading limiter/bucket_test.go", "Reviewer · Read limiter/bucket_test.go", "limiter/bucket_test.go", harness.ActionRead, 2100 * time.Millisecond},
			{"b2", "Reviewer · Checking Retry-After edge cases", "Reviewer · Checked Retry-After edge cases", "limiter/middleware.go", harness.ActionRead, 2400 * time.Millisecond},
			{"b3", "Reviewer · Auditing concurrent burst coverage", "Reviewer · Audited concurrent burst coverage", "limiter/bucket_test.go", harness.ActionSearch, 2600 * time.Millisecond},
		}
	}
	for _, s := range steps {
		agent.host.Progress(s.start)
		agent.host.Activity(harness.ActivityEvent{ID: s.id, Action: s.action, Label: s.start, Paths: []string{s.path}})
		if err := demoWait(ctx, s.wait); err != nil {
			return "", err
		}
		agent.host.Activity(harness.ActivityEvent{ID: s.id, Action: s.action, Label: s.done, Paths: []string{s.path}, Done: true})
	}
	if name == "agy" {
		return "**Reviewer** — read-only audit of `limiter/bucket_test.go`:\n- Missing: concurrent burst, sub-second `Retry-After`, backward clock", nil
	}
	return "**Implementer** — updated `limiter/bucket.go` & `limiter/middleware.go`:\n- Locked `Allow()` with `sync.Mutex`, clamped elapsed `>= 0`, rounded `Retry-After` up", nil
}

func demoBatchSummary(ctx context.Context, agent *demoAgent) (string, error) {
	if err := demoWait(ctx, 400*time.Millisecond); err != nil {
		return "", err
	}
	agent.context = harness.ContextUsage{Used: 74_000, Window: 200_000}
	return "Batch finished (isolated write + read-only review):\n1. **Implementer (`claude/claude-sonnet-5-6`)**: fixed race and `Retry-After` rounding.\n2. **Reviewer (`agy/gemini-helium`)**: flagged 3 missing test cases to add next.", nil
}

type demoAgent struct {
	id      string
	model   string
	effort  string
	context harness.ContextUsage
	host    harness.Host
	closed  bool
	onTurn  func(context.Context, *demoAgent, string) (string, error)
}

func (a *demoAgent) Turn(ctx context.Context, input string) (string, error) {
	return a.onTurn(ctx, a, input)
}

func (a *demoAgent) SetMode(context.Context, harness.Mode) error { return nil }

func (a *demoAgent) SetEffort(_ context.Context, effort string) error {
	a.effort = effort
	return nil
}

func (a *demoAgent) Effort() string { return a.effort }

func (a *demoAgent) Skills() []harness.Skill {
	return []harness.Skill{{Name: "review", Description: "Review uncommitted changes for bugs"}}
}

func (a *demoAgent) Model() string { return a.model }

func (a *demoAgent) MCPServers(ctx context.Context) ([]harness.MCPServer, error) {
	if err := demoWait(ctx, 350*time.Millisecond); err != nil {
		return nil, err
	}
	return []harness.MCPServer{
		{Name: "context-manager", Status: "connected", Transport: "stdio", Tools: 7, ToolsKnown: true},
		{Name: "context7", Status: "connected", Transport: "http", Tools: 2, ToolsKnown: true},
	}, nil
}

func (a *demoAgent) Context() harness.ContextUsage { return a.context }

func (a *demoAgent) ID() string { return a.id }

func (a *demoAgent) Alive() bool { return !a.closed }

func (a *demoAgent) Close() { a.closed = true }

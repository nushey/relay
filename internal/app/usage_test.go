package app

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestUsageCommand(t *testing.T) {
	t.Run("no authenticated providers", func(t *testing.T) {
		var out strings.Builder
		a := &app{ui: captureUI(&out), coord: session.New(nil)}
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage = %v, %v", handled, err)
		}
		if !strings.Contains(out.String(), "No authenticated providers available.") {
			t.Fatalf("unexpected output: %q", out.String())
		}

		out.Reset()
		a.coord = session.New(map[string][]string{"empty": {}})
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage empty = %v, %v", handled, err)
		}
		if !strings.Contains(out.String(), "No authenticated providers available.") {
			t.Fatalf("unexpected empty-models output: %q", out.String())
		}
	})

	t.Run("formats groups plan percentages reset times errors and notes", func(t *testing.T) {
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.Local)
		sameDay := time.Date(2026, 12, 22, 17, 30, 0, 0, time.Local)
		otherDay := time.Date(2026, 12, 27, 9, 15, 0, 0, time.Local)

		got := formatUsage([]harness.ProviderUsage{
			{
				Provider: "codex",
				Plan:     "plus",
				Groups: []harness.UsageGroup{
					{
						Windows: []harness.UsageWindow{
							{Label: "5h", UsedPercent: 16.4, ResetsAt: sameDay},
							{Label: "weekly", UsedPercent: 42, ResetsAt: otherDay},
						},
					},
				},
			},
			{
				Provider: "claude",
				Plan:     "pro",
				Note:     "rate limits unavailable in this CLI version",
			},
			{
				Provider: "agy",
				Groups: []harness.UsageGroup{
					{
						Name: "Gemini Models",
						Windows: []harness.UsageWindow{
							{Label: "5h", UsedPercent: 25, ResetsAt: sameDay},
						},
					},
					{
						Name: "Claude and GPT models",
						Windows: []harness.UsageWindow{
							{Label: "5h", UsedPercent: 0},
						},
					},
				},
			},
			{
				Provider: "broken",
				Err:      "connection timed out",
			},
		}, now)

		want := strings.Join([]string{
			"codex (plus)\n  5h: 84% left (16% used) · resets 17:30\n  weekly: 58% left (42% used) · resets Dec 27 09:15",
			"claude (pro)\n  rate limits unavailable in this CLI version",
			"agy\n  Gemini Models\n    5h: 75% left (25% used) · resets 17:30\n  Claude and GPT models\n    5h: 100% left (0% used)",
			"broken\n  error: connection timed out",
		}, "\n\n")
		if got != want {
			t.Fatalf("formatUsage mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("queries available providers and sets work state", func(t *testing.T) {
		var out strings.Builder
		var works []tui.Work
		var gotNames []string
		a := newApp(nil, nil, tui.UI{
			Emit: captureUI(&out).Emit,
			Work: func(w tui.Work) { works = append(works, w) },
		})
		a.coord = session.New(map[string][]string{"codex": {"gpt"}, "claude": {"sonnet"}, "empty": {}})
		a.usage = func(ctx context.Context, names []string) []harness.ProviderUsage {
			gotNames = slices.Clone(names)
			return []harness.ProviderUsage{
				{
					Provider: "codex",
					Plan:     "plus",
					Groups: []harness.UsageGroup{
						{Windows: []harness.UsageWindow{{Label: "5h", UsedPercent: 10}}},
					},
				},
				{
					Provider: "claude",
					Err:      "timeout",
				},
			}
		}
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage = %v, %v", handled, err)
		}
		if !slices.Equal(gotNames, []string{"claude", "codex"}) {
			t.Fatalf("queried providers = %v, want [claude codex]", gotNames)
		}
		if len(works) != 2 || works[0].Agent != "Usage" || works[0].Cancel == nil || works[1].Agent != "" {
			t.Fatalf("unexpected work lifecycle: %+v", works)
		}
		if !strings.Contains(out.String(), "codex (plus)") || !strings.Contains(out.String(), "5h: 90% left (10% used)") || !strings.Contains(out.String(), "claude\n  error: timeout") {
			t.Fatalf("unexpected output:\n%s", out.String())
		}
	})

	t.Run("cancel via Work.Cancel", func(t *testing.T) {
		var out strings.Builder
		var works []tui.Work
		a := newApp(nil, nil, tui.UI{
			Emit: captureUI(&out).Emit,
			Work: func(w tui.Work) {
				works = append(works, w)
				if w.Cancel != nil {
					w.Cancel()
				}
			},
		})
		a.coord = session.New(map[string][]string{"codex": {"gpt"}})
		a.usage = func(ctx context.Context, names []string) []harness.ProviderUsage {
			<-ctx.Done()
			return []harness.ProviderUsage{{Provider: "codex", Err: ctx.Err().Error()}}
		}
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage cancel = %v, %v", handled, err)
		}
		if len(works) != 2 || works[1].Cancel != nil {
			t.Fatalf("work not cleared after cancel: %+v", works)
		}
		if strings.TrimSpace(out.String()) != "Usage check cancelled." {
			t.Fatalf("unexpected cancel output: %q", out.String())
		}
	})
}

func contextApp(t *testing.T, store *session.Store, out *strings.Builder) (*app, *harnesstest.Agent) {
	t.Helper()
	a := fakeApp(t, store, session.History{}, nil, nil)
	agent := a.conversation.agent.(*harnesstest.Agent)
	agent.OnTurn = func(context.Context, string) (string, error) { return "done", nil }
	a.setUI(captureUI(out))
	return a, agent
}

func run(t *testing.T, a *app, command string) {
	t.Helper()
	if _, err := a.command(t.Context(), command); err != nil {
		t.Fatal(command, err)
	}
}

func TestContextCommand(t *testing.T) {
	var out strings.Builder
	a, agent := contextApp(t, tempStore(t, false), &out)
	for _, step := range []struct {
		usage harness.ContextUsage
		want  string
	}{
		{harness.ContextUsage{}, "Context · fake/m · not reported by the CLI for this thread yet\n"},
		{harness.ContextUsage{Used: 50_000, Window: 200_000}, "Context · fake/m · 50000 of 200000 tokens (25%)\n"},
		{harness.ContextUsage{Used: 50_000}, "Context · fake/m · 50000 tokens (window size unknown)\n"},
	} {
		out.Reset()
		agent.Usage = step.usage
		run(t, a, "/context")
		if out.String() != step.want {
			t.Fatalf("/context = %q, want %q", out.String(), step.want)
		}
	}
	for _, text := range []string{help, TUIConfig().Commands[3].Name} {
		if !strings.Contains(text, "/context") {
			t.Fatalf("/context missing from %q", text)
		}
	}
}

func TestContextWarningOncePerCrossing(t *testing.T) {
	var out strings.Builder
	a, agent := contextApp(t, tempStore(t, false), &out)
	for i, step := range []struct {
		usage harness.ContextUsage
		warns bool
	}{
		{harness.ContextUsage{Used: 399_999}, false},
		{harness.ContextUsage{Used: 400_000}, true},
		{harness.ContextUsage{Used: 450_000}, false},
		{harness.ContextUsage{}, false},
		{harness.ContextUsage{Used: 450_000}, false},
		{harness.ContextUsage{Used: 79, Window: 100}, false},
		{harness.ContextUsage{Used: 80, Window: 100}, true},
		{harness.ContextUsage{Used: 90, Window: 100}, false},
		{harness.ContextUsage{Used: 10, Window: 100}, false},
		{harness.ContextUsage{Used: 400_000, Window: 1_000_000}, true},
	} {
		out.Reset()
		agent.Usage = step.usage
		if err := a.chat(t.Context(), "go"); err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(out.String(), "Use /renew"); got != map[bool]int{true: 1}[step.warns] {
			t.Fatalf("step %d: %d warnings in %q", i, got, out.String())
		}
	}
}

func TestContextFigureNeverOutlivesItsThread(t *testing.T) {
	for _, command := range []string{"/model fake/n", "/new", "/clear", "/renew", "/resume"} {
		t.Run(command, func(t *testing.T) {
			store := tempStore(t, false)
			saved := session.History{Harness: "fake", Model: "m", NativeID: "old"}
			if err := store.Save(&saved); err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			a, agent := contextApp(t, store, &out)
			a.prompter.ask = func(tui.Prompt) string { return saved.ID }
			a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
				return &harnesstest.Agent{NativeID: "next", ModelName: model}, nil
			}
			var shown []tui.ContextStatus
			ui := captureUI(&out)
			ui.Status = func(s tui.Status) { shown = append(shown, s.Context) }
			a.setUI(ui)
			agent.Usage = harness.ContextUsage{Used: 50, Window: 100}
			if err := a.chat(t.Context(), "go"); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(shown, tui.ContextStatus{Used: 50, Window: 100}) {
				t.Fatalf("figure not shown before %s: %+v", command, shown)
			}
			shown = nil
			run(t, a, command)
			out.Reset()
			run(t, a, "/context")
			if len(shown) == 0 || shown[len(shown)-1] != (tui.ContextStatus{}) || !strings.Contains(out.String(), "not reported") {
				t.Fatalf("after %s: header %+v, /context %q", command, shown, out.String())
			}
		})
	}
}

func TestContextFigureSurvivesAgentRestartOnSameThread(t *testing.T) {
	var out strings.Builder
	a, agent := contextApp(t, tempStore(t, false), &out)
	agent.Usage = harness.ContextUsage{Used: 50, Window: 100}
	a.updateStatus()
	a.conversation.swap(&harnesstest.Agent{NativeID: agent.NativeID}, nil, "fake", "m", "", harness.ModeYolo, false)
	run(t, a, "/context")
	if !strings.Contains(out.String(), "50 of 100 tokens") {
		t.Fatalf("/context = %q", out.String())
	}
}

type quotaFake struct {
	mu      sync.Mutex
	calls   []string
	results map[string]harness.ProviderUsage
}

func (f *quotaFake) query(_ context.Context, names []string) []harness.ProviderUsage {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, names...)
	results := make([]harness.ProviderUsage, len(names))
	for i, name := range names {
		results[i] = f.results[name]
		results[i].Provider = name
	}
	return results
}

func expire(a *app, providers ...string) {
	a.limits.mu.Lock()
	defer a.limits.mu.Unlock()
	for _, name := range providers {
		delete(a.limits.checked, name)
	}
}

func window(used float64, resets time.Time) harness.ProviderUsage {
	return harness.ProviderUsage{Groups: []harness.UsageGroup{{Windows: []harness.UsageWindow{{Label: "5h", UsedPercent: used, ResetsAt: resets}}}}}
}

func TestQuotaWarningOncePerReset(t *testing.T) {
	var out strings.Builder
	a, _ := contextApp(t, tempStore(t, false), &out)
	reset := time.Now().Add(time.Hour)
	fake := &quotaFake{results: map[string]harness.ProviderUsage{}}
	a.usage = fake.query
	defer a.limits.start(t.Context())()
	for i, step := range []struct {
		usage harness.ProviderUsage
		warns bool
	}{
		{window(89, reset), false},
		{window(90, reset), true},
		{window(99, reset.Add(time.Second)), false},
		{harness.ProviderUsage{Err: "boom"}, false},
		{window(95, reset.Add(5*time.Hour)), true},
		{window(99, time.Now().Add(-time.Minute)), false},
	} {
		out.Reset()
		fake.results["fake"] = step.usage
		expire(a, "fake")
		a.checkQuota("fake")
		a.limits.checks.Wait()
		if step.warns != (strings.Count(out.String(), "Use /model") == 1) || !step.warns && out.Len() != 0 {
			t.Fatalf("step %d: output %q", i, out.String())
		}
		if step.warns && !strings.Contains(out.String(), "Warning: fake 5h quota has ") {
			t.Fatalf("step %d: warning %q", i, out.String())
		}
		if step.warns && !strings.Contains(out.String(), "· resets ") {
			t.Fatalf("step %d: warning without reset %q", i, out.String())
		}
	}
}

func TestQuotaRefreshesAfterEveryTurn(t *testing.T) {
	var out strings.Builder
	a, _ := contextApp(t, tempStore(t, false), &out)
	var status tui.Status
	ui := captureUI(&out)
	ui.Status = func(s tui.Status) { status = s }
	a.setUI(ui)
	fake := &quotaFake{results: map[string]harness.ProviderUsage{"fake": window(20, time.Time{})}}
	a.usage = fake.query
	defer a.limits.start(t.Context())()
	a.warmQuota()
	a.limits.checks.Wait()
	if left, _ := firstQuota(status); left != 80 {
		t.Fatalf("startup quota = %d", left)
	}
	fake.calls = nil
	for _, used := range []int{30, 40} {
		fake.results["fake"] = window(float64(used), time.Time{})
		if err := a.chat(t.Context(), "go"); err != nil {
			t.Fatal(err)
		}
		a.limits.checks.Wait()
		if left, _ := firstQuota(status); left != 100-used {
			t.Fatalf("quota after %d%% used = %d%% left", used, left)
		}
	}
	if !slices.Equal(fake.calls, []string{"fake", "fake"}) {
		t.Fatalf("post-turn checks = %q", fake.calls)
	}
}

func TestQuotaChecksProvidersUsedByTheTurn(t *testing.T) {
	var out strings.Builder
	queued := false
	a := fakeApp(t, tempStore(t, false), session.History{}, func(a *app, _ string) (string, error) {
		if queued {
			return "reported", nil
		}
		queued = true
		_, err := a.coord.Delegate(session.Request{Harness: "alt", Model: "x", Task: "look", Access: session.AccessRead})
		return "queued", err
	}, func(string, string) (string, error) { return "seen", nil })
	a.setUI(captureUI(&out))
	fake := &quotaFake{}
	a.usage = fake.query
	defer a.limits.start(t.Context())()
	for range 2 {
		queued = false
		if err := a.chat(t.Context(), "go"); err != nil {
			t.Fatal(err)
		}
		a.limits.checks.Wait()
		slices.Sort(fake.calls)
		if !slices.Equal(fake.calls, []string{"alt", "fake"}) {
			t.Fatalf("checks for one turn = %q", fake.calls)
		}
		fake.calls = nil
	}
	expire(a, "fake")
	a.checkQuota("fake", "alt")
	a.limits.checks.Wait()
	if !slices.Equal(fake.calls, []string{"fake"}) {
		t.Fatalf("checks after the interval = %q", fake.calls)
	}
}

func TestQuotaCheckDoesNotBlockAndStopsOnExit(t *testing.T) {
	var out strings.Builder
	calls := make(chan struct{}, 4)
	stopped := make(chan struct{})
	a := newApp(tempStore(t, false), nil, captureUI(&out))
	a.discoverAll = func(context.Context) registry.Discovery {
		return registry.Discovery{Models: map[string][]string{"codex": {"m"}}}
	}
	a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "t1", ModelName: model, OnTurn: func(context.Context, string) (string, error) { return "answered", nil }}, nil
	}
	a.usage = func(ctx context.Context, names []string) []harness.ProviderUsage {
		calls <- struct{}{}
		<-ctx.Done()
		close(stopped)
		return []harness.ProviderUsage{window(99, time.Time{})}
	}
	inputs := []string{"hello", "/exit"}
	a.prompter.ask = func(tui.Prompt) string {
		if len(inputs) == 2 {
			<-calls
			expire(a, "codex")
		}
		next := inputs[0]
		inputs = inputs[1:]
		return next
	}
	if err := a.start(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("start returned before the check stopped")
	}
	if len(calls) != 0 || !strings.Contains(out.String(), "answered") || strings.Contains(out.String(), "Use /model to switch") {
		t.Fatalf("extra checks = %d, output %q", len(calls), out.String())
	}
}

func firstQuota(status tui.Status) (left int, low bool) {
	if len(status.Quota) == 0 {
		return -1, false
	}
	w := status.Quota[0].Windows[0]
	return w.LeftPercent, w.Low
}

func TestUsageResultsFeedTheHeaderAndCountAsACheck(t *testing.T) {
	var out strings.Builder
	a, _ := contextApp(t, tempStore(t, false), &out)
	var status tui.Status
	ui := captureUI(&out)
	ui.Status = func(s tui.Status) { status = s }
	a.setUI(ui)
	reset := time.Now().Add(time.Hour)
	fake := &quotaFake{results: map[string]harness.ProviderUsage{"fake": window(40, reset), "alt": window(20, reset)}}
	a.usage = fake.query
	defer a.limits.start(t.Context())()
	run(t, a, "/usage")
	if left, low := firstQuota(status); left != 60 || low {
		t.Fatalf("status = %+v", status)
	}
	fake.results["fake"] = harness.ProviderUsage{Err: "boom"}
	run(t, a, "/usage")
	if left, _ := firstQuota(status); left != 60 {
		t.Fatalf("status after a failed query = %+v", status)
	}
	fake.results["fake"] = window(95, reset)
	out.Reset()
	run(t, a, "/usage")
	if left, low := firstQuota(status); left != 5 || !low || strings.Contains(out.String(), "Use /model") {
		t.Fatalf("status = %+v, output %q", status, out.String())
	}
	fake.calls = nil
	a.checkQuota("fake", "alt")
	a.limits.checks.Wait()
	if len(fake.calls) != 0 {
		t.Fatalf("checked again within the interval: %q", fake.calls)
	}
	out.Reset()
	expire(a, "fake")
	a.checkQuota("fake")
	a.limits.checks.Wait()
	if len(fake.calls) != 1 || out.Len() != 0 {
		t.Fatalf("calls = %q, output %q", fake.calls, out.String())
	}
}

func TestModelAndResumeCheckQuota(t *testing.T) {
	store := tempStore(t, false)
	saved := session.History{Harness: "fake", Model: "m", NativeID: "old"}
	if err := store.Save(&saved); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	a, _ := contextApp(t, store, &out)
	a.prompter.ask = func(tui.Prompt) string { return saved.ID }
	a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "next", ModelName: model}, nil
	}
	fake := &quotaFake{}
	a.usage = fake.query
	defer a.limits.start(t.Context())()
	for _, step := range []struct {
		command string
		calls   []string
	}{
		{"/model alt/x", []string{"alt"}},
		{"/model alt/x", []string{"alt"}},
		{"/resume", []string{"alt", "fake"}},
	} {
		run(t, a, step.command)
		a.limits.checks.Wait()
		if !slices.Equal(fake.calls, step.calls) {
			t.Fatalf("checks after %s = %q", step.command, fake.calls)
		}
	}
}

func TestOnlyTheOrchestratorReportsContext(t *testing.T) {
	var out strings.Builder
	a := newApp(tempStore(t, false), nil, captureUI(&out))
	a.discoverAll = func(context.Context) registry.Discovery {
		return registry.Discovery{Models: map[string][]string{"codex": {"m"}}}
	}
	opened, queued := 0, false
	a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		opened++
		return &harnesstest.Agent{NativeID: "t1", ModelName: model, OnTurn: func(context.Context, string) (string, error) {
			if queued {
				return "reported", nil
			}
			queued = true
			_, err := a.coord.Delegate(session.Request{Harness: "codex", Model: "m", Task: "look", Access: session.AccessRead})
			return "queued", err
		}}, nil
	}
	var subagents []bool
	a.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
		subagents = append(subagents, options.ReportContext)
		return &harnesstest.Agent{NativeID: "s1", ModelName: model, OnTurn: func(context.Context, string) (string, error) { return "seen", nil }}, nil
	}
	inputs := []string{"go", "/permission yolo", "again", "/exit"}
	a.prompter.ask = func(tui.Prompt) string {
		if !a.options.ReportContext {
			t.Errorf("orchestrator options before %q do not report context", inputs[0])
		}
		next := inputs[0]
		inputs = inputs[1:]
		return next
	}
	if err := a.start(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if opened != 2 || !slices.Equal(subagents, []bool{false}) {
		t.Fatalf("orchestrator opens = %d, subagent options = %v, output %q", opened, subagents, out.String())
	}
}

func TestExhaustedReset(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	later := now.Add(4 * time.Hour)
	full := harness.UsageWindow{Label: "5h", UsedPercent: 100, ResetsAt: later}
	group := func(windows ...harness.UsageWindow) []harness.UsageGroup {
		return []harness.UsageGroup{{Windows: windows}}
	}
	named := func(names ...string) (groups []harness.UsageGroup) {
		for _, name := range names {
			groups = append(groups, harness.UsageGroup{Name: name, Windows: []harness.UsageWindow{full}})
		}
		return groups
	}
	for _, c := range []struct {
		name     string
		provider string
		groups   []harness.UsageGroup
		known    bool
	}{
		{"one exhausted window", "p", group(full, harness.UsageWindow{Label: "weekly", UsedPercent: 40, ResetsAt: later}), true},
		{"above the limit", "p", group(harness.UsageWindow{UsedPercent: 104, ResetsAt: later}), true},
		{"two exhausted windows", "p", group(full, harness.UsageWindow{Label: "weekly", UsedPercent: 100, ResetsAt: later}), false},
		{"second exhausted window without reset", "p", group(full, harness.UsageWindow{Label: "weekly", UsedPercent: 100}), false},
		{"rounds to exhausted", "p", group(harness.UsageWindow{UsedPercent: 99.6, ResetsAt: later}), false},
		{"expired", "p", group(harness.UsageWindow{UsedPercent: 100, ResetsAt: now}), false},
		{"no reset time", "p", group(harness.UsageWindow{UsedPercent: 100}), false},
		{"nothing recorded", "p", nil, false},
		{"unnamed group", "claude", named(""), true},
		{"group named after the provider", "codex", named("Codex"), true},
		{"lowercase provider group", "codex", named("codex"), true},
		{"claude model group", "claude", named("opus"), false},
		{"codex model group", "codex", named("Codex Spark"), false},
		{"agy model group", "agy", named("Gemini"), false},
		{"general and model groups", "claude", named("", "opus"), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var l limits
			l.record(c.provider, c.groups, now)
			at, known := l.exhaustedReset(c.provider, now)
			if known != c.known || known && !at.Equal(later) {
				t.Fatalf("exhaustedReset = %v, %v, want known %v", at, known, c.known)
			}
		})
	}
	t.Run("later reports replace the result", func(t *testing.T) {
		var l limits
		for _, step := range []struct {
			group string
			known bool
		}{{"opus", false}, {"", true}, {"opus", false}} {
			l.record("claude", named(step.group), now)
			if _, known := l.exhaustedReset("claude", now); known != step.known {
				t.Fatalf("after %q group: known = %v", step.group, known)
			}
		}
	})
}

func TestQuotaSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	soon, later := now.Add(time.Hour), now.Add(4*time.Hour)
	used := func(label string, percent float64, resets time.Time) harness.UsageWindow {
		return harness.UsageWindow{Label: label, UsedPercent: percent, ResetsAt: resets}
	}
	group := func(windows ...harness.UsageWindow) []harness.UsageGroup {
		return []harness.UsageGroup{{Windows: windows}}
	}
	for _, c := range []struct {
		name      string
		provider  string
		groups    []harness.UsageGroup
		remaining map[string]int
		scoped    map[string]map[string]int
		exhausted bool
		resets    time.Time
	}{
		{"single exhausted window", "p", group(used("5h", 100, soon), used("weekly", 40, later)), map[string]int{"5h": 0, "weekly": 60}, nil, true, soon},
		{"latest reset wins", "p", group(used("weekly", 104, later), used("5h", 100, soon)), map[string]int{"5h": 0, "weekly": 0}, nil, true, later},
		{"exhausted without reset", "p", group(used("5h", 100, soon), used("weekly", 100, time.Time{})), map[string]int{"5h": 0, "weekly": 0}, nil, true, time.Time{}},
		{"expired", "p", group(used("5h", 100, now)), nil, nil, false, time.Time{}},
		{"rounds to zero left", "p", group(used("5h", 99.6, soon)), map[string]int{"5h": 0}, nil, false, time.Time{}},
		{"exhausted general with healthy scoped", "claude", []harness.UsageGroup{
			{Windows: []harness.UsageWindow{used("5h", 100, soon)}},
			{Name: "opus", Windows: []harness.UsageWindow{used("5h", 20, soon)}},
		}, map[string]int{"5h": 0}, map[string]map[string]int{"opus": {"5h": 80}}, true, soon},
		{"healthy general with exhausted scoped", "codex", []harness.UsageGroup{
			{Name: "Codex", Windows: []harness.UsageWindow{used("5h", 20, soon)}},
			{Name: "Codex Spark", Windows: []harness.UsageWindow{used("5h", 100, soon)}},
		}, map[string]int{"5h": 80}, map[string]map[string]int{"Codex Spark": {"5h": 0}}, false, time.Time{}},
		{"multiple model groups", "agy", []harness.UsageGroup{
			{Name: "Gemini Models", Windows: []harness.UsageWindow{used("5h", 100, soon)}},
			{Name: "Claude and GPT models", Windows: []harness.UsageWindow{used("5h", 20, soon)}},
		}, nil, map[string]map[string]int{"Gemini Models": {"5h": 0}, "Claude and GPT models": {"5h": 80}}, false, time.Time{}},
		{"single model group", "agy", []harness.UsageGroup{{Name: "Gemini", Windows: []harness.UsageWindow{used("5h", 100, soon)}}}, nil, map[string]map[string]int{"Gemini": {"5h": 0}}, false, time.Time{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var l limits
			l.record(c.provider, c.groups, now)
			got := l.quotaSnapshot(now)[c.provider]
			if !maps.Equal(got.Remaining, c.remaining) || !reflect.DeepEqual(got.Groups, c.scoped) || got.Exhausted != c.exhausted || !got.ResetsAt.Equal(c.resets) {
				t.Fatalf("quotaSnapshot = %+v", got)
			}
		})
	}
}

func TestWarmQuota(t *testing.T) {
	var out strings.Builder
	a, _ := contextApp(t, tempStore(t, false), &out)
	a.coord = session.New(map[string][]string{"fake": {"m"}, "alt": {"x"}, "empty": {}})
	fake := &quotaFake{results: map[string]harness.ProviderUsage{
		"fake": window(95, time.Now().Add(time.Hour)),
		"alt":  window(100, time.Now().Add(time.Hour)),
	}}
	release := make(chan struct{})
	a.usage = func(ctx context.Context, names []string) []harness.ProviderUsage {
		<-release
		return fake.query(ctx, names)
	}
	defer a.limits.start(t.Context())()
	a.warmQuota()
	close(release)
	a.limits.checks.Wait()
	slices.Sort(fake.calls)
	if !slices.Equal(fake.calls, []string{"alt", "fake"}) {
		t.Fatalf("warmed = %q", fake.calls)
	}
	if !strings.Contains(out.String(), "Warning: fake 5h quota") || strings.Count(out.String(), "Use /model") != 1 {
		t.Fatalf("output %q", out.String())
	}
	if snapshot := a.limits.quotaSnapshot(time.Now()); !snapshot["alt"].Exhausted || snapshot["fake"].Remaining["5h"] != 5 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	out.Reset()
	a.checkQuota("fake", "alt")
	a.limits.checks.Wait()
	if len(fake.calls) != 2 || strings.Count(out.String(), "Use /model") != 1 || !strings.Contains(out.String(), "Warning: alt 5h quota") {
		t.Fatalf("calls = %q, output %q", fake.calls, out.String())
	}
	a.limits.invalidate("alt")
	a.checkQuota("alt")
	a.limits.checks.Wait()
	if len(fake.calls) != 3 {
		t.Fatalf("calls after a quota error = %q", fake.calls)
	}
}

func TestQuotaErrorRefreshesWithinTheInterval(t *testing.T) {
	for _, c := range []struct {
		name     string
		provider string
		opening  bool
	}{
		{"orchestrator", "fake", false},
		{"worker turn", "alt", false},
		{"worker opening", "alt", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := fakeApp(t, tempStore(t, false), session.History{}, func(a *app, _ string) (string, error) {
				if c.provider == "fake" {
					return "", harness.ErrQuota
				}
				_, err := a.coord.Delegate(session.Request{Harness: "alt", Model: "x", Task: "look", Access: session.AccessRead})
				return "queued", err
			}, func(string, string) (string, error) { return "", harness.ErrQuota })
			if c.opening {
				a.subagent = func(context.Context, harness.Options, string, string, string) (harness.Agent, error) {
					return nil, harness.ErrQuota
				}
			}
			fake := &quotaFake{}
			a.usage = fake.query
			defer a.limits.start(t.Context())()
			a.checkQuota(c.provider)
			a.limits.checks.Wait()
			fake.calls = nil
			if err := a.chat(t.Context(), "go"); err != nil {
				t.Fatal(err)
			}
			a.limits.checks.Wait()
			if !slices.Contains(fake.calls, c.provider) {
				t.Fatalf("checks after the quota error = %q", fake.calls)
			}
		})
	}
}

func TestQuotaErrorDuringAProbeRefreshesWhenItFinishes(t *testing.T) {
	var out strings.Builder
	a := fakeApp(t, tempStore(t, false), session.History{}, func(*app, string) (string, error) { return "", harness.ErrQuota }, nil)
	a.setUI(captureUI(&out))
	started, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	calls := 0
	a.usage = func(ctx context.Context, _ []string) []harness.ProviderUsage {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		used := 100.0
		if first {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil
			}
			used = 10
		}
		result := window(used, time.Now().Add(time.Hour))
		result.Provider = "fake"
		return []harness.ProviderUsage{result}
	}
	defer a.limits.start(t.Context())()
	a.checkQuota("fake")
	awaitProbe(t, started)
	err := a.chat(t.Context(), "go")
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	a.limits.checks.Wait()
	if calls != 2 || !a.limits.quotaSnapshot(time.Now())["fake"].Exhausted {
		t.Fatalf("calls = %d, snapshot %+v", calls, a.limits.quotaSnapshot(time.Now()))
	}
}

func awaitProbe(t *testing.T, started <-chan struct{}) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	select {
	case <-started:
	case <-deadline.C:
		t.Fatal("quota probe did not start")
	}
}

func TestForcedRefreshWaitsForThePostTurnCheck(t *testing.T) {
	for _, c := range []struct {
		name      string
		stillBusy bool
	}{{"probe finishes mid-turn", false}, {"probe outlives the turn", true}} {
		t.Run(c.name, func(t *testing.T) {
			var out strings.Builder
			a, _ := contextApp(t, tempStore(t, false), &out)
			release := make(chan struct{})
			var mu sync.Mutex
			calls := 0
			a.usage = func(ctx context.Context, _ []string) []harness.ProviderUsage {
				mu.Lock()
				calls++
				mu.Unlock()
				select {
				case <-release:
				case <-ctx.Done():
				}
				return nil
			}
			defer a.limits.start(t.Context())()
			a.checkQuota("fake")
			a.limits.invalidate("fake")
			if c.stillBusy {
				a.checkQuota("fake")
				close(release)
			} else {
				close(release)
				a.limits.checks.Wait()
				if calls != 1 {
					t.Fatalf("calls before the turn ends = %d", calls)
				}
				a.checkQuota("fake")
			}
			a.limits.checks.Wait()
			if calls != 2 {
				t.Fatalf("calls = %d", calls)
			}
		})
	}
}

func TestTurnsDuringWarmingShareOneRefreshAndStillWarn(t *testing.T) {
	var out strings.Builder
	queued := false
	a := fakeApp(t, tempStore(t, false), session.History{}, func(a *app, _ string) (string, error) {
		if queued {
			return "reported", nil
		}
		queued = true
		_, err := a.coord.Delegate(session.Request{Harness: "alt", Model: "x", Task: "look", Access: session.AccessRead})
		return "queued", err
	}, func(string, string) (string, error) { return "seen", nil })
	a.setUI(captureUI(&out))
	release := make(chan struct{})
	var mu sync.Mutex
	calls := map[string]int{}
	a.usage = func(ctx context.Context, names []string) []harness.ProviderUsage {
		name := names[0]
		mu.Lock()
		calls[name]++
		first := calls[name] == 1
		mu.Unlock()
		if first {
			select {
			case <-release:
			case <-ctx.Done():
				return nil
			}
			return []harness.ProviderUsage{window(92, time.Time{})}
		}
		select {
		case <-release:
		default:
			t.Errorf("overlapping quota checks for %s", name)
		}
		return []harness.ProviderUsage{window(95, time.Time{})}
	}
	defer a.limits.start(t.Context())()
	a.warmQuota()
	for range 2 {
		queued = false
		if err := a.chat(t.Context(), "go"); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	a.limits.checks.Wait()
	if !maps.Equal(calls, map[string]int{"alt": 2, "fake": 2}) {
		t.Fatalf("checks = %v", calls)
	}
	snapshot := a.limits.quotaSnapshot(time.Now())
	for name := range calls {
		quota := snapshot[name]
		if quota.Remaining["5h"] != 5 || strings.Count(out.String(), "Warning: "+name+" 5h quota") != 1 {
			t.Fatalf("quota for %s = %+v, output %q", name, quota, out.String())
		}
	}
}

func TestDelayedQuotaRefreshAfterModelSwitch(t *testing.T) {
	var out strings.Builder
	a, _ := contextApp(t, tempStore(t, false), &out)
	var status tui.Status
	ui := captureUI(&out)
	ui.Status = func(s tui.Status) { status = s }
	a.setUI(ui)
	a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "next", ModelName: model}, nil
	}
	alt := window(60, time.Time{})
	alt.Provider = "alt"
	a.recordUsage([]harness.ProviderUsage{alt})
	started, release := make(chan struct{}), make(chan struct{})
	a.usage = func(ctx context.Context, _ []string) []harness.ProviderUsage {
		close(started)
		select {
		case <-release:
			return []harness.ProviderUsage{window(20, time.Time{})}
		case <-ctx.Done():
			return nil
		}
	}
	defer a.limits.start(t.Context())()
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	awaitProbe(t, started)
	run(t, a, "/model alt/x")
	close(release)
	a.limits.checks.Wait()
	if left, _ := firstQuota(status); status.Target != "alt/x" || left != 40 {
		t.Fatalf("status after switch = %+v", status)
	}
}

func TestReopenQuotaErrorRefreshes(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	a.conversation.agent.(*harnesstest.Agent).Closed = true
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) { return nil, harness.ErrQuota }
	fake := &quotaFake{}
	a.usage = fake.query
	defer a.limits.start(t.Context())()
	a.checkQuota("fake")
	a.limits.checks.Wait()
	fake.calls = nil
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	a.limits.checks.Wait()
	if !slices.Equal(fake.calls, []string{"fake"}) {
		t.Fatalf("checks after the reopen quota error = %q", fake.calls)
	}
}

func TestQuotaGroupsIncludeCompactReset(t *testing.T) {
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.Local)
	var l limits
	l.record("fake", []harness.UsageGroup{{Windows: []harness.UsageWindow{
		{Label: "5h", ResetsAt: now.Add(3*time.Hour + 4*time.Minute)},
		{Label: "7d", ResetsAt: now.Add(27*time.Hour + 4*time.Minute)},
		{Label: "daily"},
	}}}, now)
	windows := l.quotaGroups("fake", now)[0].Windows
	for i, want := range []struct{ short, full string }{
		{"15:04", "15:04"},
		{"Jan 2", "Jan 2 15:04"},
		{"", ""},
	} {
		if got := windows[i]; got.ResetsShort != want.short || got.Resets != want.full {
			t.Errorf("%s resets = %q / %q, want %q / %q", got.Label, got.ResetsShort, got.Resets, want.short, want.full)
		}
	}
}

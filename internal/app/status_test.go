package app

import (
	"context"
	"github.com/nushey/relay/internal/harness"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/testkit"
	"github.com/nushey/relay/internal/tui"
)

func TestStructuredStatusAndModelsCallback(t *testing.T) {
	store := tempStore(t, false)
	a, _ := pausedPrincipal(t, store)
	var statuses []tui.Status
	var models []string
	a.repo = "demo-repo"
	a.setUI(tui.UI{
		Status: func(s tui.Status) { statuses = append(statuses, s) },
		Models: func(list []string) { models = list },
	})
	a.publishModels()
	if !reflect.DeepEqual(models, []string{"alt/x", "fake/m", "fake/n"}) {
		t.Fatalf("published models = %v", models)
	}
	a.updateStatus()
	if len(statuses) != 1 || statuses[0] != (tui.Status{Target: "fake/m", Repo: "demo-repo", State: "Paused: quota", WorkMode: "code"}) {
		t.Fatalf("status = %+v", statuses)
	}
}

func TestFormatTargetPrecedence(t *testing.T) {
	cases := []struct {
		harness, model, observed, want string
	}{
		{"codex", "req", "obs", "codex/obs"},
		{"codex", "req", "", "codex/req"},
		{"codex", "", "obs", "codex/obs"},
		{"codex", "", "", "codex"},
		{"", "req", "obs", ""},
	}
	for _, tc := range cases {
		if got := formatTarget(tc.harness, tc.model, tc.observed); got != tc.want {
			t.Fatalf("formatTarget(%q, %q, %q) = %q, want %q", tc.harness, tc.model, tc.observed, got, tc.want)
		}
	}
}

func TestBranchRefreshedAfterTurn(t *testing.T) {
	store := tempStore(t, true)
	testkit.Git(t, "checkout", "-b", "initial-branch")
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		testkit.Git(t, "checkout", "-b", "switched-branch")
		return "switched", nil
	}, nil)
	var statuses []tui.Status
	a.setUI(tui.UI{Status: func(s tui.Status) { statuses = append(statuses, s) }})
	a.refreshBranch(t.Context())
	a.updateStatus()
	if len(statuses) == 0 || statuses[len(statuses)-1].Branch != "initial-branch" {
		t.Fatalf("initial status branch = %+v", statuses)
	}
	if err := a.chat(t.Context(), "switch branch"); err != nil {
		t.Fatal(err)
	}
	if got := statuses[len(statuses)-1].Branch; got != "switched-branch" {
		t.Fatalf("post-turn branch = %q, want switched-branch", got)
	}
}

func manualBranchTicks(t *testing.T) (ticks chan time.Time, stopped chan struct{}) {
	t.Helper()
	ticks, stopped = make(chan time.Time), make(chan struct{})
	original := branchTicks
	t.Cleanup(func() { branchTicks = original })
	branchTicks = func() (<-chan time.Time, func()) { return ticks, func() { close(stopped) } }
	return ticks, stopped
}

func expectWatcherStopped(t *testing.T, ticks chan time.Time, stopped chan struct{}) {
	t.Helper()
	select {
	case <-stopped:
	default:
		t.Fatal("tick source not stopped")
	}
	select {
	case ticks <- time.Time{}:
		t.Fatal("watcher still receives ticks")
	default:
	}
}

func TestBranchWatcherPublishesExternalCheckoutOnlyOnChange(t *testing.T) {
	store := tempStore(t, true)
	testkit.Git(t, "checkout", "-b", "initial-branch")
	ticks, stopped := manualBranchTicks(t)
	a := fakeApp(t, store, session.History{}, nil, nil)
	published := make(chan string, 8)
	a.setUI(tui.UI{Status: func(s tui.Status) { published <- s.Branch }})
	a.refreshBranch(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	stop := a.watchBranch(ctx)
	ticks <- time.Time{}
	ticks <- time.Time{}
	testkit.Git(t, "checkout", "-b", "switched-branch")
	ticks <- time.Time{}
	if got := <-published; got != "switched-branch" {
		t.Fatalf("idle branch = %q, want switched-branch", got)
	}
	ticks <- time.Time{}
	cancel()
	stop()
	expectWatcherStopped(t, ticks, stopped)
	if len(published) != 0 {
		t.Fatalf("unchanged branch published %d times", len(published))
	}
}

func TestBranchWatcherNeedsInteractiveRepository(t *testing.T) {
	for name, test := range map[string]struct {
		repository bool
		ui         tui.UI
	}{
		"outside repository": {ui: tui.UI{Status: func(tui.Status) {}}},
		"plain mode":         {repository: true},
	} {
		t.Run(name, func(t *testing.T) {
			a := fakeApp(t, tempStore(t, test.repository), session.History{}, nil, nil)
			a.setUI(test.ui)
			original := branchTicks
			t.Cleanup(func() { branchTicks = original })
			branchTicks = func() (<-chan time.Time, func()) {
				t.Fatal("watcher started")
				return nil, nil
			}
			a.watchBranch(t.Context())()
		})
	}
}

func TestBranchWatchedWhileStartedAppIsIdle(t *testing.T) {
	store := tempStore(t, true)
	ticks, stopped := manualBranchTicks(t)
	switched := make(chan struct{}, 1)
	ui := tui.UI{Status: func(s tui.Status) {
		if s.Branch == "switched-branch" {
			select {
			case switched <- struct{}{}:
			default:
			}
		}
	}}
	a := newApp(store, func(p tui.Prompt) string {
		if p.Kind == tui.Chat {
			testkit.Git(t, "checkout", "-b", "switched-branch")
			ticks <- time.Time{}
			<-switched
		}
		return "/exit"
	}, ui)
	a.discoverAll = func(context.Context) registry.Discovery {
		return registry.Discovery{Models: map[string][]string{"codex": {"m"}}}
	}
	a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "t1", ModelName: model}, nil
	}
	if err := a.start(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	expectWatcherStopped(t, ticks, stopped)
}

func TestStatusPublicationsArriveInOrder(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	a.modes.current = harness.ModeAsk
	var shown []string
	var newer <-chan struct{}
	a.setUI(tui.UI{Status: func(s tui.Status) {
		if s.Mode == "ask" {
			newer = overtake(&a.publishMu, func() {
				a.modes.setState(harness.ModeAuto, "")
				a.updateStatus()
			})
		}
		shown = append(shown, s.Mode)
	}})
	a.updateStatus()
	<-newer
	if !slices.Equal(shown, []string{"ask", "auto"}) {
		t.Fatalf("published modes = %q", shown)
	}
}

func TestStatusFigures(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	agent := a.conversation.agent.(*harnesstest.Agent)
	var status tui.Status
	a.setUI(tui.UI{Status: func(s tui.Status) { status = s }})
	later := time.Now().Add(time.Hour)
	for _, step := range []struct {
		usage          harness.ContextUsage
		used           []float64
		context, quota string
		short          string
		high, low      bool
	}{
		{},
		{usage: harness.ContextUsage{Used: 79, Window: 100}, used: []float64{20, 40}, context: "ctx 79%", quota: "5h 80% wk 60% left", short: "wk 60% left"},
		{usage: harness.ContextUsage{Used: 80, Window: 100}, used: []float64{95, 40}, context: "ctx 80%", quota: "5h 5% wk 60% left", short: "5h 5% left", high: true, low: true},
		{usage: harness.ContextUsage{Used: 12_500}, context: "ctx 12k"},
		{usage: harness.ContextUsage{Used: 400_000}, context: "ctx 400k", high: true},
	} {
		agent.Usage = step.usage
		var windows []harness.UsageWindow
		for i, used := range step.used {
			windows = append(windows, harness.UsageWindow{Label: []string{"5h", "weekly"}[i], UsedPercent: used, ResetsAt: later})
		}
		windows = append(windows, harness.UsageWindow{UsedPercent: 100, ResetsAt: time.Now().Add(-time.Minute)})
		a.limits.record("fake", []harness.UsageGroup{{Windows: windows}}, time.Now())
		a.limits.record("alt", []harness.UsageGroup{{Windows: []harness.UsageWindow{{UsedPercent: 99}}}}, time.Now())
		a.updateStatus()
		if status.Context != step.context || status.Quota != step.quota || status.QuotaShort != step.short || status.ContextHigh != step.high || status.QuotaLow != step.low {
			t.Fatalf("%+v: status = %+v", step, status)
		}
	}
}

func TestStatusNamesQuotaLimits(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var status tui.Status
	a.setUI(tui.UI{Status: func(s tui.Status) { status = s }})
	later, past := time.Now().Add(time.Hour), time.Now().Add(-time.Minute)
	window := func(label string, used float64) harness.UsageWindow {
		return harness.UsageWindow{Label: label, UsedPercent: used, ResetsAt: later}
	}
	group := func(windows ...harness.UsageWindow) harness.UsageGroup {
		return harness.UsageGroup{Windows: windows}
	}
	for name, test := range map[string]struct {
		groups      []harness.UsageGroup
		full, short string
		low         bool
	}{
		"codex":          {groups: []harness.UsageGroup{group(window("5h", 0), window("weekly", 92))}, full: "5h 100% wk 8% left", short: "wk 8% left", low: true},
		"several groups": {groups: []harness.UsageGroup{group(window("5h", 39), window("weekly", 10)), group(window("5h", 25), window("weekly", 13))}, full: "5h 61% wk 87% left", short: "5h 61% left"},
		"tie":            {groups: []harness.UsageGroup{group(window("5h", 50), window("weekly", 50))}, full: "5h 50% wk 50% left", short: "5h 50% left"},
		"5h only":        {groups: []harness.UsageGroup{group(window("5h", 39))}, full: "5h 61% left", short: "5h 61% left"},
		"weekly only":    {groups: []harness.UsageGroup{group(window("weekly", 13))}, full: "wk 87% left", short: "wk 87% left"},
		"neither":        {groups: []harness.UsageGroup{group(window("usage", 20), window("daily", 70))}, full: "daily 30% left", short: "daily 30% left"},
		"no label":       {groups: []harness.UsageGroup{group(window("", 20))}, full: "quota 80% left", short: "quota 80% left"},
		"other higher":   {groups: []harness.UsageGroup{group(window("5h", 39), window("usage", 70))}, full: "5h 61% left", short: "usage 30% left"},
		"other low":      {groups: []harness.UsageGroup{group(window("5h", 39), window("usage", 95))}, full: "usage 5% left", short: "usage 5% left", low: true},
		"expired":        {groups: []harness.UsageGroup{group(harness.UsageWindow{Label: "5h", UsedPercent: 99, ResetsAt: past}, window("weekly", 13))}, full: "wk 87% left", short: "wk 87% left"},
		"all expired":    {groups: []harness.UsageGroup{group(harness.UsageWindow{Label: "5h", UsedPercent: 99, ResetsAt: past})}},
	} {
		a.limits.record("fake", test.groups, time.Now())
		a.updateStatus()
		if status.Quota != test.full || status.QuotaShort != test.short || status.QuotaLow != test.low {
			t.Errorf("%s: status = %+v", name, status)
		}
	}
}

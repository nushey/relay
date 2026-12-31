package app

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nushey/relay/internal/harness"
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
	if len(statuses) != 1 || !reflect.DeepEqual(statuses[0], tui.Status{Target: "fake/m", Repo: "demo-repo", State: "Paused: quota", WorkMode: "code"}) {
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
	resets := formatReset(later, time.Now())
	window := func(label string, left int, low bool) tui.QuotaWindow {
		return tui.QuotaWindow{Label: label, LeftPercent: left, Resets: resets, ResetsShort: formatResetShort(later, time.Now()), Low: low}
	}
	for _, step := range []struct {
		usage   harness.ContextUsage
		used    []float64
		context tui.ContextStatus
		quota   []tui.QuotaWindow
	}{
		{},
		{usage: harness.ContextUsage{Used: 79, Window: 100}, used: []float64{20, 40}, context: tui.ContextStatus{Used: 79, Window: 100}, quota: []tui.QuotaWindow{window("5-hour", 80, false), window("Weekly", 60, false)}},
		{usage: harness.ContextUsage{Used: 80, Window: 100}, used: []float64{90, 89}, context: tui.ContextStatus{Used: 80, Window: 100, High: true}, quota: []tui.QuotaWindow{window("5-hour", 10, true), window("Weekly", 11, false)}},
		{usage: harness.ContextUsage{Used: 12_500}, context: tui.ContextStatus{Used: 12_500}},
		{usage: harness.ContextUsage{Used: 400_000}, context: tui.ContextStatus{Used: 400_000, High: true}},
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
		var quota []tui.QuotaGroup
		if step.quota != nil {
			quota = []tui.QuotaGroup{{Windows: step.quota}}
		}
		if status.Context != step.context || !reflect.DeepEqual(status.Quota, quota) {
			t.Fatalf("%+v: status = %+v", step, status)
		}
	}
}

func TestStatusNamesQuotaGroups(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var status tui.Status
	a.setUI(tui.UI{Status: func(s tui.Status) { status = s }})
	past := time.Now().Add(-time.Minute)
	a.limits.record("fake", []harness.UsageGroup{
		{Name: "Fake", Windows: []harness.UsageWindow{{Label: "daily", UsedPercent: 70}}},
		{Name: "Big models", Windows: []harness.UsageWindow{{UsedPercent: 20}, {Label: "5h", UsedPercent: 99, ResetsAt: past}}},
		{Name: "Spent", Windows: []harness.UsageWindow{{Label: "5h", UsedPercent: 99, ResetsAt: past}}},
	}, time.Now())
	a.updateStatus()
	want := []tui.QuotaGroup{
		{Windows: []tui.QuotaWindow{{Label: "daily", LeftPercent: 30}}},
		{Name: "Big models", Windows: []tui.QuotaWindow{{Label: "Quota", LeftPercent: 80}}},
	}
	if !reflect.DeepEqual(status.Quota, want) {
		t.Fatalf("quota = %+v", status.Quota)
	}
}

func TestStatusListsConfiguredRoutesInRoleOrder(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var status tui.Status
	a.setUI(tui.UI{Status: func(s tui.Status) { status = s }})
	a.coord.SetModelSpecs(modelSpecs(map[string][]harness.ModelSpec{
		"fake": {{ID: "n", DisplayName: "Model N"}},
	}))
	if err := a.routeCommand("research fake/n"); err != nil {
		t.Fatal(err)
	}
	if err := a.saveRoute(session.RouteImplementation, session.Route{Model: "alt/x", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	want := []tui.RouteStatus{{Role: "implementation", Target: "alt/x", Effort: "high"}, {Role: "research", Target: "fake/n", DisplayName: "Model N"}}
	if !reflect.DeepEqual(status.Routes, want) {
		t.Fatalf("routes = %+v", status.Routes)
	}
	if err := a.routeCommand("research -"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(status.Routes, want[:1]) {
		t.Fatalf("routes after clear = %+v", status.Routes)
	}
}

func TestStatusChangesAreTotalledAndCapped(t *testing.T) {
	a := fakeApp(t, tempStore(t, true), session.History{}, nil, nil)
	var status tui.Status
	a.setUI(tui.UI{Status: func(s tui.Status) { status = s }})
	writeFile(t, "base.txt", "changed\nmore\n")
	const limit = 100
	for i := range limit {
		writeFile(t, fmt.Sprintf("new-%02d.txt", i), "one\n")
	}
	a.syncWorkspace(t.Context())
	got := status.Changes
	if got.Files != limit+1 || got.Added != limit+2 || got.Removed != 1 || len(got.Entries) != limit {
		t.Fatalf("changes = %+v", got)
	}
	want := []tui.ChangeItem{{Path: "base.txt", Status: "M", Added: 2, Removed: 1}, {Path: "new-00.txt", Status: "?", Added: 1}}
	if !reflect.DeepEqual(got.Entries[:2], want) {
		t.Fatalf("entries = %+v", got.Entries[:2])
	}
}

func TestWatcherRefreshesChangesEverySecondTick(t *testing.T) {
	store := tempStore(t, true)
	ticks, stopped := manualBranchTicks(t)
	a := fakeApp(t, store, session.History{}, nil, nil)
	published := make(chan tui.Status, 8)
	a.setUI(tui.UI{Status: func(s tui.Status) { published <- s }})
	a.refreshBranch(t.Context())
	writeFile(t, "new.txt", "one\n")
	stop := a.watchBranch(t.Context())
	ticks <- time.Time{}
	ticks <- time.Time{}
	if got := (<-published).Changes; got.Files != 1 {
		t.Fatalf("changes = %+v", got)
	}
	ticks <- time.Time{}
	ticks <- time.Time{}
	ticks <- time.Time{}
	writeFile(t, "other.txt", "two\n")
	ticks <- time.Time{}
	if got := (<-published).Changes; got.Files != 2 {
		t.Fatalf("changes = %+v", got)
	}
	stop()
	expectWatcherStopped(t, ticks, stopped)
	if len(published) != 0 {
		t.Fatalf("unchanged workspace published %d times", len(published))
	}
}

func TestChangesRefreshedByTurnsAndCommands(t *testing.T) {
	for _, command := range []string{"", "/diff", "/base", "/clean", "/new", "/renew", "/resume"} {
		t.Run(command, func(t *testing.T) {
			store := tempStore(t, true)
			testkit.Git(t, "branch", "dev")
			saved := session.History{Harness: "fake", Model: "m", NativeID: "old"}
			if err := store.Save(&saved); err != nil {
				t.Fatal(err)
			}
			a := fakeApp(t, store, session.History{}, func(*app, string) (string, error) { return "done", nil }, nil)
			a.prompter.ask = func(tui.Prompt) string { return saved.ID }
			a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
				return &harnesstest.Agent{NativeID: "next", ModelName: model}, nil
			}
			var status tui.Status
			a.setUI(tui.UI{Status: func(s tui.Status) { status = s }})
			if command == "/renew" {
				if err := a.chat(t.Context(), "go"); err != nil {
					t.Fatal(err)
				}
			}
			writeFile(t, "new.txt", "one\n")
			var err error
			if command == "" {
				err = a.chat(t.Context(), "go")
			} else {
				_, err = a.command(t.Context(), command)
			}
			if err != nil {
				t.Fatal(err)
			}
			if status.Changes.Files != 1 {
				t.Fatalf("changes = %+v", status.Changes)
			}
		})
	}
}

func TestStartupPublishesChanges(t *testing.T) {
	store := tempStore(t, true)
	writeFile(t, "new.txt", "one\n")
	var first *tui.ChangesStatus
	a := newApp(store, func(tui.Prompt) string { return "/exit" }, tui.UI{Status: func(s tui.Status) {
		if first == nil && s.Changes.Files > 0 {
			first = &s.Changes
		}
	}})
	a.discoverAll = func(context.Context) registry.Discovery { return registry.Discovery{} }
	if err := a.start(t.Context(), nil); err == nil {
		t.Fatal("start succeeded without models")
	}
	if first == nil || first.Files != 1 {
		t.Fatalf("changes = %+v", first)
	}
}

func TestStatusChangesMarkUnmeasuredFiles(t *testing.T) {
	a := fakeApp(t, tempStore(t, true), session.History{}, nil, nil)
	var status tui.Status
	a.setUI(tui.UI{Status: func(s tui.Status) { status = s }})
	writeFile(t, "empty.txt", "")
	a.syncWorkspace(t.Context())
	want := []tui.ChangeItem{{Path: "empty.txt", Status: "?"}}
	if status.Changes.Partial || !reflect.DeepEqual(status.Changes.Entries, want) {
		t.Fatalf("changes = %+v", status.Changes)
	}
	writeFile(t, "large.txt", strings.Repeat("x\n", 150<<10))
	a.syncWorkspace(t.Context())
	want = append(want, tui.ChangeItem{Path: "large.txt", Status: "?", Unmeasured: true})
	if !status.Changes.Partial || !reflect.DeepEqual(status.Changes.Entries, want) {
		t.Fatalf("changes = %+v", status.Changes)
	}
	for i := range maxChangeEntries {
		writeFile(t, fmt.Sprintf("a-%02d.txt", i), "one\n")
	}
	a.syncWorkspace(t.Context())
	if !status.Changes.Partial || slices.ContainsFunc(status.Changes.Entries, func(c tui.ChangeItem) bool { return c.Unmeasured }) {
		t.Fatalf("changes beyond the cap = %+v", status.Changes)
	}
}

func TestChangesKeptOnFailureAndClearedOutsideRepository(t *testing.T) {
	a := fakeApp(t, tempStore(t, true), session.History{}, nil, nil)
	a.setUI(tui.UI{Status: func(tui.Status) {}})
	writeFile(t, "new.txt", "one\n")
	if !a.refreshChanges(t.Context(), syncTimeout) {
		t.Fatal("changes not read")
	}
	writeFile(t, "other.txt", "two\n")
	if a.refreshChanges(t.Context(), 0) || a.workTree.Files != 1 {
		t.Fatalf("after timeout = %+v", a.workTree)
	}
	index, err := os.ReadFile(".git/index")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, ".git/index", "broken")
	if a.refreshChanges(t.Context(), syncTimeout) || a.workTree.Files != 1 {
		t.Fatalf("after Git error = %+v", a.workTree)
	}
	writeFile(t, ".git/index", string(index))
	t.Chdir(t.TempDir())
	if !a.refreshChanges(t.Context(), syncTimeout) || a.workTree.Files != 0 {
		t.Fatalf("outside a repository = %+v", a.workTree)
	}
}

func TestStatusQuotaExpiresWhileIdle(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	synctest.Test(t, func(t *testing.T) {
		published := make(chan []tui.QuotaGroup, 8)
		a.setUI(tui.UI{Status: func(s tui.Status) { published <- s.Quota }})
		stop := a.limits.start(t.Context())
		start := time.Now()
		a.limits.record("fake", []harness.UsageGroup{{Windows: []harness.UsageWindow{
			{Label: "weekly", UsedPercent: 20, ResetsAt: start.Add(48 * time.Hour)},
			{Label: "5h", UsedPercent: 99, ResetsAt: start.Add(time.Hour)},
		}}}, start)
		a.updateStatus()
		for i, left := range []int{2, 1} {
			got := <-published
			if len(got) != 1 || len(got[0].Windows) != left {
				t.Fatalf("publication %d = %+v", i, got)
			}
		}
		if waited := time.Since(start); waited != time.Hour {
			t.Fatalf("expired after %v", waited)
		}
		stop()
		time.Sleep(72 * time.Hour)
		if len(published) != 0 {
			t.Fatalf("published after stop: %+v", <-published)
		}
	})
}

func TestTurnShowsActiveRoutesOnJobTransitions(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	a.coord.SetRoutes(map[session.RouteRole]session.Route{
		session.RouteImplementation: {Model: "fake/m"},
		session.RouteResearch:       {Model: "fake/m"},
	})
	var statuses []tui.Status
	a.setUI(tui.UI{Status: func(s tui.Status) { statuses = append(statuses, s) }})
	run := &turnRun{app: a, ctx: t.Context(), turnCtx: t.Context()}
	job := session.Job{ID: "job-1", Harness: "fake", Model: "m", Role: session.RouteResearch}
	for _, tt := range []struct {
		state  session.JobState
		active bool
	}{
		{session.StateQueued, true},
		{session.StateRunning, true},
		{session.StateIntegrating, true},
		{session.StateCompleted, false},
	} {
		job.State = tt.state
		before := len(statuses)
		run.show(job)
		if run.persistErr != nil {
			t.Fatal(run.persistErr)
		}
		if len(statuses) == before {
			t.Fatalf("%s did not publish status", tt.state)
		}
		routes := statuses[len(statuses)-1].Routes
		if len(routes) != 2 || routes[0].Active || routes[1].Active != tt.active {
			t.Errorf("%s routes = %+v, want research active = %t", tt.state, routes, tt.active)
		}
	}
}

func TestDelegationPublishesActiveRouteWhileQueued(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	a.coord.SetRoutes(map[session.RouteRole]session.Route{
		session.RouteResearch: {Model: "fake/m"},
	})
	a.coord.OnQueued = a.showQueuedJob
	a.coord.Hooks = runHooks(func(_ context.Context, _ session.Job, _ string) (string, string, error) {
		return "done", "", nil
	})
	var status tui.Status
	a.setUI(tui.UI{Status: func(s tui.Status) { status = s }})
	run := &turnRun{app: a, ctx: t.Context(), turnCtx: t.Context()}
	delegated := false
	_, err := a.coord.Chat(t.Context(), "go", func(context.Context, string) (string, error) {
		if delegated {
			return "finished", nil
		}
		delegated = true
		job, err := a.coord.Delegate(session.Request{Task: "look", Role: session.RouteResearch, Access: session.AccessRead})
		if err != nil {
			t.Fatal(err)
		}
		if job.State != session.StateQueued || len(status.Routes) != 1 || !status.Routes[0].Active {
			t.Fatalf("queued job = %+v, routes = %+v", job, status.Routes)
		}
		return "queued", nil
	}, run.show)
	if err != nil || run.persistErr != nil || len(status.Routes) != 1 || status.Routes[0].Active {
		t.Fatalf("completed routes = %+v, err = %v, save err = %v", status.Routes, err, run.persistErr)
	}
}

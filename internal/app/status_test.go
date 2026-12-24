package app

import (
	"github.com/nushey/relay/internal/harness"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness/harnesstest"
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
	if len(statuses) != 1 || statuses[0] != (tui.Status{Target: "fake/m", Repo: "demo-repo", State: "Paused: quota"}) {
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
		high, low      bool
	}{
		{},
		{usage: harness.ContextUsage{Used: 79, Window: 100}, used: []float64{20, 40}, context: "ctx 79%", quota: "quota 60% left"},
		{usage: harness.ContextUsage{Used: 80, Window: 100}, used: []float64{95, 40}, context: "ctx 80%", quota: "quota 5% left", high: true, low: true},
		{usage: harness.ContextUsage{Used: 12_500}, context: "ctx 12k"},
		{usage: harness.ContextUsage{Used: 400_000}, context: "ctx 400k", high: true},
	} {
		agent.Usage = step.usage
		var windows []harness.UsageWindow
		for _, used := range step.used {
			windows = append(windows, harness.UsageWindow{UsedPercent: used, ResetsAt: later})
		}
		windows = append(windows, harness.UsageWindow{UsedPercent: 100, ResetsAt: time.Now().Add(-time.Minute)})
		a.limits.record("fake", []harness.UsageGroup{{Windows: windows}}, time.Now())
		a.limits.record("alt", []harness.UsageGroup{{Windows: []harness.UsageWindow{{UsedPercent: 99}}}}, time.Now())
		a.updateStatus()
		if status.Context != step.context || status.Quota != step.quota || status.ContextHigh != step.high || status.QuotaLow != step.low {
			t.Fatalf("%+v: status = %+v", step, status)
		}
	}
}

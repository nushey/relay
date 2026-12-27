package app

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func savedRoutes(t *testing.T, store *session.Store) map[session.RouteRole]session.Route {
	t.Helper()
	reopened, err := session.OpenStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	routes, err := reopened.Routes()
	if err != nil {
		t.Fatal(err)
	}
	return routes
}

func (r *effortRun) expectRoutes(t *testing.T, want map[session.RouteRole]session.Route) {
	t.Helper()
	if got := savedRoutes(t, r.store); !maps.Equal(got, want) {
		t.Fatalf("saved routes = %+v, want %+v\n%s", got, want, r.output.String())
	}
	if got := r.coord.Routes(); !maps.Equal(got, want) {
		t.Fatalf("live routes = %+v, want %+v", got, want)
	}
}

func (r *effortRun) expectPrompts(t *testing.T, titles ...string) {
	t.Helper()
	var got []string
	for _, p := range r.prompts {
		if p.Kind != tui.Select {
			t.Fatalf("prompt = %+v", p)
		}
		got = append(got, p.Text)
	}
	if !reflect.DeepEqual(got, titles) {
		t.Fatalf("prompts = %q, want %q", got, titles)
	}
}

func TestRoutePickerSetsAndClearsRoutes(t *testing.T) {
	r := effortApp(t, session.History{Effort: "low"})
	before := r.conversation.snapshot()
	agent := r.agent()

	r.exec(t, "/route", "implementation", "fake/m", "high")
	r.expectPrompts(t, "Route · Select role", "Route · implementation", "Effort · fake/m")
	wantRoles := []tui.SelectOption{
		{Label: "implementation · not set", Value: "implementation"},
		{Label: "code-review · not set", Value: "code-review"},
		{Label: "acceptance-review · not set", Value: "acceptance-review"},
		{Label: "research · not set", Value: "research"},
	}
	wantModels := []tui.SelectOption{{Label: "alt/x", Value: "alt/x"}, {Label: "fake/m", Value: "fake/m"}, {Label: "fake/n", Value: "fake/n"}}
	if !reflect.DeepEqual(r.prompts[0].Options, wantRoles) || !reflect.DeepEqual(r.prompts[1].Options, wantModels) {
		t.Fatalf("options = %+v / %+v", r.prompts[0].Options, r.prompts[1].Options)
	}
	if !strings.Contains(r.output.String(), "Route · implementation · fake/m (high)") {
		t.Fatal(r.output.String())
	}

	r.exec(t, "/route", "code-review", "fake/n")
	r.expectPrompts(t, "Route · Select role", "Route · code-review")
	if !strings.Contains(r.output.String(), "Route · code-review · fake/n") {
		t.Fatal(r.output.String())
	}
	both := map[session.RouteRole]session.Route{
		session.RouteImplementation: {Model: "fake/m", Effort: "high"},
		session.RouteCodeReview:     {Model: "fake/n"},
	}
	r.expectRoutes(t, both)

	r.exec(t, "/route", "implementation", "fake/m", "high")
	wantModels = []tui.SelectOption{{Label: "(clear route)", Value: "-"}, {Label: "alt/x", Value: "alt/x"}, {Label: "fake/m", Value: "fake/m", Active: true}, {Label: "fake/n", Value: "fake/n"}}
	if r.prompts[0].Options[0].Label != "implementation · fake/m (high)" || !reflect.DeepEqual(r.prompts[1].Options, wantModels) {
		t.Fatalf("options = %+v / %+v", r.prompts[0].Options, r.prompts[1].Options)
	}
	if options := r.prompts[2].Options; !options[2].Active {
		t.Fatalf("saved effort not active: %+v", options)
	}

	for _, answers := range [][]string{nil, {"implementation"}, {"implementation", "alt/x"}} {
		r.exec(t, "/route", answers...)
		if len(r.prompts) != len(answers)+1 || r.output.Len() != 0 {
			t.Fatal(r.prompts, r.output.String())
		}
		r.expectRoutes(t, both)
	}

	r.exec(t, "/route", "implementation", "-")
	if !strings.Contains(r.output.String(), "Route · implementation cleared.") {
		t.Fatal(r.output.String())
	}
	r.expectRoutes(t, map[session.RouteRole]session.Route{session.RouteCodeReview: {Model: "fake/n"}})

	if after := r.conversation.snapshot(); !reflect.DeepEqual(after, before) || r.agent() != agent || agent.Closed || len(r.opened) != 0 {
		t.Fatal(after, before, agent.Closed, r.opened)
	}
}

func TestRoutePickerShowsUnavailableTarget(t *testing.T) {
	r := effortApp(t, session.History{})
	if _, err := r.store.UpdateRoute(session.RouteResearch, session.Route{Model: "claude/sonnet"}); err != nil {
		t.Fatal(err)
	}
	r.exec(t, "/route")
	if got := r.prompts[0].Options[3].Label; got != "research · claude/sonnet (unavailable)" {
		t.Fatal(got)
	}
}

func TestRouteArguments(t *testing.T) {
	r := effortApp(t, session.History{})

	r.exec(t, "/route research", "alt/x", "max")
	r.expectPrompts(t, "Route · research", "Effort · alt/x")
	r.expectRoutes(t, map[session.RouteRole]session.Route{session.RouteResearch: {Model: "alt/x", Effort: "max"}})

	r.exec(t, "/route research fake/m", "low")
	r.expectPrompts(t, "Effort · fake/m")
	r.expectRoutes(t, map[session.RouteRole]session.Route{session.RouteResearch: {Model: "fake/m", Effort: "low"}})

	r.exec(t, "/route research ex min")
	r.expectPrompts(t)
	want := map[session.RouteRole]session.Route{session.RouteResearch: {Model: "alt/ex", Effort: "min"}}
	r.expectRoutes(t, want)

	for text, message := range map[string]string{
		"/route review":                  "unknown role",
		"/route research fake/zzz":       "target unavailable",
		"/route research fake/m max":     "unsupported effort",
		"/route research fake/n low":     "does not support effort",
		"/route research - low":          "target unavailable",
		"/route research fake/m low now": "usage: /route",
	} {
		r.prompts = nil
		if handled, err := r.command(t.Context(), text); !handled || err == nil || !strings.Contains(err.Error(), message) {
			t.Fatalf("%q = %v, %v", text, handled, err)
		}
		r.expectPrompts(t)
		r.expectRoutes(t, want)
	}

	r.coord = session.New(map[string][]string{"fake": {"m"}, "alt": {"m"}})
	r.coord.SetRoutes(want)
	if _, err := r.command(t.Context(), "/route research m"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatal(err)
	}
	r.expectRoutes(t, want)

	r.exec(t, "/route research -")
	r.expectPrompts(t)
	r.expectRoutes(t, nil)
}

func TestRouteUpdatesApplyToNextDelegation(t *testing.T) {
	r := effortApp(t, session.History{})
	r.coord.Hooks = runHooks(func(context.Context, session.Job, string) (string, string, error) { return "done", "", nil })
	var got []session.Job
	if _, err := r.coord.Chat(t.Context(), "go", func(context.Context, string) (string, error) {
		if got != nil {
			return "reported", nil
		}
		for _, args := range []string{"implementation fake/m high", "implementation alt/x max"} {
			if err := r.routeCommand(args); err != nil {
				return "", err
			}
			job, err := r.coord.Delegate(session.Request{Role: session.RouteImplementation, Task: "build", Access: session.AccessRead})
			if err != nil {
				return "", err
			}
			got = append(got, job)
		}
		return "queued", nil
	}, func(session.Job) {}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Model != "m" || got[0].Effort != "high" || got[1].Harness != "alt" || got[1].Effort != "max" {
		t.Fatalf("jobs = %+v", got)
	}
}

func TestStartupLoadsRoutesAndWiresRuntime(t *testing.T) {
	routes := map[session.RouteRole]session.Route{session.RouteCodeReview: {Model: "fake/m", Effort: "high"}}
	for _, c := range []struct {
		name    string
		corrupt bool
		command string
		after   map[session.RouteRole]session.Route
	}{
		{name: "saved"},
		{"corrupt then set", true, "research fake/m high", map[session.RouteRole]session.Route{session.RouteResearch: {Model: "fake/m", Effort: "high"}}},
		{"corrupt then clear", true, "research -", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := tempStore(t, false)
			if _, err := store.UpdateRoute(session.RouteCodeReview, routes[session.RouteCodeReview]); err != nil {
				t.Fatal(err)
			}
			var path string
			if c.corrupt {
				config, err := os.UserConfigDir()
				if err != nil {
					t.Fatal(err)
				}
				matches, err := filepath.Glob(filepath.Join(config, "*", "routes.json"))
				if err != nil || len(matches) != 1 {
					t.Fatal(matches, err)
				}
				path = matches[0]
				if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var out strings.Builder
			a := newApp(store, func(tui.Prompt) string { return "" }, captureUI(&out))
			a.discoverAll = func(context.Context) registry.Discovery {
				return registry.Discovery{Models: map[string][]string{"fake": {"m"}}, Specs: map[string][]harness.ModelSpec{"fake": effortSpecs["fake"][:1]}}
			}
			if found, err := a.discover(t.Context()); !found || err != nil {
				t.Fatal(found, err)
			}
			want := routes
			if c.corrupt {
				want = nil
			}
			if got := a.coord.Routes(); !maps.Equal(got, want) {
				t.Fatalf("routes = %+v", got)
			}
			if warned := strings.Contains(out.String(), "Warning: could not read saved routes: "); warned != c.corrupt {
				t.Fatal(out.String())
			}
			a.conversation.load(session.History{Harness: "fake", Model: "requested", Observed: "m", Effort: "low"})
			a.limits.keep("fake", window(100, time.Time{}).Groups)
			catalog := a.coord.Catalog()
			if catalog.Active != (session.ActiveTarget{Harness: "fake", Model: "m", Effort: "low"}) || !catalog.Quota["fake"].Exhausted {
				t.Fatalf("catalog = %+v", catalog)
			}
			if !c.corrupt {
				return
			}
			if untouched, err := os.ReadFile(path); err != nil || string(untouched) != "{" {
				t.Fatal(string(untouched), err)
			}
			if err := a.routeCommand(c.command); err != nil {
				t.Fatal(err)
			}
			if got := savedRoutes(t, store); !maps.Equal(got, c.after) || !maps.Equal(a.coord.Routes(), c.after) {
				t.Fatalf("saved = %+v, live = %+v", got, a.coord.Routes())
			}
			if backup, err := os.ReadFile(path + ".corrupt"); err != nil || string(backup) != "{" {
				t.Fatal(string(backup), err)
			}
		})
	}
}

func TestInstructionsExplainRouting(t *testing.T) {
	for _, want := range []string{
		"configured routes", "pass role (implementation, code-review, acceptance-review, research)",
		"it overrides configured routes", "quota-exhausted",
	} {
		if !strings.Contains(instructions, want) {
			t.Fatalf("instructions missing %q", want)
		}
	}
}

func TestRouteEditsFromTwoInstancesBothSurvive(t *testing.T) {
	first := effortApp(t, session.History{})
	second := effortApp(t, session.History{})
	first.store = second.store
	first.app.store = second.store

	first.exec(t, "/route implementation fake/n")
	second.exec(t, "/route research fake/n")

	second.expectRoutes(t, map[session.RouteRole]session.Route{
		session.RouteImplementation: {Model: "fake/n"},
		session.RouteResearch:       {Model: "fake/n"},
	})
	first.exec(t, "/route")
	if got := first.prompts[0].Options[3].Label; got != "research · fake/n" {
		t.Fatal(got)
	}
}

func TestCancelledRoutePickerAppliesSavedRoutes(t *testing.T) {
	first := effortApp(t, session.History{})
	second := effortApp(t, session.History{})
	first.store = second.store
	first.app.store = second.store

	second.exec(t, "/route research fake/n")
	first.exec(t, "/route")

	want := session.Route{Model: "fake/n"}
	first.expectRoutes(t, map[session.RouteRole]session.Route{session.RouteResearch: want})
	if got := first.coord.Catalog().Routes[session.RouteResearch]; got.Route != want || !got.Available {
		t.Fatalf("catalog route = %+v", got)
	}
}

func TestRoutePickerShowsUnsupportedEffort(t *testing.T) {
	r := effortApp(t, session.History{})
	if _, err := r.store.UpdateRoute(session.RouteResearch, session.Route{Model: "fake/m", Effort: "removed"}); err != nil {
		t.Fatal(err)
	}
	r.exec(t, "/route")
	if got := r.prompts[0].Options[3].Label; got != "research · fake/m (removed) (effort unsupported, using default)" {
		t.Fatal(got)
	}
}

func TestDroppedRouteEffortWarnsWhenTheJobRuns(t *testing.T) {
	queued := false
	a := fakeApp(t, tempStore(t, false), session.History{}, func(a *app, _ string) (string, error) {
		if queued {
			return "reported", nil
		}
		queued = true
		_, err := a.coord.Delegate(session.Request{Role: session.RouteResearch, Task: "look", Access: session.AccessRead})
		return "queued", err
	}, func(string, string) (string, error) { return "seen", nil })
	a.coord.SetRoutes(map[session.RouteRole]session.Route{session.RouteResearch: {Model: "alt/x", Effort: "removed"}})
	var out strings.Builder
	a.setUI(captureUI(&out))
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out.String(), `Warning: effort "removed" is not supported by alt/x`); got != 1 {
		t.Fatalf("warnings = %d\n%s", got, out.String())
	}
}

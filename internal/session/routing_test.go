package session

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResolveAndTargets(t *testing.T) {
	c := New(map[string][]string{"a": {"one", "two"}, "b": {"three", "one"}})
	for _, test := range []struct {
		in   Request
		want string
	}{
		{Request{Harness: "a", Model: "two"}, "a/two"},
		{Request{Model: "three"}, "b/three"},
		{Request{}, ""},
		{Request{Model: "missing"}, ""},
		{Request{Model: "one"}, ""},
	} {
		name, model, _, err := c.resolve(test.in)
		if (test.want == "") != (err != nil) || err == nil && name+"/"+model != test.want {
			t.Fatal(test, err, name, model)
		}
	}
	if name, model, err := c.Target("three"); err != nil || name != "b" || model != "three" {
		t.Fatal(name, model, err)
	}
	if _, _, err := c.Target("one"); err == nil {
		t.Fatal("ambiguous bare model accepted")
	}
}

func TestAliasesStayValidWithoutBeingListed(t *testing.T) {
	c := New(map[string][]string{"a": {"model-one"}, "b": {"two"}})
	c.Aliases = map[string][]string{"a": {"one"}}
	for _, value := range []string{"one", "a/one"} {
		if name, model, err := c.Target(value); err != nil || name != "a" || model != "one" {
			t.Fatal(value, name, model, err)
		}
	}
	if name, model, _, err := c.resolve(Request{Model: "one"}); err != nil || name != "a" || model != "one" {
		t.Fatal(name, model, err)
	}
	if name, model, _, err := c.resolve(Request{Harness: "a", Model: "one"}); err != nil || name != "a" || model != "one" {
		t.Fatal(name, model, err)
	}
	if len(c.Models()["a"]) != 1 || c.Available("b", "one") {
		t.Fatal(c.Models())
	}
}

func TestEffortCatalog(t *testing.T) {
	c := New(map[string][]string{"a": {"model-one", "plain"}})
	c.SetModelSpecs(map[string][]ModelSpec{"a": {
		{ID: "model-one", Aliases: []string{"one", "plain"}, Effort: EffortSpec{Levels: []string{"low", "high"}, Default: "low"}},
		{ID: "plain"},
	}})
	for _, model := range []string{"model-one", "one"} {
		spec := c.Efforts("a", model)
		if !slices.Equal(spec.Levels, []string{"low", "high"}) || spec.Default != "low" {
			t.Fatal(model, spec)
		}
		spec.Levels[0] = "changed"
		if c.Efforts("a", model).Levels[0] != "low" {
			t.Fatal("catalog levels shared with caller")
		}
	}
	for _, test := range []struct {
		name, model, effort, want string
	}{
		{"a", "one", "", ""},
		{"a", "one", "high", ""},
		{"b", "missing", "", ""},
		{"a", "one", "max", `unsupported effort "max" for a/one; supported: low, high`},
		{"a", "plain", "low", "a/plain does not support effort; omit it"},
		{"b", "one", "low", "b/one does not support effort; omit it"},
	} {
		err := c.ValidateEffort(test.name, test.model, test.effort)
		if (test.want == "") != (err == nil) || err != nil && err.Error() != test.want {
			t.Fatal(test, err)
		}
	}
}

func TestCatalog(t *testing.T) {
	c := New(map[string][]string{"a": {"one", "plain"}, "b": {"two"}})
	c.SetModelSpecs(map[string][]ModelSpec{
		"a": {{ID: "one", Aliases: []string{"o"}, Effort: EffortSpec{Levels: []string{"low"}, Default: "low"}}, {ID: "plain"}},
		"b": {{ID: "two"}},
	})
	c.Runtime = func() RuntimeState {
		c.Snapshot()
		return RuntimeState{
			Active: ActiveTarget{Harness: "a", Model: "one", Effort: "low"},
			Quota: map[string]Quota{
				"a": {Remaining: map[string]int{"5h": 40}},
				"b": {Exhausted: true, ResetsAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
			},
		}
	}
	c.SetRoutes(map[RouteRole]Route{
		RouteImplementation: {Model: "a/one", Effort: "low"},
		RouteCodeReview:     {Model: "b/two"},
		RouteResearch:       {Model: "gone/model"},
	})
	raw, err := json.Marshal(c.Catalog())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"models":{"a":["one","plain"],"b":["two"]},` +
		`"efforts":{"a":{"one":{"levels":["low"],"default":"low"}}},` +
		`"active":{"harness":"a","model":"one","effort":"low"},` +
		`"quota":{"a":{"remaining":{"5h":40},"exhausted":false},"b":{"exhausted":true,"resets_at":"2027-01-01T00:00:00Z"}},` +
		`"routes":{"code-review":{"model":"b/two","available":true,"exhausted":true},` +
		`"implementation":{"model":"a/one","effort":"low","available":true,"exhausted":false},` +
		`"research":{"model":"gone/model","available":false,"exhausted":false}}}`
	if string(raw) != want {
		t.Fatal(string(raw))
	}
	empty, err := json.Marshal(New(nil).Catalog())
	if err != nil || strings.Contains(string(empty), `"quota":null`) || strings.Contains(string(empty), `"routes":null`) {
		t.Fatal(string(empty), err)
	}
}

func TestRejectionSeparatesUnverifiedAlternatives(t *testing.T) {
	c := New(map[string][]string{"full": {"m"}, "healthy": {"m"}, "mixed": {"m"}, "scoped": {"m"}, "unknown": {"m"}, "zero": {"m"}})
	err := c.rejection(errUnavailable, map[string]Quota{
		"full":    {Exhausted: true},
		"healthy": {Remaining: map[string]int{"5h": 1}},
		"mixed":   {Remaining: map[string]int{"5h": 80}, Groups: map[string]map[string]int{"Codex Spark": {"5h": 0}}},
		"scoped":  {Groups: map[string]map[string]int{"Gemini": {"5h": 80}}},
		"zero":    {Remaining: map[string]int{"5h": 0}},
	})
	want := "confirmed healthy alternatives: healthy/m; other available alternatives (quota unverified): mixed/m, scoped/m, unknown/m, zero/m."
	if !strings.Contains(err.Error(), want) {
		t.Fatal(err)
	}
}

func TestDisplayNameIndexesModelIDsAndAliases(t *testing.T) {
	c := New(nil)
	c.SetModelSpecs(map[string][]ModelSpec{
		"a": {
			{ID: "one", Aliases: []string{"short", "two"}, DisplayName: "Model One"},
			{ID: "two", DisplayName: "Model Two"},
			{ID: "plain", Aliases: []string{"plain-alias"}},
		},
		"b": {{ID: "one", DisplayName: "Other Model"}},
	})
	for _, tt := range []struct{ harness, model, want string }{
		{"a", "one", "Model One"},
		{"a", "short", "Model One"},
		{"a", "two", "Model Two"},
		{"a", "plain", ""},
		{"a", "plain-alias", ""},
		{"a", "unknown", ""},
		{"b", "one", "Other Model"},
		{"missing", "one", ""},
	} {
		if got := c.DisplayName(tt.harness, tt.model); got != tt.want {
			t.Errorf("DisplayName(%q, %q) = %q, want %q", tt.harness, tt.model, got, tt.want)
		}
	}
	c.SetModelSpecs(nil)
	if got := c.DisplayName("a", "short"); got != "" {
		t.Fatalf("removed alias display name = %q", got)
	}
}

package session

import (
	"slices"
	"testing"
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
		name, model, err := c.resolve(test.in)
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
	if name, model, err := c.resolve(Request{Model: "one"}); err != nil || name != "a" || model != "one" {
		t.Fatal(name, model, err)
	}
	if name, model, err := c.resolve(Request{Harness: "a", Model: "one"}); err != nil || name != "a" || model != "one" {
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

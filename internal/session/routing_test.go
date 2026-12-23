package session

import (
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

package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/session"
)

func TestUnknownCommandsAreReported(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	for text, want := range map[string]string{
		"/modle x":      "unknown command /modle. Did you mean /model? See /help",
		"/jbos\nsecond": "unknown command /jbos. Did you mean /jobs? See /help",
		"/zzzzzzzz":     "unknown command /zzzzzzzz. See /help",
	} {
		if handled, err := a.command(t.Context(), text); !handled || err == nil || err.Error() != want {
			t.Fatalf("%q = %v, %v", text, handled, err)
		}
	}
	for _, text := range []string{"/usr/bin/x fails", "/notes.txt is wrong", "/retry"} {
		if handled, err := a.command(t.Context(), text); handled || err != nil {
			t.Fatalf("%q = %v, %v", text, handled, err)
		}
	}
}

func TestCommandHintsMatchAndAreSorted(t *testing.T) {
	var names []string
	for _, h := range commandHints {
		names = append(names, h.Name)
		if h.Description == "" {
			t.Fatalf("command hint %q missing description", h.Name)
		}
		if !strings.Contains(help, h.Name) {
			t.Fatalf("command hint %q missing from help text", h.Name)
		}
	}
	for _, name := range []string{"/base", "/diff", "/mcp", "/mode", "/permission", "/renew"} {
		if !slices.Contains(names, name) {
			t.Fatalf("%s missing from command hints", name)
		}
	}
	if len(names) == 0 {
		t.Fatal("commandHints is empty")
	}
	if !slices.IsSorted(names) {
		t.Fatalf("commandHints not sorted: %v", names)
	}
	if len(slices.Compact(slices.Clone(names))) != len(names) {
		t.Fatalf("commandHints contains duplicate names: %v", names)
	}
}

func TestRecoverWithoutAPause(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var out strings.Builder
	a.setUI(captureUI(&out))
	if handled, err := a.command(t.Context(), "/recover"); !handled || err != nil || !strings.Contains(out.String(), "Nothing is paused.") {
		t.Fatal(handled, err, out.String())
	}
}

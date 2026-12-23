package app

import (
	"os"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/testkit"
)

func TestDiffInsideAndOutsideRepository(t *testing.T) {
	store := tempStore(t, true)
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		if err := os.WriteFile("base.txt", []byte("changed in turn\n"), 0600); err != nil {
			t.Fatal(err)
		}
		testkit.Git(t, "commit", "-am", "turn commit")
		return "done", nil
	}, nil)
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	a.setUI(captureUI(&output))
	if _, err := a.command(t.Context(), "/diff"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Current state", "Changes during the last turn", "turn commit", "+changed in turn"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("missing %q:\n%s", want, output.String())
		}
	}

	outside := tempStore(t, false)
	b := fakeApp(t, outside, session.History{}, nil, nil)
	output.Reset()
	b.setUI(captureUI(&output))
	if handled, err := b.command(t.Context(), "/diff"); !handled || err != nil || !strings.Contains(output.String(), "Not a Git repository") {
		t.Fatalf("outside /diff = %v, %v, %q", handled, err, output.String())
	}
}

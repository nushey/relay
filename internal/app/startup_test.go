package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestStartupDefaultResolution(t *testing.T) {
	newApp := func(t *testing.T, store *session.Store, models map[string][]string, out *strings.Builder) *app {
		t.Helper()
		return &app{
			store: store,
			coord: session.New(models),
			ui:    captureUI(out),
		}
	}

	t.Run("uses saved default", func(t *testing.T) {
		store := tempStore(t, false)
		if err := store.SaveDefaultModel("claude/sonnet"); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		a := newApp(t, store, map[string][]string{"codex": {"gpt"}, "claude": {"sonnet"}}, &out)
		a.resolveStartupTarget("")
		if a.conversation.history.Harness != "claude" || a.conversation.history.Model != "sonnet" || a.defaultTarget != "claude/sonnet" || out.Len() != 0 {
			t.Fatalf("got harness=%q model=%q default=%q out=%q", a.conversation.history.Harness, a.conversation.history.Model, a.defaultTarget, out.String())
		}
	})

	t.Run("explicit arg overrides default", func(t *testing.T) {
		store := tempStore(t, false)
		if err := store.SaveDefaultModel("claude/sonnet"); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		a := newApp(t, store, map[string][]string{"codex": {"gpt"}, "claude": {"sonnet"}, "agy": {"flash"}}, &out)
		a.resolveStartupTarget("agy/flash")
		if a.conversation.history.Harness != "agy" || a.conversation.history.Model != "flash" || a.defaultTarget != "claude/sonnet" {
			t.Fatalf("got harness=%q model=%q default=%q", a.conversation.history.Harness, a.conversation.history.Model, a.defaultTarget)
		}
	})

	t.Run("unavailable default warns and falls back", func(t *testing.T) {
		store := tempStore(t, false)
		if err := store.SaveDefaultModel("claude/removed"); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		a := newApp(t, store, map[string][]string{"agy": {"flash"}, "codex": {"gpt"}}, &out)
		a.resolveStartupTarget("")
		if a.conversation.history.Harness != "codex" || a.conversation.history.Model != "" {
			t.Fatalf("expected fallback to codex, got %q/%q", a.conversation.history.Harness, a.conversation.history.Model)
		}
		if !strings.Contains(out.String(), "Warning: default model claude/removed unavailable") {
			t.Fatalf("expected unavailable warning, got %q", out.String())
		}
	})

	t.Run("corrupt defaults.json warns and falls back", func(t *testing.T) {
		store := tempStore(t, false)
		configDir, err := os.UserConfigDir()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(configDir, "relay", "defaults.json"), []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		a := newApp(t, store, map[string][]string{"claude": {"sonnet"}}, &out)
		a.resolveStartupTarget("")
		if a.conversation.history.Harness != "claude" || a.defaultTarget != "" {
			t.Fatalf("got harness=%q default=%q", a.conversation.history.Harness, a.defaultTarget)
		}
		if !strings.Contains(out.String(), "Warning: could not read saved default model") {
			t.Fatalf("expected corrupt warning, got %q", out.String())
		}
	})

	t.Run("legacy role-map defaults.json treated as unset", func(t *testing.T) {
		store := tempStore(t, false)
		configDir, err := os.UserConfigDir()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(configDir, "relay", "defaults.json"), []byte(`{"review":"alt/x","*":"codex/gpt"}`), 0600); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		a := newApp(t, store, map[string][]string{"codex": {"gpt"}, "claude": {"sonnet"}}, &out)
		a.resolveStartupTarget("")
		if a.conversation.history.Harness != "codex" || a.defaultTarget != "" || out.Len() != 0 {
			t.Fatalf("got harness=%q default=%q out=%q", a.conversation.history.Harness, a.defaultTarget, out.String())
		}
	})

	t.Run("resumed session keeps its own target", func(t *testing.T) {
		store := tempStore(t, false)
		if err := store.SaveDefaultModel("claude/sonnet"); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		a := newApp(t, store, map[string][]string{"codex": {"gpt"}, "claude": {"sonnet"}}, &out)
		a.conversation.history = session.History{ID: "saved-1", Harness: "codex", Model: "gpt"}
		a.resolveStartupTarget("")
		if a.conversation.history.Harness != "codex" || a.conversation.history.Model != "gpt" || out.Len() != 0 {
			t.Fatalf("resumed target overwritten: %+v out=%q", a.conversation.history, out.String())
		}
	})
}

func TestRunReleasesLockAfterStartupErrors(t *testing.T) {
	store := tempStore(t, false)
	for want, args := range map[string][]string{
		"usage: relay [resume | CLI/model]": {"resume", "extra"},
		"no saved sessions in this project": {"resume"},
	} {
		err := Run(t.Context(), args, func(tui.Prompt) string { return "" }, tui.UI{})
		if err == nil || err.Error() != want {
			t.Fatalf("Run(%q) = %v, want %q", args, err, want)
		}
		release, err := store.Lock()
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
}

func TestConverseContinuesAfterCommandErrors(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, func(*app, string) (string, error) { return "answered", nil }, nil)
	var output strings.Builder
	a.setUI(captureUI(&output))
	inputs := []string{"/modle", "", " hello ", "/exit now", "unread"}
	a.prompter.ask = func(tui.Prompt) string {
		text := inputs[0]
		inputs = inputs[1:]
		if text == "/exit now" {
			a.conversation.close()
		}
		return text
	}
	if err := a.converse(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 1 || !strings.Contains(output.String(), "unknown command /modle") || count(a.conversation.history.Entries, "answered") != 1 {
		t.Fatalf("unread = %q, output = %q", inputs, output.String())
	}
	inputs = []string{"hello", "/exit"}
	if err := a.converse(t.Context()); err != nil || !strings.Contains(output.String(), "Use /model CLI/model") {
		t.Fatal(err, output.String())
	}
}

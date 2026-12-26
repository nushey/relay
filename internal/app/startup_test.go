package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/registry"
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

func TestOpenSessionInteractiveQuietOnlyForFreshSession(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: resume, ModelName: model}, nil
	}

	var output strings.Builder
	a.setUI(tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(tui.Status) {},
	})
	a.openSession(t.Context())
	if output.Len() != 0 {
		t.Fatalf("fresh interactive openSession emitted %q, want empty", output.String())
	}

	a.conversation.load(session.History{ID: "saved-1", Harness: "fake", Model: "m", NativeID: "native-1"})
	a.openSession(t.Context())
	if !strings.Contains(output.String(), "Orchestrator · fake · requested m · observed m") {
		t.Fatalf("resumed interactive openSession missing announcement: %q", output.String())
	}

	output.Reset()
	a.conversation.load(session.History{Harness: "fake", Model: "m"})
	a.setUI(captureUI(&output))
	a.openSession(t.Context())
	if !strings.Contains(output.String(), "Orchestrator · fake · requested m · observed m") {
		t.Fatalf("fresh plain openSession missing announcement: %q", output.String())
	}
}

func TestStartLoadingAndOutputModes(t *testing.T) {
	t.Run("interactive fresh start defers warnings until open finishes", func(t *testing.T) {
		store := tempStore(t, false)
		var out strings.Builder
		var status tui.Status
		var loadingAtDiscover, loadingAtOpen, loadingAtChat string
		var outputAtOpen string
		ask := func(p tui.Prompt) string {
			if p.Kind == tui.Chat {
				loadingAtChat = status.Loading
				return "/exit"
			}
			return ""
		}
		ui := tui.UI{
			Emit:   captureUI(&out).Emit,
			Status: func(s tui.Status) { status = s },
		}
		a := newApp(store, ask, ui)
		a.discoverAll = func(context.Context) registry.Discovery {
			loadingAtDiscover = status.Loading
			return registry.Discovery{
				Models:      map[string][]string{"codex": {"m"}},
				Unavailable: map[string]string{"agy": "not installed"},
			}
		}
		a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
			loadingAtOpen = status.Loading
			outputAtOpen = out.String()
			return &harnesstest.Agent{NativeID: "t1", ModelName: model}, nil
		}
		if err := a.start(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		if loadingAtDiscover != "Discovering models…" || loadingAtOpen != "Starting session…" || loadingAtChat != "" {
			t.Fatalf("loading states: discover=%q open=%q chat=%q", loadingAtDiscover, loadingAtOpen, loadingAtChat)
		}
		if outputAtOpen != "" {
			t.Fatalf("warnings emitted before open finished: %q", outputAtOpen)
		}
		if !strings.Contains(out.String(), "agy unavailable · not installed") {
			t.Fatalf("deferred warning missing after setup: %q", out.String())
		}
		for _, unwanted := range []string{"Discovering sessions and models", "Orchestrator ·", "/models · /model"} {
			if strings.Contains(out.String(), unwanted) {
				t.Fatalf("interactive startup emitted boilerplate %q in %q", unwanted, out.String())
			}
		}
	})

	t.Run("interactive clean start leaves transcript empty for welcome screen", func(t *testing.T) {
		store := tempStore(t, false)
		var out strings.Builder
		ask := func(tui.Prompt) string { return "/exit" }
		ui := tui.UI{
			Emit:   captureUI(&out).Emit,
			Status: func(tui.Status) {},
		}
		a := newApp(store, ask, ui)
		a.discoverAll = func(context.Context) registry.Discovery {
			return registry.Discovery{Models: map[string][]string{"codex": {"m"}}}
		}
		a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
			return &harnesstest.Agent{NativeID: "t1", ModelName: model}, nil
		}
		if err := a.start(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		if out.Len() != 0 {
			t.Fatalf("clean interactive startup emitted %q, want empty", out.String())
		}
	})

	t.Run("interactive resume replays history before discovery", func(t *testing.T) {
		store := tempStore(t, false)
		saved := session.History{
			Harness:  "codex",
			Model:    "m",
			NativeID: "native-1",
			Entries:  []session.Entry{{Role: session.RoleUser, Text: "earlier message"}},
		}
		if err := store.Save(&saved); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		var status tui.Status
		var outputAtDiscover, loadingAtDiscover, loadingAtOpen, loadingAtChat string
		ask := func(p tui.Prompt) string {
			if p.Kind == tui.Select {
				return saved.ID
			}
			loadingAtChat = status.Loading
			return "/exit"
		}
		ui := tui.UI{
			Emit:   captureUI(&out).Emit,
			Status: func(s tui.Status) { status = s },
		}
		a := newApp(store, ask, ui)
		a.discoverAll = func(context.Context) registry.Discovery {
			outputAtDiscover = out.String()
			loadingAtDiscover = status.Loading
			return registry.Discovery{Models: map[string][]string{"codex": {"m"}}}
		}
		a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
			loadingAtOpen = status.Loading
			return &harnesstest.Agent{NativeID: resume, ModelName: model}, nil
		}
		if err := a.start(t.Context(), []string{"resume"}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(outputAtDiscover, "earlier message") {
			t.Fatalf("resumed history not visible during discovery: %q", outputAtDiscover)
		}
		if loadingAtDiscover != "Discovering models…" || loadingAtOpen != "Starting session…" || loadingAtChat != "" {
			t.Fatalf("resume loading states: discover=%q open=%q chat=%q", loadingAtDiscover, loadingAtOpen, loadingAtChat)
		}
	})

	t.Run("plain mode keeps discovery, orchestrator, and help output", func(t *testing.T) {
		store := tempStore(t, false)
		var out strings.Builder
		a := newApp(store, func(tui.Prompt) string { return "/exit" }, captureUI(&out))
		a.discoverAll = func(context.Context) registry.Discovery {
			return registry.Discovery{Models: map[string][]string{"codex": {"m"}}}
		}
		a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
			return &harnesstest.Agent{NativeID: "t1", ModelName: model}, nil
		}
		if err := a.start(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"Discovering sessions and models…", "Orchestrator · codex", help} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("plain startup missing %q in %q", want, out.String())
			}
		}
	})
}

func TestMenuOpensOnceForARestoredPause(t *testing.T) {
	saved := func(t *testing.T) (*session.Store, session.History) {
		t.Helper()
		store := tempStore(t, false)
		h := session.History{Harness: "fake", Model: "m", NativeID: "native-1", Goals: []string{"go"}, Principal: &session.Pause{Input: "go"}}
		if err := store.Save(&h); err != nil {
			t.Fatal(err)
		}
		return store, h
	}
	calls := 0
	open := func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: resume, ModelName: model, OnTurn: func(context.Context, string) (string, error) {
			calls++
			return "answered", nil
		}}, nil
	}

	t.Run("startup", func(t *testing.T) {
		store, h := saved(t)
		var out strings.Builder
		a := newApp(store, nil, interactiveUI(&out))
		a.principal = open
		a.discoverAll = func(context.Context) registry.Discovery {
			return registry.Discovery{Models: map[string][]string{"fake": {"m"}}}
		}
		s := script(t, a, h.ID, "", "hello", "/exit")
		if err := a.start(t.Context(), []string{"resume"}); err != nil {
			t.Fatal(err)
		}
		s.done()
		if !slices.Equal(s.kinds(), []tui.Kind{tui.Select, tui.Select, tui.Chat, tui.Chat}) || s.prompts[1].Text != "Recovery" || calls != 0 {
			t.Fatalf("prompts = %+v calls = %d", s.prompts, calls)
		}
	})

	t.Run("command", func(t *testing.T) {
		store, h := saved(t)
		a := fakeApp(t, store, session.History{}, nil, nil)
		var out strings.Builder
		a.setUI(interactiveUI(&out))
		a.principal = open
		s := script(t, a, "/resume", h.ID, "", "hello", "/exit")
		s.converse(a)
		if !slices.Equal(s.kinds(), []tui.Kind{tui.Chat, tui.Select, tui.Select, tui.Chat, tui.Chat}) || s.prompts[2].Text != "Recovery" || calls != 0 {
			t.Fatalf("prompts = %+v calls = %d", s.prompts, calls)
		}
	})
}

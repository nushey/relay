package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestEndOfInputCancelsPrompts(t *testing.T) {
	input := bufio.NewScanner(strings.NewReader("choice\n"))
	if got := readInput(input, tui.Question); got != "choice" {
		t.Fatal(got)
	}
	for _, kind := range []tui.Kind{tui.Question, tui.Permission, tui.Confirm, tui.Select} {
		if got := readInput(input, kind); got != "" {
			t.Fatalf("EOF for %v returned %q", kind, got)
		}
	}
	if got := readInput(input, tui.Chat); got != "/exit" {
		t.Fatal(got)
	}
}

func TestMarkInterrupted(t *testing.T) {
	h := session.History{
		Jobs: []session.Job{
			{ID: "a", State: session.StateRunning},
			{ID: "b", State: session.StateCompleted},
			{ID: "c", State: session.StateRunning},
		},
	}
	if n := markInterrupted(&h); n != 2 {
		t.Fatalf("markInterrupted = %d, want 2", n)
	}
	if h.Jobs[0].State != session.StateInterrupted || h.Jobs[1].State != session.StateCompleted || h.Jobs[2].State != session.StateInterrupted {
		t.Fatalf("jobs = %+v", h.Jobs)
	}
}

func TestTuiRole(t *testing.T) {
	cases := map[session.Role]tui.Role{
		session.RoleSystem:       tui.RoleSystem,
		session.RoleUser:         tui.RoleUser,
		session.RoleOrchestrator: tui.RoleOrchestrator,
		session.RoleSubagent:     tui.RoleSubagent,
		session.RoleError:        tui.RoleError,
		session.RoleDiff:         tui.RoleDiff,
		session.Role("unknown"):  tui.RoleSystem,
	}
	for in, want := range cases {
		if got := tuiRole(in); got != want {
			t.Fatalf("tuiRole(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestLoadModeCorruptWarnsAndFallsBackToAsk(t *testing.T) {
	store := tempStore(t, false)
	configDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "relay", "mode.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	a := &app{store: store, ui: captureUI(&output)}
	if got := a.loadMode(); got != harness.ModeAsk {
		t.Fatalf("loadMode() = %q, want ask", got)
	}
	if !strings.Contains(output.String(), "Warning: could not read saved mode") {
		t.Fatalf("expected warning, got %q", output.String())
	}
}

type fakeAgent struct {
	id, model string
	dead      bool
	turn      func(string) (string, error)
	started   func()
}

func (f *fakeAgent) Turn(ctx context.Context, input string) (string, error) {
	if f.started != nil {
		f.started()
		<-ctx.Done()
		return "", ctx.Err()
	}
	return f.turn(input)
}
func (f *fakeAgent) Model() string { return f.model }
func (f *fakeAgent) ID() string    { return f.id }
func (f *fakeAgent) Alive() bool   { return !f.dead }
func (f *fakeAgent) Close()        { f.dead = true }

func captureUI(out *strings.Builder) tui.UI {
	return tui.UI{Emit: func(e tui.Entry) {
		if title := plainTitle(e); title != "" {
			out.WriteString(title + "\n")
		}
		if e.Text != "" {
			out.WriteString(e.Text + "\n")
		}
	}}
}

func fakeApp(t *testing.T, store *session.Store, history session.History, principal func(*app, string) (string, error), sub func(resume, task string) (string, error)) *app {
	t.Helper()
	a := &app{store: store, history: history, ask: func(tui.Prompt) string { return "" }}
	if a.history.Diffs == nil {
		a.history.Diffs = map[string]string{}
	}
	a.history.Harness, a.history.Model = "fake", "m"
	a.coord = session.New(map[string][]string{"fake": {"m", "n"}, "alt": {"x"}})
	a.coord.Restore(&a.history)
	a.agent = &fakeAgent{id: "principal", model: "m", turn: func(input string) (string, error) { return principal(a, input) }}
	a.subagent = func(_ harness.Options, _ context.Context, name, model, resume string) (harness.Agent, error) {
		id := resume
		if id == "" {
			id = "native-9"
		}
		return &fakeAgent{id: id, model: "m", turn: func(task string) (string, error) { return sub(resume, task) }}, nil
	}
	return a
}

func count(entries []session.Entry, text string) int {
	n := 0
	for _, entry := range entries {
		if entry.Text == text {
			n++
		}
	}
	return n
}

func countEntry(entries []session.Entry, role session.Role, text string) int {
	n := 0
	for _, entry := range entries {
		if entry.Role == role && entry.Text == text {
			n++
		}
	}
	return n
}

func TestNativeQuestionsAndPermissions(t *testing.T) {
	var prompts []tui.Prompt
	var entries []tui.Entry
	var output strings.Builder
	replies := []string{"9", "1, 3", "s3cr3t", "custom, text", "y"}
	plain := captureUI(&output)
	a := &app{ui: tui.UI{Emit: func(e tui.Entry) {
		entries = append(entries, e)
		plain.Emit(e)
	}}, ask: func(p tui.Prompt) string {
		prompts = append(prompts, p)
		reply := replies[0]
		replies = replies[1:]
		return reply
	}}
	choices := []harness.Choice{{Label: "A"}, {Label: "B", Description: "second"}, {Label: "C"}}
	answers, ok := a.questions([]harness.Question{
		{ID: "pick", Header: "Files", Text: "Which files?", Choices: choices, Multiple: true},
		{ID: "token", Text: "Token", Secret: true},
		{ID: "free", Text: "Continue? [y/N]", Choices: choices[:1], Other: true},
		{ID: "confirm", Text: "Proceed? [y/N]"},
	})
	want := map[string][]string{"pick": {"A", "C"}, "token": {"s3cr3t"}, "free": {"custom, text"}, "confirm": {"y"}}
	if !ok || !reflect.DeepEqual(answers, want) {
		t.Fatal(answers, ok)
	}
	for _, p := range prompts {
		if p.Kind != tui.Question {
			t.Fatal("native question shown as", p.Kind)
		}
	}
	if !prompts[2].Secret || prompts[1].Secret || strings.Contains(output.String(), "s3cr3t") || !strings.Contains(output.String(), "2. B: second") || !strings.Contains(output.String(), "Invalid answer") {
		t.Fatal(prompts, output.String())
	}
	replies = []string{"1", ""}
	if answers, ok := a.questions([]harness.Question{{ID: "a", Text: "one", Choices: choices}, {ID: "b", Text: "two"}}); ok || answers != nil {
		t.Fatal("cancelled questions answered", answers)
	}
	replies = []string{"", "y"}
	request := harness.Permission{Action: "edit files", Detail: "file.txt"}
	if a.approve(request) || !a.approve(request) || prompts[len(prompts)-1].Kind != tui.Permission {
		t.Fatal("permission not denied by default")
	}
	if !slices.ContainsFunc(entries, func(e tui.Entry) bool { return e.Role == tui.RoleQuestion && strings.HasPrefix(e.Title, "Question 1/4") }) {
		t.Fatalf("missing structured RoleQuestion entry: %+v", entries)
	}
	if !slices.ContainsFunc(entries, func(e tui.Entry) bool { return e.Role == tui.RolePermission && e.Action == "edit files" && e.Text == "file.txt" }) {
		t.Fatalf("missing structured RolePermission entry: %+v", entries)
	}
	if !strings.Contains(output.String(), "edit files\nfile.txt") {
		t.Fatalf("missing plain permission output: %q", output.String())
	}
}

func gitRun(t *testing.T, args ...string) {
	t.Helper()
	opts := []string{"-c", "user.name=Relay Test", "-c", "user.email=relay@example.invalid", "-c", "commit.gpgsign=false"}
	if out, err := exec.Command("git", append(opts, args...)...).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

func tempStore(t *testing.T, repository bool) *session.Store {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	if repository {
		gitRun(t, "init")
		if err := os.WriteFile("base.txt", []byte("base\n"), 0600); err != nil {
			t.Fatal(err)
		}
		gitRun(t, "add", ".")
		gitRun(t, "commit", "-m", "baseline")
	}
	store, err := session.OpenStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestDefaultCommandSaveAndClearWithoutSwitching(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{NativeID: "keep-thread"}, nil, nil)
	origAgent := a.agent
	var output strings.Builder
	var statuses []tui.Status
	a.ui = tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(s tui.Status) { statuses = append(statuses, s) },
	}

	if handled, err := a.command(t.Context(), "/default"); !handled || err != nil {
		t.Fatalf("/default = %v, %v", handled, err)
	}
	if !strings.Contains(output.String(), "No default model configured.") {
		t.Fatalf("unexpected empty /default output: %q", output.String())
	}

	for _, bad := range []string{"/default review x", "/default role:review fake/m", "/default * fake/m", "/default missing/model"} {
		if handled, err := a.command(t.Context(), bad); !handled || err == nil {
			t.Fatalf("%q should be rejected, got handled=%v err=%v", bad, handled, err)
		}
	}

	output.Reset()
	if handled, err := a.command(t.Context(), "/default x"); !handled || err != nil {
		t.Fatalf("/default x failed: %v %v", handled, err)
	}
	if saved, err := store.DefaultModel(); err != nil || saved != "alt/x" {
		t.Fatalf("saved default = %q, err=%v", saved, err)
	}
	if a.defaultTarget != "alt/x" || statuses[len(statuses)-1].DefaultTarget != "alt/x" {
		t.Fatalf("status defaultTarget = %q / %+v", a.defaultTarget, statuses)
	}
	if a.history.Harness != "fake" || a.history.Model != "m" || a.history.NativeID != "keep-thread" || a.agent != origAgent || !origAgent.Alive() {
		t.Fatalf("/default must not switch active conversation: agent=%p history=%+v", a.agent, a.history)
	}

	output.Reset()
	if handled, err := a.command(t.Context(), "/default"); !handled || err != nil {
		t.Fatalf("/default = %v, %v", handled, err)
	}
	if !strings.Contains(output.String(), "Default · alt/x") {
		t.Fatalf("unexpected set /default output: %q", output.String())
	}

	output.Reset()
	if handled, err := a.command(t.Context(), "/default -"); !handled || err != nil {
		t.Fatalf("clear default failed: %v %v", handled, err)
	}
	if saved, err := store.DefaultModel(); err != nil || saved != "" {
		t.Fatalf("default not cleared: %q err=%v", saved, err)
	}
	if a.defaultTarget != "" || statuses[len(statuses)-1].DefaultTarget != "" {
		t.Fatalf("status defaultTarget not cleared: %q / %+v", a.defaultTarget, statuses)
	}
	if !strings.Contains(output.String(), "Default model cleared.") {
		t.Fatalf("unexpected clear output: %q", output.String())
	}

	for _, removed := range []string{"/resources", "/prefer * fake/m", "/once fake/m", "/recover abc", "/agent fake/m"} {
		if handled, err := a.command(t.Context(), removed); !handled || err == nil || !strings.Contains(err.Error(), "unknown command") {
			t.Fatalf("removed command %q = %v, %v", removed, handled, err)
		}
	}
}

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
		if a.history.Harness != "claude" || a.history.Model != "sonnet" || a.defaultTarget != "claude/sonnet" || out.Len() != 0 {
			t.Fatalf("got harness=%q model=%q default=%q out=%q", a.history.Harness, a.history.Model, a.defaultTarget, out.String())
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
		if a.history.Harness != "agy" || a.history.Model != "flash" || a.defaultTarget != "claude/sonnet" {
			t.Fatalf("got harness=%q model=%q default=%q", a.history.Harness, a.history.Model, a.defaultTarget)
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
		if a.history.Harness != "codex" || a.history.Model != "" {
			t.Fatalf("expected fallback to codex, got %q/%q", a.history.Harness, a.history.Model)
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
		if a.history.Harness != "claude" || a.defaultTarget != "" {
			t.Fatalf("got harness=%q default=%q", a.history.Harness, a.defaultTarget)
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
		if a.history.Harness != "codex" || a.defaultTarget != "" || out.Len() != 0 {
			t.Fatalf("got harness=%q default=%q out=%q", a.history.Harness, a.defaultTarget, out.String())
		}
	})

	t.Run("resumed session keeps its own target", func(t *testing.T) {
		store := tempStore(t, false)
		if err := store.SaveDefaultModel("claude/sonnet"); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		a := newApp(t, store, map[string][]string{"codex": {"gpt"}, "claude": {"sonnet"}}, &out)
		a.history = session.History{ID: "saved-1", Harness: "codex", Model: "gpt"}
		a.resolveStartupTarget("")
		if a.history.Harness != "codex" || a.history.Model != "gpt" || out.Len() != 0 {
			t.Fatalf("resumed target overwritten: %+v out=%q", a.history, out.String())
		}
	})
}

func TestNewAndClearResetSession(t *testing.T) {
	for _, cmd := range []string{"/new", "/clear"} {
		t.Run(cmd, func(t *testing.T) {
			store := tempStore(t, false)
			a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
				return "old reply", nil
			}, nil)
			a.options.Mode = harness.ModeAuto
			a.defaultTarget = "alt/x"
			a.skills = map[string][]harness.Skill{"fake": {{Name: "review", Description: "Review"}}}
			a.grants = map[string]bool{"go test": true}
			a.edits = true
			a.jobActivity = map[string][]tui.JobActivity{"j1": {{ID: "a1", Label: "work", Done: true}}}
			a.activeWorkers = map[string]*workerSlot{"j1": {}}
			a.coord.Handoff = "old handoff"
			a.coord.Principal = &session.Pause{Input: "paused"}
			a.history.Jobs = []session.Job{{ID: "j1", Harness: "fake", Model: "m", State: session.StateCompleted}}
			a.history.Entries = []session.Entry{{Role: session.RoleUser, Text: "old msg"}}
			if err := store.Save(&a.history); err != nil {
				t.Fatal(err)
			}
			prevID := a.history.ID
			oldAgent := a.agent

			var cleared int
			var output strings.Builder
			var lastJobs []tui.JobView
			var lastSkills []tui.Skill
			var status tui.Status
			a.ui = tui.UI{
				Emit:   captureUI(&output).Emit,
				Reset:  func() { cleared++ },
				Jobs:   func(jobs []tui.JobView) { lastJobs = jobs },
				Skills: func(skills []tui.Skill) { lastSkills = skills },
				Status: func(s tui.Status) { status = s },
			}
			var opened []string
			a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
				opened = append(opened, name+"/"+model+":"+resume)
				return &fakeAgent{id: "fresh-thread", model: model}, nil
			}

			handled, err := a.command(t.Context(), cmd)
			if !handled || err != nil {
				t.Fatalf("%s = %v, %v", cmd, handled, err)
			}
			if !oldAgent.(*fakeAgent).dead {
				t.Fatal("previous agent was not closed")
			}
			if cleared != 1 || len(lastJobs) != 0 {
				t.Fatalf("cleared=%d lastJobs=%+v", cleared, lastJobs)
			}
			if !slices.Equal(opened, []string{"fake/m:"}) {
				t.Fatalf("opened = %v, want [fake/m:]", opened)
			}
			if a.history.ID != "" || len(a.history.Entries) != 0 || len(a.history.Jobs) != 0 || a.history.NativeID != "fresh-thread" {
				t.Fatalf("history not reset: %+v", a.history)
			}
			if a.grants != nil || a.edits || a.jobActivity != nil || a.activeWorkers != nil {
				t.Fatalf("session state not cleared: grants=%v edits=%v activity=%v workers=%v", a.grants, a.edits, a.jobActivity, a.activeWorkers)
			}
			if a.coord.Principal != nil || a.coord.Paused != nil || a.coord.Handoff != "" {
				t.Fatalf("coordinator not reset: principal=%v paused=%v handoff=%q", a.coord.Principal, a.coord.Paused, a.coord.Handoff)
			}
			if a.options.Mode != harness.ModeAuto || a.defaultTarget != "alt/x" || status.Mode != "auto" || status.DefaultTarget != "alt/x" {
				t.Fatalf("persistent state altered: mode=%s default=%s status=%+v", a.options.Mode, a.defaultTarget, status)
			}
			if !reflect.DeepEqual(lastSkills, []tui.Skill{{Name: "review", Description: "Review"}}) {
				t.Fatalf("skills not preserved/published: %+v", lastSkills)
			}
			saved, _, err := store.List()
			if err != nil || len(saved) != 1 || saved[0].ID != prevID || len(saved[0].Entries) != 1 {
				t.Fatalf("disk history corrupted or blank session persisted: %+v err=%v", saved, err)
			}
		})
	}

	t.Run("open failure keeps reset session and suggests /model", func(t *testing.T) {
		store := tempStore(t, false)
		a := fakeApp(t, store, session.History{ID: "prev", Entries: []session.Entry{{Role: session.RoleUser, Text: "hi"}}}, nil, nil)
		a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
			return nil, errors.New("boom")
		}
		var output strings.Builder
		a.ui = captureUI(&output)
		if handled, err := a.command(t.Context(), "/new"); !handled || err != nil {
			t.Fatalf("/new = %v, %v", handled, err)
		}
		if a.agent != nil || a.history.ID != "" || !strings.Contains(output.String(), "Use /model to start another thread.") {
			t.Fatalf("agent=%v history=%+v out=%q", a.agent, a.history, output.String())
		}
	})
}

func TestResumeSessionSwitchCancelActiveAndFallback(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	var output strings.Builder
	var cleared int
	var lastJobs []tui.JobView
	var prompts []tui.Prompt
	var reply string
	a.ui = tui.UI{
		Emit:  captureUI(&output).Emit,
		Reset: func() { cleared++ },
		Jobs:  func(jobs []tui.JobView) { lastJobs = jobs },
	}
	a.ask = func(p tui.Prompt) string {
		prompts = append(prompts, p)
		return reply
	}

	if handled, err := a.command(t.Context(), "/resume"); !handled || err != nil {
		t.Fatalf("empty /resume = %v, %v", handled, err)
	}
	if !strings.Contains(output.String(), "No saved sessions in this directory.") {
		t.Fatalf("unexpected empty /resume output: %q", output.String())
	}

	s1 := session.History{
		Harness:   "fake",
		Model:     "m",
		NativeID:  "native-1",
		Entries:   []session.Entry{{Role: session.RoleUser, Text: "first session"}},
		Jobs:      []session.Job{{ID: "j1", Harness: "fake", Model: "m", State: session.StateRunning}},
		Principal: &session.Pause{Input: "paused turn"},
	}
	if err := store.Save(&s1); err != nil {
		t.Fatal(err)
	}
	s2 := session.History{
		Harness: "alt",
		Model:   "x",
		Entries: []session.Entry{{Role: session.RoleUser, Text: "no native id"}},
		Jobs:    []session.Job{{ID: "j2", Harness: "alt", Model: "x", State: session.StateCompleted}},
	}
	if err := store.Save(&s2); err != nil {
		t.Fatal(err)
	}

	a.history = s2
	a.grants = map[string]bool{"go test": true}
	a.jobActivity = map[string][]tui.JobActivity{"old": {{ID: "a", Label: "x", Done: true}}}
	oldAgent := a.agent

	output.Reset()
	reply = ""
	if handled, err := a.command(t.Context(), "/resume"); !handled || err != nil {
		t.Fatalf("cancel /resume = %v, %v", handled, err)
	}
	if prompts[0].Kind != tui.Select || a.history.ID != s2.ID || oldAgent.(*fakeAgent).dead || cleared != 0 {
		t.Fatalf("cancel altered state: prompts=%+v history=%s cleared=%d", prompts, a.history.ID, cleared)
	}
	activeFound := slices.ContainsFunc(prompts[0].Options, func(o tui.SelectOption) bool { return o.Value == s2.ID && o.Active })
	if !activeFound {
		t.Fatalf("active session not marked: %+v", prompts[0].Options)
	}

	output.Reset()
	reply = "\x00bad"
	if handled, err := a.command(t.Context(), "/resume"); !handled || err == nil || !strings.Contains(err.Error(), "invalid session") {
		t.Fatalf("invalid /resume = %v, %v", handled, err)
	}
	if a.history.ID != s2.ID || oldAgent.(*fakeAgent).dead || cleared != 0 {
		t.Fatalf("invalid /resume altered state: history=%s dead=%v cleared=%d", a.history.ID, oldAgent.(*fakeAgent).dead, cleared)
	}

	output.Reset()
	reply = s2.ID
	if handled, err := a.command(t.Context(), "/resume"); !handled || err != nil {
		t.Fatalf("active /resume = %v, %v", handled, err)
	}
	if !strings.Contains(output.String(), "Session is already active.") || oldAgent.(*fakeAgent).dead || cleared != 0 {
		t.Fatalf("active /resume tore down thread: out=%q dead=%v cleared=%d", output.String(), oldAgent.(*fakeAgent).dead, cleared)
	}

	var opened []string
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		opened = append(opened, name+"/"+model+":"+resume)
		return &fakeAgent{id: resume, model: model}, nil
	}
	output.Reset()
	reply = s1.ID
	if handled, err := a.command(t.Context(), "/resume"); !handled || err != nil {
		t.Fatalf("switch /resume = %v, %v", handled, err)
	}
	if !oldAgent.(*fakeAgent).dead || cleared != 1 || a.grants != nil || a.jobActivity != nil {
		t.Fatalf("switch did not clean up: dead=%v cleared=%d grants=%v activity=%v", oldAgent.(*fakeAgent).dead, cleared, a.grants, a.jobActivity)
	}
	if !slices.Equal(opened, []string{"fake/m:native-1"}) {
		t.Fatalf("opened = %v, want [fake/m:native-1]", opened)
	}
	if a.history.ID != s1.ID || a.history.Jobs[0].State != session.StateInterrupted || len(lastJobs) != 0 {
		t.Fatalf("selected history/jobs not restored properly: %+v lastJobs=%+v", a.history, lastJobs)
	}
	if !strings.Contains(output.String(), "first session") || !strings.Contains(output.String(), "marked 1 running job(s) as interrupted") || !strings.Contains(output.String(), principalPaused) {
		t.Fatalf("missing expected resume output: %q", output.String())
	}

	output.Reset()
	reply = s2.ID
	if handled, err := a.command(t.Context(), "/resume"); !handled || err != nil {
		t.Fatalf("missing NativeID /resume = %v, %v", handled, err)
	}
	if a.agent != nil || a.history.ID != s2.ID || !strings.Contains(output.String(), "No recoverable native session ID") || !strings.Contains(output.String(), "no native id") {
		t.Fatalf("missing NativeID fallback wrong: agent=%v history=%s out=%q", a.agent, a.history.ID, output.String())
	}

	s3 := session.History{
		Harness:  "fake",
		Model:    "m",
		NativeID: "missing-native",
		Entries:  []session.Entry{{Role: session.RoleUser, Text: "failed native resume"}},
	}
	if err := store.Save(&s3); err != nil {
		t.Fatal(err)
	}
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return nil, harness.ErrSessionNotFound
	}
	output.Reset()
	reply = s3.ID
	if handled, err := a.command(t.Context(), "/resume"); !handled || err != nil {
		t.Fatalf("failed resume /resume = %v, %v", handled, err)
	}
	if a.agent != nil || a.history.ID != s3.ID || !strings.Contains(output.String(), "Use /model to start another thread.") || !strings.Contains(output.String(), "failed native resume") {
		t.Fatalf("failed resume fallback wrong: agent=%v history=%s out=%q", a.agent, a.history.ID, output.String())
	}
}

func TestAskPlainSelect(t *testing.T) {
	prompt := tui.Prompt{
		Kind: tui.Select,
		Text: "Resume session",
		Options: []tui.SelectOption{
			{Label: "first", Value: "id-1"},
			{Label: "second", Value: "id-2", Active: true},
		},
	}
	cases := []struct {
		in      string
		want    string
		invalid bool
	}{
		{in: "2\n", want: "id-2"},
		{in: "0\n", invalid: true},
		{in: "3\n", invalid: true},
		{in: "abc\n", invalid: true},
		{in: "\n", want: ""},
		{in: "", want: ""},
	}
	for _, tc := range cases {
		var out strings.Builder
		got := askPlain(prompt, bufio.NewScanner(strings.NewReader(tc.in)), &out)
		if tc.invalid {
			if got == "" || got == "id-1" || got == "id-2" {
				t.Fatalf("askPlain(%q) = %q, want non-empty invalid sentinel", tc.in, got)
			}
		} else if got != tc.want {
			t.Fatalf("askPlain(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if !strings.Contains(out.String(), "1  first\n2  second · active\nResume session: ") {
			t.Fatalf("unexpected plain select output: %q", out.String())
		}
	}
}

func TestDiffInsideAndOutsideRepository(t *testing.T) {
	store := tempStore(t, true)
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		if err := os.WriteFile("base.txt", []byte("changed in turn\n"), 0600); err != nil {
			t.Fatal(err)
		}
		gitRun(t, "commit", "-am", "turn commit")
		return "done", nil
	}, nil)
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	a.ui = captureUI(&output)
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
	b.ui = captureUI(&output)
	if handled, err := b.command(t.Context(), "/diff"); !handled || err != nil || !strings.Contains(output.String(), "Not a Git repository") {
		t.Fatalf("outside /diff = %v, %v, %q", handled, err, output.String())
	}
}

func TestRetryPausedSubagentWithPlainHandoff(t *testing.T) {
	store := tempStore(t, true)
	turns := 0
	var tasks []string
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		turns++
		if turns == 1 {
			_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "original task"})
			return "queued", err
		}
		return "done", nil
	}, func(resume, task string) (string, error) {
		tasks = append(tasks, task)
		if len(tasks) == 1 {
			if err := os.WriteFile("work.txt", []byte("half\n"), 0600); err != nil {
				t.Fatal(err)
			}
			return "partial", harness.ErrQuota
		}
		return "finished", nil
	})
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if a.coord.Paused == nil || a.history.Jobs[0].State != session.StatePaused {
		t.Fatal("delegation not paused", a.history.Jobs)
	}
	id := a.history.Jobs[0].ID
	if err := a.chat(t.Context(), "/retry fake/n"); err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 || turns != 2 || a.coord.Paused != nil {
		t.Fatal(tasks, turns)
	}
	for _, want := range []string{"Relay handoff", "go", "work.txt", "original task"} {
		if !strings.Contains(tasks[1], want) {
			t.Fatalf("retry missing %q:\n%s", want, tasks[1])
		}
	}
	if len(a.history.Jobs) != 1 || a.history.Jobs[0].ID != id || a.history.Jobs[0].State != session.StateCompleted {
		t.Fatal(a.history.Jobs)
	}
}

type recorder struct {
	agents []*fakeAgent
	inputs map[string][]string
	model  string
	fail   bool
}

func (r *recorder) open(_ context.Context, name, model, resume string) (harness.Agent, error) {
	if r.fail {
		return nil, errors.New("cannot start")
	}
	id := fmt.Sprintf("thread-%d", len(r.agents)+1)
	agent := &fakeAgent{id: id, model: r.model}
	agent.turn = func(input string) (string, error) {
		r.inputs[id] = append(r.inputs[id], input)
		agent.model = "observed-" + name
		return "reply from " + id, nil
	}
	r.agents = append(r.agents, agent)
	return agent, nil
}

func pausedPrincipal(t *testing.T, store *session.Store) (*app, *[]string) {
	t.Helper()
	var inputs []string
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		inputs = append(inputs, input)
		return "", harness.ErrQuota
	}, nil)
	if err := a.chat(t.Context(), "build the parser"); err != nil {
		t.Fatal(err)
	}
	if a.coord.Principal == nil || a.history.Principal == nil {
		t.Fatal("orchestrator not paused", a.history.Entries)
	}
	return a, &inputs
}

func TestPrincipalPauseSurvivesRestartAndRetriesSameThread(t *testing.T) {
	store := tempStore(t, false)
	runs := 0
	var inputs []string
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		inputs = append(inputs, input)
		if len(inputs) == 1 {
			_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "step"})
			return "", err
		}
		return "", harness.ErrQuota
	}, func(resume, task string) (string, error) {
		runs++
		return "step done", nil
	})
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	id := a.history.Jobs[0].ID
	if runs != 1 || a.history.Principal == nil || a.history.Principal.Job != id {
		t.Fatal(runs, a.history.Principal)
	}
	if err := a.chat(t.Context(), "hello"); err != nil || len(inputs) != 2 {
		t.Fatal("paused orchestrator received a message", err, inputs)
	}
	if err := a.chat(t.Context(), "/retry fake/n"); err != nil || len(inputs) != 2 || runs != 1 {
		t.Fatal("delegation retry ran for a paused orchestrator", err, inputs, runs)
	}
	entries, _, err := store.List()
	if err != nil || len(entries) != 1 || entries[0].Principal == nil || entries[0].Principal.Job != id {
		t.Fatal(entries, err)
	}
	var resumed []string
	b := fakeApp(t, store, entries[0], func(b *app, input string) (string, error) {
		resumed = append(resumed, input)
		return "reported", nil
	}, func(resume, task string) (string, error) {
		runs++
		return "", nil
	})
	if err := b.chat(t.Context(), "/retry"); err != nil {
		t.Fatal(err)
	}
	if runs != 1 || len(resumed) != 1 || resumed[0] != inputs[1] || !strings.Contains(resumed[0], id) || b.coord.Principal != nil || b.history.Principal != nil {
		t.Fatal(runs, resumed, b.coord.Principal)
	}
	if b.history.NativeID != "principal" || count(b.history.Entries, "reported") != 1 {
		t.Fatal(b.history.NativeID, b.history.Entries)
	}
}

func TestModelSwitchDeliversHandoffOnce(t *testing.T) {
	for _, target := range []string{"fake/n", "x"} {
		t.Run(target, func(t *testing.T) {
			store := tempStore(t, false)
			a, old := pausedPrincipal(t, store)
			r := &recorder{inputs: map[string][]string{}}
			a.principal = r.open
			var output strings.Builder
			a.ui = captureUI(&output)
			if handled, err := a.command(t.Context(), "/model "+target); err != nil || handled {
				t.Fatal(handled, err)
			}
			handoff := a.coord.Handoff
			if !strings.Contains(handoff, "build the parser") || !strings.Contains(handoff, "previous orchestrator turn paused on quota") {
				t.Fatal(handoff)
			}
			if err := a.chat(t.Context(), "/model "+target); err != nil {
				t.Fatal(err)
			}
			if err := a.chat(t.Context(), "next"); err != nil {
				t.Fatal(err)
			}
			got := r.inputs["thread-1"]
			pending := instructions + "build the parser"
			if len(*old) != 1 || len(got) != 2 || got[0] != handoff+"\n\n"+pending || strings.Contains(got[1], "Relay handoff") {
				t.Fatal(*old, got)
			}
			name, model, err := a.coord.Target(target)
			if err != nil {
				t.Fatal(err)
			}
			if a.coord.Principal != nil || a.coord.Handoff != "" || a.history.Model != model || a.history.Observed != "observed-"+name || a.history.NativeID != "thread-1" {
				t.Fatal(a.coord.Principal, a.history)
			}
			for _, want := range []string{"Orchestrator · " + name + " · requested " + model + " · unverified model", "Orchestrator · " + name + " · observed observed-" + name} {
				if !strings.Contains(output.String(), want) {
					t.Fatalf("missing %q:\n%s", want, output.String())
				}
			}
		})
	}
}

func TestModelOpenFailureKeepsPause(t *testing.T) {
	store := tempStore(t, false)
	a, old := pausedPrincipal(t, store)
	a.principal = (&recorder{fail: true}).open
	if _, err := a.command(t.Context(), "/model alt/x"); err == nil {
		t.Fatal("open failure not reported")
	}
	if a.coord.Principal == nil || a.coord.Handoff != "" || a.agent.ID() != "principal" || len(*old) != 1 {
		t.Fatal(a.coord.Principal, a.coord.Handoff, a.agent.ID())
	}
	if err := a.chat(t.Context(), "/retry"); err != nil || len(*old) != 2 || (*old)[1] != (*old)[0] {
		t.Fatal(err, *old)
	}
}

func TestPrincipalModelEvidence(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	r := &recorder{inputs: map[string][]string{}}
	a.principal = r.open
	var output strings.Builder
	a.ui = captureUI(&output)
	if err := a.open(t.Context(), "alt", "", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Orchestrator · alt · default · unverified model") || a.history.Observed != "" || a.history.Model != "" {
		t.Fatal(output.String(), a.history)
	}
	r.model = "reported-x"
	if err := a.open(t.Context(), "alt", "x", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Orchestrator · alt · requested x · observed reported-x") || a.history.Observed != "reported-x" || a.history.Model != "x" {
		t.Fatal(output.String(), a.history)
	}
}

func TestStructuredStatusAndModelsCallback(t *testing.T) {
	store := tempStore(t, false)
	a, _ := pausedPrincipal(t, store)
	var statuses []tui.Status
	var models []string
	a.repo = "demo-repo"
	a.ui = tui.UI{
		Status: func(s tui.Status) { statuses = append(statuses, s) },
		Models: func(list []string) { models = list },
	}
	a.publishModels()
	if !reflect.DeepEqual(models, []string{"alt/x", "fake/m", "fake/n"}) {
		t.Fatalf("published models = %v", models)
	}
	a.updateStatus()
	if len(statuses) != 1 || statuses[0] != (tui.Status{Target: "fake/m", Repo: "demo-repo", State: "Paused: quota"}) {
		t.Fatalf("status = %+v", statuses)
	}
}

func TestTurnErrorReturnsToChatAndReopensNativeThread(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		a.agent.(*fakeAgent).dead = true
		return "", errors.New("connection reset")
	}, nil)
	var output strings.Builder
	a.ui = captureUI(&output)
	var resumed []string
	fail := true
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		resumed = append(resumed, resume)
		if fail {
			return nil, harness.ErrSessionNotFound
		}
		return &fakeAgent{id: resume, model: "m", turn: func(string) (string, error) { return "recovered", nil }}, nil
	}
	if err := a.chat(t.Context(), "first"); err != nil {
		t.Fatal(err)
	}
	entries, _, err := store.List()
	if err != nil || len(entries) != 1 || countEntry(entries[0].Entries, session.RoleUser, "first") != 1 || !strings.Contains(output.String(), "connection reset") {
		t.Fatal(entries, err, output.String())
	}
	if err := a.chat(t.Context(), "second"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Use /model") {
		t.Fatal(output.String())
	}
	fail = false
	if err := a.chat(t.Context(), "third"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resumed, []string{"principal", "principal"}) || count(a.history.Entries, "recovered") != 1 || a.history.NativeID != "principal" {
		t.Fatal(resumed, a.history.Entries)
	}
}

func TestDeadThreadWithoutTurnsIsReplaced(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	r := &recorder{inputs: map[string][]string{}}
	var resumed []string
	a.principal = func(ctx context.Context, name, model, resume string) (harness.Agent, error) {
		resumed = append(resumed, resume)
		return r.open(ctx, name, model, resume)
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	r.agents[0].dead = true
	if err := a.chat(t.Context(), "hello"); err != nil {
		t.Fatal(err)
	}
	r.agents[1].dead = true
	if err := a.chat(t.Context(), "again"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resumed, []string{"", "", "thread-2"}) || len(r.inputs["thread-2"]) != 1 {
		t.Fatal(resumed, r.inputs)
	}
}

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

func TestCancelledTurnReturnsToChat(t *testing.T) {
	store := tempStore(t, true)
	delegate := false
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		if delegate {
			_, err := a.coord.Delegate(session.Request{Task: "step", Model: "m"})
			return "queued", err
		}
		return "continued", nil
	}, nil)
	var work tui.Work
	var agents []string
	a.ui = tui.UI{Work: func(w tui.Work) { work, agents = w, append(agents, w.Agent) }}
	a.agent.(*fakeAgent).started = func() { work.Cancel() }
	if err := a.chat(t.Context(), "first"); err != nil || count(a.history.Entries, turnCancelled) != 1 {
		t.Fatal(err, a.history.Entries)
	}
	a.agent.(*fakeAgent).started = nil
	if err := a.chat(t.Context(), "second"); err != nil || count(a.history.Entries, "continued") != 1 {
		t.Fatal(err, a.history.Entries)
	}

	delegate = true
	a.subagent = func(_ harness.Options, _ context.Context, _, _, _ string) (harness.Agent, error) {
		return &fakeAgent{id: "worker", started: func() { work.Cancel() }}, nil
	}
	if err := a.chat(t.Context(), "delegate"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Orchestrator · fake/m", "Subagent · fake/m", ""}; !reflect.DeepEqual(slices.Compact(agents)[4:], want) {
		t.Fatalf("work shown for %q", agents)
	}
	job := a.history.Jobs[0]
	if job.State != session.StateCancelled || job.Native != "worker" || a.history.Diffs[job.ID] != "No changes." || count(a.history.Entries, "queued") != 1 || count(a.history.Entries, turnCancelled) != 2 {
		t.Fatal(a.history.Jobs, a.history.Diffs, a.history.Entries)
	}
	entries, _, err := store.List()
	if err != nil || entries[0].Jobs[0].State != session.StateCancelled {
		t.Fatal(entries, err)
	}

	a.subagent = func(_ harness.Options, ctx context.Context, _, _, _ string) (harness.Agent, error) {
		work.Cancel()
		<-ctx.Done()
		return (*fakeAgent)(nil), ctx.Err()
	}
	if err := a.chat(t.Context(), "cancel while opening"); err != nil || a.history.Jobs[1].State != session.StateCancelled {
		t.Fatal(err, a.history.Jobs)
	}
}

func TestSessionGrantsAndDenials(t *testing.T) {
	outside := t.TempDir()
	a := fakeApp(t, tempStore(t, true), session.History{}, func(a *app, input string) (string, error) {
		if strings.HasPrefix(input, "Relay delegation ") {
			return "reported", nil
		}
		_, err := a.coord.Delegate(session.Request{Task: "step", Model: "m"})
		return "", err
	}, nil)
	var output strings.Builder
	a.ui = captureUI(&output)
	var prompts []tui.Prompt
	reply := ""
	a.ask = func(p tui.Prompt) string {
		prompts = append(prompts, p)
		return reply
	}
	check := func(p harness.Permission, answer string, allowed, asked, session bool) {
		t.Helper()
		prompts, reply = nil, answer
		if got := a.approve(p); got != allowed || (len(prompts) == 1) != asked || asked && prompts[0].Session != session {
			t.Fatalf("approve(%+v) = %t, prompts = %+v", p, got, prompts)
		}
	}
	edit := func(paths ...string) harness.Permission {
		return harness.Permission{Action: "edit files", Detail: strings.Join(paths, "\n"), Paths: paths}
	}
	test := harness.Permission{Action: "run a command", Detail: "go test", Grant: "go test"}
	check(test, "y", true, true, true)
	check(test, "s", true, true, true)
	check(test, "", true, false, false)
	check(harness.Permission{Action: "run a command", Detail: "go test -v", Grant: "go test -v"}, "", false, true, true)
	check(harness.Permission{Action: "use the tool x", Detail: "{}"}, "s", false, true, false)
	check(edit("new/dir/file.txt"), "", false, true, true)
	check(edit("base.txt"), "s", true, true, true)
	check(edit("new/dir/file.txt"), "", true, false, false)
	check(edit("base.txt", filepath.Join(outside, "x")), "", false, true, false)
	check(edit("../x"), "", false, true, false)
	if os.Symlink(outside, "link") == nil {
		check(edit("link/x"), "", false, true, false)
	}
	if runtime.GOOS == "windows" {
		if err := exec.Command("cmd", "/c", "mklink", "/J", "junction", outside).Run(); err != nil {
			t.Fatal(err)
		}
		check(edit("junction/x"), "", false, true, false)
	}

	reply = "n"
	a.subagent = func(options harness.Options, _ context.Context, _, _, _ string) (harness.Agent, error) {
		return &fakeAgent{id: "worker", model: "m", turn: func(string) (string, error) {
			options.Approve(harness.Permission{Action: "run a command", Detail: "git push", Grant: "git push"})
			return "done", nil
		}}, nil
	}
	if err := a.chat(t.Context(), "delegate"); err != nil {
		t.Fatal(err)
	}
	if job := a.history.Jobs[0]; job.State != session.StateCompleted || !reflect.DeepEqual(job.Denied, []string{"run a command: git push"}) {
		t.Fatalf("job = %+v", job)
	}
	wantTitle := jobLabel(a.history.Jobs[0])
	if !slices.Contains(a.history.Entries, session.Entry{Role: session.RoleSubagent, Title: wantTitle, Text: "done"}) {
		t.Fatalf("expected structured subagent entry with title %q and result, got %+v", wantTitle, a.history.Entries)
	}
	if !strings.Contains(output.String(), "Subagent · fake/m wants to run a command\ngit push") {
		t.Fatal(output.String())
	}
}

func TestModeReopensThreadAndPersists(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.options.Mode = harness.ModeAsk
	var opened []string
	reject := harness.Mode("")
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		opened = append(opened, string(a.options.Mode)+" "+resume)
		if a.options.Mode == reject {
			return nil, errors.New("mode unavailable")
		}
		id := resume
		if id == "" {
			id = fmt.Sprintf("thread-%d", len(opened))
		}
		return &fakeAgent{id: id, model: "m", turn: func(string) (string, error) { return "reply", nil }}, nil
	}
	var status tui.Status
	a.ui = tui.UI{Status: func(s tui.Status) { status = s }}
	run := func(text string) error {
		t.Helper()
		handled, err := a.command(t.Context(), text)
		if !handled {
			t.Fatal(text, "not handled")
		}
		return err
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	if err := run("/mode yolo"); err != nil || status.Mode != "yolo" {
		t.Fatal(err, status)
	}
	if mode, err := store.Mode(); err != nil || mode != "yolo" {
		t.Fatal(mode, err)
	}
	if err := a.chat(t.Context(), "hello"); err != nil {
		t.Fatal(err)
	}
	if err := run("/mode ask"); err != nil || status.Mode != "ask" {
		t.Fatal(err, status)
	}
	if mode, err := store.Mode(); err != nil || mode != "ask" {
		t.Fatal(mode, err)
	}
	reject = harness.ModeAuto
	if err := run("/mode auto"); err == nil || !strings.Contains(err.Error(), "mode is still ask") || a.options.Mode != harness.ModeAsk {
		t.Fatal(err, a.options.Mode)
	}
	if mode, err := store.Mode(); err != nil || mode != "ask" {
		t.Fatal(mode, err)
	}
	if err := a.chat(t.Context(), "again"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ask ", "yolo ", "ask thread-2", "auto thread-2", "ask thread-2"}; !slices.Equal(opened, want) || count(a.history.Entries, "reply") != 2 {
		t.Fatalf("opened = %q, entries = %+v", opened, a.history.Entries)
	}
	if err := run("/mode fast"); err == nil || !strings.Contains(err.Error(), "usage: /mode") {
		t.Fatal(err)
	}
}

func TestModeAfterCancelledFirstTurnStartsNewThread(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	a.options.Mode = harness.ModeAsk
	var resumed []string
	var work tui.Work
	a.ui = tui.UI{Work: func(w tui.Work) { work = w }}
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		resumed = append(resumed, resume)
		if resume != "" {
			return nil, harness.ErrSessionNotFound
		}
		return &fakeAgent{id: "native", model: model, turn: func(string) (string, error) {
			work.Cancel()
			return "", context.Canceled
		}}, nil
	}
	if err := a.open(context.Background(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.chat(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.command(context.Background(), "/mode yolo"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resumed, []string{"", "native", ""}) || a.options.Mode != harness.ModeYolo {
		t.Fatalf("resumed = %q, mode = %s", resumed, a.options.Mode)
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

func TestWorkProgressGuardsAndNoDeadlock(t *testing.T) {
	var seen []tui.Work
	var callbackAgent string
	var a *app
	a = &app{ui: tui.UI{Work: func(w tui.Work) {
		callbackAgent = a.workAgent()
		seen = append(seen, w)
	}}}
	a.progress("ignored")
	if len(seen) != 0 {
		t.Fatalf("progress without cancel emitted %+v", seen)
	}
	a.setWork(tui.Work{Agent: "Orchestrator · fake/m", Cancel: func() {}})
	a.progress("Read file")
	if len(seen) != 2 || seen[1].Tool != "Read file" || callbackAgent != "Orchestrator · fake/m" {
		t.Fatalf("seen = %+v, callbackAgent = %q", seen, callbackAgent)
	}
	a.working("Subagent · alt/x")
	if len(seen) != 3 || seen[2].Agent != "Subagent · alt/x" || seen[2].Tool != "" || seen[2].Cancel == nil || callbackAgent != "Subagent · alt/x" {
		t.Fatalf("working() seen = %+v, callbackAgent = %q", seen, callbackAgent)
	}
	a.setWork(tui.Work{})
	a.progress("ignored after clear")
	if len(seen) != 4 {
		t.Fatalf("progress after clear emitted %+v", seen)
	}
}

func TestModelsAndNoArgModelCommands(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var output strings.Builder
	var published []string
	a.ui = tui.UI{
		Emit: captureUI(&output).Emit,
		Models: func(list []string) {
			published = list
		},
	}
	if handled, err := a.command(t.Context(), "/models"); !handled || err != nil {
		t.Fatalf("/models = %v, %v", handled, err)
	}
	wantModels := []string{"alt/x", "fake/m", "fake/n"}
	if !reflect.DeepEqual(published, wantModels) || strings.TrimSpace(output.String()) != strings.Join(wantModels, "\n") {
		t.Fatalf("published = %v, output = %q", published, output.String())
	}

	output.Reset()
	a.history.Observed = "obs-m"
	if handled, err := a.command(t.Context(), "/model"); !handled || err != nil {
		t.Fatalf("/model = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "Orchestrator · fake/obs-m" {
		t.Fatalf("no-arg /model with observed = %q", output.String())
	}

	output.Reset()
	a.history.Model, a.history.Observed = "", ""
	if handled, err := a.command(t.Context(), "/model"); !handled || err != nil {
		t.Fatalf("/model empty = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "Orchestrator · fake" {
		t.Fatalf("no-arg /model without model = %q", output.String())
	}
}

func TestBranchRefreshedAfterTurn(t *testing.T) {
	store := tempStore(t, true)
	gitRun(t, "checkout", "-b", "initial-branch")
	a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		gitRun(t, "checkout", "-b", "switched-branch")
		return "switched", nil
	}, nil)
	var statuses []tui.Status
	a.ui = tui.UI{Status: func(s tui.Status) { statuses = append(statuses, s) }}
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

type modeSetterAgent struct {
	fakeAgent
	setMode func(context.Context, harness.Mode) error
}

func (m *modeSetterAgent) SetMode(ctx context.Context, mode harness.Mode) error {
	return m.setMode(ctx, mode)
}

func TestCycleModeIdleAndPersists(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.options.Mode = harness.ModeAsk
	var opened []harness.Mode
	var reject harness.Mode
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		opened = append(opened, a.options.Mode)
		if a.options.Mode == reject {
			return nil, harness.ErrModeRejected
		}
		return &fakeAgent{id: "t1", model: model}, nil
	}
	var output strings.Builder
	var status tui.Status
	a.ui = tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(s tui.Status) { status = s },
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	for _, want := range []harness.Mode{harness.ModeAuto, harness.ModeYolo, harness.ModeAsk} {
		a.cycleMode(t.Context())
		if a.options.Mode != want || status.Mode != string(want) || status.PendingMode != "" {
			t.Fatalf("after cycle want %s, got mode=%s status=%+v", want, a.options.Mode, status)
		}
		if saved, err := store.Mode(); err != nil || saved != string(want) {
			t.Fatalf("persisted mode = %q, err=%v, want %q", saved, err, want)
		}
	}
	reject = harness.ModeAuto
	a.cycleMode(t.Context())
	if a.options.Mode != harness.ModeAsk || status.Mode != "ask" || status.PendingMode != "" {
		t.Fatalf("rejection altered mode: mode=%s status=%+v", a.options.Mode, status)
	}
	if saved, err := store.Mode(); err != nil || saved != "ask" {
		t.Fatalf("persisted mode after rejection = %q, err=%v", saved, err)
	}
	if !strings.Contains(output.String(), "mode rejected") {
		t.Fatalf("rejection not reported: %q", output.String())
	}
	if len(opened) != 5 {
		t.Fatalf("opened = %v", opened)
	}
}

func TestCycleModeLiveAndRejectionMidTurn(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.options.Mode = harness.ModeAsk
	if err := store.SaveMode("ask"); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	var status tui.Status
	a.ui = tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(s tui.Status) { status = s },
	}
	var setErr error
	a.agent = &modeSetterAgent{
		fakeAgent: fakeAgent{id: "p1", model: "m"},
		setMode:   func(context.Context, harness.Mode) error { return setErr },
	}
	a.agentMode = harness.ModeAsk
	a.inTurn = true
	a.turn = t.Context()

	a.cycleMode(t.Context())
	if a.options.Mode != harness.ModeAuto || status.Mode != "auto" || status.PendingMode != "" {
		t.Fatalf("live switch failed: mode=%s status=%+v", a.options.Mode, status)
	}
	if saved, err := store.Mode(); err != nil || saved != "auto" {
		t.Fatalf("persisted mode = %q, err=%v", saved, err)
	}
	if !strings.Contains(output.String(), "(applied live)") {
		t.Fatalf("missing applied live message: %q", output.String())
	}

	setErr = harness.ErrModeRejected
	a.cycleMode(t.Context())
	if a.options.Mode != harness.ModeAuto || status.Mode != "auto" || status.PendingMode != "" {
		t.Fatalf("rejected mid-turn switch altered mode: mode=%s status=%+v", a.options.Mode, status)
	}
	if saved, err := store.Mode(); err != nil || saved != "auto" {
		t.Fatalf("persisted mode after rejection = %q, err=%v", saved, err)
	}
	if !strings.Contains(output.String(), "mode rejected") {
		t.Fatalf("missing rejection message: %q", output.String())
	}
}

func TestCycleModePendingAndAutoApply(t *testing.T) {
	store := tempStore(t, false)
	var workerModes []harness.Mode
	var openedPrincipal []harness.Mode
	var a *app
	a = fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		a.cycleMode(t.Context())
		return "done", nil
	}, nil)
	a.options.Mode = harness.ModeAsk
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		openedPrincipal = append(openedPrincipal, a.options.Mode)
		return &fakeAgent{id: "p1", model: model, turn: func(string) (string, error) {
			a.cycleMode(t.Context())
			return "ok", nil
		}}, nil
	}
	var output strings.Builder
	var statuses []tui.Status
	a.ui = tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(s tui.Status) { statuses = append(statuses, s) },
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}

	a.inTurn = true
	a.turn = t.Context()
	a.cycleMode(t.Context())
	if a.options.Mode != harness.ModeAsk || a.pendingMode != harness.ModeAuto {
		t.Fatalf("want effective=ask pending=auto, got %s/%s", a.options.Mode, a.pendingMode)
	}
	a.cycleMode(t.Context())
	if a.pendingMode != harness.ModeYolo {
		t.Fatalf("want pending=yolo, got %s", a.pendingMode)
	}
	a.cycleMode(t.Context())
	if a.pendingMode != "" {
		t.Fatalf("cycling back to effective mode should clear pending, got %s", a.pendingMode)
	}
	a.inTurn = false

	if err := a.chat(t.Context(), "turn applying pending"); err != nil {
		t.Fatal(err)
	}
	if a.options.Mode != harness.ModeAuto || a.pendingMode != "" {
		t.Fatalf("pending mode not applied after turn: mode=%s pending=%s", a.options.Mode, a.pendingMode)
	}
	if !strings.Contains(output.String(), "(pending for next turn)") {
		t.Fatalf("missing pending message: %q", output.String())
	}
	sawPending := slices.ContainsFunc(statuses, func(s tui.Status) bool { return s.Mode == "ask" && s.PendingMode == "auto" })
	if !sawPending {
		t.Fatalf("status never reported pending mode: %+v", statuses)
	}
	if saved, err := store.Mode(); err != nil || saved != "auto" {
		t.Fatalf("persisted mode = %q, err=%v", saved, err)
	}

	a.options.Mode = harness.ModeAsk
	a.pendingMode = harness.ModeYolo
	a.inTurn = false
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		openedPrincipal = append(openedPrincipal, a.options.Mode)
		return &fakeAgent{id: "p2", model: model, turn: func(input string) (string, error) {
			if strings.HasPrefix(input, "Relay delegation ") {
				return "reported", nil
			}
			_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "task"})
			return "queued", err
		}}, nil
	}
	a.subagent = func(_ harness.Options, _ context.Context, _, _, _ string) (harness.Agent, error) {
		workerModes = append(workerModes, a.options.Mode)
		return &fakeAgent{id: "w1", model: "m", turn: func(string) (string, error) { return "worked", nil }}, nil
	}
	a.history.Jobs = nil
	a.coord.Restore(&session.History{Jobs: []session.Job{{ID: "j1", Harness: "fake", Model: "m", State: session.StateRunning}}})
	a.turn = t.Context()
	if _, _, err := a.worker(t.Context(), session.Job{ID: "j1", Harness: "fake", Model: "m", State: session.StateRunning}, "task", nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(workerModes, []harness.Mode{harness.ModeYolo}) || a.pendingMode != "" {
		t.Fatalf("pending mode not applied before worker: workerModes=%v pending=%s", workerModes, a.pendingMode)
	}
	if len(openedPrincipal) < 3 {
		t.Fatalf("expected principal reopen for pending modes, got %v", openedPrincipal)
	}
}

func TestLiveActivityRoutingAndNoPersistence(t *testing.T) {
	store := tempStore(t, false)
	var activities []harness.ActivityEvent
	var published [][]tui.JobView
	var a *app
	a = fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
		a.activity(harness.ActivityEvent{ID: "o1", Label: "go test ./...", Done: false})
		a.activity(harness.ActivityEvent{ID: "o1", Label: "go test ./...", Done: true})
		if strings.HasPrefix(input, "Relay delegation ") {
			return "reported", nil
		}
		_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "subtask"})
		return "queued", err
	}, nil)
	a.options.Mode = harness.ModeYolo
	a.ask = func(tui.Prompt) string { return "n" }
	a.ui = tui.UI{
		Activity: func(id, label string, done bool) {
			activities = append(activities, harness.ActivityEvent{ID: id, Label: label, Done: done})
		},
		Jobs: func(jobs []tui.JobView) {
			published = append(published, jobs)
		},
	}
	a.subagent = func(options harness.Options, _ context.Context, _, _, _ string) (harness.Agent, error) {
		return &fakeAgent{id: "w1", model: "m", turn: func(string) (string, error) {
			options.Activity(harness.ActivityEvent{ID: "s1", Label: "read foo.go", Done: false})
			options.Activity(harness.ActivityEvent{ID: "s1", Label: "read foo.go", Done: true})
			options.Approve(harness.Permission{Action: "run a command", Detail: "git push", Grant: "git push"})
			return "done", nil
		}}, nil
	}
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}

	if len(activities) < 2 || activities[0].ID != "o1" || activities[0].Done || !activities[1].Done {
		t.Fatalf("orchestrator activities = %+v", activities)
	}
	if slices.ContainsFunc(a.history.Entries, func(e session.Entry) bool { return strings.Contains(e.Text, "go test ./...") || strings.Contains(e.Title, "go test ./...") }) {
		t.Fatalf("live activity leaked into persisted history entries: %+v", a.history.Entries)
	}
	saved, _, err := store.List()
	if err != nil || len(saved) != 1 {
		t.Fatalf("saved sessions = %+v, err=%v", saved, err)
	}
	if slices.ContainsFunc(saved[0].Entries, func(e session.Entry) bool { return strings.Contains(e.Text, "go test ./...") || strings.Contains(e.Title, "go test ./...") }) {
		t.Fatalf("live activity persisted in session JSON: %+v", saved[0].Entries)
	}
	if len(published) == 0 {
		t.Fatal("jobs were never published")
	}
	last := published[len(published)-1]
	if len(last) != 0 {
		t.Fatalf("completed job stayed in live job bar = %+v", last)
	}
	sawLiveActivityAndDenial := slices.ContainsFunc(published, func(list []tui.JobView) bool {
		return len(list) == 1 &&
			list[0].State == "running" &&
			reflect.DeepEqual(list[0].Activity, []tui.JobActivity{{ID: "s1", Label: "read foo.go", Done: true}}) &&
			reflect.DeepEqual(list[0].Denied, []string{"run a command: git push"})
	})
	if !sawLiveActivityAndDenial {
		t.Fatalf("live activity and denied action not published while running: %+v", published)
	}
	if len(a.history.Jobs) != 1 || a.history.Jobs[0].State != session.StateCompleted || a.history.Jobs[0].Result != "done" || a.history.Jobs[0].Observed != "m" {
		t.Fatalf("history job = %+v", a.history.Jobs)
	}
}

type skillsAgent struct {
	fakeAgent
	skills []harness.Skill
}

func (s *skillsAgent) Skills() []harness.Skill { return s.skills }

func TestSkillCommandListingFilteringAndPassthrough(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.skills = map[string][]harness.Skill{
		"fake": {
			{Name: "review", Description: "Inspect diffs"},
			{Name: "bare", Description: ""},
		},
	}
	var output strings.Builder
	var published [][]tui.Skill
	a.ui = tui.UI{
		Emit:   captureUI(&output).Emit,
		Skills: func(list []tui.Skill) { published = append(published, list) },
	}
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		if name == "alt" {
			return &skillsAgent{
				fakeAgent: fakeAgent{id: "alt-1", model: model},
				skills:    []harness.Skill{{Name: "plan", Description: "Outline steps"}},
			}, nil
		}
		return &fakeAgent{id: "fake-1", model: model}, nil
	}

	if handled, err := a.command(t.Context(), "/skill"); !handled || err != nil {
		t.Fatalf("/skill = %v, %v", handled, err)
	}
	if !strings.Contains(output.String(), "/review · Inspect diffs") || !strings.Contains(output.String(), "/bare") {
		t.Fatalf("unexpected /skill output:\n%s", output.String())
	}

	output.Reset()
	if handled, err := a.command(t.Context(), "/skill diffs"); !handled || err != nil {
		t.Fatalf("/skill diffs = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "/review · Inspect diffs" {
		t.Fatalf("filtered /skill output = %q", output.String())
	}

	output.Reset()
	if handled, err := a.command(t.Context(), "/skill nope"); !handled || err != nil {
		t.Fatalf("/skill nope = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "No matching skills." {
		t.Fatalf("unmatched /skill output = %q", output.String())
	}

	if handled, err := a.command(t.Context(), "/review main.go"); handled || err != nil {
		t.Fatalf("active skill should pass through to chat, got handled=%v err=%v", handled, err)
	}
	if handled, err := a.command(t.Context(), "/plan task"); !handled || err == nil || !strings.Contains(err.Error(), "unknown command /plan") {
		t.Fatalf("inactive skill should be rejected, got handled=%v err=%v", handled, err)
	}
	if handled, err := a.command(t.Context(), "/typo"); !handled || err == nil || !strings.Contains(err.Error(), "unknown command /typo") {
		t.Fatalf("unknown command should be rejected, got handled=%v err=%v", handled, err)
	}

	if err := a.open(t.Context(), "alt", "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(published) == 0 || !reflect.DeepEqual(published[len(published)-1], []tui.Skill{{Name: "plan", Description: "Outline steps"}}) {
		t.Fatalf("skills not refreshed via live agent fallback on open: %+v", published)
	}
	if handled, err := a.command(t.Context(), "/plan task"); handled || err != nil {
		t.Fatalf("switched active skill should pass through to chat, got handled=%v err=%v", handled, err)
	}

	a.skills = map[string][]harness.Skill{}
	a.agent = &fakeAgent{id: "empty-1", model: "m"}
	a.history.Harness = "empty"
	output.Reset()
	if handled, err := a.command(t.Context(), "/skill"); !handled || err != nil {
		t.Fatalf("empty /skill = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "No skills available for empty." {
		t.Fatalf("empty harness /skill output = %q", output.String())
	}

	a.history.Harness = ""
	output.Reset()
	if handled, err := a.command(t.Context(), "/skill"); !handled || err != nil {
		t.Fatalf("no-harness /skill = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "No skills available." {
		t.Fatalf("no harness /skill output = %q", output.String())
	}

	a.publishSkills()
	if len(published[len(published)-1]) != 0 {
		t.Fatalf("switching to skill-less harness should publish empty slice, got %+v", published[len(published)-1])
	}
}

func TestLiveActivityRepeatedIDAppendsNewJobRow(t *testing.T) {
	a := &app{ui: tui.UI{}}
	report := a.activityFor("j1")
	report(harness.ActivityEvent{ID: "t1", Label: "first call", Done: false})
	report(harness.ActivityEvent{ID: "t1", Label: "first call", Done: true})
	report(harness.ActivityEvent{ID: "t1", Label: "second call", Done: false})
	got := a.jobActivity["j1"]
	if len(got) != 2 {
		t.Fatalf("expected 2 job activity rows, got %+v", got)
	}
	if got[0].Label != "first call" || !got[0].Done {
		t.Fatalf("completed row was overwritten: %+v", got[0])
	}
	if got[1].Label != "second call" || got[1].Done {
		t.Fatalf("new row wrong: %+v", got[1])
	}
}

func TestCycleModeConcurrentWithTurnAndModel(t *testing.T) {
	uninit := &app{store: tempStore(t, false), ui: tui.UI{}}
	uninit.cycleMode(t.Context())

	store := tempStore(t, false)
	started := make(chan struct{})
	release := make(chan struct{})
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.options.Mode = harness.ModeAsk
	a.ui = tui.UI{
		Emit:   func(tui.Entry) {},
		Status: func(tui.Status) {},
		Models: func([]string) {},
		Skills: func([]tui.Skill) {},
		Work:   func(tui.Work) {},
		Jobs:   func([]tui.JobView) {},
	}
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		return &modeSetterAgent{
			fakeAgent: fakeAgent{
				id:    "p-" + name + "-" + model,
				model: model,
				turn: func(string) (string, error) {
					select {
					case <-started:
					default:
						close(started)
					}
					<-release
					a.observe()
					return "ok", nil
				},
			},
			setMode: func(context.Context, harness.Mode) error { return nil },
		}, nil
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	chatErr := make(chan error, 1)
	go func() {
		defer wg.Done()
		chatErr <- a.chat(t.Context(), "concurrent turn")
	}()
	<-started
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.cycleMode(t.Context())
			_ = a.cancelled()
			a.updateStatus()
		}()
	}
	close(release)
	wg.Wait()
	if err := <-chatErr; err != nil {
		t.Fatal(err)
	}

	var modelWG sync.WaitGroup
	modelWG.Add(2)
	go func() {
		defer modelWG.Done()
		_, _ = a.command(t.Context(), "/model fake/n")
	}()
	go func() {
		defer modelWG.Done()
		a.cycleMode(t.Context())
	}()
	modelWG.Wait()
}

func TestCrossProviderSubagentModeRollback(t *testing.T) {
	store := tempStore(t, false)
	if err := store.SaveMode("ask"); err != nil {
		t.Fatal(err)
	}
	var a *app
	var openedModes []harness.Mode
	var output strings.Builder
	var status tui.Status
	a = fakeApp(t, store, session.History{}, nil, nil)
	a.options.Mode = harness.ModeAsk
	a.ui = tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(s tui.Status) { status = s },
	}
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		mode := a.options.Mode
		openedModes = append(openedModes, mode)
		if mode == harness.ModeAuto {
			return nil, harness.ErrModeRejected
		}
		return &fakeAgent{
			id:    "p1",
			model: model,
			turn: func(input string) (string, error) {
				if strings.HasPrefix(input, "Relay delegation ") {
					return "resumed ok", nil
				}
				_, err := a.coord.Delegate(session.Request{Harness: "alt", Model: "x", Task: "work"})
				return "queued", err
			},
		}, nil
	}
	a.subagent = func(_ harness.Options, _ context.Context, _, model, _ string) (harness.Agent, error) {
		return &modeSetterAgent{
			fakeAgent: fakeAgent{
				id:    "w1",
				model: model,
				turn: func(string) (string, error) {
					a.cycleMode(t.Context())
					return "sub done", nil
				},
			},
			setMode: func(context.Context, harness.Mode) error { return nil },
		}, nil
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.chat(t.Context(), "run delegated task"); err != nil {
		t.Fatal(err)
	}
	if a.options.Mode != harness.ModeAsk || status.Mode != "ask" {
		t.Fatalf("expected rollback to ask, got mode=%s status=%+v", a.options.Mode, status)
	}
	if saved, err := store.Mode(); err != nil || saved != "ask" {
		t.Fatalf("expected mode.json rolled back to ask, got %q err=%v", saved, err)
	}
	if !strings.Contains(output.String(), "mode is still ask:") {
		t.Fatalf("missing rollback error message: %q", output.String())
	}
	if count(a.history.Entries, "resumed ok") != 1 {
		t.Fatalf("orchestrator did not resume cleanly after rollback: %+v", a.history.Entries)
	}
	if !slices.Equal(openedModes, []harness.Mode{harness.ModeAsk, harness.ModeAuto, harness.ModeAsk}) {
		t.Fatalf("openedModes = %v, want [ask auto ask]", openedModes)
	}
}

type dynamicSkillsAgent struct {
	fakeAgent
	mu     sync.Mutex
	skills []harness.Skill
}

func (d *dynamicSkillsAgent) Skills() []harness.Skill {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.skills)
}

func (d *dynamicSkillsAgent) setSkills(list []harness.Skill) {
	d.mu.Lock()
	d.skills = list
	d.mu.Unlock()
}

func TestSkillCommandPublishesLateLiveSkills(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.skills = map[string][]harness.Skill{}
	var published [][]tui.Skill
	a.ui = tui.UI{
		Emit:   func(tui.Entry) {},
		Skills: func(list []tui.Skill) { published = append(published, list) },
	}
	dyn := &dynamicSkillsAgent{fakeAgent: fakeAgent{id: "agy-1", model: "m"}}
	dyn.turn = func(string) (string, error) {
		dyn.setSkills([]harness.Skill{{Name: "deploy", Description: "Deploy app"}})
		return "ok", nil
	}
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return dyn, nil
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	if len(published[len(published)-1]) != 0 {
		t.Fatalf("expected empty skills on initial open, got %+v", published)
	}

	dyn.setSkills([]harness.Skill{{Name: "review", Description: "Review diff"}})
	if handled, err := a.command(t.Context(), "/skill"); !handled || err != nil {
		t.Fatalf("/skill = %v, %v", handled, err)
	}
	wantReview := []tui.Skill{{Name: "review", Description: "Review diff"}}
	if !reflect.DeepEqual(published[len(published)-1], wantReview) {
		t.Fatalf("expected /skill to publish late skills, got %+v", published)
	}

	if err := a.chat(t.Context(), "trigger turn"); err != nil {
		t.Fatal(err)
	}
	wantDeploy := []tui.Skill{{Name: "deploy", Description: "Deploy app"}}
	if !reflect.DeepEqual(published[len(published)-1], wantDeploy) {
		t.Fatalf("expected chat() to publish late skills after turn, got %+v", published)
	}
}

func TestUsageCommand(t *testing.T) {
	t.Run("no authenticated providers", func(t *testing.T) {
		var out strings.Builder
		a := &app{ui: captureUI(&out)}
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage = %v, %v", handled, err)
		}
		if !strings.Contains(out.String(), "No authenticated providers available.") {
			t.Fatalf("unexpected output: %q", out.String())
		}

		out.Reset()
		a.coord = session.New(map[string][]string{"empty": {}})
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage empty = %v, %v", handled, err)
		}
		if !strings.Contains(out.String(), "No authenticated providers available.") {
			t.Fatalf("unexpected empty-models output: %q", out.String())
		}
	})

	t.Run("formats groups plan percentages reset times errors and notes", func(t *testing.T) {
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.Local)
		sameDay := time.Date(2026, 12, 22, 17, 30, 0, 0, time.Local)
		otherDay := time.Date(2026, 12, 27, 9, 15, 0, 0, time.Local)

		got := formatUsage([]harness.ProviderUsage{
			{
				Provider: "codex",
				Plan:     "plus",
				Groups: []harness.UsageGroup{
					{
						Windows: []harness.UsageWindow{
							{Label: "5h", UsedPercent: 16.4, ResetsAt: sameDay},
							{Label: "weekly", UsedPercent: 42, ResetsAt: otherDay},
						},
					},
				},
			},
			{
				Provider: "claude",
				Plan:     "pro",
				Note:     "rate limits unavailable in this CLI version",
			},
			{
				Provider: "agy",
				Groups: []harness.UsageGroup{
					{
						Name: "Gemini Models",
						Windows: []harness.UsageWindow{
							{Label: "5h", UsedPercent: 25, ResetsAt: sameDay},
						},
					},
					{
						Name: "Claude and GPT models",
						Windows: []harness.UsageWindow{
							{Label: "5h", UsedPercent: 0},
						},
					},
				},
			},
			{
				Provider: "broken",
				Err:      "connection timed out",
			},
		}, now)

		want := strings.Join([]string{
			"codex (plus)\n  5h: 16% used (84% left) · resets 17:30\n  weekly: 42% used (58% left) · resets Dec 27 09:15",
			"claude (pro)\n  rate limits unavailable in this CLI version",
			"agy\n  Gemini Models\n    5h: 25% used (75% left) · resets 17:30\n  Claude and GPT models\n    5h: 0% used (100% left)",
			"broken\n  error: connection timed out",
		}, "\n\n")
		if got != want {
			t.Fatalf("formatUsage mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("queries available providers and sets work state", func(t *testing.T) {
		var out strings.Builder
		var works []tui.Work
		var gotNames []string
		a := &app{
			coord: session.New(map[string][]string{"codex": {"gpt"}, "claude": {"sonnet"}, "empty": {}}),
			ui: tui.UI{
				Emit: captureUI(&out).Emit,
				Work: func(w tui.Work) { works = append(works, w) },
			},
			usage: func(ctx context.Context, names []string) []harness.ProviderUsage {
				gotNames = slices.Clone(names)
				return []harness.ProviderUsage{
					{
						Provider: "codex",
						Plan:     "plus",
						Groups: []harness.UsageGroup{
							{Windows: []harness.UsageWindow{{Label: "5h", UsedPercent: 10}}},
						},
					},
					{
						Provider: "claude",
						Err:      "timeout",
					},
				}
			},
		}
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage = %v, %v", handled, err)
		}
		if !slices.Equal(gotNames, []string{"claude", "codex"}) {
			t.Fatalf("queried providers = %v, want [claude codex]", gotNames)
		}
		if len(works) != 2 || works[0].Agent != "Usage" || works[0].Cancel == nil || works[1].Agent != "" {
			t.Fatalf("unexpected work lifecycle: %+v", works)
		}
		if !strings.Contains(out.String(), "codex (plus)") || !strings.Contains(out.String(), "5h: 10% used (90% left)") || !strings.Contains(out.String(), "claude\n  error: timeout") {
			t.Fatalf("unexpected output:\n%s", out.String())
		}
	})

	t.Run("cancel via Work.Cancel", func(t *testing.T) {
		var out strings.Builder
		var works []tui.Work
		a := &app{
			coord: session.New(map[string][]string{"codex": {"gpt"}}),
			ui: tui.UI{
				Emit: captureUI(&out).Emit,
				Work: func(w tui.Work) {
					works = append(works, w)
					if w.Cancel != nil {
						w.Cancel()
					}
				},
			},
			usage: func(ctx context.Context, names []string) []harness.ProviderUsage {
				<-ctx.Done()
				return []harness.ProviderUsage{{Provider: "codex", Err: ctx.Err().Error()}}
			},
		}
		if handled, err := a.command(t.Context(), "/usage"); !handled || err != nil {
			t.Fatalf("/usage cancel = %v, %v", handled, err)
		}
		if len(works) != 2 || works[1].Cancel != nil {
			t.Fatalf("work not cleared after cancel: %+v", works)
		}
		if strings.TrimSpace(out.String()) != "Usage check cancelled." {
			t.Fatalf("unexpected cancel output: %q", out.String())
		}
	})
}

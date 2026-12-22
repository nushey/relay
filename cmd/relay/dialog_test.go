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
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestEndOfInputCancelsPrompts(t *testing.T) {
	input := bufio.NewScanner(strings.NewReader("choice\n"))
	if got := readInput(input, tui.Question); got != "choice" {
		t.Fatal(got)
	}
	for _, kind := range []tui.Kind{tui.Question, tui.Permission, tui.Confirm} {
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
		if e.Title != "" && (e.Role == tui.RoleDiff || e.Role == tui.RoleSubagent) {
			out.WriteString(e.Title + "\n")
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
	a.subagent = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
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
	var output strings.Builder
	replies := []string{"9", "1, 3", "s3cr3t", "custom, text", "y"}
	a := &app{ui: captureUI(&output), ask: func(p tui.Prompt) string {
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

func TestDefaultCommandFlatKeysOnly(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	var output strings.Builder
	a.ui = captureUI(&output)
	for _, bad := range []string{"/default role:review fake/m", "/default level:high fake/m", "/default role:review+high fake/m"} {
		if handled, err := a.command(t.Context(), bad); !handled || err == nil {
			t.Fatalf("%q should be rejected, got handled=%v err=%v", bad, handled, err)
		}
	}
	if handled, err := a.command(t.Context(), "/default review x"); !handled || err != nil {
		t.Fatalf("/default review x failed: %v %v", handled, err)
	}
	if a.coord.Defaults["review"] != "alt/x" {
		t.Fatalf("Defaults = %v", a.coord.Defaults)
	}
	if handled, err := a.command(t.Context(), "/default review -"); !handled || err != nil {
		t.Fatalf("clear default failed: %v %v", handled, err)
	}
	if _, ok := a.coord.Defaults["review"]; ok {
		t.Fatalf("default not cleared: %v", a.coord.Defaults)
	}
	for _, removed := range []string{"/resources", "/prefer * fake/m", "/once fake/m", "/recover abc", "/agent fake/m"} {
		if handled, err := a.command(t.Context(), removed); !handled || err == nil || !strings.Contains(err.Error(), "unknown command") {
			t.Fatalf("removed command %q = %v, %v", removed, handled, err)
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
	a.subagent = func(context.Context, string, string, string) (harness.Agent, error) {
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

	a.subagent = func(ctx context.Context, _, _, _ string) (harness.Agent, error) {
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
	a.subagent = func(context.Context, string, string, string) (harness.Agent, error) {
		return &fakeAgent{id: "worker", model: "m", turn: func(string) (string, error) {
			a.approve(harness.Permission{Action: "run a command", Detail: "git push", Grant: "git push"})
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
	if !strings.Contains(output.String(), "Subagent · fake/m wants to run a command:\ngit push") {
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

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/testkit"
	"github.com/nushey/relay/internal/tui"
)

func captureUI(out *strings.Builder) tui.UI {
	ui, _ := tui.PlainOutput(out)
	return ui
}

func (a *app) setUI(ui tui.UI) {
	a.ui, a.prompter.ui, a.activity.ui = ui, ui, ui
}

func fakeApp(t *testing.T, store *session.Store, history session.History, principal func(*app, string) (string, error), sub func(resume, task string) (string, error)) *app {
	t.Helper()
	a := newApp(store, func(tui.Prompt) string { return "" }, tui.UI{})
	history.Harness, history.Model = "fake", "m"
	a.conversation.load(history)
	a.coord = session.New(map[string][]string{"fake": {"m", "n"}, "alt": {"x"}})
	a.coord.Restore(&history)
	a.conversation.agent = &harnesstest.Agent{NativeID: "principal", ModelName: "m", OnTurn: func(_ context.Context, input string) (string, error) { return principal(a, input) }}
	a.subagent = func(_ context.Context, _ harness.Options, name, model, resume string) (harness.Agent, error) {
		id := resume
		if id == "" {
			id = "native-9"
		}
		return &harnesstest.Agent{NativeID: id, ModelName: "m", OnTurn: func(_ context.Context, task string) (string, error) { return sub(resume, task) }}, nil
	}
	return a
}

func (a *app) framedInput(text string) string {
	return workModeInstructions(a.conversation.workMode()) + instructions + text
}

func (a *app) framedHandoff(handoff, text string) string {
	return workModeInstructions(a.conversation.workMode()) + handoff + "\n\n" + instructions + text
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

func tempStore(t *testing.T, repository bool) *session.Store {
	t.Helper()
	testkit.IsolateConfig(t)
	t.Chdir(t.TempDir())
	if repository {
		t.Chdir(testkit.InitRepo(t))
		if err := os.WriteFile("base.txt", []byte("base\n"), 0600); err != nil {
			t.Fatal(err)
		}
		testkit.Git(t, "add", ".")
		testkit.Git(t, "commit", "-m", "baseline")
	}
	store, err := session.OpenStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return store
}

type recorder struct {
	agents []*harnesstest.Agent
	inputs map[string][]string
	model  string
	fail   bool
}

func (r *recorder) open(_ context.Context, name, model, resume string) (harness.Agent, error) {
	if r.fail {
		return nil, errors.New("cannot start")
	}
	id := fmt.Sprintf("thread-%d", len(r.agents)+1)
	agent := &harnesstest.Agent{NativeID: id, ModelName: r.model}
	agent.OnTurn = func(_ context.Context, input string) (string, error) {
		r.inputs[id] = append(r.inputs[id], input)
		agent.ModelName = "observed-" + name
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
	if a.coord.Principal == nil || a.conversation.history.Principal == nil {
		t.Fatal("orchestrator not paused", a.conversation.history.Entries)
	}
	return a, &inputs
}

type parallelRun struct {
	*app
	mu      sync.Mutex
	output  strings.Builder
	returns []string
	status  tui.Status
	cancel  func()
}

func (r *parallelRun) log() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.output.String()
}

type workerFunc func(ctx context.Context, options harness.Options, task string) (string, error)

func parallelApp(t *testing.T, repository bool, access session.Access, tasks []string, work workerFunc) *parallelRun {
	t.Helper()
	r := &parallelRun{}
	queued := false
	r.app = fakeApp(t, tempStore(t, repository), session.History{}, func(a *app, input string) (string, error) {
		if queued {
			r.returns = append(r.returns, input)
			return "reported", nil
		}
		queued = true
		for _, task := range tasks {
			if _, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: task, Access: access}); err != nil {
				return "", err
			}
		}
		return "queued", nil
	}, nil)
	r.wire(t, work)
	ui := r.ui
	ui.Status = func(s tui.Status) {
		r.mu.Lock()
		r.status = s
		r.mu.Unlock()
	}
	r.setUI(ui)
	return r
}

func (r *parallelRun) wire(t *testing.T, work workerFunc) {
	t.Helper()
	capture := captureUI(&r.output)
	r.setUI(tui.UI{
		Emit: func(e tui.Entry) {
			r.mu.Lock()
			defer r.mu.Unlock()
			capture.Emit(e)
		},
		Work: func(w tui.Work) {
			r.mu.Lock()
			if w.Cancel != nil {
				r.cancel = w.Cancel
			}
			r.mu.Unlock()
		},
	})
	r.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(ctx context.Context, task string) (string, error) {
			return work(ctx, options, task)
		}}, nil
	}
}

func (r *parallelRun) run(t *testing.T, input string) {
	t.Helper()
	if err := r.chat(t.Context(), input); err != nil {
		t.Fatal(err)
	}
}

func (r *parallelRun) job(t *testing.T, task string) session.Job {
	t.Helper()
	i := slices.IndexFunc(r.conversation.history.Jobs, func(j session.Job) bool { return j.Task == task })
	if i < 0 {
		t.Fatalf("no job %q in %+v", task, r.conversation.history.Jobs)
	}
	return r.conversation.history.Jobs[i]
}

func barrier(n int) func() error {
	var mu sync.Mutex
	open := make(chan struct{})
	return func() error {
		mu.Lock()
		n--
		if n == 0 {
			close(open)
		}
		mu.Unlock()
		select {
		case <-open:
			return nil
		case <-time.After(10 * time.Second):
			return errors.New("workers did not run concurrently")
		}
	}
}

func writerApp(t *testing.T, work func(ctx context.Context, options harness.Options, task string) (string, error), batches ...[]string) *parallelRun {
	t.Helper()
	r := &parallelRun{}
	turns := 0
	r.app = fakeApp(t, tempStore(t, true), session.History{}, func(a *app, input string) (string, error) {
		if !strings.HasPrefix(input, a.framedInput("")) {
			r.returns = append(r.returns, input)
			return "reported", nil
		}
		tasks := batches[turns]
		turns++
		for _, task := range tasks {
			access := session.AccessWrite
			if strings.HasPrefix(task, "read") {
				access = session.AccessRead
			}
			if _, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: task, Access: access}); err != nil {
				return "", err
			}
		}
		return "queued", nil
	}, nil)
	r.wire(t, work)
	r.prepareWorktrees(t.Context())
	if !r.coord.WorktreesSupported {
		t.Skip("Git 2.38 or newer required")
	}
	return r
}

func (r *parallelRun) trackWorkers() (take func() []string) {
	var mu sync.Mutex
	var ran []string
	open := r.subagent
	r.subagent = func(ctx context.Context, options harness.Options, name, model, resume string) (harness.Agent, error) {
		agent, err := open(ctx, options, name, model, resume)
		if err != nil {
			return nil, err
		}
		worker := agent.(*harnesstest.Agent)
		turn := worker.OnTurn
		worker.OnTurn = func(ctx context.Context, task string) (string, error) {
			mu.Lock()
			ran = append(ran, taskName(task)+" "+name+"/"+model)
			mu.Unlock()
			return turn(ctx, task)
		}
		return worker, nil
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		got := ran
		ran = nil
		slices.Sort(got)
		return got
	}
}

func taskName(task string) string { return task[strings.LastIndex(task, "\n")+1:] }

func put(dir, name, content string) error {
	return os.WriteFile(filepath.Join(dir, name), []byte(content), 0600)
}

func expectFile(t *testing.T, name, want string) {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil || string(data) != want {
		t.Fatalf("%s = %q, %v; want %q", name, data, err, want)
	}
}

func commitFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := put(".", name, content); err != nil {
			t.Fatal(err)
		}
	}
	testkit.Git(t, "add", ".")
	testkit.Git(t, "commit", "-m", "fixture")
}

func (r *parallelRun) expectWorktrees(t *testing.T, want int) {
	t.Helper()
	if got := r.preservedWorktrees(); len(got) != want {
		t.Fatalf("worktrees = %q, want %d\n%s", got, want, r.log())
	}
}

func (r *parallelRun) expectPatch(t *testing.T, job session.Job, contains string) {
	t.Helper()
	data, err := os.ReadFile(job.PatchPath)
	if err != nil || !strings.Contains(string(data), contains) {
		t.Fatalf("patch of %+v = %q, %v", job, data, err)
	}
}

func overtake(mu *sync.Mutex, compete func()) <-chan struct{} {
	done := make(chan struct{})
	run := func() {
		compete()
		close(done)
	}
	if mu.TryLock() {
		mu.Unlock()
		run()
	} else {
		go run()
	}
	return done
}

type runHooks func(context.Context, session.Job, string) (string, string, error)

func (runHooks) Prepare(context.Context, []session.Job) (session.BatchPlan, error) {
	return session.BatchPlan{}, nil
}

func (h runHooks) Run(ctx context.Context, _ session.BatchPlan, job session.Job, task string) (string, string, error) {
	return h(ctx, job, task)
}

func (runHooks) Integrate(context.Context, session.BatchPlan, []session.Job) (session.BatchOutcome, error) {
	return session.BatchOutcome{}, nil
}

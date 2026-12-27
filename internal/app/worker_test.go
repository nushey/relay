package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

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
				return "", err
			}
			return "partial", harness.ErrQuota
		}
		return "finished", nil
	})
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if len(a.coord.PausedJobs) == 0 || a.conversation.history.Jobs[0].State != session.StatePaused {
		t.Fatal("delegation not paused", a.conversation.history.Jobs)
	}
	id := a.conversation.history.Jobs[0].ID
	if err := a.chat(t.Context(), "/retry fake/n"); err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 || turns != 2 || len(a.coord.PausedJobs) > 0 {
		t.Fatal(tasks, turns)
	}
	for _, want := range []string{"Relay handoff", "go", "inspect the working tree", "original task"} {
		if !strings.Contains(tasks[1], want) {
			t.Fatalf("retry missing %q:\n%s", want, tasks[1])
		}
	}
	if strings.Contains(tasks[1], "work.txt") {
		t.Fatal(tasks[1])
	}
	if len(a.conversation.history.Jobs) != 1 || a.conversation.history.Jobs[0].ID != id || a.conversation.history.Jobs[0].State != session.StateCompleted {
		t.Fatal(a.conversation.history.Jobs)
	}
}

func TestParallelPartialQuotaAndRetry(t *testing.T) {
	var mu sync.Mutex
	exhausted := map[string]bool{"a": true, "b": true}
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b", "c"}, func(_ context.Context, _ harness.Options, task string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		name := task[strings.LastIndex(task, "\n")+1:]
		if exhausted[name] {
			exhausted[name] = false
			return "", &harness.Error{Kind: harness.KindQuota}
		}
		return "done", nil
	})
	a.run(t, "review")
	saved, _, err := a.store.List()
	if err != nil || len(saved) != 1 || len(saved[0].PausedJobs) != 2 || len(saved[0].Batch) != 3 || len(a.returns) != 0 {
		t.Fatalf("saved = %+v err=%v", saved, err)
	}
	b := a.job(t, "b")
	a.run(t, "/retry "+b.ID+" alt/x")
	if a.job(t, "b").State != session.StateCompleted || a.job(t, "a").State != session.StatePaused || len(a.returns) != 0 {
		t.Fatalf("jobs = %+v", a.conversation.history.Jobs)
	}
	if saved, _, _ = a.store.List(); len(saved[0].PausedJobs) != 1 {
		t.Fatalf("paused = %+v", saved[0].PausedJobs)
	}
	a.run(t, "/retry alt/x")
	if a.job(t, "a").State != session.StateCompleted || len(a.returns) != 1 || len(a.coord.Snapshot().PausedJobs) != 0 {
		t.Fatalf("jobs = %+v returns = %q", a.conversation.history.Jobs, a.returns)
	}
	for _, job := range a.conversation.history.Jobs {
		if !strings.Contains(a.returns[0], job.ID) {
			t.Fatalf("return prompt misses %s: %q", job.ID, a.returns[0])
		}
	}
}

func TestWorktreeQuotaAndRetry(t *testing.T) {
	var mu sync.Mutex
	exhausted := map[string]bool{"b": true, "c": true, "d": true}
	dirs := map[string]string{}
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		name := taskName(task)
		mu.Lock()
		defer mu.Unlock()
		dirs[name] = options.WorkDir
		if exhausted[name] {
			exhausted[name] = false
			return "", errors.Join(&harness.Error{Kind: harness.KindQuota}, put(cmp.Or(options.WorkDir, "."), name+".partial", "half\n"))
		}
		return "done", put(cmp.Or(options.WorkDir, "."), name+".txt", name+"\n")
	}, []string{"a", "b", "c", "d"})
	r.run(t, "write")
	expectFile(t, "a.txt", "a\n")
	b := r.job(t, "b")
	if b.State != session.StatePaused || len(r.coord.Snapshot().PausedJobs) != 3 || len(r.returns) != 0 {
		t.Fatalf("jobs = %+v", r.conversation.history.Jobs)
	}
	r.expectPatch(t, b, "b.partial")
	r.expectWorktrees(t, 0)
	r.run(t, "/retry "+b.ID+" alt/x")
	expectFile(t, "b.txt", "b\n")
	if dirs["b"] != "" || r.job(t, "b").State != session.StateCompleted || len(r.coord.Snapshot().PausedJobs) != 2 {
		t.Fatalf("single retry: dir = %q jobs = %+v", dirs["b"], r.conversation.history.Jobs)
	}
	r.run(t, "/retry alt/x")
	expectFile(t, "c.txt", "c\n")
	expectFile(t, "d.txt", "d\n")
	if dirs["c"] == "" || dirs["d"] == "" || len(r.returns) != 1 || strings.Contains(r.returns[0], "Delegation is disabled") {
		t.Fatalf("dirs = %v returns = %q", dirs, r.returns)
	}
	r.expectWorktrees(t, 0)
}

func TestWorkerReleasesItsOpeningContext(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var opened context.Context
	var during error
	a.subagent = func(ctx context.Context, _ harness.Options, _, model, _ string) (harness.Agent, error) {
		opened = ctx
		return &harnesstest.Agent{ModelName: model, OnTurn: func(context.Context, string) (string, error) {
			during = opened.Err()
			return "done", nil
		}}, nil
	}
	a.modes.turn = t.Context()
	if _, _, err := a.worker(t.Context(), session.Job{ID: "j1", Harness: "fake", Model: "m", Access: session.AccessRead}, "task", nil); err != nil {
		t.Fatal(err)
	}
	if during != nil || opened.Err() == nil {
		t.Fatalf("during the turn: %v, after the job: %v", during, opened.Err())
	}
}

type closeWaitingAgent struct {
	*harnesstest.Agent
	wait func()
}

func (a closeWaitingAgent) Close() {
	a.wait()
	a.Agent.Close()
}

func within(t *testing.T, signal <-chan struct{}, failure string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Error(failure)
	}
}

func TestDeadWorkerEndsItsOpenPrompt(t *testing.T) {
	for name, request := range map[string]func(harness.Host) bool{
		"approval": func(h harness.Host) bool {
			return h.Approve(harness.Permission{Action: "run a command", Detail: "git push", Grant: "git push"})
		},
		"question": func(h harness.Host) bool {
			_, ok := h.Ask([]harness.Question{{ID: "q", Text: "Continue?"}})
			return ok
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := parallelApp(t, false, session.AccessRead, []string{"a"}, nil)
			shown, answer, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
			allowed := false
			a.prompter.ask = func(p tui.Prompt) string {
				close(shown)
				select {
				case <-p.Ctx.Done():
				case <-answer:
				}
				return ""
			}
			a.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
				return closeWaitingAgent{&harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(context.Context, string) (string, error) {
					go func() {
						allowed = request(options.Host)
						close(returned)
					}()
					<-shown
					return "", errors.New("CLI died")
				}}, func() {
					within(t, returned, "the job waits for an answer to a dead worker's prompt")
					close(answer)
					<-returned
				}}, nil
			}
			a.run(t, "review")
			if job := a.job(t, "a"); allowed || job.State != session.StateFailed || job.Error != "CLI died" || job.Denied != nil {
				t.Fatalf("allowed = %t job = %+v", allowed, job)
			}
		})
	}
}

func TestDeadWorkerWithdrawsItsQueuedPrompt(t *testing.T) {
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b"}, nil)
	shown, closed := make(chan struct{}), make(chan struct{})
	var asked []string
	permission := func(name string) harness.Permission {
		return harness.Permission{Action: "run a command", Detail: name, Grant: name}
	}
	a.prompter.ask = func(p tui.Prompt) string {
		asked = append(asked, p.Detail)
		if p.Detail != "a" {
			return "n"
		}
		close(shown)
		within(t, closed, "the dead worker waits behind another worker's prompt")
		return "s"
	}
	a.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
		returned := make(chan struct{})
		dead := false
		agent := &harnesstest.Agent{NativeID: "w", ModelName: model, OnTurn: func(_ context.Context, task string) (string, error) {
			if taskName(task) == "a" {
				if !options.Host.Approve(permission("a")) {
					return "", errors.New("other worker's prompt refused")
				}
				return "done", nil
			}
			<-shown
			dead = true
			go func() {
				options.Host.Approve(permission("b"))
				close(returned)
			}()
			return "", errors.New("CLI died")
		}}
		return closeWaitingAgent{agent, func() {
			if dead {
				<-returned
				close(closed)
			}
		}}, nil
	}
	a.run(t, "review")
	if a.job(t, "a").State != session.StateCompleted || a.job(t, "b").State != session.StateFailed || a.job(t, "b").Denied != nil {
		t.Fatalf("jobs = %+v", a.conversation.history.Jobs)
	}
	if !slices.Equal(asked, []string{"a"}) {
		t.Fatalf("asked = %q", asked)
	}
}

func TestSwitchedHandoffFollowsRetriedJobs(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			var mu sync.Mutex
			exhausted := map[string]bool{"a": true, "b": true}
			work := func(_ context.Context, _ harness.Options, task string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				if exhausted[taskName(task)] {
					exhausted[taskName(task)] = false
					return "", &harness.Error{Kind: harness.KindQuota}
				}
				return "done", nil
			}
			r := parallelApp(t, false, session.AccessRead, []string{"a", "b"}, work)
			a := r.app
			r.run(t, "review")
			first, second := r.job(t, "a"), r.job(t, "b")
			recorded := &recorder{inputs: map[string][]string{}}
			a.principal = recorded.open
			if _, err := a.command(t.Context(), "/model alt/x"); err != nil {
				t.Fatal(err)
			}
			if restart {
				saved, _, err := a.store.List()
				if err != nil || len(saved) != 1 || saved[0].Handoff == "" {
					t.Fatal(saved, err)
				}
				worker := a.subagent
				a = fakeApp(t, a.store, saved[0], func(_ *app, input string) (string, error) {
					recorded.inputs["thread-1"] = append(recorded.inputs["thread-1"], input)
					return "reported", nil
				}, nil)
				a.subagent = worker
			}
			if err := a.chat(t.Context(), "/retry "+second.ID+" fake/n"); err != nil {
				t.Fatal(err)
			}
			saved, _, err := a.store.List()
			if err != nil || len(recorded.inputs["thread-1"]) != 0 {
				t.Fatal(recorded.inputs, err)
			}
			for _, want := range []string{
				"Pending: a subagent paused on quota",
				first.ID + " · fake/m · paused",
				second.ID + " · fake/n · completed",
			} {
				if !strings.Contains(saved[0].Handoff, want) {
					t.Fatalf("handoff missing %q:\n%s", want, saved[0].Handoff)
				}
			}
			if err := a.chat(t.Context(), "/retry alt/x"); err != nil {
				t.Fatal(err)
			}
			inputs := recorded.inputs["thread-1"]
			if len(inputs) != 1 || a.coord.Handoff != "" {
				t.Fatal(inputs, a.coord.Handoff)
			}
			for _, want := range []string{
				first.ID + " · alt/x · completed",
				second.ID + " · fake/n · completed",
				first.ID + " · alt/x · read · completed",
				second.ID + " · fake/n · read · completed",
			} {
				if !strings.Contains(inputs[0], want) {
					t.Fatalf("input missing %q:\n%s", want, inputs[0])
				}
			}
			if strings.Contains(inputs[0], "Pending:") || strings.Contains(inputs[0], "· paused") {
				t.Fatal(inputs[0])
			}
		})
	}
}

func TestInterleavedAndRetriedWorkersKeepTheirOwnActivity(t *testing.T) {
	meet := barrier(2)
	var mu sync.Mutex
	runs := map[string]int{}
	var a *parallelRun
	a = parallelApp(t, false, session.AccessRead, []string{"a", "b"}, func(_ context.Context, options harness.Options, task string) (string, error) {
		name := taskName(task)
		mu.Lock()
		runs[name]++
		run := runs[name]
		mu.Unlock()
		if run == 1 {
			options.Host.Activity(harness.ActivityEvent{ID: "1", Action: harness.ActionEdit, Paths: []string{name}})
			if err := meet(); err != nil {
				return "", err
			}
			if name == "a" {
				options.Host.Activity(harness.ActivityEvent{ID: "1", Action: harness.ActionEdit, Done: true})
			}
		}
		if err := a.save(); err != nil {
			return "", err
		}
		return "", harness.ErrQuota
	})
	a.run(t, "review")
	a.run(t, "/retry alt/x")
	paused := onlySaved(t, a.store).PausedJobs
	if len(paused) != 2 {
		t.Fatalf("%+v", paused)
	}
	for _, pause := range paused {
		name := taskName(pause.Input)
		want := []session.Attempt{
			{Harness: "fake", Model: "m", Activity: []session.Activity{{Action: "edit", Done: name == "a", Paths: []string{name}}}},
			{Harness: "alt", Model: "x"},
		}
		if !reflect.DeepEqual(pause.Attempts, want) {
			t.Fatalf("%s: %+v", name, pause.Attempts)
		}
	}
}

func TestPausedIsolatedWriterSavesActivityUnmerged(t *testing.T) {
	var retried []string
	exhausted := true
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		name := taskName(task)
		if name == "a" {
			return "done", nil
		}
		if !exhausted {
			retried = append(retried, task)
			return "done", nil
		}
		exhausted = false
		options.Host.Activity(harness.ActivityEvent{ID: "1", Action: harness.ActionEdit, Paths: []string{"b.partial"}})
		return "", errors.Join(harness.ErrQuota, put(options.WorkDir, "b.partial", "half\n"))
	}, []string{"a", "b"})
	r.run(t, "write")
	saved := onlySaved(t, r.store)
	want := []session.Activity{{Action: "edit", Paths: []string{"b.partial"}}}
	if len(saved.PausedJobs) != 1 || !reflect.DeepEqual(saved.PausedJobs[0].Attempts[0].Activity, want) {
		t.Fatalf("%+v", saved.PausedJobs)
	}
	r.expectPatch(t, r.job(t, "b"), "b.partial")
	if _, err := os.Stat("b.partial"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("paused edit merged", err)
	}
	b := r.job(t, "b")
	r.run(t, "/retry "+b.ID+" alt/x")
	if len(retried) != 1 {
		t.Fatalf("retries = %q", retried)
	}
	if !strings.Contains(retried[0], "b.partial") {
		t.Errorf("retry missing activity path of the unmerged edit:\n%s", retried[0])
	}
	if !strings.Contains(strings.ToLower(retried[0]), "patch") {
		t.Errorf("retry does not mention the saved patch holding the unmerged edit:\n%s", retried[0])
	}
	r.expectPatch(t, b, "b.partial")
}

func TestSharedTreeNoteFollowsWriterIsolation(t *testing.T) {
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		name := taskName(task)
		if name == "a" {
			return "done", nil
		}
		return "", errors.Join(harness.ErrQuota, put(cmp.Or(options.WorkDir, "."), name+".partial", "half\n"))
	}, []string{"a", "b", "c"})
	r.run(t, "write")
	r.run(t, "/retry alt/x")
	b, c := r.job(t, "b"), r.job(t, "c")
	text, paused := r.recoverySummary(time.Now())
	if !paused || strings.Contains(text, "shared tree") || strings.Count(text, "Saved patch:") != 2 {
		t.Fatalf("retried together:\n%s", text)
	}
	r.run(t, "/retry "+b.ID+" alt/x")
	text, _ = r.recoverySummary(time.Now())
	sections := map[string]string{}
	for _, section := range strings.Split(text, "\nPaused ")[1:] {
		sections[strings.Fields(section)[0]] = section
	}
	if len(sections) != 2 || !strings.Contains(sections[b.ID], "shared tree") || strings.Contains(sections[c.ID], "shared tree") {
		t.Fatalf("retried alone:\n%s", text)
	}
}

func TestRetriedWorkersReceiveOnlyTheirOwnActivity(t *testing.T) {
	for _, bulk := range []bool{false, true} {
		t.Run(fmt.Sprintf("bulk=%t", bulk), func(t *testing.T) {
			tasks := []string{"context for alpha\na", "context for beta\nb", "c"}
			paths := map[string]string{"a": "evidence/alpha", "b": "evidence/beta", "c": "evidence/sibling"}
			var mu sync.Mutex
			inputs := map[string][]string{}
			r := parallelApp(t, false, session.AccessRead, tasks, func(_ context.Context, options harness.Options, task string) (string, error) {
				name := taskName(task)
				mu.Lock()
				inputs[name] = append(inputs[name], task)
				run := len(inputs[name])
				mu.Unlock()
				if run < 3 {
					toolCall(options.Host, harness.ActionEdit, fmt.Sprintf("%s_%d.go", paths[name], run), name != "b")
					if name != "c" {
						return "", harness.ErrQuota
					}
				}
				return "done", nil
			})
			r.run(t, "review")
			var retries []string
			if bulk {
				retries = []string{"/retry alt/x", "/retry alt/x"}
			} else {
				a, b := "/retry "+r.job(t, tasks[0]).ID+" alt/x", "/retry "+r.job(t, tasks[1]).ID+" alt/x"
				retries = []string{a, a, b, b}
			}
			for _, retry := range retries {
				r.run(t, retry)
			}
			if len(inputs["a"]) != 3 || len(inputs["b"]) != 3 || len(inputs["c"]) != 1 || len(r.returns) != 1 || len(r.coord.Snapshot().PausedJobs) != 0 {
				t.Fatalf("inputs = %q returns = %q", inputs, r.returns)
			}
			for i, name := range []string{"a", "b"} {
				for run := 1; run < 3; run++ {
					input := inputs[name][run]
					if !strings.HasSuffix(input, "\n\n"+tasks[i]) || strings.Contains(input, "secret-") {
						t.Errorf("%s retry %d = %q", name, run, input)
					}
					for attempt := 1; attempt <= run; attempt++ {
						if want := fmt.Sprintf("%s_%d.go", paths[name], attempt); !strings.Contains(input, want) {
							t.Errorf("%s retry %d missing activity path %q:\n%s", name, run, want, input)
						}
					}
					for other, path := range paths {
						if other != name && strings.Contains(input, path) {
							t.Errorf("%s retry %d discloses activity of %s:\n%s", name, run, other, input)
						}
					}
				}
			}
			if strings.Contains(r.returns[0], "evidence/") {
				t.Errorf("resolved activity in the batch report:\n%s", r.returns[0])
			}
		})
	}
}

func TestWaitingHandoffNamesPatchesSavedByARetry(t *testing.T) {
	for _, test := range []struct {
		state   session.JobState
		failure error
	}{
		{session.StatePaused, harness.ErrQuota},
		{session.StateFailed, errors.New("CLI died")},
	} {
		t.Run(string(test.state), func(t *testing.T) {
			var mu sync.Mutex
			runs := map[string]int{}
			r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
				name := taskName(task)
				mu.Lock()
				runs[name]++
				run := runs[name]
				mu.Unlock()
				if run == 1 {
					return "", harness.ErrQuota
				}
				return "", errors.Join(test.failure, put(options.WorkDir, name+".partial", "half\n"))
			}, []string{"a", "b"})
			r.run(t, "write")
			recorded := &recorder{inputs: map[string][]string{}}
			r.app.principal = recorded.open
			if _, err := r.app.command(t.Context(), "/model alt/x"); err != nil {
				t.Fatal(err)
			}
			r.run(t, "/retry alt/x")
			handoff := onlySaved(t, r.store).Handoff
			if test.state == session.StateFailed {
				inputs := recorded.inputs["thread-1"]
				if len(inputs) != 1 {
					t.Fatalf("delivered inputs = %q", inputs)
				}
				handoff = inputs[0]
			}
			for _, name := range []string{"a", "b"} {
				job := r.job(t, name)
				r.expectPatch(t, job, name+".partial")
				if want := job.ID + " · alt/x · " + string(test.state) + " · edits not merged, saved patch"; !strings.Contains(handoff, want) {
					t.Errorf("handoff missing %q:\n%s", want, handoff)
				}
			}
		})
	}
}

func TestRetryJobsUsesEachCurrentTarget(t *testing.T) {
	for _, one := range []bool{false, true} {
		t.Run(fmt.Sprintf("one=%t", one), func(t *testing.T) {
			var mu sync.Mutex
			quota := map[string]int{"b": 1, "c": 2}
			var ran []string
			r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
				name := taskName(task)
				mu.Lock()
				defer mu.Unlock()
				if quota[name] > 0 {
					quota[name]--
					return "", errors.Join(harness.ErrQuota, put(options.WorkDir, name+".partial", "half\n"))
				}
				return "done", put(cmp.Or(options.WorkDir, "."), name+".txt", name+"\n")
			}, []string{"a", "b", "c"})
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
			retry := func(jobID, target string, want ...string) {
				t.Helper()
				mu.Lock()
				ran = nil
				mu.Unlock()
				if err := r.retryJobs(t.Context(), jobID, target); err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				defer mu.Unlock()
				slices.Sort(ran)
				if !slices.Equal(ran, want) {
					t.Fatalf("ran = %q, want %q\n%s", ran, want, r.log())
				}
			}
			r.run(t, "write")
			b, c := r.job(t, "b"), r.job(t, "c")
			r.expectPatch(t, b, "b.partial")
			retry(c.ID, "alt/x", "c alt/x")
			if !strings.Contains(r.log(), delegatePaused) || r.job(t, "c").State != session.StatePaused {
				t.Fatal(r.log())
			}
			if one {
				retry(c.ID, "", "c alt/x")
				if r.job(t, "b").State != session.StatePaused || len(r.returns) != 0 {
					t.Fatal(r.conversation.history.Jobs, r.returns)
				}
				r.expectPatch(t, r.job(t, "b"), "b.partial")
				retry(b.ID, "", "b fake/m")
			} else {
				retry("", "", "b fake/m", "c alt/x")
			}
			expectFile(t, "b.txt", "b\n")
			expectFile(t, "c.txt", "c\n")
			for _, name := range []string{"a", "b", "c"} {
				if job := r.job(t, name); job.State != session.StateCompleted || job.Access != session.AccessWrite {
					t.Fatalf("%+v", job)
				}
			}
			if len(r.returns) != 1 || r.conversation.target() != "fake/m" {
				t.Fatal(r.returns, r.conversation.target())
			}
			saved := onlySaved(t, r.store)
			if !slices.Equal(saved.Goals, []string{"write"}) || len(saved.PausedJobs) != 0 {
				t.Fatal(saved.Goals, saved.PausedJobs)
			}
			var typed []string
			for _, entry := range saved.Entries {
				if entry.Role == session.RoleUser {
					typed = append(typed, entry.Text)
				}
			}
			if want := []string{"write", "/retry " + c.ID + " alt/x"}; !slices.Equal(typed, want) {
				t.Fatalf("user entries = %q, want %q", typed, want)
			}
			if handoff := session.CarryOver(&saved); strings.Contains(handoff, "/retry") {
				t.Fatal(handoff)
			}
			retry("", "")
			if !strings.Contains(r.log(), "no paused delegation") {
				t.Fatal(r.log())
			}
		})
	}
}

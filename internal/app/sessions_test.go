package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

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

func TestNewAndClearResetSession(t *testing.T) {
	for _, cmd := range []string{"/new", "/clear"} {
		t.Run(cmd, func(t *testing.T) {
			store := tempStore(t, false)
			a := fakeApp(t, store, session.History{}, func(a *app, input string) (string, error) {
				return "old reply", nil
			}, nil)
			a.modes.current = harness.ModeAuto
			a.defaultTarget = "alt/x"
			a.skills = map[string][]harness.Skill{"fake": {{Name: "review", Description: "Review"}}}
			a.prompter.grants = map[string]bool{"go test": true}
			a.prompter.edits = true
			a.activity.jobActivity = map[string][]tui.JobActivity{"j1": {{ID: "a1", Label: "work", Done: true}}}
			a.modes.workers = map[string]*workerSlot{"j1": {}}
			a.coord.Handoff = "old handoff"
			a.coord.Principal = &session.Pause{Input: "paused"}
			a.conversation.history.Jobs = []session.Job{{ID: "j1", Harness: "fake", Model: "m", State: session.StateCompleted}}
			a.conversation.history.Entries = []session.Entry{{Role: session.RoleUser, Text: "old msg"}}
			if err := store.Save(&a.conversation.history); err != nil {
				t.Fatal(err)
			}
			prevID := a.conversation.history.ID
			oldAgent := a.conversation.agent

			var cleared int
			var output strings.Builder
			var lastJobs []tui.JobView
			var lastSkills []tui.Skill
			var status tui.Status
			var loadingStates []string
			a.setUI(tui.UI{
				Emit:   captureUI(&output).Emit,
				Reset:  func() { cleared++ },
				Jobs:   func(jobs []tui.JobView) { lastJobs = jobs },
				Skills: func(skills []tui.Skill) { lastSkills = skills },
				Status: func(s tui.Status) {
					status = s
					loadingStates = append(loadingStates, s.Loading)
				},
			})
			var opened []string
			var loadingDuringOpen string
			a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
				loadingDuringOpen = status.Loading
				opened = append(opened, name+"/"+model+":"+resume)
				return &harnesstest.Agent{NativeID: "fresh-thread", ModelName: model}, nil
			}

			handled, err := a.command(t.Context(), cmd)
			if !handled || err != nil {
				t.Fatalf("%s = %v, %v", cmd, handled, err)
			}
			if !oldAgent.(*harnesstest.Agent).Closed {
				t.Fatal("previous agent was not closed")
			}
			if cleared != 1 || len(lastJobs) != 0 {
				t.Fatalf("cleared=%d lastJobs=%+v", cleared, lastJobs)
			}
			if !slices.Equal(opened, []string{"fake/m:"}) {
				t.Fatalf("opened = %v, want [fake/m:]", opened)
			}
			if a.conversation.history.ID != "" || len(a.conversation.history.Entries) != 0 || len(a.conversation.history.Jobs) != 0 || a.conversation.history.NativeID != "fresh-thread" {
				t.Fatalf("history not reset: %+v", a.conversation.history)
			}
			if a.prompter.grants != nil || a.prompter.edits || a.activity.jobActivity != nil || a.modes.workers != nil {
				t.Fatalf("session state not cleared: grants=%v edits=%v activity=%v workers=%v", a.prompter.grants, a.prompter.edits, a.activity.jobActivity, a.modes.workers)
			}
			if a.coord.Principal != nil || a.coord.Paused != nil || a.coord.Handoff != "" {
				t.Fatalf("coordinator not reset: principal=%v paused=%v handoff=%q", a.coord.Principal, a.coord.Paused, a.coord.Handoff)
			}
			if a.modes.current != harness.ModeAuto || a.defaultTarget != "alt/x" || status.Mode != "auto" || status.DefaultTarget != "alt/x" {
				t.Fatalf("persistent state altered: mode=%s default=%s status=%+v", a.modes.current, a.defaultTarget, status)
			}
			if !reflect.DeepEqual(lastSkills, []tui.Skill{{Name: "review", Description: "Review"}}) {
				t.Fatalf("skills not preserved/published: %+v", lastSkills)
			}
			if output.Len() != 0 {
				t.Fatalf("interactive %s emitted unexpected transcript entries: %q", cmd, output.String())
			}
			if loadingDuringOpen != "Starting session…" || len(loadingStates) < 2 || loadingStates[0] != "Starting session…" || loadingStates[len(loadingStates)-1] != "" {
				t.Fatalf("loadingDuringOpen=%q transitions=%q", loadingDuringOpen, loadingStates)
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
		a.setUI(captureUI(&output))
		if handled, err := a.command(t.Context(), "/new"); !handled || err != nil {
			t.Fatalf("/new = %v, %v", handled, err)
		}
		if a.conversation.agent != nil || a.conversation.history.ID != "" || !strings.Contains(output.String(), "Use /model to start another thread.") {
			t.Fatalf("agent=%v history=%+v out=%q", a.conversation.agent, a.conversation.history, output.String())
		}
	})

	t.Run("plain mode announces new session", func(t *testing.T) {
		store := tempStore(t, false)
		a := fakeApp(t, store, session.History{}, nil, nil)
		a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
			return &harnesstest.Agent{NativeID: "fresh", ModelName: model}, nil
		}
		var output strings.Builder
		a.setUI(captureUI(&output))
		if handled, err := a.command(t.Context(), "/new"); !handled || err != nil {
			t.Fatalf("/new = %v, %v", handled, err)
		}
		for _, want := range []string{"Orchestrator · fake · requested m · observed m", "Started a new session."} {
			if !strings.Contains(output.String(), want) {
				t.Fatalf("plain /new missing %q in %q", want, output.String())
			}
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
	a.setUI(tui.UI{
		Emit:  captureUI(&output).Emit,
		Reset: func() { cleared++ },
		Jobs:  func(jobs []tui.JobView) { lastJobs = jobs },
	})
	a.prompter.ask = func(p tui.Prompt) string {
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

	a.conversation.history = s2
	a.prompter.grants = map[string]bool{"go test": true}
	a.activity.jobActivity = map[string][]tui.JobActivity{"old": {{ID: "a", Label: "x", Done: true}}}
	oldAgent := a.conversation.agent

	output.Reset()
	reply = ""
	if handled, err := a.command(t.Context(), "/resume"); !handled || err != nil {
		t.Fatalf("cancel /resume = %v, %v", handled, err)
	}
	if prompts[0].Kind != tui.Select || a.conversation.history.ID != s2.ID || oldAgent.(*harnesstest.Agent).Closed || cleared != 0 {
		t.Fatalf("cancel altered state: prompts=%+v history=%s cleared=%d", prompts, a.conversation.history.ID, cleared)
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
	if a.conversation.history.ID != s2.ID || oldAgent.(*harnesstest.Agent).Closed || cleared != 0 {
		t.Fatalf("invalid /resume altered state: history=%s dead=%v cleared=%d", a.conversation.history.ID, oldAgent.(*harnesstest.Agent).Closed, cleared)
	}

	output.Reset()
	reply = s2.ID
	if handled, err := a.command(t.Context(), "/resume"); !handled || err != nil {
		t.Fatalf("active /resume = %v, %v", handled, err)
	}
	if !strings.Contains(output.String(), "Session is already active.") || oldAgent.(*harnesstest.Agent).Closed || cleared != 0 {
		t.Fatalf("active /resume tore down thread: out=%q dead=%v cleared=%d", output.String(), oldAgent.(*harnesstest.Agent).Closed, cleared)
	}

	var opened []string
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		opened = append(opened, name+"/"+model+":"+resume)
		return &harnesstest.Agent{NativeID: resume, ModelName: model}, nil
	}
	output.Reset()
	reply = s1.ID
	if handled, err := a.command(t.Context(), "/resume"); !handled || err != nil {
		t.Fatalf("switch /resume = %v, %v", handled, err)
	}
	if !oldAgent.(*harnesstest.Agent).Closed || cleared != 1 || a.prompter.grants != nil || a.activity.jobActivity != nil {
		t.Fatalf("switch did not clean up: dead=%v cleared=%d grants=%v activity=%v", oldAgent.(*harnesstest.Agent).Closed, cleared, a.prompter.grants, a.activity.jobActivity)
	}
	if !slices.Equal(opened, []string{"fake/m:native-1"}) {
		t.Fatalf("opened = %v, want [fake/m:native-1]", opened)
	}
	if a.conversation.history.ID != s1.ID || a.conversation.history.Jobs[0].State != session.StateInterrupted || len(lastJobs) != 0 {
		t.Fatalf("selected history/jobs not restored properly: %+v lastJobs=%+v", a.conversation.history, lastJobs)
	}
	if !strings.Contains(output.String(), "first session") || !strings.Contains(output.String(), "marked 1 running job(s) as interrupted") || !strings.Contains(output.String(), principalPaused) {
		t.Fatalf("missing expected resume output: %q", output.String())
	}

	output.Reset()
	reply = s2.ID
	if handled, err := a.command(t.Context(), "/resume"); !handled || err != nil {
		t.Fatalf("missing NativeID /resume = %v, %v", handled, err)
	}
	if a.conversation.agent != nil || a.conversation.history.ID != s2.ID || !strings.Contains(output.String(), "No recoverable native session ID") || !strings.Contains(output.String(), "no native id") {
		t.Fatalf("missing NativeID fallback wrong: agent=%v history=%s out=%q", a.conversation.agent, a.conversation.history.ID, output.String())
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
	if a.conversation.agent != nil || a.conversation.history.ID != s3.ID || !strings.Contains(output.String(), "Use /model to start another thread.") || !strings.Contains(output.String(), "failed native resume") {
		t.Fatalf("failed resume fallback wrong: agent=%v history=%s out=%q", a.conversation.agent, a.conversation.history.ID, output.String())
	}
}

func TestInterruptedSessionSavedOnResume(t *testing.T) {
	for name, test := range map[string]struct {
		want   string
		resume func(*app) error
	}{
		"command": {"{}", func(a *app) error { return a.resumeSession(t.Context()) }},
		"startup": {"null", func(a *app) error { _, err := a.resumeAtStartup(t.Context()); return err }},
	} {
		t.Run(name, func(t *testing.T) {
			store := tempStore(t, false)
			h := session.History{Harness: "fake", Model: "m", Jobs: []session.Job{{ID: "j", State: session.StateRunning}}}
			if err := store.Save(&h); err != nil {
				t.Fatal(err)
			}
			a := fakeApp(t, store, session.History{}, nil, nil)
			a.prompter.ask = func(tui.Prompt) string { return h.ID }
			var saved struct {
				Diffs json.RawMessage
				Jobs  []session.Job
			}
			a.setUI(tui.UI{Emit: func(tui.Entry) {
				if saved.Diffs != nil {
					return
				}
				data, err := os.ReadFile(filepath.Join(filepath.Dir(store.WorktreesDir()), h.ID+".json"))
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(data, &saved); err != nil {
					t.Fatal(err)
				}
			}})
			if err := test.resume(a); err != nil {
				t.Fatal(err)
			}
			if string(saved.Diffs) != test.want || len(saved.Jobs) != 1 || saved.Jobs[0].State != session.StateInterrupted {
				t.Fatalf("saved diffs = %s, want %s; jobs = %+v", saved.Diffs, test.want, saved.Jobs)
			}
		})
	}
}

func TestMarkInterruptedParallelStates(t *testing.T) {
	h := session.History{Jobs: []session.Job{{State: session.StateQueued}, {State: session.StateIntegrating}, {State: session.StatePaused}}}
	if markInterrupted(&h) != 2 || h.Jobs[2].State != session.StatePaused {
		t.Fatalf("jobs = %+v", h.Jobs)
	}
}

func TestResetKeepsPausedDelegationWhenSaveFails(t *testing.T) {
	for _, cmd := range []string{"/new", "/clear"} {
		t.Run(cmd, func(t *testing.T) {
			r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
				if taskName(task) == "quota" {
					return "", harness.ErrQuota
				}
				return "done", put(options.WorkDir, "base.txt", taskName(task)+"\n")
			}, []string{"a", "b", "quota"})
			r.run(t, "go")
			paused := r.job(t, "quota")
			r.expectWorktrees(t, 1)
			recorded := r.sessionWorktrees()
			path := filepath.Join(filepath.Dir(r.store.WorktreesDir()), r.conversation.id()+".json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(path, "blocked"), 0700); err != nil {
				t.Fatal(err)
			}

			if _, err := r.command(t.Context(), cmd); err == nil {
				t.Fatalf("%s succeeded although the save failed", cmd)
			}
			r.expectWorktrees(t, 1)
			if got := r.sessionWorktrees(); len(recorded) != 1 || !slices.Equal(got, recorded) {
				t.Fatalf("recorded worktrees = %q, want %q", got, recorded)
			}
			if !r.coord.IsPaused() || r.job(t, "quota").ID != paused.ID {
				t.Fatalf("paused delegation lost: %+v", r.coord.Snapshot())
			}

			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
			if err := r.save(); err != nil {
				t.Fatal(err)
			}
			if saved := onlySaved(t, r.store); len(saved.PausedJobs) != 1 || saved.PausedJobs[0].Job != paused.ID {
				t.Fatalf("saved pauses = %+v", saved.PausedJobs)
			}
			r.subagent = func(context.Context, harness.Options, string, string, string) (harness.Agent, error) {
				return &harnesstest.Agent{NativeID: "retried", ModelName: "n", OnTurn: func(context.Context, string) (string, error) { return "done", nil }}, nil
			}
			r.run(t, "/retry fake/n")
			if job := r.job(t, "quota"); job.Result != "done" || r.coord.IsPaused() {
				t.Fatalf("job = %+v\n%s", job, r.log())
			}
		})
	}
}

func TestResetOfBusySessionKeepsWorktrees(t *testing.T) {
	var r *parallelRun
	var resetErr error
	r = writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		return "done", put(options.WorkDir, "base.txt", taskName(task)+"\n")
	}, []string{"a", "b"}, nil)
	r.run(t, "go")
	r.expectWorktrees(t, 1)
	principal := r.conversation.agent.(*harnesstest.Agent)
	principal.OnTurn = func(ctx context.Context, _ string) (string, error) {
		resetErr = r.resetSession(ctx)
		return "answer", nil
	}
	r.run(t, "next")
	if resetErr == nil || resetErr.Error() != "session busy" {
		t.Fatalf("reset = %v", resetErr)
	}
	r.expectWorktrees(t, 1)
}

func TestResetSavesTheCurrentNativeIDBeforeRemovingWorktrees(t *testing.T) {
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		return "done", put(options.WorkDir, "base.txt", taskName(task)+"\n")
	}, []string{"a", "b"})
	r.run(t, "go")
	r.expectWorktrees(t, 1)
	dir := r.sessionWorktrees()[0]
	if err := os.Remove(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	r.conversation.agent.(*harnesstest.Agent).NativeID = "replacement"
	r.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "fresh", ModelName: "m"}, nil
	}

	if _, err := r.command(t.Context(), "/new"); err != nil {
		t.Fatal(err)
	}
	r.expectWorktrees(t, 1)
	if saved := onlySaved(t, r.store); saved.NativeID != "replacement" {
		t.Fatalf("saved native ID = %q, want replacement", saved.NativeID)
	}
}

func TestResetInteractiveWorktreeCleanupAndWarnings(t *testing.T) {
	t.Run("successful cleanup keeps welcome screen clean", func(t *testing.T) {
		r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
			return "done", put(options.WorkDir, "base.txt", taskName(task)+"\n")
		}, []string{"a", "b"})
		r.run(t, "go")
		r.expectWorktrees(t, 1)

		var out strings.Builder
		var status tui.Status
		var loadingDuringOpen string
		cleared := 0
		r.setUI(tui.UI{
			Emit: func(e tui.Entry) {
				if cleared > 0 {
					captureUI(&out).Emit(e)
				}
			},
			Reset:  func() { cleared++ },
			Status: func(s tui.Status) { status = s },
		})
		r.principal = func(context.Context, string, string, string) (harness.Agent, error) {
			loadingDuringOpen = status.Loading
			return &harnesstest.Agent{NativeID: "fresh", ModelName: "m"}, nil
		}
		if _, err := r.command(t.Context(), "/new"); err != nil {
			t.Fatal(err)
		}
		r.expectWorktrees(t, 0)
		if cleared != 1 || loadingDuringOpen != "Starting session…" || status.Loading != "" || out.Len() != 0 {
			t.Fatalf("cleared=%d loadingDuringOpen=%q finalLoading=%q out=%q", cleared, loadingDuringOpen, status.Loading, out.String())
		}
	})

	t.Run("cleanup warning survives clear in interactive mode", func(t *testing.T) {
		r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
			return "done", put(options.WorkDir, "base.txt", taskName(task)+"\n")
		}, []string{"a", "b"})
		r.run(t, "go")
		r.expectWorktrees(t, 1)
		dir := r.sessionWorktrees()[0]
		if err := os.Remove(filepath.Join(dir, ".git")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, ".git"), 0700); err != nil {
			t.Fatal(err)
		}

		var entries []tui.Entry
		var status tui.Status
		r.setUI(tui.UI{
			Emit:   func(e tui.Entry) { entries = append(entries, e) },
			Reset:  func() { entries = nil },
			Status: func(s tui.Status) { status = s },
		})
		r.principal = func(context.Context, string, string, string) (harness.Agent, error) {
			return &harnesstest.Agent{NativeID: "fresh", ModelName: "m"}, nil
		}
		if _, err := r.command(t.Context(), "/new"); err != nil {
			t.Fatal(err)
		}
		if status.Loading != "" {
			t.Fatalf("final loading = %q", status.Loading)
		}
		foundWarning := slices.ContainsFunc(entries, func(e tui.Entry) bool {
			return e.Role == tui.RoleError && strings.Contains(e.Text, "could not remove worktree")
		})
		if !foundWarning {
			t.Fatalf("cleanup warning lost after clear: %+v", entries)
		}
	})

	t.Run("failed save clears loading without clearing transcript", func(t *testing.T) {
		r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
			return "done", put(options.WorkDir, "base.txt", taskName(task)+"\n")
		}, []string{"a", "b"})
		r.run(t, "go")
		path := filepath.Join(filepath.Dir(r.store.WorktreesDir()), r.conversation.id()+".json")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(path, "blocked"), 0700); err != nil {
			t.Fatal(err)
		}
		var status tui.Status
		cleared := 0
		r.setUI(tui.UI{
			Emit:   func(tui.Entry) {},
			Reset:  func() { cleared++ },
			Status: func(s tui.Status) { status = s },
		})
		if _, err := r.command(t.Context(), "/new"); err == nil {
			t.Fatal("expected save failure")
		}
		if cleared != 0 || status.Loading != "" {
			t.Fatalf("cleared=%d finalLoading=%q", cleared, status.Loading)
		}
	})
}

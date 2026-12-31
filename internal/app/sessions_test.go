package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func (a *app) resumeSession(ctx context.Context) error {
	_, err := a.command(ctx, "/resume")
	return err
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
			if a.conversation.history.ID != "" || len(a.conversation.history.Entries) != 0 || len(a.conversation.history.Jobs) != 0 || a.conversation.history.NativeID != "fresh-thread" || a.conversation.history.Renewal != nil {
				t.Fatalf("history not reset: %+v", a.conversation.history)
			}
			if a.prompter.grants != nil || a.prompter.edits || a.activity.jobActivity != nil || a.modes.workers != nil {
				t.Fatalf("session state not cleared: grants=%v edits=%v activity=%v workers=%v", a.prompter.grants, a.prompter.edits, a.activity.jobActivity, a.modes.workers)
			}
			if a.coord.Principal != nil || len(a.coord.PausedJobs) > 0 || a.coord.Handoff != "" {
				t.Fatalf("coordinator not reset: principal=%v paused=%v handoff=%q", a.coord.Principal, a.coord.PausedJobs, a.coord.Handoff)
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
	if a.conversation.history.ID != s1.ID || a.conversation.history.Jobs[0].State != session.StateInterrupted || len(lastJobs) != 1 || lastJobs[0].ID != "j1" || lastJobs[0].State != string(session.StateInterrupted) {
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

func TestInterruptedLegacySessionSavedOnResume(t *testing.T) {
	for name, resume := range map[string]func(*app) error{
		"command": func(a *app) error { return a.resumeSession(t.Context()) },
		"startup": func(a *app) error { _, err := a.resumeAtStartup(t.Context()); return err },
	} {
		t.Run(name, func(t *testing.T) {
			store := tempStore(t, false)
			h := session.History{
				Harness: "fake",
				Model:   "m",
				Entries: []session.Entry{{Role: session.RoleUser, Text: "legacy message"}},
				Jobs:    []session.Job{{ID: "j", State: session.StateRunning, Result: "partial"}},
			}
			if err := store.Save(&h); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(filepath.Dir(store.WorktreesDir()), h.ID+".json")
			read := func() (saved map[string]json.RawMessage) {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(data, &saved); err != nil {
					t.Fatal(err)
				}
				return saved
			}
			legacy := read()
			legacy["Diffs"] = json.RawMessage(`{"j":"old diff"}`)
			data, err := json.Marshal(legacy)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			a := fakeApp(t, store, session.History{}, nil, nil)
			a.prompter.ask = func(tui.Prompt) string { return h.ID }
			if err := resume(a); err != nil {
				t.Fatal(err)
			}
			got := a.conversation.snapshot()
			if count(got.Entries, "legacy message") != 1 || len(got.Jobs) != 1 || got.Jobs[0].State != session.StateInterrupted || got.Jobs[0].Result != "partial" {
				t.Fatalf("resumed = %+v", got)
			}
			saved := read()
			if _, ok := saved["Diffs"]; ok || !strings.Contains(string(saved["Jobs"]), string(session.StateInterrupted)) {
				t.Fatalf("saved = %s", saved)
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
		resetErr = r.startSession(ctx, false)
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

func renewable(t *testing.T) (*app, *recorder, *strings.Builder) {
	t.Helper()
	a := fakeApp(t, tempStore(t, false), session.History{}, func(*app, string) (string, error) { return "old reply", nil }, nil)
	if err := a.chat(t.Context(), "build the parser"); err != nil {
		t.Fatal(err)
	}
	r := &recorder{inputs: map[string][]string{}}
	a.principal = r.open
	output := &strings.Builder{}
	a.setUI(captureUI(output))
	return a, r, output
}

func renew(t *testing.T, a *app) {
	t.Helper()
	if handled, err := a.command(t.Context(), "/renew"); !handled || err != nil {
		t.Fatal(handled, err)
	}
}

func expectCarriedOnce(t *testing.T, input string, texts ...string) {
	t.Helper()
	for _, text := range append(texts, "Relay handoff") {
		if strings.Count(input, text) != 1 {
			t.Fatalf("%q not exactly once in:\n%s", text, input)
		}
	}
}

func TestRenewStartsCleanChatWithContext(t *testing.T) {
	a, r, output := renewable(t)
	previous := a.conversation.id()
	old := a.conversation.agent.(*harnesstest.Agent)
	cleared := 0
	ui := a.ui
	ui.Reset = func() { cleared++ }
	a.setUI(ui)
	var resumes []string
	a.principal = func(ctx context.Context, name, model, resume string) (harness.Agent, error) {
		resumes = append(resumes, resume)
		return r.open(ctx, name, model, resume)
	}

	renew(t, a)

	if !slices.Equal(resumes, []string{""}) {
		t.Fatalf("resume IDs = %q", resumes)
	}
	h := a.conversation.snapshot()
	if !old.Closed || cleared != 1 || len(r.agents) != 1 || h.ID != "" || h.Harness != "fake" || h.Model != "m" || h.NativeID != "thread-1" || len(h.Goals) != 0 || len(h.Entries) != 1 {
		t.Fatalf("closed=%v cleared=%d history=%+v", old.Closed, cleared, h)
	}
	if want := "Conversation renewed. The previous one is saved; use /resume to go back."; !strings.Contains(output.String(), want) || strings.Contains(output.String(), "Kept conflict") {
		t.Fatal(output.String())
	}
	if strings.Contains(output.String(), "Relay handoff") {
		t.Fatal("handoff shown in chat", output.String())
	}
	saved := onlySaved(t, a.store)
	if saved.ID != previous || count(saved.Entries, "build the parser") != 1 {
		t.Fatalf("previous session = %+v", saved)
	}
	for _, text := range []string{"next", "more"} {
		if err := a.chat(t.Context(), text); err != nil {
			t.Fatal(err)
		}
	}
	got := r.inputs["thread-1"]
	expectCarriedOnce(t, got[0], "build the parser", "old reply")
	if !strings.HasPrefix(got[0], workModeInstructions(session.WorkModeCode)+"Relay handoff") || !strings.HasSuffix(got[0], "\n\n"+instructions+"next") || got[1] != a.framedInput("more") {
		t.Fatal(got)
	}
	if a.conversation.id() == previous || count(a.conversation.history.Entries, h.Carried) != 0 {
		t.Fatalf("new session = %+v", a.conversation.history)
	}
}

func TestRenewedContextSurvivesLaterSwitches(t *testing.T) {
	for _, commands := range [][]string{
		{"/renew"},
		{"/model alt/x"},
		{"/model alt/x", "/model fake/n"},
		{"/renew", "/renew"},
		{"/renew", "/model alt/x"},
	} {
		for _, delivered := range []bool{false, true} {
			t.Run(fmt.Sprint(commands, delivered), func(t *testing.T) {
				a, r, _ := renewable(t)
				renew(t, a)
				texts := []string{"build the parser"}
				if delivered {
					if err := a.chat(t.Context(), "add tests"); err != nil {
						t.Fatal(err)
					}
					texts = append(texts, "add tests")
				}
				for i, command := range commands {
					if command == "/renew" {
						text := fmt.Sprintf("step %d", i)
						if err := a.chat(t.Context(), text); err != nil {
							t.Fatal(err)
						}
						texts = append(texts, text)
					}
					if _, err := a.command(t.Context(), command); err != nil {
						t.Fatal(err)
					}
				}
				for _, text := range []string{"next", "more"} {
					if err := a.chat(t.Context(), text); err != nil {
						t.Fatal(err)
					}
				}
				got := r.inputs[fmt.Sprintf("thread-%d", len(r.agents))]
				expectCarriedOnce(t, got[len(got)-2], texts...)
				if strings.Contains(got[len(got)-1], "Relay handoff") {
					t.Fatal(got)
				}
			})
		}
	}
}

func TestRenewedContextReachesRetriedDelegation(t *testing.T) {
	var retried string
	queued := false
	a := fakeApp(t, tempStore(t, false), session.History{Carried: "Relay handoff from a previous thread:\nbuild the parser"}, func(a *app, _ string) (string, error) {
		if queued {
			return "reported", nil
		}
		queued = true
		_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "review"})
		return "queued", err
	}, func(_, task string) (string, error) {
		if retried == "" {
			retried = "quota"
			return "", harness.ErrQuota
		}
		retried = task
		return "done", nil
	})
	for _, text := range []string{"delegate", "/retry fake/n"} {
		if err := a.chat(t.Context(), text); err != nil {
			t.Fatal(err)
		}
	}
	expectCarriedOnce(t, retried, "build the parser")
}

func TestRenewRefusedWithoutNewMessages(t *testing.T) {
	a, r, output := renewable(t)
	renew(t, a)
	before, state, agent := a.conversation.snapshot(), a.coord.Snapshot(), a.conversation.agent
	renew(t, a)
	if !strings.Contains(output.String(), "Nothing to renew yet.") || len(r.agents) != 1 || a.conversation.agent != agent {
		t.Fatal(output.String())
	}
	if !reflect.DeepEqual(a.conversation.snapshot(), before) || !reflect.DeepEqual(a.coord.Snapshot(), state) || a.coord.Handoff == "" {
		t.Fatal("session changed")
	}
	onlySaved(t, a.store)
}

func TestRenewRefused(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		history    session.History
	}{
		{"principal paused", "Use /recover, /retry or /model CLI/model first.", session.History{Principal: &session.Pause{Input: "go"}, Entries: []session.Entry{{Role: session.RoleUser, Text: "go"}}}},
		{"delegation paused", "Use /recover, /retry or /model CLI/model first.", session.History{PausedJobs: []session.Pause{{Job: "j1"}}, Jobs: []session.Job{{ID: "j1", State: session.StatePaused}}, Entries: []session.Entry{{Role: session.RoleUser, Text: "go"}}}},
		{"no conversation", "Nothing to renew yet.", session.History{}},
		{"only notices", "Nothing to renew yet.", session.History{Entries: []session.Entry{{Role: session.RoleSystem, Text: "notice"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := fakeApp(t, tempStore(t, true), tc.history, nil, nil)
			if err := put(".", "dirty.txt", "x\n"); err != nil {
				t.Fatal(err)
			}
			agent := a.conversation.agent.(*harnesstest.Agent)
			before, state := a.conversation.snapshot(), a.coord.Snapshot()
			cleared := 0
			var output strings.Builder
			ui := captureUI(&output)
			ui.Reset = func() { cleared++ }
			a.setUI(ui)
			renew(t, a)
			if !strings.Contains(output.String(), tc.want) || cleared != 0 || agent.Closed || a.conversation.agent != agent {
				t.Fatalf("cleared=%d closed=%v out=%q", cleared, agent.Closed, output.String())
			}
			if !reflect.DeepEqual(a.conversation.snapshot(), before) || !reflect.DeepEqual(a.coord.Snapshot(), state) {
				t.Fatal("session changed")
			}
			if saved, _, err := a.store.List(); err != nil || len(saved) != 0 {
				t.Fatal(saved, err)
			}
		})
	}
}

func TestRenewOpenFailureKeepsContext(t *testing.T) {
	a, r, output := renewable(t)
	var long []string
	for i := range 3 {
		text := fmt.Sprintf("request %d %s", i, strings.Repeat("é", 4000))
		a.conversation.addEntry(session.Entry{Role: session.RoleUser, Text: text})
		long = append(long, text)
	}
	r.fail = true
	renew(t, a)
	if !strings.Contains(output.String(), "cannot start · Use /model to start another thread.") || a.conversation.agent != nil {
		t.Fatal(output.String())
	}
	if !strings.Contains(output.String(), "The previous conversation is saved; use /resume to go back.") || strings.Contains(output.String(), "Conversation renewed") {
		t.Fatal(output.String())
	}
	if !strings.Contains(a.conversation.history.Carried, "build the parser") || a.coord.Handoff != a.conversation.history.Carried+"\nBefore continuing implementation, inspect the working tree and verify unfinished work." {
		t.Fatalf("history=%+v handoff=%q", a.conversation.history, a.coord.Handoff)
	}
	r.fail = false
	if _, err := a.command(t.Context(), "/model alt/x"); err != nil {
		t.Fatal(err)
	}
	if err := a.chat(t.Context(), "next"); err != nil {
		t.Fatal(err)
	}
	expectCarriedOnce(t, r.inputs["thread-1"][0], append(long, "build the parser")...)
	if strings.Contains(r.inputs["thread-1"][0], "[… cut …]") {
		t.Fatal("carried context cut with budget free")
	}
}

func TestRenewKeepsConflictWorktrees(t *testing.T) {
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		return "done", put(options.WorkDir, "base.txt", taskName(task)+"\n")
	}, []string{"a", "b"})
	r.run(t, "go")
	r.expectWorktrees(t, 1)
	previous := r.conversation.id()
	dirs := r.sessionWorktrees()
	r.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "fresh", ModelName: "m"}, nil
	}

	renew(t, r.app)
	if _, err := r.command(t.Context(), "/clean"); err != nil {
		t.Fatal(err)
	}

	r.expectWorktrees(t, 1)
	if want := "Kept conflict worktrees:\n" + dirs[0]; !strings.Contains(r.log(), want) {
		t.Fatal(r.log())
	}
	saved := onlySaved(t, r.store)
	if saved.ID != previous || !slices.ContainsFunc(saved.Jobs, func(j session.Job) bool { return j.WorktreePath == dirs[0] }) {
		t.Fatalf("previous session = %+v", saved)
	}
}

func TestRenewChainKeepsLatestExchangeAndOneInspectionNotice(t *testing.T) {
	store := tempStore(t, true)
	if err := put(".", "dirty.txt", "x\n"); err != nil {
		t.Fatal(err)
	}
	history := session.History{}
	for i := range 8 {
		history.Jobs = append(history.Jobs, session.Job{ID: fmt.Sprintf("job-%d", i), State: session.StateCompleted, Task: strings.Repeat("t", 500), Result: strings.Repeat("r", 500)})
		history.Entries = append(history.Entries,
			session.Entry{Role: session.RoleUser, Text: strings.Repeat("u", 3000)},
			session.Entry{Role: session.RoleOrchestrator, Text: strings.Repeat("o", 3000)})
	}
	history.Entries = append(history.Entries,
		session.Entry{Role: session.RoleUser, Text: "LATEST QUESTION"},
		session.Entry{Role: session.RoleOrchestrator, Text: "LATEST ANSWER"})
	a := fakeApp(t, store, history, nil, nil)
	r := &recorder{inputs: map[string][]string{}}
	a.principal = r.open
	a.setUI(captureUI(&strings.Builder{}))

	renew(t, a)
	if strings.Contains(a.coord.Handoff, "dirty.txt") {
		t.Fatal(a.coord.Handoff)
	}
	for _, want := range []string{"Recent delegations:", "inspect the working tree"} {
		if !strings.Contains(a.coord.Handoff, want) || strings.Contains(a.conversation.history.Carried, want) {
			t.Fatalf("%q: handoff=%q", want, a.coord.Handoff)
		}
	}
	if err := a.chat(t.Context(), "second chat"); err != nil {
		t.Fatal(err)
	}
	renew(t, a)
	if err := a.chat(t.Context(), "third chat"); err != nil {
		t.Fatal(err)
	}

	got := r.inputs["thread-2"][0]
	expectCarriedOnce(t, got, "LATEST QUESTION", "LATEST ANSWER", "second chat", "inspect the working tree")
	if strings.Contains(got, "dirty.txt") {
		t.Fatal(got)
	}
}

func TestResumeAfterRenewDropsRenewedContext(t *testing.T) {
	a, r, _ := renewable(t)
	previous := a.conversation.id()
	renew(t, a)
	a.prompter.ask = func(tui.Prompt) string { return previous }
	if _, err := a.command(t.Context(), "/resume"); err != nil {
		t.Fatal(err)
	}
	if a.conversation.id() != previous || a.coord.Handoff != "" || a.conversation.history.Carried != "" {
		t.Fatalf("history=%+v handoff=%q", a.conversation.history, a.coord.Handoff)
	}
	if err := a.chat(t.Context(), "next"); err != nil {
		t.Fatal(err)
	}
	if got := r.inputs[fmt.Sprintf("thread-%d", len(r.agents))]; len(got) != 1 || strings.Contains(got[0], "Relay handoff") {
		t.Fatal(got)
	}
}

func TestRenewSaveFailureChangesNothing(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{ID: "../invalid", Handoff: "pending", Entries: []session.Entry{{Role: session.RoleUser, Text: "go"}}}, nil, nil)
	agent := a.conversation.agent.(*harnesstest.Agent)
	before, state := a.conversation.snapshot(), a.coord.Snapshot()
	cleared := 0
	a.setUI(tui.UI{Reset: func() { cleared++ }})
	if handled, err := a.command(t.Context(), "/renew"); !handled || err == nil {
		t.Fatal(handled, err)
	}
	if cleared != 0 || agent.Closed || a.conversation.agent != agent || !reflect.DeepEqual(a.coord.Snapshot(), state) || a.coord.Handoff != "pending" {
		t.Fatal("session changed")
	}
	if h := a.conversation.snapshot(); h.ID != before.ID || h.Carried != before.Carried || !reflect.DeepEqual(h.Entries, before.Entries) {
		t.Fatalf("history = %+v", h)
	}
}

func TestNewSessionDropsAPendingRecoveryMenu(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "fresh", ModelName: model}, nil
	}
	a.recoveryPending = true
	if handled, err := a.command(t.Context(), "/new"); !handled || err != nil || a.recoveryPending {
		t.Fatal(handled, err, a.recoveryPending)
	}
}

func savedSession(t *testing.T, store *session.Store, id string) session.History {
	t.Helper()
	h, err := store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func historyRequests(page session.HistoryPage) (requests []string, earlier []int) {
	for _, exchange := range page.Exchanges {
		requests = append(requests, exchange.Messages[0].Text)
		earlier = append(earlier, exchange.EarlierChat)
	}
	return requests, earlier
}

func TestRenewalChainIsReadableAfterReload(t *testing.T) {
	a, _, _ := renewable(t)
	ids := []string{a.conversation.id()}
	for _, text := range []string{"second chat", "third chat"} {
		renew(t, a)
		if err := a.chat(t.Context(), text); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.conversation.id())
	}
	for i := 1; i < len(ids); i++ {
		want := &session.Renewal{Previous: ids[i-1], Entries: len(savedSession(t, a.store, ids[i-1]).Entries)}
		if got := savedSession(t, a.store, ids[i]).Renewal; !reflect.DeepEqual(got, want) {
			t.Fatalf("renewal = %+v, want %+v", got, want)
		}
	}
	first := savedSession(t, a.store, ids[0])
	first.Entries = append(first.Entries, session.Entry{Role: session.RoleUser, Text: "added after renewal"})
	if err := a.store.Save(&first); err != nil {
		t.Fatal(err)
	}

	b := newApp(a.store, func(tui.Prompt) string { return ids[2] }, tui.UI{})
	b.setUI(captureUI(&strings.Builder{}))
	b.discoverAll = func(context.Context) registry.Discovery {
		return registry.Discovery{Models: map[string][]string{"fake": {"m"}}}
	}
	b.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: resume, ModelName: model}, nil
	}
	if found, err := b.discover(t.Context()); err != nil || !found {
		t.Fatal(found, err)
	}
	if err := b.resumeSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	page, err := b.coord.SessionHistory(session.HistoryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	requests, earlier := historyRequests(page)
	if !slices.Equal(requests, []string{"build the parser", "second chat", "third chat"}) || !slices.Equal(earlier, []int{2, 1, 0}) || page.NextCursor != "" || len(page.Notes) != 0 {
		t.Fatalf("page = %+v", page)
	}
}

func TestRenewedCutSurvivesReload(t *testing.T) {
	const hint = "session_history"
	a, r, _ := renewable(t)
	a.conversation.addEntry(session.Entry{Role: session.RoleUser, Text: strings.Repeat("é", 7000)})
	var ids []string
	for _, text := range []string{"second chat", "third chat"} {
		renew(t, a)
		if err := a.chat(t.Context(), text); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.conversation.id())
	}
	for _, id := range ids {
		saved := savedSession(t, a.store, id)
		if saved.Renewal == nil || !saved.Renewal.Truncated || strings.Contains(saved.Carried, hint) {
			t.Fatalf("renewal = %+v", saved.Renewal)
		}
	}
	a.prompter.ask = func(tui.Prompt) string { return ids[1] }
	for _, command := range []string{"/new", "/resume", "/model alt/x"} {
		if _, err := a.command(t.Context(), command); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.chat(t.Context(), "after switch"); err != nil {
		t.Fatal(err)
	}
	got := r.inputs[fmt.Sprintf("thread-%d", len(r.agents))]
	if n := strings.Count(got[len(got)-1], hint); n != 1 {
		t.Fatalf("hint %d times in:\n%s", n, got[len(got)-1])
	}
}

func TestHistoryCursorFailsInAnotherChat(t *testing.T) {
	for _, command := range []string{"/new", "/clear", "/renew", "/resume"} {
		t.Run(command, func(t *testing.T) {
			store := tempStore(t, false)
			other := session.History{Harness: "fake", Model: "m", Entries: []session.Entry{{Role: session.RoleUser, Text: "unrelated"}}}
			if err := store.Save(&other); err != nil {
				t.Fatal(err)
			}
			a := fakeApp(t, store, session.History{Entries: []session.Entry{
				{Role: session.RoleUser, Text: strings.Repeat("a", 8000)},
				{Role: session.RoleUser, Text: strings.Repeat("b", 8000)},
			}}, nil, nil)
			a.coord.Source = historySource{&a.conversation, a.store}
			a.prompter.ask = func(tui.Prompt) string { return other.ID }
			a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
				return &harnesstest.Agent{NativeID: "fresh", ModelName: model}, nil
			}
			first, err := a.coord.SessionHistory(session.HistoryRequest{})
			if err != nil || first.NextCursor == "" {
				t.Fatal(first.NextCursor, err)
			}
			next := session.HistoryRequest{Cursor: first.NextCursor}
			if err := a.save(); err != nil {
				t.Fatal(err)
			}
			if _, err := a.coord.SessionHistory(next); err != nil {
				t.Fatalf("cursor lost by the first save: %v", err)
			}
			if handled, err := a.command(t.Context(), command); !handled || err != nil {
				t.Fatal(handled, err)
			}
			if _, err := a.coord.SessionHistory(next); !errors.Is(err, session.ErrHistoryCursor) {
				t.Fatalf("cursor after %s = %v", command, err)
			}
		})
	}
}

func TestRenewedHistoryShowsOnlyVerifiedDelegations(t *testing.T) {
	store := tempStore(t, false)
	old := session.History{
		Harness: "fake",
		Model:   "m",
		Entries: []session.Entry{
			{Role: session.RoleUser, Text: "build"},
			{Role: session.RoleSubagent, Title: "[legacy] fake/m · completed", Text: "legacy result"},
			{Role: session.RoleSubagent, Title: "[current] fake/m · completed", Text: "current result", JobID: "current"},
		},
		Jobs: []session.Job{
			{ID: "legacy", Harness: "fake", Model: "m", State: session.StateCompleted, Task: "legacy task"},
			{ID: "current", Harness: "fake", Model: "m", State: session.StateCompleted, Task: "current task"},
			{ID: "lost", Harness: "fake", Model: "m", State: session.StateRunning, Task: "vanished work"},
		},
	}
	if err := store.Save(&old); err != nil {
		t.Fatal(err)
	}
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.coord.Source = historySource{&a.conversation, a.store}
	a.prompter.ask = func(tui.Prompt) string { return old.ID }
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: cmp.Or(resume, "fresh"), ModelName: model}, nil
	}
	if err := a.resumeSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	renew(t, a)
	saved := savedSession(t, store, old.ID)
	if len(saved.Jobs) != 3 || saved.Jobs[2].State != session.StateInterrupted || saved.Jobs[2].Task != "vanished work" {
		t.Fatalf("saved jobs = %+v", saved.Jobs)
	}
	later := saved
	later.Entries = append(slices.Clone(saved.Entries), session.Entry{Role: session.RoleSubagent, Text: "late result", JobID: "late"})
	later.Jobs = append(slices.Clone(saved.Jobs), session.Job{ID: "late", Harness: "fake", Model: "m", State: session.StateCompleted, Task: "afterthought"})
	if err := store.Save(&later); err != nil {
		t.Fatal(err)
	}

	page, err := a.coord.SessionHistory(session.HistoryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Exchanges) != 1 {
		t.Fatalf("page = %+v", page)
	}
	var delegated []string
	for _, d := range page.Exchanges[0].Delegations {
		delegated = append(delegated, d.ID)
	}
	if !slices.Equal(delegated, []string{"legacy", "current"}) {
		t.Fatalf("delegations = %q", delegated)
	}
	for _, query := range []string{"vanished", "afterthought"} {
		if page, err := a.coord.SessionHistory(session.HistoryRequest{Query: query}); err != nil || len(page.Exchanges) != 0 {
			t.Fatalf("%s = %+v, %v", query, page, err)
		}
	}
	if got := savedSession(t, store, old.ID); !reflect.DeepEqual(got.Jobs, later.Jobs) {
		t.Fatalf("saved jobs changed: %+v", got.Jobs)
	}
}

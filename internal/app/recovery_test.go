package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"os"
	"path/filepath"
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

var recoveryNow = time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)

func recoveryApp(h session.History) *app {
	a := newApp(nil, nil, tui.UI{})
	h.Harness, h.Model = "fake", "m"
	a.conversation.load(h)
	a.coord = session.New(map[string][]string{"fake": {"m"}, "alt": {"x"}})
	a.coord.Restore(&h)
	return a
}

func summary(t *testing.T, a *app) string {
	t.Helper()
	text, paused := a.recoverySummary(recoveryNow)
	if !paused {
		t.Fatal("no recovery view")
	}
	return text
}

func values(options []tui.SelectOption) []string {
	var list []string
	for _, option := range options {
		list = append(list, option.Value)
	}
	return list
}

func orchestratorPause(attempts ...session.Attempt) session.History {
	return session.History{
		Goals:     []string{"Earlier work", "Implement authentication\nmiddleware"},
		Principal: &session.Pause{Input: instructions + "Implement authentication middleware", Attempts: attempts},
	}
}

func TestRecoveryOrchestrator(t *testing.T) {
	a := recoveryApp(orchestratorPause(session.Attempt{Harness: "fake", Model: "m", Activity: []session.Activity{
		{Action: "edit", Done: true, Paths: []string{"middleware.go"}},
		{Action: "command"},
	}}))
	a.limits.record("fake", window(100, recoveryNow.Add(270*time.Minute)).Groups, recoveryNow)
	want := strings.Join([]string{
		"Orchestrator paused · Quota exhausted",
		"fake/m · Resets at 16:30",
		"",
		"Request     Implement authentication middleware",
		"Finished    edit middleware.go",
		"Started     command · Outcome unknown",
	}, "\n")
	if got := summary(t, a); got != want {
		t.Fatalf("summary:\n%s\nwant:\n%s", got, want)
	}
	options := a.recoveryChoices()
	if !slices.Equal(values(options), []string{recoverSwitch, recoverRetry, recoverCancel, recoverStay}) || !strings.Contains(options[1].Label, "same thread · fake/m") {
		t.Fatalf("choices = %+v", options)
	}
}

func TestRecoveryMissingActivity(t *testing.T) {
	for _, attempts := range [][]session.Attempt{nil, {{Harness: "fake", Model: "m"}}} {
		got := summary(t, recoveryApp(orchestratorPause(attempts...)))
		if !strings.Contains(got, "fake/m · Reset unknown · See /usage") || !strings.Contains(got, "No tool activity recorded.") || strings.Contains(got, "omitted") {
			t.Fatalf("summary:\n%s", got)
		}
	}
}

func TestRecoveryRepeatedPause(t *testing.T) {
	got := summary(t, recoveryApp(orchestratorPause(
		session.Attempt{Harness: "alt", Model: "x", Activity: []session.Activity{{Action: "read", Done: true}, {Action: "search", Done: true}, {Action: "edit", Done: true, Paths: []string{"a", "b", "c", "d"}}}},
		session.Attempt{Harness: "fake", Model: "m", Activity: []session.Activity{{Action: "command"}, {Action: "web", Done: true}}},
	)))
	want := strings.Join([]string{
		"Earlier actions omitted: 2",
		"Attempt 1 of 2 · alt/x",
		"Finished    edit a, b, c (+1 more)",
		"Attempt 2 of 2 · fake/m",
		"Started     command · Outcome unknown",
		"Finished    web",
	}, "\n")
	if !strings.HasSuffix(got, want) || !strings.Contains(got, "\nfake/m · ") {
		t.Fatalf("summary:\n%s", got)
	}
}

func TestRecoveryBatchReview(t *testing.T) {
	h := orchestratorPause(session.Attempt{Harness: "fake", Model: "m"})
	h.Principal = &session.Pause{Input: "Relay delegation batch finished:\nDo not rerun these delegations.", Job: "job-2", Batch: []string{"job-1", "job-2"}, Attempts: h.Principal.Attempts}
	h.Jobs = []session.Job{
		{ID: "job-1", Harness: "fake", Model: "m", State: session.StateCompleted, Task: "Backend"},
		{ID: "job-2", Harness: "alt", Model: "x", State: session.StateFailed, Task: "Frontend"},
	}
	want := strings.Join([]string{
		"Orchestrator paused · Quota exhausted",
		"fake/m · Reset unknown · See /usage",
		"",
		"Pending     Review the completed batch",
		"Completed   job-1  Backend",
		"Failed      job-2  Frontend",
		"Request     Implement authentication middleware",
		"No tool activity recorded.",
	}, "\n")
	if got := summary(t, recoveryApp(h)); got != want {
		t.Fatalf("summary:\n%s\nwant:\n%s", got, want)
	}
}

func delegationPause(jobs []session.Job, pauses ...session.Pause) session.History {
	h := session.History{Jobs: jobs, PausedJobs: pauses}
	for _, job := range jobs {
		h.Batch = append(h.Batch, job.ID)
	}
	return h
}

func TestRecoverySeveralPausedJobs(t *testing.T) {
	a := recoveryApp(delegationPause([]session.Job{
		{ID: "job-1", Harness: "fake", Model: "m", State: session.StateCompleted, Task: "Backend implementation"},
		{ID: "job-2", Harness: "alt", Model: "x", State: session.StatePaused, Task: "Frontend implementation"},
		{ID: "job-3", Harness: "fake", Model: "m", State: session.StatePaused, Task: "Documentation"},
	},
		session.Pause{Input: "Frontend implementation", Job: "job-2", Attempts: []session.Attempt{{Harness: "alt", Model: "x", Activity: []session.Activity{{Action: "edit", Paths: []string{"a.go"}}}}}},
		session.Pause{Input: "Documentation", Job: "job-3"},
	))
	a.limits.record("alt", window(100, recoveryNow.Add(time.Hour)).Groups, recoveryNow)
	want := strings.Join([]string{
		"Delegation paused · Quota exhausted",
		"",
		"Completed   job-1  Backend implementation",
		"Paused      job-2  Frontend implementation",
		"    alt/x · Resets at 13:00",
		"    Edits may be in the shared tree · State unconfirmed",
		"    Started     edit a.go · Outcome unknown",
		"Paused      job-3  Documentation",
		"    fake/m · Reset unknown · See /usage",
		"    Edits may be in the shared tree · State unconfirmed",
		"    No tool activity recorded.",
	}, "\n")
	if got := summary(t, a); got != want {
		t.Fatalf("summary:\n%s\nwant:\n%s", got, want)
	}
	options := a.recoveryChoices()
	if !slices.Equal(values(options), []string{recoverSwitchAll, recoverRetryAll, recoverSelect, recoverCancelAll, recoverStay}) || !strings.HasSuffix(options[1].Label, "alt/x, fake/m") {
		t.Fatalf("choices = %+v", options)
	}
	if got := values(a.pausedJobChoices()); !slices.Equal(got, []string{"job-2", "job-3"}) {
		t.Fatalf("job choices = %q", got)
	}
}

func TestRecoveryPausedWriterEvidence(t *testing.T) {
	const (
		unknown  = "Edits may be in the shared tree · State unconfirmed"
		possible = "An attempt may also have edited the shared tree · State unconfirmed"
		isolated = "Attempt ran in an isolated worktree · No saved edits recorded"
		patch    = "Saved patch: /p/job.patch"
		worktree = "Preserved worktree: /wt/job"
	)
	shared, alone := []bool{false, false}, []bool{true, true}
	for _, c := range []struct {
		name, patch, worktree string
		access                session.Access
		attempts              []bool
		want                  []string
	}{
		{"read only", "", "", session.AccessRead, shared, nil},
		{"read only with artifacts", "/p/job.patch", "/wt/job", session.AccessRead, shared, []string{patch, worktree}},
		{"neither", "", "", session.AccessWrite, shared, []string{unknown}},
		{"default access", "", "", "", []bool{false}, []string{unknown}},
		{"no attempts", "", "", session.AccessWrite, nil, []string{unknown}},
		{"patch after several attempts", "/p/job.patch", "", session.AccessWrite, shared, []string{patch, possible}},
		{"worktree after several attempts", "", "/wt/job", "", shared, []string{worktree, possible}},
		{"patch", "/p/job.patch", "", session.AccessWrite, []bool{false}, []string{patch}},
		{"worktree", "", "/wt/job", session.AccessWrite, []bool{false}, []string{worktree}},
		{"isolated", "", "", session.AccessWrite, []bool{true}, []string{isolated}},
		{"isolated several times", "", "", "", alone, []string{isolated}},
		{"isolated with patch", "/p/job.patch", "", session.AccessWrite, alone, []string{patch}},
		{"isolated with worktree", "", "/wt/job", "", alone, []string{worktree}},
		{"shared after isolated", "", "", session.AccessWrite, []bool{true, false}, []string{unknown}},
		{"isolated after shared", "", "", session.AccessWrite, []bool{false, true}, []string{unknown}},
		{"patch from mixed attempts", "/p/job.patch", "", session.AccessWrite, []bool{true, false}, []string{patch, possible}},
		{"read only isolated", "", "", session.AccessRead, alone, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var attempts []session.Attempt
			for _, inWorktree := range c.attempts {
				attempts = append(attempts, session.Attempt{Isolated: inWorktree})
			}
			a := recoveryApp(delegationPause(
				[]session.Job{{ID: "job-1", Harness: "alt", Model: "x", State: session.StatePaused, Access: c.access, PatchPath: c.patch, WorktreePath: c.worktree}},
				session.Pause{Job: "job-1", Attempts: attempts},
			))
			got := summary(t, a)
			var evidence []string
			for _, line := range strings.Split(got, "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "Saved patch:") || strings.HasPrefix(line, "Preserved worktree:") || strings.Contains(line, "shared tree") || strings.Contains(line, "isolated worktree") {
					evidence = append(evidence, line)
				}
			}
			if !slices.Equal(evidence, c.want) || strings.Contains(got, "merged") {
				t.Fatalf("evidence = %q, want %q:\n%s", evidence, c.want, got)
			}
			options := a.recoveryChoices()
			if !slices.Equal(values(options), []string{recoverSwitch, recoverRetry, recoverCancel, recoverStay}) || !strings.HasSuffix(options[1].Label, "fresh · alt/x") {
				t.Fatalf("choices = %+v", options)
			}
		})
	}
}

func TestRecoveryIgnoresAdvisoryWarnings(t *testing.T) {
	a := recoveryApp(session.History{})
	if warnings := a.limits.record("fake", []harness.UsageGroup{{Windows: []harness.UsageWindow{{UsedPercent: 100}}}}, recoveryNow); len(warnings) == 0 {
		t.Fatal("no advisory warning")
	}
	if text, paused := a.recoverySummary(recoveryNow); paused || text != "" || a.recoveryChoices() != nil || a.pausedJobChoices() != nil {
		t.Fatalf("recovery without a pause: %q, %v", text, paused)
	}
}

type scripted struct {
	t       *testing.T
	answers []string
	prompts []tui.Prompt
	onAsk   func(tui.Prompt)
}

func script(t *testing.T, a *app, answers ...string) *scripted {
	s := &scripted{t: t, answers: answers}
	a.prompter.ask = func(p tui.Prompt) string {
		s.prompts = append(s.prompts, p)
		if s.onAsk != nil {
			s.onAsk(p)
		}
		if len(s.answers) == 0 {
			t.Errorf("unscripted prompt %q", p.Text)
			if p.Kind == tui.Chat {
				return "/exit"
			}
			return ""
		}
		answer := s.answers[0]
		s.answers = s.answers[1:]
		return answer
	}
	return s
}

func (s *scripted) converse(a *app) {
	s.t.Helper()
	if err := a.converse(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	s.done()
}

func (s *scripted) done() {
	s.t.Helper()
	if len(s.answers) != 0 {
		s.t.Fatalf("unused answers %q", s.answers)
	}
}

func (s *scripted) kinds() (kinds []tui.Kind) {
	for _, p := range s.prompts {
		kinds = append(kinds, p.Kind)
	}
	return kinds
}

func recoverWith(t *testing.T, a *app, answers ...string) {
	t.Helper()
	s := script(t, a, answers...)
	if handled, err := a.command(t.Context(), "/recover"); !handled || err != nil {
		t.Fatalf("/recover = %v, %v", handled, err)
	}
	s.done()
}

func interactiveUI(out *strings.Builder) tui.UI {
	ui := captureUI(out)
	ui.Status = func(tui.Status) {}
	return ui
}

func switchable(a *app, reply func(string) (string, error)) *[]string {
	var inputs []string
	a.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "switched", ModelName: model, OnTurn: func(_ context.Context, input string) (string, error) {
			inputs = append(inputs, input)
			return reply(input)
		}}, nil
	}
	return &inputs
}

func answered(string) (string, error) { return "answered", nil }

func exhausted(string) (string, error) { return "", harness.ErrQuota }

func TestRecoverEscapeSendsNothingAndRetryResends(t *testing.T) {
	a, inputs := pausedPrincipal(t, tempStore(t, false))
	var out strings.Builder
	a.setUI(captureUI(&out))
	s := script(t, a, "/recover", "", "/retry", "/exit")
	var calls []int
	s.onAsk = func(tui.Prompt) { calls = append(calls, len(*inputs)) }
	s.converse(a)
	if !slices.Equal(calls, []int{1, 1, 1, 2}) || (*inputs)[1] != (*inputs)[0] {
		t.Fatalf("calls = %v inputs = %q", calls, *inputs)
	}
	if !strings.Contains(out.String(), "Orchestrator paused · Quota exhausted") || a.coord.Principal == nil {
		t.Fatal(out.String())
	}
}

func TestShortcutsStillWorkAfterDismissal(t *testing.T) {
	t.Run("orchestrator", func(t *testing.T) {
		a, old := pausedPrincipal(t, tempStore(t, false))
		inputs := switchable(a, answered)
		s := script(t, a, "/recover", "", "/model alt/x", "/exit")
		s.converse(a)
		if len(*old) != 1 || len(*inputs) != 1 || !strings.HasSuffix((*inputs)[0], "\n\n"+instructions+"build the parser") || a.coord.Principal != nil {
			t.Fatal(*old, *inputs)
		}
	})
	for _, one := range []bool{false, true} {
		t.Run(fmt.Sprintf("worker one=%t", one), func(t *testing.T) {
			r, ran := pausedWriters(t)
			command := "/retry alt/x"
			want := []string{"b alt/x", "c alt/x"}
			if one {
				command, want = "/retry "+r.job(t, "b").ID+" alt/x", want[:1]
			}
			script(t, r.app, "/recover", "", command, "/exit").converse(r.app)
			if got := ran(); !slices.Equal(got, want) || r.conversation.target() != "fake/m" {
				t.Fatalf("ran = %q\n%s", got, r.log())
			}
		})
	}
}

func TestQuotaOnRetryReturnsToTheMenu(t *testing.T) {
	a, inputs := pausedPrincipal(t, tempStore(t, false))
	var out strings.Builder
	a.setUI(interactiveUI(&out))
	s := script(t, a, recoverRetry, recoverRetry, "", "/exit")
	var calls []int
	s.onAsk = func(tui.Prompt) {
		calls = append(calls, len(*inputs))
		if a.coord.Idle() != nil || a.modes.turnCtx() != nil {
			t.Error("prompted inside a turn")
		}
	}
	a.recoveryPending = true
	s.converse(a)
	if !slices.Equal(s.kinds(), []tui.Kind{tui.Select, tui.Select, tui.Select, tui.Chat}) || !slices.Equal(calls, []int{1, 2, 3, 3}) {
		t.Fatalf("kinds = %v calls = %v", s.kinds(), calls)
	}
}

func TestPlainPauseKeepsTheNextLine(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, func(*app, string) (string, error) { return "", harness.ErrQuota }, nil)
	var out strings.Builder
	a.setUI(captureUI(&out))
	s := script(t, a, "build the parser", "/jobs", "/exit")
	s.converse(a)
	if !slices.Equal(s.kinds(), []tui.Kind{tui.Chat, tui.Chat, tui.Chat}) {
		t.Fatalf("kinds = %v", s.kinds())
	}
	for _, want := range []string{principalPaused, "No delegations yet."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q:\n%s", want, out.String())
		}
	}
}

func TestMenuOpensOnceForANewPause(t *testing.T) {
	for _, dismissal := range []string{"", recoverStay} {
		t.Run(cmp.Or(dismissal, "escape"), func(t *testing.T) {
			calls := 0
			a := fakeApp(t, tempStore(t, false), session.History{}, func(*app, string) (string, error) {
				calls++
				return "", harness.ErrQuota
			}, nil)
			var out strings.Builder
			a.setUI(interactiveUI(&out))
			s := script(t, a, "build the parser", dismissal, "/jobs", "another", "/exit")
			s.converse(a)
			if !slices.Equal(s.kinds(), []tui.Kind{tui.Chat, tui.Select, tui.Chat, tui.Chat, tui.Chat}) || calls != 1 {
				t.Fatalf("kinds = %v calls = %d", s.kinds(), calls)
			}
		})
	}
}

func TestMenuStaysClosedWithoutAPause(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, func(*app, string) (string, error) { return "answered", nil }, nil)
	var out strings.Builder
	a.setUI(interactiveUI(&out))
	a.limits.record("fake", window(100, time.Now().Add(time.Hour)).Groups, time.Now())
	s := script(t, a, "hello", "/exit")
	s.converse(a)
	if !slices.Equal(s.kinds(), []tui.Kind{tui.Chat, tui.Chat}) {
		t.Fatalf("kinds = %v", s.kinds())
	}
}

func TestMenuSwitchesTheOrchestratorOnce(t *testing.T) {
	a, old := pausedPrincipal(t, tempStore(t, false))
	inputs := switchable(a, answered)
	recoverWith(t, a, recoverSwitch, "alt/x")
	if len(*old) != 1 || len(*inputs) != 1 || !strings.Contains((*inputs)[0], "Relay handoff") || !strings.HasSuffix((*inputs)[0], "\n\n"+instructions+"build the parser") {
		t.Fatal(*old, *inputs)
	}
	if err := a.chat(t.Context(), "next"); err != nil {
		t.Fatal(err)
	}
	if len(*inputs) != 2 || strings.Contains((*inputs)[1], "Relay handoff") || strings.Contains((*inputs)[1], "build the parser") || a.conversation.target() != "alt/x" {
		t.Fatal(*inputs)
	}
	if saved := onlySaved(t, a.store); !slices.Equal(saved.Goals, []string{"build the parser", "next"}) || saved.Principal != nil {
		t.Fatalf("%+v", saved)
	}
}

func TestDismissedOrInvalidPickersChangeNothing(t *testing.T) {
	for name, answers := range map[string][]string{
		"actions": {""},
		"stay":    {recoverStay},
		"model":   {recoverSwitch, ""},
		"effort":  {recoverSwitch, "alt/x", ""},
	} {
		t.Run(name, func(t *testing.T) {
			a, old := pausedPrincipal(t, tempStore(t, false))
			a.coord.SetModelSpecs(map[string][]session.ModelSpec{"alt": {{ID: "x", Effort: session.EffortSpec{Levels: []string{"low", "high"}}}}})
			inputs := switchable(a, answered)
			before, agent := a.coord.Snapshot(), a.conversation.agent
			recoverWith(t, a, answers...)
			if len(*old) != 1 || len(*inputs) != 0 || a.conversation.agent != agent || a.conversation.target() != "fake/m" || !reflect.DeepEqual(a.coord.Snapshot(), before) {
				t.Fatal(*old, *inputs, a.conversation.target())
			}
		})
	}
	for name, answers := range map[string][]string{"action": {"\x009"}, "model": {recoverSwitch, "\x009"}} {
		t.Run("invalid "+name, func(t *testing.T) {
			a, old := pausedPrincipal(t, tempStore(t, false))
			var out strings.Builder
			a.setUI(captureUI(&out))
			before := a.coord.Snapshot()
			s := script(t, a, append(append([]string{"/recover"}, answers...), "/exit")...)
			s.converse(a)
			if len(*old) != 1 || !strings.Contains(out.String(), "invalid recovery choice") || !reflect.DeepEqual(a.coord.Snapshot(), before) {
				t.Fatal(out.String())
			}
		})
	}
}

func TestRetryCurrentModelWithoutAnAgentKeepsTheInput(t *testing.T) {
	a, old := pausedPrincipal(t, tempStore(t, false))
	pending := a.coord.Principal.Input
	a.conversation.close()
	var out strings.Builder
	a.setUI(captureUI(&out))
	recoverWith(t, a, recoverRetry)
	if len(*old) != 1 || a.coord.Principal == nil || a.coord.Principal.Input != pending || !strings.Contains(out.String(), "Use /model CLI/model") {
		t.Fatal(out.String())
	}
}

func TestCancelledOrchestratorTurnIsNeverResent(t *testing.T) {
	for _, batch := range []bool{false, true} {
		t.Run(fmt.Sprintf("batch=%t", batch), func(t *testing.T) {
			store := tempStore(t, false)
			calls := 0
			a := fakeApp(t, store, session.History{}, func(a *app, _ string) (string, error) {
				calls++
				if batch && calls == 1 {
					_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "step"})
					return "queued", err
				}
				return "", harness.ErrQuota
			}, func(string, string) (string, error) { return "step done", nil })
			if err := a.chat(t.Context(), "build the parser"); err != nil {
				t.Fatal(err)
			}
			pending := a.coord.Principal.Input
			inputs := switchable(a, exhausted)
			recoverWith(t, a, recoverSwitch, "alt/x")
			if a.coord.Principal == nil || a.coord.Handoff == "" {
				t.Fatal("no waiting handoff")
			}
			recoverWith(t, a, recoverCancel)
			saved := onlySaved(t, store)
			if a.coord.Principal != nil || a.coord.IsPaused() || saved.Principal != nil || count(saved.Entries, "build the parser") != 1 {
				t.Fatalf("%+v", saved)
			}
			b, _ := restart(t, store, saved)
			var later []string
			b.conversation.agent = &harnesstest.Agent{NativeID: "switched", ModelName: "x", OnTurn: func(_ context.Context, input string) (string, error) {
				later = append(later, input)
				return "answered", nil
			}}
			for _, input := range []string{"/retry", "something else"} {
				if err := b.chat(t.Context(), input); err != nil {
					t.Fatal(err)
				}
			}
			if len(*inputs) != 1 || len(later) != 1 || !strings.HasSuffix(later[0], "something else") {
				t.Fatal(*inputs, later)
			}
			for _, unwanted := range []string{"Pending:", pending} {
				if strings.Contains(later[0], unwanted) {
					t.Errorf("input contains %q:\n%s", unwanted, later[0])
				}
			}
		})
	}
}

func pausedWriters(t *testing.T) (*parallelRun, func() []string) {
	t.Helper()
	var mu sync.Mutex
	quota := map[string]int{"b": 1, "c": 1}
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
	take := r.trackWorkers()
	r.run(t, "write")
	take()
	return r, take
}

func TestRecoveryActionsOnPausedJobs(t *testing.T) {
	type step struct {
		answers func(b, c string) []string
		ran     []string
		paused  int
		returns int
		output  string
	}
	answers := func(list ...string) func(string, string) []string {
		return func(string, string) []string { return list }
	}
	for name, steps := range map[string][]step{
		"retry one then the last": {
			{answers: func(b, _ string) []string { return []string{recoverSelect, b, recoverRetry} }, ran: []string{"b fake/m"}, paused: 1},
			{answers: answers(recoverSwitch, "alt/x"), ran: []string{"c alt/x"}, returns: 1},
		},
		"retry all on mixed current targets": {
			{answers: answers(recoverRetryAll), ran: []string{"b fake/m", "c alt/x"}, returns: 1},
		},
		"retry all on another model": {
			{answers: answers(recoverSwitchAll, "alt/x"), ran: []string{"b alt/x", "c alt/x"}, returns: 1},
		},
		"retry all on current models": {
			{answers: answers(recoverRetryAll), ran: []string{"b fake/m", "c fake/m"}, returns: 1},
		},
		"cancel one then the last": {
			{answers: func(b, _ string) []string { return []string{recoverSelect, b, recoverCancel} }, paused: 1, output: "1 still paused. Use /recover"},
			{answers: answers(recoverCancel), output: "1 completed, 2 cancelled. See /jobs"},
		},
		"cancel after a failed retry": {
			{answers: func(b, _ string) []string { return []string{recoverSelect, b, recoverRetry} }, ran: []string{"b fake/m"}, paused: 1},
			{answers: answers(recoverCancel), output: "1 completed, 1 failed, 1 cancelled. See /jobs"},
		},
		"cancel all": {
			{answers: answers(recoverCancelAll), output: "1 completed, 2 cancelled. See /jobs"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, ran := pausedWriters(t)
			b, c := r.job(t, "b"), r.job(t, "c")
			if name == "cancel after a failed retry" {
				open := r.subagent
				r.subagent = func(ctx context.Context, options harness.Options, name, model, resume string) (harness.Agent, error) {
					agent, err := open(ctx, options, name, model, resume)
					if err != nil {
						return nil, err
					}
					worker := agent.(*harnesstest.Agent)
					turn := worker.OnTurn
					worker.OnTurn = func(ctx context.Context, task string) (string, error) {
						_, err := turn(ctx, task)
						return "", errors.Join(err, errors.New("worker failed"))
					}
					return worker, nil
				}
			}
			if name == "retry all on mixed current targets" {
				c.Harness, c.Model = "alt", "x"
				r.conversation.amend(r.coord, c)
			}
			for _, s := range steps {
				recoverWith(t, r.app, s.answers(b.ID, c.ID)...)
				if got := ran(); !slices.Equal(got, s.ran) {
					t.Fatalf("ran = %q, want %q\n%s", got, s.ran, r.log())
				}
				saved := onlySaved(t, r.store)
				if len(saved.PausedJobs) != s.paused || len(r.returns) != s.returns || !strings.Contains(r.log(), s.output) {
					t.Fatalf("paused = %d returns = %d\n%s", len(saved.PausedJobs), len(r.returns), r.log())
				}
				if r.conversation.target() != "fake/m" || r.job(t, "a").State != session.StateCompleted {
					t.Fatal(r.conversation.target(), r.job(t, "a"))
				}
				for _, job := range saved.Jobs {
					if job.State == session.StateCancelled {
						r.expectPatch(t, job, job.Task+".partial")
					}
				}
			}
		})
	}
}

func TestInspectionPreservesThePause(t *testing.T) {
	a, old := pausedPrincipal(t, tempStore(t, true))
	a.usage = func(context.Context, []string) []harness.ProviderUsage { return nil }
	var out strings.Builder
	a.setUI(captureUI(&out))
	before := a.coord.Snapshot()
	script(t, a, "/diff", "/jobs", "/usage", "/recover", "", "/exit").converse(a)
	if len(*old) != 1 || !reflect.DeepEqual(a.coord.Snapshot(), before) || !strings.Contains(out.String(), "Orchestrator paused · Quota exhausted") {
		t.Fatal(out.String())
	}
}

func TestCancelledRequestStaysLabelledInLaterHandoffs(t *testing.T) {
	const label = "- User (cancelled): build the parser"
	a, _ := pausedPrincipal(t, tempStore(t, false))
	a.coord.Handoff = session.Handoff(&session.History{Carried: "earlier"})
	recoverWith(t, a, recoverCancel)
	if !strings.Contains(a.coord.Handoff, label) {
		t.Fatal("waiting handoff", a.coord.Handoff)
	}
	saved := onlySaved(t, a.store)
	if !saved.Entries[0].Cancelled || saved.Entries[0].Text != "build the parser" || !strings.Contains(saved.Handoff, label) {
		t.Fatalf("%+v", saved)
	}
	restored, _ := restart(t, a.store, saved)
	if got := session.Handoff(new(restored.conversation.snapshot())); !strings.Contains(got, label) {
		t.Fatal("reopened session", got)
	}
	inputs := switchable(a, answered)
	if handled, err := a.command(t.Context(), "/model alt/x"); !handled || err != nil {
		t.Fatal(handled, err)
	}
	if err := a.chat(t.Context(), "next"); err != nil {
		t.Fatal(err)
	}
	if len(*inputs) != 1 || !strings.Contains((*inputs)[0], label) {
		t.Fatal("later switch", *inputs)
	}
	if handled, err := a.command(t.Context(), "/renew"); !handled || err != nil {
		t.Fatal(handled, err)
	}
	if h := a.conversation.snapshot(); !strings.Contains(h.Carried, label) || !strings.Contains(a.coord.Handoff, label) {
		t.Fatal("renew", h.Carried, a.coord.Handoff)
	}
}

func TestCancelledBatchReviewLeavesTheRequestUnlabelled(t *testing.T) {
	a, _ := pausedPrincipal(t, tempStore(t, false))
	a.coord.Principal.Batch = []string{"job"}
	recoverWith(t, a, recoverCancel)
	if saved := onlySaved(t, a.store); saved.Principal != nil || saved.Entries[0].Cancelled {
		t.Fatalf("%+v", saved)
	}
}

func TestClosingMessageCountsInterruptedJobs(t *testing.T) {
	history := session.History{
		Jobs: []session.Job{
			{ID: "done", State: session.StateCompleted},
			{ID: "lost", State: session.StateInterrupted},
			{ID: "held", Harness: "fake", Model: "m", State: session.StatePaused},
		},
		PausedJobs: []session.Pause{{Job: "held"}},
		Batch:      []string{"done", "lost", "held"},
	}
	a := fakeApp(t, tempStore(t, false), history, nil, nil)
	var out strings.Builder
	a.setUI(captureUI(&out))
	recoverWith(t, a, recoverCancel)
	if !strings.Contains(out.String(), "Delegation closed · 1 completed, 1 interrupted, 1 cancelled.") {
		t.Fatal(out.String())
	}
}

func TestCancellationReportsSaveFailures(t *testing.T) {
	for _, jobs := range []bool{false, true} {
		t.Run(fmt.Sprintf("jobs=%t", jobs), func(t *testing.T) {
			var a *app
			answer, closing := recoverCancel, "Cancelled the pending turn"
			if jobs {
				r, _ := pausedWriters(t)
				a, answer, closing = r.app, recoverCancelAll, "Delegation closed"
			} else {
				a, _ = pausedPrincipal(t, tempStore(t, false))
				a.coord.Handoff = session.Handoff(&session.History{Carried: "earlier"})
				if err := a.save(); err != nil {
					t.Fatal(err)
				}
			}
			config, err := os.UserConfigDir()
			if err != nil {
				t.Fatal(err)
			}
			projects := filepath.Join(config, "relay", "projects")
			if err := os.Rename(projects, projects+".away"); err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			var status tui.Status
			ui := captureUI(&out)
			ui.Status = func(s tui.Status) { status = s }
			a.setUI(ui)
			before, history, choices := a.coord.Snapshot(), a.conversation.snapshot(), a.recoveryChoices()
			s := script(t, a, answer)
			if handled, err := a.command(t.Context(), "/recover"); !handled || err == nil || !strings.Contains(err.Error(), projects) || strings.Contains(out.String(), closing) {
				t.Fatal(handled, err, out.String())
			}
			s.done()
			after := a.conversation.snapshot()
			if !reflect.DeepEqual(a.coord.Snapshot(), before) || !reflect.DeepEqual(after.Jobs, history.Jobs) {
				t.Fatal(a.coord.Snapshot(), after.Jobs)
			}
			after.Entries, history.Entries = after.Entries[:1], history.Entries[:1]
			after.Updated = history.Updated
			if !reflect.DeepEqual(after, history) || status.State != "Paused: quota" {
				t.Fatalf("status = %q\n%+v\n%+v", status.State, after, history)
			}
			s = script(t, a, "")
			if handled, err := a.command(t.Context(), "/recover"); !handled || err != nil || !reflect.DeepEqual(s.prompts[0].Options, choices) {
				t.Fatal(handled, err, s.prompts)
			}
			if err := os.Rename(projects+".away", projects); err != nil {
				t.Fatal(err)
			}
			recoverWith(t, a, answer)
			if saved := onlySaved(t, a.store); !strings.Contains(out.String(), closing) || a.coord.IsPaused() || saved.Principal != nil || len(saved.PausedJobs) != 0 {
				t.Fatalf("%+v\n%s", saved, out.String())
			}
		})
	}
}

func TestRecoverAndRetryWhilePausedWithIdleWork(t *testing.T) {
	for command, choice := range map[string][]string{"/recover": {recoverStay}, "/retry": nil} {
		t.Run(command, func(t *testing.T) {
			a, inputs := pausedPrincipal(t, tempStore(t, false))
			var out strings.Builder
			a.setUI(interactiveUI(&out))
			a.usage = func(context.Context, []string) []harness.ProviderUsage {
				a.liveCommand(t.Context(), command)
				return nil
			}
			answers := append([]string{recoverStay, "/usage"}, choice...)
			if command == "/retry" {
				answers = append(answers, recoverStay)
			}
			script(t, a, append(answers, "/exit")...).converse(a)
			if strings.Contains(out.String(), nothingPaused) || !strings.Contains(out.String(), command+" applies when the turn ends.") {
				t.Fatal(out.String())
			}
			if want := map[string]int{"/recover": 1, "/retry": 2}[command]; len(*inputs) != want {
				t.Fatalf("inputs = %q", *inputs)
			}
		})
	}
}

func TestRecoverAndRetryWithNothingPausedAndIdleWork(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var out strings.Builder
	a.setUI(captureUI(&out))
	a.usage = func(context.Context, []string) []harness.ProviderUsage {
		a.liveCommand(t.Context(), "/recover")
		a.liveCommand(t.Context(), "/retry")
		return nil
	}
	script(t, a, "/usage", "/exit").converse(a)
	if strings.Count(out.String(), nothingPaused) != 2 || strings.Contains(out.String(), "applies when") {
		t.Fatal(out.String())
	}
}

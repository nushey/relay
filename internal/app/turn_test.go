package app

import (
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
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func blockedTurn(started func()) func(context.Context, string) (string, error) {
	return func(ctx context.Context, _ string) (string, error) {
		started()
		<-ctx.Done()
		return "", ctx.Err()
	}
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
	id := a.conversation.history.Jobs[0].ID
	if runs != 1 || a.conversation.history.Principal == nil || a.conversation.history.Principal.Job != id {
		t.Fatal(runs, a.conversation.history.Principal)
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
	if runs != 1 || len(resumed) != 1 || resumed[0] != inputs[1] || !strings.Contains(resumed[0], id) || b.coord.Principal != nil || b.conversation.history.Principal != nil {
		t.Fatal(runs, resumed, b.coord.Principal)
	}
	if b.conversation.history.NativeID != "principal" || count(b.conversation.history.Entries, "reported") != 1 {
		t.Fatal(b.conversation.history.NativeID, b.conversation.history.Entries)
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
	a.setUI(tui.UI{Work: func(w tui.Work) { work, agents = w, append(agents, w.Agent) }})
	agent := a.conversation.agent.(*harnesstest.Agent)
	turn := agent.OnTurn
	agent.OnTurn = blockedTurn(func() { work.Cancel() })
	if err := a.chat(t.Context(), "first"); err != nil || count(a.conversation.history.Entries, turnCancelled) != 1 {
		t.Fatal(err, a.conversation.history.Entries)
	}
	agent.OnTurn = turn
	if err := a.chat(t.Context(), "second"); err != nil || count(a.conversation.history.Entries, "continued") != 1 {
		t.Fatal(err, a.conversation.history.Entries)
	}

	delegate = true
	a.subagent = func(_ context.Context, _ harness.Options, _, _, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "worker", OnTurn: blockedTurn(func() { work.Cancel() })}, nil
	}
	if err := a.chat(t.Context(), "delegate"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Orchestrator", "Subagent · fake/m", "Orchestrator", ""}; !reflect.DeepEqual(slices.Compact(agents)[4:], want) {
		t.Fatalf("work shown for %q", agents)
	}
	job := a.conversation.history.Jobs[0]
	if job.State != session.StateCancelled || job.Native != "worker" || count(a.conversation.history.Entries, "queued") != 1 || count(a.conversation.history.Entries, turnCancelled) != 2 {
		t.Fatal(a.conversation.history.Jobs, a.conversation.history.Entries)
	}
	entries, _, err := store.List()
	if err != nil || entries[0].Jobs[0].State != session.StateCancelled {
		t.Fatal(entries, err)
	}

	a.subagent = func(ctx context.Context, _ harness.Options, _, _, _ string) (harness.Agent, error) {
		work.Cancel()
		<-ctx.Done()
		return (*harnesstest.Agent)(nil), ctx.Err()
	}
	if err := a.chat(t.Context(), "cancel while opening"); err != nil || a.conversation.history.Jobs[1].State != session.StateCancelled {
		t.Fatal(err, a.conversation.history.Jobs)
	}
}

func toolCall(host harness.Host, action harness.Action, path string, done bool) {
	host.Activity(harness.ActivityEvent{ID: "1", Label: "secret-" + string(action), Action: action, Paths: []string{path}})
	if done {
		host.Activity(harness.ActivityEvent{ID: "1", Label: "secret-" + string(action), Action: action, Paths: []string{path}, Done: true})
	}
}

func TestPrincipalPauseSavesEveryAttempt(t *testing.T) {
	store := tempStore(t, false)
	calls := 0
	work := func(a *app, _ string) (string, error) {
		calls++
		toolCall(orchestratorHost{a}, harness.ActionRead, fmt.Sprintf("%d.go", calls), calls == 1)
		return "partial", harness.ErrQuota
	}
	a := fakeApp(t, store, session.History{}, work, nil)
	if err := a.chat(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	saved := onlySaved(t, store)
	b, _ := restart(t, store, saved)
	b.conversation.agent = &harnesstest.Agent{NativeID: "principal", ModelName: "m", OnTurn: func(context.Context, string) (string, error) { return "", harness.ErrQuota }}
	if err := b.chat(t.Context(), "/retry"); err != nil {
		t.Fatal(err)
	}
	saved = onlySaved(t, store)
	want := []session.Attempt{{Harness: "fake", Model: "m", Activity: []session.Activity{{Action: "read", Done: true, Paths: []string{"1.go"}}}}, {Harness: "fake", Model: "m"}}
	if !reflect.DeepEqual(saved.Principal.Attempts, want) {
		t.Fatalf("%+v", saved.Principal.Attempts)
	}
	raw, err := json.Marshal(saved)
	if err != nil || strings.Contains(string(raw), "secret-") {
		t.Fatalf("%s %v", raw, err)
	}
	entries := len(saved.Entries)
	b.conversation.agent = &harnesstest.Agent{NativeID: "principal", ModelName: "m", OnTurn: func(context.Context, string) (string, error) { return "done", nil }}
	if err := b.chat(t.Context(), "/retry"); err != nil {
		t.Fatal(err)
	}
	if saved = onlySaved(t, store); saved.Principal != nil || len(saved.Entries) <= entries || count(saved.Entries, "partial") != 1 {
		t.Fatalf("%+v", saved)
	}
}

func TestFailedSaveKeepsPauseActivityForTheNextSave(t *testing.T) {
	store := tempStore(t, false)
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	projects := filepath.Join(config, "relay", "projects")
	a := fakeApp(t, store, session.History{}, func(a *app, _ string) (string, error) {
		toolCall(orchestratorHost{a}, harness.ActionEdit, "a.go", false)
		if err := os.Rename(projects, projects+".away"); err != nil {
			return "", err
		}
		return "", harness.ErrQuota
	}, nil)
	if err := a.chat(t.Context(), "build"); err == nil {
		t.Fatal("save error swallowed")
	}
	if err := os.Rename(projects+".away", projects); err != nil {
		t.Fatal(err)
	}
	if err := a.save(); err != nil {
		t.Fatal(err)
	}
	if p := onlySaved(t, store).Principal; p == nil || len(p.Attempts) != 1 || len(p.Attempts[0].Activity) != 1 {
		t.Fatalf("%+v", p)
	}
}

func TestQuotaWhileReopeningKeepsThePauseAndItsAttempts(t *testing.T) {
	a, _ := pausedPrincipal(t, tempStore(t, false))
	a.conversation.agent.Close()
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) { return nil, harness.ErrQuota }
	if err := a.chat(t.Context(), "/retry"); err != nil {
		t.Fatal(err)
	}
	if p := onlySaved(t, a.store).Principal; p == nil || len(p.Attempts) != 2 || p.Attempts[1].Harness != "fake" {
		t.Fatalf("%+v", p)
	}
}

func TestSwitchedBatchReportCarriesActivityAfterReopen(t *testing.T) {
	const path = "evidence/report_review.go"
	store := tempStore(t, false)
	runs := map[string]int{}
	work := func(_, task string) (string, error) {
		runs[taskName(task)]++
		return "done", nil
	}
	calls := 0
	a := fakeApp(t, store, session.History{}, func(a *app, _ string) (string, error) {
		calls++
		if calls == 1 {
			_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "step"})
			return "queued", err
		}
		toolCall(orchestratorHost{a}, harness.ActionRead, path, true)
		return "", harness.ErrQuota
	}, work)
	if err := a.chat(t.Context(), "build the parser"); err != nil {
		t.Fatal(err)
	}
	saved := onlySaved(t, store)
	if saved.Principal == nil || len(saved.Principal.Batch) != 1 || !saved.Principal.DelegationAllowed {
		t.Fatalf("%+v", saved.Principal)
	}
	report := saved.Principal.Input
	b := fakeApp(t, store, saved, nil, work)
	var inputs []string
	b.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "next", ModelName: "x", OnTurn: func(_ context.Context, input string) (string, error) {
			inputs = append(inputs, input)
			if len(inputs) == 1 {
				_, err := b.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "follow up"})
				return "queued", err
			}
			return "reported", nil
		}}, nil
	}
	if handled, err := b.command(t.Context(), "/model alt/x"); err != nil || handled {
		t.Fatal(handled, err)
	}
	for _, input := range []string{"/model alt/x", "something unrelated"} {
		if err := b.chat(t.Context(), input); err != nil {
			t.Fatal(err)
		}
	}
	if len(inputs) != 3 || !reflect.DeepEqual(runs, map[string]int{"step": 1, "follow up": 1}) {
		t.Fatalf("runs = %v inputs = %q", runs, inputs)
	}
	if !strings.HasSuffix(inputs[0], "\n\n"+report) || !strings.Contains(inputs[0], "build the parser") || strings.Contains(inputs[0], "secret-") {
		t.Errorf("switched input = %q", inputs[0])
	}
	if !strings.Contains(inputs[0], path) {
		t.Errorf("switched batch report missing activity path %q:\n%s", path, inputs[0])
	}
	for _, later := range inputs[1:] {
		if strings.Contains(later, path) {
			t.Errorf("resolved activity in a later input:\n%s", later)
		}
	}
}

func TestBatchReportWaitsForAnOrchestrator(t *testing.T) {
	for _, test := range []struct {
		name           string
		retry, deliver []string
		modeFails      bool
	}{
		{name: "typed", retry: []string{"/retry fake/m"}, deliver: []string{"/model alt/x"}},
		{name: "menu", retry: []string{"/recover", recoverRetry}, deliver: []string{"/recover", recoverSwitch, "alt/x"}},
		{name: "mode switch fails", retry: []string{"/retry fake/m"}, deliver: []string{"/model alt/x"}, modeFails: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := tempStore(t, false)
			runs := 0
			a := fakeApp(t, store, session.History{}, func(a *app, _ string) (string, error) {
				_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "step"})
				return "queued", err
			}, func(string, string) (string, error) {
				runs++
				return "", harness.ErrQuota
			})
			if err := a.chat(t.Context(), "build the parser"); err != nil {
				t.Fatal(err)
			}
			saved := onlySaved(t, store)
			saved.NativeID, saved.Handoff = "principal", session.Handoff(&saved)
			b := fakeApp(t, store, saved, nil, nil)
			b.conversation.agent = nil
			b.principal = func(context.Context, string, string, string) (harness.Agent, error) {
				return nil, errors.New("cannot start")
			}
			b.subagent = func(context.Context, harness.Options, string, string, string) (harness.Agent, error) {
				return &harnesstest.Agent{NativeID: "worker", ModelName: "m", OnTurn: func(context.Context, string) (string, error) {
					runs++
					if test.modeFails {
						b.modes.setState(harness.ModeAsk, harness.ModeAuto)
					}
					return "step done", nil
				}}, nil
			}
			var out strings.Builder
			b.setUI(captureUI(&out))
			script(t, b, append(test.retry, "/exit")...).converse(b)
			pending := onlySaved(t, store)
			p, id := pending.Principal, pending.Jobs[0].ID
			if runs != 2 || p == nil || !slices.Equal(p.Batch, []string{id}) || p.Job != id || !p.DelegationAllowed || len(p.Attempts) != 0 {
				t.Fatalf("runs = %d pause = %+v\n%s", runs, p, out.String())
			}
			if !strings.Contains(pending.Handoff, "build the parser") || !strings.Contains(out.String(), reportPending) {
				t.Fatal(pending.Handoff, out.String())
			}

			c, _ := restart(t, store, pending)
			c.conversation.agent = nil
			inputs := switchable(c, answered)
			out.Reset()
			c.setUI(captureUI(&out))
			var status tui.Status
			c.ui.Status = func(s tui.Status) { status = s }
			c.updateStatus()
			if status.State != "Paused: report pending" {
				t.Fatal(status.State)
			}
			c.ui.Status = nil
			c.announcePause()
			text := summary(t, c)
			if !strings.HasPrefix(text, "Orchestrator paused · Batch report not delivered\n\n") || strings.Contains(text, "Reset") || strings.Contains(text, "tool activity") {
				t.Fatal(text)
			}
			script(t, c, append([]string{"hello"}, append(test.deliver, "/retry", "/exit")...)...).converse(c)
			if len(*inputs) != 1 || !strings.HasSuffix((*inputs)[0], "\n\n"+p.Input) || !strings.Contains((*inputs)[0], "build the parser") || runs != 2 {
				t.Fatalf("runs = %d inputs = %q\n%s", runs, *inputs, out.String())
			}
			if strings.Contains(out.String(), "on quota.") || !strings.Contains(out.String(), reportPending) {
				t.Fatal(out.String())
			}
			if done := onlySaved(t, store); done.Principal != nil || done.Handoff != "" || !slices.Equal(done.Goals, []string{"build the parser"}) {
				t.Fatalf("%+v", done)
			}
		})
	}
}

func TestMissingOrchestratorKeepsThePendingRequest(t *testing.T) {
	a, old := pausedPrincipal(t, tempStore(t, false))
	before := a.coord.Snapshot().Principal
	a.conversation.close()
	var out strings.Builder
	a.setUI(captureUI(&out))
	if err := a.chat(t.Context(), "/retry"); err != nil {
		t.Fatal(err)
	}
	if p := onlySaved(t, a.store).Principal; len(*old) != 1 || !reflect.DeepEqual(p, before) || !strings.Contains(out.String(), "Use /model CLI/model") {
		t.Fatal(p, out.String())
	}
}

func TestFailedRetryKeepsThePendingRequest(t *testing.T) {
	a, old := pausedPrincipal(t, tempStore(t, false))
	before := a.coord.Snapshot().Principal
	a.recoveryPending = false
	var out strings.Builder
	a.setUI(captureUI(&out))
	var inputs []string
	answer := func(err error) func(context.Context, string) (string, error) {
		return func(_ context.Context, input string) (string, error) {
			inputs = append(inputs, input)
			return "", err
		}
	}
	a.conversation.agent = &harnesstest.Agent{NativeID: "principal", ModelName: "m", OnTurn: answer(errors.New("network down"))}
	if err := a.chat(t.Context(), "/retry"); err != nil {
		t.Fatal(err)
	}
	saved := onlySaved(t, a.store)
	if !reflect.DeepEqual(saved.Principal, before) || a.recoveryPending {
		t.Fatalf("pause = %+v, menu = %t", saved.Principal, a.recoveryPending)
	}
	if !strings.Contains(out.String(), "network down") || !strings.Contains(out.String(), pendingKept) || strings.Contains(out.String(), principalPaused) {
		t.Fatal(out.String())
	}
	b, _ := restart(t, a.store, saved)
	b.conversation.agent = &harnesstest.Agent{NativeID: "principal", ModelName: "m", OnTurn: answer(nil)}
	if err := b.chat(t.Context(), "/retry"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(inputs, []string{(*old)[0], (*old)[0]}) || onlySaved(t, a.store).Principal != nil {
		t.Fatalf("inputs = %q", inputs)
	}
}

func TestRepeatedQuotaAfterSwitchKeepsTheOutstandingHandoff(t *testing.T) {
	for _, delegates := range []bool{false, true} {
		t.Run(fmt.Sprintf("delegates=%t", delegates), func(t *testing.T) {
			a, _ := pausedPrincipal(t, tempStore(t, false))
			var inputs []string
			a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
				agent := &harnesstest.Agent{NativeID: "next", ModelName: "x"}
				agent.OnTurn = func(_ context.Context, input string) (string, error) {
					inputs = append(inputs, input)
					toolCall(orchestratorHost{a}, harness.ActionEdit, fmt.Sprintf("attempt%d.go", len(inputs)), true)
					if delegates {
						if _, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "step"}); err != nil {
							return "", err
						}
					}
					return "", harness.ErrQuota
				}
				return agent, nil
			}
			if _, err := a.command(t.Context(), "/model alt/x"); err != nil {
				t.Fatal(err)
			}
			for _, input := range []string{"/model alt/x", "/retry", "/retry"} {
				if err := a.chat(t.Context(), input); err != nil {
					t.Fatal(err)
				}
			}
			if len(inputs) != 3 || inputs[1] != inputs[0] || inputs[2] != inputs[0] {
				t.Fatalf("inputs = %q", inputs)
			}
			if got := len(onlySaved(t, a.store).Principal.Attempts); got != 4 {
				t.Fatalf("attempts = %d", got)
			}
			if _, err := a.command(t.Context(), "/model fake/n"); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"attempt1.go", "attempt2.go", "attempt3.go"} {
				if !strings.Contains(a.coord.Handoff, want) {
					t.Fatalf("handoff missing %q:\n%s", want, a.coord.Handoff)
				}
			}
		})
	}
}

func TestNewPausesRequestRecoveryOnce(t *testing.T) {
	a, _ := pausedPrincipal(t, tempStore(t, false))
	if !a.recoveryPending {
		t.Fatal("orchestrator pause not flagged")
	}
	a.recoveryPending = false
	if err := a.chat(t.Context(), "hello"); err != nil || a.recoveryPending {
		t.Fatal(err, "blocked input flagged a pause")
	}
	r, _ := pausedWriters(t)
	if !r.recoveryPending || !strings.Contains(r.log(), delegatePaused) {
		t.Fatal(r.log())
	}
	r.recoveryPending = false
	if err := r.retryJobs(t.Context(), r.job(t, "b").ID, ""); err != nil || r.recoveryPending {
		t.Fatal(err, "waiting sibling flagged as a new pause")
	}
}

func readUntouched(t *testing.T, a *app) string {
	t.Helper()
	files := func() map[string]string {
		paths, err := filepath.Glob(filepath.Join(filepath.Dir(a.store.WorktreesDir()), "*.json"))
		if err != nil {
			t.Error(err)
		}
		saved := map[string]string{}
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Error(err)
			}
			saved[path] = string(data)
		}
		return saved
	}
	state, chat, jobs, saved := a.coord.Snapshot(), a.conversation.snapshot(), a.conversation.jobs(), files()
	page, err := a.coord.SessionHistory(session.HistoryRequest{})
	if err != nil {
		t.Error(err)
	}
	if !reflect.DeepEqual(a.coord.Snapshot(), state) || !reflect.DeepEqual(a.conversation.snapshot(), chat) || !reflect.DeepEqual(a.conversation.jobs(), jobs) || !reflect.DeepEqual(files(), saved) {
		t.Error("reading the history changed the session")
	}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Error(err)
	}
	return string(raw)
}

func TestHistoryReadsDuringTurnsAndPausesChangeNothing(t *testing.T) {
	var a *app
	var reads []string
	turns, quotas := 0, 2
	a = fakeApp(t, tempStore(t, false), session.History{}, func(*app, string) (string, error) {
		turns++
		if turns > 1 {
			return "reported", nil
		}
		a.conversation.agent.(*harnesstest.Agent).NativeID = "live-thread"
		reads = append(reads, readUntouched(t, a))
		for _, task := range []string{"steady", "flaky"} {
			if _, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: task, Access: session.AccessRead}); err != nil {
				return "", err
			}
		}
		return "queued", nil
	}, func(_, task string) (string, error) {
		if taskName(task) != "flaky" {
			return "done", nil
		}
		if quotas < 2 {
			reads = append(reads, readUntouched(t, a))
		}
		if quotas > 0 {
			quotas--
			return "", harness.ErrQuota
		}
		return "done", nil
	})
	a.coord.Source = historySource{&a.conversation, a.store}

	for _, input := range []string{"go live-thread", "/retry fake/n", "/retry fake/n"} {
		if err := a.chat(t.Context(), input); err != nil {
			t.Fatal(err)
		}
		if input != "/retry fake/n" || a.coord.IsPaused() {
			if !a.coord.IsPaused() {
				t.Fatal("job not paused")
			}
			reads = append(reads, readUntouched(t, a))
		}
	}

	if a.coord.IsPaused() || len(reads) != 5 {
		t.Fatalf("paused=%v reads=%d", a.coord.IsPaused(), len(reads))
	}
	for _, read := range reads {
		if strings.Contains(read, "live-thread") || !strings.Contains(read, "go [redacted]") {
			t.Fatalf("read = %s", read)
		}
	}
	jobs := a.conversation.jobs()
	entries := map[string]int{}
	for _, entry := range a.conversation.snapshot().Entries {
		if entry.Role == session.RoleSubagent {
			entries[entry.JobID]++
		}
	}
	if len(jobs) != 2 || len(entries) != 2 || entries[jobs[1].ID] < 2 {
		t.Fatalf("subagent entries by job = %v, jobs = %+v", entries, jobs)
	}
	page, err := a.coord.SessionHistory(session.HistoryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, exchange := range page.Exchanges {
		for _, d := range exchange.Delegations {
			got = append(got, fmt.Sprintf("%s %s %s", d.ID, d.Target, d.State))
		}
	}
	want := []string{jobs[0].ID + " fake/m completed", jobs[1].ID + " fake/n completed"}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("delegations = %q, want %q", got, want)
	}
}

func TestWorkLabelOmitsOrchestratorTarget(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, func(*app, string) (string, error) { return "reply", nil }, nil)
	var labels []string
	a.setUI(tui.UI{Work: func(w tui.Work) { labels = append(labels, w.Agent) }})
	if err := a.chat(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if got := slices.Compact(labels); !slices.Equal(got, []string{"Orchestrator", ""}) {
		t.Fatalf("work labels = %q", got)
	}
}

func TestTurnShowsOnlySubagentStatusLines(t *testing.T) {
	r := parallelApp(t, false, session.AccessRead, []string{"ok", "bad"}, func(_ context.Context, _ harness.Options, task string) (string, error) {
		if taskName(task) == "bad" {
			return "", errors.New("worker broke")
		}
		return "full report", nil
	})
	var views []tui.JobView
	ui := r.ui
	ui.Jobs = func(jobs []tui.JobView) {
		r.mu.Lock()
		defer r.mu.Unlock()
		views = jobs
	}
	r.setUI(ui)
	r.run(t, "go")

	ok, bad := r.job(t, "ok"), r.job(t, "bad")
	if ok.Result != "full report" || !strings.Contains(bad.Error, "worker broke") {
		t.Fatalf("jobs = %+v", r.conversation.history.Jobs)
	}
	lines := map[string]string{}
	for _, e := range r.conversation.history.Entries {
		if strings.Contains(e.Text, "full report") {
			t.Fatalf("result leaked into history entry %+v", e)
		}
		if e.Role == session.RoleSubagent {
			if e.Text != "" {
				t.Fatalf("subagent entry has a body: %+v", e)
			}
			lines[e.JobID] = e.Title
		}
	}
	if lines[ok.ID] != jobLabel(ok) || lines[bad.ID] != jobLabel(bad) || count(r.conversation.history.Entries, bad.Error) != 1 {
		t.Fatalf("entries = %+v", r.conversation.history.Entries)
	}
	if strings.Contains(r.log(), "full report") || !strings.Contains(r.log(), jobLabel(ok)) || !strings.Contains(r.log(), bad.Error) {
		t.Fatalf("live output:\n%s", r.log())
	}
	if looked, err := r.coord.Lookup(ok.ID); err != nil || looked.Result != "full report" {
		t.Fatal(looked.Result, err)
	}
	if !slices.ContainsFunc(views, func(v tui.JobView) bool { return v.ID == ok.ID && v.Result == "full report" }) {
		t.Fatalf("published jobs = %+v", views)
	}
	r.jobsCommand()
	if !strings.Contains(r.log(), "full report") {
		t.Fatalf("/jobs omitted the result:\n%s", r.log())
	}
}

func TestEscAsTheTurnEndsReportsAndHoldsAlike(t *testing.T) {
	h := newHandApp(t)
	var cancel func()
	ended := false
	ui := h.ui
	work := ui.Work
	ui.Work = func(w tui.Work) {
		if w.Cancel != nil {
			cancel = w.Cancel
		}
		work(w)
	}
	ui.Skills = func([]tui.Skill) {
		if ended {
			cancel()
		}
	}
	h.setUI(ui)
	h.turns["first"] = func(context.Context) (string, error) {
		ended = true
		return "reply", nil
	}
	s := script(t, h.app, "first", "/exit")
	s.converse(h.app)
	if got := chatHolds(s); h.said(turnCancelled) < 0 || !slices.Equal(got, []bool{false, true}) {
		t.Fatalf("holds = %v messages = %q", got, h.messages)
	}
}

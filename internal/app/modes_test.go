package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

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
	a := newApp(store, nil, captureUI(&output))
	a.modes.load()
	if got := a.modes.current; got != harness.ModeAsk {
		t.Fatalf("modes.load() = %q, want ask", got)
	}
	if !strings.Contains(output.String(), "Warning: could not read saved mode") {
		t.Fatalf("expected warning, got %q", output.String())
	}
}

func TestModeReopensThreadAndPersists(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.modes.current = harness.ModeAsk
	var opened []string
	reject := harness.Mode("")
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		opened = append(opened, string(a.modes.current)+" "+resume)
		if a.modes.current == reject {
			return nil, errors.New("mode unavailable")
		}
		id := resume
		if id == "" {
			id = fmt.Sprintf("thread-%d", len(opened))
		}
		return &harnesstest.Agent{NativeID: id, ModelName: "m", OnTurn: func(context.Context, string) (string, error) { return "reply", nil }}, nil
	}
	var status tui.Status
	a.setUI(tui.UI{Status: func(s tui.Status) { status = s }})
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
	if err := run("/permission yolo"); err != nil || status.Mode != "yolo" {
		t.Fatal(err, status)
	}
	if mode, err := store.Mode(); err != nil || mode != "yolo" {
		t.Fatal(mode, err)
	}
	if err := a.chat(t.Context(), "hello"); err != nil {
		t.Fatal(err)
	}
	if err := run("/permission ask"); err != nil || status.Mode != "ask" {
		t.Fatal(err, status)
	}
	if mode, err := store.Mode(); err != nil || mode != "ask" {
		t.Fatal(mode, err)
	}
	reject = harness.ModeAuto
	if err := run("/permission auto"); err == nil || !strings.Contains(err.Error(), "mode is still ask") || a.modes.current != harness.ModeAsk {
		t.Fatal(err, a.modes.current)
	}
	if mode, err := store.Mode(); err != nil || mode != "ask" {
		t.Fatal(mode, err)
	}
	if err := a.chat(t.Context(), "again"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ask ", "yolo ", "ask thread-2", "auto thread-2", "ask thread-2"}; !slices.Equal(opened, want) || count(a.conversation.history.Entries, "reply") != 2 {
		t.Fatalf("opened = %q, entries = %+v", opened, a.conversation.history.Entries)
	}
	if err := run("/permission fast"); err == nil || !strings.Contains(err.Error(), "usage: /permission") {
		t.Fatal(err)
	}
}

func TestModeAfterCancelledFirstTurnStartsNewThread(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	a.modes.current = harness.ModeAsk
	var resumed []string
	var work tui.Work
	a.setUI(tui.UI{Work: func(w tui.Work) { work = w }})
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		resumed = append(resumed, resume)
		if resume != "" {
			return nil, harness.ErrSessionNotFound
		}
		return &harnesstest.Agent{NativeID: "native", ModelName: model, OnTurn: func(context.Context, string) (string, error) {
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
	if _, err := a.command(context.Background(), "/permission yolo"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resumed, []string{"", "native", ""}) || a.modes.current != harness.ModeYolo {
		t.Fatalf("resumed = %q, mode = %s", resumed, a.modes.current)
	}
}

func TestCycleModeIdleAndPersists(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.modes.current = harness.ModeAsk
	var opened []harness.Mode
	var reject harness.Mode
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		opened = append(opened, a.modes.current)
		if a.modes.current == reject {
			return nil, harness.ErrModeRejected
		}
		return &harnesstest.Agent{NativeID: "t1", ModelName: model}, nil
	}
	var output strings.Builder
	var status tui.Status
	a.setUI(tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(s tui.Status) { status = s },
	})
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	for _, want := range []harness.Mode{harness.ModeAuto, harness.ModeYolo, harness.ModeAsk} {
		a.modes.cycle(t.Context())
		if a.modes.current != want || status.Mode != string(want) || status.PendingMode != "" {
			t.Fatalf("after cycle want %s, got mode=%s status=%+v", want, a.modes.current, status)
		}
		if saved, err := store.Mode(); err != nil || saved != string(want) {
			t.Fatalf("persisted mode = %q, err=%v, want %q", saved, err, want)
		}
	}
	reject = harness.ModeAuto
	a.modes.cycle(t.Context())
	if a.modes.current != harness.ModeAsk || status.Mode != "ask" || status.PendingMode != "" {
		t.Fatalf("rejection altered mode: mode=%s status=%+v", a.modes.current, status)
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
	a.modes.current = harness.ModeAsk
	if err := store.SaveMode("ask"); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	var status tui.Status
	a.setUI(tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(s tui.Status) { status = s },
	})
	var setErr error
	a.conversation.agent = &harnesstest.Agent{
		NativeID: "p1", ModelName: "m",
		OnSetMode: func(context.Context, harness.Mode) error { return setErr },
	}
	a.conversation.agentMode = harness.ModeAsk
	a.modes.turn = t.Context()

	a.modes.cycle(t.Context())
	if a.modes.current != harness.ModeAuto || status.Mode != "auto" || status.PendingMode != "" {
		t.Fatalf("live switch failed: mode=%s status=%+v", a.modes.current, status)
	}
	if saved, err := store.Mode(); err != nil || saved != "auto" {
		t.Fatalf("persisted mode = %q, err=%v", saved, err)
	}
	if !strings.Contains(output.String(), "(applied live)") {
		t.Fatalf("missing applied live message: %q", output.String())
	}

	setErr = harness.ErrModeRejected
	a.modes.cycle(t.Context())
	if a.modes.current != harness.ModeAuto || status.Mode != "auto" || status.PendingMode != "" {
		t.Fatalf("rejected mid-turn switch altered mode: mode=%s status=%+v", a.modes.current, status)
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
		a.modes.cycle(t.Context())
		return "done", nil
	}, nil)
	a.modes.current = harness.ModeAsk
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		openedPrincipal = append(openedPrincipal, a.modes.current)
		return &harnesstest.Agent{NativeID: "p1", ModelName: model, OnTurn: func(context.Context, string) (string, error) {
			a.modes.cycle(t.Context())
			return "ok", nil
		}}, nil
	}
	var output strings.Builder
	var statuses []tui.Status
	a.setUI(tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(s tui.Status) { statuses = append(statuses, s) },
	})
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}

	a.modes.turn = t.Context()
	a.modes.cycle(t.Context())
	if a.modes.current != harness.ModeAsk || a.modes.pending != harness.ModeAuto {
		t.Fatalf("want effective=ask pending=auto, got %s/%s", a.modes.current, a.modes.pending)
	}
	a.modes.cycle(t.Context())
	if a.modes.pending != harness.ModeYolo {
		t.Fatalf("want pending=yolo, got %s", a.modes.pending)
	}
	a.modes.cycle(t.Context())
	if a.modes.pending != "" {
		t.Fatalf("cycling back to effective mode should clear pending, got %s", a.modes.pending)
	}
	a.modes.turn = nil

	if err := a.chat(t.Context(), "turn applying pending"); err != nil {
		t.Fatal(err)
	}
	if a.modes.current != harness.ModeAuto || a.modes.pending != "" {
		t.Fatalf("pending mode not applied after turn: mode=%s pending=%s", a.modes.current, a.modes.pending)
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

	a.modes.current = harness.ModeAsk
	a.modes.pending = harness.ModeYolo
	a.modes.turn = nil
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		openedPrincipal = append(openedPrincipal, a.modes.current)
		return &harnesstest.Agent{NativeID: "p2", ModelName: model, OnTurn: func(_ context.Context, input string) (string, error) {
			if strings.HasPrefix(input, "Relay delegation ") {
				return "reported", nil
			}
			_, err := a.coord.Delegate(session.Request{Harness: "fake", Model: "m", Task: "task"})
			return "queued", err
		}}, nil
	}
	a.subagent = func(_ context.Context, options harness.Options, _, _, _ string) (harness.Agent, error) {
		workerModes = append(workerModes, options.Mode)
		return &harnesstest.Agent{NativeID: "w1", ModelName: "m", OnTurn: func(context.Context, string) (string, error) { return "worked", nil }}, nil
	}
	a.conversation.history.Jobs = nil
	a.coord.Restore(&session.History{Jobs: []session.Job{{ID: "j1", Harness: "fake", Model: "m", State: session.StateRunning}}})
	a.modes.turn = t.Context()
	if _, _, err := a.worker(t.Context(), session.Job{ID: "j1", Harness: "fake", Model: "m", State: session.StateRunning}, "task", nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(workerModes, []harness.Mode{harness.ModeYolo}) || a.modes.pending != "" {
		t.Fatalf("pending mode not applied before worker: workerModes=%v pending=%s", workerModes, a.modes.pending)
	}
	if len(openedPrincipal) < 3 {
		t.Fatalf("expected principal reopen for pending modes, got %v", openedPrincipal)
	}
}

func TestCycleModeConcurrentWithTurnAndModel(t *testing.T) {
	uninit := newApp(tempStore(t, false), nil, tui.UI{})
	uninit.modes.cycle(t.Context())

	store := tempStore(t, false)
	started := make(chan struct{})
	release := make(chan struct{})
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.modes.current = harness.ModeAsk
	a.setUI(tui.UI{
		Emit:   func(tui.Entry) {},
		Status: func(tui.Status) {},
		Models: func([]string) {},
		Skills: func([]tui.Skill) {},
		Work:   func(tui.Work) {},
		Jobs:   func([]tui.JobView) {},
	})
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		return &harnesstest.Agent{
			NativeID:  "p-" + name + "-" + model,
			ModelName: model,
			OnTurn: func(context.Context, string) (string, error) {
				select {
				case <-started:
				default:
					close(started)
				}
				<-release
				a.observe()
				return "ok", nil
			},
			OnSetMode: func(context.Context, harness.Mode) error { return nil },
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
			a.modes.cycle(t.Context())
			_ = a.modes.cancelled()
			a.updateStatus()
		}()
	}
	close(release)
	wg.Wait()
	if err := <-chatErr; err != nil {
		t.Fatal(err)
	}

	if current, pending := a.modes.state(); current != harness.ModeYolo || pending != "" {
		t.Fatalf("after five cycles: mode=%s pending=%s", current, pending)
	}

	var modelWG sync.WaitGroup
	var handled bool
	var modelErr error
	modelWG.Add(2)
	go func() {
		defer modelWG.Done()
		handled, modelErr = a.command(t.Context(), "/model fake/n")
	}()
	go func() {
		defer modelWG.Done()
		a.modes.cycle(t.Context())
	}()
	modelWG.Wait()
	if !handled || modelErr != nil {
		t.Fatalf("/model = %v, %v", handled, modelErr)
	}
	if current, pending := a.modes.state(); current != harness.ModeAsk || pending != "" {
		t.Fatalf("after model switch: mode=%s pending=%s", current, pending)
	}
	agent, launched := a.conversation.launched()
	if h := a.conversation.snapshot(); h.Model != "n" || agent.ID() != "p-fake-n" || launched != harness.ModeAsk {
		t.Fatalf("after model switch: model=%s agent=%s launched=%s", h.Model, agent.ID(), launched)
	}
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
	a.modes.current = harness.ModeAsk
	a.setUI(tui.UI{
		Emit:   captureUI(&output).Emit,
		Status: func(s tui.Status) { status = s },
	})
	a.principal = func(_ context.Context, _, model, resume string) (harness.Agent, error) {
		mode := a.modes.current
		openedModes = append(openedModes, mode)
		if mode == harness.ModeAuto {
			return nil, harness.ErrModeRejected
		}
		return &harnesstest.Agent{
			NativeID:  "p1",
			ModelName: model,
			OnTurn: func(_ context.Context, input string) (string, error) {
				if strings.HasPrefix(input, "Relay delegation ") {
					return "resumed ok", nil
				}
				_, err := a.coord.Delegate(session.Request{Harness: "alt", Model: "x", Task: "work"})
				return "queued", err
			},
		}, nil
	}
	a.subagent = func(_ context.Context, _ harness.Options, _, model, _ string) (harness.Agent, error) {
		return &harnesstest.Agent{
			NativeID:  "w1",
			ModelName: model,
			OnTurn: func(context.Context, string) (string, error) {
				a.modes.cycle(t.Context())
				return "sub done", nil
			},
			OnSetMode: func(context.Context, harness.Mode) error { return nil },
		}, nil
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.chat(t.Context(), "run delegated task"); err != nil {
		t.Fatal(err)
	}
	if a.modes.current != harness.ModeAsk || status.Mode != "ask" {
		t.Fatalf("expected rollback to ask, got mode=%s status=%+v", a.modes.current, status)
	}
	if saved, err := store.Mode(); err != nil || saved != "ask" {
		t.Fatalf("expected mode.json rolled back to ask, got %q err=%v", saved, err)
	}
	if !strings.Contains(output.String(), "mode is still ask:") {
		t.Fatalf("missing rollback error message: %q", output.String())
	}
	if count(a.conversation.history.Entries, "resumed ok") != 1 {
		t.Fatalf("orchestrator did not resume cleanly after rollback: %+v", a.conversation.history.Entries)
	}
	if !slices.Equal(openedModes, []harness.Mode{harness.ModeAsk, harness.ModeAuto, harness.ModeAsk}) {
		t.Fatalf("openedModes = %v, want [ask auto ask]", openedModes)
	}
}

func TestParallelModeCycleReconcilesStartingWorker(t *testing.T) {
	running, release, opening, open := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	modes := map[string][]harness.Mode{}
	a := parallelApp(t, false, session.AccessRead, []string{"a", "b"}, nil)
	a.modes.current = harness.ModeAsk
	first := true
	a.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
		mu.Lock()
		name, slow := "fast", !first
		first = false
		mu.Unlock()
		if slow {
			name = "slow"
			close(opening)
			<-open
		}
		return &harnesstest.Agent{
			NativeID: name, ModelName: model,
			OnTurn: func(context.Context, string) (string, error) {
				if !slow {
					close(running)
				}
				<-release
				return "done", nil
			},
			OnSetMode: func(_ context.Context, mode harness.Mode) error {
				mu.Lock()
				modes[name] = append(modes[name], mode)
				mu.Unlock()
				return nil
			},
		}, nil
	}
	settled := make(chan struct{})
	var once sync.Once
	capture := a.ui.Status
	a.ui.Status = func(s tui.Status) {
		capture(s)
		if s.Mode == "auto" {
			once.Do(func() { close(settled) })
		}
	}
	done := make(chan error, 1)
	go func() { done <- a.chat(t.Context(), "review") }()
	<-running
	<-opening
	a.modes.cycle(t.Context())
	a.mu.Lock()
	status := a.status
	a.mu.Unlock()
	if status.Mode != "ask" || status.PendingMode != "auto" {
		t.Fatalf("pending mode hidden while a worker starts: %+v", status)
	}
	close(open)
	select {
	case <-settled:
	case <-time.After(10 * time.Second):
	}
	a.mu.Lock()
	status = a.status
	a.mu.Unlock()
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if status.Mode != "auto" || status.PendingMode != "" {
		t.Fatalf("mode not settled: %+v", status)
	}
	for _, name := range []string{"fast", "slow"} {
		if !slices.Equal(modes[name], []harness.Mode{harness.ModeAuto}) {
			t.Fatalf("modes = %v", modes)
		}
	}
}

func TestModeCycleDuringRestartMatchesNewAgent(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	a.modes.current = harness.ModeAsk
	a.conversation.agentMode = harness.ModeAsk
	a.conversation.agent = &harnesstest.Agent{NativeID: "dead", ModelName: "m", Closed: true, OnSetMode: func(context.Context, harness.Mode) error { return nil }}
	cycled := make(chan struct{})
	var once sync.Once
	var launched, shown, pending harness.Mode
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		once.Do(func() {
			if a.modes.transitionMu.TryLock() {
				a.modes.transitionMu.Unlock()
				t.Error("restart opens the agent without holding the transition lock")
			}
			go func() {
				a.modes.cycle(t.Context())
				close(cycled)
			}()
		})
		return &harnesstest.Agent{NativeID: "live", ModelName: "m", OnTurn: func(context.Context, string) (string, error) {
			<-cycled
			_, launched = a.conversation.launched()
			shown, pending = a.modes.state()
			return "ok", nil
		}}, nil
	}
	if err := a.chat(t.Context(), "hello"); err != nil {
		t.Fatal(err)
	}
	if launched != harness.ModeAsk || shown != harness.ModeAsk || pending != harness.ModeAuto {
		t.Fatalf("launched=%s shown=%s pending=%s", launched, shown, pending)
	}
	if current, pending := a.modes.state(); current != harness.ModeAuto || pending != "" {
		t.Fatalf("after turn: mode=%s pending=%s", current, pending)
	}
}

type relaunchRun struct {
	*app
	store  *session.Store
	output strings.Builder
	status tui.Status
	reject bool
	opened []harness.Mode
	turns  []harness.Mode
	onOpen func()
}

func relaunchApp(t *testing.T, mode harness.Mode, turn func(a *app, input string) (string, error)) *relaunchRun {
	t.Helper()
	r := &relaunchRun{store: tempStore(t, false)}
	if err := r.store.SaveMode(string(mode)); err != nil {
		t.Fatal(err)
	}
	r.app = fakeApp(t, r.store, session.History{}, nil, nil)
	r.modes.current = mode
	r.setUI(tui.UI{Emit: captureUI(&r.output).Emit, Status: func(s tui.Status) { r.status = s }})
	r.principal = func(_ context.Context, _, model, _ string) (harness.Agent, error) {
		launched := r.modes.current
		r.opened = append(r.opened, launched)
		if r.reject {
			return nil, harness.ErrModeRejected
		}
		if r.onOpen != nil {
			r.onOpen()
		}
		return &harnesstest.Agent{NativeID: "p1", ModelName: model, OnTurn: func(_ context.Context, input string) (string, error) {
			r.turns = append(r.turns, launched)
			return turn(r.app, input)
		}}, nil
	}
	if err := r.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *relaunchRun) expectMode(t *testing.T, want harness.Mode) {
	t.Helper()
	saved, err := r.store.Mode()
	if current, pending := r.modes.state(); current != want || pending != "" || r.status.Mode != string(want) || saved != string(want) || err != nil {
		t.Fatalf("want %s: current=%s pending=%s header=%s saved=%s err=%v\n%s", want, current, pending, r.status.Mode, saved, err, r.output.String())
	}
}

func delegateOnce(worker *harnesstest.Agent) func(*app, string) (string, error) {
	delegated := false
	return func(a *app, _ string) (string, error) {
		if delegated {
			return "ok", nil
		}
		delegated = true
		a.subagent = func(context.Context, harness.Options, string, string, string) (harness.Agent, error) {
			return worker, nil
		}
		_, err := a.coord.Delegate(session.Request{Harness: "alt", Model: "x", Task: "work"})
		return "queued", err
	}
}

func TestFailedRelaunchAfterWorkerModeChangeKeepsStricterMode(t *testing.T) {
	for name, setModeErr := range map[string]error{"applied live": nil, "pending": harness.ErrLiveModeUnsupported} {
		t.Run(name, func(t *testing.T) {
			var r *relaunchRun
			worker := &harnesstest.Agent{
				NativeID: "w1", ModelName: "x",
				OnSetMode: func(context.Context, harness.Mode) error { return setModeErr },
				OnTurn: func(context.Context, string) (string, error) {
					r.modes.cycle(t.Context())
					r.reject = true
					return "sub done", nil
				},
			}
			r = relaunchApp(t, harness.ModeYolo, delegateOnce(worker))
			if err := r.chat(t.Context(), "delegate"); err != nil {
				t.Fatal(err)
			}
			r.expectMode(t, harness.ModeAsk)
			if !strings.Contains(r.output.String(), "mode is now ask:") {
				t.Fatalf("missing error:\n%s", r.output.String())
			}
			if err := r.chat(t.Context(), "still rejected"); err != nil {
				t.Fatal(err)
			}
			r.expectMode(t, harness.ModeAsk)
			r.reject = false
			if err := r.chat(t.Context(), "accepted"); err != nil {
				t.Fatal(err)
			}
			r.expectMode(t, harness.ModeAsk)
			if !slices.Equal(r.turns, []harness.Mode{harness.ModeYolo, harness.ModeAsk}) {
				t.Fatalf("turns ran in %v, opened %v", r.turns, r.opened)
			}
			if slices.Contains(r.opened[1:], harness.ModeYolo) {
				t.Fatalf("reopened in the old mode: %v", r.opened)
			}
		})
	}
}

func TestFailedSwitchToStricterModeKeepsIt(t *testing.T) {
	for name, test := range map[string]struct {
		from, to harness.Mode
		change   func(t *testing.T, r *relaunchRun)
	}{
		"command": {harness.ModeAuto, harness.ModeAsk, func(t *testing.T, r *relaunchRun) {
			if _, err := r.command(t.Context(), "/permission ask"); err == nil || !strings.Contains(err.Error(), "mode is now ask:") {
				t.Fatal(err)
			}
		}},
		"idle cycle": {harness.ModeYolo, harness.ModeAsk, func(t *testing.T, r *relaunchRun) {
			r.modes.cycle(t.Context())
		}},
		"pending": {harness.ModeYolo, harness.ModeAuto, func(t *testing.T, r *relaunchRun) {
			r.modes.pending = harness.ModeAuto
			if err := r.chat(t.Context(), "hello"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := relaunchApp(t, test.from, func(*app, string) (string, error) { return "ok", nil })
			r.reject = true
			test.change(t, r)
			r.expectMode(t, test.to)
			if (name != "command" && !strings.Contains(r.output.String(), "mode is now "+string(test.to))) || len(r.turns) != 0 {
				t.Fatalf("turns ran in %v:\n%s", r.turns, r.output.String())
			}
			r.reject = false
			if err := r.chat(t.Context(), "again"); err != nil {
				t.Fatal(err)
			}
			r.expectMode(t, test.to)
			if !slices.Equal(r.turns, []harness.Mode{test.to}) || slices.Contains(r.opened[1:], test.from) {
				t.Fatalf("turns ran in %v, opened %v", r.turns, r.opened)
			}
		})
	}
}

func TestSessionSaveErrorAfterRelaunchKeepsAppliedMode(t *testing.T) {
	t.Run("command", func(t *testing.T) {
		r := relaunchApp(t, harness.ModeYolo, nil)
		r.conversation.history.ID = "invalid/id"
		if _, err := r.command(t.Context(), "/permission ask"); err == nil || !strings.Contains(err.Error(), "invalid session ID") {
			t.Fatal(err)
		}
		r.expectMode(t, harness.ModeAsk)
	})
	t.Run("worker", func(t *testing.T) {
		var r *relaunchRun
		worker := &harnesstest.Agent{
			NativeID: "w1", ModelName: "x",
			OnSetMode: func(context.Context, harness.Mode) error { return nil },
			OnTurn: func(context.Context, string) (string, error) {
				r.modes.cycle(t.Context())
				r.onOpen = func() { r.conversation.history.ID = "invalid/id" }
				return "sub done", nil
			},
		}
		r = relaunchApp(t, harness.ModeYolo, delegateOnce(worker))
		_ = r.chat(t.Context(), "delegate")
		r.expectMode(t, harness.ModeAsk)
		if !strings.Contains(r.output.String(), "invalid session ID") {
			t.Fatalf("save error not reported:\n%s", r.output.String())
		}
		if !slices.Equal(r.turns, []harness.Mode{harness.ModeYolo, harness.ModeAsk}) {
			t.Fatalf("turns ran in %v, opened %v", r.turns, r.opened)
		}
	})
}

func TestFailedPendingRelaunchIsTriedAndReportedOncePerTurn(t *testing.T) {
	r := relaunchApp(t, harness.ModeYolo, func(*app, string) (string, error) { return "ok", nil })
	r.reject = true
	r.modes.pending = harness.ModeAuto
	if err := r.chat(t.Context(), "hello"); err != nil {
		t.Fatal(err)
	}
	r.expectMode(t, harness.ModeAuto)
	if !slices.Equal(r.opened, []harness.Mode{harness.ModeYolo, harness.ModeAuto}) || strings.Count(r.output.String(), "mode rejected") != 1 || len(r.turns) != 0 {
		t.Fatalf("opened %v, turns %v:\n%s", r.opened, r.turns, r.output.String())
	}
}

func TestWorkerCountsPublishInMembershipOrder(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	var counts []int
	var trigger int
	var compete func()
	var newer <-chan struct{}
	a.activity.ui = tui.UI{Work: func(w tui.Work) {
		if w.Workers == trigger && compete != nil {
			run := compete
			compete = nil
			newer = overtake(&a.modes.transitionMu, run)
		}
		counts = append(counts, w.Workers)
	}}
	trigger, compete = 1, func() { a.modes.startWorker(t.Context(), "b", "B") }
	a.modes.startWorker(t.Context(), "a", "A")
	<-newer
	trigger, compete = 1, func() { a.modes.finishWorker("b") }
	a.modes.finishWorker("a")
	<-newer
	if !slices.Equal(counts, []int{1, 2, 1, 0}) {
		t.Fatalf("published counts = %v", counts)
	}
}

func TestCycleOverlappingShutdownLeavesNoAgentOpen(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	a.modes.current = harness.ModeAsk
	var output strings.Builder
	a.setUI(captureUI(&output))
	opening, release, cycled := make(chan struct{}), make(chan struct{}), make(chan struct{})
	agent := &harnesstest.Agent{NativeID: "late", ModelName: "m"}
	opens := 0
	a.principal = func(ctx context.Context, _, _, _ string) (harness.Agent, error) {
		opens++
		if opens == 1 {
			close(opening)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return agent, nil
	}
	go func() {
		a.modes.cycle(t.Context())
		close(cycled)
	}()
	<-opening
	a.modes.close()
	close(release)
	<-cycled
	if installed, _ := a.conversation.launched(); installed != nil || !agent.Closed {
		t.Fatalf("after shutdown: installed=%v closed=%v", installed != nil, agent.Closed)
	}
	if strings.Contains(output.String(), "mode is") {
		t.Fatalf("shutdown reported as a mode failure:\n%s", output.String())
	}
	if saved, err := a.store.Mode(); saved != "ask" || err != nil {
		t.Fatalf("saved mode = %q, %v", saved, err)
	}
	a.modes.cycle(t.Context())
	if installed, _ := a.conversation.launched(); installed != nil || opens != 1 {
		t.Fatalf("cycle after shutdown: installed=%v opens=%d", installed != nil, opens)
	}
}

func TestStartingWorkerRelaunchesInWantedModeBeforeItsPrompt(t *testing.T) {
	failed := errors.New("relaunch failed")
	for _, tt := range []struct {
		name     string
		onOpen   func(a *app, launch int, cancel context.CancelFunc) error
		launched []harness.Mode
		prompted []harness.Mode
		err      error
		current  harness.Mode
		pending  harness.Mode
	}{
		{
			name:     "live change refused",
			launched: []harness.Mode{harness.ModeYolo, harness.ModeAsk},
			prompted: []harness.Mode{harness.ModeAsk},
			current:  harness.ModeAsk,
		},
		{
			name: "mode changes during the relaunch",
			onOpen: func(a *app, launch int, _ context.CancelFunc) error {
				if launch == 2 {
					a.modes.cycle(t.Context())
				}
				return nil
			},
			launched: []harness.Mode{harness.ModeYolo, harness.ModeAsk, harness.ModeAuto},
			prompted: []harness.Mode{harness.ModeAuto},
			current:  harness.ModeAuto,
		},
		{
			name: "relaunch fails",
			onOpen: func(_ *app, launch int, _ context.CancelFunc) error {
				if launch == 2 {
					return failed
				}
				return nil
			},
			launched: []harness.Mode{harness.ModeYolo, harness.ModeAsk},
			err:      failed,
			current:  harness.ModeYolo,
			pending:  harness.ModeAsk,
		},
		{
			name: "cancelled during the relaunch",
			onOpen: func(_ *app, launch int, cancel context.CancelFunc) error {
				if launch == 2 {
					cancel()
				}
				return nil
			},
			launched: []harness.Mode{harness.ModeYolo, harness.ModeAsk},
			err:      context.Canceled,
			current:  harness.ModeYolo,
			pending:  harness.ModeAsk,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
			a.modes.current = harness.ModeYolo
			turn, cancel := context.WithCancel(t.Context())
			defer cancel()
			a.modes.turn = turn
			var launched, prompted []harness.Mode
			var agents []*harnesstest.Agent
			a.subagent = func(_ context.Context, options harness.Options, _, model, _ string) (harness.Agent, error) {
				launched = append(launched, options.Mode)
				if len(launched) == 1 {
					a.modes.cycle(t.Context())
				}
				if tt.onOpen != nil {
					if err := tt.onOpen(a, len(launched), cancel); err != nil {
						return nil, err
					}
				}
				agent := &harnesstest.Agent{ModelName: model}
				agent.OnTurn = func(context.Context, string) (string, error) {
					if agent.Closed {
						t.Error("prompt sent to a closed agent")
					}
					prompted = append(prompted, options.Mode)
					return "done", nil
				}
				agents = append(agents, agent)
				return agent, nil
			}
			_, _, err := a.worker(t.Context(), session.Job{ID: "j1", Harness: "fake", Model: "m", Access: session.AccessRead}, "task", nil)
			if !errors.Is(err, tt.err) {
				t.Fatalf("err = %v, want %v", err, tt.err)
			}
			if !slices.Equal(launched, tt.launched) || !slices.Equal(prompted, tt.prompted) {
				t.Fatalf("launched = %v prompted = %v", launched, prompted)
			}
			if current, pending := a.modes.state(); current != tt.current || pending != tt.pending {
				t.Fatalf("mode = %s pending = %s", current, pending)
			}
			if slices.ContainsFunc(agents, func(agent *harnesstest.Agent) bool { return !agent.Closed }) {
				t.Fatal("worker agent left open")
			}
		})
	}
}

func TestFailedRelaunchReleasesTheStoppedAgentsContext(t *testing.T) {
	a := fakeApp(t, tempStore(t, false), session.History{}, nil, nil)
	a.modes.current = harness.ModeAuto
	agent := &harnesstest.Agent{NativeID: "p1", ModelName: "m"}
	var opened context.Context
	a.principal = func(ctx context.Context, _, _, _ string) (harness.Agent, error) {
		opened = ctx
		return agent, nil
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	running := opened
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return nil, harness.ErrModeRejected
	}
	if err := a.modes.set(t.Context(), harness.ModeAsk); !errors.Is(err, harness.ErrModeRejected) {
		t.Fatal(err)
	}
	if !agent.Closed || running.Err() == nil {
		t.Fatalf("closed = %v, context err = %v", agent.Closed, running.Err())
	}
	if kept, launched := a.conversation.launched(); kept != harness.Agent(agent) || launched != harness.ModeAuto {
		t.Fatalf("recorded agent kept = %v, mode = %s", kept == harness.Agent(agent), launched)
	}
}

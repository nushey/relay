package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
)

type modes struct {
	store        *session.Store
	conversation *conversation
	openThread   func(context.Context) error
	reopen       func(context.Context) error
	saveSession  func() error
	status       func()
	system       func(string)
	fail         func(string)
	showWorkers  func(count int, label string)
	transitionMu sync.Mutex
	stateMu      sync.Mutex
	current      harness.Mode
	pending      harness.Mode
	turn         context.Context
	workers      map[string]*workerSlot
}

type workerSlot struct {
	label string
	mode  harness.Mode
	agent harness.Agent
}

func (m *modes) hold() (release func()) {
	m.transitionMu.Lock()
	return m.transitionMu.Unlock
}

func (m *modes) state() (current, pending harness.Mode) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.current, m.pending
}

func (m *modes) setState(current, pending harness.Mode) {
	m.stateMu.Lock()
	m.current, m.pending = current, pending
	m.stateMu.Unlock()
}

func (m *modes) yolo() bool {
	current, pending := m.state()
	return current == harness.ModeYolo && (pending == "" || pending == harness.ModeYolo)
}

func (m *modes) turnCtx() context.Context {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.turn
}

func (m *modes) setTurn(turn context.Context) {
	m.stateMu.Lock()
	m.turn = turn
	m.stateMu.Unlock()
}

func (m *modes) cancelled() bool {
	ctx := m.turnCtx()
	return ctx != nil && ctx.Err() != nil
}

func (m *modes) load() {
	saved, err := m.store.Mode()
	if err != nil {
		m.fail("Warning: could not read saved mode; using ask: " + err.Error())
	}
	mode := harness.Mode(saved)
	if !mode.Valid() {
		mode = harness.ModeAsk
	}
	m.setState(mode, "")
}

func (m *modes) set(ctx context.Context, mode harness.Mode) error {
	defer m.hold()()
	current, _ := m.state()
	return m.switchLocked(ctx, mode, current)
}

func (m *modes) switchLocked(ctx context.Context, mode, fallback harness.Mode) error {
	if !mode.Valid() {
		return errors.New("usage: /mode [ask|auto|yolo]")
	}
	m.setState(mode, "")
	if m.conversation.stop() {
		if err := m.openThread(ctx); err != nil {
			m.setState(fallback, "")
			m.status()
			return fmt.Errorf("mode is still %s: %w", fallback, err)
		}
	}
	m.status()
	m.system("Mode · " + string(mode) + " · " + map[harness.Mode]string{
		harness.ModeAsk:  "commands and file edits need your approval",
		harness.ModeAuto: "each CLI decides what needs your approval",
		harness.ModeYolo: "commands and file edits run without approval",
	}[mode])
	if err := m.saveSession(); err != nil {
		return err
	}
	return m.store.SaveMode(string(mode))
}

func (m *modes) beginTurn(ctx context.Context) (context.Context, context.CancelFunc) {
	defer m.hold()()
	m.applyPendingLocked(ctx)
	turn, cancel := context.WithCancel(ctx)
	m.setTurn(turn)
	return turn, cancel
}

func (m *modes) endTurn(ctx context.Context) {
	defer m.hold()()
	m.setTurn(nil)
	m.applyPendingLocked(ctx)
}

func (m *modes) applyPendingLocked(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	current, pending := m.state()
	m.setState(current, "")
	if pending == "" || pending == current {
		return
	}
	if err := m.switchLocked(ctx, pending, current); err != nil {
		m.fail(err.Error())
	}
}

func (m *modes) prepareAgent(ctx context.Context) error {
	defer m.hold()()
	m.syncAgentLocked(ctx)
	if agent, _ := m.conversation.launched(); agent != nil && !agent.Alive() {
		return m.reopen(ctx)
	}
	return nil
}

func (m *modes) syncAgentLocked(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	current, pending := m.state()
	if pending != "" && pending != current {
		m.applyPendingLocked(ctx)
		return
	}
	agent, launched := m.conversation.launched()
	if agent == nil || launched == "" || launched == current {
		return
	}
	if err := m.switchLocked(ctx, current, launched); err != nil {
		if saveErr := m.store.SaveMode(string(launched)); saveErr != nil {
			m.fail(saveErr.Error())
		}
		m.fail(err.Error())
	}
}

func nextMode(mode harness.Mode) harness.Mode {
	switch mode {
	case harness.ModeAsk:
		return harness.ModeAuto
	case harness.ModeAuto:
		return harness.ModeYolo
	default:
		return harness.ModeAsk
	}
}

func (m *modes) cycle(ctx context.Context) {
	defer m.hold()()
	m.stateMu.Lock()
	current, pending, turn := m.current, m.pending, m.turn
	workers := slices.Collect(maps.Values(m.workers))
	m.stateMu.Unlock()
	switch {
	case turn == nil:
		if err := m.switchLocked(ctx, nextMode(current), current); err != nil {
			m.fail(err.Error())
		}
	case len(workers) == 0:
		m.cycleAgentLocked(turn, nextMode(cmp.Or(pending, current)))
	default:
		m.cycleWorkersLocked(turn, workers, nextMode(cmp.Or(pending, current)))
	}
}

func (m *modes) cycleAgentLocked(ctx context.Context, next harness.Mode) {
	current, _ := m.state()
	if next == current {
		m.clearPendingLocked()
		return
	}
	agent, _ := m.conversation.launched()
	err := setAgentMode(ctx, agent, next)
	if err == nil && !m.conversation.setAgentMode(agent, next) {
		err = harness.ErrLiveModeUnsupported
	}
	switch {
	case err == nil:
		m.applyLiveLocked(next)
	case ctx.Err() != nil && errors.Is(err, ctx.Err()):
	case errors.Is(err, harness.ErrLiveModeUnsupported):
		m.postponeLocked(next)
	default:
		m.setState(current, "")
		m.status()
		m.fail(err.Error())
	}
}

func (m *modes) cycleWorkersLocked(ctx context.Context, workers []*workerSlot, next harness.Mode) {
	applied := 0
	var failures, stuck []string
	for _, slot := range workers {
		if slot.mode == next {
			applied++
			continue
		}
		err := setAgentMode(ctx, slot.agent, next)
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return
		}
		if err == nil {
			slot.mode = next
			applied++
			continue
		}
		if !errors.Is(err, harness.ErrLiveModeUnsupported) {
			failures = append(failures, err.Error())
		}
		if slot.agent != nil {
			stuck = append(stuck, slot.label+" keeps running in "+string(slot.mode))
		}
	}
	current, _ := m.state()
	switch {
	case next == current:
		m.clearPendingLocked()
		failures = append(failures, stuck...)
	case applied == len(workers):
		m.applyLiveLocked(next)
	case len(failures) > 0 && applied == 0:
		m.setState(current, "")
		m.status()
	default:
		m.postponeLocked(next)
	}
	for _, failure := range failures {
		m.fail(failure)
	}
}

func (m *modes) clearPendingLocked() {
	current, _ := m.state()
	m.setState(current, "")
	m.status()
	m.system("Mode · " + string(current) + " (pending change cleared)")
}

func (m *modes) postponeLocked(mode harness.Mode) {
	current, _ := m.state()
	m.setState(current, mode)
	m.status()
	m.system("Mode · " + string(mode) + " (pending for next turn)")
}

func (m *modes) applyLiveLocked(mode harness.Mode) {
	m.setState(mode, "")
	m.status()
	if err := m.store.SaveMode(string(mode)); err != nil {
		m.fail(err.Error())
	}
	m.system("Mode · " + string(mode) + " (applied live)")
}

func setAgentMode(ctx context.Context, agent harness.Agent, mode harness.Mode) error {
	if agent == nil {
		return harness.ErrLiveModeUnsupported
	}
	return agent.SetMode(ctx, mode)
}

func (m *modes) startWorker(ctx context.Context, jobID, label string) harness.Mode {
	release := m.hold()
	m.stateMu.Lock()
	idle := len(m.workers) == 0
	m.stateMu.Unlock()
	if idle {
		m.applyPendingLocked(ctx)
	}
	m.stateMu.Lock()
	mode := cmp.Or(m.pending, m.current)
	if m.workers == nil {
		m.workers = map[string]*workerSlot{}
	}
	m.workers[jobID] = &workerSlot{label: label, mode: mode}
	m.stateMu.Unlock()
	release()
	m.publishWorkers()
	return mode
}

func (m *modes) adoptWorker(ctx context.Context, jobID string, agent harness.Agent) {
	defer m.hold()()
	m.stateMu.Lock()
	slot := m.workers[jobID]
	slot.agent = agent
	want := cmp.Or(m.pending, m.current)
	turn := m.turn
	m.stateMu.Unlock()
	if want != slot.mode {
		if turn != nil {
			ctx = turn
		}
		switch err := setAgentMode(ctx, agent, want); {
		case err == nil:
			slot.mode = want
		case ctx.Err() == nil:
			m.fail("Mode · " + string(want) + " not applied to " + slot.label + ", which runs in " + string(slot.mode) + ": " + err.Error())
		}
	}
	m.settleLocked()
}

func (m *modes) finishWorker(jobID string) {
	release := m.hold()
	m.stateMu.Lock()
	delete(m.workers, jobID)
	m.stateMu.Unlock()
	m.settleLocked()
	release()
	m.publishWorkers()
}

func (m *modes) settleLocked() {
	m.stateMu.Lock()
	next := m.pending
	settled := next != "" && len(m.workers) > 0
	for _, slot := range m.workers {
		settled = settled && slot.agent != nil && slot.mode == next
	}
	m.stateMu.Unlock()
	if settled {
		m.applyLiveLocked(next)
	}
}

func (m *modes) publishWorkers() {
	m.stateMu.Lock()
	count, label := len(m.workers), ""
	for _, slot := range m.workers {
		label = slot.label
	}
	m.stateMu.Unlock()
	m.showWorkers(count, label)
}

func (m *modes) resetWorkers() {
	m.stateMu.Lock()
	m.workers = nil
	m.stateMu.Unlock()
}

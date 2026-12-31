package tui

import (
	"context"
	"os"
	"slices"
	"sync"

	tea "charm.land/bubbletea/v2"
)

func Run(ctx context.Context, cfg Config, run func(context.Context, func(Prompt) string, UI) error) error {
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := make(chan tea.Msg, 128)
	emit := func(msg tea.Msg) {
		select {
		case events <- msg:
		case <-ctx.Done():
		}
	}
	var cycleMu sync.Mutex
	var cycleFn func()
	var toggleMu sync.Mutex
	var toggleFn func() func()
	var commandMu sync.Mutex
	var commandFn func(string, func()) func()
	done := make(chan error, 1)
	go func() {
		ask := func(prompt Prompt) string { return awaitAnswer(ctx, emit, prompt) }
		ui := UI{
			Emit:     func(e Entry) { emit(entryMsg(e)) },
			Status:   func(s Status) { emit(statusMsg(s)) },
			Models:   func(list []string) { emit(modelsMsg(slices.Clone(list))) },
			Skills:   func(list []Skill) { emit(skillsMsg(slices.Clone(list))) },
			Work:     func(w Work) { emit(workMsg(w)) },
			Activity: func(id, label string, done bool) { emit(activityMsg{id: id, label: label, done: done}) },
			Jobs:     func(list []JobView) { emit(jobsMsg(cloneJobs(list))) },
			BindCycle: func(fn func()) {
				cycleMu.Lock()
				cycleFn = fn
				cycleMu.Unlock()
			},
			BindToggleWorkMode: func(fn func() func()) {
				toggleMu.Lock()
				toggleFn = fn
				toggleMu.Unlock()
			},
			BindCommand: func(fn func(string, func()) func()) {
				commandMu.Lock()
				commandFn = fn
				commandMu.Unlock()
			},
			Reset:    func() { emit(clearMsg{}) },
			OpenDiff: func(viewCtx context.Context, v DiffViewer) { awaitDiff(ctx, viewCtx, emit, v) },
		}
		err := run(ctx, ask, ui)
		done <- err
		emit(finishedMsg{})
	}()
	onCycle := func() {
		cycleMu.Lock()
		fn := cycleFn
		cycleMu.Unlock()
		if fn != nil {
			fn()
		}
	}
	onToggle := func() func() {
		toggleMu.Lock()
		fn := toggleFn
		toggleMu.Unlock()
		if fn == nil {
			return nil
		}
		return fn()
	}
	onCommand := func(text string, mark int) func() {
		commandMu.Lock()
		fn := commandFn
		commandMu.Unlock()
		if fn == nil {
			return nil
		}
		return fn(text, func() { emit(dropQueuedMsg(mark)) })
	}
	root, _ := os.Getwd()
	program := tea.NewProgram(&model{ctx: ctx, config: cfg, events: events, onCycleMode: onCycle, onToggleWorkMode: onToggle, onCommand: onCommand, width: 80, height: 24, jobBarRow: -1, markdown: markdownCache{root: root}}, tea.WithContext(ctx))
	_, uiErr := program.Run()
	cancel()
	runErr := <-done
	if parent.Err() != nil {
		return parent.Err()
	}
	if uiErr != nil {
		return uiErr
	}
	if runErr == context.Canceled {
		return nil
	}
	return runErr
}

func awaitAnswer(ctx context.Context, emit func(tea.Msg), prompt Prompt) string {
	var cancelled <-chan struct{}
	if prompt.Ctx != nil {
		if prompt.Ctx.Err() != nil {
			return ""
		}
		cancelled = prompt.Ctx.Done()
	}
	reply := make(chan string, 1)
	emit(questionMsg{prompt, reply})
	select {
	case answer := <-reply:
		return answer
	case <-cancelled:
		select {
		case reply <- "":
			emit(dropQuestionMsg{reply})
			return ""
		default:
			return <-reply
		}
	case <-ctx.Done():
		return ""
	}
}

func awaitDiff(ctx, viewCtx context.Context, emit func(tea.Msg), viewer DiffViewer) {
	if viewCtx.Err() != nil {
		return
	}
	closed := make(chan struct{})
	emit(openDiffMsg{viewer, closed})
	select {
	case <-closed:
	case <-viewCtx.Done():
		emit(closeDiffMsg{closed})
	case <-ctx.Done():
	}
}

func (m *model) Init() tea.Cmd { return m.next() }

func (m *model) next() tea.Cmd {
	return func() tea.Msg {
		select {
		case msg := <-m.events:
			return msg
		case <-m.ctx.Done():
			return nil
		}
	}
}

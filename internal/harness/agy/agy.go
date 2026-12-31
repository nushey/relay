package agy

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/process"
)

type Provider struct{}

func (Provider) Name() string { return "agy" }

func (Provider) Open(ctx context.Context, options harness.Options, model, resume string) (harness.Agent, error) {
	return open(ctx, exec.CommandContext, options, model, resume)
}

func (Provider) Discover(ctx context.Context) (harness.Models, error) {
	return discover(ctx, exec.CommandContext, commandsTimeout)
}

func (Provider) Usage(ctx context.Context) harness.ProviderUsage {
	return usage(ctx, exec.CommandContext)
}

type agent struct {
	*process.Process[acpFrame]
	options harness.Options
	command func(context.Context, string, ...string) *exec.Cmd
	grace   time.Duration

	stateMu        sync.RWMutex
	id             string
	availableModes []string
	skills         []harness.Skill
	thoughtConfig  string
	efforts        []string
	effort         string

	commandsReady chan struct{}
	commandsOnce  sync.Once

	model       atomic.Value
	usage       atomic.Value
	nextID      atomic.Int64
	models      []harness.ModelSpec
	modelConfig string
	progress    harness.Tracker

	pendingMu sync.Mutex
	pending   map[string]acpPending

	answerMu sync.Mutex
	answer   *strings.Builder
	shown    int
	prompt   *sync.WaitGroup
	prompted bool

	handlers  sync.WaitGroup
	done      chan struct{}
	readerErr error
}

func open(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, options harness.Options, model, resume string) (*agent, error) {
	args := []string{"acp"}
	if options.Mode == harness.ModeYolo && !options.ReadOnly {
		args = append(args, "--dangerously-skip-permissions")
	}
	if options.ReadOnly {
		args = append(args, "--sandbox")
	}
	p, err := process.Start[acpFrame](ctx, process.Spec{
		Command: command, Name: "Antigravity", Executable: "agy", Args: args, WorkDir: options.WorkDir, Redact: options.Redact,
	})
	if err != nil {
		return nil, err
	}
	a := &agent{
		Process:       p,
		options:       options,
		command:       command,
		grace:         process.DefaultGrace,
		commandsReady: make(chan struct{}),
		pending:       make(map[string]acpPending),
		done:          make(chan struct{}),
		progress:      harness.NewTracker(options),
	}
	a.model.Store("")
	go a.dispatch()
	setupCtx, done := context.WithTimeout(ctx, time.Minute)
	defer done()
	stop := context.AfterFunc(setupCtx, a.Cancel)
	defer stop()
	if err := a.setup(setupCtx, model, resume); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (a *agent) Close() {
	a.Process.Close()
	<-a.done
	a.handlers.Wait()
}

func (a *agent) ID() string {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.id
}

func (a *agent) Skills() []harness.Skill {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return slices.Clone(a.skills)
}

func (a *agent) Context() harness.ContextUsage {
	usage, _ := a.usage.Load().(harness.ContextUsage)
	return usage
}

func (a *agent) Model() string { return a.model.Load().(string) }

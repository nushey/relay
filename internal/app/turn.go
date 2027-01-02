package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

var instructions = "For delegation, use only the Relay MCP server's list_models and delegate tools, including when a skill requests native delegation. list_models returns models, supported efforts, the active orchestrator, cached quota, and configured routes. When the user did not name a model and a configured route matches the task, pass role (implementation, code-review, acceptance-review, research) without harness or model; otherwise choose harness and model from list_models. Always honor a user-specified model exactly; it overrides configured routes. If delegate rejects a target as unavailable or quota-exhausted, never silently replace a model the user requested: ask the user. Never launch background work. To run work in parallel, queue up to " + strconv.Itoa(session.BatchLimit) + " delegations in one turn. Set access to \"read\" for tasks that must not modify files (reviews, research, investigation) and \"write\" otherwise: read delegations run in parallel in the shared tree. Several write delegations, alone or mixed with reads, also run in parallel, each in an isolated Git worktree that Relay merges back after the batch; give them independent tasks. A conflicting or unmergeable job keeps its worktree, reported by agent_result as worktree_path and conflict_files. Outside Git or on Git older than 2.38, a write delegation must be queued alone. After queueing, end the turn immediately without editing, polling, or executing further tools. Relay runs the batch and returns every ID and state in this thread; read agent_result for each and report the outcomes or ask the user when a decision or approval is needed.\n\n"

const principalPaused = "Orchestrator paused on quota. Use /recover to choose an action, /retry to resend the pending input on the same thread, or /model CLI/model to continue on a new thread."
const reportPending = "Batch report pending: no orchestrator is active. Use /model CLI/model or /recover to continue."
const pendingKept = "The pending input is kept. Use /recover to choose an action, /retry to resend it on the same thread, or /model CLI/model to continue on a new thread."
const turnCancelled = "Turn cancelled."
const delegatePaused = "Delegation paused on quota. Use /recover to choose an action, choose a target with /retry CLI/model, or retry one job with /retry <job-id> CLI/model."

type turnRequest struct {
	text     string
	resume   bool
	retry    bool
	jobID    string
	target   string
	workMode session.WorkMode
}

type turnRun struct {
	*app
	ctx        context.Context
	turnCtx    context.Context
	persistErr error
	dropped    map[string]string
	admitted   session.WorkMode
}

func (a *app) chat(ctx context.Context, text string) error {
	r, ok := a.admit(text)
	if !ok {
		return nil
	}
	return a.runTurn(ctx, r)
}

func (a *app) retryJobs(ctx context.Context, jobID, target string) error {
	var text string
	if target != "" {
		text = strings.Join(strings.Fields("/retry "+jobID+" "+target), " ")
	}
	return a.runTurn(ctx, turnRequest{text: text, retry: true, jobID: jobID, target: target})
}

func (a *app) runTurn(ctx context.Context, r turnRequest) error {
	if r.text != "" {
		a.conversation.addInput(r.text, !r.resume && !r.retry)
	}
	if err := a.save(); err != nil {
		return err
	}
	turnCtx, cancel := a.modes.beginTurn(ctx)
	defer a.modes.endTurn(ctx)
	defer cancel()
	a.activity.setWork(tui.Work{Agent: "Orchestrator", Cancel: cancel})
	defer func() { a.activity.setWork(tui.Work{}) }()
	a.coord.Hooks = batchHooks{a, ctx}
	run := &turnRun{app: a, ctx: ctx, turnCtx: turnCtx}
	stopped := a.changes.stoppable(cancel)
	var err error
	if turnCtx.Err() == nil {
		err = run.dispatch(r)
	}
	stopped()
	if run.persistErr != nil {
		return run.persistErr
	}
	a.refreshWorkspace(ctx)
	a.updateStatus()
	a.publishSkills()
	cancelled := a.modes.cancelled()
	a.holdQueue = err != nil || cancelled
	if cancelled && ctx.Err() == nil {
		a.systemMessage(turnCancelled)
	} else if errors.Is(err, session.ErrNoOrchestrator) {
		if len(a.coord.Snapshot().Principal.Batch) > 0 {
			a.system(reportPending)
		} else {
			a.system("Use /model CLI/model")
		}
	} else if err != nil {
		a.errorMessage(err.Error())
		if errors.Is(err, session.ErrQuota) {
			a.systemMessage(delegatePaused)
		} else if ctx.Err() != nil {
			return ctx.Err()
		} else if errors.Is(err, session.ErrPrincipal) {
			a.system(principalPaused)
		} else if a.coord.Snapshot().Principal != nil {
			a.system(pendingKept)
		}
	}
	a.warnContext()
	for _, name := range a.limits.takeUsed() {
		a.limits.invalidate(name)
		a.checkQuota(name)
	}
	return a.save()
}

func (a *app) admit(text string) (r turnRequest, ok bool) {
	c := a.coord
	cmd, arg := splitCommand(text)
	r = turnRequest{text: text, resume: cmd == "/model" || cmd == "/retry" && arg == "", retry: cmd == "/retry" && arg != "", target: arg, workMode: a.conversation.workMode()}
	switch {
	case r.resume && c.Principal == nil:
		a.system("Orchestrator is not paused. For a paused delegation use /retry CLI/model.")
		return r, false
	case r.retry:
		if fields := strings.Fields(arg); len(fields) == 2 {
			r.jobID, r.target = fields[0], fields[1]
		}
		if _, _, err := c.Target(r.target); err != nil {
			a.fail(err.Error())
			return r, false
		}
		if len(c.PausedJobs) == 0 {
			a.system("No paused delegation.")
			return r, false
		}
	case c.Principal != nil && !r.resume:
		a.system(principalNotice(c.Principal))
		return r, false
	case len(c.PausedJobs) > 0 && !r.resume:
		a.system(delegatePaused)
		return r, false
	}
	return r, true
}

func (t *turnRun) dispatch(r turnRequest) error {
	var err error
	switch {
	case r.resume:
		t.admitted = r.workMode
		if p := t.coord.Snapshot().Principal; p != nil {
			t.coord.SetPrincipalInput(unframeLegacy(p.Input))
		}
		_, err = t.coord.Resume(t.turnCtx, t.orchestrate, t.show)
		t.refreshHandoff()
	case r.retry:
		t.dropped = t.droppedEffortNotices(r.jobID, r.target)
		_, err = t.coord.RetryJob(t.turnCtx, r.jobID, r.target, t.conversation.snapshot(), t.orchestrate, t.show)
		t.refreshHandoff()
	default:
		t.admitted = r.workMode
		_, err = t.coord.Chat(t.turnCtx, instructions+r.text, t.orchestrate, t.show)
	}
	return err
}

func (a *app) refreshHandoff() {
	a.coord.RefreshHandoff(a.conversation.snapshot())
}

func principalNotice(p *session.Pause) string {
	if p.Undelivered() {
		return reportPending
	}
	return principalPaused
}

func (t *turnRun) orchestrate(_ context.Context, input string) (string, error) {
	if t.persistErr != nil {
		return "", t.persistErr
	}
	if err := t.save(); err != nil {
		return "", err
	}
	if err := t.modes.prepareAgent(t.ctx); err != nil {
		if _, agent := t.conversation.active(); agent != nil || harness.Quota(err) {
			return "", t.quotaPause(err, nil)
		}
		t.errorMessage(err.Error())
	}
	name, agent := t.conversation.active()
	if agent == nil {
		return "", session.ErrNoOrchestrator
	}
	t.limits.use(name)
	t.activity.working("Orchestrator")
	log := t.activity.record()
	mode := cmp.Or(t.admitted, t.conversation.workMode())
	t.admitted = ""
	text, err := t.conversation.turn(t.turnCtx, agent, frameWorkMode(mode, input))
	actions := log.list()
	prefix, turn := t.activity.stopRecording()
	t.observe()
	if text != "" {
		t.replyMessage(text, prefix, turn)
	}
	if errors.Is(err, harness.ErrEffortRejected) {
		t.conversation.setEffort(agent.Effort())
	}
	return text, t.quotaPause(err, actions)
}

func (t *turnRun) quotaPause(err error, actions []session.Activity) error {
	if !harness.Quota(err) {
		return err
	}
	t.recoveryPending = true
	name, _ := t.conversation.active()
	t.limits.use(name)
	t.limits.invalidate(name)
	return &session.AttemptError{Attempt: t.conversation.attempt(actions), Err: fmt.Errorf("%w: %w", session.ErrPrincipal, err)}
}

func (a *app) showQueuedJob(job session.Job) {
	if job.Role != "" {
		a.conversation.refresh(a.coord, job.ID)
		a.updateStatus()
	}
}

func (t *turnRun) show(j session.Job) {
	if t.ctx.Err() != nil {
		return
	}
	if j.State == session.StatePaused {
		t.recoveryPending = true
	}
	if j.State != session.StateQueued {
		t.limits.use(j.Harness)
	}
	if notice, ok := t.dropped[j.ID]; ok && j.Effort == "" {
		delete(t.dropped, j.ID)
		t.systemMessage(notice)
	}
	if j.State == session.StateRunning {
		t.activity.startJob(j.ID)
		if notice, ok := t.coord.TakeEffortNotice(j.ID); ok {
			t.systemMessage(notice)
		}
	}
	t.conversation.record(j)
	t.refreshHandoff()
	t.activity.publish()
	t.updateStatus()
	if j.State != session.StateRunning {
		if err := t.save(); err != nil {
			t.persistErr = err
			return
		}
	}
	if j.State == session.StateIntegrating {
		return
	}
	label := jobLabel(j)
	t.conversation.addEntry(session.Entry{Role: session.RoleSubagent, Title: label, JobID: j.ID})
	t.ui.Entry(tui.RoleSubagent, label, "")
	if j.Error != "" {
		t.errorMessage(j.Error)
	}
}

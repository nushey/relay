package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const instructions = "For delegation, use only the Relay MCP server's list_models and delegate tools, including when a skill requests native delegation. Choose harness and model from list_models, or honor a user-specified target exactly. Never launch background work. To run work in parallel, queue up to 8 delegations in one turn. Set access to \"read\" for tasks that must not modify files (reviews, research, investigation) and \"write\" otherwise: read delegations run in parallel in the shared tree. Several write delegations, alone or mixed with reads, also run in parallel, each in an isolated Git worktree that Relay merges back after the batch; give them independent tasks. A conflicting or unmergeable job keeps its worktree, reported by agent_result as worktree_path and conflict_files. Outside Git or on Git older than 2.38, a write delegation must be queued alone. After queueing, end the turn immediately without editing, polling, or executing further tools. Relay runs the batch and returns every ID and state in this thread; read agent_result for each and report the outcomes or ask the user when a decision or approval is needed.\n\n"
const principalPaused = "Orchestrator paused on quota. Use /retry to resend the pending input on the same thread, or /model CLI/model to continue on a new thread."
const turnCancelled = "Turn cancelled."
const delegatePaused = "Delegation paused on quota. Choose a target with /retry CLI/model, or retry one job with /retry <job-id> CLI/model."

func (a *app) chat(ctx context.Context, text string) error {
	c := a.coord
	cmd, arg, _ := strings.Cut(text, " ")
	arg = strings.TrimSpace(arg)
	resume := cmd == "/model" || (cmd == "/retry" && arg == "")
	retryID := ""
	switch {
	case resume && c.Principal == nil:
		a.system("Orchestrator is not paused. For a paused delegation use /retry CLI/model.")
		return nil
	case cmd == "/retry" && !resume:
		if fields := strings.Fields(arg); len(fields) == 2 {
			retryID, arg = fields[0], fields[1]
		}
		if _, _, err := c.Target(arg); err != nil {
			a.fail(err.Error())
			return nil
		}
		if c.Paused == nil {
			a.system("No paused delegation.")
			return nil
		}
	case c.Principal != nil && !resume:
		a.system(principalPaused)
		return nil
	case c.Paused != nil && !resume:
		a.system(delegatePaused)
		return nil
	}
	if !resume && cmd != "/retry" {
		a.conversation.addGoal(text)
	}
	a.conversation.addEntry(session.Entry{Role: session.RoleUser, Text: text})
	baseHead, headErr := changes.Head(ctx)
	if err := a.save(); err != nil {
		return err
	}
	turnCtx, cancel := a.modes.beginTurn(ctx)
	defer a.modes.endTurn(ctx)
	defer cancel()
	a.activity.setWork(tui.Work{Agent: "Orchestrator · " + a.conversation.target(), Cancel: cancel})
	defer func() { a.activity.setWork(tui.Work{}) }()
	c.Hooks = batchHooks{a, ctx}
	var persistErr error
	show := func(j session.Job) {
		if ctx.Err() != nil {
			return
		}
		a.conversation.record(j)
		a.activity.publish()
		if j.State != session.StateRunning {
			if err := a.save(); err != nil {
				persistErr = err
				return
			}
		}
		if j.State == session.StateIntegrating {
			return
		}
		label := jobLabel(j)
		a.conversation.addEntry(session.Entry{Role: session.RoleSubagent, Title: label, Text: j.Result})
		a.ui.Entry(tui.RoleSubagent, label, j.Result)
		if j.Error != "" {
			a.errorMessage(j.Error)
		}
	}
	turn := func(_ context.Context, input string) (string, error) {
		if persistErr != nil {
			return "", persistErr
		}
		if err := a.save(); err != nil {
			return "", err
		}
		if err := a.modes.prepareAgent(ctx); err != nil {
			return "", err
		}
		_, agent := a.conversation.active()
		if agent == nil {
			return "", nil
		}
		a.activity.working("Orchestrator · " + a.conversation.target())
		text, err := a.conversation.turn(turnCtx, agent, input)
		a.observe()
		if text != "" {
			a.replyMessage(text)
		}
		if harness.Quota(err) {
			err = fmt.Errorf("%w: %w", session.ErrPrincipal, err)
		}
		return text, err
	}
	var err error
	switch {
	case resume:
		_, err = c.Resume(turnCtx, turn, nil, show)
	case cmd == "/retry":
		gitStatus, _ := changes.Status(ctx)
		h := a.conversation.snapshot()
		h.Paused, h.PausedJobs = nil, nil
		_, err = c.RetryJob(turnCtx, retryID, arg, session.Handoff(&h, gitStatus), turn, nil, show)
	default:
		_, err = c.Chat(turnCtx, instructions+text, turn, nil, show)
	}
	if persistErr != nil {
		return persistErr
	}
	a.conversation.setTurnDiff(recordDiff(ctx, baseHead, headErr))
	a.refreshBranch(ctx)
	a.updateStatus()
	a.publishSkills()
	if a.modes.cancelled() && ctx.Err() == nil {
		a.systemMessage(turnCancelled)
	} else if err != nil {
		a.errorMessage(err.Error())
		if errors.Is(err, session.ErrQuota) {
			a.systemMessage(delegatePaused)
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return a.save()
}

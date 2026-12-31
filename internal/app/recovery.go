package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

const (
	recoverSwitch    = "switch"
	recoverRetry     = "retry"
	recoverCancel    = "cancel"
	recoverStay      = "stay"
	recoverRetryAll  = "retry-all"
	recoverSwitchAll = "switch-all"
	recoverSelect    = "select"
	recoverCancelAll = "cancel-all"
)

const (
	recoveryActions = 3
	recoveryPaths   = 3
	recoveryRequest = 200
	recoveryTask    = 60
)

func (a *app) recoverySummary(now time.Time) (string, bool) {
	state := a.coord.Snapshot()
	switch {
	case state.Principal != nil:
		return a.orchestratorSummary(state, now), true
	case len(state.PausedJobs) > 0:
		return a.delegationSummary(state, now), true
	}
	return "", false
}

func (a *app) orchestratorSummary(state session.Snapshot, now time.Time) string {
	h := a.conversation.snapshot()
	pause := state.Principal
	name, target := h.Harness, formatTarget(h.Harness, h.Model, h.Observed)
	if n := len(pause.Attempts); n > 0 && pause.Attempts[n-1].Harness != "" {
		last := pause.Attempts[n-1]
		name, target = last.Harness, formatTarget(last.Harness, last.Model, "")
	}
	request := "Not recorded"
	if n := len(h.Goals); n > 0 {
		request = session.Snippet(h.Goals[n-1], recoveryRequest)
	}
	undelivered := pause.Undelivered()
	lines := []string{
		"Orchestrator paused · Quota exhausted",
		cmp.Or(target, "Unknown target") + " · " + a.resetLine(name, now),
		"",
	}
	if undelivered {
		lines = []string{"Orchestrator paused · Batch report not delivered", ""}
	}
	if len(pause.Batch) > 0 {
		lines = append(lines, recoveryLine("Pending", "Review the completed batch"))
		for _, id := range pause.Batch {
			lines = append(lines, jobLine(id, state.Jobs[id]))
		}
	}
	lines = append(lines, recoveryLine("Request", request))
	if !undelivered {
		lines = append(lines, recoveryActivity(pause.Attempts)...)
	}
	return strings.Join(lines, "\n")
}

func (a *app) delegationSummary(state session.Snapshot, now time.Time) string {
	lines := []string{"Delegation paused · Quota exhausted", ""}
	for _, id := range state.Batch {
		job := state.Jobs[id]
		lines = append(lines, jobLine(id, job))
		var details []string
		i := slices.IndexFunc(state.PausedJobs, func(p session.Pause) bool { return p.Job == id })
		if i >= 0 {
			details = append(details, cmp.Or(formatTarget(job.Harness, job.Model, ""), "Unknown target")+" · "+a.resetLine(job.Harness, now))
		}
		if job.PatchPath != "" {
			details = append(details, "Saved patch: "+job.PatchPath)
		}
		if job.WorktreePath != "" {
			details = append(details, "Preserved worktree: "+job.WorktreePath)
		}
		if i >= 0 {
			if job.Access != session.AccessRead {
				attempts := state.PausedJobs[i].Attempts
				isolated := len(attempts) > 0 && !slices.ContainsFunc(attempts, func(at session.Attempt) bool { return !at.Isolated })
				saved := job.PatchPath != "" || job.WorktreePath != ""
				switch {
				case isolated && !saved:
					details = append(details, "Attempt ran in an isolated worktree · No saved edits recorded")
				case isolated:
				case !saved:
					details = append(details, "Edits may be in the shared tree · State unconfirmed")
				case len(attempts) > 1:
					details = append(details, "An attempt may also have edited the shared tree · State unconfirmed")
				}
			}
			details = append(details, recoveryActivity(state.PausedJobs[i].Attempts)...)
		}
		for _, detail := range details {
			lines = append(lines, "    "+detail)
		}
	}
	return strings.Join(lines, "\n")
}

func (a *app) resetLine(provider string, now time.Time) string {
	if at, ok := a.limits.exhaustedReset(provider, now); ok {
		return "Resets at " + formatReset(at, now)
	}
	return "Reset unknown · See /usage"
}

func recoveryLine(label, text string) string {
	return fmt.Sprintf("%-11s %s", label, text)
}

func jobLine(id string, job session.Job) string {
	state := string(job.State)
	if state != "" {
		state = strings.ToUpper(state[:1]) + state[1:]
	}
	return recoveryLine(cmp.Or(state, "Unknown"), id+"  "+session.Snippet(job.Task, recoveryTask))
}

func recoveryActivity(attempts []session.Attempt) []string {
	type entry struct {
		attempt int
		line    string
	}
	var entries []entry
	for i, attempt := range attempts {
		for _, action := range attempt.Activity {
			label, outcome := "Finished", ""
			if !action.Done {
				label, outcome = "Started", " · Outcome unknown"
			}
			text := action.Action
			if paths := action.Paths; len(paths) > 0 {
				text += " " + strings.Join(paths[:min(len(paths), recoveryPaths)], ", ")
				if more := len(paths) - recoveryPaths; more > 0 {
					text += fmt.Sprintf(" (+%d more)", more)
				}
			}
			entries = append(entries, entry{i, recoveryLine(label, text+outcome)})
		}
	}
	if n := len(attempts); n == 0 || len(attempts[n-1].Activity) == 0 {
		entries = append(entries, entry{max(0, n-1), "No tool activity recorded."})
	}
	first := max(0, len(entries)-recoveryActions)
	var lines []string
	for i := first; i < len(entries); i++ {
		e := entries[i]
		if len(attempts) > 1 && (i == first || e.attempt != entries[i-1].attempt) {
			attempt := attempts[e.attempt]
			target := cmp.Or(formatTarget(attempt.Harness, attempt.Model, ""), "unknown target")
			lines = append(lines, fmt.Sprintf("Attempt %d of %d · %s", e.attempt+1, len(attempts), target))
		}
		lines = append(lines, e.line)
	}
	if first > 0 {
		lines = append([]string{fmt.Sprintf("Earlier actions omitted: %d", first)}, lines...)
	}
	return lines
}

func (a *app) recoveryChoices() []tui.SelectOption {
	state := a.coord.Snapshot()
	switch {
	case state.Principal != nil:
		return []tui.SelectOption{
			{Label: "Continue with another model · new thread", Value: recoverSwitch},
			{Label: "Retry with current model · same thread · " + a.conversation.target(), Value: recoverRetry},
			{Label: "Cancel pending turn · keep changes", Value: recoverCancel},
			{Label: "Stay paused", Value: recoverStay},
		}
	case len(state.PausedJobs) == 1:
		return jobRecoveryChoices(state.Jobs[state.PausedJobs[0].Job])
	case len(state.PausedJobs) > 1:
		var targets []string
		for _, pause := range state.PausedJobs {
			job := state.Jobs[pause.Job]
			if target := formatTarget(job.Harness, job.Model, ""); !slices.Contains(targets, target) {
				targets = append(targets, target)
			}
		}
		return []tui.SelectOption{
			{Label: "Retry all with another model · fresh attempts", Value: recoverSwitchAll},
			{Label: "Retry all with current models · fresh · " + strings.Join(targets, ", "), Value: recoverRetryAll},
			{Label: "Select individual job", Value: recoverSelect},
			{Label: "Cancel all paused jobs", Value: recoverCancelAll},
			{Label: "Stay paused", Value: recoverStay},
		}
	}
	return nil
}

func jobRecoveryChoices(job session.Job) []tui.SelectOption {
	return []tui.SelectOption{
		{Label: "Retry with another model · fresh attempt", Value: recoverSwitch},
		{Label: "Retry with current model · fresh · " + formatTarget(job.Harness, job.Model, ""), Value: recoverRetry},
		{Label: "Cancel paused job", Value: recoverCancel},
		{Label: "Stay paused", Value: recoverStay},
	}
}

func (a *app) pausedJobChoices() []tui.SelectOption {
	state := a.coord.Snapshot()
	var options []tui.SelectOption
	for _, pause := range state.PausedJobs {
		job := state.Jobs[pause.Job]
		label := pause.Job + " · " + formatTarget(job.Harness, job.Model, "") + " · " + session.Snippet(job.Task, recoveryTask)
		options = append(options, tui.SelectOption{Label: label, Value: pause.Job})
	}
	return options
}

const nothingPaused = "Nothing is paused."

func (a *app) recoverRun(_ context.Context, in invocation) (effect, error) {
	switch {
	case in.args != "":
		return effect{}, errors.New("unknown command /recover " + in.args + ". /recover takes no arguments")
	case in.live && !in.paused:
		a.system(nothingPaused)
		return effect{}, nil
	}
	return effect{scopeTurn, a.recoverCommand}, nil
}

func (a *app) retryRun(_ context.Context, in invocation) (effect, error) {
	if in.live && !in.paused {
		a.system(nothingPaused)
		return effect{}, nil
	}
	return effect{scopeTurn, func(context.Context) (bool, error) { return false, nil }}, nil
}

func (a *app) recoverCommand(ctx context.Context) (handled bool, err error) {
	text, paused := a.recoverySummary(time.Now())
	if !paused {
		a.system(nothingPaused)
		return true, nil
	}
	a.system(text)
	choice, err := a.pickRecovery("Recovery", a.recoveryChoices())
	if err != nil || choice == "" {
		return true, err
	}
	state := a.coord.Snapshot()
	switch {
	case state.Principal != nil:
		return a.recoverPrincipal(ctx, choice)
	case len(state.PausedJobs) == 1:
		return a.recoverJob(ctx, state.PausedJobs[0].Job, choice)
	}
	switch choice {
	case recoverRetryAll:
		return turnOutcome(a.retryJobs(ctx, "", ""))
	case recoverSwitchAll:
		return a.retryOnAnotherModel(ctx, "")
	case recoverCancelAll:
		return true, a.cancelPausedJobs("")
	case recoverSelect:
		id, err := a.pickRecovery("Paused job", a.pausedJobChoices())
		if err != nil || id == "" {
			return true, err
		}
		action, err := a.pickRecovery("Recovery · "+id, jobRecoveryChoices(a.coord.Snapshot().Jobs[id]))
		if err != nil || action == "" {
			return true, err
		}
		return a.recoverJob(ctx, id, action)
	}
	return true, nil
}

func turnOutcome(err error) (handled bool, fatal error) {
	return err == nil, err
}

func (a *app) pickRecovery(title string, options []tui.SelectOption) (string, error) {
	prompts, done := a.changes.wakeable()
	choice := a.prompter.ask(tui.Prompt{Kind: tui.Select, Text: title, Options: options, Ctx: prompts})
	if choice == "" && prompts.Err() != nil {
		a.recoveryPending = true
	}
	done()
	if choice != "" && !slices.ContainsFunc(options, func(o tui.SelectOption) bool { return o.Value == choice }) {
		return "", errors.New("invalid recovery choice")
	}
	return choice, nil
}

func (a *app) pickRecoveryModel(title string) (string, error) {
	var options []tui.SelectOption
	for _, target := range a.modelList() {
		options = append(options, tui.SelectOption{Label: target, Value: target})
	}
	return a.pickRecovery(title, options)
}

func (a *app) recoverPrincipal(ctx context.Context, choice string) (handled bool, err error) {
	switch choice {
	case recoverSwitch:
		target, err := a.pickRecoveryModel("Continue with model")
		if err != nil || target == "" {
			return true, err
		}
		if handled, err := a.modelCommand(ctx, target); err != nil || handled {
			return true, err
		}
		return turnOutcome(a.chat(ctx, "/model "+target))
	case recoverRetry:
		if _, agent := a.conversation.active(); agent == nil {
			a.system("Use /model CLI/model")
			return true, nil
		}
		return turnOutcome(a.chat(ctx, "/retry"))
	case recoverCancel:
		return true, a.cancelPendingTurn()
	}
	return true, nil
}

func (a *app) recoverJob(ctx context.Context, id, choice string) (handled bool, err error) {
	switch choice {
	case recoverSwitch:
		return a.retryOnAnotherModel(ctx, id)
	case recoverRetry:
		return turnOutcome(a.retryJobs(ctx, id, ""))
	case recoverCancel:
		return true, a.cancelPausedJobs(id)
	}
	return true, nil
}

func (a *app) retryOnAnotherModel(ctx context.Context, id string) (handled bool, err error) {
	target, err := a.pickRecoveryModel("Retry with model")
	if err != nil || target == "" {
		return true, err
	}
	return turnOutcome(a.retryJobs(ctx, id, target))
}

func (a *app) saveRecovery(undo func()) error {
	a.refreshHandoff()
	err := a.save()
	if err != nil {
		undo()
		a.activity.publish()
	}
	a.updateStatus()
	return err
}

func (a *app) cancelPendingTurn() error {
	restore := a.conversation.checkpoint()
	pause, undo, err := a.coord.CancelPrincipal()
	if err != nil {
		return err
	}
	if pause.Job == "" && len(pause.Batch) == 0 {
		a.conversation.cancelRequest()
	}
	if err := a.saveRecovery(func() { undo(); restore() }); err != nil {
		return err
	}
	a.system("Cancelled the pending turn. History and existing edits are kept.")
	return nil
}

func (a *app) cancelPausedJobs(id string) error {
	batch := a.coord.Snapshot().Batch
	restore := a.conversation.checkpoint()
	cancelled, undo, err := a.coord.CancelJobs(id)
	if err != nil {
		return err
	}
	for _, job := range cancelled {
		a.conversation.record(job)
	}
	a.activity.publish()
	if err := a.saveRecovery(func() { undo(); restore() }); err != nil {
		return err
	}
	state := a.coord.Snapshot()
	if remaining := len(state.PausedJobs); remaining > 0 {
		a.system(fmt.Sprintf("Cancelled %d job(s). %d still paused. Use /recover to choose the next action.", len(cancelled), remaining))
		return nil
	}
	counts := map[session.JobState]int{}
	for _, id := range batch {
		counts[state.Jobs[id].State]++
	}
	unfinished := ""
	for _, state := range []session.JobState{session.StateFailed, session.StateInterrupted} {
		if n := counts[state]; n > 0 {
			unfinished += fmt.Sprintf("%d %s, ", n, state)
		}
	}
	a.system(fmt.Sprintf("Delegation closed · %d completed, %s%d cancelled. See /jobs for results.", counts[session.StateCompleted], unfinished, counts[session.StateCancelled]))
	return nil
}

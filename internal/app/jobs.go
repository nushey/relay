package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func (a *app) jobTitle(job session.Job) string {
	target := formatTarget(job.Harness, job.Model, "")
	if len(a.coord.Snapshot().Batch) < 2 {
		return "Subagent · " + target
	}
	number := slices.IndexFunc(a.conversation.jobs(), func(j session.Job) bool { return j.ID == job.ID }) + 1
	return fmt.Sprintf("Subagent [%d] · %s", number, target)
}

func jobLabel(j session.Job) string {
	target := j.Harness + "/" + j.Model
	if j.Effort != "" {
		target += " (" + j.Effort + ")"
	}
	label := fmt.Sprintf("[%s] %s · %s", j.ID, target, j.State)
	if j.State != session.StateRunning {
		if j.Observed == "" {
			return label + " · unverified model"
		}
		label += " · observed " + j.Observed
	}
	return label
}

func jobBody(j session.Job) string {
	var parts []string
	if j.Result != "" {
		parts = append(parts, j.Result)
	}
	if j.Error != "" {
		parts = append(parts, j.Error)
	}
	if len(j.ConflictFiles) > 0 {
		parts = append(parts, "Conflicts: "+strings.Join(j.ConflictFiles, ", "))
	}
	if j.WorktreePath != "" {
		parts = append(parts, "Preserved worktree: "+j.WorktreePath)
	}
	if j.PatchPath != "" {
		parts = append(parts, "Saved patch: "+j.PatchPath)
	}
	return strings.Join(parts, "\n")
}

func (a *app) jobsCommand() {
	jobs := a.conversation.jobs()
	if len(jobs) == 0 {
		a.system("No delegations yet.")
		return
	}
	for _, job := range jobs {
		a.ui.Entry(tui.RoleSubagent, jobLabel(job), jobBody(job))
	}
}

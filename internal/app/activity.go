package app

import (
	"slices"
	"sync"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

type activity struct {
	ui          tui.UI
	jobs        func() []session.Job
	workMu      sync.Mutex
	workOrderMu sync.Mutex
	work        tui.Work
	toolJob     string
	jobMu       sync.Mutex
	jobActivity map[string][]tui.JobActivity
	principal   *attemptLog
	publishMu   sync.Mutex
}

type attemptLog struct {
	mu      sync.Mutex
	actions []session.Activity
	open    map[string]int
}

func (l *attemptLog) add(ev harness.ActivityEvent) {
	if l == nil || ev.Action == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	i, started := l.open[ev.ID]
	if !started || !ev.Done {
		i = len(l.actions)
		l.actions = append(l.actions, session.Activity{Action: string(ev.Action)})
	}
	l.actions[i].Done = ev.Done
	if len(ev.Paths) > 0 {
		l.actions[i].Paths = slices.Clone(ev.Paths)
	}
	switch {
	case ev.ID == "":
	case ev.Done:
		delete(l.open, ev.ID)
	default:
		if l.open == nil {
			l.open = map[string]int{}
		}
		l.open[ev.ID] = i
	}
}

func (l *attemptLog) list() []session.Activity {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.actions)
}

func (v *activity) record() *attemptLog {
	v.jobMu.Lock()
	defer v.jobMu.Unlock()
	v.principal = &attemptLog{}
	return v.principal
}

func (v *activity) recording() *attemptLog {
	v.jobMu.Lock()
	defer v.jobMu.Unlock()
	return v.principal
}

func (v *activity) stopRecording() {
	v.jobMu.Lock()
	defer v.jobMu.Unlock()
	v.principal = nil
}

func (v *activity) setWork(w tui.Work) {
	v.publishWork(func() bool {
		v.work = w
		return true
	})
}

func (v *activity) working(agent string) {
	v.publishWork(func() bool {
		v.work.Agent, v.work.Tool, v.work.Workers = agent, "", 0
		return true
	})
}

func (v *activity) progress(jobID, tool string) {
	v.publishWork(func() bool {
		if v.work.Cancel == nil || tool == "" && v.work.Workers > 1 && v.toolJob != jobID {
			return false
		}
		v.work.Tool, v.toolJob = tool, jobID
		return true
	})
}

func (v *activity) setWorkers(count int, label string) {
	v.publishWork(func() bool {
		if count == 1 && v.work.Workers == 0 {
			v.work.Tool = ""
		}
		if count > 0 {
			v.work.Agent = label
		}
		v.work.Workers = count
		return true
	})
}

func (v *activity) publishWork(change func() (publish bool)) {
	v.workOrderMu.Lock()
	defer v.workOrderMu.Unlock()
	v.workMu.Lock()
	publish := change()
	w := v.work
	v.workMu.Unlock()
	if publish {
		v.ui.SetWork(w)
	}
}

func (v *activity) agent() string {
	v.workMu.Lock()
	agent := v.work.Agent
	v.workMu.Unlock()
	return agent
}

func (v *activity) report(jobID string, ev harness.ActivityEvent) {
	if jobID == "" {
		v.recording().add(ev)
	}
	if ev.ID == "" && ev.Label == "" {
		return
	}
	if jobID == "" {
		v.ui.SetActivity(ev.ID, ev.Label, ev.Done)
		return
	}
	v.jobMu.Lock()
	if v.jobActivity == nil {
		v.jobActivity = map[string][]tui.JobActivity{}
	}
	list := v.jobActivity[jobID]
	updated := false
	if ev.ID != "" {
		for i := range list {
			if !list[i].Done && list[i].ID == ev.ID {
				list[i].Done = ev.Done
				if ev.Label != "" {
					list[i].Label = ev.Label
				}
				v.jobActivity[jobID] = list
				updated = true
				break
			}
		}
	}
	if !updated && ev.Label != "" {
		v.jobActivity[jobID] = append(list, tui.JobActivity{ID: ev.ID, Label: ev.Label, Done: ev.Done})
	}
	v.jobMu.Unlock()
	v.publish()
}

func (v *activity) publish() {
	v.publishMu.Lock()
	defer v.publishMu.Unlock()
	jobs := v.jobs()
	v.jobMu.Lock()
	var views []tui.JobView
	for _, j := range jobs {
		if !isActiveJob(j.State) {
			continue
		}
		views = append(views, tui.JobView{
			ID:            j.ID,
			Target:        formatTarget(j.Harness, j.Model, ""),
			State:         string(j.State),
			Observed:      j.Observed,
			Result:        j.Result,
			Error:         j.Error,
			Denied:        slices.Clone(j.Denied),
			Activity:      slices.Clone(v.jobActivity[j.ID]),
			Access:        string(j.Access),
			ConflictFiles: slices.Clone(j.ConflictFiles),
			WorktreePath:  j.WorktreePath,
			PatchPath:     j.PatchPath,
			Effort:        j.Effort,
		})
	}
	v.jobMu.Unlock()
	v.ui.SetJobs(views)
}

func (v *activity) reset() {
	v.jobMu.Lock()
	v.jobActivity = nil
	v.jobMu.Unlock()
}

func isActiveJob(state session.JobState) bool {
	return state == session.StateQueued || state == session.StateRunning || state == session.StateIntegrating
}

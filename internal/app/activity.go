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
	replyPrefix map[string]string
	turn        int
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
	v.turn++
	return v.principal
}

func (v *activity) recording() *attemptLog {
	v.jobMu.Lock()
	defer v.jobMu.Unlock()
	return v.principal
}

func (v *activity) stopRecording() (prefix string, turn int) {
	v.jobMu.Lock()
	defer v.jobMu.Unlock()
	prefix = v.replyPrefix[""]
	delete(v.replyPrefix, "")
	v.principal = nil
	return prefix, v.turn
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
		} else if v.work.Workers > 0 {
			v.work.Agent = "Orchestrator"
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
	v.reportJob(jobID, tui.JobActivity{ID: ev.ID, Label: ev.Label, Done: ev.Done})
}

func (v *activity) message(jobID, speaker string, m harness.LiveMessage) {
	v.jobMu.Lock()
	if m.ReplyPrefix != "" {
		if v.replyPrefix == nil {
			v.replyPrefix = make(map[string]string)
		}
		v.replyPrefix[jobID] = m.ReplyPrefix
	}
	turn := v.turn
	v.jobMu.Unlock()
	text := tui.Unshown(m.Text, "")
	switch {
	case text == "":
	case jobID != "":
		v.reportJob(jobID, tui.JobActivity{Text: text})
	default:
		v.ui.Add(tui.Entry{Role: tui.RoleCommentary, Title: speaker, Text: text, Turn: turn})
	}
}

func (v *activity) startJob(id string) {
	v.jobMu.Lock()
	delete(v.replyPrefix, id)
	v.jobMu.Unlock()
}

func (v *activity) reportJob(jobID string, ev tui.JobActivity) {
	v.jobMu.Lock()
	if v.jobActivity == nil {
		v.jobActivity = map[string][]tui.JobActivity{}
	}
	list := v.jobActivity[jobID]
	i := -1
	if ev.ID != "" {
		i = slices.IndexFunc(list, func(entry tui.JobActivity) bool { return !entry.Done && entry.ID == ev.ID })
	}
	if i >= 0 {
		list[i].Done = ev.Done
		if ev.Label != "" {
			list[i].Label = ev.Label
		}
	} else if ev.Label != "" || ev.Text != "" {
		v.jobActivity[jobID] = append(list, ev)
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
		views = append(views, tui.JobView{
			ID:            j.ID,
			Target:        formatTarget(j.Harness, j.Model, ""),
			State:         string(j.State),
			Observed:      j.Observed,
			Result:        j.Result,
			ReplyPrefix:   v.replyPrefix[j.ID],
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
	v.replyPrefix = nil
	v.jobMu.Unlock()
}

func isActiveJob(state session.JobState) bool {
	return state == session.StateQueued || state == session.StateRunning || state == session.StateIntegrating
}

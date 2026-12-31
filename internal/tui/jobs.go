package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
)

type jobSpan struct {
	row   int
	start int
	end   int
	id    string
}

func (j JobView) active() bool {
	switch j.State {
	case "queued", "running", "integrating":
		return true
	}
	return false
}

func cloneJobs(jobs []JobView) []JobView {
	out := make([]JobView, len(jobs))
	for i, j := range jobs {
		j.Denied = slices.Clone(j.Denied)
		j.Activity = slices.Clone(j.Activity)
		j.ConflictFiles = slices.Clone(j.ConflictFiles)
		out[i] = j
	}
	return out
}

func (m *model) setJobs(jobs []JobView) {
	sanitized := make([]JobView, len(jobs))
	for i, j := range jobs {
		denied := make([]string, len(j.Denied))
		for k, d := range j.Denied {
			denied[k] = safeText(d)
		}
		activity := make([]JobActivity, len(j.Activity))
		for k, act := range j.Activity {
			activity[k] = JobActivity{
				ID:    safeText(act.ID),
				Label: safeText(act.Label),
				Done:  act.Done,
				Text:  safeText(act.Text),
			}
		}
		conflicts := make([]string, len(j.ConflictFiles))
		for k, file := range j.ConflictFiles {
			conflicts[k] = safeText(file)
		}
		sanitized[i] = JobView{
			ID:          safeText(j.ID),
			Target:      safeText(j.Target),
			State:       safeText(j.State),
			Observed:    safeText(j.Observed),
			Result:      safeText(j.Result),
			ReplyPrefix: safeText(j.ReplyPrefix),
			Error:       safeText(j.Error),
			Denied:      denied,
			Activity:    activity,

			Access:        safeText(j.Access),
			ConflictFiles: conflicts,
			WorktreePath:  safeText(j.WorktreePath),
			PatchPath:     safeText(j.PatchPath),
			Effort:        safeText(j.Effort),
		}
	}
	m.jobs = sanitized
	if m.selectedJobID != "" && m.selectedJobIdx() < 0 {
		m.clearJobSelection()
	}
	m.clampScroll()
}

func (m *model) selectedJobIdx() int {
	if m.selectedJobID == "" {
		return -1
	}
	for i, j := range m.jobs {
		if j.ID == m.selectedJobID {
			return i
		}
	}
	return -1
}

func (m *model) clearJobSelection() {
	m.selectedJobID = ""
	m.jobCycleSteps = 0
	m.jobScroll = 0
}

func (m *model) cycleJob() {
	if len(m.jobs) == 0 {
		return
	}
	cur := m.selectedJobIdx()
	if cur < 0 {
		target := len(m.jobs) - 1
		for i := len(m.jobs) - 1; i >= 0; i-- {
			if m.jobs[i].active() {
				target = i
				break
			}
		}
		m.selectedJobID = m.jobs[target].ID
		m.jobCycleSteps = 1
		m.jobScroll = 0
		m.clampScroll()
		return
	}
	if m.jobCycleSteps >= len(m.jobs) {
		m.clearJobSelection()
		return
	}
	next := (cur + 1) % len(m.jobs)
	m.selectedJobID = m.jobs[next].ID
	m.jobCycleSteps++
	m.jobScroll = 0
	m.clampScroll()
}

func (m *model) click(msg tea.MouseClickMsg) {
	if msg.Button != tea.MouseLeft {
		return
	}
	if m.sidebarColumn(msg.X) {
		m.sidebarClick(msg)
		return
	}
	if msg.X >= m.mainWidth() {
		return
	}
	m.unfocusSidebar()
	if m.jobBarRow >= 0 {
		for _, sp := range m.jobSpans {
			if msg.Y == m.jobBarRow+sp.row && msg.X >= sp.start && msg.X < sp.end {
				if m.selectedJobID == sp.id {
					m.clearJobSelection()
				} else {
					m.selectedJobID = sp.id
					m.jobCycleSteps = 1
				}
				m.jobScroll = 0
				m.clampScroll()
				break
			}
		}
	}
}

package harnesstest

import "github.com/nushey/relay/internal/harness"

type Host struct {
	OnApprove  func(harness.Permission) bool
	OnAsk      func([]harness.Question) (map[string][]string, bool)
	OnNotify   func(string)
	OnProgress func(string)
	OnActivity func(harness.ActivityEvent)
}

func (h Host) Approve(p harness.Permission) bool { return h.OnApprove != nil && h.OnApprove(p) }

func (h Host) Ask(questions []harness.Question) (map[string][]string, bool) {
	if h.OnAsk == nil {
		return nil, false
	}
	return h.OnAsk(questions)
}

func (h Host) Notify(message string) {
	if h.OnNotify != nil {
		h.OnNotify(message)
	}
}

func (h Host) Progress(tool string) {
	if h.OnProgress != nil {
		h.OnProgress(tool)
	}
}

func (h Host) Activity(e harness.ActivityEvent) {
	if h.OnActivity != nil {
		h.OnActivity(e)
	}
}

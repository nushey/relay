package harness

import (
	"reflect"
	"testing"
)

type recordingHost struct {
	permissions []Permission
	questions   []Question
	notices     []string
	progress    []string
	activities  []ActivityEvent
}

func (h *recordingHost) Approve(p Permission) bool {
	h.permissions = append(h.permissions, p)
	return true
}

func (h *recordingHost) Ask(questions []Question) (map[string][]string, bool) {
	h.questions = append(h.questions, questions...)
	return map[string][]string{"q": {"yes"}}, true
}

func (h *recordingHost) Notify(message string) { h.notices = append(h.notices, message) }

func (h *recordingHost) Progress(tool string) { h.progress = append(h.progress, tool) }

func (h *recordingHost) Activity(e ActivityEvent) { h.activities = append(h.activities, e) }

func TestMissingHost(t *testing.T) {
	if (Options{}).Approve(Permission{Action: "run a command"}) {
		t.Error("approved without a host")
	}
	if answers, ok := (Options{}).Ask([]Question{{ID: "q"}}); ok || answers != nil {
		t.Errorf("answers without a host = %v, %t", answers, ok)
	}
	Options{}.Notify("notice")
	var progress Tracker
	progress.Start("t1", "go test")
	progress.Finish("t1")
}

func TestOptionsReachHost(t *testing.T) {
	host := &recordingHost{}
	options := Options{Secret: "hidden", Host: host}
	if !options.Approve(Permission{Action: "use hidden", Detail: "echo hidden", Grant: "echo hidden", Paths: []string{"hidden.go"}}) {
		t.Error("approval was not returned")
	}
	if want := []Permission{{Action: "use [redacted]", Detail: "echo [redacted]", Grant: "echo hidden", Paths: []string{"hidden.go"}}}; !reflect.DeepEqual(host.permissions, want) {
		t.Errorf("permissions = %+v", host.permissions)
	}
	if answers, ok := options.Ask([]Question{{ID: "q"}}); !ok || !reflect.DeepEqual(answers, map[string][]string{"q": {"yes"}}) || len(host.questions) != 1 {
		t.Errorf("answers = %v, %t, questions = %+v", answers, ok, host.questions)
	}
	options.Notify("notice")
	if !reflect.DeepEqual(host.notices, []string{"notice"}) {
		t.Errorf("notices = %q", host.notices)
	}
}

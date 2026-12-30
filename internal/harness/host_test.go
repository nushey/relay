package harness

import (
	"reflect"
	"testing"
)

type recordingHost struct {
	permissions []Permission
	questions   []Question
	notices     []string
	messages    []LiveMessage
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

func (h *recordingHost) Message(m LiveMessage) { h.messages = append(h.messages, m) }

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
	Options{}.Message(LiveMessage{Text: "working"})
	var progress Tracker
	progress.Start("t1", "go test", ActionTool)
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
	options.Message(LiveMessage{Text: "use hidden", ReplyPrefix: "use hidden"})
	if !reflect.DeepEqual(host.messages, []LiveMessage{{Text: "use [redacted]", ReplyPrefix: "use [redacted]"}}) {
		t.Errorf("messages = %+v", host.messages)
	}
	if !reflect.DeepEqual(host.notices, []string{"notice"}) {
		t.Errorf("notices = %q", host.notices)
	}
}

func TestOptionsAskRedactsDisplayedText(t *testing.T) {
	question := func() []Question {
		return []Question{{ID: "use hidden", Header: "hidden", Text: "use hidden", Choices: []Choice{{Label: "send hidden", Description: "shows hidden"}, {Label: "skip"}}, Multiple: true}}
	}
	var shown []Question
	options := Options{Secret: "hidden", Host: askHost(func(questions []Question) (map[string][]string, bool) {
		shown = questions
		return map[string][]string{"use hidden": {"send [redacted]", "skip", "typed"}}, true
	})}
	asked := question()
	answers, ok := options.Ask(asked)
	want := []Question{{ID: "use hidden", Header: "[redacted]", Text: "use [redacted]", Choices: []Choice{{Label: "send [redacted]", Description: "shows [redacted]"}, {Label: "skip"}}, Multiple: true}}
	if !reflect.DeepEqual(shown, want) {
		t.Errorf("shown = %+v", shown)
	}
	if !ok || !reflect.DeepEqual(answers, map[string][]string{"use hidden": {"send hidden", "skip", "typed"}}) {
		t.Errorf("answers = %v, %t", answers, ok)
	}
	if !reflect.DeepEqual(asked, question()) {
		t.Errorf("caller questions = %+v", asked)
	}
}

type askHost func([]Question) (map[string][]string, bool)

func (askHost) Approve(Permission) bool { return false }

func (h askHost) Ask(questions []Question) (map[string][]string, bool) { return h(questions) }

func (askHost) Notify(string) {}

func (askHost) Message(LiveMessage) {}

func (askHost) Progress(string) {}

func (askHost) Activity(ActivityEvent) {}

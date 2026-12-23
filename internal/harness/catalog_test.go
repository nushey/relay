package harness

import "testing"

func TestMissingHost(t *testing.T) {
	if (Options{}).Approve(Permission{Action: "run a command"}) {
		t.Error("approved without a host")
	}
	if answers, ok := (Options{}).Ask([]Question{{ID: "q"}}); ok || answers != nil {
		t.Errorf("answers without a host = %v, %t", answers, ok)
	}
	Options{}.Notify("notice")
	progress := NewTracker(Options{})
	progress.Start("t1", "go test")
	progress.Finish("t1")
}

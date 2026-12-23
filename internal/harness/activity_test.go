package harness

import (
	"reflect"
	"testing"
)

func TestTracker(t *testing.T) {
	host := &recordingHost{}
	tracker := NewTracker(Options{Secret: "hidden", Host: host})
	tracker.Start("a", "echo\n hidden")
	tracker.Start("b", "go test")
	tracker.Finish("a")
	tracker.Finish("b")
	tracker.Finish("b")
	if want := []string{"echo [redacted]", "go test", ""}; !reflect.DeepEqual(host.progress, want) {
		t.Errorf("progress = %q, want %q", host.progress, want)
	}
	want := []ActivityEvent{
		{ID: "a", Label: "echo [redacted]"},
		{ID: "b", Label: "go test"},
		{ID: "a", Label: "echo [redacted]", Done: true},
		{ID: "b", Label: "go test", Done: true},
	}
	if !reflect.DeepEqual(host.activities, want) {
		t.Errorf("activities = %+v, want %+v", host.activities, want)
	}
}

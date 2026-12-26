package harness

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestTracker(t *testing.T) {
	host := &recordingHost{}
	tracker := NewTracker(Options{Secret: "hidden", Host: host})
	tracker.Start("a", Step{Kind: StepRun, Detail: "echo\n hidden"})
	tracker.Start("b", Step{Kind: StepWeb})
	tracker.Finish("a", Outcome{Failure: "exit\n1 hidden"})
	tracker.Finish("b", Outcome{Detail: "bubble tea"})
	tracker.Finish("b", Outcome{})
	if want := []string{"Running echo [redacted]", "Searching the web", ""}; !reflect.DeepEqual(host.progress, want) {
		t.Errorf("progress = %q, want %q", host.progress, want)
	}
	echo := Step{Kind: StepRun, Detail: "echo [redacted]"}
	want := []ActivityEvent{
		{ID: "a", Step: echo},
		{ID: "b", Step: Step{Kind: StepWeb}},
		{ID: "a", Step: echo, Failure: "exit 1 [redacted]", Done: true},
		{ID: "b", Step: Step{Kind: StepWeb, Detail: "bubble tea"}, Done: true},
	}
	if !reflect.DeepEqual(host.activities, want) {
		t.Errorf("activities = %+v, want %+v", host.activities, want)
	}
}

func TestTrackerShortensProjectPaths(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(filepath.Dir(root), "other", "b.go")
	host := &recordingHost{}
	tracker := NewTracker(Options{WorkDir: root, Host: host})
	tracker.Start("a", Step{Kind: StepEdit, Files: []string{filepath.Join(root, "pkg", "a.go"), outside, "c.go"}})
	want := Step{Kind: StepEdit, Detail: "pkg/a.go, " + outside + ", c.go", Files: []string{"pkg/a.go", outside, "c.go"}}
	if got := host.activities[0].Step; !reflect.DeepEqual(got, want) {
		t.Errorf("step = %+v, want %+v", got, want)
	}
}

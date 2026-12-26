package harness

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestTracker(t *testing.T) {
	host := &recordingHost{}
	tracker := NewTracker(Options{Secret: "hidden", Host: host})
	tracker.Start("a", "echo\n hidden", ActionCommand)
	tracker.Start("b", "go test", ActionCommand)
	tracker.Finish("a")
	tracker.Finish("b")
	tracker.Finish("b")
	if want := []string{"echo [redacted]", "go test", ""}; !reflect.DeepEqual(host.progress, want) {
		t.Errorf("progress = %q, want %q", host.progress, want)
	}
	want := []ActivityEvent{
		{ID: "a", Label: "echo [redacted]", Action: ActionCommand},
		{ID: "b", Label: "go test", Action: ActionCommand},
		{ID: "a", Label: "echo [redacted]", Action: ActionCommand, Done: true},
		{ID: "b", Label: "go test", Action: ActionCommand, Done: true},
	}
	if !reflect.DeepEqual(host.activities, want) {
		t.Errorf("activities = %+v, want %+v", host.activities, want)
	}
}

func TestTrackerFinishWithLabel(t *testing.T) {
	root := t.TempDir()
	host := &recordingHost{}
	tracker := NewTracker(Options{Secret: "hidden", GrantRoot: root, WorkDir: root, Host: host})
	tracker.Start("a", "Web search", ActionWeb)
	tracker.Start("b", "read", ActionRead, "a.go")
	tracker.FinishWithLabel("a", "Web search:\n  hidden  docs")
	tracker.FinishWithLabel("b", " \n ")
	tracker.FinishWithLabel("a", "late")
	if want := []string{"Web search", "read", ""}; !reflect.DeepEqual(host.progress, want) {
		t.Errorf("progress = %q, want %q", host.progress, want)
	}
	want := []ActivityEvent{
		{ID: "a", Label: "Web search", Action: ActionWeb},
		{ID: "b", Label: "read", Action: ActionRead, Paths: []string{"a.go"}},
		{ID: "a", Label: "Web search: [redacted] docs", Action: ActionWeb, Done: true},
		{ID: "b", Label: "read", Action: ActionRead, Paths: []string{"a.go"}, Done: true},
	}
	if !reflect.DeepEqual(host.activities, want) {
		t.Errorf("activities = %+v, want %+v", host.activities, want)
	}
}

func TestTrackerKeepsOnlyProjectRelativePaths(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "sub")
	host := &recordingHost{}
	tracker := NewTracker(Options{Secret: "hidden", GrantRoot: root, WorkDir: workDir, Host: host})
	tracker.Start("a", "edit", ActionEdit,
		filepath.Join(root, "new", "a.go"), "b.go", "../c.go", "b.go",
		"", "../../outside.go", filepath.Join(filepath.Dir(root), "outside.go"), root,
		"https://example.com/x", "file:///etc/passwd", "~/x", "hidden.go", "a\nb")
	tracker.Finish("a")
	want := []string{"new/a.go", "sub/b.go", "c.go"}
	if len(host.activities) != 2 {
		t.Fatalf("activities = %+v", host.activities)
	}
	for _, event := range host.activities {
		if !reflect.DeepEqual(event.Paths, want) {
			t.Errorf("paths = %q, want %q", event.Paths, want)
		}
	}
}

func TestTrackerResolvesALinkedRoot(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skip(err)
	}
	host := &recordingHost{}
	tracker := NewTracker(Options{GrantRoot: root, WorkDir: link, Host: host})
	tracker.Start("a", "read", ActionRead, "a.go", filepath.Join(link, "b.go"), "missing/c.go", "../outside.go",
		filepath.Join(link, "missing", "d.go"))
	if want := []string{"a.go", "b.go", "missing/c.go", "missing/d.go"}; !reflect.DeepEqual(host.activities[0].Paths, want) {
		t.Errorf("paths = %q, want %q", host.activities[0].Paths, want)
	}
}

func TestTrackerRejectsMissingPathsBehindAnOutsideLink(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "escape")); err != nil {
		t.Skip(err)
	}
	host := &recordingHost{}
	tracker := NewTracker(Options{GrantRoot: root, WorkDir: root, Host: host})
	tracker.Start("a", "edit", ActionEdit, "escape/missing/a.go", filepath.Join(root, "escape", "missing", "b.go"))
	if got := host.activities[0].Paths; len(got) != 0 {
		t.Errorf("paths = %q, want none", got)
	}
}

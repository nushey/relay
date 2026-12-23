package app

import (
	"path/filepath"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/tui"
)

func TestJobHostResolvesPathsInWorktree(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "sub")
	var prompt tui.Prompt
	a := newApp(nil, func(p tui.Prompt) string { prompt = p; return "y" }, tui.UI{})
	host := jobHost{ctx: t.Context(), a: a, title: "Subagent", root: root, workDir: workDir}
	paths := []string{"a.txt"}
	if !host.Approve(harness.Permission{Action: "edit files", Detail: "a.txt", Paths: paths}) || !prompt.Session || prompt.Title != "Subagent" {
		t.Fatalf("prompt = %+v", prompt)
	}
	if paths[0] != "a.txt" {
		t.Fatalf("host changed the request paths: %q", paths)
	}
	if !host.Approve(harness.Permission{Action: "edit files", Paths: []string{"../../a.txt"}}) || prompt.Session {
		t.Fatalf("edit outside the worktree offered a session grant: %+v", prompt)
	}
}

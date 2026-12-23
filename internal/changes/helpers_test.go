package changes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/testkit"
)

func writePath(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, root, name, content string) {
	t.Helper()
	full := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	writePath(t, full, content)
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s should not exist: %v", path, err)
	}
}

func seedRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	t.Chdir(testkit.InitRepo(t))
	testkit.Git(t, "config", "core.autocrlf", "false")
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		put(t, root, name, content)
	}
	testkit.Git(t, "add", "-A")
	testkit.Git(t, "commit", "--allow-empty", "-m", "baseline")
	return root
}

func snapshot(t *testing.T, root, parent string) Commit {
	t.Helper()
	commit, err := Snapshot(t.Context(), root, parent)
	if err != nil {
		t.Fatal(err)
	}
	return commit
}

func prepare(t *testing.T, root, base string, cfg WorktreeConfig) Worktree {
	t.Helper()
	wt, _, err := PrepareWorktree(t.Context(), root, base, filepath.Join(t.TempDir(), "wt"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return wt
}

func capture(t *testing.T, wt Worktree) CaptureResult {
	t.Helper()
	result, err := CaptureCommit(t.Context(), wt)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func treeNames(t *testing.T, commit string) []string {
	t.Helper()
	return strings.Fields(testkit.Git(t, "ls-tree", "-r", "--name-only", commit))
}

package changes

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/testkit"
)

func TestPrepareWorktreeDisablesHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell hook")
	}
	root := seedRepo(t, map[string]string{"a.txt": "a\n"})
	marker := filepath.Join(t.TempDir(), "ran")
	hook := filepath.Join(root, ".git", "hooks", "post-checkout")
	put(t, root, ".git/hooks/post-checkout", "#!/bin/sh\ntouch '"+marker+"'\n")
	if err := os.Chmod(hook, 0700); err != nil {
		t.Fatal(err)
	}
	prepare(t, root, snapshot(t, root, "").SHA, WorktreeConfig{})
	absent(t, marker)
}

func TestLoadWorktreeConfig(t *testing.T) {
	root := t.TempDir()
	cfg, hash, err := LoadWorktreeConfig(root)
	if err != nil || hash != "" || cfg.Setup != "" || cfg.SharedDirs != nil {
		t.Fatalf("absent = %+v %q %v", cfg, hash, err)
	}
	put(t, root, ".relay/worktree.json", `{"shared_dirs":["node_modules"],"setup":"pnpm i"}`+"\n")
	cfg, hash, err = LoadWorktreeConfig(root)
	if err != nil || len(hash) != 64 || cfg.Setup != "pnpm i" || !slices.Equal(cfg.SharedDirs, []string{"node_modules"}) {
		t.Fatalf("parsed = %+v %q %v", cfg, hash, err)
	}
	for _, bad := range []string{`{"unknown":1}`, `{} {}`, `{} x`, `{}]`, `{"setup":`, ``} {
		put(t, root, ".relay/worktree.json", bad)
		if _, _, err := LoadWorktreeConfig(root); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestRemoveWorktreeRefusesMainRepository(t *testing.T) {
	root := seedRepo(t, map[string]string{"a.txt": "a\n"})
	if err := RemoveWorktree(t.Context(), root, root); err == nil {
		t.Fatal("removed the main repository")
	}
	read(t, "a.txt")
}

func TestPruneWorktrees(t *testing.T) {
	root := seedRepo(t, map[string]string{".gitignore": "deps/\n"})
	put(t, root, "deps/x", "x\n")
	base := snapshot(t, root, "").SHA
	dir := t.TempDir()
	for _, id := range []string{"keep", "orphan", "vanished"} {
		if _, _, err := PrepareWorktree(t.Context(), root, base, filepath.Join(dir, id), WorktreeConfig{SharedDirs: []string{"deps"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "vanished", "deps")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vanished")); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "stray/file", "x\n")
	if err := PruneWorktrees(t.Context(), root, dir, []string{"keep"}); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"orphan", "orphan.links.json", "vanished.links.json", "stray"} {
		absent(t, filepath.Join(dir, gone))
	}
	if read(t, filepath.Join(dir, "keep", "deps", "x")) != "x\n" || read(t, "deps/x") != "x\n" {
		t.Fatal("kept worktree or shared dir damaged")
	}
	read(t, filepath.Join(dir, "keep.links.json"))
	if list := testkit.Git(t, "worktree", "list"); strings.Count(list, "\n") != 2 {
		t.Fatalf("worktrees = %s", list)
	}
	if err := PruneWorktrees(t.Context(), root, filepath.Join(dir, "none"), nil); err != nil {
		t.Fatal(err)
	}
}

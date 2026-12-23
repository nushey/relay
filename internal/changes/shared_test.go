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

func TestWorktreeInclude(t *testing.T) {
	root := seedRepo(t, map[string]string{
		".gitignore":       "*.env\nsecrets/\ncache/\n",
		".worktreeinclude": "# comment\n*.env\n!skip.env\nsecrets/\ncache/\n../escape\ntracked.txt\nplain.txt\n",
		"tracked.txt":      "tracked\n",
	})
	put(t, root, "local.env", "A=1\n")
	put(t, root, "skip.env", "B=2\n")
	put(t, root, "secrets/deep/key", "key\n")
	put(t, root, "cache/blob", "blob\n")
	put(t, root, "plain.txt", "untracked but not ignored\n")
	if err := os.Chmod("local.env", 0750); err != nil {
		t.Fatal(err)
	}
	base := snapshot(t, root, "").SHA
	cfg := WorktreeConfig{SharedDirs: []string{"cache/"}}
	wt := prepare(t, root, base, cfg)
	if read(t, filepath.Join(wt.Dir, "local.env")) != "A=1\n" || read(t, filepath.Join(wt.Dir, "secrets/deep/key")) != "key\n" {
		t.Fatal("included files missing")
	}
	absent(t, filepath.Join(wt.Dir, "skip.env"))
	if info, err := os.Lstat(filepath.Join(wt.Dir, "cache")); err != nil || info.IsDir() && runtime.GOOS != "windows" {
		t.Fatalf("cache should be a link: %v", err)
	}
	if info, err := os.Stat(filepath.Join(wt.Dir, "local.env")); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0750 {
		t.Fatalf("mode = %v %v", info.Mode(), err)
	}

	for name, limit := range map[string]func(){
		"entries": func() { maxIncludeEntries = 1 },
		"bytes":   func() { maxIncludeBytes = 3 },
	} {
		t.Run(name, func(t *testing.T) {
			entries, size := maxIncludeEntries, maxIncludeBytes
			t.Cleanup(func() { maxIncludeEntries, maxIncludeBytes = entries, size })
			limit()
			dir := filepath.Join(t.TempDir(), "wt")
			if _, _, err := PrepareWorktree(t.Context(), root, base, dir, cfg); err == nil || !strings.Contains(err.Error(), ".worktreeinclude") {
				t.Fatalf("cap err = %v", err)
			}
			absent(t, dir)
		})
	}

	t.Run("escaping symlink", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "secret")
		writePath(t, outside, "secret\n")
		if err := os.Symlink(outside, filepath.Join(root, "leak.env")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		dir := filepath.Join(t.TempDir(), "wt")
		if _, _, err := PrepareWorktree(t.Context(), root, base, dir, cfg); err == nil || !strings.Contains(err.Error(), "escapes") {
			t.Fatalf("escape err = %v", err)
		}
		absent(t, dir)
		if read(t, filepath.Join(root, "cache/blob")) != "blob\n" {
			t.Fatal("shared dir damaged")
		}
	})
}

func TestSharedDirValidation(t *testing.T) {
	root := seedRepo(t, map[string]string{".gitignore": "deps/\n", "src/a.txt": "a\n"})
	put(t, root, "deps/sub/x", "x\n")
	base := snapshot(t, root, "").SHA
	wt, warnings, err := PrepareWorktree(t.Context(), root, base, filepath.Join(t.TempDir(), "wt"), WorktreeConfig{SharedDirs: []string{"missing"}})
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "missing") {
		t.Fatalf("missing = %v %v", warnings, err)
	}
	absent(t, filepath.Join(wt.Dir, "missing"))
	for _, shared := range [][]string{{"src"}, {"../x"}, {"."}, {".git"}, {t.TempDir()}, {"deps", "deps/sub"}, {"deps/sub", "deps"}} {
		dir := filepath.Join(t.TempDir(), "wt")
		if _, _, err := PrepareWorktree(t.Context(), root, base, dir, WorktreeConfig{SharedDirs: shared}); err == nil {
			t.Errorf("accepted %v", shared)
		}
		absent(t, dir)
		if read(t, filepath.Join(root, "deps/sub/x")) != "x\n" {
			t.Fatalf("%v damaged shared content", shared)
		}
	}
}

func TestSharedLinkCaptureAndRemoval(t *testing.T) {
	root := seedRepo(t, map[string]string{".gitignore": "node_modules/\n", "a.txt": "a\n"})
	put(t, root, "node_modules/pkg/index.js", "pkg\n")
	put(t, root, "web/node_modules/dep.js", "dep\n")
	base := snapshot(t, root, "").SHA
	wt := prepare(t, root, base, WorktreeConfig{SharedDirs: []string{"node_modules/", "web/node_modules"}})
	if read(t, filepath.Join(wt.Dir, "node_modules/pkg/index.js")) != "pkg\n" {
		t.Fatal("link not usable")
	}
	if result := capture(t, wt); result.Changed || result.Blocked != "" || len(result.Patch) != 0 {
		t.Fatalf("links leaked into capture: %+v", result)
	}
	testkit.Git(t, "-C", wt.Dir, "add", "-A", "-f")
	testkit.Git(t, "-C", wt.Dir, "commit", "-q", "-m", "agent commits links")
	put(t, wt.Dir, "a.txt", "edited\n")
	result := capture(t, wt)
	if !result.Changed || result.Blocked != "" || strings.Contains(string(result.Patch), "node_modules") {
		t.Fatalf("capture = %+v", result)
	}
	if names := treeNames(t, result.CommitSHA); !slices.Equal(names, []string{".gitignore", "a.txt"}) {
		t.Fatalf("tree = %v", names)
	}
	if err := RemoveWorktree(t.Context(), root, wt.Dir); err != nil {
		t.Fatal(err)
	}
	absent(t, wt.Dir)
	absent(t, wt.Dir+linksSuffix)
	if read(t, "node_modules/pkg/index.js") != "pkg\n" || read(t, "web/node_modules/dep.js") != "dep\n" {
		t.Fatal("real shared directories damaged")
	}
	if list := testkit.Git(t, "worktree", "list"); strings.Count(list, "\n") != 1 {
		t.Fatalf("registration remains: %s", list)
	}
}

package changes

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/testkit"
)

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

func showFile(t *testing.T, commit, name string) string {
	t.Helper()
	return testkit.Git(t, "show", commit+":"+name)
}

func treeNames(t *testing.T, commit string) []string {
	t.Helper()
	return strings.Fields(testkit.Git(t, "ls-tree", "-r", "--name-only", commit))
}

func TestMergeTreeSupport(t *testing.T) {
	if err := CheckMergeTreeSupport(t.Context()); err != nil {
		t.Fatal(err)
	}
	for version, ok := range map[string]bool{
		"git version 2.38.0\n": true, "git version 2.45.1.windows.1": true, "git version 3.0.0": true,
		"git version 2.37.9": false, "git version 1.9.5": false, "nonsense": false,
	} {
		if err := mergeTreeSupported(version); (err == nil) != ok {
			t.Errorf("mergeTreeSupported(%q) = %v", version, err)
		}
	}
}

func TestSnapshotCapturesDirtyTreeWithoutMutation(t *testing.T) {
	root := seedRepo(t, map[string]string{".gitignore": "*.log\n", "a.txt": "a\n", "gone.txt": "gone\n", "old.txt": "rename me\n", "run.sh": "#!/bin/sh\n"})
	put(t, root, "forced.log", "forced\n")
	testkit.Git(t, "add", "-f", "forced.log")
	put(t, root, "ignored.log", "ignored\n")
	put(t, root, "a.txt", "staged\n")
	testkit.Git(t, "add", "a.txt")
	put(t, root, "a.txt", "unstaged\n")
	put(t, root, "new file.txt", "new\n")
	put(t, root, "bin.dat", "a\x00b")
	testkit.Git(t, "mv", "old.txt", "renamed.txt")
	if err := os.Remove("gone.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod("run.sh", 0700); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		return testkit.Git(t, "status", "--short") + testkit.Git(t, "rev-parse", "HEAD") + testkit.Git(t, "reflog") + testkit.Git(t, "ls-files", "-s")
	}
	before := state()
	commit := snapshot(t, root, "")
	if after := state(); after != before {
		t.Fatalf("repository mutated:\n%s\n%s", before, after)
	}
	names := treeNames(t, commit.SHA)
	want := []string{".gitignore", "a.txt", "bin.dat", "forced.log", "new", "file.txt", "renamed.txt", "run.sh"}
	slices.Sort(names)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("tree = %v", names)
	}
	if got := showFile(t, commit.SHA, "a.txt"); got != "unstaged\n" {
		t.Fatalf("a.txt = %q", got)
	}
	if runtime.GOOS != "windows" && !strings.HasPrefix(testkit.Git(t, "ls-tree", commit.SHA, "run.sh"), "100755") {
		t.Fatal("executable bit lost")
	}
	head := strings.TrimSpace(testkit.Git(t, "rev-parse", "HEAD"))
	if got := strings.TrimSpace(testkit.Git(t, "rev-parse", commit.SHA+"^")); got != head {
		t.Fatalf("parent = %s, want HEAD", got)
	}
	child := snapshot(t, root, commit.SHA)
	if got := strings.TrimSpace(testkit.Git(t, "rev-parse", child.SHA+"^")); got != commit.SHA || child.Tree != commit.Tree {
		t.Fatalf("child parent = %s tree = %s", got, child.Tree)
	}
}

func TestSnapshotUnbornWithoutIdentityAndWithSigning(t *testing.T) {
	t.Chdir(testkit.InitRepo(t))
	empty := filepath.Join(t.TempDir(), "gitconfig")
	writePath(t, empty, "[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = relay-missing-gpg\n[user]\n\tuseConfigOnly = true\n")
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	first := snapshot(t, root, "")
	if out := testkit.Git(t, "rev-list", "--count", first.SHA); strings.TrimSpace(out) != "1" {
		t.Fatalf("unborn snapshot has parents: %s", out)
	}
	wt := prepare(t, root, first.SHA, WorktreeConfig{})
	put(t, wt.Dir, "made.txt", "made\n")
	if result := capture(t, wt); !result.Changed {
		t.Fatal("change not captured")
	}
}

func TestSnapshotRejectsUnmergedAndCommitlessRepo(t *testing.T) {
	root := seedRepo(t, map[string]string{"a.txt": "base\n"})
	testkit.Git(t, "checkout", "-q", "-b", "other")
	put(t, root, "a.txt", "other\n")
	testkit.Git(t, "commit", "-am", "other")
	testkit.Git(t, "checkout", "-q", "-")
	put(t, root, "a.txt", "mine\n")
	testkit.Git(t, "commit", "-am", "mine")
	if _, err := git(t.Context(), root, "-c", "user.name=a", "-c", "user.email=a@b", "merge", "other"); err == nil {
		t.Fatal("expected merge conflict")
	}
	if _, err := Snapshot(t.Context(), root, ""); !errors.Is(err, ErrUnmergedIndex) {
		t.Fatalf("unmerged err = %v", err)
	}
	testkit.Git(t, "reset", "-q", "--hard")
	testkit.Git(t, "init", "-q", "nested")
	put(t, root, "nested/file.txt", "x\n")
	if _, err := Snapshot(t.Context(), root, ""); !errors.Is(err, ErrNestedRepository) {
		t.Fatalf("nested err = %v", err)
	}
}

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

func TestRemoveWorktreeRefusesMainRepository(t *testing.T) {
	root := seedRepo(t, map[string]string{"a.txt": "a\n"})
	if err := RemoveWorktree(t.Context(), root, root); err == nil {
		t.Fatal("removed the main repository")
	}
	read(t, "a.txt")
}

func TestCaptureCommit(t *testing.T) {
	root := seedRepo(t, map[string]string{"a.txt": "a\n", "gone.txt": "g\n"})
	base := snapshot(t, root, "").SHA
	wt := prepare(t, root, base, WorktreeConfig{})
	if result := capture(t, wt); result.Changed || result.Diff != "" {
		t.Fatalf("unchanged = %+v", result)
	}
	put(t, wt.Dir, "a.txt", "committed\n")
	testkit.Git(t, "-C", wt.Dir, "commit", "-q", "-am", "agent")
	put(t, wt.Dir, "new.bin", "a\x00b")
	if err := os.Remove(filepath.Join(wt.Dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_WORK_TREE", root)
	t.Setenv("GIT_DIR", filepath.Join(root, ".git"))
	result := capture(t, wt)
	if !result.Changed || result.Blocked != "" || !strings.Contains(result.Diff, "+committed") || !bytes.Contains(result.Patch, []byte("GIT binary patch")) {
		t.Fatalf("capture = %+v", result)
	}
	if got := strings.TrimSpace(testkit.Git(t, "rev-parse", result.CommitSHA+"^", result.CommitSHA+"^{tree}")); got != base+"\n"+result.TreeSHA {
		t.Fatalf("parent/tree = %s", got)
	}
	if read(t, "a.txt") != "a\n" {
		t.Fatal("main tree changed")
	}
}

func TestCaptureDetectsNestedReposAndSubmodules(t *testing.T) {
	source := seedRepo(t, map[string]string{"lib.txt": "lib\n"})
	root := seedRepo(t, map[string]string{"a.txt": "a\n"})
	testkit.Git(t, "-c", "protocol.file.allow=always", "submodule", "add", "-q", source, "lib")
	testkit.Git(t, "commit", "-q", "-m", "submodule")
	base := snapshot(t, root, "").SHA
	update := []string{"-c", "protocol.file.allow=always", "submodule", "update", "--init", "-q"}

	nested := prepare(t, root, base, WorktreeConfig{})
	testkit.Git(t, "init", "-q", filepath.Join(nested.Dir, "nested"))
	put(t, nested.Dir, "nested/file", "x\n")
	if result := capture(t, nested); result.Blocked == "" || !result.Changed {
		t.Fatalf("commitless = %+v", result)
	}
	testkit.Git(t, "-C", filepath.Join(nested.Dir, "nested"), "add", "file")
	testkit.Git(t, "-C", filepath.Join(nested.Dir, "nested"), "commit", "-q", "-m", "n")
	if result := capture(t, nested); !strings.Contains(result.Blocked, "nested") || !result.Changed {
		t.Fatalf("nested = %+v", result)
	}

	empty := prepare(t, root, base, WorktreeConfig{})
	put(t, empty.Dir, "lib/stray.txt", "stray\n")
	if result := capture(t, empty); !strings.Contains(result.Blocked, "lib") {
		t.Fatalf("uninitialized = %+v", result)
	}

	initialized := prepare(t, root, base, WorktreeConfig{})
	testkit.Git(t, append([]string{"-C", initialized.Dir}, update...)...)
	if result := capture(t, initialized); result.Blocked != "" || result.Changed {
		t.Fatalf("clean submodule = %+v", result)
	}
	put(t, initialized.Dir, "lib/lib.txt", "edited\n")
	if result := capture(t, initialized); !strings.Contains(result.Blocked, "lib") {
		t.Fatalf("dirty submodule = %+v", result)
	}
}

func writer(t *testing.T, root, base string, edits map[string]string) CaptureResult {
	t.Helper()
	wt := prepare(t, root, base, WorktreeConfig{})
	for name, content := range edits {
		put(t, wt.Dir, name, content)
	}
	return capture(t, wt)
}

func merge(t *testing.T, root, base, current, worker string) (string, []string) {
	t.Helper()
	merged, conflicts, err := MergeCommits(t.Context(), root, base, current, worker)
	if err != nil {
		t.Fatal(err)
	}
	return merged, conflicts
}

const lines = "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"

func TestMergeAndApplyWriters(t *testing.T) {
	root := seedRepo(t, map[string]string{"shared.txt": lines, "file with space ñ.txt": "x\n", "gone.txt": "g\n"})
	put(t, root, "dirty.txt", "dirty before batch\n")
	base := snapshot(t, root, "").SHA
	testkit.Git(t, "config", "diff.noprefix", "true")
	testkit.Git(t, "config", "diff.mnemonicprefix", "true")
	testkit.Git(t, "config", "apply.whitespace", "error")

	first := writer(t, root, base, map[string]string{"shared.txt": strings.Replace(lines, "one", "ONE  ", 1), "new/bin.dat": "a\x00b"})
	second := writer(t, root, base, map[string]string{"shared.txt": strings.Replace(lines, "ten", "TEN\t", 1), "second.txt": "trailing   \n"})
	third := writer(t, root, base, map[string]string{"file with space ñ.txt": "third\n"})
	clash := writer(t, root, base, map[string]string{"file with space ñ.txt": "clash\n", "shared.txt": strings.Replace(lines, "one", "uno", 1)})

	put(t, root, "external.txt", "edited outside relay\n")
	current := snapshot(t, root, base).SHA
	merged := current
	for _, result := range []CaptureResult{first, second, third} {
		next, conflicts := merge(t, root, base, merged, result.CommitSHA)
		if len(conflicts) != 0 {
			t.Fatalf("conflicts = %v", conflicts)
		}
		merged = next
	}
	next, conflicts := merge(t, root, base, merged, clash.CommitSHA)
	slices.Sort(conflicts)
	if next != "" || !slices.Equal(conflicts, []string{"file with space ñ.txt", "shared.txt"}) {
		t.Fatalf("conflict = %q %q", next, conflicts)
	}
	head, index := testkit.Git(t, "rev-parse", "HEAD"), testkit.Git(t, "ls-files", "-s")
	if err := ApplyTreeDelta(t.Context(), root, current, merged); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(strings.Replace(lines, "one", "ONE  ", 1), "ten", "TEN\t", 1)
	for name, content := range map[string]string{
		"shared.txt": want, "new/bin.dat": "a\x00b", "second.txt": "trailing   \n", "file with space ñ.txt": "third\n",
		"external.txt": "edited outside relay\n", "dirty.txt": "dirty before batch\n",
	} {
		if got := read(t, name); got != content {
			t.Errorf("%s = %q", name, got)
		}
	}
	if testkit.Git(t, "rev-parse", "HEAD") != head || testkit.Git(t, "ls-files", "-s") != index {
		t.Fatal("HEAD or index mutated")
	}
	if _, _, err := MergeCommits(t.Context(), root, base, base, "missing"); err == nil {
		t.Fatal("expected merge error")
	}
}

func TestExternalOverlapConflictsAndStaleApplyRejected(t *testing.T) {
	root := seedRepo(t, map[string]string{"a.txt": "a\n"})
	base := snapshot(t, root, "").SHA
	result := writer(t, root, base, map[string]string{"a.txt": "worker\n"})
	current := snapshot(t, root, base).SHA
	put(t, root, "a.txt", "external\n")
	if err := ApplyTreeDelta(t.Context(), root, current, result.CommitSHA); !errors.Is(err, ErrTreeChanged) {
		t.Fatalf("stale err = %v", err)
	}
	if _, conflicts := merge(t, root, base, snapshot(t, root, base).SHA, result.CommitSHA); !slices.Equal(conflicts, []string{"a.txt"}) {
		t.Fatalf("conflicts = %v", conflicts)
	}
	if read(t, "a.txt") != "external\n" {
		t.Fatal("main tree changed")
	}
}

func TestApplyPreflightKeepsIgnoredFile(t *testing.T) {
	root := seedRepo(t, map[string]string{".gitignore": "local\n", "a.txt": "a\n"})
	base := snapshot(t, root, "").SHA
	wt := prepare(t, root, base, WorktreeConfig{})
	put(t, wt.Dir, "local", "worker\n")
	put(t, wt.Dir, "a.txt", "worker\n")
	testkit.Git(t, "-C", wt.Dir, "add", "-f", "local")
	result := capture(t, wt)
	put(t, root, "local", "precious\n")
	if err := ApplyTreeDelta(t.Context(), root, base, result.CommitSHA); err == nil {
		t.Fatal("expected preflight failure")
	}
	if read(t, "local") != "precious\n" || read(t, "a.txt") != "a\n" {
		t.Fatal("main tree changed")
	}
}

func TestApplyRollsBackOnWriteError(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires directory permissions")
	}
	root := seedRepo(t, map[string]string{"a.txt": "a\n", "gone.txt": "g\n", "locked/keep": "k\n"})
	base := snapshot(t, root, "").SHA
	wt := prepare(t, root, base, WorktreeConfig{})
	for name, content := range map[string]string{"a.txt": "changed\n", "added/deep/new.txt": "n\n", "locked/new.txt": "n\n", "zz.txt": "z\n"} {
		put(t, wt.Dir, name, content)
	}
	if err := os.Remove(filepath.Join(wt.Dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	result := capture(t, wt)
	if err := os.Chmod("locked", 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(root, "locked"), 0700) })
	if err := ApplyTreeDelta(t.Context(), root, base, result.CommitSHA); err == nil {
		t.Fatal("expected write error")
	}
	if read(t, "a.txt") != "a\n" || read(t, "gone.txt") != "g\n" {
		t.Fatal("originals not restored")
	}
	absent(t, "added")
	absent(t, "zz.txt")
	if status := testkit.Git(t, "status", "--short"); status != "" {
		t.Fatalf("status after rollback = %q", status)
	}
}

func TestCaseCollision(t *testing.T) {
	for _, tc := range []struct {
		from, to []string
		collides bool
	}{
		{nil, []string{"Foo.go", "foo.go"}, true},
		{[]string{"Foo.go"}, []string{"Foo.go", "foo.go"}, true},
		{[]string{"Dir/a"}, []string{"Dir/a", "dir/b"}, true},
		{[]string{"Foo.go"}, []string{"foo.go"}, false},
		{[]string{"A", "a"}, []string{"A", "a", "b"}, false},
		{nil, []string{"dir/a", "dir/b"}, false},
	} {
		if err := caseCollision(tc.from, tc.to); errors.Is(err, ErrCaseCollision) != tc.collides {
			t.Errorf("caseCollision(%v, %v) = %v", tc.from, tc.to, err)
		}
	}
	root := seedRepo(t, map[string]string{"Foo.go": "a\n"})
	base := snapshot(t, root, "").SHA
	result := writer(t, root, base, map[string]string{"foo.go": "b\n"})
	testkit.Git(t, "config", "core.ignorecase", "true")
	if err := ApplyTreeDelta(t.Context(), root, base, result.CommitSHA); !errors.Is(err, ErrCaseCollision) {
		t.Fatalf("apply err = %v", err)
	}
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

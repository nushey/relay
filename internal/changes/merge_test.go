package changes

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/testkit"
)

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
	testkit.Git(t, "config", "core.ignorecase", "true")
	blob := strings.TrimSpace(testkit.Git(t, "rev-parse", base+":Foo.go"))
	testkit.Git(t, "-c", "core.ignorecase=false", "update-index", "--add", "--cacheinfo", "100644,"+blob+",foo.go")
	tree := strings.TrimSpace(testkit.Git(t, "write-tree"))
	result := strings.TrimSpace(testkit.Git(t, "commit-tree", tree, "-p", base, "-m", "collision"))
	testkit.Git(t, "read-tree", base)
	if names := treeNames(t, result); !slices.Equal(names, []string{"Foo.go", "foo.go"}) {
		t.Fatalf("tree = %v", names)
	}
	if err := ApplyTreeDelta(t.Context(), root, base, result); !errors.Is(err, ErrCaseCollision) {
		t.Fatalf("apply err = %v", err)
	}
}

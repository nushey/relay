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

func showFile(t *testing.T, commit, name string) string {
	t.Helper()
	return testkit.Git(t, "show", commit+":"+name)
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

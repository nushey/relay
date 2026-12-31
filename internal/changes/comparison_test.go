package changes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/testkit"
)

func listChanges(t *testing.T, base BaseInfo) map[string]ChangedFile {
	t.Helper()
	list, err := ListChanges(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]ChangedFile{}
	for _, file := range list {
		if _, ok := files[file.Path]; ok {
			t.Fatalf("%s listed twice: %+v", file.Path, list)
		}
		files[file.Path] = file
	}
	return files
}

func compareFile(t *testing.T, base BaseInfo, file ChangedFile) FileComparison {
	t.Helper()
	got, err := CompareFile(t.Context(), base, file)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func branchPatch(t *testing.T, base BaseInfo) string {
	t.Helper()
	patch, err := BranchPatch(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	return patch
}

func gitState(t *testing.T, root string) string {
	t.Helper()
	return head(t, "HEAD") + read(t, filepath.Join(root, ".git", "index")) + testkit.Git(t, "status", "--porcelain", "-uall")
}

func TestBranchComparison(t *testing.T) {
	root := seedRepo(t, map[string]string{
		"committed.txt":        "old\n",
		"staged.txt":           "old\n",
		"unstaged.txt":         "old\n",
		"reverted.txt":         "same\n",
		"restaged.txt":         "same\n",
		"deleted.txt":          "bye\n",
		"dir/moved.txt":        "one\ntwo\nthree\nfour\n",
		"unindexed-same.txt":   "keep\n",
		"unindexed-edited.txt": "keep\n",
		"base.bin":             "a\x00b",
	})
	testkit.Git(t, "branch", "dev")
	testkit.Git(t, "checkout", "-q", "dev")
	put(t, root, "base-only.txt", "dev\n")
	testkit.Git(t, "add", "-A")
	testkit.Git(t, "commit", "-m", "base only")
	testkit.Git(t, "checkout", "-q", "-b", "feature", "HEAD~1")

	put(t, root, "committed.txt", "new\n")
	put(t, root, "reverted.txt", "changed\n")
	testkit.Git(t, "commit", "-am", "feature")
	put(t, root, "reverted.txt", "same\n")
	put(t, root, "restaged.txt", "changed\n")
	testkit.Git(t, "add", "restaged.txt")
	put(t, root, "restaged.txt", "same\n")
	put(t, root, "staged.txt", "new\n")
	testkit.Git(t, "add", "staged.txt")
	put(t, root, "unstaged.txt", "new\n")
	put(t, root, "base.bin", "a\x00c")
	if err := os.Remove("deleted.txt"); err != nil {
		t.Fatal(err)
	}
	testkit.Git(t, "mv", "dir/moved.txt", "dir/renamed.txt")
	testkit.Git(t, "rm", "-q", "--cached", "unindexed-same.txt", "unindexed-edited.txt")
	put(t, root, "unindexed-edited.txt", "edited\n")
	put(t, root, "dir/new file.txt", "a\nb")
	put(t, root, "new.bin", "\x00")
	put(t, root, ".gitignore", "ignored\n")
	put(t, root, "ignored", "secret\n")

	before := gitState(t, root)
	t.Chdir("dir")
	base := resolve(t, "dev")
	files := listChanges(t, base)

	want := map[string]FileStatus{
		".gitignore": StatusAdded, "base.bin": StatusModified, "committed.txt": StatusModified,
		"deleted.txt": StatusDeleted, "dir/new file.txt": StatusAdded, "dir/renamed.txt": StatusRenamed,
		"new.bin": StatusAdded, "staged.txt": StatusModified, "unindexed-edited.txt": StatusModified,
		"unstaged.txt": StatusModified,
	}
	got := map[string]FileStatus{}
	for name, file := range files {
		got[name] = file.Status
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for name, status := range want {
		if got[name] != status {
			t.Errorf("%s = %q, want %q", name, got[name], status)
		}
	}
	if file := files["committed.txt"]; file.Added != 1 || file.Removed != 1 || file.Untracked {
		t.Errorf("committed: %+v", file)
	}
	if file := files["dir/new file.txt"]; file.Added != 2 || !file.Untracked {
		t.Errorf("untracked: %+v", file)
	}
	for _, name := range []string{"base.bin", "new.bin"} {
		if c := compareFile(t, base, files[name]); !c.Binary || c.Note == "" || c.OldLines != nil || c.NewLines != nil {
			t.Errorf("%s: %+v", name, c)
		}
	}
	if c := compareFile(t, base, files["deleted.txt"]); !slices.Equal(c.OldLines, []string{"bye"}) || c.NewLines != nil || !slices.Equal(c.Hunks, []Hunk{{1, 1, 1, 0}}) {
		t.Errorf("deleted: %+v", c)
	}
	if c := compareFile(t, base, files["dir/new file.txt"]); c.OldLines != nil || !slices.Equal(c.NewLines, []string{"a", "b"}) || !slices.Equal(c.Hunks, []Hunk{{1, 0, 1, 2}}) {
		t.Errorf("added: %+v", c)
	}
	if c := compareFile(t, base, files["dir/renamed.txt"]); c.OldPath != "dir/moved.txt" || len(c.OldLines) != 4 || len(c.Hunks) != 0 {
		t.Errorf("renamed: %+v", c)
	}
	if c := compareFile(t, base, files["unindexed-edited.txt"]); !slices.Equal(c.OldLines, []string{"keep"}) || !slices.Equal(c.NewLines, []string{"edited"}) {
		t.Errorf("unindexed: %+v", c)
	}

	patch := branchPatch(t, base)
	for _, wanted := range []string{"+++ b/committed.txt", "+++ b/staged.txt", "-bye", "+edited", "+++ b/dir/new file.txt", "new.bin (binary, 1 bytes)"} {
		if !strings.Contains(patch, wanted) {
			t.Errorf("patch missing %q:\n%s", wanted, patch)
		}
	}
	for _, unwanted := range []string{"base-only", "reverted", "restaged", "unindexed-same", "secret"} {
		if strings.Contains(patch, unwanted) {
			t.Errorf("patch contains %q:\n%s", unwanted, patch)
		}
	}

	t.Chdir(root)
	if after := gitState(t, root); after != before {
		t.Fatalf("repository changed:\n%q\n%q", before, after)
	}
}

func TestCompareFileAlignsSeparatedEdits(t *testing.T) {
	root := seedRepo(t, map[string]string{"f": "1\n2\n3\n4\n5\n6\n7\n8\n"})
	testkit.Git(t, "branch", "dev")
	put(t, root, "f", "1\nnew\n2\n3\n4\n5\n6\n8\n")
	base := resolve(t, "dev")
	got := compareFile(t, base, listChanges(t, base)["f"])
	if want := []Hunk{{2, 0, 2, 1}, {7, 1, 8, 0}}; !slices.Equal(got.Hunks, want) {
		t.Fatalf("hunks %+v, want %+v", got.Hunks, want)
	}
	if len(got.OldLines) != 8 || len(got.NewLines) != 8 {
		t.Fatalf("%+v", got)
	}
}

func TestCompareFileLineEndings(t *testing.T) {
	tests := []struct {
		name, before, after string
		hunks               []Hunk
		note                bool
	}{
		{"crlf edit", "a\r\nb\r\nc\r\n", "a\r\nB\r\nc\r\n", []Hunk{{2, 1, 2, 1}}, false},
		{"crlf only", "a\nb\n", "a\r\nb\r\n", nil, true},
		{"missing newline", "a\nb\n", "a\nb", []Hunk{{2, 1, 2, 1}}, false},
		{"emptied", "a\n", "", []Hunk{{1, 1, 1, 0}}, false},
		{"filled", "", "a\n", []Hunk{{1, 0, 1, 1}}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := seedRepo(t, map[string]string{"f": test.before})
			testkit.Git(t, "branch", "dev")
			put(t, root, "f", test.after)
			base := resolve(t, "dev")
			got := compareFile(t, base, listChanges(t, base)["f"])
			if !slices.Equal(got.Hunks, test.hunks) || (got.Note != "") != test.note {
				t.Fatalf("%+v", got)
			}
			if strings.Contains(strings.Join(append(got.OldLines, got.NewLines...), ""), "\r") {
				t.Fatalf("carriage return kept: %+v", got)
			}
		})
	}
}

func TestUntrackedPreviewLimits(t *testing.T) {
	root := seedRepo(t, nil)
	testkit.Git(t, "branch", "dev")
	put(t, root, "0-large", strings.Repeat("x", maxUntrackedFile+1))
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		put(t, root, name, strings.Repeat("x", maxUntrackedFile))
	}
	base := resolve(t, "dev")
	files := listChanges(t, base)
	for _, name := range []string{"0-large", "e"} {
		c := compareFile(t, base, files[name])
		if !strings.HasPrefix(c.Note, "too large") || c.NewLines != nil {
			t.Errorf("%s: note %q", name, c.Note)
		}
	}
	if c := compareFile(t, base, files["d"]); c.Note != "" || len(c.NewLines) != 1 {
		t.Errorf("d: note %q", c.Note)
	}
	if patch := branchPatch(t, base); !strings.Contains(patch, "e (too large") {
		t.Error("patch ignores the total limit")
	}
}

func TestComparisonBeforeFirstCommit(t *testing.T) {
	t.Chdir(testkit.InitRepo(t))
	base := resolve(t, "")
	if files := listChanges(t, base); len(files) != 0 || branchPatch(t, base) != "" {
		t.Fatal(files)
	}
	writePath(t, "staged", "s\n")
	testkit.Git(t, "add", "staged")
	writePath(t, "loose", "l\n")
	files := listChanges(t, base)
	if len(files) != 2 || files["staged"].Status != StatusAdded || !files["loose"].Untracked {
		t.Fatalf("%+v", files)
	}
	if c := compareFile(t, base, files["staged"]); c.OldLines != nil || !slices.Equal(c.NewLines, []string{"s"}) {
		t.Fatalf("%+v", c)
	}
	if patch := branchPatch(t, base); !strings.Contains(patch, "+s") || !strings.Contains(patch, "+l") {
		t.Fatal(patch)
	}
}

func TestComparisonDuringConflict(t *testing.T) {
	root := seedRepo(t, map[string]string{"f": "base\n"})
	testkit.Git(t, "branch", "dev")
	testkit.Git(t, "checkout", "-q", "-b", "other")
	put(t, root, "f", "other\n")
	testkit.Git(t, "commit", "-am", "other")
	testkit.Git(t, "checkout", "-q", "-b", "feature", "dev")
	put(t, root, "f", "feature\n")
	testkit.Git(t, "commit", "-am", "feature")
	if _, err := testkit.RunGit(t.Context(), "merge", "other"); err == nil {
		t.Fatal("expected a conflict")
	}
	base := resolve(t, "dev")
	file := listChanges(t, base)["f"]
	if file.Status != StatusModified {
		t.Fatalf("%+v", file)
	}
	if c := compareFile(t, base, file); !slices.Equal(c.OldLines, []string{"base"}) || len(c.Hunks) == 0 {
		t.Fatalf("%+v", c)
	}
}

func listWorkingChanges(t *testing.T) []ChangedFile {
	t.Helper()
	files, err := ListWorkingChanges(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestListWorkingChangesCleanSkipsNumstat(t *testing.T) {
	root := seedRepo(t, map[string]string{"f": "old\n"})
	put(t, root, "f", "new\n")
	testkit.Git(t, "commit", "-am", "second")
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)

	if files := listWorkingChanges(t); len(files) != 0 {
		t.Fatalf("%+v", files)
	}
	if log := read(t, trace); !strings.Contains(log, "--raw") || strings.Contains(log, "--numstat") {
		t.Fatal(log)
	}
}

func TestListWorkingChanges(t *testing.T) {
	root := seedRepo(t, map[string]string{
		"base.bin":           "a\x00b",
		"deleted.txt":        "bye\n",
		"moved.txt":          "one\ntwo\nthree\n",
		"staged-deleted.txt": "bye\n",
		"staged.txt":         "old\n",
		"unstaged.txt":       "old\n",
	})
	put(t, root, "added.txt", "a\n")
	put(t, root, "staged.txt", "new\n")
	testkit.Git(t, "add", "added.txt", "staged.txt")
	testkit.Git(t, "mv", "moved.txt", "renamed.txt")
	testkit.Git(t, "rm", "-q", "staged-deleted.txt")
	if err := os.Remove("deleted.txt"); err != nil {
		t.Fatal(err)
	}
	put(t, root, "unstaged.txt", "new\nmore\n")
	put(t, root, "base.bin", "a\x00c")
	put(t, root, "new.bin", "\x00")
	put(t, root, "untracked.txt", "a\nb\n")

	want := []ChangedFile{
		{Path: "added.txt", Status: StatusAdded, Added: 1},
		{Path: "base.bin", Status: StatusModified, Binary: true, Note: "binary file"},
		{Path: "deleted.txt", Status: StatusDeleted, Removed: 1},
		{Path: "new.bin", Status: StatusAdded, Binary: true, Note: "binary, 1 bytes", Untracked: true},
		{Path: "renamed.txt", OldPath: "moved.txt", Status: StatusRenamed},
		{Path: "staged-deleted.txt", Status: StatusDeleted, Removed: 1},
		{Path: "staged.txt", Status: StatusModified, Added: 1, Removed: 1},
		{Path: "unstaged.txt", Status: StatusModified, Added: 2, Removed: 1},
		{Path: "untracked.txt", Status: StatusAdded, Added: 2, Untracked: true},
	}
	if got := listWorkingChanges(t); !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestListWorkingChangesBeforeFirstCommit(t *testing.T) {
	t.Chdir(testkit.InitRepo(t))
	if files := listWorkingChanges(t); len(files) != 0 {
		t.Fatalf("%+v", files)
	}
	writePath(t, "staged", "s\n")
	testkit.Git(t, "add", "staged")
	writePath(t, "loose", "l\n")

	want := []ChangedFile{
		{Path: "loose", Status: StatusAdded, Added: 1, Untracked: true},
		{Path: "staged", Status: StatusAdded, Added: 1},
	}
	if got := listWorkingChanges(t); !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestListWorkingChangesOutsideRepository(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, err := ListWorkingChanges(t.Context()); !errors.Is(err, ErrOutsideRepository) {
		t.Fatal(err)
	}
}

func TestListWorkingChangesKeepsStagedEditsCancelledByTheWorktree(t *testing.T) {
	root := seedRepo(t, map[string]string{"f": "A\n", "moved": "one\ntwo\n"})
	put(t, root, "f", "B\n")
	put(t, root, "added", "new\n")
	testkit.Git(t, "add", "f", "added")
	testkit.Git(t, "mv", "moved", "renamed")
	put(t, root, "f", "A\n")
	if err := os.Remove("added"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename("renamed", "moved"); err != nil {
		t.Fatal(err)
	}

	want := []ChangedFile{
		{Path: "added", Status: StatusAdded},
		{Path: "f", Status: StatusModified},
		{Path: "renamed", OldPath: "moved", Status: StatusRenamed},
	}
	if got := listWorkingChanges(t); !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

type expiringContext struct {
	context.Context
	allowed, calls int
}

func (c *expiringContext) Err() error {
	c.calls++
	if c.calls > c.allowed {
		return context.Canceled
	}
	return nil
}

func TestListChangesStopsBetweenUntrackedFiles(t *testing.T) {
	root := seedRepo(t, nil)
	testkit.Git(t, "branch", "dev")
	put(t, root, "a", "a\n")
	base := resolve(t, "dev")
	single := &expiringContext{Context: context.Background(), allowed: 1000}
	if _, err := ListChanges(single, base); err != nil {
		t.Fatal(err)
	}
	put(t, root, "b", "b\n")
	put(t, root, "c", "c\n")

	list, err := ListChanges(&expiringContext{Context: context.Background(), allowed: single.calls}, base)
	if !errors.Is(err, context.Canceled) || list != nil {
		t.Fatalf("list = %+v, err = %v", list, err)
	}
}

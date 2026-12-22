package changes

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDiffFromReportsStatusCommitsAndDiff(t *testing.T) {
	initRepo(t)
	writePath(t, "shared.txt", "initial\n")
	writePath(t, "deleted.txt", "before deletion\n")
	runGit(t, "add", ".")
	runGit(t, "commit", "-m", "baseline commit")

	baseHead, err := Head(t.Context())
	if err != nil || baseHead == "" {
		t.Fatalf("Head() = %q, %v", baseHead, err)
	}

	writePath(t, "shared.txt", "committed change\n")
	runGit(t, "commit", "-am", "turn commit")
	writePath(t, "shared.txt", "working tree change\n")
	writePath(t, "new file.txt", "untracked content\n")
	if err := os.Remove("deleted.txt"); err != nil {
		t.Fatal(err)
	}

	status, err := Status(t.Context())
	if err != nil || !strings.Contains(status, "shared.txt") || !strings.Contains(status, "new file.txt") || !strings.Contains(status, "deleted.txt") {
		t.Fatalf("Status() = %q, %v", status, err)
	}

	output, err := DiffFrom(t.Context(), baseHead)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Status",
		"new file.txt",
		"Commits",
		"turn commit",
		"Diff",
		"-initial",
		"+working tree change",
		"-before deletion",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("DiffFrom missing %q:\n%s", want, output)
		}
	}
	if strings.Contains(output, "baseline commit") {
		t.Errorf("DiffFrom included baseline commit:\n%s", output)
	}
}

func TestDiffBeforeFirstCommit(t *testing.T) {
	initRepo(t)
	baseHead, err := Head(t.Context())
	if err != nil || baseHead != "" {
		t.Fatalf("unborn Head() = %q, %v", baseHead, err)
	}
	empty, err := DiffFrom(t.Context(), "")
	if err != nil || empty != "" {
		t.Fatalf("empty DiffFrom = %q, %v", empty, err)
	}
	writePath(t, "first.txt", "hello\n")
	runGit(t, "add", "first.txt")
	staged, err := DiffFrom(t.Context(), "")
	if err != nil || !strings.Contains(staged, "Status") || !strings.Contains(staged, "+hello") {
		t.Fatalf("staged DiffFrom = %q, %v", staged, err)
	}
	runGit(t, "commit", "-m", "first commit")
	committed, err := DiffFrom(t.Context(), "")
	if err != nil || !strings.Contains(committed, "first commit") {
		t.Fatalf("committed DiffFrom = %q, %v", committed, err)
	}
}

func TestDiffIncludesUntrackedContent(t *testing.T) {
	initRepo(t)
	writePath(t, ".gitignore", "ignored.txt\n")
	runGit(t, "add", ".")
	runGit(t, "commit", "-m", "baseline")
	baseHead, err := Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("sub", 0700); err != nil {
		t.Fatal(err)
	}
	writePath(t, "sub/new file.txt", "first\nsecond")
	writePath(t, "empty.txt", "")
	writePath(t, "ignored.txt", "hidden content\n")
	writePath(t, "image.bin", "binary\x00content")
	writePath(t, "large.txt", strings.Repeat("large content\n", maxUntrackedFile/10))
	t.Chdir("sub")
	for _, base := range []string{baseHead, ""} {
		output, err := DiffFrom(t.Context(), base)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"diff --git a/sub/new file.txt b/sub/new file.txt\nnew file\n--- /dev/null\n+++ b/sub/new file.txt\n@@ -0,0 +1,2 @@\n+first\n+second\n\\ No newline at end of file",
			"diff --git a/empty.txt b/empty.txt",
			"image.bin (binary, 14 bytes)",
			"large.txt (too large, ",
		} {
			if !strings.Contains(output, want) {
				t.Errorf("missing %q:\n%.2000s", want, output)
			}
		}
		for _, unwanted := range []string{"hidden content", "large content", "\x00"} {
			if strings.Contains(output, unwanted) {
				t.Errorf("included %q", unwanted)
			}
		}
	}
}

func TestOutsideRepository(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, err := Root(t.Context()); !errors.Is(err, ErrOutsideRepository) {
		t.Fatalf("Root err = %v", err)
	}
	if _, err := Head(t.Context()); !errors.Is(err, ErrOutsideRepository) {
		t.Fatalf("Head err = %v", err)
	}
	if _, err := Status(t.Context()); !errors.Is(err, ErrOutsideRepository) {
		t.Fatalf("Status err = %v", err)
	}
	if _, err := DiffFrom(t.Context(), ""); !errors.Is(err, ErrOutsideRepository) {
		t.Fatalf("DiffFrom err = %v", err)
	}
}

func TestContains(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	t.Chdir(root)
	writePath(t, "inside.txt", "ok\n")
	if !Contains(root, "inside.txt") {
		t.Fatal("expected relative in-repo file to be contained")
	}
	if !Contains(root, filepath.Join(root, "inside.txt")) {
		t.Fatal("expected absolute in-repo file to be contained")
	}
	if !Contains(root, filepath.Join(root, "missing", "dir", "file.txt")) {
		t.Fatal("expected missing-leaf path inside root to be contained")
	}
	if Contains(root, "") {
		t.Fatal("expected empty path to be rejected")
	}
	if Contains(root, filepath.Join(outside, "escape.txt")) {
		t.Fatal("expected outside path to be rejected")
	}
	if Contains(root, filepath.Join("..", "escape.txt")) {
		t.Fatal("expected parent-relative escape to be rejected")
	}
	t.Run("symlink escape", func(t *testing.T) {
		link := filepath.Join(root, "link-out")
		if err := os.Symlink(outside, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if Contains(root, filepath.Join(link, "file.txt")) {
			t.Fatal("expected symlink escape to be rejected")
		}
	})
	t.Run("broken symlink", func(t *testing.T) {
		broken := filepath.Join(root, "broken-link")
		if err := os.Symlink(filepath.Join(outside, "nonexistent"), broken); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if Contains(root, broken) {
			t.Fatal("expected broken symlink to be rejected")
		}
	})
	if runtime.GOOS == "windows" {
		junction := filepath.Join(root, "junction")
		if err := exec.Command("cmd", "/c", "mklink", "/J", junction, outside).Run(); err != nil {
			t.Fatal(err)
		}
		if Contains(root, filepath.Join(junction, "file.txt")) {
			t.Fatal("expected Windows junction escape to be rejected")
		}
	}
}

func TestBranch(t *testing.T) {
	t.Run("outside repository", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if got := Branch(t.Context()); got != "" {
			t.Fatalf("Branch() outside repo = %q, want empty", got)
		}
	})

	t.Run("normal branch and detached head", func(t *testing.T) {
		initRepo(t)
		initial := Branch(t.Context())
		if initial == "" || strings.HasPrefix(initial, "@") {
			t.Fatalf("unborn Branch() = %q, want branch name", initial)
		}
		writePath(t, "file.txt", "hello\n")
		runGit(t, "add", "file.txt")
		runGit(t, "commit", "-m", "initial")

		runGit(t, "checkout", "-b", "feat/header-branch")
		if got := Branch(t.Context()); got != "feat/header-branch" {
			t.Fatalf("Branch() = %q, want feat/header-branch", got)
		}

		head, err := Head(t.Context())
		if err != nil || head == "" {
			t.Fatalf("Head() = %q, %v", head, err)
		}
		runGit(t, "checkout", "--detach", "HEAD")
		got := Branch(t.Context())
		if !strings.HasPrefix(got, "@") || !strings.HasPrefix(head, got[1:]) {
			t.Fatalf("detached Branch() = %q, want prefix @ matching head %q", got, head)
		}
	})
}

func initRepo(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	runGit(t, "init")
}

func runGit(t *testing.T, args ...string) string {
	t.Helper()
	opts := []string{"-c", "user.name=Relay Test", "-c", "user.email=relay@example.invalid", "-c", "commit.gpgsign=false"}
	cmd := exec.CommandContext(t.Context(), "git", append(opts, args...)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return string(output)
}

func writePath(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestTreeSHAKeepsIndexAndHead(t *testing.T) {
	initRepo(t)
	if _, err := TreeSHA(t.Context()); err != nil {
		t.Fatalf("unborn HEAD: %v", err)
	}
	writePath(t, "tracked.txt", "one\n")
	runGit(t, "add", ".")
	runGit(t, "commit", "-m", "baseline")
	writePath(t, "tracked.txt", "two\n")
	writePath(t, "new.txt", "new\n")
	state := func() string { return runGit(t, "status", "--short") + runGit(t, "rev-parse", "HEAD") }
	before := state()
	first, err := TreeSHA(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	writePath(t, "tracked.txt", "six\n")
	second, err := TreeSHA(t.Context())
	if err != nil || second == first {
		t.Fatalf("edit to a dirty file undetected: %s %s %v", first, second, err)
	}
	if after := state(); after != before {
		t.Fatalf("repository mutated: %q -> %q", before, after)
	}
}

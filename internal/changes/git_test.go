package changes

import (
	"errors"
	"os"
	"os/exec"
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

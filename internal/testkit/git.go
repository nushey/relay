package testkit

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"testing"
)

func RunGit(ctx context.Context, args ...string) (string, error) {
	opts := []string{"-c", "user.name=Relay Test", "-c", "user.email=relay@example.invalid", "-c", "commit.gpgsign=false"}
	if runtime.GOOS == "windows" {
		opts = append(opts, "-c", "core.longpaths=true")
	}
	output, err := exec.CommandContext(ctx, "git", append(opts, args...)...).CombinedOutput()
	if err != nil {
		return string(output), fmt.Errorf("git %v: %w\n%s", args, err, output)
	}
	return string(output), nil
}

func Git(t testing.TB, args ...string) string {
	t.Helper()
	output, err := RunGit(t.Context(), args...)
	if err != nil {
		t.Fatal(err)
	}
	return output
}

func InitRepo(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	Git(t, "init", dir)
	Git(t, "-C", dir, "config", "core.autocrlf", "false")
	return dir
}

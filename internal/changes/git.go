package changes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var ErrOutsideRepository = errors.New("outside a Git repository")

func Root(ctx context.Context) (string, error) {
	root, err := git(ctx, "", "rev-parse", "--show-toplevel")
	if err == nil {
		return strings.TrimRight(root, "\r\n"), nil
	}
	if ctx.Err() != nil || os.Getenv("GIT_DIR") != "" {
		return "", err
	}
	dir, cwdErr := os.Getwd()
	if cwdErr != nil {
		return "", cwdErr
	}
	for {
		if _, statErr := os.Lstat(filepath.Join(dir, ".git")); !errors.Is(statErr, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrOutsideRepository
		}
		dir = parent
	}
}

func Head(ctx context.Context) (string, error) {
	root, err := Root(ctx)
	if err != nil {
		return "", err
	}
	out, err := git(ctx, root, "rev-parse", "--verify", "--quiet", "HEAD")
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func Status(ctx context.Context) (string, error) {
	root, err := Root(ctx)
	if err != nil {
		return "", err
	}
	out, err := git(ctx, root, "status", "--short")
	if err != nil {
		return "", err
	}
	return strings.TrimRight(out, "\r\n"), nil
}

func DiffFrom(ctx context.Context, baseHead string) (string, error) {
	root, err := Root(ctx)
	if err != nil {
		return "", err
	}
	status, err := git(ctx, root, "status", "--short")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	section(&b, "Status", strings.TrimRight(status, "\r\n"))

	headOut, headErr := git(ctx, root, "rev-parse", "--verify", "--quiet", "HEAD")
	var exit *exec.ExitError
	if headErr != nil && (!errors.As(headErr, &exit) || exit.ExitCode() != 1) {
		return "", headErr
	}
	head := strings.TrimSpace(headOut)

	if baseHead != "" && head != "" && head != baseHead {
		log, err := git(ctx, root, "log", "--oneline", baseHead+"..HEAD")
		if err != nil {
			return "", err
		}
		section(&b, "Commits", strings.TrimRight(log, "\r\n"))
	} else if baseHead == "" && head != "" {
		log, err := git(ctx, root, "log", "--oneline")
		if err != nil {
			return "", err
		}
		section(&b, "Commits", strings.TrimRight(log, "\r\n"))
	}

	if baseHead != "" {
		diff, err := git(ctx, root, "diff", "--no-color", baseHead)
		if err != nil {
			return "", err
		}
		section(&b, "Diff", strings.TrimRight(diff, "\r\n"))
	} else {
		diff, err := git(ctx, root, "diff", "--no-color")
		if err != nil {
			return "", err
		}
		section(&b, "Diff", strings.TrimRight(diff, "\r\n"))
		staged, err := git(ctx, root, "diff", "--no-color", "--cached")
		if err != nil {
			return "", err
		}
		section(&b, "Staged", strings.TrimRight(staged, "\r\n"))
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		detail := err.Error()
		if exit, ok := err.(*exec.ExitError); ok && len(exit.Stderr) != 0 {
			detail = strings.TrimSpace(string(exit.Stderr))
		}
		return "", fmt.Errorf("git %s: %s: %w", args[0], detail, err)
	}
	return string(out), nil
}

func section(b *strings.Builder, title, value string) {
	if value != "" {
		fmt.Fprintln(b, title)
		fmt.Fprintln(b, value)
		fmt.Fprintln(b)
	}
}

package changes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	maxUntrackedFile  = 256 << 10
	maxUntrackedTotal = 1 << 20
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
	return headAt(ctx, root)
}

func Branch(ctx context.Context) string {
	root, err := Root(ctx)
	if err != nil {
		return ""
	}
	if out, err := git(ctx, root, "symbolic-ref", "--short", "-q", "HEAD"); err == nil {
		return strings.TrimSpace(out)
	}
	if out, err := git(ctx, root, "rev-parse", "--short", "HEAD"); err == nil {
		if sha := strings.TrimSpace(out); sha != "" {
			return "@" + sha
		}
	}
	return ""
}

func headAt(ctx context.Context, root string) (string, error) {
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
	return statusAt(ctx, root)
}

func statusAt(ctx context.Context, root string) (string, error) {
	out, err := git(ctx, root, "status", "--short")
	if err != nil {
		return "", err
	}
	return strings.TrimRight(out, "\r\n"), nil
}

// Contains reports whether path resolves within root; relative paths resolve against cwd.
func Contains(root, path string) bool {
	if path == "" {
		return false
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	rootResolved, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return false
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return false
	}
	missing := ""
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			path = filepath.Join(resolved, missing)
			break
		}
		if _, linkErr := os.Lstat(path); linkErr == nil || !errors.Is(err, os.ErrNotExist) || filepath.Dir(path) == path {
			return false
		}
		path, missing = filepath.Dir(path), filepath.Join(filepath.Base(path), missing)
	}
	relative, err := filepath.Rel(rootResolved, path)
	if err != nil || !filepath.IsLocal(relative) {
		return false
	}
	for ; relative != "."; relative = filepath.Dir(relative) {
		if info, err := os.Lstat(filepath.Join(rootResolved, relative)); err == nil && info.Mode()&os.ModeIrregular != 0 {
			return false
		}
	}
	return true
}

func TreeSHA(ctx context.Context) (string, error) {
	root, err := Root(ctx)
	if err != nil {
		return "", err
	}
	return writeTree(ctx, root)
}

func writeTree(ctx context.Context, root string) (string, error) {
	out, err := git(ctx, root, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", err
	}
	index := strings.TrimRight(out, "\r\n")
	if !filepath.IsAbs(index) {
		index = filepath.Join(root, index)
	}
	env, cleanup, err := tempIndex(index)
	if err != nil {
		return "", err
	}
	defer cleanup()
	if err := addAll(ctx, root, env); err != nil {
		return "", err
	}
	tree, err := gitEnv(ctx, root, env, "write-tree")
	return strings.TrimSpace(tree), err
}

func tempIndex(index string) ([]string, func(), error) {
	dir, err := os.MkdirTemp("", "relay-index-")
	if err != nil {
		return nil, nil, err
	}
	temp := filepath.Join(dir, "index")
	if err := copyIndex(index, temp); err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	return []string{"GIT_INDEX_FILE=" + temp}, func() { os.RemoveAll(dir) }, nil
}

func addAll(ctx context.Context, root string, env []string) error {
	_, err := gitEnv(ctx, root, append([]string{"LC_ALL=C"}, env...), "-c", "core.safecrlf=false", "-c", "advice.addEmbeddedRepo=false", "add", "-A")
	if err != nil && strings.Contains(err.Error(), "does not have a commit checked out") {
		return fmt.Errorf("%w: %w", ErrNestedRepository, err)
	}
	return err
}

func copyIndex(from, to string) error {
	info, err := os.Stat(from)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, data, 0600); err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

func DiffFrom(ctx context.Context, baseHead string) (string, error) {
	root, err := Root(ctx)
	if err != nil {
		return "", err
	}
	status, err := statusAt(ctx, root)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	section(&b, "Status", status)

	head, err := headAt(ctx, root)
	if err != nil {
		return "", err
	}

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
	files, err := git(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	section(&b, "Untracked", untracked(root, files))
	return strings.TrimRight(b.String(), "\n"), nil
}

func untracked(root, files string) string {
	var entries []string
	total := 0
	for _, name := range strings.Split(strings.TrimRight(files, "\x00"), "\x00") {
		if name == "" {
			continue
		}
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			entries = append(entries, name+" (not a readable file)")
			continue
		}
		if info.Size() > maxUntrackedFile || total+int(info.Size()) > maxUntrackedTotal {
			entries = append(entries, fmt.Sprintf("%s (too large, %d bytes)", name, info.Size()))
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			entries = append(entries, name+" (not a readable file)")
			continue
		}
		if bytes.IndexByte(data, 0) >= 0 {
			entries = append(entries, fmt.Sprintf("%s (binary, %d bytes)", name, len(data)))
			continue
		}
		total += len(data)
		entries = append(entries, newFile(name, string(data)))
	}
	return strings.Join(entries, "\n")
}

func newFile(name, content string) string {
	header := fmt.Sprintf("diff --git a/%s b/%s\nnew file", name, name)
	if content == "" {
		return header
	}
	body, terminated := strings.CutSuffix(content, "\n")
	lines := strings.Split(body, "\n")
	text := fmt.Sprintf("%s\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n+%s", header, name, len(lines), strings.Join(lines, "\n+"))
	if !terminated {
		text += "\n\\ No newline at end of file"
	}
	return text
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	return gitEnv(ctx, dir, nil, args...)
}

func gitEnv(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	return gitRun(ctx, dir, env, nil, args...)
}

func gitRun(ctx context.Context, dir string, env []string, stdin []byte, args ...string) (string, error) {
	options := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false"}
	if runtime.GOOS == "windows" {
		options = append(options, "-c", "core.longpaths=true")
	}
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_OPTIONAL_LOCKS=0"), env...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		detail := err.Error()
		if exit, ok := err.(*exec.ExitError); ok && len(exit.Stderr) != 0 {
			detail = strings.TrimSpace(string(exit.Stderr))
		}
		name := args[0]
		for i := 0; i+2 < len(args) && args[i] == "-c"; i += 2 {
			name = args[i+2]
		}
		return string(out), fmt.Errorf("git %s: %s: %w", name, detail, err)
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

func splitNUL(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

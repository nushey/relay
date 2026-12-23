package changes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

func under(name string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool {
		return name == dir || strings.HasPrefix(name, dir+"/")
	})
}

func copyIncluded(ctx context.Context, root, dir string, shared []string) error {
	if _, err := os.Lstat(filepath.Join(root, ".worktreeinclude")); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	ignored, err := git(ctx, root, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil {
		return err
	}
	included, err := git(ctx, root, "ls-files", "--others", "--ignored", "--exclude-from=.worktreeinclude", "-z")
	if err != nil {
		return err
	}
	wanted := map[string]bool{}
	for _, name := range splitNUL(included) {
		wanted[name] = true
	}
	entries, total := 0, int64(0)
	for _, name := range splitNUL(ignored) {
		if !wanted[name] || strings.HasSuffix(name, "/") || under(name, shared) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entries++; entries > maxIncludeEntries {
			return fmt.Errorf(".worktreeinclude matches more than %d entries", maxIncludeEntries)
		}
		source, target := filepath.Join(root, name), filepath.Join(dir, name)
		if !filepath.IsLocal(name) || !Contains(root, source) || !Contains(dir, target) {
			return fmt.Errorf(".worktreeinclude entry %q escapes the repository", name)
		}
		written, err := copyFile(source, target, maxIncludeBytes-total)
		if err != nil {
			return fmt.Errorf("copy %q into worktree: %w", name, err)
		}
		total += written
	}
	return nil
}

func copyFile(source, target string, limit int64) (int64, error) {
	info, err := os.Stat(source)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, errors.New("not a regular file")
	}
	if info.Size() > limit {
		return 0, fmt.Errorf(".worktreeinclude matches exceed %d bytes", maxIncludeBytes)
	}
	in, err := os.Open(source)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return 0, err
	}
	written, err := io.Copy(out, in)
	return written, errors.Join(err, out.Chmod(info.Mode().Perm()), out.Close())
}

func linkShared(ctx context.Context, root, dir string, shared []string) ([]string, error) {
	var warnings, links []string
	for _, name := range shared {
		local := filepath.FromSlash(name)
		source, target := filepath.Join(root, local), filepath.Join(dir, local)
		if name == "." || !filepath.IsLocal(local) || strings.EqualFold(strings.Split(name, "/")[0], ".git") || !Contains(root, source) {
			return warnings, fmt.Errorf("shared directory %q is outside the repository", name)
		}
		info, err := os.Stat(source)
		if errors.Is(err, os.ErrNotExist) {
			warnings = append(warnings, fmt.Sprintf("shared directory %q does not exist; skipped", name))
			continue
		}
		if err != nil {
			return warnings, err
		}
		if !info.IsDir() {
			return warnings, fmt.Errorf("shared directory %q is not a directory", name)
		}
		if _, err := git(ctx, root, "check-ignore", "-q", "--", name); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 1 {
				return warnings, fmt.Errorf("shared directory %q is not gitignored", name)
			}
			return warnings, err
		}
		if !Contains(dir, target) {
			return warnings, fmt.Errorf("shared directory %q overlaps another link", name)
		}
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			return warnings, fmt.Errorf("shared directory %q already exists in the worktree", name)
		}
		links = append(links, name)
		if err := writeLinks(dir, links); err != nil {
			return warnings, err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return warnings, err
		}
		if err := linkDir(source, target); err != nil {
			return warnings, fmt.Errorf("link shared directory %q: %w", name, err)
		}
	}
	return warnings, nil
}

func writeLinks(dir string, links []string) error {
	data, err := json.Marshal(links)
	if err != nil {
		return err
	}
	temp := dir + linksSuffix + ".tmp"
	if err := os.WriteFile(temp, data, 0600); err != nil {
		return err
	}
	return os.Rename(temp, dir+linksSuffix)
}

func unlinkShared(dir string) error {
	data, err := os.ReadFile(dir + linksSuffix)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var links []string
	if err := json.Unmarshal(data, &links); err != nil {
		return fmt.Errorf("parse %s: %w", dir+linksSuffix, err)
	}
	for _, name := range links {
		local := filepath.FromSlash(name)
		if !filepath.IsLocal(local) {
			return fmt.Errorf("invalid link %q in %s", name, dir+linksSuffix)
		}
		link := filepath.Join(dir, local)
		if !Contains(dir, filepath.Dir(link)) {
			continue
		}
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
			continue
		}
		if err := os.Remove(link); err != nil {
			return fmt.Errorf("unlink %s: %w", link, err)
		}
	}
	return nil
}

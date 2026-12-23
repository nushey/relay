package changes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func CheckMergeTreeSupport(ctx context.Context) error {
	out, err := git(ctx, "", "version")
	if err != nil {
		return err
	}
	return mergeTreeSupported(out)
}

func mergeTreeSupported(version string) error {
	var major, minor int
	if _, err := fmt.Sscanf(version, "git version %d.%d", &major, &minor); err != nil {
		return fmt.Errorf("unrecognized Git version %q: %w", strings.TrimSpace(version), err)
	}
	if major < 2 || major == 2 && minor < 38 {
		return fmt.Errorf("parallel writers require Git 2.38 or newer, found %d.%d; upgrade Git", major, minor)
	}
	return nil
}

func MergeCommits(ctx context.Context, root, baseCommit, currentCommit, workerCommit string) (string, []string, error) {
	out, err := git(ctx, root, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", currentCommit, workerCommit)
	records := splitNUL(out)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && len(records) > 1 {
			return "", records[1:], nil
		}
		return "", nil, err
	}
	if len(records) == 0 {
		return "", nil, errors.New("git merge-tree returned no tree")
	}
	merged, err := commitTree(ctx, root, nil, records[0], baseCommit)
	return merged, nil, err
}

func treePaths(ctx context.Context, root, commit string) ([]string, error) {
	out, err := git(ctx, root, "ls-tree", "-r", "-z", "--name-only", "--full-tree", commit)
	return splitNUL(out), err
}

func foldedPaths(paths []string) map[string][]string {
	folded := map[string][]string{}
	for _, name := range paths {
		for ; name != "."; name = path.Dir(name) {
			key := strings.ToLower(strings.ToUpper(name))
			if !slices.Contains(folded[key], name) {
				folded[key] = append(folded[key], name)
			}
		}
	}
	return folded
}

func caseCollision(from, to []string) error {
	before := foldedPaths(from)
	for key, names := range foldedPaths(to) {
		if len(names) < 2 {
			continue
		}
		if slices.ContainsFunc(names, func(name string) bool { return !slices.Contains(before[key], name) }) {
			slices.Sort(names)
			return fmt.Errorf("%w: %s", ErrCaseCollision, strings.Join(names, ", "))
		}
	}
	return nil
}

func CheckCaseCollision(ctx context.Context, root, fromCommit, toCommit string) error {
	insensitive, err := git(ctx, root, "config", "--bool", "core.ignorecase")
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return err
	}
	if strings.TrimSpace(insensitive) != "true" {
		return nil
	}
	from, err := treePaths(ctx, root, fromCommit)
	if err != nil {
		return err
	}
	to, err := treePaths(ctx, root, toCommit)
	if err != nil {
		return err
	}
	return caseCollision(from, to)
}

func ApplyTreeDelta(ctx context.Context, root, fromCommit, toCommit string) error {
	if err := CheckCaseCollision(ctx, root, fromCommit, toCommit); err != nil {
		return err
	}
	current, err := writeTree(ctx, root)
	if err != nil {
		return err
	}
	expected, err := git(ctx, root, "rev-parse", "--verify", fromCommit+"^{tree}")
	if err != nil {
		return err
	}
	if current != strings.TrimSpace(expected) {
		return ErrTreeChanged
	}
	patch, err := git(ctx, root, patchArgs(fromCommit, toCommit)...)
	if err != nil || patch == "" {
		return err
	}
	names, err := git(ctx, root, "diff-tree", "-r", "-z", "--no-renames", "--name-only", fromCommit, toCommit)
	if err != nil {
		return err
	}
	if _, err := gitRun(ctx, root, nil, []byte(patch), "apply", "--check", "--whitespace=nowarn"); err != nil {
		return err
	}
	backup, err := backupPaths(root, splitNUL(names))
	if err != nil {
		return err
	}
	if _, err := gitRun(ctx, root, nil, []byte(patch), "apply", "--whitespace=nowarn"); err != nil {
		return errors.Join(err, backup.restore())
	}
	return nil
}

type savedPath struct {
	name string
	mode os.FileMode
	data []byte
	link string
}

type pathBackup struct {
	root   string
	paths  []savedPath
	absent []string
}

func readPath(root, name string) (savedPath, error) {
	saved := savedPath{name: name}
	full := filepath.Join(root, name)
	info, err := os.Lstat(full)
	if err != nil {
		return saved, err
	}
	saved.mode = info.Mode()
	switch {
	case saved.mode&os.ModeSymlink != 0:
		saved.link, err = os.Readlink(full)
	case saved.mode.IsRegular():
		saved.data, err = os.ReadFile(full)
	}
	return saved, err
}

func backupPaths(root string, names []string) (pathBackup, error) {
	backup := pathBackup{root: root}
	for _, name := range names {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if _, err := os.Lstat(filepath.Join(root, parent)); err != nil && !slices.Contains(backup.absent, parent) {
				backup.absent = append(backup.absent, parent)
			}
		}
		saved, err := readPath(root, name)
		if err != nil {
			if _, statErr := os.Lstat(filepath.Join(root, name)); statErr == nil {
				return backup, err
			}
			backup.absent = append(backup.absent, name)
			continue
		}
		backup.paths = append(backup.paths, saved)
	}
	return backup, nil
}

func (b pathBackup) restore() error {
	var failures []error
	slices.Sort(b.absent)
	for _, name := range slices.Backward(b.absent) {
		full := filepath.Join(b.root, name)
		if _, err := os.Lstat(full); err != nil {
			continue
		}
		if err := os.Remove(full); err != nil {
			failures = append(failures, fmt.Errorf("roll back %s: %w", name, err))
		}
	}
	for _, saved := range b.paths {
		if err := saved.restore(b.root); err != nil {
			failures = append(failures, fmt.Errorf("roll back %s: %w", saved.name, err))
		}
	}
	return errors.Join(failures...)
}

func (s savedPath) restore(root string) error {
	if s.mode.IsDir() {
		return nil
	}
	current, err := readPath(root, s.name)
	if err == nil && current.mode == s.mode && current.link == s.link && bytes.Equal(current.data, s.data) {
		return nil
	}
	full := filepath.Join(root, s.name)
	if err == nil {
		if err := os.Remove(full); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		return err
	}
	if s.mode&os.ModeSymlink != 0 {
		return os.Symlink(s.link, full)
	}
	if err := os.WriteFile(full, s.data, s.mode.Perm()); err != nil {
		return err
	}
	return os.Chmod(full, s.mode.Perm())
}

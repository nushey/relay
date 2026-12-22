package changes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

var (
	ErrUnmergedIndex    = errors.New("unresolved merge conflicts in the index")
	ErrNestedRepository = errors.New("nested Git repository without a commit")
	ErrTreeChanged      = errors.New("working tree changed since it was snapshotted")
	ErrCaseCollision    = errors.New("file names differ only in case")

	maxIncludeEntries       = 50_000
	maxIncludeBytes   int64 = 2 << 30
)

const (
	gitlinkMode = "160000"
	linksSuffix = ".links.json"
	keepSuffix  = ".keep"
)

type Commit struct {
	SHA  string
	Tree string
}

type WorktreeConfig struct {
	SharedDirs []string `json:"shared_dirs"`
	Setup      string   `json:"setup"`
}

type Worktree struct {
	Dir        string
	GitDir     string
	BaseSHA    string
	SharedDirs []string
}

type CaptureResult struct {
	CommitSHA string
	TreeSHA   string
	Changed   bool
	Diff      string
	Patch     []byte
	Blocked   string
}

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

func Snapshot(ctx context.Context, root, parentSHA string) (Commit, error) {
	unmerged, err := git(ctx, root, "ls-files", "--unmerged")
	if err != nil {
		return Commit{}, err
	}
	if unmerged != "" {
		return Commit{}, ErrUnmergedIndex
	}
	tree, err := writeTree(ctx, root)
	if err != nil {
		return Commit{}, err
	}
	if parentSHA == "" {
		if parentSHA, err = headAt(ctx, root); err != nil {
			return Commit{}, err
		}
	}
	sha, err := commitTree(ctx, root, nil, tree, parentSHA)
	return Commit{SHA: sha, Tree: tree}, err
}

func commitTree(ctx context.Context, dir string, env []string, tree, parent string) (string, error) {
	args := []string{"-c", "commit.gpgsign=false", "commit-tree", tree, "-m", "relay snapshot"}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	env = append([]string{
		"GIT_AUTHOR_NAME=Relay", "GIT_AUTHOR_EMAIL=relay@localhost",
		"GIT_COMMITTER_NAME=Relay", "GIT_COMMITTER_EMAIL=relay@localhost",
	}, env...)
	out, err := gitEnv(ctx, dir, env, args...)
	return strings.TrimSpace(out), err
}

func LoadWorktreeConfig(root string) (WorktreeConfig, string, error) {
	data, err := os.ReadFile(filepath.Join(root, ".relay", "worktree.json"))
	if errors.Is(err, os.ErrNotExist) {
		return WorktreeConfig{}, "", nil
	}
	if err != nil {
		return WorktreeConfig{}, "", err
	}
	var cfg WorktreeConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return WorktreeConfig{}, "", fmt.Errorf("parse .relay/worktree.json: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return WorktreeConfig{}, "", errors.New("parse .relay/worktree.json: unexpected content after the configuration object")
	}
	sum := sha256.Sum256(data)
	return cfg, hex.EncodeToString(sum[:]), nil
}

func PrepareWorktree(ctx context.Context, root, baseSHA, dir string, cfg WorktreeConfig) (wt Worktree, warnings []string, err error) {
	dir, err = filepath.Abs(dir)
	if err != nil {
		return Worktree{}, nil, err
	}
	if _, statErr := os.Lstat(dir); !errors.Is(statErr, os.ErrNotExist) {
		return Worktree{}, nil, fmt.Errorf("worktree path %s already exists", dir)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, RemoveWorktree(context.WithoutCancel(ctx), root, dir))
			wt, warnings = Worktree{}, nil
		}
	}()
	if _, err := git(ctx, root, "worktree", "add", "--detach", dir, baseSHA); err != nil {
		return Worktree{}, nil, err
	}
	gitDir, err := worktreeGitDir(dir)
	if err != nil {
		return Worktree{}, nil, err
	}
	wt = Worktree{Dir: dir, GitDir: gitDir, BaseSHA: baseSHA}
	for _, entry := range cfg.SharedDirs {
		shared := path.Clean(filepath.ToSlash(entry))
		if !slices.Contains(wt.SharedDirs, shared) {
			wt.SharedDirs = append(wt.SharedDirs, shared)
		}
	}
	if err := copyIncluded(ctx, root, dir, wt.SharedDirs); err != nil {
		return wt, nil, err
	}
	warnings, err = linkShared(ctx, root, dir, wt.SharedDirs)
	return wt, warnings, err
}

func worktreeGitDir(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return "", err
	}
	gitDir, found := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "gitdir: ")
	if !found {
		return "", fmt.Errorf("%s is not a linked worktree", dir)
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	return gitDir, nil
}

func splitNUL(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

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

func CaptureCommit(ctx context.Context, wt Worktree) (CaptureResult, error) {
	env, cleanup, err := tempIndex(filepath.Join(wt.GitDir, "index"))
	if err != nil {
		return CaptureResult{}, err
	}
	defer cleanup()
	env = append(env, "GIT_DIR="+wt.GitDir, "GIT_WORK_TREE="+wt.Dir)
	run := func(stdin []byte, args ...string) (string, error) {
		return gitRun(ctx, wt.Dir, env, stdin, args...)
	}
	unmerged, err := run(nil, "ls-files", "--unmerged")
	if err != nil {
		return CaptureResult{}, err
	}
	var result CaptureResult
	if unmerged != "" {
		result.Blocked = ErrUnmergedIndex.Error()
	}
	if err := addAll(ctx, wt.Dir, env); errors.Is(err, ErrNestedRepository) {
		return CaptureResult{Changed: true, Blocked: err.Error()}, nil
	} else if err != nil {
		return CaptureResult{}, err
	}
	if err := restoreShared(run, wt); err != nil {
		return CaptureResult{}, err
	}
	tree, err := run(nil, "write-tree")
	if err != nil {
		return CaptureResult{}, err
	}
	result.TreeSHA = strings.TrimSpace(tree)
	if result.CommitSHA, err = commitTree(ctx, wt.Dir, env, result.TreeSHA, wt.BaseSHA); err != nil {
		return CaptureResult{}, err
	}
	raw, err := run(nil, "diff-tree", "-r", "-z", "--no-renames", wt.BaseSHA, result.CommitSHA)
	if err != nil {
		return CaptureResult{}, err
	}
	records := splitNUL(raw)
	result.Changed = len(records) > 0
	for i := 0; i+1 < len(records); i += 2 {
		modes := strings.Fields(strings.TrimPrefix(records[i], ":"))
		if modes[0] == gitlinkMode || modes[1] == gitlinkMode || records[i+1] == ".gitmodules" {
			result.Blocked = "submodule or nested repository changed: " + records[i+1]
		}
	}
	if result.Blocked == "" {
		if result.Blocked, err = dirtySubmodule(ctx, run, wt.Dir); err != nil {
			return CaptureResult{}, err
		}
	}
	if result.Diff, err = run(nil, "diff-tree", "-p", "--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", wt.BaseSHA, result.CommitSHA); err != nil {
		return CaptureResult{}, err
	}
	patch, err := run(nil, patchArgs(wt.BaseSHA, result.CommitSHA)...)
	result.Patch = []byte(patch)
	return result, err
}

func patchArgs(from, to string) []string {
	return []string{"diff-tree", "-p", "--binary", "--full-index", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", from, to}
}

type gitFunc func(stdin []byte, args ...string) (string, error)

func restoreShared(run gitFunc, wt Worktree) error {
	for _, shared := range wt.SharedDirs {
		if _, err := run(nil, "rm", "-r", "-f", "-q", "--cached", "--ignore-unmatch", "--", ":(top,literal)"+shared); err != nil {
			return err
		}
		base, err := run(nil, "ls-tree", "-r", "-z", "--full-tree", wt.BaseSHA, "--", ":(top,literal)"+shared)
		if err != nil {
			return err
		}
		if base != "" {
			if _, err := run([]byte(base), "update-index", "-z", "--index-info"); err != nil {
				return err
			}
		}
	}
	return nil
}

func dirtySubmodule(ctx context.Context, run gitFunc, dir string) (string, error) {
	staged, err := run(nil, "ls-files", "-s", "-z")
	if err != nil {
		return "", err
	}
	for _, record := range splitNUL(staged) {
		info, name, _ := strings.Cut(record, "\t")
		fields := strings.Fields(info)
		if fields[0] != gitlinkMode {
			continue
		}
		sub := filepath.Join(dir, name)
		entries, err := os.ReadDir(sub)
		if errors.Is(err, os.ErrNotExist) || err == nil && len(entries) == 0 {
			continue
		}
		reason := "submodule contents changed: " + name
		if _, err := os.Lstat(filepath.Join(sub, ".git")); err != nil {
			return reason, nil
		}
		env := []string{"GIT_DIR=" + filepath.Join(sub, ".git"), "GIT_WORK_TREE=" + sub}
		head, err := gitEnv(ctx, sub, env, "rev-parse", "HEAD")
		if err != nil {
			return "", err
		}
		status, err := gitEnv(ctx, sub, env, "status", "--porcelain")
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(head) != fields[1] || status != "" {
			return reason, nil
		}
	}
	return "", nil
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

func RemoveWorktree(ctx context.Context, root, dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && info.IsDir() {
		return fmt.Errorf("refusing to remove %s: not a linked worktree", dir)
	}
	if err := unlinkShared(dir); err != nil {
		return err
	}
	if _, err := git(ctx, root, "worktree", "remove", "--force", dir); err != nil {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		if _, err := git(ctx, root, "worktree", "prune"); err != nil {
			return err
		}
	}
	for _, name := range []string{dir + linksSuffix, dir + linksSuffix + ".tmp", dir + keepSuffix} {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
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

func KeepWorktree(dir string) error {
	return os.WriteFile(dir+keepSuffix, nil, 0600)
}

func PruneWorktrees(ctx context.Context, root, worktreesDir string, keepIDs []string) error {
	entries, err := os.ReadDir(worktreesDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var failures []error
	for _, entry := range entries {
		id, manifest := strings.CutSuffix(strings.TrimSuffix(entry.Name(), ".tmp"), linksSuffix)
		if !manifest && !entry.IsDir() || slices.Contains(keepIDs, id) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(worktreesDir, id+keepSuffix)); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := RemoveWorktree(ctx, root, filepath.Join(worktreesDir, id)); err != nil {
			failures = append(failures, err)
		}
	}
	if _, err := git(ctx, root, "worktree", "prune"); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

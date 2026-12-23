package changes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type CaptureResult struct {
	CommitSHA string
	TreeSHA   string
	Changed   bool
	Diff      string
	Patch     []byte
	Blocked   string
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

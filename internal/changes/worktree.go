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

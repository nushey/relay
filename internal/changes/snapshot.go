package changes

import (
	"context"
	"strings"
)

type Commit struct {
	SHA  string
	Tree string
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

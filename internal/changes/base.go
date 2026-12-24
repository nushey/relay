package changes

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrNoBase      = errors.New("no base branch found")
	ErrInvalidBase = errors.New("invalid base branch")
)

type BaseInfo struct {
	Name      string
	Ref       string
	MergeBase string
	Override  bool
	Unborn    bool
}

func ResolveBase(ctx context.Context, override string) (BaseInfo, error) {
	root, err := Root(ctx)
	if err != nil {
		return BaseInfo{}, err
	}
	head, err := headAt(ctx, root)
	if err != nil {
		return BaseInfo{}, err
	}
	base := BaseInfo{Name: override, Override: override != ""}
	if head == "" {
		base.Unborn = true
		return base, nil
	}
	if base.Override {
		if base.Ref, err = branchRef(ctx, root, override); err != nil {
			return BaseInfo{}, err
		}
	} else {
		if base.Ref, err = defaultRef(ctx, root); err != nil {
			return BaseInfo{}, err
		}
		base.Name = strings.TrimPrefix(base.Ref, "refs/remotes/")
	}
	out, err := git(ctx, root, "merge-base", base.Ref, head)
	if exitedOne(err) {
		return BaseInfo{}, fmt.Errorf("%w: %s shares no history with HEAD", ErrNoBase, base.Name)
	}
	if err != nil {
		return BaseInfo{}, err
	}
	base.MergeBase = strings.TrimSpace(out)
	return base, nil
}

func ValidateBase(ctx context.Context, branch string) (string, error) {
	root, err := Root(ctx)
	if err != nil {
		return "", err
	}
	return branchRef(ctx, root, branch)
}

func branchRef(ctx context.Context, root, branch string) (string, error) {
	for _, prefix := range []string{"refs/heads/", "refs/remotes/"} {
		ref := prefix + branch
		if _, err := git(ctx, root, "show-ref", "--verify", "--quiet", ref); exitedOne(err) {
			continue
		} else if err != nil {
			return "", err
		}
		if ok, err := isCommit(ctx, root, ref); err != nil {
			return "", err
		} else if ok {
			return ref, nil
		}
	}
	return "", fmt.Errorf("%w: %q is not a local or remote branch", ErrInvalidBase, branch)
}

func isCommit(ctx context.Context, root, ref string) (bool, error) {
	_, err := git(ctx, root, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if exitedOne(err) {
		return false, nil
	}
	return err == nil, err
}

func defaultRef(ctx context.Context, root string) (string, error) {
	ref, err := remoteHead(ctx, root, "origin")
	if err != nil || ref != "" {
		return ref, err
	}
	out, err := git(ctx, root, "remote")
	if err != nil {
		return "", err
	}
	if remotes := strings.Fields(out); len(remotes) == 1 {
		if ref, err = remoteHead(ctx, root, remotes[0]); err != nil || ref != "" {
			return ref, err
		}
	}
	return "", ErrNoBase
}

func remoteHead(ctx context.Context, root, remote string) (string, error) {
	out, err := git(ctx, root, "for-each-ref", "--format=%(symref)", "refs/remotes/"+remote+"/HEAD")
	ref := strings.TrimSpace(out)
	if err != nil || ref == "" {
		return "", err
	}
	if ok, err := isCommit(ctx, root, ref); err != nil || !ok {
		return "", err
	}
	return ref, nil
}

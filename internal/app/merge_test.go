package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/testkit"
)

func TestWorktreeParallelWritersMerge(t *testing.T) {
	arrive := barrier(2)
	var workDirs sync.Map
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		workDirs.Store(task, options.WorkDir)
		if options.ReadOnly || filepath.Base(options.WorkDir) != "sub" || options.GrantRoot != filepath.Dir(options.WorkDir) {
			return "", fmt.Errorf("bad options %+v", options)
		}
		if err := arrive(); err != nil {
			return "", err
		}
		root := options.GrantRoot
		if task == "a" {
			return "done", errors.Join(put(root, "base.txt", "a\n"), os.Remove(filepath.Join(root, "gone.txt")))
		}
		return "done", errors.Join(put(root, "new.txt", "new\n"), put(root, "bin.dat", "\x00\x01"))
	}, []string{"a", "b"})
	commitFiles(t, map[string]string{"gone.txt": "gone\n", "sub/keep.txt": "keep\n"})
	head, err := changes.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir("sub")
	r.run(t, "write")
	t.Chdir(root)
	expectFile(t, "base.txt", "a\n")
	expectFile(t, "new.txt", "new\n")
	expectFile(t, "bin.dat", "\x00\x01")
	if _, err := os.Lstat("gone.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted file survived", err)
	}
	a, b := r.job(t, "a"), r.job(t, "b")
	for _, job := range []session.Job{a, b} {
		if job.State != session.StateCompleted || job.WorktreePath != "" {
			t.Fatalf("job = %+v\n%s", job, r.log())
		}
	}
	r.expectPatch(t, a, "gone.txt")
	r.expectPatch(t, b, "GIT binary patch")
	r.expectWorktrees(t, 0)
	if diff := r.conversation.history.Diffs[a.ID]; !strings.Contains(diff, "base.txt") || strings.Contains(diff, "new.txt") {
		t.Fatalf("diff is not isolated: %q", diff)
	}
	if _, err := r.command(t.Context(), "/diff "+b.ID); err != nil || !strings.Contains(r.log(), "new.txt") {
		t.Fatal(err, r.log())
	}
	if after, err := changes.Head(t.Context()); err != nil || after != head {
		t.Fatal("HEAD moved", after, err)
	}
	if len(r.returns) != 1 || strings.Contains(r.returns[0], "Delegation is disabled") {
		t.Fatalf("returns = %q", r.returns)
	}
}

func TestWorktreeConflictIsPreservedAcrossBatches(t *testing.T) {
	var preserved string
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		switch name := taskName(task); name {
		case "a", "b":
			return "done", put(options.WorkDir, "base.txt", name+"\n")
		case "fix":
			data, err := os.ReadFile(filepath.Join(preserved, "base.txt"))
			return string(data), err
		default:
			return "done", put(options.WorkDir, name+".txt", name+"\n")
		}
	}, []string{"a", "b"}, []string{"fix"}, []string{"c", "d"})
	r.run(t, "write")
	expectFile(t, "base.txt", "a\n")
	b := r.job(t, "b")
	preserved = b.WorktreePath
	if r.job(t, "a").WorktreePath != "" || b.State != session.StateCompleted || !slices.Equal(b.ConflictFiles, []string{"base.txt"}) || preserved == "" {
		t.Fatalf("jobs = %+v\n%s", r.conversation.history.Jobs, r.log())
	}
	if len(r.returns) != 1 || !strings.Contains(r.returns[0], "Delegation is disabled") || !strings.Contains(r.returns[0], preserved) {
		t.Fatalf("returns = %q", r.returns)
	}
	r.run(t, "fix it")
	if job := r.job(t, "fix"); job.State != session.StateCompleted || job.Result != "b\n" {
		t.Fatalf("fix = %+v", job)
	}
	r.run(t, "more")
	r.prepareWorktrees(t.Context())
	expectFile(t, filepath.Join(preserved, "base.txt"), "b\n")
	expectFile(t, "c.txt", "c\n")
	r.expectWorktrees(t, 1)
	if _, err := r.command(t.Context(), "/clean"); err != nil {
		t.Fatal(err)
	}
	r.expectWorktrees(t, 0)
	if job, err := r.coord.Lookup(b.ID); err != nil || job.WorktreePath != "" || r.job(t, "b").WorktreePath != "" {
		t.Fatalf("job = %+v %v", job, err)
	}
	if _, err := r.command(t.Context(), "/clean"); err != nil || !strings.Contains(r.log(), "No preserved worktrees to clean.") {
		t.Fatal(err, r.log())
	}
	r.expectPatch(t, b, "+b")
}

func TestWorktreeNestedRepositoryIsNotIntegrated(t *testing.T) {
	r := writerApp(t, func(ctx context.Context, options harness.Options, task string) (string, error) {
		if task == "a" {
			_, err := testkit.RunGit(ctx, "init", filepath.Join(options.WorkDir, "nested"))
			return "done", err
		}
		return "done", put(options.WorkDir, "b.txt", "b\n")
	}, []string{"a", "b"})
	r.run(t, "write")
	expectFile(t, "b.txt", "b\n")
	a := r.job(t, "a")
	if a.State != session.StateCompleted || a.WorktreePath == "" || !strings.Contains(a.Error, "not integrated") {
		t.Fatalf("job = %+v\n%s", a, r.log())
	}
	if !strings.Contains(r.returns[0], "Delegation is disabled") {
		t.Fatal(r.returns)
	}
	r.expectWorktrees(t, 1)
}

func TestWorktreeExternalEdits(t *testing.T) {
	for _, overlap := range []bool{false, true} {
		t.Run(fmt.Sprint(overlap), func(t *testing.T) {
			var root string
			external := "user.txt"
			if overlap {
				external = "base.txt"
			}
			arrive := barrier(2)
			r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
				if err := arrive(); err != nil {
					return "", err
				}
				if task == "b" {
					return "done", put(options.WorkDir, "b.txt", "b\n")
				}
				return "done", errors.Join(put(options.WorkDir, "base.txt", "a\n"), put(root, external, "user\n"))
			}, []string{"a", "b"})
			root, _ = os.Getwd()
			r.run(t, "write")
			expectFile(t, external, "user\n")
			expectFile(t, "b.txt", "b\n")
			a := r.job(t, "a")
			if overlap {
				if !slices.Equal(a.ConflictFiles, []string{"base.txt"}) || a.WorktreePath == "" {
					t.Fatalf("job = %+v\n%s", a, r.log())
				}
				r.expectWorktrees(t, 1)
				return
			}
			expectFile(t, "base.txt", "a\n")
			if a.WorktreePath != "" || len(a.ConflictFiles) != 0 {
				t.Fatalf("job = %+v\n%s", a, r.log())
			}
			r.expectWorktrees(t, 0)
		})
	}
}

func TestWorktreePartialFailure(t *testing.T) {
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		err := put(options.WorkDir, task+".txt", task+"\n")
		if task == "a" {
			return "", errors.Join(errors.New("boom"), err)
		}
		return "done", err
	}, []string{"a", "b"})
	r.run(t, "write")
	expectFile(t, "b.txt", "b\n")
	if _, err := os.Lstat("a.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed writer was merged", err)
	}
	a := r.job(t, "a")
	if a.State != session.StateFailed || !strings.Contains(r.returns[0], "Delegation is disabled") {
		t.Fatalf("job = %+v returns = %q", a, r.returns)
	}
	r.expectPatch(t, a, "a.txt")
	r.expectWorktrees(t, 0)
	saved, _, err := r.store.List()
	if err != nil || len(saved) != 1 || saved[0].Jobs[0].PatchPath != a.PatchPath {
		t.Fatalf("saved = %+v %v", saved, err)
	}
}

func TestWorktreeApplyFailurePreservesWriters(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory the user cannot write")
	}
	var root string
	arrive := barrier(3)
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		if err := arrive(); err != nil {
			return "", err
		}
		switch task {
		case "a":
			return "done", put(options.WorkDir, "base.txt", "a\n")
		case "b":
			return "done", errors.Join(put(options.WorkDir, "ro/f.txt", "b\n"), os.Chmod(filepath.Join(root, "ro"), 0500))
		default:
			return "", errors.Join(errors.New("boom"), put(options.WorkDir, "c.txt", "c\n"))
		}
	}, []string{"a", "b", "c"})
	commitFiles(t, map[string]string{"ro/f.txt": "f\n"})
	root, _ = os.Getwd()
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "ro"), 0700) })
	before, err := os.ReadFile("base.txt")
	if err != nil {
		t.Fatal(err)
	}
	r.run(t, "write")
	expectFile(t, "base.txt", string(before))
	expectFile(t, "ro/f.txt", "f\n")
	for _, task := range []string{"a", "b", "c"} {
		job := r.job(t, task)
		if job.WorktreePath == "" {
			t.Fatalf("job = %+v\n%s", job, r.log())
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(job.WorktreePath), filepath.Base(job.WorktreePath)+".keep")); err != nil {
			entries, _ := os.ReadDir(r.store.WorktreesDir())
			t.Fatal(err, entries)
		}
		r.expectPatch(t, job, "diff --git")
	}
	if !strings.Contains(r.returns[0], "Delegation is disabled") || !strings.Contains(r.returns[0], "not integrated (could not apply the merged changes)") {
		t.Fatal(r.returns)
	}
	r.expectWorktrees(t, 3)
}

func TestWorktreeRetryKeepsPreservedWorktree(t *testing.T) {
	var mu sync.Mutex
	attempts := map[string]int{}
	r := writerApp(t, func(ctx context.Context, options harness.Options, task string) (string, error) {
		name := taskName(task)
		mu.Lock()
		defer mu.Unlock()
		if attempts[name]++; attempts[name] == 1 {
			nested := filepath.Join(options.WorkDir, "nested")
			_, initErr := testkit.RunGit(ctx, "init", nested)
			_, commitErr := testkit.RunGit(ctx, "-C", nested, "commit", "--allow-empty", "-m", "x")
			return "", errors.Join(&harness.Error{Kind: harness.KindQuota}, initErr, commitErr, put(options.WorkDir, name+".partial", "half\n"))
		}
		return "done", put(options.WorkDir, name+".txt", name+"\n")
	}, []string{"a", "b"})
	r.run(t, "write")
	before := r.job(t, "a")
	if before.State != session.StatePaused || before.WorktreePath == "" || before.PatchPath == "" {
		t.Fatalf("job = %+v\n%s", before, r.log())
	}
	r.run(t, "/retry alt/x")
	after := r.job(t, "a")
	if after.State != session.StateCompleted || after.WorktreePath != before.WorktreePath || after.PatchPath == "" {
		t.Fatalf("job = %+v\n%s", after, r.log())
	}
	expectFile(t, "a.txt", "a\n")
	r.expectWorktrees(t, 2)
}

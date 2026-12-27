package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/testkit"
)

func TestWorktreeNewSessionRemovesPreserved(t *testing.T) {
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		return "done", put(options.WorkDir, "base.txt", task+"\n")
	}, []string{"a", "b"})
	r.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return &harnesstest.Agent{NativeID: "next", ModelName: "m"}, nil
	}
	r.run(t, "write")
	r.expectWorktrees(t, 1)
	old := r.conversation.history.ID
	if _, err := r.command(t.Context(), "/new"); err != nil {
		t.Fatal(err)
	}
	r.expectWorktrees(t, 0)
	saved, _, err := r.store.List()
	if err != nil || !strings.Contains(r.log(), "Removed 1 preserved worktree(s).") {
		t.Fatal(err, r.log())
	}
	i := slices.IndexFunc(saved, func(h session.History) bool { return h.ID == old })
	if i < 0 || slices.ContainsFunc(saved[i].Jobs, func(j session.Job) bool { return j.WorktreePath != "" }) {
		t.Fatalf("saved = %+v", saved)
	}
}

func TestWorktreeResumeKeepsIntegratingAndPrunesOrphans(t *testing.T) {
	r := writerApp(t, nil)
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(testkit.Git(t, "rev-parse", "HEAD"))
	add := func(id string) string {
		if err := os.MkdirAll(r.store.WorktreesDir(), 0700); err != nil {
			t.Fatal(err)
		}
		wt, _, err := changes.PrepareWorktree(t.Context(), root, head, r.newWorktreeDir(id), changes.WorktreeConfig{})
		if err != nil {
			t.Fatal(err)
		}
		return wt.Dir
	}
	integrating, conflicted, marked, orphan := add("integrating-job"), add("conflicted-job"), add("marked-job"), add("orphan-job")
	if err := changes.KeepWorktree(marked); err != nil {
		t.Fatal(err)
	}
	h := session.History{Jobs: []session.Job{
		{ID: "integrating-job", State: session.StateIntegrating},
		{ID: "conflicted-job", State: session.StateCompleted, WorktreePath: conflicted},
	}}
	r.recoverWorktrees(&h)
	if markInterrupted(&h) != 1 || h.Jobs[0].WorktreePath != integrating {
		t.Fatalf("jobs = %+v", h.Jobs)
	}
	if err := r.store.Save(&h); err != nil {
		t.Fatal(err)
	}
	r.prepareWorktrees(t.Context())
	for _, dir := range []string{integrating, conflicted, marked} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatal("pruned a preserved worktree", err)
		}
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan survived", err)
	}
}

func TestRecoverWorktreesIgnoresPrefixCollisions(t *testing.T) {
	r := writerApp(t, nil)
	for _, name := range []string{"job", "job-2", "abcdefghijkl-2"} {
		if err := os.MkdirAll(filepath.Join(r.store.WorktreesDir(), name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	h := session.History{Jobs: []session.Job{
		{ID: "job", State: session.StateIntegrating},
		{ID: "abcdefghijklmnop", State: session.StateIntegrating},
		{ID: "job-owner", State: session.StateIntegrating, WorktreePath: "/kept"},
	}}
	r.recoverWorktrees(&h)
	if h.Jobs[0].WorktreePath != filepath.Join(r.store.WorktreesDir(), "job") || h.Jobs[1].WorktreePath != "" || h.Jobs[2].WorktreePath != "/kept" {
		t.Fatalf("jobs = %+v", h.Jobs)
	}
}

func TestCleanKeepsOtherSessionsWorktrees(t *testing.T) {
	r := writerApp(t, nil)
	dir := func(name string) string {
		path := filepath.Join(r.store.WorktreesDir(), name)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	current, other, integrating, elsewhere, orphan := dir("current"), dir("other"), dir("integrating-"), dir("elsewhere"), dir("orphan")
	r.conversation.history = session.History{ID: "current-session", Jobs: []session.Job{{ID: "c", State: session.StateCompleted, WorktreePath: current}}}
	save := func(store *session.Store, h session.History) {
		if err := store.Save(&h); err != nil {
			t.Fatal(err)
		}
	}
	save(r.store, r.conversation.history)
	save(r.store, session.History{ID: "other-session", Jobs: []session.Job{
		{ID: "o", State: session.StateCompleted, WorktreePath: other},
		{ID: "integrating-job", State: session.StateIntegrating},
	}})
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("sub", 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir("sub")
	sub, err := session.OpenStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	save(sub, session.History{ID: "sub-session", Jobs: []session.Job{{ID: "s", State: session.StateCompleted, WorktreePath: elsewhere}}})
	if sub.WorktreesDir() != r.store.WorktreesDir() {
		t.Fatal("stores do not share worktrees", sub.WorktreesDir())
	}
	if _, err := r.command(t.Context(), "/clean"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{other, integrating, elsewhere} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("removed another session's worktree", err, r.log())
		}
	}
	for _, path := range []string{current, orphan} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("kept", path, err, r.log())
		}
	}
	if r.conversation.history.Jobs[0].WorktreePath != "" {
		t.Fatalf("job = %+v", r.conversation.history.Jobs[0])
	}
}

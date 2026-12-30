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

func TestWorktreeAndPatchNamesAreScopedToTheSession(t *testing.T) {
	r := writerApp(t, func(_ context.Context, options harness.Options, task string) (string, error) {
		return "done", put(options.WorkDir, "base.txt", task+"\n")
	}, []string{"a", "b"})
	r.run(t, "write")
	prefix := r.conversation.id()[:8] + "-"
	a, b := r.job(t, "a"), r.job(t, "b")
	if filepath.Base(a.PatchPath) != prefix+"job-1.patch" || filepath.Base(b.PatchPath) != prefix+"job-2.patch" {
		t.Fatalf("patches = %q, %q", a.PatchPath, b.PatchPath)
	}
	if base := filepath.Base(b.WorktreePath); base != worktreeName(r.conversation.id(), "job-2") || len(base) != 12+1+len("job-2") {
		t.Fatalf("worktree = %q\n%s", b.WorktreePath, r.log())
	}
}

func TestWorktreeSessionsSharingAJobID(t *testing.T) {
	r := writerApp(t, nil)
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(testkit.Git(t, "rev-parse", "HEAD"))
	if err := os.MkdirAll(r.store.WorktreesDir(), 0700); err != nil {
		t.Fatal(err)
	}
	create := func(sessionID string) (string, string) {
		r.conversation.history = session.History{ID: sessionID}
		wt, _, err := changes.PrepareWorktree(t.Context(), root, head, r.newWorktreeDir("job-1"), changes.WorktreeConfig{})
		if err != nil {
			t.Fatal(err)
		}
		patch, err := r.savePatch("job-1", []byte(sessionID))
		if err != nil {
			t.Fatal(err)
		}
		return wt.Dir, patch
	}
	crashed := func(sessionID string) session.History {
		return session.History{ID: sessionID, Jobs: []session.Job{{ID: "job-1", State: session.StateIntegrating}}}
	}
	recovered := func(sessionID string) string {
		h := crashed(sessionID)
		r.recoverWorktrees(&h)
		return h.Jobs[0].WorktreePath
	}
	const first, second = "aaaaaaaa-session-one", "aaaaaaaa-session-two"
	dirA, patchA := create(first)
	if got := recovered(second); got != "" {
		t.Fatalf("adopted another session's worktree: %q", got)
	}
	dirB, patchB := create(second)
	if filepath.Base(dirA) != worktreeName(first, "job-1") || filepath.Base(dirB) != worktreeName(second, "job-1") || dirA == dirB {
		t.Fatalf("worktrees = %q, %q", dirA, dirB)
	}
	if filepath.Base(patchA) != "aaaaaaaa-job-1.patch" || filepath.Base(patchB) != "aaaaaaaa-job-1-2.patch" {
		t.Fatalf("patches = %q, %q", patchA, patchB)
	}
	expectFile(t, patchA, first)
	expectFile(t, patchB, second)
	if a, b := recovered(first), recovered(second); a != dirA || b != dirB {
		t.Fatalf("recovered = %q, %q", a, b)
	}

	other := crashed(first)
	if err := r.store.Save(&other); err != nil {
		t.Fatal(err)
	}
	r.conversation.history = session.History{ID: second, Jobs: []session.Job{{ID: "job-1", State: session.StateCompleted, WorktreePath: dirB}}}
	if err := r.store.Save(&r.conversation.history); err != nil {
		t.Fatal(err)
	}
	r.prepareWorktrees(t.Context())
	for _, dir := range []string{dirA, dirB} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatal("pruned a preserved worktree", err, r.log())
		}
	}
	if _, err := r.command(t.Context(), "/clean"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dirA); err != nil {
		t.Fatal("removed another session's worktree", err, r.log())
	}
	if _, err := os.Stat(dirB); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("kept the current session's worktree", err, r.log())
	}
}

func sessionWorktree(t *testing.T, r *parallelRun, sessionID string) string {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.store.WorktreesDir(), 0700); err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(testkit.Git(t, "rev-parse", "HEAD"))
	r.conversation.history = session.History{ID: sessionID}
	wt, _, err := changes.PrepareWorktree(t.Context(), root, head, r.newWorktreeDir("job-1"), changes.WorktreeConfig{})
	if err != nil {
		t.Fatal(err)
	}
	return wt.Dir
}

func TestPrepareWorktreesKeepsOtherLaunchDirectories(t *testing.T) {
	r := writerApp(t, nil)
	saved, orphan := sessionWorktree(t, r, "sub-session"), sessionWorktree(t, r, "orphan-session")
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
	if err := sub.Save(&session.History{ID: "sub-session", Jobs: []session.Job{{ID: "job-1", State: session.StateIntegrating}}}); err != nil {
		t.Fatal(err)
	}
	r.prepareWorktrees(t.Context())
	if _, err := os.Stat(saved); err != nil {
		t.Fatal("pruned another launch directory's worktree", err, r.log())
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan survived", err, r.log())
	}
}

func TestPrepareWorktreesSkipsPruningWhenSessionsAreUnreadable(t *testing.T) {
	r := writerApp(t, nil)
	orphan := sessionWorktree(t, r, "orphan-session")
	if err := os.WriteFile(filepath.Join(filepath.Dir(r.store.WorktreesDir()), "broken.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	r.prepareWorktrees(t.Context())
	if _, err := os.Stat(orphan); err != nil {
		t.Fatal("pruned with unreadable sessions", err, r.log())
	}
	if log := r.log(); !strings.Contains(log, "Warning: could not prune worktrees: ") || !strings.Contains(log, "broken.json") {
		t.Fatalf("log = %q", log)
	}
}

func TestRecoverWorktreesFallsBackToLegacyNames(t *testing.T) {
	r := writerApp(t, nil)
	dir := func(name string) string {
		path := filepath.Join(r.store.WorktreesDir(), name)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	legacy, scoped, fullID := dir("abcdefghijkl"), dir(worktreeName("cccccccc-session", "mnopqrstuvwxyz")), dir("cccccccc-session-job-2")
	dir("mnopqrstuvwx")
	dir("job-1")
	h := session.History{ID: "cccccccc-session", Jobs: []session.Job{
		{ID: "abcdefghijklmnop", State: session.StateIntegrating},
		{ID: "mnopqrstuvwxyz", State: session.StateIntegrating},
		{ID: "job-1", State: session.StateIntegrating},
		{ID: "job-2", State: session.StateIntegrating},
	}}
	r.recoverWorktrees(&h)
	if h.Jobs[0].WorktreePath != legacy || h.Jobs[1].WorktreePath != scoped || h.Jobs[2].WorktreePath != "" || h.Jobs[3].WorktreePath != fullID {
		t.Fatalf("jobs = %+v", h.Jobs)
	}
}

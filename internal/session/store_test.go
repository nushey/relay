package session

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestProjectPersistenceAndLock(t *testing.T) {
	root := t.TempDir()
	a, err := openStore(root, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	b, err := openStore(root, "two", "two")
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := a.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if release, err := a.Lock(); err == nil {
		release()
		t.Fatal("second writer acquired project")
	}
	unlock()
	release, err := a.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	h := &History{
		NativeID:  "native",
		Entries:   []Entry{{Role: RoleUser, Text: "chat"}, {Role: RoleSubagent, Title: "[job] a/m · completed", Text: "ok"}},
		Jobs:      []Job{{ID: "job", State: StateCompleted, Result: "ok"}},
		Paused:    &Pause{Input: "paused", Job: "job"},
		Principal: &Pause{Input: "pending", Job: "job"},
		Handoff:   "facts",
	}
	if err := a.Save(h); err != nil {
		t.Fatal(err)
	}
	if entries, _, err := b.List(); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	if target, err := b.DefaultModel(); err != nil || target != "" {
		t.Fatal("default without a saved value", target, err)
	}
	if err := a.SaveDefaultModel("b/two"); err != nil {
		t.Fatal(err)
	}
	if target, err := b.DefaultModel(); err != nil || target != "b/two" {
		t.Fatal(target, err)
	}
	if err := a.SaveDefaultModel(""); err != nil {
		t.Fatal(err)
	}
	if target, err := b.DefaultModel(); err != nil || target != "" {
		t.Fatal("cleared default", target, err)
	}
	if err := os.WriteFile(filepath.Join(a.root, "defaults.json"), []byte(`{"*":"b/two","review":"a/one"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if target, err := b.DefaultModel(); err != nil || target != "" {
		t.Fatal("legacy defaults map did not load as empty", target, err)
	}
	if err := os.WriteFile(filepath.Join(a.root, "defaults.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if target, err := b.DefaultModel(); err == nil || target != "" {
		t.Fatal("corrupt default did not return an error", target, err)
	}
	if mode, err := b.Mode(); err != nil || mode != "" {
		t.Fatal("mode without a saved value", mode, err)
	}
	if err := a.SaveMode("yolo"); err != nil {
		t.Fatal(err)
	}
	if mode, err := b.Mode(); err != nil || mode != "yolo" {
		t.Fatal(mode, err)
	}
	if err := os.WriteFile(filepath.Join(a.root, "mode.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if mode, err := b.Mode(); err == nil || mode != "" {
		t.Fatal("corrupt mode did not return an error", mode, err)
	}
	entries, _, err := a.List()
	if err != nil || len(entries) != 1 || entries[0].NativeID != "native" {
		t.Fatal(entries, err)
	}
	if !slices.Equal(entries[0].Entries, h.Entries) {
		t.Fatalf("entries round-trip = %+v, want %+v", entries[0].Entries, h.Entries)
	}
	c := New(nil)
	c.Restore(&entries[0])
	job, err := c.Lookup("job")
	if err != nil || job.Result != "ok" || c.Paused.Input != "paused" || c.Principal.Input != "pending" || c.Principal.Job != "job" || c.Handoff != "facts" {
		t.Fatal(job, err)
	}
	h.ID = filepath.Join("..", "escape")
	if a.Save(h) == nil {
		t.Fatal("accepted invalid session ID")
	}
}

func configDir(t *testing.T) {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func project(t *testing.T, repository bool) string {
	t.Helper()
	dir := t.TempDir()
	if repository {
		if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func open(t *testing.T, dir string) *Store {
	t.Helper()
	t.Chdir(dir)
	s, err := OpenStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRepositoryLockSharedFromSubfolder(t *testing.T) {
	configDir(t)
	repo := project(t, true)
	root := open(t, repo)
	unlock, err := root.Lock()
	if err != nil {
		t.Fatal(err)
	}
	sub := open(t, filepath.Join(repo, "sub"))
	if release, err := sub.Lock(); err == nil {
		release()
		t.Fatal("root and subfolder acquired separate locks")
	}
	unlock()
	release, err := sub.Lock()
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestBrokenRepositoryCannotFallBackToDirectoryLock(t *testing.T) {
	configDir(t)
	dir := project(t, false)
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: missing\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(dir, "sub"))
	if _, err := OpenStore(t.Context()); err == nil {
		t.Fatal("accepted a separate project inside an unreadable repository")
	}
}

func TestIndependentProjectsLock(t *testing.T) {
	configDir(t)
	for _, repository := range []bool{true, false} {
		first, err := open(t, project(t, repository)).Lock()
		if err != nil {
			t.Fatal(err)
		}
		second, err := open(t, project(t, repository)).Lock()
		if err != nil {
			t.Fatal(repository, err)
		}
		first()
		second()
	}
}

func TestDirectoryLockOutsideRepository(t *testing.T) {
	configDir(t)
	dir := project(t, false)
	unlock, err := open(t, dir).Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if release, err := open(t, dir).Lock(); err == nil {
		release()
		t.Fatal("same directory acquired two locks")
	}
	release, err := open(t, filepath.Join(dir, "sub")).Lock()
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestHistoryKeptByStartDirectory(t *testing.T) {
	configDir(t)
	repo := project(t, true)
	dir := filepath.Join(repo, "sub")
	t.Chdir(dir)
	path, err := canonical(dir)
	if err != nil {
		t.Fatal(err)
	}
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := openStore(filepath.Join(config, "relay"), path, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Save(&History{ID: "legacy", Entries: []Entry{{Role: RoleSystem, Text: "old"}}}); err != nil {
		t.Fatal(err)
	}
	if entries, _, err := open(t, dir).List(); err != nil || len(entries) != 1 || entries[0].ID != "legacy" {
		t.Fatal(entries, err)
	}
	if entries, _, err := open(t, repo).List(); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestUnreadableSessionsAreSkipped(t *testing.T) {
	s, err := openStore(t.TempDir(), "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(&History{ID: "valid"}); err != nil {
		t.Fatal(err)
	}
	var want []string
	for name, content := range map[string]string{"broken.json": "{\"ID\":", "empty.json": "", "renamed.json": `{"ID":"other"}`} {
		path := filepath.Join(s.dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		want = append(want, path)
	}
	slices.Sort(want)
	entries, skipped, err := s.List()
	if err != nil || len(entries) != 1 || entries[0].ID != "valid" || !slices.Equal(skipped, want) {
		t.Fatal(entries, skipped, err)
	}
	if data, err := os.ReadFile(filepath.Join(s.dir, "broken.json")); err != nil || string(data) != "{\"ID\":" {
		t.Fatal("skipped file changed", string(data), err)
	}
}

func TestRestorePausedJobsAndDirs(t *testing.T) {
	var h History
	if err := json.Unmarshal([]byte(`{"Paused":{"input":"task","job":"j1"},"Jobs":[{"id":"j1","state":"paused"}]}`), &h); err != nil {
		t.Fatal(err)
	}
	c := New(nil)
	c.Restore(&h)
	if len(c.PausedJobs) != 1 || c.Paused == nil || c.Paused.Job != "j1" || !slices.Equal(c.Batch, []string{"j1"}) {
		t.Fatal(c.PausedJobs, c.Paused, c.Batch)
	}
	c.Restore(&History{PausedJobs: []Pause{{Job: "j2"}, {Job: "j3"}}, Batch: []string{"j1", "j2", "j3"}})
	if len(c.PausedJobs) != 2 || c.Paused.Job != "j2" || len(c.Batch) != 3 {
		t.Fatal(c.PausedJobs, c.Paused, c.Batch)
	}
	s := &Store{project: "p"}
	if s.WorktreesDir() != filepath.Join("p", "wt") || s.PatchesDir() != filepath.Join("p", "patches") {
		t.Fatal(s.WorktreesDir(), s.PatchesDir())
	}
}

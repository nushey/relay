package session

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nushey/relay/internal/testkit"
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
	if target, _, err := b.Default(); err != nil || target != "" {
		t.Fatal("default without a saved value", target, err)
	}
	if err := a.SaveDefault("b/two", ""); err != nil {
		t.Fatal(err)
	}
	if target, _, err := b.Default(); err != nil || target != "b/two" {
		t.Fatal(target, err)
	}
	if err := a.SaveDefault("", ""); err != nil {
		t.Fatal(err)
	}
	if target, _, err := b.Default(); err != nil || target != "" {
		t.Fatal("cleared default", target, err)
	}
	check := func(model, effort string) {
		t.Helper()
		if m, e, err := b.Default(); err != nil || m != model || e != effort {
			t.Fatal(m, e, err)
		}
	}
	if err := a.SaveDefault("b/two", "high"); err != nil {
		t.Fatal(err)
	}
	check("b/two", "high")
	if err := a.SaveDefault("a/one", ""); err != nil {
		t.Fatal(err)
	}
	check("a/one", "")
	if err := a.SaveDefault("", "high"); err != nil {
		t.Fatal(err)
	}
	check("", "")
	if err := os.WriteFile(filepath.Join(a.root, "defaults.json"), []byte(`{"model":"b/two"}`), 0600); err != nil {
		t.Fatal(err)
	}
	check("b/two", "")
	if err := os.WriteFile(filepath.Join(a.root, "defaults.json"), []byte(`{"*":"b/two","review":"a/one"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if target, _, err := b.Default(); err != nil || target != "" {
		t.Fatal("legacy defaults map did not load as empty", target, err)
	}
	if err := os.WriteFile(filepath.Join(a.root, "defaults.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if target, _, err := b.Default(); err == nil || target != "" {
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
	if err != nil || job.Result != "ok" || c.Snapshot().Paused.Input != "paused" || c.Principal.Input != "pending" || c.Principal.Job != "job" || c.Handoff != "facts" {
		t.Fatal(job, err)
	}
	h.ID = filepath.Join("..", "escape")
	if a.Save(h) == nil {
		t.Fatal("accepted invalid session ID")
	}
}

func project(t *testing.T, repository bool) string {
	t.Helper()
	dir := t.TempDir()
	if repository {
		dir = testkit.InitRepo(t)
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
	testkit.IsolateConfig(t)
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
	testkit.IsolateConfig(t)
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
	testkit.IsolateConfig(t)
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
	testkit.IsolateConfig(t)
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
	testkit.IsolateConfig(t)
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

func TestCarriedContextSavedAndOptional(t *testing.T) {
	s, err := openStore(t.TempDir(), "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(&History{ID: "new", Carried: "earlier"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.dir, "old.json"), []byte(`{"ID":"old","Handoff":"facts"}`), 0600); err != nil {
		t.Fatal(err)
	}
	list, skipped, err := s.List()
	if err != nil || len(skipped) != 0 || len(list) != 2 {
		t.Fatal(list, skipped, err)
	}
	carried := map[string]string{}
	for _, h := range list {
		carried[h.ID] = h.Carried
	}
	if carried["new"] != "earlier" || carried["old"] != "" {
		t.Fatal(carried)
	}
}

func TestWorkModeSavedAndOptional(t *testing.T) {
	s, err := openStore(t.TempDir(), "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []WorkMode{WorkModeCode, WorkModePlan} {
		if err := s.Save(&History{ID: string(mode), WorkMode: mode}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(s.dir, string(mode)+".json"))
		if err != nil || !strings.Contains(string(data), `"work_mode":"`+string(mode)+`"`) {
			t.Fatal(string(data), err)
		}
		if h, err := s.Load(string(mode)); err != nil || h.WorkMode != mode {
			t.Fatal(h.WorkMode, err)
		}
	}
	if err := os.WriteFile(filepath.Join(s.dir, "old.json"), []byte(`{"ID":"old"}`), 0600); err != nil {
		t.Fatal(err)
	}
	h, err := s.Load("old")
	if err != nil || h.WorkMode != "" || NormalizeWorkMode(string(h.WorkMode)) != WorkModeCode {
		t.Fatal(h.WorkMode, err)
	}
}

func TestNormalizeWorkMode(t *testing.T) {
	for value, want := range map[string]WorkMode{"code": WorkModeCode, "plan": WorkModePlan, "": WorkModeCode, "ask": WorkModeCode, "Plan": WorkModeCode} {
		if got := NormalizeWorkMode(value); got != want || WorkMode(value).Valid() != (value == string(want)) {
			t.Errorf("%q = %q, valid = %t", value, got, WorkMode(value).Valid())
		}
	}
}

func TestBaseBranchSharedAcrossRepository(t *testing.T) {
	testkit.IsolateConfig(t)
	repo, other := project(t, true), project(t, true)
	sub := filepath.Join(repo, "sub")
	s := open(t, sub)
	if branch, err := s.BaseBranch(); err != nil || branch != "" {
		t.Fatal(branch, err)
	}
	if err := s.SaveBaseBranch(""); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBaseBranch("dev"); err != nil {
		t.Fatal(err)
	}
	root := open(t, repo)
	if branch, err := root.BaseBranch(); err != nil || branch != "dev" {
		t.Fatal(branch, err)
	}
	if branch, err := open(t, other).BaseBranch(); err != nil || branch != "" {
		t.Fatal("leaked to another repository", branch, err)
	}
	for _, store := range []*Store{s, root} {
		for _, list := range []func() ([]History, []string, error){store.List, store.ListProject} {
			if entries, skipped, err := list(); err != nil || len(entries) != 0 || len(skipped) != 0 {
				t.Fatal(entries, skipped, err)
			}
		}
	}
	if err := root.SaveBaseBranch(""); err != nil {
		t.Fatal(err)
	}
	if branch, err := s.BaseBranch(); err != nil || branch != "" {
		t.Fatal("not cleared", branch, err)
	}
}

func TestSessionWithoutAttemptsKeepsItsPauses(t *testing.T) {
	var h History
	if err := json.Unmarshal([]byte(`{"Paused":{"input":"x","job":"j"},"Principal":{"input":"go"},"Jobs":[{"id":"j","state":"paused","harness":"a"}]}`), &h); err != nil {
		t.Fatal(err)
	}
	c := New(map[string][]string{"a": {"one"}})
	c.Restore(&h)
	state := c.Snapshot()
	if state.Principal.Input != "go" || len(state.PausedJobs) != 1 || state.PausedJobs[0].Input != "x" || state.PausedJobs[0].Attempts != nil {
		t.Fatalf("%+v", state)
	}
}

func TestLoadSession(t *testing.T) {
	root := t.TempDir()
	store, err := openStore(root, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	other, err := openStore(root, "two", "two")
	if err != nil {
		t.Fatal(err)
	}
	h := &History{
		Entries: []Entry{{Role: RoleSubagent, JobID: "job"}},
		Jobs:    []Job{{ID: "job", Task: "task", TaskLength: 4}},
		Renewal: &Renewal{Previous: "previous", Entries: 3, Truncated: true},
	}
	if err := store.Save(h); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(h.ID)
	if err != nil || *got.Renewal != *h.Renewal || got.Entries[0].JobID != "job" || got.Jobs[0].TaskLength != 4 {
		t.Fatal(got, err)
	}
	if _, err := other.Load(h.ID); err == nil {
		t.Fatal("loaded a session from another directory")
	}
	for name, content := range map[string]string{"mismatch": `{"ID":"else"}`, "broken": "{", "anonymous": "{}"} {
		if err := os.WriteFile(filepath.Join(store.dir, name+".json"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(name); err == nil {
			t.Fatal("loaded", name)
		}
	}
	for _, id := range []string{"", "missing", "../" + h.ID, filepath.Join(store.dir, h.ID)} {
		if _, err := store.Load(id); err == nil {
			t.Fatal("loaded", id)
		}
	}
}

func TestRoutesSharedAcrossProjects(t *testing.T) {
	root := t.TempDir()
	first, err := openStore(root, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	second, err := openStore(root, "two", "two")
	if err != nil {
		t.Fatal(err)
	}
	if routes, err := first.Routes(); err != nil || len(routes) != 0 {
		t.Fatal(routes, err)
	}
	want := map[RouteRole]Route{RouteImplementation: {Model: "a/one", Effort: "low"}, RouteResearch: {Model: "b/two"}}
	for role, route := range want {
		if _, err := first.UpdateRoute(role, route); err != nil {
			t.Fatal(err)
		}
	}
	if routes, err := second.Routes(); err != nil || !maps.Equal(routes, want) {
		t.Fatal(routes, err)
	}
	for role := range want {
		if _, err := second.UpdateRoute(role, Route{}); err != nil {
			t.Fatal(err)
		}
	}
	if routes, err := first.Routes(); err != nil || len(routes) != 0 {
		t.Fatal(routes, err)
	}
	if err := os.WriteFile(first.routesFile(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if routes, err := first.Routes(); err == nil {
		t.Fatal(routes)
	}
	for _, c := range []struct {
		content string
		route   Route
		want    map[RouteRole]Route
	}{
		{"{", Route{Model: "a/one"}, map[RouteRole]Route{RouteResearch: {Model: "a/one"}}},
		{`{"research":1}`, Route{}, nil},
	} {
		if err := os.WriteFile(first.routesFile(), []byte(c.content), 0600); err != nil {
			t.Fatal(err)
		}
		if routes, err := first.UpdateRoute(RouteResearch, c.route); err != nil || !maps.Equal(routes, c.want) {
			t.Fatal(routes, err)
		}
		if routes, err := second.Routes(); err != nil || !maps.Equal(routes, c.want) {
			t.Fatal(routes, err)
		}
		if backup, err := os.ReadFile(first.routesFile() + ".corrupt"); err != nil || string(backup) != c.content {
			t.Fatal(string(backup), err)
		}
	}
	if err := os.Remove(first.routesFile()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(first.routesFile(), 0700); err != nil {
		t.Fatal(err)
	}
	if routes, err := first.UpdateRoute(RouteResearch, Route{Model: "a/one"}); err == nil {
		t.Fatal(routes)
	}
	if info, err := os.Stat(first.routesFile()); err != nil || !info.IsDir() {
		t.Fatal(info, err)
	}
}

func TestUpdateRouteMergesConcurrentProjects(t *testing.T) {
	root := t.TempDir()
	var wg sync.WaitGroup
	for _, role := range RouteRoles() {
		store, err := openStore(root, string(role), string(role))
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			if _, err := store.UpdateRoute(role, Route{Model: "a/one"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	store, err := openStore(root, "reader", "reader")
	if err != nil {
		t.Fatal(err)
	}
	if routes, err := store.Routes(); err != nil || len(routes) != len(RouteRoles()) {
		t.Fatal(routes, err)
	}
}

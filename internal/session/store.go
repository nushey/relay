package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nushey/relay/internal/changes"
)

type Role string

const (
	RoleSystem       Role = "system"
	RoleUser         Role = "user"
	RoleOrchestrator Role = "orchestrator"
	RoleSubagent     Role = "subagent"
	RoleError        Role = "error"
	RoleDiff         Role = "diff"
)

type Entry struct {
	Role      Role   `json:"role"`
	Title     string `json:"title,omitempty"`
	Text      string `json:"text,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
	JobID     string `json:"job_id,omitempty"`
}

func (e Entry) Request() bool {
	command, _, _ := strings.Cut(e.Text, " ")
	return e.Role == RoleUser && command != "/model" && command != "/retry"
}

type WorkMode string

const (
	WorkModeCode WorkMode = "code"
	WorkModePlan WorkMode = "plan"
)

func (m WorkMode) Valid() bool { return m == WorkModeCode || m == WorkModePlan }

func NormalizeWorkMode(value string) WorkMode {
	if mode := WorkMode(value); mode.Valid() {
		return mode
	}
	return WorkModeCode
}

type Renewal struct {
	Previous  string `json:"previous"`
	Entries   int    `json:"entries"`
	Truncated bool   `json:"truncated,omitempty"`
}

type History struct {
	ID                       string
	Updated                  time.Time
	Harness, Model, NativeID string
	Observed                 string
	Effort                   string `json:",omitempty"`
	Entries                  []Entry
	Goals                    []string
	Jobs                     []Job
	Paused                   *Pause
	PausedJobs               []Pause  `json:",omitempty"`
	Batch                    []string `json:",omitempty"`
	Principal                *Pause
	Handoff                  string
	Carried                  string   `json:",omitempty"`
	Renewal                  *Renewal `json:",omitempty"`
	WorkMode                 WorkMode `json:"work_mode,omitempty"`
}

type Store struct {
	root, dir, project string
}

func OpenStore(ctx context.Context) (*Store, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	path, err := canonical(cwd)
	if err != nil {
		return nil, err
	}
	project := path
	if repo, err := changes.Root(ctx); err == nil {
		if project, err = canonical(repo); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, changes.ErrOutsideRepository) {
		return nil, err
	}
	return openStore(filepath.Join(root, "relay"), path, project)
}

func canonical(path string) (string, error) {
	path, err := filepath.EvalSymlinks(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path, err
}

func openStore(root, path, project string) (*Store, error) {
	key := func(path string) string {
		return filepath.Join(root, "projects", fmt.Sprintf("%x", sha256.Sum256([]byte(path))))
	}
	s := &Store{root, key(path), key(project)}
	for _, dir := range []string{s.dir, s.project} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) Lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.project, "active.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lock(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("could not acquire project write lock; check if another Relay session is running: %w", err)
	}
	return func() { f.Close() }, nil
}

func (s *Store) WorktreesDir() string { return filepath.Join(s.project, "wt") }

func (s *Store) PatchesDir() string { return filepath.Join(s.project, "patches") }

func writeJSON(path string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(path), "save-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(value); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

type defaults struct {
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
}

func (s *Store) defaultsFile() string { return filepath.Join(s.root, "defaults.json") }

func (s *Store) Default() (model, effort string, err error) {
	var saved defaults
	if err := readJSON(s.defaultsFile(), &saved); err != nil {
		return "", "", err
	}
	return saved.Model, saved.Effort, nil
}

func (s *Store) SaveDefault(model, effort string) error {
	if model == "" {
		effort = ""
	}
	return writeJSON(s.defaultsFile(), defaults{model, effort})
}

func (s *Store) Mode() (string, error) {
	var saved struct {
		Mode string `json:"mode"`
	}
	if err := readJSON(filepath.Join(s.root, "mode.json"), &saved); err != nil {
		return "", err
	}
	return saved.Mode, nil
}

func (s *Store) SaveMode(mode string) error {
	return writeJSON(filepath.Join(s.root, "mode.json"), map[string]string{"mode": mode})
}

func (s *Store) routesFile() string { return filepath.Join(s.root, "routes.json") }

func (s *Store) Routes() (map[RouteRole]Route, error) {
	var saved map[RouteRole]Route
	if err := readJSON(s.routesFile(), &saved); err != nil {
		return nil, err
	}
	return saved, nil
}

func (s *Store) UpdateRoute(role RouteRole, route Route) (map[RouteRole]Route, error) {
	f, err := os.OpenFile(filepath.Join(s.root, "routes.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := lockWait(f); err != nil {
		return nil, fmt.Errorf("lock saved routes: %w", err)
	}
	routes, err := s.Routes()
	var syntax *json.SyntaxError
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &mismatch) {
		if err := os.Rename(s.routesFile(), s.routesFile()+".corrupt"); err != nil {
			return nil, fmt.Errorf("back up %s: %w", s.routesFile(), err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("read %s: %w", s.routesFile(), err)
	}
	if routes == nil {
		routes = map[RouteRole]Route{}
	}
	if route.Model == "" {
		delete(routes, role)
	} else {
		routes[role] = route
	}
	if err := writeJSON(s.routesFile(), routes); err != nil {
		return nil, err
	}
	return routes, nil
}

func (s *Store) baseFile() string { return filepath.Join(s.project, "settings", "base.json") }

func (s *Store) BaseBranch() (string, error) {
	var saved struct {
		Branch string `json:"branch"`
	}
	if err := readJSON(s.baseFile(), &saved); err != nil {
		return "", err
	}
	return saved.Branch, nil
}

func (s *Store) SaveBaseBranch(branch string) error {
	if branch == "" {
		if err := os.Remove(s.baseFile()); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.baseFile()), 0700); err != nil {
		return err
	}
	return writeJSON(s.baseFile(), map[string]string{"branch": branch})
}

func (s *Store) Save(h *History) error {
	if h.ID == "" {
		h.ID = rand.Text()
	}
	if filepath.Base(h.ID) != h.ID {
		return errors.New("invalid session ID")
	}
	h.Updated = time.Now()
	return writeJSON(filepath.Join(s.dir, h.ID+".json"), h)
}

func (s *Store) ListProject() (list []History, skipped []string, err error) {
	projects := filepath.Join(s.root, "projects")
	dirs, err := os.ReadDir(projects)
	if err != nil {
		return nil, nil, err
	}
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		found, bad, err := listDir(filepath.Join(projects, dir.Name()))
		if err != nil {
			return nil, nil, err
		}
		list, skipped = append(list, found...), append(skipped, bad...)
	}
	return list, skipped, nil
}

func (s *Store) Load(id string) (History, error) {
	if id == "" || filepath.Base(id) != id {
		return History{}, errors.New("invalid session ID")
	}
	return readSession(filepath.Join(s.dir, id+".json"))
}

func readSession(path string) (History, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return History{}, err
	}
	var h History
	if err := json.Unmarshal(data, &h); err != nil {
		return History{}, err
	}
	if h.ID == "" || filepath.Base(path) != h.ID+".json" {
		return History{}, errors.New("invalid session file")
	}
	return h, nil
}

func (s *Store) List() ([]History, []string, error) { return listDir(s.dir) }

func listDir(dir string) (list []History, skipped []string, err error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range files {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		h, err := readSession(path)
		if err != nil {
			skipped = append(skipped, path)
			continue
		}
		list = append(list, h)
	}
	slices.SortFunc(list, func(a, b History) int { return b.Updated.Compare(a.Updated) })
	return list, skipped, nil
}

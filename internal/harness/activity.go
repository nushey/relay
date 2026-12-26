package harness

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

type Action string

const (
	ActionRead    Action = "read"
	ActionSearch  Action = "search"
	ActionEdit    Action = "edit"
	ActionDelete  Action = "delete"
	ActionMove    Action = "move"
	ActionCommand Action = "command"
	ActionWeb     Action = "web"
	ActionTool    Action = "tool"
)

// ActivityEvent reports the start or finish of one tool call. Label is free-form text for live
// display only and must never be saved or shared as recovery evidence; Action, Done and Paths are
// safe for that. Paths are slash-separated and relative to Options.GrantRoot. Done does not imply success.
type ActivityEvent struct {
	ID     string
	Label  string
	Action Action
	Paths  []string
	Done   bool
}

type Tracker struct {
	options Options
	id      string
	started map[string]ActivityEvent
}

func NewTracker(options Options) Tracker { return Tracker{options: options} }

func (t *Tracker) Start(id, label string, action Action, paths ...string) {
	clean := t.cleanLabel(label)
	t.id = id
	t.options.host().Progress(clean)
	if t.started == nil {
		t.started = make(map[string]ActivityEvent)
	}
	event := ActivityEvent{ID: id, Label: clean, Action: action, Paths: t.options.projectPaths(paths)}
	t.started[id] = event
	t.options.host().Activity(event)
}

func (t *Tracker) Finish(id string) { t.FinishWithLabel(id, "") }

func (t *Tracker) FinishWithLabel(id, label string) {
	if t.id != "" && t.id == id {
		t.id = ""
		t.options.host().Progress("")
	}
	if event, ok := t.started[id]; ok {
		delete(t.started, id)
		event.Paths, event.Done = slices.Clone(event.Paths), true
		if clean := t.cleanLabel(label); clean != "" {
			event.Label = clean
		}
		t.options.host().Activity(event)
	}
}

func (t *Tracker) cleanLabel(label string) string {
	return t.options.Redact(strings.Join(strings.Fields(label), " "))
}

func (o Options) projectPaths(paths []string) []string {
	if o.GrantRoot == "" {
		return nil
	}
	root := resolveLinks(o.GrantRoot)
	base, err := filepath.Abs(cmp.Or(o.WorkDir, "."))
	if err != nil {
		return nil
	}
	base = resolveLinks(base)
	var local []string
	for _, path := range paths {
		if path == "" || strings.HasPrefix(path, "~") || strings.Contains(path, "://") ||
			strings.ContainsFunc(path, unicode.IsControl) || o.Redact(path) != path {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(base, path)
		}
		path = filepath.Join(resolveLinks(filepath.Dir(path)), filepath.Base(path))
		relative, err := filepath.Rel(root, path)
		if err != nil || relative == "." || !filepath.IsLocal(relative) {
			continue
		}
		if relative = filepath.ToSlash(relative); !slices.Contains(local, relative) {
			local = append(local, relative)
		}
	}
	return local
}

func resolveLinks(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	if parent := filepath.Dir(dir); parent != dir {
		return filepath.Join(resolveLinks(parent), filepath.Base(dir))
	}
	return dir
}

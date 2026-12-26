package harness

import "strings"

type ActivityEvent struct {
	ID    string
	Label string
	Done  bool
}

type Tracker struct {
	options Options
	id      string
	labels  map[string]string
}

func NewTracker(options Options) Tracker { return Tracker{options: options} }

func (t *Tracker) clean(label string) string {
	return t.options.Redact(strings.Join(strings.Fields(label), " "))
}

func (t *Tracker) Start(id, label string) {
	clean := t.clean(label)
	t.id = id
	t.options.host().Progress(clean)
	if t.labels == nil {
		t.labels = make(map[string]string)
	}
	t.labels[id] = clean
	t.options.host().Activity(ActivityEvent{ID: id, Label: clean, Done: false})
}

func (t *Tracker) Rename(id, label string) {
	if _, ok := t.labels[id]; ok && label != "" {
		t.labels[id] = t.clean(label)
	}
}

func (t *Tracker) Finish(id string) {
	if t.id != "" && t.id == id {
		t.id = ""
		t.options.host().Progress("")
	}
	if label, ok := t.labels[id]; ok {
		delete(t.labels, id)
		t.options.host().Activity(ActivityEvent{ID: id, Label: label, Done: true})
	}
}

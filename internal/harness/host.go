package harness

import (
	"slices"
	"strings"
)

type Host interface {
	Approve(Permission) bool
	Ask([]Question) (map[string][]string, bool)
	Notify(string)
	Message(LiveMessage)
	Progress(string)
	Activity(ActivityEvent)
}

type noHost struct{}

func (noHost) Approve(Permission) bool { return false }

func (noHost) Ask([]Question) (map[string][]string, bool) { return nil, false }

func (noHost) Notify(string) {}

func (noHost) Message(LiveMessage) {}

func (noHost) Progress(string) {}

func (noHost) Activity(ActivityEvent) {}

type Question struct {
	ID, Header, Text        string
	Choices                 []Choice
	Multiple, Other, Secret bool
}

type Choice struct {
	Label, Description string
}

type Options struct {
	Mode                         Mode
	Effort                       string
	Executable, Endpoint, Secret string
	WorkDir, GrantRoot           string
	ReadOnly                     bool
	ReportContext                bool
	Host                         Host
}

func (o Options) host() Host {
	if o.Host == nil {
		return noHost{}
	}
	return o.Host
}

func (o Options) Redact(text string) string {
	if o.Secret == "" {
		return text
	}
	return strings.ReplaceAll(text, o.Secret, "[redacted]")
}

func (o Options) Approve(p Permission) bool {
	p.Action, p.Detail = o.Redact(p.Action), o.Redact(p.Detail)
	return o.host().Approve(p)
}

func (o Options) Ask(questions []Question) (map[string][]string, bool) {
	shown := slices.Clone(questions)
	originals := make(map[string]map[string]string, len(shown))
	for i, q := range shown {
		q.Header, q.Text, q.Choices = o.Redact(q.Header), o.Redact(q.Text), slices.Clone(q.Choices)
		labels := make(map[string]string, len(q.Choices))
		for j, choice := range q.Choices {
			q.Choices[j] = Choice{Label: o.Redact(choice.Label), Description: o.Redact(choice.Description)}
			labels[q.Choices[j].Label] = choice.Label
		}
		shown[i], originals[q.ID] = q, labels
	}
	answers, ok := o.host().Ask(shown)
	for id, values := range answers {
		for i, value := range values {
			if label, found := originals[id][value]; found {
				values[i] = label
			}
		}
	}
	return answers, ok
}

func (o Options) Notify(message string) { o.host().Notify(message) }

type LiveMessage struct {
	Text        string
	ReplyPrefix string
}

func (o Options) Message(message LiveMessage) {
	message.Text = o.Redact(message.Text)
	message.ReplyPrefix = o.Redact(message.ReplyPrefix)
	o.host().Message(message)
}

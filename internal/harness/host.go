package harness

import "strings"

type Host interface {
	Approve(Permission) bool
	Ask([]Question) (map[string][]string, bool)
	Notify(string)
	Progress(string)
	Activity(ActivityEvent)
}

type noHost struct{}

func (noHost) Approve(Permission) bool { return false }

func (noHost) Ask([]Question) (map[string][]string, bool) { return nil, false }

func (noHost) Notify(string) {}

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
	Executable, Endpoint, Secret string
	WorkDir, GrantRoot           string
	ReadOnly                     bool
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
	return o.host().Ask(questions)
}

func (o Options) Notify(message string) { o.host().Notify(message) }

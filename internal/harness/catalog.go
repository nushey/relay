package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

type Agent interface {
	Turn(context.Context, string) (string, error)
	Model() string
	ID() string
	Alive() bool
	Close()
}

var ErrSessionNotFound = errors.New("native session not found")

type Question struct {
	ID, Header, Text        string
	Choices                 []Choice
	Multiple, Other, Secret bool
}

type Choice struct {
	Label, Description string
}

type Options struct {
	Executable, Endpoint, Secret string
	Approve                      func(string) bool
	Ask                          func([]Question) (map[string][]string, bool)
	Notify                       func(string)
	Progress                     func(string)
}

type tracker struct {
	report func(string)
	secret string
	id     string
}

func (t *tracker) start(id, label string) {
	if t.report != nil {
		t.id = id
		t.report(redact(strings.Join(strings.Fields(label), " "), t.secret))
	}
}

func (t *tracker) finish(id string) {
	if t.id != "" && t.id == id {
		t.id = ""
		t.report("")
	}
}

func (o Options) Open(ctx context.Context, name, model, resume string) (Agent, error) {
	switch name {
	case "codex":
		return OpenCodex(ctx, o, model, resume)
	case "claude":
		return StartClaude(ctx, o, model, resume)
	case "agy":
		return StartAgy(ctx, o, model, resume)
	}
	return nil, fmt.Errorf("unknown CLI: %s", name)
}

type discovery func(context.Context) (models, aliases []string, err error)

func Discover(ctx context.Context) (models, aliases map[string][]string, unavailable map[string]string) {
	return discover(ctx, map[string]discovery{"agy": withoutAliases(AgyModels), "claude": ClaudeModels, "codex": withoutAliases(CodexModels)})
}

func withoutAliases(probe func(context.Context) ([]string, error)) discovery {
	return func(ctx context.Context) ([]string, []string, error) {
		models, err := probe(ctx)
		return models, nil, err
	}
}

func discover(ctx context.Context, providers map[string]discovery) (models, aliases map[string][]string, unavailable map[string]string) {
	models, aliases, unavailable = map[string][]string{}, map[string][]string{}, map[string]string{}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var mu sync.Mutex
	var probes sync.WaitGroup
	for name, probe := range providers {
		probes.Go(func() {
			ids, short, err := probe(ctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				unavailable[name] = err.Error()
			} else if len(ids) == 0 {
				unavailable[name] = "no models available"
			} else {
				models[name], aliases[name] = ids, short
			}
		})
	}
	probes.Wait()
	return models, aliases, unavailable
}

func Quota(err error) bool {
	if err == nil {
		return false
	}
	var acp *AgyError
	if errors.Is(err, ErrCodexQuota) || (errors.As(err, &acp) && acp.Quota) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "rate_limit") || strings.Contains(msg, "quota exhausted")
}

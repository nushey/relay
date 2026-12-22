package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

type discovery func(context.Context) ([]string, error)

func Discover(ctx context.Context) (map[string][]string, map[string]string) {
	return discover(ctx, map[string]discovery{"agy": AgyModels, "claude": ClaudeModels, "codex": CodexModels})
}

func discover(ctx context.Context, providers map[string]discovery) (map[string][]string, map[string]string) {
	models, unavailable := map[string][]string{}, map[string]string{}
	for name, probe := range providers {
		probeCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		ids, err := probe(probeCtx)
		cancel()
		if err != nil {
			unavailable[name] = err.Error()
		} else if len(ids) == 0 {
			unavailable[name] = "no models available"
		} else {
			models[name] = ids
		}
	}
	return models, unavailable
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

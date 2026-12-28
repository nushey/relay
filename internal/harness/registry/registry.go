package registry

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/agy"
	"github.com/nushey/relay/internal/harness/claude"
	"github.com/nushey/relay/internal/harness/codex"
)

type Reason string

const (
	ReasonNotInstalled Reason = "not_installed"
	ReasonAuth         Reason = "auth"
	ReasonError        Reason = "error"
)

type Unavailable struct {
	Reason  Reason
	Message string
	Login   string
}

type Discovery struct {
	Models      map[string][]string
	Aliases     map[string][]string
	Specs       map[string][]harness.ModelSpec
	Skills      map[string][]harness.Skill
	Unavailable map[string]Unavailable
}

var providers = []harness.Provider{codex.Provider{}, claude.Provider{}, agy.Provider{}}

var logins = map[string]string{"codex": "codex login", "claude": "claude auth login", "agy": "agy login"}

func DefaultOrder() []string {
	order := make([]string, len(providers))
	for i, p := range providers {
		order[i] = p.Name()
	}
	return order
}

func Open(ctx context.Context, options harness.Options, name, model, resume string) (harness.Agent, error) {
	for _, p := range providers {
		if p.Name() == name {
			return p.Open(ctx, options, model, resume)
		}
	}
	return nil, fmt.Errorf("unknown CLI: %s", name)
}

func DiscoverAll(ctx context.Context) Discovery {
	return discoverAll(ctx, providers)
}

func discoverAll(ctx context.Context, list []harness.Provider) Discovery {
	d := Discovery{
		Models:      map[string][]string{},
		Aliases:     map[string][]string{},
		Specs:       map[string][]harness.ModelSpec{},
		Skills:      map[string][]harness.Skill{},
		Unavailable: map[string]Unavailable{},
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var mu sync.Mutex
	var probes sync.WaitGroup
	for _, p := range list {
		probes.Go(func() {
			models, err := p.Discover(ctx)
			name := p.Name()
			ids, aliases, specs := catalog(models)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				d.Unavailable[name] = Unavailable{Reason: classify(err), Message: err.Error(), Login: logins[name]}
			} else if len(ids) == 0 {
				d.Unavailable[name] = Unavailable{Reason: ReasonError, Message: "no models available", Login: logins[name]}
			} else {
				d.Models[name], d.Aliases[name], d.Specs[name] = ids, aliases, specs
				if len(models.Skills) > 0 {
					d.Skills[name] = models.Skills
				}
			}
		})
	}
	probes.Wait()
	return d
}

func classify(err error) Reason {
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return ReasonNotInstalled
	case errors.Is(err, harness.ErrAuth):
		return ReasonAuth
	}
	return ReasonError
}

func catalog(models harness.Models) (ids, aliases []string, specs []harness.ModelSpec) {
	for _, item := range models.Items {
		ids = append(ids, item.ID)
		aliases = append(aliases, item.Aliases...)
	}
	return ids, aliases, models.Items
}

func UsageAll(ctx context.Context, names []string) []harness.ProviderUsage {
	return usageAll(ctx, providers, names)
}

func usageAll(ctx context.Context, list []harness.Provider, names []string) []harness.ProviderUsage {
	if len(names) == 0 {
		return nil
	}
	selected := make([]harness.Provider, 0, len(list))
	for _, p := range list {
		if slices.Contains(names, p.Name()) {
			selected = append(selected, p)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	results := make([]harness.ProviderUsage, len(selected))
	var wg sync.WaitGroup
	for i, p := range selected {
		wg.Go(func() {
			u := p.Usage(ctx)
			u.Provider = p.Name()
			results[i] = u
		})
	}
	wg.Wait()
	return results
}

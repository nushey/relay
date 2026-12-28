package registry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/claude"
)

type fakeProvider struct {
	harness.Provider
	name     string
	discover func(context.Context) (harness.Models, error)
	usage    func(context.Context) harness.ProviderUsage
}

func (p fakeProvider) Name() string { return p.name }

func (p fakeProvider) Discover(ctx context.Context) (harness.Models, error) { return p.discover(ctx) }

func (p fakeProvider) Usage(ctx context.Context) harness.ProviderUsage { return p.usage(ctx) }

func TestPartialDiscoveryRunsConcurrently(t *testing.T) {
	var started sync.WaitGroup
	started.Add(4)
	probe := func(models harness.Models, err error) func(context.Context) (harness.Models, error) {
		return func(ctx context.Context) (harness.Models, error) {
			started.Done()
			all := make(chan struct{})
			go func() { started.Wait(); close(all) }()
			select {
			case <-all:
				return models, err
			case <-time.After(5 * time.Second):
				t.Error("probes did not run concurrently")
				return harness.Models{}, context.DeadlineExceeded
			}
		}
	}
	specs := []harness.ModelSpec{
		{ID: "large", Aliases: []string{"big"}, Effort: harness.EffortSpec{Levels: []string{"low", "high"}, Default: "low"}},
		{ID: "small"},
	}
	plain := []harness.ModelSpec{{ID: "current", Aliases: []string{"short"}}}
	d := discoverAll(t.Context(), []harness.Provider{
		fakeProvider{name: "specified", discover: probe(harness.Models{Items: specs}, nil)},
		fakeProvider{name: "missing", discover: probe(harness.Models{}, os.ErrNotExist)},
		fakeProvider{name: "signed-out", discover: probe(harness.Models{}, os.ErrPermission)},
		fakeProvider{name: "ready", discover: probe(harness.Models{Items: plain, Skills: []harness.Skill{{Name: "plan", Description: "Plan"}}}, nil)},
	})
	if !reflect.DeepEqual(d.Models["specified"], []string{"large", "small"}) || !reflect.DeepEqual(d.Aliases["specified"], []string{"big"}) || !reflect.DeepEqual(d.Specs["specified"], specs) {
		t.Fatal(d)
	}
	if !reflect.DeepEqual(d.Specs["ready"], plain) {
		t.Fatal(d.Specs["ready"])
	}
	if len(d.Models) != 2 || len(d.Unavailable) != 2 || d.Models["ready"][0] != "current" || d.Aliases["ready"][0] != "short" || len(d.Skills["ready"]) != 1 || d.Skills["ready"][0].Name != "plan" {
		t.Fatal(d)
	}
	order := DefaultOrder()
	order[0] = "mutated"
	if DefaultOrder()[0] != "codex" {
		t.Fatalf("DefaultOrder returned shared slice: %v", DefaultOrder())
	}
}

func TestDiscoveryClassifiesUnavailableProviders(t *testing.T) {
	provider := func(name string, err error) harness.Provider {
		return fakeProvider{name: name, discover: func(context.Context) (harness.Models, error) { return harness.Models{}, err }}
	}
	d := discoverAll(t.Context(), []harness.Provider{
		provider("codex", harness.NewError("codex", harness.KindAuth, "signed out", nil)),
		provider("claude", fmt.Errorf("start Claude Code: %w", &exec.Error{Name: "claude", Err: exec.ErrNotFound})),
		provider("agy", errors.New("boom")),
		provider("empty", nil),
	})
	want := map[string]Unavailable{
		"codex":  {Reason: ReasonAuth, Message: "signed out", Login: "codex login"},
		"claude": {Reason: ReasonNotInstalled, Message: `start Claude Code: exec: "claude": ` + exec.ErrNotFound.Error(), Login: "claude auth login"},
		"agy":    {Reason: ReasonError, Message: "boom", Login: "agy login"},
		"empty":  {Reason: ReasonError, Message: "no models available"},
	}
	if len(d.Models) != 0 || !reflect.DeepEqual(d.Unavailable, want) {
		t.Fatalf("discovery = %+v, want unavailable %+v", d, want)
	}
}

func TestDiscoverAllReportsMissingBinaries(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	d := DiscoverAll(t.Context())
	for _, name := range DefaultOrder() {
		if got := d.Unavailable[name]; got.Reason != ReasonNotInstalled || got.Login == "" {
			t.Errorf("%s = %+v, want not installed with a login command", name, got)
		}
	}
}

func TestClaudeProbeFailuresAreNotAuthRequirements(t *testing.T) {
	dir := t.TempDir()
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, key := range []string{
		"ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	} {
		t.Setenv(key, "")
	}
	for key, want := range map[string]string{"": "authentication check failed", "secret": "unset ANTHROPIC_API_KEY"} {
		t.Setenv("ANTHROPIC_API_KEY", key)
		got := discoverAll(t.Context(), []harness.Provider{claude.Provider{}}).Unavailable["claude"]
		if got.Reason != ReasonError || !strings.Contains(got.Message, want) {
			t.Errorf("API key %q: %+v, want %s containing %q", key, got, ReasonError, want)
		}
	}
}

func TestOpenRejectsUnknownCLI(t *testing.T) {
	if agent, err := Open(t.Context(), harness.Options{}, "other", "", ""); agent != nil || err == nil || err.Error() != "unknown CLI: other" {
		t.Fatalf("Open = %v, %v", agent, err)
	}
}

func TestUsageAll(t *testing.T) {
	if got := usageAll(t.Context(), providers, nil); got != nil {
		t.Fatalf("nil names = %+v, want nil", got)
	}
	release := make(chan struct{})
	started := make(chan string, 2)
	list := []harness.Provider{
		fakeProvider{name: "codex", usage: func(context.Context) harness.ProviderUsage {
			started <- "codex"
			<-release
			return harness.ProviderUsage{Plan: "pro"}
		}},
		fakeProvider{name: "claude", usage: func(context.Context) harness.ProviderUsage {
			t.Error("claude should not be queried")
			return harness.ProviderUsage{}
		}},
		fakeProvider{name: "agy", usage: func(context.Context) harness.ProviderUsage {
			started <- "agy"
			<-release
			return harness.ProviderUsage{Err: "boom"}
		}},
	}
	done := make(chan []harness.ProviderUsage, 1)
	go func() {
		done <- usageAll(t.Context(), list, []string{"agy", "codex", "agy"})
	}()
	for range 2 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("providers did not start in parallel")
		}
	}
	close(release)
	got := <-done
	want := []harness.ProviderUsage{
		{Provider: "codex", Plan: "pro"},
		{Provider: "agy", Err: "boom"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("usageAll = %+v, want %+v", got, want)
	}
}

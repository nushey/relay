package claude

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/testkit"
)

func TestClaudeRejectsMismatchedSessionBeforeApproval(t *testing.T) {
	options := harness.Options{Host: harnesstest.Host{OnApprove: func(harness.Permission) bool {
		t.Fatal("received an approval for a different session")
		return false
	}}}
	agent, err := open(t.Context(), fakeClaude(t, "different-session"), options, "", "original-thread")
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if _, err := agent.Turn(t.Context(), "continue"); !errors.Is(err, harness.ErrSessionNotFound) {
		t.Fatal(err)
	}
}

func TestClaudeTurns(t *testing.T) {
	for _, test := range []struct {
		scenario string
		wantErr  string
		sentinel error
	}{
		{scenario: "allow"},
		{scenario: "deny"},
		{scenario: "early-exit", wantErr: "exited before completing"},
		{scenario: "failed-exit", wantErr: "exit status 19"},
		{scenario: "failed-exit", wantErr: "last diagnostic"},
		{scenario: "quota", wantErr: "rate_limit", sentinel: harness.ErrQuota},
		{scenario: "quota-then-error", wantErr: "rate_limit", sentinel: harness.ErrQuota},
		{scenario: "api-key", wantErr: "without a Claude subscription", sentinel: harness.ErrAuth},
	} {
		t.Run(test.scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var approve func(harness.Permission) bool
			if test.scenario == "allow" || test.scenario == "deny" {
				approve = func(request harness.Permission) bool {
					if !reflect.DeepEqual(request, harness.Permission{Action: "edit files", Detail: "file.txt", Paths: []string{"file.txt"}}) {
						t.Errorf("permission = %+v", request)
					}
					return test.scenario == "allow"
				}
			}
			claude, err := open(ctx, fakeClaude(t, test.scenario), harness.Options{Host: harnesstest.Host{OnApprove: approve}}, "detected-provider-model", "")
			var result, model string
			if err == nil {
				defer claude.Close()
				result, err = claude.Turn(ctx, "Change the file")
				model = claude.Model()
			}
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("error = %v, want %q", err, test.wantErr)
				}
				if test.sentinel != nil && !errors.Is(err, test.sentinel) {
					t.Fatalf("error = %v, want sentinel %v", err, test.sentinel)
				}
			} else if err != nil || result != "finished" || model != "observed-provider-model" {
				t.Fatalf("result = %q, model = %q, err = %v", result, model, err)
			}
		})
	}
}

func TestClaudeCancelReleasesBlockedPrompt(t *testing.T) {
	testkit.CancelWithChild(t, func(ctx context.Context) error {
		agent, err := open(t.Context(), fakeClaude(t, "blocked"), harness.Options{}, "", "")
		if err != nil {
			return err
		}
		t.Cleanup(agent.Close)
		_, err = agent.Turn(ctx, strings.Repeat("a", 4<<20))
		return err
	})
}

func TestClaudeMalformedControlRequestEndsTheTurn(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	for scenario, want := range map[string]string{
		"bad-request":       "cannot unmarshal number",
		"bad-request-eof":   "cannot unmarshal number",
		"no-request-id":     "without an identifier",
		"no-request-id-eof": "without an identifier",
	} {
		t.Run(scenario, func(t *testing.T) {
			_, _, _, err := runTestTurn(t.Context(), fakeClaude(t, scenario), nil, "", "work", harness.Options{Host: harnesstest.Host{}}, "")
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("turn error = %v, want %q", err, want)
			}
		})
	}
}

func TestClaudeContextReportNeverAffectsTheTurn(t *testing.T) {
	for scenario, want := range map[string]harness.ContextUsage{
		"context-ok":         {Used: 1200, Window: 200000},
		"context-permission": {Used: 1200, Window: 200000},
		"context-silent":     {},
		"context-exit":       {},
		"context-error":      {},
		"context-malformed":  {},
		"context-garbage":    {},
	} {
		t.Run(scenario, func(t *testing.T) {
			agent, err := open(t.Context(), fakeClaude(t, scenario), harness.Options{Host: harnesstest.Host{}, ReportContext: true}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close()
			result, err := agent.Turn(t.Context(), "work")
			if err != nil || result != "finished" || agent.Context() != want {
				t.Fatalf("result = %q, context = %+v, err = %v", result, agent.Context(), err)
			}
		})
	}
}

func TestClaudeAsksForContextOnlyWhenRequested(t *testing.T) {
	agent, err := open(t.Context(), fakeClaude(t, "context-unasked"), harness.Options{Host: harnesstest.Host{}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	result, err := agent.Turn(t.Context(), "work")
	if err != nil || result != "finished" || agent.Context() != (harness.ContextUsage{}) {
		t.Fatalf("result = %q, context = %+v, err = %v", result, agent.Context(), err)
	}
}

func TestClaudeCancelWhileWaitingForContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	approvals := 0
	agent, err := open(t.Context(), fakeClaude(t, "context-permission"), harness.Options{ReportContext: true, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool {
		if approvals++; approvals == 2 {
			cancel()
		}
		return false
	}}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if _, err := agent.Turn(ctx, "work"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled turn error = %v", err)
	}
}

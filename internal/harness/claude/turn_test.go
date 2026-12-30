package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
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

func TestClaudeEffort(t *testing.T) {
	agent, err := open(t.Context(), fakeClaude(t, "effort"), harness.Options{Host: harnesstest.Host{}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	for _, effort := range []string{"", "high", "low", ""} {
		if err := agent.SetEffort(t.Context(), effort); err != nil {
			t.Fatal(err)
		}
		want := cmp.Or(effort, "omitted")
		if result, err := agent.Turn(t.Context(), "work"); err != nil || result != want || agent.Effort() != effort {
			t.Fatalf("effort %q: result = %q, Effort() = %q, err = %v", effort, result, agent.Effort(), err)
		}
	}
}

func TestClaudeUnknownEffortWarning(t *testing.T) {
	agent, err := open(t.Context(), fakeClaude(t, "unknown-effort"), harness.Options{Host: harnesstest.Host{}, Effort: "bogus"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if _, err := agent.Turn(t.Context(), "work"); !errors.Is(err, harness.ErrEffortRejected) {
		t.Fatalf("turn error = %v", err)
	}
	if result, err := agent.Turn(t.Context(), "work"); err != nil || result != "finished" || agent.Effort() != "" {
		t.Fatalf("turn after rejection = %q, Effort() = %q, err = %v", result, agent.Effort(), err)
	}
}

func TestClaudeRejectedEffortReverts(t *testing.T) {
	for name, test := range map[string]struct {
		set  []string
		turn bool
		want string
	}{
		"to confirmed level":    {set: []string{"high"}, turn: true, want: "high"},
		"to unconfirmed level":  {set: []string{"low"}, want: "low"},
		"past a repeated value": {set: []string{"low", "bogus", "bogus"}, want: "low"},
	} {
		t.Run(name, func(t *testing.T) {
			agent, err := open(t.Context(), fakeClaude(t, "unknown-effort"), harness.Options{Host: harnesstest.Host{}}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close()
			for _, effort := range test.set {
				if err := agent.SetEffort(t.Context(), effort); err != nil {
					t.Fatal(err)
				}
			}
			if test.turn {
				if _, err := agent.Turn(t.Context(), "work"); err != nil {
					t.Fatal(err)
				}
			}
			if err := agent.SetEffort(t.Context(), "bogus"); err != nil {
				t.Fatal(err)
			}
			if _, err := agent.Turn(t.Context(), "work"); !errors.Is(err, harness.ErrEffortRejected) {
				t.Fatalf("turn error = %v", err)
			}
			if result, err := agent.Turn(t.Context(), "work"); err != nil || result != "finished" || agent.Effort() != test.want {
				t.Fatalf("turn after rejection = %q, Effort() = %q, err = %v", result, agent.Effort(), err)
			}
		})
	}
}

func TestClaudeContextTimeoutKeepsEffortRejection(t *testing.T) {
	agent, err := open(t.Context(), fakeClaude(t, "context-late-warning"), harness.Options{Host: harnesstest.Host{}, ReportContext: true, Effort: "bogus"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if _, err := agent.Turn(t.Context(), "work"); !errors.Is(err, harness.ErrEffortRejected) || agent.Effort() != "" {
		t.Fatalf("Effort() = %q, turn error = %v", agent.Effort(), err)
	}
}

func TestLiveMessagesBeforeTools(t *testing.T) {
	var seen []string
	opts := harness.Options{Secret: "test-secret", Host: harnesstest.Host{
		OnMessage:  func(m harness.LiveMessage) { seen = append(seen, m.Text) },
		OnActivity: func(e harness.ActivityEvent) { seen = append(seen, e.ID) },
	}}
	r := turnReader{options: opts, progress: harness.NewTracker(opts)}
	for _, data := range []string{
		`{"type":"assistant","parent_tool_use_id":"child","message":{"content":[{"type":"text","text":"nested"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"private"},{"type":"text","text":"Checking test-secret"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"read","name":"Read"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Testing"},{"type":"tool_use","id":"test","name":"Bash"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Done"}]}}`,
	} {
		var event frame
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			t.Fatal(err)
		}
		r.assistant(event)
	}
	if !reflect.DeepEqual(seen, []string{"Checking [redacted]", "read", "Testing", "test"}) {
		t.Fatalf("before result = %q", seen)
	}
	if err := r.result(frame{Subtype: "success", Result: "Done"}); err != nil || r.text != "Done" || len(seen) != 4 {
		t.Fatalf("messages = %q, reply = %q, err = %v", seen, r.text, err)
	}
}

func TestHeldTextIsReleasedOnceItIsIntermediate(t *testing.T) {
	for _, test := range []struct {
		scenario, reply string
		failed          bool
		want            []string
	}{
		{"held-success", "Risks: none.", false, []string{"Found [redacted].", "The fix is in place."}},
		{"held-error", "", true, []string{"Found [redacted]."}},
		{"held-cancel", "", true, []string{"Found [redacted]."}},
	} {
		t.Run(test.scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var messages []string
			options := harness.Options{Secret: "test-secret", Host: harnesstest.Host{
				OnMessage: func(m harness.LiveMessage) { messages = append(messages, m.Text) },
				OnApprove: func(harness.Permission) bool {
					cancel()
					return false
				},
			}}
			reply, _, _, err := runTestTurn(ctx, fakeClaude(t, test.scenario), nil, "", "go", options, "")
			if reply != test.reply || (err != nil) != test.failed || !reflect.DeepEqual(messages, test.want) {
				t.Fatalf("messages = %q, reply = %q, err = %v", messages, reply, err)
			}
		})
	}
}

func TestClaudeActivityEvidence(t *testing.T) {
	root := t.TempDir()
	file := filepath.ToSlash(filepath.Join(root, "a.go"))
	for _, step := range []struct {
		name, input string
		action      harness.Action
		paths       []string
	}{
		{"Edit", `{"file_path":"` + file + `","new_string":"test-secret"}`, harness.ActionEdit, []string{"a.go"}},
		{"NotebookEdit", `{"notebook_path":"n.ipynb"}`, harness.ActionEdit, []string{"n.ipynb"}},
		{"Read", `{"file_path":"` + file + `"}`, harness.ActionRead, []string{"a.go"}},
		{"Grep", `{"pattern":"private query","path":"pkg"}`, harness.ActionSearch, []string{"pkg"}},
		{"Glob", `{"pattern":"**/*.go"}`, harness.ActionSearch, nil},
		{"Bash", `{"command":"echo test-secret","file_path":"a.go"}`, harness.ActionCommand, nil},
		{"WebSearch", `{"query":"private query"}`, harness.ActionWeb, nil},
		{"WebFetch", `{"url":"https://example.com"}`, harness.ActionWeb, nil},
		{"mcp__s__t", `{"file_path":"a.go"}`, harness.ActionTool, nil},
	} {
		var got []harness.ActivityEvent
		options := harness.Options{Secret: "test-secret", GrantRoot: root, WorkDir: root, Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) { got = append(got, e) }}}
		reader := turnReader{options: options, progress: harness.NewTracker(options)}
		var event frame
		event.Message.Content = json.RawMessage(`[{"type":"tool_use","id":"x","name":"` + step.name + `","input":` + step.input + `},{"type":"tool_result","tool_use_id":"x","is_error":true}]`)
		reader.track(event)
		if len(got) != 2 || !got[1].Done {
			t.Fatalf("%s events = %+v", step.name, got)
		}
		for _, activity := range got {
			if activity.Action != step.action || !reflect.DeepEqual(activity.Paths, step.paths) {
				t.Errorf("%s evidence = %q %q, want %q %q", step.name, activity.Action, activity.Paths, step.action, step.paths)
			}
		}
	}
}

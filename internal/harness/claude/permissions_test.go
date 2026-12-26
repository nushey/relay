package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
)

func TestClaudeQuestions(t *testing.T) {
	for _, test := range []struct {
		scenario string
		answer   bool
		nilAsk   bool
	}{
		{scenario: "question", answer: true},
		{scenario: "question-cancel"},
		{scenario: "question-cancel", nilAsk: true},
	} {
		t.Run(fmt.Sprintf("%s-%t", test.scenario, test.nilAsk), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var asked [][]harness.Question
			var approvals, notices []string
			host := harnesstest.Host{
				OnApprove: func(request harness.Permission) bool {
					approvals = append(approvals, request.Action)
					return false
				},
				OnAsk: func(questions []harness.Question) (map[string][]string, bool) {
					asked = append(asked, questions)
					return map[string][]string{"Which scope?": {"Narrow"}, "Which checks?": {"Tests", "Lint"}}, test.answer
				},
				OnNotify: func(message string) { notices = append(notices, message) },
			}
			if test.nilAsk {
				host.OnAsk = nil
			}
			text, _, _, err := runTestTurn(ctx, fakeClaude(t, test.scenario), nil, "", "Ask me", harness.Options{Host: host}, "")
			if err != nil || text != "finished" {
				t.Fatalf("turn = %q, %v", text, err)
			}
			want := []harness.Question{
				{ID: "Which scope?", Header: "Scope", Text: "Which scope?", Choices: []harness.Choice{{Label: "Narrow", Description: "One file"}, {Label: "Wide", Description: "All files"}}, Other: true},
				{ID: "Which checks?", Header: "Checks", Text: "Which checks?", Choices: []harness.Choice{{Label: "Tests", Description: "Run tests"}, {Label: "Lint", Description: "Run lint"}}, Multiple: true, Other: true},
			}
			if !test.nilAsk && (len(asked) != 1 || !reflect.DeepEqual(asked[0], want)) {
				t.Fatalf("questions = %+v", asked)
			}
			if len(approvals) != 1 || !strings.Contains(approvals[0], "edit files") {
				t.Fatalf("approvals = %q", approvals)
			}
			if len(notices) != 1 || !strings.Contains(notices[0], "docs") || !strings.Contains(notices[0], "Sign in") {
				t.Fatalf("notices = %q", notices)
			}
		})
	}
}

func TestClaudeReadOnlyMCPAutoAllow(t *testing.T) {
	const server = "relay_session123"
	cases := []struct {
		tool       string
		wantAllow  bool
		wantPrompt bool
	}{
		{tool: "mcp__" + server + "__list_models", wantAllow: true},
		{tool: "mcp__" + server + "__agent_status", wantAllow: true},
		{tool: "mcp__" + server + "__agent_result", wantAllow: true},
		{tool: "mcp__" + server + "__session_history", wantAllow: true},
		{tool: "mcp__" + server + "__delegate", wantAllow: false, wantPrompt: true},
		{tool: "mcp__relay_other__list_models", wantAllow: false, wantPrompt: true},
		{tool: "Edit", wantAllow: false, wantPrompt: true},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			var out strings.Builder
			prompted := false
			req, err := json.Marshal(map[string]any{
				"subtype":   "can_use_tool",
				"tool_name": tc.tool,
				"input":     map[string]any{"id": "j1"},
			})
			if err != nil {
				t.Fatal(err)
			}
			frame := frame{Type: "control_request", RequestID: "req-1", Request: req}
			opts := harness.Options{Host: harnesstest.Host{OnApprove: func(harness.Permission) bool {
				prompted = true
				return false
			}}}
			if err := answerRequest(json.NewEncoder(&out), frame, opts, server); err != nil {
				t.Fatal(err)
			}
			if prompted != tc.wantPrompt {
				t.Fatalf("prompted = %v, want %v", prompted, tc.wantPrompt)
			}
			wantBehavior := "deny"
			if tc.wantAllow {
				wantBehavior = "allow"
			}
			if !strings.Contains(out.String(), `"behavior":"`+wantBehavior+`"`) {
				t.Fatalf("response = %s, want %s", out.String(), wantBehavior)
			}
		})
	}
}

func TestClaudeSecretRedaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const secret = "test-secret"
	var asked [][]harness.Question
	var notices []string
	options := harness.Options{
		Secret: secret,
		Host: harnesstest.Host{
			OnAsk: func(questions []harness.Question) (map[string][]string, bool) {
				asked = append(asked, questions)
				return map[string][]string{questions[0].ID: {"Ok"}}, true
			},
			OnNotify: func(message string) { notices = append(notices, message) },
		},
	}
	text, _, _, err := runTestTurn(ctx, fakeClaude(t, "question-secret"), nil, "", "Ask me", options, "")
	if err != nil || text != "finished" {
		t.Fatalf("turn = %q, %v", text, err)
	}
	if len(asked) != 1 || asked[0][0].Header != "Hdr [redacted]" || asked[0][0].Text != "Token [redacted]?" || asked[0][0].ID != "Token test-secret?" {
		t.Fatalf("questions = %+v", asked)
	}
	if len(notices) != 1 || strings.Contains(notices[0], secret) || !strings.Contains(notices[0], "[redacted]") {
		t.Fatalf("notices = %q", notices)
	}
	for _, scenario := range []string{"failed-secret-result", "failed-secret-subtype"} {
		t.Run(scenario, func(t *testing.T) {
			claude, err := open(ctx, fakeClaude(t, scenario), harness.Options{Secret: secret}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			defer claude.Close()
			_, err = claude.Turn(ctx, "work")
			if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "[redacted]") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestClaudeRequestIsReadable(t *testing.T) {
	for _, test := range []struct {
		tool, input string
		want        harness.Permission
	}{
		{"Bash", `{"command":"go test ./...","description":"Run tests","timeout":1000}`,
			harness.Permission{Action: "run a command", Detail: "go test ./...", Grant: "Bash\x00go test ./..."}},
		{"Bash", `{"command":"go test","dangerouslyDisableSandbox":true}`,
			harness.Permission{Action: "use the tool Bash", Detail: "{\n  \"command\": \"go test\",\n  \"dangerouslyDisableSandbox\": true\n}"}},
		{"NotebookEdit", `{"notebook_path":"a.ipynb","new_source":"x"}`,
			harness.Permission{Action: "edit files", Detail: "a.ipynb", Paths: []string{"a.ipynb"}}},
		{"mcp__docs__publish", `{"page":"home"}`,
			harness.Permission{Action: "use the tool mcp__docs__publish", Detail: "{\n  \"page\": \"home\"\n}"}},
	} {
		if got := toolRequest(test.tool, json.RawMessage(test.input)); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s %s = %+v", test.tool, test.input, got)
		}
	}
	var seen harness.Permission
	options := harness.Options{Secret: "hidden", Host: harnesstest.Host{OnApprove: func(p harness.Permission) bool { seen = p; return true }}}
	if !options.Approve(harness.CommandPermission("echo hidden")) || seen.Detail != "echo [redacted]" {
		t.Fatalf("permission = %+v", seen)
	}
}

func TestClaudeReadOnly(t *testing.T) {
	var flags []string
	command := func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if args[0] == "--print" {
			flags = args
		}
		return fakeClaude(t, "orchestrator")(ctx, name, args...)
	}
	claude, err := open(t.Context(), command, harness.Options{ReadOnly: true, WorkDir: t.TempDir()}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer claude.Close()
	if _, err := claude.Turn(t.Context(), "review"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(flags, "--disallowedTools=Edit,MultiEdit,Write,NotebookEdit") {
		t.Fatalf("flags = %q", flags)
	}
	for _, tool := range editTools {
		var reply strings.Builder
		event := frame{RequestID: "r1", Request: json.RawMessage(`{"subtype":"can_use_tool","tool_name":"` + tool + `","input":{"file_path":"a.go"}}`)}
		options := harness.Options{ReadOnly: true, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { t.Fatal("read-only edit reached approval"); return true }}}
		if err := answerRequest(json.NewEncoder(&reply), event, options, ""); err != nil || !strings.Contains(reply.String(), `"behavior":"deny"`) {
			t.Fatalf("%s reply = %s, %v", tool, reply.String(), err)
		}
	}
}

func answer(t *testing.T, options harness.Options, request string) string {
	t.Helper()
	var out strings.Builder
	if err := answerRequest(json.NewEncoder(&out), frame{RequestID: "r1", Request: json.RawMessage(request)}, options, ""); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestMissingHost(t *testing.T) {
	for name, test := range map[string]struct{ request, want string }{
		"question": {
			`{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which?"}]}}`,
			`The user cancelled the question.`,
		},
		"elicitation": {
			`{"subtype":"elicitation","mcp_server_name":"docs","message":"Sign in"}`,
			`"action":"cancel"`,
		},
	} {
		if got := answer(t, harness.Options{}, test.request); !strings.Contains(got, test.want) {
			t.Errorf("%s = %s, want %s", name, got, test.want)
		}
	}
}

func TestApprovals(t *testing.T) {
	harnesstest.CheckApproval(t, `"behavior":"allow"`, `"behavior":"deny"`, func(t *testing.T, options harness.Options) string {
		return answer(t, options, `{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"echo hidden"}}`)
	})
}

func TestClaudeRedactsQuestionChoices(t *testing.T) {
	var asked []harness.Question
	options := harness.Options{Secret: "hidden", Host: harnesstest.Host{OnAsk: func(questions []harness.Question) (map[string][]string, bool) {
		asked = questions
		return map[string][]string{questions[0].ID: {questions[0].Choices[0].Label}}, true
	}}}
	got := answer(t, options, `{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Use hidden?","header":"hidden","options":[{"label":"Use hidden","description":"Sends hidden"}]}]}}`)
	want := []harness.Question{{ID: "Use hidden?", Header: "[redacted]", Text: "Use [redacted]?", Choices: []harness.Choice{{Label: "Use [redacted]", Description: "Sends [redacted]"}}, Other: true}}
	if !reflect.DeepEqual(asked, want) {
		t.Errorf("questions = %+v", asked)
	}
	if !strings.Contains(got, `"answers":{"Use hidden?":"Use hidden"}`) {
		t.Errorf("reply = %s", got)
	}
}

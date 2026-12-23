package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/testkit"
)

func TestSurvivingChild(t *testing.T) { testkit.SurvivingChild() }

func fakeClaude(t *testing.T, scenario string) launcher {
	for _, key := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	} {
		t.Setenv(key, "")
	}
	return func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestClaudeProcess$", "--", scenario}, args...)...)
	}
}

func TestClaudeProcess(t *testing.T) {
	if len(os.Args) < 5 || os.Args[2] != "--" {
		return
	}
	scenario := os.Args[3]
	args := os.Args[4:]
	if reflect.DeepEqual(args, []string{"auth", "status"}) {
		if scenario == "api-key" {
			fmt.Println(`{"loggedIn":true,"authMethod":"api_key"}`)
		} else {
			fmt.Println(`{"loggedIn":true,"authMethod":"claude.ai"}`)
		}
		os.Exit(0)
	}
	switch scenario {
	case "models", "usage", "usage-unavailable", "usage-error":
		if !strings.Contains(strings.Join(args, " "), "--no-session-persistence") {
			os.Exit(11)
		}
	case "allow", "deny", "early-exit", "failed-exit", "quota", "quota-then-error":
		want := []string{
			"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json",
			"--permission-prompt-tool=stdio", "--allow-dangerously-skip-permissions", "--model=detected-provider-model",
		}
		if len(args) != len(want)+1 || !reflect.DeepEqual(args[:len(want)], want) || !strings.HasPrefix(args[len(want)], "--session-id=") {
			os.Exit(12)
		}
	}
	decoder := json.NewDecoder(os.Stdin)
	var request frame
	if decoder.Decode(&request) != nil {
		os.Exit(13)
	}
	if request.Type == "control_request" {
		if request.RequestID != "relay-init" {
			os.Exit(14)
		}
		if slices.Contains(args, "--resume=missing-id") {
			fmt.Println(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["No conversation found with session ID: missing-id"],"startup_failure_reason":"resume_target_not_found"}`)
			os.Exit(1)
		}
		if scenario == "usage" || scenario == "usage-unavailable" || scenario == "usage-error" {
			fmt.Println(`{"type":"system","subtype":"hook_started","hook_name":"pre"}`)
			fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"relay-init","response":{"models":[]}}}`)
			var usageReq frame
			if decoder.Decode(&usageReq) != nil || usageReq.Type != "control_request" || usageReq.RequestID != "relay-usage" || !strings.Contains(string(usageReq.Request), `"get_usage"`) {
				os.Exit(16)
			}
			fmt.Println(`{"type":"system","subtype":"init","session_id":"ephemeral"}`)
			switch scenario {
			case "usage-unavailable":
				fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"relay-usage","response":{"subscription_type":"pro","rate_limits_available":false}}}`)
			case "usage-error":
				fmt.Println(`{"type":"control_response","response":{"subtype":"error","request_id":"relay-usage","error":"get_usage unsupported"}}`)
			default:
				fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"relay-usage","response":{"subscription_type":"max","rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":20,"utilization_precise":21.5,"resets_at":"2026-12-22T20:00:00Z"},"seven_day":{"utilization":64,"resets_at":"2026-12-28T00:00:00Z"},"seven_day_opus":{"utilization":12.5,"resets_at":"2026-12-28T00:00:00Z"},"seven_day_sonnet":null}}}}`)
			}
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(0)
		}
		if scenario == "models-skills" {
			fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"relay-init","response":{"models":[{"value":"detected-alias","resolvedModel":"detected-provider-model"},{"value":"detected-provider-model"}],"commands":[{"name":"builtin-cmd","description":"skip me","builtin":true},{"name":"deploy","description":"fallback desc","menuDescription":"Deploy\n  app","builtin":false},{"name":"review","description":"Code review","builtin":false},{"name":"deploy","description":"dup desc","builtin":false},{"name":"","description":"empty","builtin":false}]}}}`)
		} else {
			fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"relay-init","response":{"models":[{"value":"detected-alias","resolvedModel":"detected-provider-model"},{"value":"detected-provider-model"}]}}}`)
		}
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	if request.Type != "user" {
		os.Exit(15)
	}
	var session string
	for _, arg := range args {
		if id, ok := strings.CutPrefix(arg, "--session-id="); ok {
			session = id
		}
		if id, ok := strings.CutPrefix(arg, "--resume="); ok {
			session = id
		}
	}
	switch scenario {
	case "hang":
		fmt.Printf(`{"type":"system","subtype":"init","session_id":%q}`+"\n", session)
		testkit.HangWithChild()
	case "different-session":
		fmt.Println(`{"type":"system","subtype":"init","session_id":"other-thread"}`)
		fmt.Println(`{"type":"control_request","request_id":"unexpected","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{}}}`)
		fmt.Println(`{"type":"result","subtype":"success","session_id":"original-thread","result":"finished"}`)
		os.Exit(0)
	case "live-mode":
		fmt.Printf(`{"type":"system","subtype":"init","session_id":%q,"permissionMode":%q}`+"\n", session, os.Getenv("RELAY_TEST_MODE"))
		fmt.Println(`{"type":"assistant","message":{"model":"observed-provider-model","content":[{"type":"tool_use","id":"m1","name":"Bash","input":{"command":"echo test-secret"}}]}}`)
		var seenModes []string
		for range 3 {
			var req struct {
				Type      string `json:"type"`
				RequestID string `json:"request_id"`
				Request   struct {
					Subtype string `json:"subtype"`
					Mode    string `json:"mode"`
				} `json:"request"`
			}
			if decoder.Decode(&req) != nil || req.Type != "control_request" || req.Request.Subtype != "set_permission_mode" {
				os.Exit(30)
			}
			seenModes = append(seenModes, req.Request.Mode)
			fmt.Printf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"mode":%q}}}`+"\n", req.RequestID, req.Request.Mode)
		}
		fmt.Println(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"m1","content":"ok"}]}}`)
		fmt.Printf(`{"type":"result","subtype":"success","result":%q,"session_id":%q}`+"\n", strings.Join(seenModes, ","), session)
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "blocked-permission":
		fmt.Printf(`{"type":"system","subtype":"init","session_id":%q,"permissionMode":"default"}`+"\n", session)
		fmt.Println(`{"type":"control_request","request_id":"bash-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`)
		var req struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
		}
		if decoder.Decode(&req) != nil || req.Type != "control_request" {
			os.Exit(32)
		}
		fmt.Printf(`{"type":"control_response","response":{"subtype":"success","request_id":%q}}`+"\n", req.RequestID)
		if decoder.Decode(&req) != nil || req.Type != "control_response" {
			os.Exit(33)
		}
		fmt.Printf(`{"type":"result","subtype":"success","result":"finished","session_id":%q}`+"\n", session)
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "live-mode-reject":
		fmt.Printf(`{"type":"system","subtype":"init","session_id":%q,"permissionMode":"default"}`+"\n", session)
		fmt.Println(`{"type":"assistant","message":{"model":"observed-provider-model","content":[{"type":"tool_use","id":"r1","name":"Bash","input":{"command":"ls"}}]}}`)
		var req struct {
			RequestID string `json:"request_id"`
		}
		if decoder.Decode(&req) != nil {
			os.Exit(31)
		}
		fmt.Printf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"permission mode forbidden"}}`+"\n", req.RequestID)
		fmt.Printf(`{"type":"result","subtype":"success","result":"finished","session_id":%q}`+"\n", session)
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "orchestrator", "failed-turn", "failed-secret-result", "failed-secret-subtype":
		fmt.Printf(`{"type":"system","subtype":"init","session_id":%q,"model":"configured-only","permissionMode":%q}`+"\n", session, os.Getenv("RELAY_TEST_MODE"))
		fmt.Println(`{"type":"assistant","message":{"model":"observed-provider-model"}}`)
		fmt.Println(`{"type":"assistant","message":{"model":"observed-provider-model","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test\n./... test-secret"}}]}}`)
		fmt.Println(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`)
		switch scenario {
		case "failed-turn":
			fmt.Printf(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"provider diagnostic","session_id":%q}`+"\n", session)
		case "failed-secret-result":
			fmt.Printf(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"bad test-secret","session_id":%q}`+"\n", session)
		case "failed-secret-subtype":
			fmt.Printf(`{"type":"result","subtype":"err_test-secret","is_error":true,"session_id":%q}`+"\n", session)
		default:
			fmt.Printf(`{"type":"result","subtype":"success","result":"finished","session_id":%q}`+"\n", session)
		}
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "question", "question-cancel", "question-secret":
		questionProcess(decoder, scenario)
		os.Exit(0)
	}
	if scenario == "early-exit" {
		os.Exit(0)
	}
	if scenario == "quota" || scenario == "quota-then-error" {
		fmt.Println(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}`)
		if scenario == "quota-then-error" {
			fmt.Println(`{"type":"assistant","error":"server_error","message":{"model":"observed-provider-model"}}`)
		}
		fmt.Println(`{"type":"result","subtype":"error_during_execution","is_error":true}`)
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	fmt.Println(`{"type":"control_request","request_id":"edit-1","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{"file_path":"file.txt"}}}`)
	var reply struct {
		Type     string `json:"type"`
		Response struct {
			ID       string `json:"request_id"`
			Response struct {
				Behavior string            `json:"behavior"`
				Input    map[string]string `json:"updatedInput"`
			} `json:"response"`
		} `json:"response"`
	}
	if decoder.Decode(&reply) != nil || reply.Type != "control_response" || reply.Response.ID != "edit-1" {
		os.Exit(16)
	}
	if scenario == "allow" {
		if reply.Response.Response.Behavior != "allow" || reply.Response.Response.Input["file_path"] != "file.txt" {
			os.Exit(17)
		}
	} else if reply.Response.Response.Behavior != "deny" {
		os.Exit(18)
	}
	fmt.Println(`{"type":"system","subtype":"init","model":"configured-only"}`)
	fmt.Println(`{"type":"assistant","message":{"model":"observed-provider-model"}}`)
	fmt.Println(`{"type":"assistant","parent_tool_use_id":"child-use","message":{"model":"child-model"}}`)
	fmt.Println(`{"type":"result","subtype":"success","result":"finished"}`)
	_, _ = io.Copy(io.Discard, os.Stdin)
	if scenario == "failed-exit" {
		fmt.Fprint(os.Stderr, strings.Repeat("old ", 1000)+"key bridge-secret\nlast diagnostic")
		os.Exit(19)
	}
	os.Exit(0)
}

func questionProcess(decoder *json.Decoder, scenario string) {
	questions := `[{"question":"Which scope?","header":"Scope","options":[{"label":"Narrow","description":"One file"},{"label":"Wide","description":"All files"}],"multiSelect":false},` +
		`{"question":"Which checks?","header":"Checks","options":[{"label":"Tests","description":"Run tests"},{"label":"Lint","description":"Run lint"}],"multiSelect":true}]`
	if scenario == "question-secret" {
		questions = `[{"question":"Token test-secret?","header":"Hdr test-secret","options":[{"label":"Ok","description":"Use it"}],"multiSelect":false}]`
	}
	fmt.Println(`{"type":"control_request","request_id":"ask-1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","tool_use_id":"use-1","input":{"questions":` + questions + `,"metadata":{"source":"skill"}}}}`)
	var reply struct {
		Type     string `json:"type"`
		Response struct {
			ID       string `json:"request_id"`
			Subtype  string `json:"subtype"`
			Response struct {
				Behavior string `json:"behavior"`
				Message  string `json:"message"`
				Action   string `json:"action"`
				Input    struct {
					Questions json.RawMessage   `json:"questions"`
					Answers   map[string]string `json:"answers"`
					Metadata  map[string]string `json:"metadata"`
				} `json:"updatedInput"`
			} `json:"response"`
		} `json:"response"`
	}
	if decoder.Decode(&reply) != nil || reply.Type != "control_response" || reply.Response.ID != "ask-1" {
		os.Exit(20)
	}
	answer := reply.Response.Response
	if scenario == "question-cancel" {
		if answer.Behavior != "deny" || answer.Message == "" {
			os.Exit(21)
		}
	} else if scenario == "question-secret" {
		if answer.Behavior != "allow" || !reflect.DeepEqual(answer.Input.Answers, map[string]string{"Token test-secret?": "Ok"}) {
			os.Exit(22)
		}
	} else if answer.Behavior != "allow" || string(answer.Input.Questions) != questions || answer.Input.Metadata["source"] != "skill" ||
		!reflect.DeepEqual(answer.Input.Answers, map[string]string{"Which scope?": "Narrow", "Which checks?": "Tests, Lint"}) {
		os.Exit(22)
	}
	fmt.Println(`{"type":"control_cancel_request","request_id":"withdrawn"}`)
	fmt.Println(`{"type":"control_request","request_id":"edit-1","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{"file_path":"file.txt"}}}`)
	if decoder.Decode(&reply) != nil || reply.Response.ID != "edit-1" || reply.Response.Response.Behavior != "deny" {
		os.Exit(23)
	}
	elicitMsg := "Sign in"
	if scenario == "question-secret" {
		elicitMsg = "Sign in test-secret"
	}
	fmt.Printf(`{"type":"control_request","request_id":"elicit-1","request":{"subtype":"elicitation","mcp_server_name":"docs","message":%q,"mode":"form","requested_schema":{"type":"object"}}}`+"\n", elicitMsg)
	if decoder.Decode(&reply) != nil || reply.Response.ID != "elicit-1" || reply.Response.Subtype != "success" || reply.Response.Response.Action != "cancel" {
		os.Exit(24)
	}
	fmt.Println(`{"type":"system","subtype":"init","session_id":"question-id"}`)
	fmt.Println(`{"type":"result","subtype":"success","result":"finished","session_id":"question-id"}`)
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func runTestTurn(ctx context.Context, command launcher, args []string, expected, task string, options harness.Options, server string) (string, string, string, error) {
	return runTurn(ctx, command, args, expected, task, options, server, options.Mode == harness.ModeAsk, func(*activeTurn) {})
}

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

func TestClaudeNativeID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := open(ctx, fakeClaude(t, "orchestrator"), harness.Options{}, "", "missing-id"); !errors.Is(err, harness.ErrSessionNotFound) {
		t.Fatalf("missing session error = %v", err)
	}
	fake := fakeClaude(t, "failed-turn")
	var flags []string
	command := func(ctx context.Context, executable string, args ...string) *exec.Cmd {
		if args[0] == "--print" {
			flags = append(flags, args[len(args)-1])
		}
		return fake(ctx, executable, args...)
	}
	claude, err := open(ctx, command, harness.Options{}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer claude.Close()
	id := claude.ID()
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
		t.Fatalf("ID before the first turn = %q", id)
	}
	for range 2 {
		if result, err := claude.Turn(ctx, "work"); err == nil || !strings.Contains(err.Error(), "provider diagnostic") || result != "" || claude.ID() != id {
			t.Fatalf("failed turn = %q, %v, ID = %q", result, err, claude.ID())
		}
	}
	if !reflect.DeepEqual(flags, []string{"--session-id=" + id, "--resume=" + id}) {
		t.Fatalf("session flags = %v", flags)
	}
}

func TestClaudeModels(t *testing.T) {
	models, err := discover(context.Background(), fakeClaude(t, "models"))
	if err != nil || !reflect.DeepEqual(models.IDs, []string{"detected-provider-model"}) || !reflect.DeepEqual(models.Aliases, []string{"detected-alias"}) {
		t.Fatalf("models = %+v, err = %v", models, err)
	}
	models, err = discover(context.Background(), fakeClaude(t, "models-skills"))
	wantSkills := []harness.Skill{
		{Name: "deploy", Description: "Deploy app"},
		{Name: "review", Description: "Code review"},
	}
	if err != nil || !reflect.DeepEqual(models.IDs, []string{"detected-provider-model"}) || !reflect.DeepEqual(models.Aliases, []string{"detected-alias"}) || !reflect.DeepEqual(models.Skills, wantSkills) {
		t.Fatalf("models = %+v, err = %v", models, err)
	}
}

func TestClaudeSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fake := fakeClaude(t, "orchestrator")
	var turns [][]string
	var paths []string
	var toolNames []string
	command := func(ctx context.Context, executable string, args ...string) *exec.Cmd {
		if args[0] == "--print" && !slices.Contains(args, "--no-session-persistence") {
			turns = append(turns, args)
			for i, arg := range args {
				if strings.Contains(arg, "test-secret") || arg == "--strict-mcp-config" {
					t.Fatalf("unexpected Claude Code argument %q", arg)
				}
				if arg != "--mcp-config" {
					continue
				}
				path := args[i+1]
				paths = append(paths, path)
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var config struct {
					Servers map[string]struct {
						Command string            `json:"command"`
						Args    []string          `json:"args"`
						Env     map[string]string `json:"env"`
					} `json:"mcpServers"`
				}
				if err := json.Unmarshal(data, &config); err != nil || len(config.Servers) != 1 {
					t.Fatalf("invalid session MCP configuration: %v", err)
				}
				for name, server := range config.Servers {
					toolNames = append(toolNames, name)
					if !strings.HasPrefix(name, "relay_") || server.Command != "relay-executable" ||
						!reflect.DeepEqual(server.Args, []string{"mcp"}) ||
						!reflect.DeepEqual(server.Env, map[string]string{"RELAY_ENDPOINT": "test-endpoint", "RELAY_SECRET": "test-secret"}) {
						t.Fatal("incorrect session MCP configuration")
					}
				}
			}
		}
		return fake(ctx, executable, args...)
	}
	var progress []string
	var activities []harness.ActivityEvent
	report := func(tool string) { progress = append(progress, tool) }
	activity := func(e harness.ActivityEvent) { activities = append(activities, e) }
	claude, err := open(ctx, command, harness.Options{Executable: "relay-executable", Endpoint: "test-endpoint", Secret: "test-secret", Host: harnesstest.Host{OnProgress: report, OnActivity: activity}}, "requested-model", "")
	if err != nil {
		t.Fatal(err)
	}
	defer claude.Close()
	id := claude.ID()
	for _, input := range []string{"first", "second"} {
		answer, err := claude.Turn(ctx, input)
		if err != nil || answer != "finished" || claude.Model() != "observed-provider-model" || claude.ID() != id {
			t.Fatalf("turn %q returned %q, %q, %q, %v", input, answer, claude.Model(), claude.ID(), err)
		}
	}
	if want := []string{"Bash: go test ./... [redacted]", "", "Bash: go test ./... [redacted]", ""}; !reflect.DeepEqual(progress, want) {
		t.Fatalf("progress = %q", progress)
	}
	wantAct := []harness.ActivityEvent{
		{ID: "t1", Label: "Bash: go test ./... [redacted]", Done: false},
		{ID: "t1", Label: "Bash: go test ./... [redacted]", Done: true},
		{ID: "t1", Label: "Bash: go test ./... [redacted]", Done: false},
		{ID: "t1", Label: "Bash: go test ./... [redacted]", Done: true},
	}
	if !reflect.DeepEqual(activities, wantAct) {
		t.Fatalf("activities = %+v, want %+v", activities, wantAct)
	}
	claude.Close()
	if _, err := claude.Turn(ctx, "after close"); !errors.Is(err, context.Canceled) {
		t.Fatalf("closed session returned %v", err)
	}
	worker, err := open(ctx, command, harness.Options{}, "", id)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	if _, err := worker.Turn(ctx, "resumed"); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || toolNames[0] != toolNames[1] {
		t.Fatalf("expected two turns with one stable session server name, got %v", toolNames)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temporary MCP configuration still exists: %v", err)
		}
	}
	allowed := "--allowedTools=" + strings.Join(readOnlyTools(toolNames[0]), ",")
	for i, want := range [][]string{
		{"--allow-dangerously-skip-permissions", "--model=requested-model", "--session-id=" + id, "--mcp-config", paths[0], allowed},
		{"--allow-dangerously-skip-permissions", "--model=requested-model", "--resume=" + id, "--mcp-config", paths[1], allowed},
		{"--allow-dangerously-skip-permissions", "--resume=" + id},
	} {
		if got := turns[i][7:]; !reflect.DeepEqual(got, want) {
			t.Fatalf("turn %d flags = %v, want %v", i, got, want)
		}
	}
}

func TestClaudeCancel(t *testing.T) {
	scenario := "hang"
	var flags [][]string
	missing := false
	command := func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if args[0] == "--print" && !slices.Contains(args, "--no-session-persistence") {
			flags = append(flags, args[7:])
		}
		if missing && slices.Contains(args, "--no-session-persistence") {
			args = append(args, "--resume=missing-id")
		}
		return fakeClaude(t, scenario)(ctx, name, args...)
	}
	for _, missing = range []bool{false, true} {
		scenario, flags = "hang", nil
		claude, err := open(t.Context(), command, harness.Options{}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()
		id := claude.ID()
		testkit.CancelWithChild(t, func(ctx context.Context) error {
			_, err := claude.Turn(ctx, "first")
			return err
		})
		if !claude.Alive() {
			t.Fatal("cancelled session reported dead")
		}
		scenario = "orchestrator"
		if answer, err := claude.Turn(t.Context(), "second"); err != nil || answer != "finished" {
			t.Fatalf("next turn = %q, %v", answer, err)
		}
		want := "--resume=" + id
		if missing {
			want = "--session-id=" + claude.ID()
		}
		if (claude.ID() != id) != missing || len(flags) != 2 || flags[1][0] != "--allow-dangerously-skip-permissions" || flags[1][1] != want {
			t.Fatalf("missing = %t, ID = %q, flags = %v", missing, claude.ID(), flags)
		}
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

func TestClaudeModes(t *testing.T) {
	for _, test := range []struct {
		mode     harness.Mode
		reported string
		flags    []string
		fails    bool
	}{
		{harness.ModeAsk, "default", []string{"--permission-mode=manual", `--settings={"permissions":{"ask":["Bash","PowerShell","Edit","Write","NotebookEdit"]}}`, "--allow-dangerously-skip-permissions"}, false},
		{harness.ModeAuto, "auto", []string{"--permission-mode=auto", "--allow-dangerously-skip-permissions"}, false},
		{harness.ModeYolo, "bypassPermissions", []string{"--permission-mode=bypassPermissions", "--allow-dangerously-skip-permissions"}, false},
		{harness.ModeAsk, "bypassPermissions", nil, true},
		{harness.ModeAuto, "default", nil, true},
	} {
		t.Setenv("RELAY_TEST_MODE", test.reported)
		var flags []string
		fake := fakeClaude(t, "orchestrator")
		command := func(ctx context.Context, name string, args ...string) *exec.Cmd {
			flags = args
			return fake(ctx, name, args...)
		}
		claude, err := open(t.Context(), command, harness.Options{Mode: test.mode}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()
		_, err = claude.Turn(t.Context(), "hello")
		if test.fails != (err != nil) || test.fails && !strings.Contains(err.Error(), "did not apply the "+string(test.mode)+" mode") {
			t.Fatalf("%s reported as %s: %v", test.mode, test.reported, err)
		}
		if !test.fails && !reflect.DeepEqual(flags[7:len(flags)-1], test.flags) {
			t.Fatalf("flags = %q", flags)
		}
	}
}

func TestClaudeLiveModeSwitching(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	t.Run("idle returns ErrLiveModeUnsupported", func(t *testing.T) {
		claude, err := open(ctx, fakeClaude(t, "live-mode"), harness.Options{Mode: harness.ModeAsk}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()
		if err := claude.SetMode(ctx, harness.ModeAuto); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("idle SetMode = %v, want ErrLiveModeUnsupported", err)
		}
	})

	t.Run("switches ask -> auto -> yolo -> ask mid-turn and emits yolo activity", func(t *testing.T) {
		t.Setenv("RELAY_TEST_MODE", "default")
		started := make(chan struct{}, 1)
		var activities []harness.ActivityEvent
		opts := harness.Options{
			Mode:   harness.ModeAsk,
			Secret: "test-secret",
			Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) {
				activities = append(activities, e)
				if !e.Done {
					select {
					case started <- struct{}{}:
					default:
					}
				}
			}},
		}
		claude, err := open(ctx, fakeClaude(t, "live-mode"), opts, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()

		type turnResult struct {
			text string
			err  error
		}
		done := make(chan turnResult, 1)
		go func() {
			text, err := claude.Turn(ctx, "work")
			done <- turnResult{text, err}
		}()

		<-started
		for _, next := range []harness.Mode{harness.ModeAuto, harness.ModeYolo, harness.ModeAsk} {
			if err := claude.SetMode(ctx, next); err != nil {
				t.Fatalf("SetMode(%s) = %v", next, err)
			}
		}
		res := <-done
		if res.err != nil || res.text != "auto,bypassPermissions,manual" {
			t.Fatalf("turn = %q, %v", res.text, res.err)
		}
		wantAct := []harness.ActivityEvent{
			{ID: "m1", Label: "Bash: echo [redacted]", Done: false},
			{ID: "m1", Label: "Bash: echo [redacted]", Done: true},
		}
		if !reflect.DeepEqual(activities, wantAct) {
			t.Fatalf("activities = %+v, want %+v", activities, wantAct)
		}
	})

	t.Run("blocks live switch into ask when launched without ask rules", func(t *testing.T) {
		t.Setenv("RELAY_TEST_MODE", "auto")
		started := make(chan struct{}, 1)
		opts := harness.Options{
			Mode: harness.ModeAuto,
			Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) {
				if !e.Done {
					select {
					case started <- struct{}{}:
					default:
					}
				}
			}},
		}
		claude, err := open(ctx, fakeClaude(t, "live-mode"), opts, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()

		done := make(chan error, 1)
		go func() {
			_, err := claude.Turn(ctx, "work")
			done <- err
		}()
		<-started
		if err := claude.SetMode(ctx, harness.ModeAsk); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("SetMode(ask) from auto launch = %v, want ErrLiveModeUnsupported", err)
		}
		for _, next := range []harness.Mode{harness.ModeYolo, harness.ModeAuto, harness.ModeYolo} {
			if err := claude.SetMode(ctx, next); err != nil {
				t.Fatalf("SetMode(%s) = %v", next, err)
			}
		}
		if err := <-done; err != nil {
			t.Fatalf("turn err = %v", err)
		}
	})

	t.Run("reports rejected control_response as ErrModeRejected", func(t *testing.T) {
		started := make(chan struct{}, 1)
		opts := harness.Options{Mode: harness.ModeAsk, Host: harnesstest.Host{OnActivity: func(harness.ActivityEvent) { started <- struct{}{} }}}
		claude, err := open(ctx, fakeClaude(t, "live-mode-reject"), opts, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()

		done := make(chan error, 1)
		go func() {
			_, err := claude.Turn(ctx, "work")
			done <- err
		}()
		<-started
		err = claude.SetMode(ctx, harness.ModeAuto)
		if !errors.Is(err, harness.ErrModeRejected) || !strings.Contains(err.Error(), "permission mode forbidden") {
			t.Fatalf("SetMode error = %v", err)
		}
		if turnErr := <-done; turnErr != nil {
			t.Fatalf("turn err = %v", turnErr)
		}
	})

	t.Run("emits activity in yolo mode", func(t *testing.T) {
		t.Setenv("RELAY_TEST_MODE", "bypassPermissions")
		var activities []harness.ActivityEvent
		claude, err := open(ctx, fakeClaude(t, "orchestrator"), harness.Options{
			Mode:   harness.ModeYolo,
			Secret: "test-secret",
			Host:   harnesstest.Host{OnActivity: func(e harness.ActivityEvent) { activities = append(activities, e) }},
		}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()
		if _, err := claude.Turn(ctx, "work"); err != nil {
			t.Fatal(err)
		}
		want := []harness.ActivityEvent{
			{ID: "t1", Label: "Bash: go test ./... [redacted]", Done: false},
			{ID: "t1", Label: "Bash: go test ./... [redacted]", Done: true},
		}
		if !reflect.DeepEqual(activities, want) {
			t.Fatalf("yolo activities = %+v, want %+v", activities, want)
		}
	})
}

func TestClaudeUsage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	t.Run("parses five_hour, seven_day, and model-scoped limits skipping unrelated frames", func(t *testing.T) {
		got := usage(ctx, fakeClaude(t, "usage"))
		t5h, _ := time.Parse(time.RFC3339, "2026-12-22T20:00:00Z")
		t7d, _ := time.Parse(time.RFC3339, "2026-12-28T00:00:00Z")
		want := harness.ProviderUsage{
			Provider: "claude",
			Plan:     "max",
			Groups: []harness.UsageGroup{
				{
					Windows: []harness.UsageWindow{
						{Label: "5h", UsedPercent: 21.5, ResetsAt: t5h},
						{Label: "weekly", UsedPercent: 64, ResetsAt: t7d},
					},
				},
				{
					Name: "opus",
					Windows: []harness.UsageWindow{
						{Label: "weekly", UsedPercent: 12.5, ResetsAt: t7d},
					},
				},
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("usage = %+v, want %+v", got, want)
		}
	})

	t.Run("handles rate_limits_available false as non-fatal note", func(t *testing.T) {
		got := usage(ctx, fakeClaude(t, "usage-unavailable"))
		if got.Err != "" || got.Plan != "pro" || got.Note == "" || len(got.Groups) != 0 {
			t.Fatalf("usage-unavailable = %+v", got)
		}
	})

	t.Run("handles unsupported get_usage control_response as non-fatal note", func(t *testing.T) {
		got := usage(ctx, fakeClaude(t, "usage-error"))
		if got.Err != "" || !strings.Contains(got.Note, "get_usage unsupported") || len(got.Groups) != 0 {
			t.Fatalf("usage-error = %+v", got)
		}
	})

	t.Run("reports auth error when not on Claude subscription", func(t *testing.T) {
		got := usage(ctx, fakeClaude(t, "api-key"))
		if !strings.Contains(got.Err, "without a Claude subscription") {
			t.Fatalf("api-key usage = %+v", got)
		}
	})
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

func TestClaudeCloseWaitsForTurn(t *testing.T) {
	claude, err := open(t.Context(), fakeClaude(t, "hang"), harness.Options{}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	testkit.CancelWithChild(t, func(ctx context.Context) error {
		finished := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			claude.Close()
			select {
			case <-finished:
			case <-time.After(time.Second):
				t.Error("Close returned before the turn ended")
			}
		})
		defer stop()
		_, err := claude.Turn(context.WithoutCancel(ctx), "first")
		close(finished)
		return err
	})
}

func TestClaudeSetModeDuringOpenPermission(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	asked, release := make(chan struct{}), make(chan struct{})
	claude, err := open(ctx, fakeClaude(t, "blocked-permission"), harness.Options{Mode: harness.ModeAsk, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool {
		close(asked)
		<-release
		return true
	}}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer claude.Close()
	done := make(chan error, 1)
	go func() {
		_, err := claude.Turn(ctx, "work")
		done <- err
	}()
	<-asked
	err = claude.SetMode(ctx, harness.ModeAuto)
	close(release)
	if err != nil {
		t.Fatalf("SetMode during an open prompt = %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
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

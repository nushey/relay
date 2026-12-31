package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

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
		switch scenario {
		case "api-key":
			fmt.Println(`{"loggedIn":true,"authMethod":"api_key"}`)
		case "auth-signed-out":
			fmt.Println(`{"loggedIn":false}`)
			os.Exit(1)
		case "auth-failed":
			fmt.Fprintln(os.Stderr, "probe diagnostic")
			os.Exit(3)
		case "auth-failed-signed-in":
			fmt.Println(`{"loggedIn":true,"authMethod":"claude.ai"}`)
			os.Exit(3)
		case "auth-malformed":
			fmt.Println("not json")
		case "auth-empty":
			fmt.Println("{}")
		case "auth-null":
			fmt.Println(`{"loggedIn":null}`)
		default:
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
	if scenario == "blocked" {
		_, _ = os.Stdin.Read(make([]byte, 1))
		testkit.HangWithChild()
	}
	if scenario == "flood" {
		for range harnesstest.FloodFrames {
			fmt.Printf(`{"type":"system","subtype":"hook_started","output":%q}`+"\n", harnesstest.FloodPad)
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
		switch scenario {
		case "init-other-request":
			fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"other"}}`)
			os.Exit(0)
		case "init-error":
			fmt.Println(`{"type":"control_response","response":{"subtype":"error","request_id":"relay-init","error":"refused test-secret"}}`)
			os.Exit(0)
		case "init-error-result":
			fmt.Println(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["broken test-secret"]}`)
			os.Exit(0)
		}
		if scenario == "mcp-leaky-init" {
			fmt.Printf(`{"type":"control_response","response":{"subtype":"error","request_id":"relay-init","error":%q}}`+"\n", harnesstest.MCPLeaks+" test-secret")
			os.Exit(0)
		}
		if strings.HasPrefix(scenario, "mcp-") {
			mcpProcess(decoder, scenario, args)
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
			fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"relay-init","response":{"models":[{"value":"detected-alias","resolvedModel":"detected-provider-model","displayName":"Detected Model","supportsEffort":true,"supportedEffortLevels":["low","high"]},{"value":"detected-provider-model"},{"value":"other-alias","resolvedModel":"detected-provider-model"},{"value":"detected-alias","resolvedModel":"detected-provider-model"},{"value":"unsupported-model","supportsEffort":false,"supportedEffortLevels":["low"]},{"value":"no-levels-model","supportsEffort":true}]}}}`)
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
	case "mcp-turn":
		fmt.Printf(`{"type":"system","subtype":"init","session_id":%q,"permissionMode":"default"}`+"\n", session)
		fmt.Println(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"w1","name":"Bash","input":{"command":"wait"}}]}}`)
		fmt.Println(`{"type":"control_request","request_id":"wait-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"wait"}}}`)
		var decision json.RawMessage
		if decoder.Decode(&decision) != nil || !strings.Contains(string(decision), `"behavior":"allow"`) {
			os.Exit(43)
		}
		fmt.Printf(`{"type":"result","subtype":"success","result":%q,"session_id":%q}`+"\n", harnesstest.MCPTurnReply, session)
		finishTurn(decoder, scenario)
		os.Exit(0)
	case "effort":
		effort := "omitted"
		for _, arg := range args {
			if value, ok := strings.CutPrefix(arg, "--effort="); ok {
				effort = value
			}
		}
		fmt.Printf(`{"type":"system","subtype":"init","session_id":%q}`+"\n", session)
		fmt.Printf(`{"type":"result","subtype":"success","result":%q,"session_id":%q}`+"\n", effort, session)
		finishTurn(decoder, scenario)
		os.Exit(0)
	case "unknown-effort":
		if slices.Contains(args, "--effort=bogus") {
			fmt.Fprintln(os.Stderr, unknownEffortWarning)
		}
		fmt.Printf(`{"type":"result","subtype":"success","result":"finished","session_id":%q}`+"\n", session)
		finishTurn(decoder, scenario)
		os.Exit(0)
	case "context-late-warning":
		fmt.Printf(`{"type":"result","subtype":"success","result":"finished","session_id":%q}`+"\n", session)
		finishTurn(decoder, scenario)
		os.Exit(0)
	case "flood":
		var content string
		if json.Unmarshal(request.Message.Content, &content) != nil || len(content) != harnesstest.FloodInput {
			os.Exit(42)
		}
		fmt.Printf(`{"type":"result","subtype":"success","result":%q,"session_id":%q}`+"\n", harnesstest.FloodReply, session)
		finishTurn(decoder, scenario)
		os.Exit(0)
	case "hang":
		fmt.Printf(`{"type":"system","subtype":"init","session_id":%q}`+"\n", session)
		child := testkit.StartChild()
		fmt.Println(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"h1","name":"Bash","input":{"command":"wait"}}]}}`)
		_ = child.Wait()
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
		finishTurn(decoder, scenario)
		os.Exit(0)
	case "bad-request", "bad-request-eof", "no-request-id", "no-request-id-eof":
		id, subtype := "bad-1", "1"
		if strings.HasPrefix(scenario, "no-request-id") {
			id, subtype = "", `"can_use_tool"`
		}
		fmt.Printf(`{"type":"control_request","request_id":%q,"request":{"subtype":%s,"tool_name":"Edit","input":{"content":%q}}}`+"\n", id, subtype, strings.Repeat("a", 8<<20))
		if !strings.HasSuffix(scenario, "-eof") {
			fmt.Println(`{"type":"result","subtype":"success","result":"finished"}`)
		}
		os.Exit(0)
	case "exit-during-approval":
		fmt.Printf(`{"type":"system","subtype":"init","session_id":%q,"permissionMode":"default"}`+"\n", session)
		fmt.Println(`{"type":"control_request","request_id":"stale-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`)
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
		finishTurn(decoder, scenario)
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
		finishTurn(decoder, scenario)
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
		finishTurn(decoder, scenario)
		os.Exit(0)
	case "held-success", "held-error", "held-cancel":
		heldProcess(scenario)
		finishTurn(decoder, scenario)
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
		finishTurn(decoder, scenario)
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
	if scenario == "deny" {
		fmt.Println(`{"type":"assistant","message":{"model":"observed-provider-model","content":[{"type":"tool_use","id":"d1","name":"Bash","input":{"command":"echo test-secret"}}]}}`)
		fmt.Println(`{"type":"system","subtype":"permission_denied","tool_name":"Bash","tool_use_id":"d1","message":"Denied"}`)
	}
	fmt.Println(`{"type":"assistant","parent_tool_use_id":"child-use","message":{"model":"child-model"}}`)
	fmt.Println(`{"type":"result","subtype":"success","result":"finished"}`)
	finishTurn(decoder, scenario)
	if scenario == "failed-exit" {
		fmt.Fprint(os.Stderr, strings.Repeat("old ", 1000)+"key bridge-secret\nlast diagnostic")
		os.Exit(19)
	}
	os.Exit(0)
}

func mcpProcess(decoder *json.Decoder, scenario string, args []string) {
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--no-session-persistence") || strings.Contains(joined, "--mcp-config") {
		os.Exit(50)
	}
	fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"relay-init","response":{"models":[]}}}`)
	reply := func(body string) {
		fmt.Printf(`{"type":"control_response","response":{"request_id":"relay-mcp",%s}}`+"\n", body)
	}
	for poll := 1; ; poll++ {
		var request frame
		if decoder.Decode(&request) != nil {
			os.Exit(0)
		}
		if request.Type != "control_request" || request.RequestID != "relay-mcp" || !strings.Contains(string(request.Request), `"mcp_status"`) {
			os.Exit(51)
		}
		servers := func(connectorsPending bool, list string) {
			reply(fmt.Sprintf(`"subtype":"success","response":{"mcpServers":[%s],"connectorsPending":%t}`, list, connectorsPending))
		}
		switch scenario {
		case "mcp-settled":
			if poll > 1 {
				os.Exit(52)
			}
			servers(false, `{"name":"web","status":"failed","transport":"http","error":"denied test-secret","config":{"url":"https://hidden.invalid","headers":{"Authorization":"hidden-header"}}},`+
				`{"name":"empty","status":"connected","tools":[]},`+
				`{"name":"docs","status":"connected","transport":"stdio","tools":[{"name":"a"},{"name":"b"}],"config":{"command":"hidden-command","args":["hidden-arg"],"env":{"KEY":"hidden-env"}}}`)
		case "mcp-server-pending", "mcp-connectors-pending":
			status, connectorsPending := "connected", false
			if poll < 3 {
				if scenario == "mcp-server-pending" {
					status = "pending"
				} else {
					connectorsPending = true
				}
			}
			servers(connectorsPending, fmt.Sprintf(`{"name":"docs","status":%q,"tools":[%s{}]}`, status, strings.Repeat("{},", poll-1)))
		case "mcp-stuck":
			servers(false, fmt.Sprintf(`{"name":"docs","status":"pending","tools":[%s{}]}`, strings.Repeat("{},", poll-1)))
		case "mcp-waiting":
			servers(false, `{"name":"docs","status":"pending"}`)
			testkit.HangWithChild()
		case "mcp-silent":
			testkit.HangWithChild()
		case "mcp-leaky":
			servers(false, fmt.Sprintf(`{"name":"web","status":"failed","error":%q}`, harnesstest.MCPLeaks+" test-secret"))
		case "mcp-leaky-error":
			reply(fmt.Sprintf(`"subtype":"error","error":%q`, harnesstest.MCPLeaks+" test-secret"))
		case "mcp-leaky-exit":
			fmt.Fprintln(os.Stderr, harnesstest.MCPLeaks+" test-secret")
			os.Exit(53)
		case "mcp-error":
			reply(`"subtype":"error","error":"unsupported test-secret"`)
		case "mcp-malformed":
			reply(`"subtype":"success","response":{"mcpServers":"none"}`)
		case "mcp-exit":
			fmt.Fprintln(os.Stderr, "crashed test-secret")
			os.Exit(53)
		}
	}
}

const unknownEffortWarning = "Warning: Unknown --effort value 'bogus' — ignoring it and using the default effort."

func finishTurn(decoder *json.Decoder, scenario string) {
	var request frame
	err := decoder.Decode(&request)
	if scenario == "context-unasked" && err == nil {
		os.Exit(41)
	}
	if err == nil && request.RequestID == "relay-context" {
		reply := func(body string) {
			fmt.Printf(`{"type":"control_response","response":{"request_id":"relay-context",%s}}`+"\n", body)
		}
		const usage = `"subtype":"success","response":{"totalTokens":1200,"rawMaxTokens":200000}`
		switch scenario {
		case "context-silent":
		case "context-late-warning":
			fmt.Fprintln(os.Stderr, unknownEffortWarning)
		case "context-exit":
			os.Exit(0)
		case "context-error":
			reply(`"subtype":"error","error":"unsupported"`)
		case "context-malformed":
			reply(`"subtype":"success","response":{"totalTokens":"many"}`)
		case "context-garbage":
			fmt.Println(`not-json`)
		case "context-permission":
			fmt.Println(`{"type":"control_request","request_id":"late-1","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{"file_path":"file.txt"}}}`)
			var answer struct {
				Type string `json:"type"`
			}
			if decoder.Decode(&answer) != nil || answer.Type != "control_response" {
				os.Exit(40)
			}
			reply(usage)
		default:
			reply(usage)
		}
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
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
	finishTurn(decoder, scenario)
}

func heldProcess(scenario string) {
	text := func(id, value string) {
		fmt.Printf(`{"type":"assistant","message":{"id":%q,"content":[{"type":"text","text":%q}]}}`+"\n", id, value)
	}
	hidden := func() {
		fmt.Println(`{"type":"assistant","parent_tool_use_id":"child","message":{"id":"c","content":[{"type":"text","text":"nested"}]}}`)
		fmt.Println(`{"type":"assistant","message":{"id":"s","model":"<synthetic>","content":[{"type":"text","text":"synthetic"}]}}`)
		fmt.Println(`{"type":"assistant","error":"server_error","message":{"id":"e","content":[{"type":"text","text":"failure"}]}}`)
		fmt.Println(`{"type":"user","parent_tool_use_id":"child","message":{"content":"child feedback"}}`)
	}
	fmt.Println(`{"type":"assistant","message":{"id":"m1","content":[{"type":"thinking","thinking":"private"}]}}`)
	text("m1", "Found test-secret.")
	hidden()
	switch scenario {
	case "held-error":
		fmt.Println(`{"type":"result","subtype":"error_during_execution","is_error":true}`)
	case "held-cancel":
		fmt.Println(`{"type":"control_request","request_id":"stop","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{"file_path":"file.txt"}}}`)
	default:
		fmt.Println(`{"type":"user","message":{"content":"Stop hook feedback"}}`)
		text("m2", "The fix is in place.")
		hidden()
		text("m3", "Risks: none.")
		text("m3", "Risks: none.")
		fmt.Println(`{"type":"result","subtype":"success","result":"Risks: none."}`)
	}
}

func runTestTurn(ctx context.Context, command launcher, args []string, expected, task string, options harness.Options, server string) (string, string, string, error) {
	return runTurn(ctx, command, args, expected, task, options, server, func(*activeTurn) {})
}

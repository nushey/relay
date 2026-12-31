package codex

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/process"
	"github.com/nushey/relay/internal/testkit"
)

func TestSurvivingChild(t *testing.T) { testkit.SurvivingChild() }

func openTest(t *testing.T, mode string, options harness.Options) (*agent, error) {
	t.Helper()
	command, program := testCommand(t, mode)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	if mode == "quota" || mode == "spend" {
		return open(ctx, command, options, "", "")
	}
	resume := ""
	switch mode {
	case "resume", "effort-resume":
		resume = "thread-1"
	case "missing", "mismatch":
		resume = "missing-thread"
	}
	options.Executable, options.Endpoint, options.Secret = program, "bridge-endpoint", "bridge-secret"
	return open(ctx, command, options, "requested-model", resume)
}

func testCommand(t *testing.T, mode string) (func(context.Context, string, ...string) *exec.Cmd, string) {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if name != "codex" || !reflect.DeepEqual(args, []string{"app-server", "--stdio"}) {
			t.Fatalf("command = %q %v", name, args)
		}
		return exec.CommandContext(ctx, program, "-test.run=^TestCodexProcess$", "--", mode)
	}
	return command, program
}

func TestCodexProcess(t *testing.T) {
	if len(os.Args) < 4 || os.Args[2] != "--" {
		return
	}
	mode := os.Args[3]
	if mode == "record" {
		recordReplies(os.Args[4:])
	}
	if mode == "sqlite" {
		fmt.Fprintln(os.Stderr, "Error: failed to initialize sqlite state runtime under private-path")
		os.Exit(1)
	}
	in := json.NewDecoder(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	read := func(method string) rpcMessage {
		var message rpcMessage
		if err := in.Decode(&message); err != nil || message.Method != method {
			fmt.Fprintf(os.Stderr, "expected %s, got %s (%v)\n", method, message.Method, err)
			os.Exit(2)
		}
		return message
	}
	write := func(message map[string]any) {
		if err := out.Encode(message); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	reply := func(request rpcMessage, result any) {
		write(map[string]any{"id": request.ID, "result": result})
	}
	notify := func(method string, params any) {
		write(map[string]any{"method": method, "params": params})
	}

	reply(read("initialize"), map[string]any{})
	read("initialized")
	auth := read("account/read")
	if string(auth.Params) != `{"refreshToken":false}` {
		os.Exit(2)
	}
	if mode == "apiKey" {
		reply(auth, map[string]any{"account": map[string]string{"type": "apiKey"}})
		os.Exit(0)
	}
	reply(auth, map[string]any{"account": map[string]string{"type": "chatgpt"}})
	if mode == "usage" || mode == "usage-empty" || mode == "usage-error" {
		req := read("account/rateLimits/read")
		if string(req.Params) != `{}` {
			os.Exit(2)
		}
		switch mode {
		case "usage-empty":
			reply(req, map[string]any{})
		case "usage-error":
			write(map[string]any{"id": req.ID, "error": map[string]any{"code": -32603, "message": "rate limits unavailable"}})
		default:
			reply(req, map[string]any{
				"rateLimits": map[string]any{
					"limitId":   "codex",
					"limitName": "Codex",
					"planType":  "pro",
					"primary":   map[string]any{"usedPercent": 42.5, "windowDurationMins": 300, "resetsAt": 1766422800},
					"secondary": map[string]any{"usedPercent": 115, "windowDurationMins": 10080, "resetsAt": 1766937600},
				},
				"rateLimitsByLimitId": map[string]any{
					"codex": map[string]any{
						"limitId":   "codex",
						"limitName": "Codex",
						"planType":  "pro",
						"primary":   map[string]any{"usedPercent": 42.5, "windowDurationMins": 300, "resetsAt": 1766422800},
					},
					"codex_spark": map[string]any{
						"limitId":   "codex_spark",
						"limitName": "Codex Spark",
						"primary":   map[string]any{"usedPercent": -5, "windowDurationMins": 1440},
						"secondary": map[string]any{"usedPercent": 10, "windowDurationMins": 90},
					},
				},
			})
		}
		os.Exit(0)
	}
	if mode == "models" || mode == "models-skills" || mode == "models-skills-error" {
		first := read("model/list")
		if string(first.Params) != `{"includeHidden":false}` {
			os.Exit(2)
		}
		reply(first, map[string]any{"nextCursor": "second-page", "data": []any{
			map[string]any{"id": "preset-one", "model": "model-one", "displayName": "Model One", "inputModalities": []string{"text"}, "defaultReasoningEffort": "medium",
				"supportedReasoningEfforts": []map[string]string{{"reasoningEffort": "low"}, {"reasoningEffort": "medium"}, {"reasoningEffort": "ultra"}, {"reasoningEffort": "persistent"}}},
			map[string]any{"id": "hidden", "hidden": true},
			map[string]any{"id": "image-only", "inputModalities": []string{"image"}},
		}})
		second := read("model/list")
		if string(second.Params) != `{"cursor":"second-page","includeHidden":false}` {
			os.Exit(2)
		}
		reply(second, map[string]any{"nextCursor": nil, "data": []any{
			map[string]any{"id": "preset-one", "model": "model-one"},
			map[string]any{"id": "model-two"},
			map[string]any{},
		}})
		if mode == "models-skills" || mode == "models-skills-error" {
			req := read("skills/list")
			var params struct {
				CWDs []string `json:"cwds"`
			}
			if err := json.Unmarshal(req.Params, &params); err != nil || len(params.CWDs) != 1 || params.CWDs[0] == "" {
				os.Exit(2)
			}
			if mode == "models-skills-error" {
				write(map[string]any{"id": req.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
			} else {
				reply(req, map[string]any{"data": []any{
					map[string]any{"skills": []any{
						map[string]any{"name": "beta", "description": "Long beta", "enabled": true},
						map[string]any{"name": "disabled", "description": "Skip", "enabled": false},
						map[string]any{"name": "alpha", "description": "Long alpha", "shortDescription": "Short\n  alpha"},
						map[string]any{"name": "alpha", "description": "Duplicate"},
					}},
				}})
			}
		}
		os.Exit(0)
	}
	method := "thread/start"
	if mode == "resume" || mode == "missing" || mode == "mismatch" || mode == "effort-resume" {
		method = "thread/resume"
	}
	thread := read(method)
	if strings.HasPrefix(mode, "effort") {
		serveEffort(mode, thread, in, reply, write, notify)
	}
	if mode == "missing" {
		write(map[string]any{"id": thread.ID, "error": map[string]any{"code": -32600, "message": "no rollout found for thread id missing-thread"}})
		os.Exit(0)
	}
	var config struct {
		Model        string `json:"model"`
		ThreadID     string `json:"threadId"`
		ExcludeTurns bool   `json:"excludeTurns"`
		Config       map[string]struct {
			Command  string            `json:"command"`
			Args     []string          `json:"args"`
			Env      map[string]string `json:"env"`
			Required bool              `json:"required"`
		} `json:"config"`
	}
	if err := json.Unmarshal(thread.Params, &config); err != nil {
		os.Exit(2)
	}
	if mode == "quota" || mode == "spend" {
		if string(thread.Params) != `{}` {
			os.Exit(2)
		}
	} else if config.Model != "requested-model" || len(config.Config) != 1 {
		os.Exit(2)
	}
	if mode == "resume" && (config.ThreadID != "thread-1" || !config.ExcludeTurns) {
		os.Exit(2)
	}
	var bridge string
	for name, server := range config.Config {
		bridge = strings.TrimPrefix(name, "mcp_servers.")
		if !strings.HasPrefix(name, "mcp_servers.relay_") || server.Command != os.Args[0] || !server.Required ||
			!reflect.DeepEqual(server.Args, []string{"mcp"}) || !reflect.DeepEqual(server.Env, map[string]string{"RELAY_ENDPOINT": "bridge-endpoint", "RELAY_SECRET": "bridge-secret"}) {
			os.Exit(2)
		}
	}
	if strings.HasPrefix(mode, "policy:") {
		var policy map[string]any
		_ = json.Unmarshal(thread.Params, &policy)
		if cwd, _ := os.Getwd(); policy["cwd"] != nil && !testkit.SamePath(fmt.Sprint(policy["cwd"]), cwd) {
			fmt.Fprintln(os.Stderr, "unexpected cwd", policy["cwd"], cwd)
			os.Exit(2)
		}
		if got := fmt.Sprint(policy["approvalPolicy"], " ", policy["approvalsReviewer"], " ", policy["sandbox"]); got != strings.TrimPrefix(mode, "policy:") {
			fmt.Fprintln(os.Stderr, "unexpected policy", got)
			os.Exit(2)
		}
		applied := map[string]string{"read-only": "readOnly", "workspace-write": "workspaceWrite", "danger-full-access": "dangerFullAccess"}
		reply(thread, map[string]any{"thread": map[string]string{"id": "thread-1"}, "model": "requested-model",
			"approvalPolicy": policy["approvalPolicy"], "approvalsReviewer": policy["approvalsReviewer"], "sandbox": map[string]string{"type": applied[fmt.Sprint(policy["sandbox"])]}})
	} else if mode == "permissive" {
		reply(thread, map[string]any{"thread": map[string]string{"id": "thread-1"}, "model": "requested-model",
			"approvalPolicy": "never", "approvalsReviewer": "user", "sandbox": map[string]string{"type": "dangerFullAccess"}})
	}
	reply(thread, map[string]any{"thread": map[string]string{"id": "thread-1"}, "model": "requested-model"})

	if strings.HasPrefix(mode, "mcp") {
		resume := func(peeked []byte) { in = json.NewDecoder(io.MultiReader(bytes.NewReader(peeked), os.Stdin)) }
		serveMCP(mode, bridge, resume, read, reply, write, notify)
	}
	if mode == "flood" {
		for range harnesstest.FloodFrames {
			notify("thread/status/changed", map[string]string{"threadId": "other-thread", "pad": harnesstest.FloodPad})
		}
		start := read("turn/start")
		var params struct {
			Input []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		if json.Unmarshal(start.Params, &params) != nil || len(params.Input) != 1 || len(params.Input[0].Text) != harnesstest.FloodInput {
			os.Exit(2)
		}
		reply(start, map[string]any{"turn": map[string]string{"id": "turn-0", "status": "inProgress"}})
		notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": "turn-0", "item": map[string]string{"type": "agentMessage", "text": harnesstest.FloodReply}})
		notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]string{"id": "turn-0", "status": "completed"}})
		os.Exit(0)
	}
	if mode == "blocked" {
		_, _ = os.Stdin.Read(make([]byte, 1))
		testkit.HangWithChild()
	}
	for i, text := range []string{"delegate", "read result"} {
		start := read("turn/start")
		var params struct {
			ThreadID string `json:"threadId"`
			Input    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal(start.Params, &params); err != nil || params.ThreadID != "thread-1" || len(params.Input) != 1 || params.Input[0].Type != "text" || params.Input[0].Text != text {
			os.Exit(2)
		}
		turnID := fmt.Sprintf("turn-%d", i)
		if mode == "unphased" {
			message := func(turn, phase, text string) {
				notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": turn, "item": map[string]string{"type": "agentMessage", "phase": phase, "text": text}})
			}
			tool := func(method, id string) {
				notify(method, map[string]any{"threadId": "thread-1", "turnId": turnID, "item": map[string]string{"id": id, "type": "commandExecution", "command": id}})
			}
			approve := func(thread, turn, id string) {
				write(map[string]any{"id": id, "method": "item/commandExecution/requestApproval", "params": map[string]string{"command": id, "threadId": thread, "turnId": turn}})
				read("")
			}
			message("other-turn", "", "wrong turn")
			message(turnID, "", "I will run bridge-secret tests first.")
			tool("item/started", "c1")
			approve("thread-1", turnID, "c1")
			reply(start, map[string]any{"turn": map[string]string{"id": turnID}})
			tool("item/completed", "c1")
			message(turnID, "", "Tests failed, checking the lock.")
			tool("item/started", "c2")
			message(turnID, "", "I need permission.")
			approve("other-thread", turnID, "other-thread")
			approve("thread-1", "other-turn", "other-turn")
			approve("thread-1", turnID, "c3")
			message(turnID, "", "Permission noted.")
			message(turnID, "commentary", "Checking more")
			message(turnID, "", "Done")
			notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]string{"id": turnID, "status": "completed"}})
			os.Exit(0)
		}
		if mode == "messages" {
			message := func(thread, turn, phase, text string) {
				notify("item/completed", map[string]any{"threadId": thread, "turnId": turn, "item": map[string]string{"type": "agentMessage", "phase": phase, "text": text}})
			}
			message("other-thread", turnID, "commentary", "wrong thread")
			message("thread-1", "other-turn", "commentary", "wrong turn")
			message("thread-1", turnID, "commentary", "Checking bridge-secret")
			item := map[string]any{"threadId": "thread-1", "turnId": turnID, "item": map[string]any{"id": "t", "type": "fileChange", "changes": []map[string]string{{"path": "a.go"}}}}
			notify("item/started", item)
			write(map[string]any{"id": "edit", "method": "item/fileChange/requestApproval", "params": map[string]string{"itemId": "t", "threadId": "thread-1", "turnId": turnID}})
			read("")
			notify("item/completed", item)
			reply(start, map[string]any{"turn": map[string]string{"id": turnID}})
			message("thread-1", turnID, "partial_answer", "First finding")
			message("thread-1", turnID, "commentary", "Checking more")
			write(map[string]any{"id": "permission", "method": "item/commandExecution/requestApproval", "params": map[string]string{
				"command": "check the project", "threadId": "thread-1", "turnId": turnID,
			}})
			read("")
			message("thread-1", turnID, "final_answer", "Done")
			notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]string{"id": turnID, "status": "completed"}})
			os.Exit(0)
		}
		if mode == "early" || mode == "resume" {
			item := map[string]any{"type": "commandExecution", "id": "c1", "command": "pwsh -Command 'go vet bridge-secret'", "commandActions": []map[string]string{{"type": "unknown", "command": "go vet bridge-secret"}}}
			notify("item/started", map[string]any{"threadId": "other-thread", "turnId": turnID, "item": item})
			notify("item/started", map[string]any{"threadId": "thread-1", "turnId": turnID, "item": item})
			notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": turnID, "item": item})
			notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": turnID, "item": map[string]string{"type": "agentMessage", "text": "immediate"}})
			notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]string{"id": turnID, "status": "completed"}})
			reply(start, map[string]any{"turn": map[string]string{"id": turnID}})
			os.Exit(0)
		}
		reply(start, map[string]any{"turn": map[string]string{"id": turnID, "status": "inProgress"}})
		if mode == "stuck" {
			testkit.HangWithChild()
		}
		if mode == "cancel" || mode == "cancel-child" {
			if mode == "cancel-child" {
				testkit.StartChild()
			}
			notify("item/started", map[string]any{"threadId": "thread-1", "turnId": turnID, "item": map[string]string{"type": "commandExecution", "id": "c1", "command": "wait"}})
			interrupt := read("turn/interrupt")
			if string(interrupt.Params) != `{"threadId":"thread-1","turnId":"turn-0"}` {
				os.Exit(2)
			}
			reply(interrupt, map[string]any{})
			notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": turnID, "item": map[string]string{"type": "agentMessage", "text": "partial"}})
			notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]string{"id": turnID, "status": "interrupted"}})
			continue
		}
		if mode == "exit" {
			fmt.Fprint(os.Stderr, strings.Repeat("old ", 1000)+"key bridge-secret\nlast diagnostic")
			os.Exit(7)
		}
		if mode == "quota" || mode == "spend" {
			info := map[string]string{"quota": "usageLimitExceeded", "spend": "projectSpendLimitExceeded"}[mode]
			notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": turnID, "item": map[string]string{"type": "agentMessage", "text": "partial work"}})
			turn := map[string]any{"id": turnID, "status": "failed", "error": map[string]string{
				"message": "usage exhausted", "codexErrorInfo": info,
			}}
			notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": turn})
			os.Exit(0)
		}
		if mode == "question" {
			write(map[string]any{"id": "ask-1", "method": "item/tool/requestUserInput", "params": map[string]any{
				"threadId": "thread-1", "turnId": turnID, "itemId": "item-1", "isBlocking": true, "autoResolutionMs": nil,
				"questions": []any{
					map[string]any{"id": "scope", "header": "Scope", "question": "Which scope?", "isOther": true, "isSecret": false,
						"options": []map[string]string{{"label": "Narrow", "description": "Only this file"}, {"label": "Wide", "description": "Whole project"}}},
					map[string]any{"id": "token", "header": "Token", "question": "Paste bridge-secret", "isOther": false, "isSecret": true, "options": nil},
				},
			}})
			if answer := read(""); string(answer.ID) != `"ask-1"` || answer.Error != nil ||
				string(answer.Result) != `{"answers":{"scope":{"answers":["Narrow"]},"token":{"answers":["typed [redacted]"]}}}` {
				os.Exit(3)
			}
			write(map[string]any{"id": "ask-2", "method": "item/tool/requestUserInput", "params": map[string]any{
				"threadId": "thread-1", "turnId": turnID, "itemId": "item-2", "isBlocking": true,
				"questions": []any{map[string]any{"id": "retry", "header": "Retry", "question": "Retry?", "options": nil}},
			}})
			if answer := read(""); string(answer.ID) != `"ask-2"` || answer.Error == nil || answer.Error.Code != -32800 || answer.Result != nil {
				os.Exit(4)
			}
			write(map[string]any{"id": 9, "method": "mcpServer/elicitation/request", "params": map[string]any{
				"threadId": "thread-1", "turnId": turnID, "serverName": "docs", "mode": "form", "message": "Sign in bridge-secret", "requestedSchema": map[string]any{"type": "object"},
			}})
			if answer := read(""); string(answer.ID) != `9` || string(answer.Result) != `{"_meta":null,"action":"cancel","content":null}` {
				os.Exit(5)
			}
		}
		if mode == "malformed" && i == 0 {
			write(map[string]any{"id": "bad", "method": "item/permissions/requestApproval", "params": []any{}})
			if answer := read(""); string(answer.ID) != `"bad"` || answer.Error == nil || answer.Error.Code != -32602 || answer.Result != nil {
				os.Exit(6)
			}
		}
		if i == 0 {
			write(map[string]any{"id": "permission", "method": "item/commandExecution/requestApproval", "params": map[string]string{
				"command": "check the project", "threadId": "thread-1", "turnId": turnID, "reason": "bridge-secret",
			}})
			decision := read("")
			if string(decision.ID) != `"permission"` || string(decision.Result) != `{"decision":"decline"}` {
				os.Exit(2)
			}
			notify("model/rerouted", map[string]string{"threadId": "thread-1", "turnId": turnID, "toModel": "reported-model"})
		}
		if mode == "question" {
			notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": turnID, "item": map[string]string{"type": "agentMessage", "text": "answer to " + text}})
			notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]string{"id": turnID, "status": "completed"}})
			os.Exit(0)
		}
		usage := func(threadID string, total int) {
			notify("thread/tokenUsage/updated", map[string]any{"threadId": threadID, "turnId": turnID, "tokenUsage": map[string]any{
				"total": map[string]int{"totalTokens": 9000}, "last": map[string]int{"totalTokens": total}, "modelContextWindow": 272000,
			}})
		}
		usage("thread-1", 1200)
		usage("other-thread", 5000)
		notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": turnID, "item": map[string]string{"type": "agentMessage", "text": "answer to " + text}})
		notify("turn/completed", map[string]any{"threadId": "other-thread", "turn": map[string]string{"id": turnID, "status": "failed"}})
		notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]string{"id": turnID, "status": "completed"}})
	}
	os.Exit(0)
}

func serveEffort(mode string, thread rpcMessage, in *json.Decoder, reply func(rpcMessage, any), write func(map[string]any), notify func(string, any)) {
	var opened struct {
		Config map[string]any `json:"config"`
	}
	if err := json.Unmarshal(thread.Params, &opened); err != nil {
		os.Exit(2)
	}
	requested := opened.Config["model_reasoning_effort"]
	reported := cmp.Or(requested, any("medium"))
	if mode == "effort-mismatch" {
		reported = "low"
	}
	reply(thread, map[string]any{"thread": map[string]string{"id": "thread-1"}, "model": "requested-model", "reasoningEffort": reported})
	for i := 0; ; i++ {
		var start rpcMessage
		if in.Decode(&start) != nil {
			os.Exit(0)
		}
		var params map[string]any
		if start.Method != "turn/start" || json.Unmarshal(start.Params, &params) != nil {
			os.Exit(2)
		}
		if message := map[any]string{"bogus": "unsupported reasoning effort", "broken": "internal failure"}[params["effort"]]; message != "" {
			write(map[string]any{"id": start.ID, "error": map[string]any{"code": -32600, "message": message}})
			continue
		}
		turnID := fmt.Sprintf("turn-%d", i)
		reply(start, map[string]any{"turn": map[string]string{"id": turnID}})
		notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": turnID, "item": map[string]string{"type": "agentMessage", "text": fmt.Sprint(len(opened.Config), " ", requested, " ", params["effort"])}})
		notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]string{"id": turnID, "status": "completed"}})
	}
}

func serveMCP(mode, bridge string, resume func([]byte), read func(string) rpcMessage, reply func(rpcMessage, any), write func(map[string]any), notify func(string, any)) {
	list := func(params string) rpcMessage {
		request := read("mcpServerStatus/list")
		if string(request.Params) != params {
			fmt.Fprintln(os.Stderr, "unexpected params", string(request.Params))
			os.Exit(2)
		}
		return request
	}
	const first = `{"detail":"toolsAndAuthOnly","threadId":"thread-1"}`
	const second = `{"cursor":"second-page","detail":"toolsAndAuthOnly","threadId":"thread-1"}`
	page := func(cursor any, servers ...any) map[string]any {
		return map[string]any{"data": servers, "nextCursor": cursor}
	}
	leaky := harnesstest.MCPLeaks + " bridge-secret"
	inventory := func() {
		reply(list(first), page("second-page",
			map[string]any{"name": "web", "runtimeStatus": "connected", "httpOrigin": "https://example.test", "httpUrl": "https://example.test/mcp?key=private",
				"tools": map[string]any{"search": map[string]any{}, "fetch": map[string]any{}}, "authStatus": "oAuth"},
			map[string]any{"name": "broken", "runtimeStatus": "failed", "tools": map[string]any{}, "toolsError": "rejected bridge-secret", "authStatus": "unsupported"},
		))
		reply(list(second), page(nil,
			map[string]any{"name": bridge, "runtimeStatus": "connected", "tools": map[string]any{"delegate": map[string]any{}}},
			map[string]any{"name": "cached", "runtimeStatus": "starting", "tools": map[string]any{"one": map[string]any{}}, "toolsError": "refresh failed"},
			map[string]any{"name": "login", "runtimeStatus": nil, "tools": map[string]any{}, "authStatus": "notLoggedIn"},
			map[string]any{"name": "omitted", "runtimeStatus": "connected"},
			map[string]any{"name": "idle", "runtimeStatus": nil, "tools": map[string]any{}, "authStatus": "unsupported"},
		))
	}
	command := func(id string) {
		notify("item/started", map[string]any{"threadId": "thread-1", "turnId": "turn-0", "item": map[string]string{"type": "commandExecution", "id": id, "command": "wait"}})
	}
	begin := func() {
		reply(read("turn/start"), map[string]any{"turn": map[string]string{"id": "turn-0"}})
	}
	approve := func() {
		write(map[string]any{"id": "permission", "method": "item/commandExecution/requestApproval", "params": map[string]string{"command": "wait", "threadId": "thread-1", "turnId": "turn-0"}})
	}
	complete := func() {
		notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": "turn-0", "item": map[string]string{"type": "agentMessage", "text": harnesstest.MCPTurnReply}})
		notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]string{"id": "turn-0", "status": "completed"}})
	}
	switch mode {
	case "mcp-blocked-write":
		begin()
		command("c1")
		peeked := make([]byte, 1)
		for peeked[0] != '{' {
			if _, err := os.Stdin.Read(peeked); err != nil {
				os.Exit(2)
			}
		}
		command("c2")
		gate, err := net.Dial("tcp", os.Getenv("RELAY_TEST_GATE"))
		if err != nil {
			os.Exit(2)
		}
		_, _ = io.Copy(io.Discard, gate)
		resume(peeked)
		read("pad")
		for _, request := range []rpcMessage{list(first), list(first)} {
			reply(request, page(nil, map[string]any{"name": "current", "runtimeStatus": "connected"}))
		}
		complete()
	case "mcp-turn-unanswered":
		begin()
		command("c1")
		list(first)
		complete()
	case "mcp-turn-exit":
		begin()
		command("c1")
		approve()
		list(first)
		os.Exit(0)
	case "mcp-turn-cancel":
		begin()
		command("c1")
		stale := list(first)
		command("c2")
		approve()
		read("")
		reply(stale, page(nil))
		complete()
	case "mcp-before-turn":
		list(first)
		command("c1")
		begin()
		complete()
	case "mcp-turn":
		begin()
		command("c1")
		inventory()
		approve()
		if decision := read(""); string(decision.Result) != `{"decision":"accept"}` {
			os.Exit(2)
		}
		complete()
	case "mcp-fail":
		write(map[string]any{"id": list(first).ID, "error": map[string]any{"code": -32603, "message": "inventory failed for bridge-secret"}})
	case "mcp-leaky":
		reply(list(first), page(nil, map[string]any{"name": "web", "runtimeStatus": "failed", "toolsError": leaky}))
	case "mcp-leaky-fail":
		write(map[string]any{"id": list(first).ID, "error": map[string]any{"code": -32603, "message": leaky}})
	case "mcp-cycle":
		reply(list(first), page("second-page"))
		reply(list(second), page("second-page"))
	case "mcp-cancel":
		stale := list(first)
		notify("item/started", map[string]any{"threadId": "thread-1", "item": map[string]string{"type": "commandExecution", "id": "c1", "command": "wait"}})
		current := list(first)
		reply(stale, page(nil, map[string]any{"name": "stale"}))
		reply(current, page(nil, map[string]any{"name": "current", "runtimeStatus": "connected"}))
	default:
		inventory()
	}
	_, _ = os.Stdin.Read(make([]byte, 1))
	os.Exit(0)
}

func sent(t *testing.T, options harness.Options, requests ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	p, err := process.Start[rpcMessage](ctx, process.Spec{Name: "Codex", Command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestCodexProcess$", "--", "record"}, requests...)...)
	}})
	if err != nil {
		t.Fatal(err)
	}
	c := &agent{Process: p, options: options}
	defer c.Close()
	recorded, err := c.receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var stream string
	if err := json.Unmarshal(recorded.Result, &stream); err != nil {
		t.Fatal(err)
	}
	return stream
}

func recordReplies(requests []string) {
	for _, request := range requests {
		fmt.Println(request)
	}
	stream, err := harnesstest.ReadLines(os.Stdin, len(requests))
	if err != nil {
		os.Exit(2)
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"id": "recorded", "result": string(stream)})
	os.Exit(0)
}

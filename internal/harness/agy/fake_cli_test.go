package agy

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
	"time"

	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/process"
	"github.com/nushey/relay/internal/testkit"
)

func TestSurvivingChild(t *testing.T) { testkit.SurvivingChild() }

func fakeCLI(scenario string) func(context.Context, string, ...string) *exec.Cmd {
	return func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
		cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
		return cmd
	}
}

func mcpCLI(scenario string) func(context.Context, string, ...string) *exec.Cmd {
	return func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if name == "agy" && slices.Equal(args, []string{"mcp", "list"}) {
			return fakeCLI(scenario)(ctx, name)
		}
		return fakeCLI("no-commands")(ctx, name, args...)
	}
}

func mcpReply(mode string) {
	switch mode {
	case "mcp-ok":
		fmt.Print("NAME             TYPE   STATUS    COMMAND/URL\n" +
			"web              http   disabled  https://user:sensitive@example.com/mcp?token=sensitive\n" +
			"context-manager  stdio  enabled   context-manager --key sensitive\n")
	case "mcp-empty":
		fmt.Println("No MCP servers configured.")
	case "mcp-silent":
	case "mcp-header":
		fmt.Println("NAME  STATUS  TYPE  COMMAND/URL\nweb  enabled  http  sensitive")
	case "mcp-row":
		fmt.Println("NAME  TYPE  STATUS  COMMAND/URL\nsensitive  enabled")
	case "mcp-status":
		fmt.Println("NAME  TYPE  STATUS  COMMAND/URL\nweb  http  unexpected  https://example.invalid/mcp")
	case "mcp-leaky-fail":
		fmt.Fprintln(os.Stderr, harnesstest.MCPLeaks+" sensitive")
		os.Exit(3)
	case "mcp-fail":
		fmt.Fprintln(os.Stderr, "bad key sensitive")
		os.Exit(3)
	case "mcp-hang":
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func sent(t *testing.T, a *agent, request string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	p, err := process.Start[acpFrame](ctx, process.Spec{Name: "Antigravity", Command: func(ctx context.Context, name string, args ...string) *exec.Cmd {
		cmd := fakeCLI("record")(ctx, name, args...)
		cmd.Args = append(cmd.Args, "--", request)
		return cmd
	}})
	if err != nil {
		t.Fatal(err)
	}
	recorded := make(chan acpFrame, 1)
	a.Process, a.done, a.pending = p, make(chan struct{}), map[string]acpPending{`"recorded"`: {ch: recorded}}
	go a.dispatch()
	defer a.Close()
	var stream string
	if err := json.Unmarshal((<-recorded).Result, &stream); err != nil {
		t.Fatal(err)
	}
	return stream
}

func recordReply(request string) {
	fmt.Println(request)
	stream, err := harnesstest.ReadLines(os.Stdin, 1)
	if err != nil {
		os.Exit(2)
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"id": "recorded", "result": string(stream)})
	os.Exit(0)
}

func TestAgyProcess(t *testing.T) {
	mode := os.Getenv("RELAY_TEST_AGY")
	if mode == "" {
		return
	}
	if mode == "record" {
		recordReply(os.Args[3])
	}
	if strings.HasPrefix(mode, "mcp-") && mode != "mcp-turn" {
		mcpReply(mode)
	}
	if strings.HasPrefix(mode, "usage-") {
		switch mode {
		case "usage-ok":
			fmt.Println(`{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini","buckets":[{"window":"5h","name":"Five Hour","remaining_fraction":0.25,"reset_time":"2026-12-22T21:00:00Z"},{"window":"weekly","remaining_fraction":1.2,"reset_time":""},{"window":"skip","remaining_fraction":null}]},{"name":"Claude","buckets":[{"name":"Monthly","remaining_fraction":-0.1,"reset_time":"2026-12-31T00:00:00Z"}]}]}}}`)
		case "usage-empty":
			fmt.Println(`{"status":"SUCCESS","command":{"data":{"groups":[]}}}`)
		case "usage-fail":
			fmt.Println(`{"status":"ERROR","message":"not signed in"}`)
		case "usage-stderr":
			fmt.Fprintln(os.Stderr, "usage command failed")
			os.Exit(2)
		case "usage-invalid":
			fmt.Println(`not-json`)
		}
		os.Exit(0)
	}
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	if mode == "reply-and-exit" {
		var request acpFrame
		if err := in.Decode(&request); err != nil {
			t.Fatal(err)
		}
		_ = out.Encode(map[string]any{"id": request.ID, "error": map[string]any{"code": -32603, "message": "RESOURCE_EXHAUSTED"}})
		os.Exit(0)
	}
	read := func(method string) acpFrame {
		t.Helper()
		var f acpFrame
		if err := in.Decode(&f); err != nil || f.Method != method {
			t.Fatalf("expected %s, got %+v, %v", method, f, err)
		}
		return f
	}
	send := func(message map[string]any) {
		t.Helper()
		message["jsonrpc"] = "2.0"
		if err := out.Encode(message); err != nil {
			t.Fatal(err)
		}
	}
	reply := func(f acpFrame, result string) {
		t.Helper()
		send(map[string]any{"id": f.ID, "result": json.RawMessage(result)})
	}
	if mode == "unsupported" {
		reply(read("initialize"), `{"protocolVersion":1,"agentCapabilities":{}}`)
		return
	}
	reply(read("initialize"), `{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}}}}`)
	method := "session/new"
	if mode == "resume" || mode == "load" || mode == "missing" || mode == "mismatch" {
		method = "session/resume"
	}
	session := read(method)
	if mode == "load" || mode == "missing" {
		send(map[string]any{"id": session.ID, "error": map[string]any{"code": -32603, "message": "Failed to read session; retry, or load it with session/load"}})
		session = read("session/load")
	}
	if mode == "missing" {
		send(map[string]any{"id": session.ID, "error": map[string]any{"code": -32002, "message": "Session not found"}})
		os.Exit(0)
	}
	if mode == "authentication" {
		send(map[string]any{"id": session.ID, "error": map[string]any{"code": -32000, "message": "Authentication required"}})
		os.Exit(0)
	}
	var params struct {
		SessionID string `json:"sessionId"`
		CWD       string `json:"cwd"`
		Servers   []struct {
			Command string              `json:"command"`
			Args    []string            `json:"args"`
			Env     []map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(session.Params, &params); err != nil || params.CWD == "" || params.Servers == nil {
		t.Fatalf("invalid session params: %s (%v)", session.Params, err)
	}
	if mode == "orchestrator" || mode == "resume" || mode == "load" {
		if len(params.Servers) != 1 || params.Servers[0].Command != "relay" ||
			!reflect.DeepEqual(params.Servers[0].Args, []string{"mcp"}) ||
			len(params.Servers[0].Env) != 2 || params.Servers[0].Env[0]["value"] != "localhost:8080" ||
			params.Servers[0].Env[1]["value"] != "sensitive" {
			t.Fatalf("invalid MCP config: %s", session.Params)
		}
	} else if len(params.Servers) != 0 {
		t.Fatalf("worker got MCP config: %s", session.Params)
	}
	if cwd, _ := os.Getwd(); !testkit.SamePath(params.CWD, cwd) {
		t.Fatalf("session cwd = %q, process cwd = %q", params.CWD, cwd)
	}
	if (mode == "resume" || mode == "load") && params.SessionID != "native-session" {
		t.Fatalf("unexpected session to resume: %q", params.SessionID)
	}
	if mode == "effort" || mode == "effort-nomodel" || mode == "effort-hang" {
		serveEffort(mode, session, in, send, reply)
		os.Exit(0)
	}
	sessionID := `"sessionId":"native-session",`
	if mode == "load" {
		sessionID = ""
	}
	selected, _ := strings.CutPrefix(mode, "mode:")
	if selected == "default" || selected == "auto" || selected == "reject-set" || strings.HasPrefix(mode, "live-mode") {
		sessionID += `"modes":{"currentModeId":"plan","availableModes":[{"id":"default"},{"id":"auto"}]},`
	}
	reply(session, `{`+sessionID+`"configOptions":[{"id":"model","category":"model","type":"select","currentValue":"default","options":[{"value":"default"},{"group":"favorites","options":[{"value":"chosen","name":"Chosen Model"}]}]}]}`)
	if mode == "commands" {
		send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"plan","description":"Plan\n  task"},{"name":"build","description":"Build\tapp"},{"name":"build","description":"Duplicate"},{"name":"","description":"Empty"}]}}`)})
	}
	if mode == "commands" || mode == "no-commands" {
		for request := (acpFrame{}); in.Decode(&request) == nil; {
			reply(request, `{}`)
		}
		os.Exit(0)
	}
	if selected == "default" || selected == "auto" || selected == "reject-set" || strings.HasPrefix(mode, "live-mode") {
		change := read("session/set_mode")
		if selected == "reject-set" {
			send(map[string]any{"id": change.ID, "error": map[string]any{"code": -32602, "message": "mode denied"}})
			os.Exit(0)
		}
		if !strings.HasPrefix(mode, "live-mode") && string(change.Params) != `{"modeId":"`+selected+`","sessionId":"native-session"}` {
			t.Fatalf("unexpected mode request: %s", change.Params)
		}
		reply(change, `{}`)
	}
	model := read("session/set_config_option")
	if !strings.Contains(string(model.Params), `"value":"chosen"`) {
		t.Fatalf("unexpected model request: %s", model.Params)
	}
	reply(model, `{"configOptions":[{"id":"model","category":"model","type":"select","currentValue":"chosen"}]}`)
	if mode == "blocked" {
		_, _ = os.Stdin.Read(make([]byte, 1))
		testkit.HangWithChild()
	}
	if mode == "flood" {
		update := func(kind, text string) {
			send(map[string]any{"method": "session/update", "params": map[string]any{
				"sessionId": "native-session",
				"update":    map[string]any{"sessionUpdate": kind, "content": map[string]string{"type": "text", "text": text}},
			}})
		}
		for range harnesstest.FloodFrames {
			update("agent_thought_chunk", harnesstest.FloodPad)
		}
		prompt := read("session/prompt")
		var params struct {
			Prompt []struct {
				Text string `json:"text"`
			} `json:"prompt"`
		}
		if json.Unmarshal(prompt.Params, &params) != nil || len(params.Prompt) != 1 || len(params.Prompt[0].Text) != harnesstest.FloodInput {
			os.Exit(2)
		}
		update("agent_message_chunk", harnesstest.FloodReply)
		reply(prompt, `{"stopReason":"end_turn"}`)
		os.Exit(0)
	}
	prompt := read("session/prompt")
	if mode == "mcp-turn" {
		send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"tool_call","toolCallId":"w1","title":"wait","status":"in_progress"}}`)})
		send(map[string]any{"id": "perm", "method": "session/request_permission", "params": json.RawMessage(`{"sessionId":"native-session","toolCall":{"title":"wait"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)})
		if decision := read(""); !strings.Contains(string(decision.Result), `"optionId":"yes"`) {
			os.Exit(4)
		}
		send(map[string]any{"method": "session/update", "params": map[string]any{
			"sessionId": "native-session",
			"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": harnesstest.MCPTurnReply}},
		}})
		reply(prompt, `{"stopReason":"end_turn"}`)
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	if os.Getenv("RELAY_TEST_GUARD") != "" && !strings.Contains(string(prompt.Params), "strictly read-only") {
		t.Fatalf("missing read-only guard: %s", prompt.Params)
	}
	if mode == "live-mode" {
		send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"tool_call","toolCallId":"lm1","title":"running sensitive","status":"in_progress"}}`)})
		var modes []string
		for range 2 {
			req := read("session/set_mode")
			var p struct {
				ModeID string `json:"modeId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			modes = append(modes, p.ModeID)
			reply(req, `{}`)
		}
		send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"tool_call_update","toolCallId":"lm1","status":"completed"}}`)})
		send(map[string]any{"method": "session/update", "params": map[string]any{
			"sessionId": "native-session",
			"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": strings.Join(modes, ",")}},
		}})
		reply(prompt, `{"stopReason":"end_turn"}`)
		os.Exit(0)
	}
	if mode == "live-mode-reject" {
		send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"tool_call","toolCallId":"lmr1","title":"waiting","status":"in_progress"}}`)})
		req := read("session/set_mode")
		send(map[string]any{"id": req.ID, "error": map[string]any{"code": -32602, "message": "mode switch refused"}})
		send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"tool_call_update","toolCallId":"lmr1","status":"completed"}}`)})
		reply(prompt, `{"stopReason":"end_turn"}`)
		os.Exit(0)
	}
	if mode == "live-mode-late-ack" || mode == "live-mode-late-reject" || mode == "live-mode-no-ack" {
		started := func(id string) {
			send(map[string]any{"method": "session/update", "params": map[string]any{
				"sessionId": "native-session",
				"update":    map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": id, "status": "in_progress"},
			}})
		}
		started("prompt-read")
		change := read("session/set_mode")
		started("set-mode-read")
		read("session/cancel")
		switch mode {
		case "live-mode-late-ack":
			reply(change, `{}`)
		case "live-mode-late-reject":
			send(map[string]any{"id": change.ID, "error": map[string]any{"code": -32602, "message": "mode switch refused"}})
		}
		reply(prompt, `{"stopReason":"cancelled"}`)
		_, _ = os.Stdin.Read(make([]byte, 16))
		os.Exit(0)
	}
	if mode == "stuck" {
		testkit.HangWithChild()
	}
	if mode == "late-cancel" || mode == "blocked-cancel" || mode == "late-permission" || mode == "pending-permission" {
		started := map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"tool_call","toolCallId":"g1","title":"gate","status":"in_progress"}}`)}
		ask := map[string]any{"id": "perm", "method": "session/request_permission", "params": json.RawMessage(`{"sessionId":"native-session","toolCall":{"title":"Late"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)}
		done := `{"stopReason":"end_turn"}`
		switch mode {
		case "late-cancel":
			send(started)
			reply(prompt, done)
			read("test/noise")
			read("session/cancel")
			reply(read("session/prompt"), done)
		case "blocked-cancel":
			send(started)
			reply(prompt, done)
			testkit.HangWithChild()
		case "pending-permission":
			send(ask)
			reply(prompt, done)
			read("")
		case "late-permission":
			reply(prompt, done)
			read("test/noise")
			send(ask)
			answer := read("")
			send(started)
			reply(read("session/prompt"), done)
			if !strings.Contains(string(answer.Result), `"optionId":"no"`) {
				os.Exit(4)
			}
		}
		_, _ = os.Stdin.Read(make([]byte, 16))
		os.Exit(0)
	}
	if mode == "cancel" {
		send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"tool_call","toolCallId":"c1","title":"wait","status":"in_progress"}}`)})
		if cancel := read("session/cancel"); len(cancel.ID) != 0 || string(cancel.Params) != `{"sessionId":"native-session"}` {
			t.Fatalf("unexpected cancellation: %+v", cancel)
		}
		reply(prompt, `{"stopReason":"cancelled"}`)
		prompt = read("session/prompt")
	}
	if mode == "exit" {
		os.Stderr.WriteString("key sensitive")
		os.Exit(3)
	}
	if mode == "malformed-permission" {
		send(map[string]any{"id": "bad-perm", "method": "session/request_permission", "params": json.RawMessage(`"not-an-object"`)})
		permReply := read("")
		if string(permReply.ID) != `"bad-perm"` || permReply.Error == nil || permReply.Error.Code != -32602 || permReply.Error.Message != "Invalid Antigravity permission request" {
			t.Fatalf("unexpected malformed permission reply: %+v", permReply)
		}
		send(map[string]any{"id": prompt.ID, "error": map[string]any{"code": -32602, "message": permReply.Error.Message}})
		os.Exit(0)
	}
	if mode == "permission-exit" || mode == "permission-stuck" {
		send(map[string]any{"id": "perm", "method": "session/request_permission", "params": json.RawMessage(`{"sessionId":"native-session","toolCall":{"title":"Wait test"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)})
		if mode == "permission-stuck" {
			_, _ = io.Copy(io.Discard, os.Stdin)
		}
		os.Exit(3)
	}
	if mode == "close-waits-permission" {
		send(map[string]any{"id": "perm", "method": "session/request_permission", "params": json.RawMessage(`{"sessionId":"native-session","toolCall":{"title":"Wait test"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)})
		_, _ = os.Stdin.Read(make([]byte, 16))
		os.Exit(0)
	}
	send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"tool_call","toolCallId":"t1","title":"go test sensitive","status":"in_progress"}}`)})
	send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"tool output"}}]}}`)})
	if mode == "quota" {
		send(map[string]any{"method": "session/update", "params": map[string]any{
			"sessionId": "native-session",
			"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "partial sensitive"}},
		}})
		send(map[string]any{"id": prompt.ID, "error": map[string]any{"code": -32603, "message": "RESOURCE_EXHAUSTED"}})
		os.Exit(0)
	}
	options := `[{"optionId":"always","kind":"allow_always"},{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]`
	if mode == "always" {
		options = `[{"optionId":"never","kind":"reject_always"},{"optionId":"always","kind":"allow_always"}]`
	}
	send(map[string]any{"id": "permission", "method": "session/request_permission", "params": json.RawMessage(`{"sessionId":"native-session","toolCall":{"title":"Test sensitive"},"options":` + options + `}`)})
	permission := read("")
	want := map[string]string{"orchestrator": "yes", "always": "always", "mode:yolo": "yes"}[mode]
	if want == "" {
		want = "no"
	}
	if string(permission.ID) != `"permission"` || !strings.Contains(string(permission.Result), `"optionId":"`+want+`"`) {
		t.Fatalf("unexpected permission response: %+v", permission)
	}
	for _, used := range []int{1200, 0} {
		send(map[string]any{"method": "session/update", "params": map[string]any{
			"sessionId": "native-session",
			"update":    map[string]any{"sessionUpdate": "usage_update", "used": used, "size": 1000000},
		}})
	}
	send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"usage_update","used":"many"}}`)})
	for _, chunk := range []string{"hello ", "world"} {
		send(map[string]any{"method": "session/update", "params": map[string]any{
			"sessionId": "native-session",
			"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": chunk}},
		}})
	}
	reply(prompt, `{"stopReason":"end_turn"}`)
	os.Exit(0)
}

func serveEffort(mode string, session acpFrame, in *json.Decoder, send func(map[string]any), reply func(acpFrame, string)) {
	levels := map[string][]string{"default": {"low", "medium", "high"}, "chosen": {"low", "high", "denied", "ignored"}}
	efforts := map[string]string{"default": "medium", "chosen": "low"}
	model := "default"
	values := func(list []string) (options []map[string]string) {
		for _, value := range list {
			options = append(options, map[string]string{"value": value})
		}
		return options
	}
	state := func() string {
		config := []map[string]any{{
			"id": "model", "category": "model", "type": "select", "currentValue": model,
			"options": []map[string]any{{"value": "default"}, {"group": "favorites", "options": values([]string{"chosen", "plain", "locked"})}},
		}}
		if offered := levels[model]; offered != nil {
			config = append(config, map[string]any{
				"id": "thought_level", "category": "thought_level", "type": "select", "currentValue": efforts[model],
				"options": []map[string]any{{"group": "levels", "options": values(offered)}},
			})
		}
		result := map[string]any{"sessionId": "native-session", "configOptions": config}
		if mode == "effort-nomodel" {
			result = map[string]any{"sessionId": "native-session", "models": map[string]any{
				"currentModelId": "default", "availableModels": []map[string]string{{"modelId": "default"}, {"modelId": "chosen", "name": "Chosen Model"}},
			}}
		}
		data, _ := json.Marshal(result)
		return string(data)
	}
	refuse := func(request acpFrame, code int) {
		send(map[string]any{"id": request.ID, "error": map[string]any{"code": code, "message": "refused"}})
	}
	reply(session, state())
	for request := (acpFrame{}); in.Decode(&request) == nil; {
		if request.Method == "session/prompt" {
			send(map[string]any{"method": "session/update", "params": map[string]any{
				"sessionId": "native-session",
				"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": model + ":" + efforts[model]}},
			}})
			reply(request, `{"stopReason":"end_turn"}`)
			continue
		}
		var params struct {
			Config string `json:"configId"`
			Value  string `json:"value"`
		}
		_ = json.Unmarshal(request.Params, &params)
		switch {
		case request.Method != "session/set_config_option" || mode == "effort-nomodel":
			refuse(request, -32601)
		case params.Config == "model" && (params.Value == model || params.Value == "locked"):
			refuse(request, -32603)
		case params.Config == "model":
			model = params.Value
			reply(request, state())
		case mode == "effort-hang":
			send(map[string]any{"method": "session/update", "params": map[string]any{
				"sessionId": "native-session",
				"update":    map[string]any{"sessionUpdate": "tool_call", "toolCallId": "effort", "title": "effort", "status": "in_progress"},
			}})
		case params.Value == "denied":
			refuse(request, -32602)
		default:
			if params.Value != "ignored" {
				efforts[model] = params.Value
			}
			reply(request, state())
		}
	}
}

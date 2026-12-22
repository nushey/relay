package harness

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAgyACP(t *testing.T) {
	for _, mode := range []string{"orchestrator", "worker", "authentication", "quota", "resume", "load", "missing", "unsupported", "mismatch", "always", "exit"} {
		t.Run(mode, func(t *testing.T) {
			command := func(ctx context.Context, name string, args ...string) *exec.Cmd {
				if name != "agy" || !reflect.DeepEqual(args, []string{"acp"}) {
					t.Fatalf("unexpected command %s %v", name, args)
				}
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
				cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
				cmd.Stderr = os.Stderr
				return cmd
			}
			var executable, resume string
			if mode == "orchestrator" || mode == "resume" || mode == "load" {
				executable = "relay"
			}
			switch mode {
			case "resume", "load":
				resume = "native-session"
			case "missing", "unsupported", "mismatch":
				resume = "missing-session"
			}
			requested := false
			var progress []string
			var agy *Agy
			approve := func(request Permission) bool {
				prompt := request.Action + request.Detail
				requested = true
				if !strings.Contains(prompt, "[redacted]") || strings.Contains(prompt, "sensitive") {
					t.Fatalf("permission prompt did not redact secret: %q", prompt)
				}
				if strings.Contains(prompt, "allow_always") != (mode == "always") {
					t.Fatalf("permission prompt scope: %q", prompt)
				}
				if agy.ID() != "native-session" {
					t.Fatalf("ID during turn = %q", agy.ID())
				}
				return mode == "orchestrator" || mode == "always"
			}
			agy, err := startAgy(t.Context(), command, Options{Executable: executable, Endpoint: "localhost:8080", Secret: "sensitive", Approve: approve, Progress: func(tool string) { progress = append(progress, tool) }}, "chosen", resume)
			if mode == "missing" || mode == "unsupported" || mode == "mismatch" {
				if !errors.Is(err, ErrSessionNotFound) {
					t.Fatalf("expected missing session, got %v", err)
				}
				return
			}
			if mode == "authentication" {
				var hErr *Error
				var rpcErr *acpRPCError
				if !errors.Is(err, ErrAuth) || !errors.As(err, &hErr) || hErr.Harness != "agy" || hErr.Kind != KindAuth || !errors.As(err, &rpcErr) || rpcErr.code != -32000 {
					t.Fatalf("expected authentication error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer agy.Close()
			if agy.ID() != "native-session" || agy.Model() != "chosen" || !reflect.DeepEqual(agy.models, []string{"default", "chosen"}) {
				t.Fatalf("unexpected session %q, model %q, models %v", agy.ID(), agy.Model(), agy.models)
			}
			got, err := agy.Turn(t.Context(), "hello")
			if mode == "exit" {
				if err == nil || !strings.Contains(err.Error(), "key [redacted]") || agy.Alive() {
					t.Fatalf("process failure = %v, alive = %t", err, agy.Alive())
				}
				return
			}
			if mode == "quota" {
				var hErr *Error
				if !errors.Is(err, ErrQuota) || !Quota(err) || !errors.As(err, &hErr) || hErr.Harness != "agy" || hErr.Kind != KindQuota || agy.ID() != "native-session" || got != "partial [redacted]" {
					t.Fatalf("expected quota error with session ID and partial text, got %q, %v, %q", got, err, agy.ID())
				}
				return
			}
			if !reflect.DeepEqual(progress, []string{"go test [redacted]", ""}) {
				t.Fatalf("progress = %q", progress)
			}
			if got != "hello world" || err != nil || !requested {
				t.Fatalf("turn = %q, %v. Permission requested = %t", got, err, requested)
			}
		})
	}
}

func TestAgyCancel(t *testing.T) {
	start := func(t *testing.T, mode string) *Agy {
		command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
			return cmd
		}
		agy, err := startAgy(t.Context(), command, Options{}, "chosen", "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(agy.Close)
		return agy
	}
	t.Run("keeps the session", func(t *testing.T) {
		agy := start(t, "cancel")
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)
		if _, err := agy.Turn(ctx, "first"); !errors.Is(err, context.Canceled) || !agy.Alive() {
			t.Fatalf("cancelled turn = %v, alive = %t", err, agy.Alive())
		}
		if answer, err := agy.Turn(t.Context(), "second"); err != nil || answer != "hello world" {
			t.Fatalf("next turn = %q, %v", answer, err)
		}
	})
	t.Run("ends a stuck process", func(t *testing.T) {
		var agy *Agy
		cancelWithChild(t, func(ctx context.Context) error {
			agy = start(t, "stuck")
			_, err := agy.Turn(ctx, "first")
			return err
		})
		if agy.Alive() {
			t.Fatal("stuck process reported alive")
		}
	})
}

func TestAgyProcess(t *testing.T) {
	mode := os.Getenv("RELAY_TEST_AGY")
	if mode == "" {
		return
	}
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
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
	if (mode == "resume" || mode == "load") && params.SessionID != "native-session" {
		t.Fatalf("unexpected session to resume: %q", params.SessionID)
	}
	sessionID := `"sessionId":"native-session",`
	if mode == "load" {
		sessionID = ""
	}
	selected, _ := strings.CutPrefix(mode, "mode:")
	if selected == "default" || selected == "auto" || selected == "reject-set" {
		sessionID += `"modes":{"currentModeId":"plan","availableModes":[{"id":"default"},{"id":"auto"}]},`
	}
	reply(session, `{`+sessionID+`"configOptions":[{"id":"model","category":"model","type":"select","currentValue":"default","options":[{"value":"default"},{"group":"favorites","options":[{"value":"chosen"}]}]}]}`)
	if selected == "default" || selected == "auto" || selected == "reject-set" {
		change := read("session/set_mode")
		if selected == "reject-set" {
			send(map[string]any{"id": change.ID, "error": map[string]any{"code": -32602, "message": "mode denied"}})
			os.Exit(0)
		}
		if string(change.Params) != `{"modeId":"`+selected+`","sessionId":"native-session"}` {
			t.Fatalf("unexpected mode request: %s", change.Params)
		}
		reply(change, `{}`)
	}
	model := read("session/set_config_option")
	if !strings.Contains(string(model.Params), `"value":"chosen"`) {
		t.Fatalf("unexpected model request: %s", model.Params)
	}
	reply(model, `{"configOptions":[{"id":"model","category":"model","type":"select","currentValue":"chosen"}]}`)
	prompt := read("session/prompt")
	if mode == "stuck" {
		hangWithChild()
	}
	if mode == "cancel" {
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
	for _, chunk := range []string{"hello ", "world"} {
		send(map[string]any{"method": "session/update", "params": map[string]any{
			"sessionId": "native-session",
			"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": chunk}},
		}})
	}
	reply(prompt, `{"stopReason":"end_turn"}`)
	os.Exit(0)
}

func TestAgyPermissionPreservedForRelayToolTitle(t *testing.T) {
	var out strings.Builder
	a := &Agy{
		id:      "native-session",
		process: &process[acpFrame]{input: json.NewEncoder(&out)},
	}
	prompted := false
	a.options.Approve = func(Permission) bool {
		prompted = true
		return false
	}
	params := json.RawMessage(`{"sessionId":"native-session","toolCall":{"title":"relay_abc/list_models"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)
	if err := a.answerRequest(acpFrame{ID: json.RawMessage(`"p1"`), Method: "session/request_permission", Params: params}); err != nil {
		t.Fatal(err)
	}
	if !prompted {
		t.Fatal("ACP permission prompt was bypassed without user approval")
	}
	if !strings.Contains(out.String(), `"optionId":"no"`) {
		t.Fatalf("unexpected permission reply: %s", out.String())
	}
}

func TestAgyRequestIsReadable(t *testing.T) {
	for call, want := range map[string]Permission{
		`{"name":"run_command","kind":"execute","title":"go test","rawInput":{"CommandLine":"go test ./...","NotificationTimeoutSeconds":60,"WaitMsBeforeAsync":500,"toolSummary":"tests"}}`: {Action: "run a command", Detail: "go test ./...", Grant: "Antigravity\x00\x00go test ./..."},
		`{"kind":"edit","title":"Edit","locations":[{"path":"/C:/p/a.go"}],"rawInput":{"Path":"C:/p/a.go","Content":"x"}}`:                                                                   {Action: "edit files", Detail: "C:/p/a.go", Paths: []string{"C:/p/a.go"}},
		`{"kind":"other","title":"publish"}`: {Action: "use the tool publish", Detail: "{\n  \"kind\": \"other\",\n  \"title\": \"publish\"\n}"},
	} {
		if got := agyRequest(json.RawMessage(call)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v", call, got)
		}
	}
}

func TestAgyModes(t *testing.T) {
	var args []string
	start := func(scenario string, mode Mode) (*Agy, error) {
		command := func(ctx context.Context, _ string, given ...string) *exec.Cmd {
			args = given
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
			return cmd
		}
		return startAgy(t.Context(), command, Options{Mode: mode}, "chosen", "")
	}
	for scenario, mode := range map[string]Mode{"mode:default": ModeAsk, "mode:auto": ModeAuto, "mode:yolo": ModeYolo} {
		agy, err := start(scenario, mode)
		if err != nil {
			t.Fatal(scenario, err)
		}
		if answer, err := agy.Turn(t.Context(), "hello"); err != nil || answer != "hello world" {
			t.Fatal(scenario, answer, err)
		}
		agy.Close()
		if slices.Contains(args, "--dangerously-skip-permissions") != (mode == ModeYolo) {
			t.Fatalf("%s arguments = %q", mode, args)
		}
	}
	if _, err := start("worker", ModeAuto); !errors.Is(err, ErrModeRejected) || !strings.Contains(err.Error(), "did not apply the auto mode") || !strings.Contains(err.Error(), "/mode ask") {
		t.Fatalf("unavailable mode error = %v", err)
	}
	if _, err := start("mode:reject-set", ModeAuto); !errors.Is(err, ErrModeRejected) || !strings.Contains(err.Error(), "mode denied") {
		t.Fatalf("rejected set_mode error = %v", err)
	}

	var out strings.Builder
	asked := false
	a := &Agy{id: "s", process: &process[acpFrame]{input: json.NewEncoder(&out)}, options: Options{Mode: ModeYolo, Approve: func(Permission) bool { asked = true; return false }}}
	params := json.RawMessage(`{"sessionId":"s","toolCall":{},"options":[{"optionId":"forever","kind":"allow_always"},{"optionId":"no","kind":"reject_once"}]}`)
	if err := a.answerRequest(acpFrame{ID: json.RawMessage(`1`), Method: "session/request_permission", Params: params}); err != nil || !asked || !strings.Contains(out.String(), `"optionId":"no"`) {
		t.Fatalf("permanent approval = %s, asked = %t, %v", out.String(), asked, err)
	}
}

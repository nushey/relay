package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/testkit"
)

func TestSurvivingChild(t *testing.T) { testkit.SurvivingChild() }

func encodeReply(t *testing.T, reply map[string]any) string {
	t.Helper()
	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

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
			var activities []harness.ActivityEvent
			var agy *Agy
			approve := func(request harness.Permission) bool {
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
			agy, err := startAgy(t.Context(), command, harness.Options{
				Executable: executable,
				Endpoint:   "localhost:8080",
				Secret:     "sensitive",
				Host: harnesstest.Host{
					OnApprove:  approve,
					OnProgress: func(tool string) { progress = append(progress, tool) },
					OnActivity: func(e harness.ActivityEvent) { activities = append(activities, e) },
				},
			}, "chosen", resume)
			if mode == "missing" || mode == "unsupported" || mode == "mismatch" {
				if !errors.Is(err, harness.ErrSessionNotFound) {
					t.Fatalf("expected missing session, got %v", err)
				}
				return
			}
			if mode == "authentication" {
				var hErr *harness.Error
				var rpcErr *acpRPCError
				if !errors.Is(err, harness.ErrAuth) || !errors.As(err, &hErr) || hErr.Harness != "agy" || hErr.Kind != harness.KindAuth || !errors.As(err, &rpcErr) || rpcErr.code != -32000 {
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
				var hErr *harness.Error
				if !errors.Is(err, harness.ErrQuota) || !harness.Quota(err) || !errors.As(err, &hErr) || hErr.Harness != "agy" || hErr.Kind != harness.KindQuota || agy.ID() != "native-session" || got != "partial [redacted]" {
					t.Fatalf("expected quota error with session ID and partial text, got %q, %v, %q", got, err, agy.ID())
				}
				return
			}
			if !reflect.DeepEqual(progress, []string{"go test [redacted]", ""}) {
				t.Fatalf("progress = %q", progress)
			}
			wantAct := []harness.ActivityEvent{
				{ID: "t1", Label: "go test [redacted]", Done: false},
				{ID: "t1", Label: "go test [redacted]", Done: true},
			}
			if !reflect.DeepEqual(activities, wantAct) {
				t.Fatalf("activities = %+v, want %+v", activities, wantAct)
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
		agy, err := startAgy(t.Context(), command, harness.Options{}, "chosen", "")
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
		testkit.CancelWithChild(t, func(ctx context.Context) error {
			agy = start(t, "stuck")
			agy.grace = 200 * time.Millisecond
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
	if cwd, _ := os.Getwd(); params.CWD != cwd {
		t.Fatalf("session cwd = %q, process cwd = %q", params.CWD, cwd)
	}
	if (mode == "resume" || mode == "load") && params.SessionID != "native-session" {
		t.Fatalf("unexpected session to resume: %q", params.SessionID)
	}
	sessionID := `"sessionId":"native-session",`
	if mode == "load" {
		sessionID = ""
	}
	selected, _ := strings.CutPrefix(mode, "mode:")
	if selected == "default" || selected == "auto" || selected == "reject-set" || mode == "live-mode" || mode == "live-mode-reject" {
		sessionID += `"modes":{"currentModeId":"plan","availableModes":[{"id":"default"},{"id":"auto"}]},`
	}
	reply(session, `{`+sessionID+`"configOptions":[{"id":"model","category":"model","type":"select","currentValue":"default","options":[{"value":"default"},{"group":"favorites","options":[{"value":"chosen"}]}]}]}`)
	if mode == "commands" {
		send(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"native-session","update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"plan","description":"Plan\n  task"},{"name":"build","description":"Build\tapp"},{"name":"build","description":"Duplicate"},{"name":"","description":"Empty"}]}}`)})
		_, _ = os.Stdin.Read(make([]byte, 16))
		os.Exit(0)
	}
	if mode == "no-commands" {
		_, _ = os.Stdin.Read(make([]byte, 16))
		os.Exit(0)
	}
	if selected == "default" || selected == "auto" || selected == "reject-set" || mode == "live-mode" || mode == "live-mode-reject" {
		change := read("session/set_mode")
		if selected == "reject-set" {
			send(map[string]any{"id": change.ID, "error": map[string]any{"code": -32602, "message": "mode denied"}})
			os.Exit(0)
		}
		if mode != "live-mode" && mode != "live-mode-reject" && string(change.Params) != `{"modeId":"`+selected+`","sessionId":"native-session"}` {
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
	if mode == "stuck" {
		testkit.HangWithChild()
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
	if mode == "malformed-permission" {
		send(map[string]any{"id": "bad-perm", "method": "session/request_permission", "params": json.RawMessage(`"not-an-object"`)})
		permReply := read("")
		if string(permReply.ID) != `"bad-perm"` || permReply.Error == nil || permReply.Error.Code != -32602 || permReply.Error.Message != "Invalid Antigravity permission request" {
			t.Fatalf("unexpected malformed permission reply: %+v", permReply)
		}
		send(map[string]any{"id": prompt.ID, "error": map[string]any{"code": -32602, "message": permReply.Error.Message}})
		os.Exit(0)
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
	a := &Agy{id: "native-session"}
	prompted := false
	a.options.Host = harnesstest.Host{OnApprove: func(harness.Permission) bool {
		prompted = true
		return false
	}}
	params := json.RawMessage(`{"sessionId":"native-session","toolCall":{"title":"relay_abc/list_models"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)
	reply := encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`"p1"`), Method: "session/request_permission", Params: params}))
	if !prompted {
		t.Fatal("ACP permission prompt was bypassed without user approval")
	}
	if !strings.Contains(reply, `"optionId":"no"`) {
		t.Fatalf("unexpected permission reply: %s", reply)
	}
}

func TestAgyRequestIsReadable(t *testing.T) {
	for call, want := range map[string]harness.Permission{
		`{"name":"run_command","kind":"execute","title":"go test","rawInput":{"CommandLine":"go test ./...","NotificationTimeoutSeconds":60,"WaitMsBeforeAsync":500,"toolSummary":"tests"}}`: {Action: "run a command", Detail: "go test ./...", Grant: "Antigravity\x00\x00go test ./..."},
		`{"kind":"edit","title":"Edit","locations":[{"path":"/C:/p/a.go"}],"rawInput":{"Path":"C:/p/a.go","Content":"x"}}`:                                                                   {Action: "edit files", Detail: "C:/p/a.go", Paths: []string{"C:/p/a.go"}},
		`{"kind":"other","title":"publish"}`: {Action: "use the tool publish", Detail: "{\n  \"kind\": \"other\",\n  \"title\": \"publish\"\n}"},
	} {
		if got := agyRequest(json.RawMessage(call), ""); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v", call, got)
		}
	}
}

func TestAgyModes(t *testing.T) {
	var args []string
	start := func(scenario string, mode harness.Mode) (*Agy, error) {
		command := func(ctx context.Context, _ string, given ...string) *exec.Cmd {
			args = given
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
			return cmd
		}
		return startAgy(t.Context(), command, harness.Options{Mode: mode}, "chosen", "")
	}
	for scenario, mode := range map[string]harness.Mode{"mode:default": harness.ModeAsk, "mode:auto": harness.ModeAuto, "mode:yolo": harness.ModeYolo} {
		agy, err := start(scenario, mode)
		if err != nil {
			t.Fatal(scenario, err)
		}
		if answer, err := agy.Turn(t.Context(), "hello"); err != nil || answer != "hello world" {
			t.Fatal(scenario, answer, err)
		}
		agy.Close()
		if slices.Contains(args, "--dangerously-skip-permissions") != (mode == harness.ModeYolo) {
			t.Fatalf("%s arguments = %q", mode, args)
		}
	}
	if _, err := start("worker", harness.ModeAuto); !errors.Is(err, harness.ErrModeRejected) || !strings.Contains(err.Error(), "did not apply the auto mode") || !strings.Contains(err.Error(), "/mode ask") {
		t.Fatalf("unavailable mode error = %v", err)
	}
	if _, err := start("mode:reject-set", harness.ModeAuto); !errors.Is(err, harness.ErrModeRejected) || !strings.Contains(err.Error(), "mode denied") {
		t.Fatalf("rejected set_mode error = %v", err)
	}

	asked := false
	a := &Agy{id: "s", options: harness.Options{Mode: harness.ModeYolo, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { asked = true; return false }}}}
	params := json.RawMessage(`{"sessionId":"s","toolCall":{},"options":[{"optionId":"forever","kind":"allow_always"},{"optionId":"no","kind":"reject_once"}]}`)
	if reply := encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`1`), Method: "session/request_permission", Params: params})); !asked || !strings.Contains(reply, `"optionId":"no"`) {
		t.Fatalf("permanent approval = %s, asked = %t", reply, asked)
	}
}

func TestAgyLiveModeSwitching(t *testing.T) {
	start := func(scenario string, opts harness.Options) (*Agy, error) {
		command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
			return cmd
		}
		return startAgy(t.Context(), command, opts, "chosen", "")
	}

	t.Run("switches ask <-> auto concurrently during session/prompt", func(t *testing.T) {
		started := make(chan struct{}, 1)
		var activities []harness.ActivityEvent
		agy, err := start("live-mode", harness.Options{
			Mode:   harness.ModeAsk,
			Secret: "sensitive",
			Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) {
				activities = append(activities, e)
				if !e.Done {
					select {
					case started <- struct{}{}:
					default:
					}
				}
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer agy.Close()

		type turnResult struct {
			text string
			err  error
		}
		done := make(chan turnResult, 1)
		go func() {
			text, err := agy.Turn(t.Context(), "hello")
			done <- turnResult{text, err}
		}()

		<-started
		if err := agy.SetMode(t.Context(), harness.ModeAuto); err != nil {
			t.Fatalf("SetMode(auto) = %v", err)
		}
		if err := agy.SetMode(t.Context(), harness.ModeYolo); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("SetMode(yolo) = %v, want ErrLiveModeUnsupported", err)
		}
		if err := agy.SetMode(t.Context(), harness.ModeAsk); err != nil {
			t.Fatalf("SetMode(ask) = %v", err)
		}
		res := <-done
		if res.err != nil || res.text != "auto,default" {
			t.Fatalf("turn = %q, %v", res.text, res.err)
		}
		wantAct := []harness.ActivityEvent{
			{ID: "lm1", Label: "running [redacted]", Done: false},
			{ID: "lm1", Label: "running [redacted]", Done: true},
		}
		if !reflect.DeepEqual(activities, wantAct) {
			t.Fatalf("activities = %+v, want %+v", activities, wantAct)
		}
	})

	t.Run("rejects live switch when launched in yolo or mode unavailable", func(t *testing.T) {
		agy, err := start("mode:yolo", harness.Options{Mode: harness.ModeYolo})
		if err != nil {
			t.Fatal(err)
		}
		defer agy.Close()
		if err := agy.SetMode(t.Context(), harness.ModeAsk); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("SetMode on yolo launch = %v, want ErrLiveModeUnsupported", err)
		}

		worker, err := start("worker", harness.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer worker.Close()
		if err := worker.SetMode(t.Context(), harness.ModeAuto); !errors.Is(err, harness.ErrModeRejected) {
			t.Fatalf("SetMode unavailable = %v, want ErrModeRejected", err)
		}
	})

	t.Run("maps RPC error to ErrModeRejected", func(t *testing.T) {
		started := make(chan struct{}, 1)
		agy, err := start("live-mode-reject", harness.Options{
			Mode: harness.ModeAsk,
			Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) {
				if !e.Done {
					select {
					case started <- struct{}{}:
					default:
					}
				}
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer agy.Close()

		done := make(chan error, 1)
		go func() {
			_, err := agy.Turn(t.Context(), "hello")
			done <- err
		}()
		<-started
		err = agy.SetMode(t.Context(), harness.ModeAuto)
		if !errors.Is(err, harness.ErrModeRejected) || !strings.Contains(err.Error(), "mode switch refused") {
			t.Fatalf("SetMode error = %v", err)
		}
		if turnErr := <-done; turnErr != nil {
			t.Fatalf("turn err = %v", turnErr)
		}
	})
}

func TestAgySkillsDiscovery(t *testing.T) {
	command := func(mode string) func(context.Context, string, ...string) *exec.Cmd {
		return func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
			return cmd
		}
	}

	models, err := agyModels(t.Context(), command("commands"), 1500*time.Millisecond)
	wantSkills := []harness.Skill{
		{Name: "build", Description: "Build app"},
		{Name: "plan", Description: "Plan task"},
	}
	if err != nil || !reflect.DeepEqual(models.IDs, []string{"default", "chosen"}) || !reflect.DeepEqual(models.Skills, wantSkills) {
		t.Fatalf("models = %+v, err = %v", models, err)
	}
	if len(models.Skills) > 0 {
		models.Skills[0].Name = "mutated"
	}

	start := time.Now()
	models, err = agyModels(t.Context(), command("no-commands"), 80*time.Millisecond)
	if err != nil || !reflect.DeepEqual(models.IDs, []string{"default", "chosen"}) || len(models.Skills) != 0 || time.Since(start) > 2*time.Second {
		t.Fatalf("no-commands models = %+v, err = %v, elapsed = %s", models, err, time.Since(start))
	}
}

func TestAgyMalformedPermissionAndCloseWaits(t *testing.T) {
	start := func(scenario string, opts harness.Options) *Agy {
		t.Helper()
		command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
			return cmd
		}
		agy, err := startAgy(t.Context(), command, opts, "chosen", "")
		if err != nil {
			t.Fatal(err)
		}
		return agy
	}

	t.Run("malformed permission returns -32602 instead of hanging", func(t *testing.T) {
		agy := start("malformed-permission", harness.Options{})
		defer agy.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		_, err := agy.Turn(ctx, "hello")
		if err == nil || !strings.Contains(err.Error(), "Invalid Antigravity permission request") {
			t.Fatalf("turn err = %v, want invalid permission request error", err)
		}
	})

	t.Run("close waits for in-flight permission handler", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		agy := start("close-waits-permission", harness.Options{
			Host: harnesstest.Host{OnApprove: func(harness.Permission) bool {
				close(entered)
				<-release
				return false
			}},
		})
		turnDone := make(chan error, 1)
		go func() {
			_, err := agy.Turn(t.Context(), "hello")
			turnDone <- err
		}()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("permission handler was not entered")
		}
		closed := make(chan struct{})
		go func() {
			agy.Close()
			close(closed)
		}()
		select {
		case <-closed:
			t.Fatal("Close returned while permission handler was still running")
		case <-time.After(50 * time.Millisecond):
		}
		close(release)
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("Close did not return after permission handler finished")
		}
		<-turnDone
	})
}

func TestAgyUsage(t *testing.T) {
	command := func(mode string) func(context.Context, string, ...string) *exec.Cmd {
		return func(ctx context.Context, name string, args ...string) *exec.Cmd {
			if name != "agy" || !reflect.DeepEqual(args, []string{"usage", "--json"}) {
				t.Fatalf("unexpected command %s %v", name, args)
			}
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
			return cmd
		}
	}

	t.Run("normalizes remaining_fraction and parses reset_time", func(t *testing.T) {
		got := agyUsage(t.Context(), command("usage-ok"))
		t1, _ := time.Parse(time.RFC3339, "2026-12-22T21:00:00Z")
		t2, _ := time.Parse(time.RFC3339, "2026-12-31T00:00:00Z")
		want := harness.ProviderUsage{
			Provider: "agy",
			Groups: []harness.UsageGroup{
				{
					Name: "Gemini",
					Windows: []harness.UsageWindow{
						{Label: "5h", UsedPercent: 75, ResetsAt: t1},
						{Label: "weekly", UsedPercent: 0},
					},
				},
				{
					Name: "Claude",
					Windows: []harness.UsageWindow{
						{Label: "Monthly", UsedPercent: 100, ResetsAt: t2},
					},
				},
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("usage = %+v, want %+v", got, want)
		}
	})

	t.Run("reports note when no groups returned", func(t *testing.T) {
		got := agyUsage(t.Context(), command("usage-empty"))
		if got.Err != "" || got.Note == "" || len(got.Groups) != 0 {
			t.Fatalf("usage-empty = %+v", got)
		}
	})

	t.Run("reports status, stderr, and decode errors", func(t *testing.T) {
		if got := agyUsage(t.Context(), command("usage-fail")); !strings.Contains(got.Err, "not signed in") {
			t.Fatalf("usage-fail = %+v", got)
		}
		if got := agyUsage(t.Context(), command("usage-stderr")); !strings.Contains(got.Err, "usage command failed") {
			t.Fatalf("usage-stderr = %+v", got)
		}
		if got := agyUsage(t.Context(), command("usage-invalid")); !strings.Contains(got.Err, "decode Antigravity usage") {
			t.Fatalf("usage-invalid = %+v", got)
		}
	})
}

func TestAgyReadOnly(t *testing.T) {
	var args []string
	command := func(ctx context.Context, _ string, given ...string) *exec.Cmd {
		args = given
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
		cmd.Env = append(os.Environ(), "RELAY_TEST_AGY=mode:default")
		return cmd
	}
	for _, mode := range []harness.Mode{harness.ModeAsk, harness.ModeYolo} {
		if mode == harness.ModeAsk {
			t.Setenv("RELAY_TEST_GUARD", "1")
		}
		agy, err := startAgy(t.Context(), command, harness.Options{Mode: mode, ReadOnly: true, WorkDir: t.TempDir()}, "chosen", "")
		if err != nil {
			t.Fatal(mode, err)
		}
		if !reflect.DeepEqual(args, []string{"acp", "--sandbox"}) {
			t.Fatalf("%s arguments = %q", mode, args)
		}
		if mode == harness.ModeAsk {
			if _, err := agy.Turn(t.Context(), "hello"); err != nil {
				t.Fatal(err)
			}
		} else if err := agy.SetMode(t.Context(), harness.ModeAsk); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("live mode change = %v", err)
		}
		agy.Close()
	}

	for _, kind := range []string{"edit", "delete", "move"} {
		a := &Agy{id: "s", options: harness.Options{Mode: harness.ModeYolo, ReadOnly: true, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { return true }}}}
		params := json.RawMessage(`{"sessionId":"s","toolCall":{"kind":"` + kind + `"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)
		if reply := encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`1`), Method: "session/request_permission", Params: params})); !strings.Contains(reply, `"optionId":"no"`) {
			t.Fatalf("%s reply = %s", kind, reply)
		}
	}

	for _, kind := range []string{"execute", "other"} {
		asked := 0
		a := &Agy{id: "s", options: harness.Options{Mode: harness.ModeYolo, ReadOnly: true, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { asked++; return false }}}}
		params := json.RawMessage(`{"sessionId":"s","toolCall":{"kind":"` + kind + `"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)
		if reply := encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`1`), Method: "session/request_permission", Params: params})); asked != 1 || !strings.Contains(reply, `"optionId":"no"`) {
			t.Fatalf("%s reply = %s, asked = %d", kind, reply, asked)
		}
	}

	call := json.RawMessage(`{"kind":"execute","rawInput":{"CommandLine":"go test","Cwd":"/repo/pkg"}}`)
	if got := agyRequest(call, "/repo").Grant; got != "Antigravity\x00pkg\x00go test" {
		t.Fatalf("grant = %q", got)
	}
}

func TestApprovals(t *testing.T) {
	harnesstest.CheckApproval(t, `"optionId":"yes"`, `"optionId":"no"`, func(t *testing.T, options harness.Options) string {
		a := &Agy{id: "s", options: options}
		return encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`1`), Method: "session/request_permission", Params: json.RawMessage(`{"sessionId":"s","toolCall":{"kind":"execute","rawInput":{"CommandLine":"echo hidden"}},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)}))
	})
}

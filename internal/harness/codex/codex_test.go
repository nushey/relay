package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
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

func TestCodexAppServer(t *testing.T) {
	t.Run("identifies SQLite startup failure without leaking stderr", func(t *testing.T) {
		c, err := startCodexTest(t, "sqlite", harness.Options{})
		if c != nil {
			c.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "SQLite") || strings.Contains(err.Error(), "private-path") {
			t.Fatalf("startup error = %v", err)
		}
	})
	t.Run("preserves events received before start acknowledgement", func(t *testing.T) {
		var progress []string
		var activities []harness.ActivityEvent
		c, err := startCodexTest(t, "early", harness.Options{
			Host: harnesstest.Host{
				OnProgress: func(tool string) { progress = append(progress, tool) },
				OnActivity: func(e harness.ActivityEvent) { activities = append(activities, e) },
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		answer, err := c.Turn(t.Context(), "delegate")
		if err != nil || answer != "immediate" {
			t.Fatalf("early answer = %q, %v", answer, err)
		}
		if !reflect.DeepEqual(progress, []string{"Command: go vet [redacted]", ""}) {
			t.Fatalf("progress = %q", progress)
		}
		wantAct := []harness.ActivityEvent{
			{ID: "c1", Label: "Command: go vet [redacted]", Done: false},
			{ID: "c1", Label: "Command: go vet [redacted]", Done: true},
		}
		if !reflect.DeepEqual(activities, wantAct) {
			t.Fatalf("activities = %+v, want %+v", activities, wantAct)
		}
		if err := c.SetMode(t.Context(), harness.ModeAuto); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("SetMode = %v, want ErrLiveModeUnsupported", err)
		}
	})
	t.Run("continues the same thread after approval", func(t *testing.T) {
		var approval string
		c, err := startCodexTest(t, "chatgpt", harness.Options{Host: harnesstest.Host{OnApprove: func(request harness.Permission) bool {
			approval = request.Action + ": " + request.Detail
			return false
		}}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if c.Model() != "requested-model" {
			t.Fatalf("model = %q", c.Model())
		}
		for _, input := range []string{"delegate", "read result"} {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			answer, err := c.Turn(ctx, input)
			cancel()
			if err != nil || answer != "answer to "+input {
				t.Fatalf("Turn(%q) = %q, %v", input, answer, err)
			}
		}
		if approval != "run a command: check the project\nReason: [redacted]" {
			t.Fatalf("approval = %q", approval)
		}
		if c.Model() != "reported-model" {
			t.Fatalf("rerouted model = %q", c.Model())
		}
	})
	t.Run("rejects API key authentication", func(t *testing.T) {
		c, err := startCodexTest(t, "apiKey", harness.Options{})
		if c != nil {
			c.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "ChatGPT sign-in") {
			t.Fatalf("start error = %v", err)
		}
	})
	t.Run("returns an error on process exit during a turn", func(t *testing.T) {
		c, err := startCodexTest(t, "exit", harness.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if !c.Alive() {
			t.Fatal("process reported dead before the turn")
		}
		_, err = c.Turn(ctx, "delegate")
		if err == nil || !strings.Contains(err.Error(), "without confirmation") || !strings.Contains(err.Error(), "key [redacted]\nlast diagnostic") || len(err.Error()) > 1000 {
			t.Fatalf("turn error = %v", err)
		}
		if c.Alive() {
			t.Fatal("dead process reported alive")
		}
	})
	t.Run("discovers visible text models without opening a thread", func(t *testing.T) {
		command, _ := codexTestCommand(t, "models")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		models, err := codexModels(ctx, command)
		if err != nil || !reflect.DeepEqual(models.IDs, []string{"model-one", "model-two"}) || len(models.Skills) != 0 {
			t.Fatalf("models = %+v, %v", models, err)
		}
	})
	t.Run("discovers enabled skills alongside models and ignores skills/list error", func(t *testing.T) {
		command, _ := codexTestCommand(t, "models-skills")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		models, err := codexModels(ctx, command)
		wantSkills := []harness.Skill{
			{Name: "alpha", Description: "Short alpha"},
			{Name: "beta", Description: "Long beta"},
		}
		if err != nil || !reflect.DeepEqual(models.IDs, []string{"model-one", "model-two"}) || !reflect.DeepEqual(models.Skills, wantSkills) {
			t.Fatalf("models = %+v, %v", models, err)
		}

		errCmd, _ := codexTestCommand(t, "models-skills-error")
		models, err = codexModels(ctx, errCmd)
		if err != nil || !reflect.DeepEqual(models.IDs, []string{"model-one", "model-two"}) || len(models.Skills) != 0 {
			t.Fatalf("models-skills-error: models = %+v, %v", models, err)
		}
	})
	t.Run("resumes a native thread with the session MCP", func(t *testing.T) {
		c, err := startCodexTest(t, "resume", harness.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if c.ID() != "thread-1" {
			t.Fatalf("resumed ID = %q", c.ID())
		}
		answer, err := c.Turn(t.Context(), "delegate")
		if err != nil || answer != "immediate" {
			t.Fatalf("resumed answer = %q, %v", answer, err)
		}
	})
	for _, mode := range []string{"quota", "spend"} {
		t.Run("opens a worker without Relay MCP and distinguishes "+mode+" exhaustion keeping partial text", func(t *testing.T) {
			c, err := startCodexTest(t, mode, harness.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if c.Model() != "requested-model" {
				t.Fatalf("native default model = %q", c.Model())
			}
			text, err := c.Turn(t.Context(), "delegate")
			var hErr *harness.Error
			if !errors.Is(err, harness.ErrQuota) || !errors.As(err, &hErr) || hErr.Harness != "codex" || hErr.Kind != harness.KindQuota || !harness.Quota(err) || !strings.Contains(err.Error(), "usage exhausted") || text != "partial work" {
				t.Fatalf("quota turn = %q, %v", text, err)
			}
			if c.ID() != "thread-1" {
				t.Fatalf("ID after failed turn = %q", c.ID())
			}
		})
	}
	for _, mode := range []string{"missing", "mismatch"} {
		t.Run("resume "+mode, func(t *testing.T) {
			c, err := startCodexTest(t, mode, harness.Options{})
			if c != nil {
				c.Close()
			}
			if !errors.Is(err, harness.ErrSessionNotFound) {
				t.Fatalf("resume error = %v", err)
			}
		})
	}
	t.Run("answers native questions apart from approvals and elicitations", func(t *testing.T) {
		var c *Codex
		var asked [][]harness.Question
		var notices, approvals []string
		options := harness.Options{
			Host: harnesstest.Host{
				OnApprove: func(request harness.Permission) bool {
					approvals = append(approvals, request.Detail)
					return false
				},
				OnAsk: func(questions []harness.Question) (map[string][]string, bool) {
					if c.ID() != "thread-1" {
						t.Errorf("ID during turn = %q", c.ID())
					}
					asked = append(asked, questions)
					if len(asked) == 2 {
						return nil, false
					}
					return map[string][]string{"scope": {"Narrow"}, "token": {"typed [redacted]"}}, true
				},
				OnNotify: func(message string) { notices = append(notices, message) },
			},
		}
		var err error
		c, err = startCodexTest(t, "question", options)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		answer, err := c.Turn(t.Context(), "delegate")
		if err != nil || answer != "answer to delegate" {
			t.Fatalf("turn = %q, %v", answer, err)
		}
		want := []harness.Question{
			{ID: "scope", Header: "Scope", Text: "Which scope?", Choices: []harness.Choice{{Label: "Narrow", Description: "Only this file"}, {Label: "Wide", Description: "Whole project"}}, Other: true},
			{ID: "token", Header: "Token", Text: "Paste [redacted]", Secret: true},
		}
		if len(asked) != 2 || !reflect.DeepEqual(asked[0], want) || len(asked[1]) != 1 || asked[1][0].ID != "retry" {
			t.Fatalf("questions = %+v", asked)
		}
		if len(approvals) != 1 || !strings.Contains(approvals[0], "check the project") {
			t.Fatalf("approvals = %q", approvals)
		}
		if len(notices) != 1 || !strings.Contains(notices[0], "docs") || !strings.Contains(notices[0], "Sign in") || strings.Contains(notices[0], "bridge-secret") {
			t.Fatalf("notices = %q", notices)
		}
	})
	t.Run("waits for the interrupt and ends the process", func(t *testing.T) {
		c, err := startCodexTest(t, "cancel", harness.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)
		start := time.Now()
		text, err := c.Turn(ctx, "delegate")
		if !errors.Is(err, context.Canceled) || text != "partial" || time.Since(start) >= c.grace || c.Alive() || c.ID() != "thread-1" {
			t.Fatalf("cancelled turn = %q, %v after %s, alive = %t", text, err, time.Since(start), c.Alive())
		}
	})
	for _, mode := range []string{"cancel-child", "stuck"} {
		t.Run("leaves no command running when cancelled: "+mode, func(t *testing.T) {
			testkit.CancelWithChild(t, func(ctx context.Context) error {
				c, err := startCodexTest(t, mode, harness.Options{})
				if err != nil {
					return err
				}
				c.grace = 200 * time.Millisecond
				_, err = c.Turn(ctx, "delegate")
				return err
			})
		})
	}
	t.Run("cancels questions without a callback", func(t *testing.T) {
		c := &Codex{}
		reply, err := c.reply(codexMessage{ID: json.RawMessage(`"q"`), Method: "item/tool/requestUserInput", Params: json.RawMessage(`{"questions":[{"id":"a","question":"?"}]}`)})
		if got := encodeReply(t, reply); err != nil || got != `{"error":{"code":-32800,"message":"The user cancelled the request"},"id":"q"}` {
			t.Fatalf("reply = %s, %v", got, err)
		}
	})
}

func startCodexTest(t *testing.T, mode string, options harness.Options) (*Codex, error) {
	t.Helper()
	command, program := codexTestCommand(t, mode)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	if mode == "quota" || mode == "spend" {
		return openCodex(ctx, command, options, "", "")
	}
	resume := ""
	switch mode {
	case "resume":
		resume = "thread-1"
	case "missing", "mismatch":
		resume = "missing-thread"
	}
	options.Executable, options.Endpoint, options.Secret = program, "bridge-endpoint", "bridge-secret"
	return openCodex(ctx, command, options, "requested-model", resume)
}

func codexTestCommand(t *testing.T, mode string) (func(context.Context, string, ...string) *exec.Cmd, string) {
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
	if mode == "sqlite" {
		fmt.Fprintln(os.Stderr, "Error: failed to initialize sqlite state runtime under private-path")
		os.Exit(1)
	}
	in := json.NewDecoder(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	read := func(method string) codexMessage {
		var message codexMessage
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
	reply := func(request codexMessage, result any) {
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
			map[string]any{"id": "preset-one", "model": "model-one", "inputModalities": []string{"text"}},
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
	if mode == "resume" || mode == "missing" || mode == "mismatch" {
		method = "thread/resume"
	}
	thread := read(method)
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
	for name, server := range config.Config {
		if !strings.HasPrefix(name, "mcp_servers.relay_") || server.Command != os.Args[0] || !server.Required ||
			!reflect.DeepEqual(server.Args, []string{"mcp"}) || !reflect.DeepEqual(server.Env, map[string]string{"RELAY_ENDPOINT": "bridge-endpoint", "RELAY_SECRET": "bridge-secret"}) {
			os.Exit(2)
		}
	}
	if strings.HasPrefix(mode, "policy:") {
		var policy map[string]any
		_ = json.Unmarshal(thread.Params, &policy)
		if cwd, _ := os.Getwd(); policy["cwd"] != nil && policy["cwd"] != cwd {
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
		notify("item/completed", map[string]any{"threadId": "thread-1", "turnId": turnID, "item": map[string]string{"type": "agentMessage", "text": "answer to " + text}})
		notify("turn/completed", map[string]any{"threadId": "other-thread", "turn": map[string]string{"id": turnID, "status": "failed"}})
		notify("turn/completed", map[string]any{"threadId": "thread-1", "turn": map[string]string{"id": turnID, "status": "completed"}})
	}
	os.Exit(0)
}

func TestCodexRequestsAreReadable(t *testing.T) {
	const edit = "item/fileChange/requestApproval"
	const command = "item/commandExecution/requestApproval"
	c := &Codex{threadID: "thread-1"}
	c.track(codexMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread-1","item":{"id":"e1","type":"fileChange","changes":[{"path":"/p/a.go","kind":{"type":"update","move_path":"/p/b.go"}}]}}`)})
	for _, test := range []struct {
		method, params string
		want           harness.Permission
	}{
		{edit, `{"itemId":"e1"}`, harness.Permission{Action: "edit files", Detail: "/p/a.go\n/p/b.go", Paths: []string{"/p/a.go", "/p/b.go"}}},
		{edit, `{"itemId":"e1","grantRoot":"/p"}`, harness.Permission{Action: "edit files", Detail: "/p/a.go\n/p/b.go\nAlso allows later writes under /p"}},
		{edit, `{"itemId":"e2"}`, harness.Permission{Action: "use the tool " + edit, Detail: "{\n  \"itemId\": \"e2\"\n}"}},
		{command, `{"itemId":"c1","kind":"command","command":"pwsh -Command 'go test'","cwd":"/p","commandActions":[{"type":"unknown","command":"go test"}]}`,
			harness.Permission{Action: "run a command", Detail: "go test", Grant: "Codex\x00/p\x00pwsh -Command 'go test'"}},
		{command, `{"command":"rm x","commandActions":[{"type":"unknown","command":"go test"}],"approvalId":"retry"}`, harness.Permission{Action: "run a command", Detail: "rm x"}},
		{command, `{"command":"curl x","networkApprovalContext":{"host":"example.com"}}`, harness.Permission{Action: "access the network", Detail: "example.com\ncurl x"}},
		{command, `{"kind":"writeStdin","command":"y"}`, harness.Permission{Action: "use the tool " + command, Detail: "{\n  \"kind\": \"writeStdin\",\n  \"command\": \"y\"\n}"}},
	} {
		if got, err := c.permission(codexMessage{Method: test.method, Params: json.RawMessage(test.params)}); err != nil || !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s = %+v, %v", test.params, got, err)
		}
	}
	for allow, want := range map[bool]string{
		true:  `{"id":1,"result":{"_meta":null,"action":"accept","content":{}}}`,
		false: `{"id":1,"result":{"_meta":null,"action":"decline","content":null}}`,
	} {
		var asked harness.Permission
		c := &Codex{options: harness.Options{Host: harnesstest.Host{OnApprove: func(p harness.Permission) bool { asked = p; return allow }}}}
		reply, err := c.reply(codexMessage{ID: json.RawMessage(`1`), Method: "mcpServer/elicitation/request", Params: json.RawMessage(`{"serverName":"relay_x","message":"Allow?","_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"delegate","tool_params":{"task":"x"}}}`)})
		if got := encodeReply(t, reply); err != nil || got != want || asked.Action != "use the tool relay_x/delegate" || !strings.Contains(asked.Detail, `"task": "x"`) || asked.Grant != "" {
			t.Fatalf("reply = %s, permission = %+v, %v", got, asked, err)
		}
	}
}

func TestCodexModes(t *testing.T) {
	for mode, policy := range map[harness.Mode]string{
		harness.ModeAsk:  "untrusted user danger-full-access",
		harness.ModeAuto: "on-request auto_review workspace-write",
		harness.ModeYolo: "never user danger-full-access",
	} {
		c, err := startCodexTest(t, "policy:"+policy, harness.Options{Mode: mode})
		if err != nil {
			t.Fatal(mode, err)
		}
		c.Close()
	}
	if c, err := startCodexTest(t, "permissive", harness.Options{Mode: harness.ModeAsk}); err == nil || !strings.Contains(err.Error(), "did not apply the ask mode") {
		t.Fatal(c, err)
	}
}

func TestCodexUsage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	t.Run("parses rateLimits and deduplicates rateLimitsByLimitId", func(t *testing.T) {
		cmd, _ := codexTestCommand(t, "usage")
		got := codexUsage(ctx, cmd)
		want := harness.ProviderUsage{
			Provider: "codex",
			Plan:     "pro",
			Groups: []harness.UsageGroup{
				{
					Name: "Codex",
					Windows: []harness.UsageWindow{
						{Label: "5h", UsedPercent: 42.5, ResetsAt: time.Unix(1766422800, 0).UTC()},
						{Label: "weekly", UsedPercent: 100, ResetsAt: time.Unix(1766937600, 0).UTC()},
					},
				},
				{
					Name: "Codex Spark",
					Windows: []harness.UsageWindow{
						{Label: "1d", UsedPercent: 0},
						{Label: "90m", UsedPercent: 10},
					},
				},
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("usage = %+v, want %+v", got, want)
		}
	})

	t.Run("reports note when no limits returned", func(t *testing.T) {
		cmd, _ := codexTestCommand(t, "usage-empty")
		got := codexUsage(ctx, cmd)
		if got.Err != "" || got.Note == "" || len(got.Groups) != 0 {
			t.Fatalf("usage = %+v", got)
		}
	})

	t.Run("reports RPC and auth errors", func(t *testing.T) {
		errCmd, _ := codexTestCommand(t, "usage-error")
		if got := codexUsage(ctx, errCmd); !strings.Contains(got.Err, "rate limits unavailable") {
			t.Fatalf("usage-error = %+v", got)
		}
		authCmd, _ := codexTestCommand(t, "apiKey")
		if got := codexUsage(ctx, authCmd); !strings.Contains(got.Err, "ChatGPT sign-in") {
			t.Fatalf("apiKey usage = %+v", got)
		}
	})
}

func TestCodexReadOnly(t *testing.T) {
	for mode, policy := range map[harness.Mode]string{
		harness.ModeAsk:  "untrusted user read-only",
		harness.ModeAuto: "never user read-only",
		harness.ModeYolo: "never user read-only",
	} {
		c, err := startCodexTest(t, "policy:"+policy, harness.Options{Mode: mode, ReadOnly: true, WorkDir: t.TempDir()})
		if err != nil {
			t.Fatal(mode, err)
		}
		c.Close()
	}

	var replies []string
	var asked []harness.Permission
	c := &Codex{options: harness.Options{ReadOnly: true, GrantRoot: "/repo", Host: harnesstest.Host{OnApprove: func(p harness.Permission) bool {
		asked = append(asked, p)
		return true
	}}}}
	for _, request := range []struct{ method, params string }{
		{"item/fileChange/requestApproval", `{"itemId":"e1"}`},
		{"item/permissions/requestApproval", `{"permissions":{"fileSystem":{"write":["/repo"]}}}`},
		{"item/commandExecution/requestApproval", `{"command":"go test","cwd":"/repo/pkg"}`},
	} {
		reply, err := c.reply(codexMessage{ID: json.RawMessage(`1`), Method: request.method, Params: json.RawMessage(request.params)})
		if err != nil {
			t.Fatal(err)
		}
		replies = append(replies, encodeReply(t, reply))
	}
	want := []string{
		`{"id":1,"result":{"decision":"decline"}}`,
		`{"id":1,"result":{"permissions":{},"scope":"turn"}}`,
		`{"id":1,"result":{"decision":"accept"}}`,
	}
	if !reflect.DeepEqual(replies, want) || len(asked) != 1 || asked[0].Grant != "Codex\x00pkg\x00go test" {
		t.Fatalf("replies = %s, asked = %+v", replies, asked)
	}
}

func answer(t *testing.T, options harness.Options, method, params string) string {
	t.Helper()
	c := &Codex{options: options}
	reply, err := c.reply(codexMessage{ID: json.RawMessage(`1`), Method: method, Params: json.RawMessage(params)})
	if err != nil {
		t.Fatal(err)
	}
	return encodeReply(t, reply)
}

func TestMissingHost(t *testing.T) {
	for name, test := range map[string]struct{ method, params, want string }{
		"question": {
			"item/tool/requestUserInput", `{"questions":[{"id":"q","question":"Which?"}]}`,
			`The user cancelled the request`,
		},
		"elicitation": {
			"mcpServer/elicitation/request", `{"serverName":"docs","message":"Sign in"}`,
			`"action":"cancel"`,
		},
	} {
		if got := answer(t, harness.Options{}, test.method, test.params); !strings.Contains(got, test.want) {
			t.Errorf("%s = %s, want %s", name, got, test.want)
		}
	}
}

func TestApprovals(t *testing.T) {
	for _, test := range []struct{ name, allow, deny, method, params string }{
		{"command", `"decision":"accept"`, `"decision":"decline"`,
			"item/commandExecution/requestApproval", `{"command":"echo hidden"}`},
		{"file change", `"decision":"accept"`, `"decision":"decline"`,
			"item/fileChange/requestApproval", `{"reason":"hidden"}`},
		{"permissions", `"permissions":{"network":true}`, `"permissions":{}`,
			"item/permissions/requestApproval", `{"permissions":{"network":true},"reason":"hidden"}`},
		{"MCP tool", `"action":"accept"`, `"action":"decline"`,
			"mcpServer/elicitation/request", `{"serverName":"docs","_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"publish","tool_params":{"key":"hidden"}}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			harnesstest.CheckApproval(t, test.allow, test.deny, func(t *testing.T, options harness.Options) string {
				return answer(t, options, test.method, test.params)
			})
		})
	}
}

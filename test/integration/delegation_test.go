package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/registry"
	"github.com/nushey/relay/internal/session"
)

func TestMain(m *testing.M) {
	switch strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") {
	case "codex":
		simulateCodex()
	case "claude":
		simulateClaude()
	default:
		os.Exit(m.Run())
	}
}

func TestDelegationAcrossProcesses(t *testing.T) {
	installSimulatedCLIs(t)
	ctx := t.Context()
	discovery := registry.DiscoverAll(ctx)
	if want := map[string][]string{"codex": {"requested-model"}, "claude": {"detected-provider-model"}}; !reflect.DeepEqual(discovery.Models, want) {
		t.Fatalf("models = %v, unavailable = %v", discovery.Models, discovery.Unavailable)
	}
	c := session.New(discovery.Models)
	codex, err := registry.Open(ctx, harness.Options{Executable: "relay", Endpoint: "bridge-endpoint", Secret: "bridge-secret"}, "codex", "requested-model", "")
	if err != nil {
		t.Fatal(err)
	}
	defer codex.Close()
	var id, handoff string
	turnEnded := false
	turn := func(ctx context.Context, input string) (string, error) {
		if id == "" {
			job, err := c.Delegate(session.Request{Model: discovery.Models["claude"][0], Task: "Change the file"})
			if err != nil {
				return "", err
			}
			id = job.ID
			answer, err := codex.Turn(ctx, input)
			turnEnded = true
			return answer, err
		}
		job, err := c.Lookup(id)
		if err != nil || !strings.Contains(input, id) || job.Result != "finished" || job.Observed != "observed-provider-model" {
			return "", fmt.Errorf("handoff = %q, job = %+v, err = %w", input, job, err)
		}
		handoff = input
		return codex.Turn(ctx, input)
	}
	run := func(ctx context.Context, job session.Job, task string) (string, string, error) {
		if !turnEnded || codex.Model() != "reported-model" {
			return "", "", errors.New("worker started before Codex finished")
		}
		return runClaude(ctx, job, task)
	}
	answer, err := c.Chat(ctx, "delegate", turn, run, func(session.Job) {})
	if err != nil || handoff == "" || answer != "answer to "+handoff {
		t.Fatalf("answer = %q, handoff = %q, err = %v", answer, handoff, err)
	}
}

func TestDelegationEffortAcrossProcesses(t *testing.T) {
	installSimulatedCLIs(t)
	ctx := t.Context()
	discovery := registry.DiscoverAll(ctx)
	specs := map[string][]session.ModelSpec{}
	for name, models := range discovery.Specs {
		for _, model := range models {
			specs[name] = append(specs[name], session.ModelSpec{ID: model.ID, Aliases: model.Aliases, Effort: session.EffortSpec(model.Effort)})
		}
	}
	c := session.New(discovery.Models)
	c.Aliases = discovery.Aliases
	c.SetModelSpecs(specs)
	for name, want := range map[string]struct {
		model string
		spec  session.EffortSpec
	}{
		"codex":  {"requested-model", session.EffortSpec{Levels: []string{"low", "high", "ultra"}, Default: "low"}},
		"claude": {"detected-provider-model", session.EffortSpec{Levels: []string{"low", "high", "max"}}},
	} {
		if got := c.Efforts(name, want.model); !reflect.DeepEqual(got, want.spec) {
			t.Fatalf("%s effort = %+v, unavailable = %v", name, got, discovery.Unavailable)
		}
	}
	codex, err := registry.Open(ctx, harness.Options{Effort: "high"}, "codex", "requested-model", "")
	if err != nil {
		t.Fatal(err)
	}
	defer codex.Close()
	if codex.Effort() != "high" {
		t.Fatalf("codex effort = %q", codex.Effort())
	}
	var id string
	turn := func(ctx context.Context, input string) (string, error) {
		if id == "" {
			request := session.Request{Model: "detected-alias", Task: "Change the file", Effort: "ultra"}
			want := `unsupported effort "ultra" for claude/detected-alias; supported: low, high, max`
			if _, err := c.Delegate(request); err == nil || err.Error() != want {
				return "", fmt.Errorf("rejection = %w", err)
			}
			request.Model, request.Effort = "detected-provider-model", "high"
			job, err := c.Delegate(request)
			if err != nil {
				return "", err
			}
			id = job.ID
		}
		return codex.Turn(ctx, input)
	}
	if _, err := c.Chat(ctx, "delegate", turn, runClaude, func(session.Job) {}); err != nil {
		t.Fatal(err)
	}
	job, err := c.Lookup(id)
	if err != nil || job.Effort != "high" || job.Result != "finished --effort=high" {
		t.Fatalf("job = %+v, err = %v", job, err)
	}
}

func runClaude(ctx context.Context, job session.Job, task string) (string, string, error) {
	options := harness.Options{Effort: job.Effort, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { return true }}}
	agent, err := registry.Open(ctx, options, "claude", job.Model, "")
	if err != nil {
		return "", "", err
	}
	defer agent.Close()
	text, err := agent.Turn(ctx, task)
	return text, agent.Model(), err
}

func installSimulatedCLIs(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	} {
		t.Setenv(key, "")
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, name := range []string{"codex", "claude"} {
		path := filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			path += ".exe"
		}
		if err := os.WriteFile(path, binary, 0o755); err != nil {
			t.Fatal(err)
		}
		if found, err := exec.LookPath(name); err != nil || filepath.Dir(found) != dir {
			t.Fatalf("%s resolves to %q instead of the simulated CLI: %v", name, found, err)
		}
	}
}

func check(ok bool, format string, args ...any) {
	if !ok {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
		os.Exit(2)
	}
}

func simulateCodex() {
	check(reflect.DeepEqual(os.Args[1:], []string{"app-server", "--stdio"}), "unexpected Codex arguments: %q", os.Args[1:])
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	write := func(message map[string]any) {
		err := out.Encode(message)
		check(err == nil, "write Codex message: %v", err)
	}
	for turns := 0; ; {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Model    string                     `json:"model"`
				Config   map[string]json.RawMessage `json:"config"`
				ThreadID string                     `json:"threadId"`
				Input    []struct {
					Text string `json:"text"`
				} `json:"input"`
			} `json:"params"`
		}
		if in.Decode(&request) != nil {
			return
		}
		reply := func(result any) { write(map[string]any{"id": request.ID, "result": result}) }
		switch request.Method {
		case "initialize":
			reply(map[string]any{})
		case "initialized":
		case "account/read":
			reply(map[string]any{"account": map[string]string{"type": "chatgpt"}})
		case "model/list":
			reply(map[string]any{"data": []map[string]any{{
				"model":                     "requested-model",
				"supportedReasoningEfforts": []map[string]string{{"reasoningEffort": "low"}, {"reasoningEffort": "high"}, {"reasoningEffort": "ultra"}},
				"defaultReasoningEffort":    "low",
			}}})
		case "skills/list":
			reply(map[string]any{})
		case "thread/start":
			check(request.Params.Model == "requested-model" && len(request.Params.Config) == 1, "unexpected thread: %+v", request.Params)
			var effort string
			if raw, ok := request.Params.Config["model_reasoning_effort"]; ok {
				err := json.Unmarshal(raw, &effort)
				check(err == nil && effort == "high", "unexpected Codex effort: %s", raw)
			}
			reply(map[string]any{"thread": map[string]string{"id": "thread-1"}, "model": "requested-model", "reasoningEffort": effort})
		case "turn/start":
			check(request.Params.ThreadID == "thread-1" && len(request.Params.Input) == 1, "unexpected turn: %+v", request.Params)
			turns++
			turnID := fmt.Sprintf("turn-%d", turns)
			notify := func(method string, params map[string]any) {
				params["threadId"], params["turnId"] = "thread-1", turnID
				write(map[string]any{"method": method, "params": params})
			}
			reply(map[string]any{"turn": map[string]string{"id": turnID, "status": "inProgress"}})
			notify("model/rerouted", map[string]any{"toModel": "reported-model"})
			notify("item/completed", map[string]any{"item": map[string]string{"type": "agentMessage", "text": "answer to " + request.Params.Input[0].Text}})
			notify("turn/completed", map[string]any{"turn": map[string]string{"id": turnID, "status": "completed"}})
		default:
			check(false, "unexpected Codex method: %s", request.Method)
		}
	}
}

func simulateClaude() {
	args := os.Args[1:]
	if reflect.DeepEqual(args, []string{"auth", "status"}) {
		fmt.Println(`{"loggedIn":true,"authMethod":"claude.ai"}`)
		return
	}
	in := json.NewDecoder(os.Stdin)
	var request struct {
		Type    string `json:"type"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	err := in.Decode(&request)
	check(err == nil, "read Claude request: %v", err)
	if request.Type == "control_request" {
		check(slices.Contains(args, "--no-session-persistence"), "unexpected discovery arguments: %q", args)
		fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"relay-init","response":{"models":[{"value":"detected-alias","resolvedModel":"detected-provider-model","supportsEffort":true,"supportedEffortLevels":["low","high","max"]},{"value":"detected-provider-model"}]}}}`)
	} else {
		check(request.Type == "user" && strings.Contains(request.Message.Content, "Change the file"), "unexpected Claude request: %+v", request)
		check(slices.Contains(args, "--model=detected-provider-model") && !slices.Contains(args, "--mcp-config"), "unexpected worker arguments: %q", args)
		fmt.Println(`{"type":"control_request","request_id":"edit-1","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{"file_path":"file.txt"}}}`)
		var reply struct {
			Response struct {
				ID       string `json:"request_id"`
				Response struct {
					Behavior string `json:"behavior"`
				} `json:"response"`
			} `json:"response"`
		}
		err := in.Decode(&reply)
		check(err == nil && reply.Response.ID == "edit-1" && reply.Response.Response.Behavior == "allow", "unexpected approval: %+v, %v", reply, err)
		fmt.Println(`{"type":"system","subtype":"init","model":"configured-only"}`)
		fmt.Println(`{"type":"assistant","message":{"model":"observed-provider-model"}}`)
		result := "finished"
		for _, arg := range args {
			if strings.HasPrefix(arg, "--effort") {
				result += " " + arg
			}
		}
		fmt.Printf(`{"type":"result","subtype":"success","result":%q}`+"\n", result)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

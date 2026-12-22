package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type Agy struct {
	*process[acpFrame]
	options  Options
	id       string
	model    atomic.Value
	nextID   int
	models   []string
	progress tracker
}

type acpRPCError struct {
	code    int
	message string
}

func (e *acpRPCError) Error() string { return e.message }

type acpFrame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type acpModelOption struct {
	Value   string           `json:"value"`
	Options []acpModelOption `json:"options"`
}

type acpModelState struct {
	SessionID string `json:"sessionId"`
	Models    struct {
		Current   string `json:"currentModelId"`
		Available []struct {
			ID string `json:"modelId"`
		} `json:"availableModels"`
	} `json:"models"`
	Modes struct {
		Available []struct {
			ID string `json:"id"`
		} `json:"availableModes"`
	} `json:"modes"`
	Config []struct {
		ID       string           `json:"id"`
		Category string           `json:"category"`
		Type     string           `json:"type"`
		Current  json.RawMessage  `json:"currentValue"`
		Options  []acpModelOption `json:"options"`
	} `json:"configOptions"`
}

func (s acpModelState) modelOptions() (config, current string, ids []string) {
	for _, option := range s.Config {
		if option.Category == "model" && option.Type == "select" {
			_ = json.Unmarshal(option.Current, &current)
			for _, item := range option.Options {
				if item.Value != "" {
					ids = append(ids, item.Value)
				}
				for _, nested := range item.Options {
					if nested.Value != "" {
						ids = append(ids, nested.Value)
					}
				}
			}
			return option.ID, current, ids
		}
	}
	for _, item := range s.Models.Available {
		if item.ID != "" {
			ids = append(ids, item.ID)
		}
	}
	return "", s.Models.Current, ids
}

func AgyModels(ctx context.Context) ([]string, error) {
	agy, err := StartAgy(ctx, Options{}, "", "")
	if err != nil {
		return nil, err
	}
	defer agy.Close()
	if len(agy.models) == 0 {
		return nil, errors.New("Antigravity did not report available models")
	}
	return agy.models, nil
}

func StartAgy(ctx context.Context, options Options, model, resume string) (*Agy, error) {
	return startAgy(ctx, exec.CommandContext, options, model, resume)
}

func startAgy(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, options Options, model, resume string) (*Agy, error) {
	args := []string{"acp"}
	if options.Mode == ModeYolo {
		args = append(args, "--dangerously-skip-permissions")
	}
	p, err := startProcess[acpFrame](ctx, command, "Antigravity", options.Secret, "agy", args...)
	if err != nil {
		return nil, err
	}
	a := &Agy{process: p, options: options, progress: tracker{report: options.Progress, secret: options.Secret}}
	a.model.Store("")
	setupCtx, done := context.WithTimeout(ctx, time.Minute)
	defer done()
	stop := context.AfterFunc(setupCtx, a.cancel)
	defer stop()
	if err := a.setup(setupCtx, options.Executable, options.Endpoint, model, resume); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (a *Agy) setup(ctx context.Context, executable, endpoint, model, resume string) error {
	var initialization struct {
		Protocol int `json:"protocolVersion"`
		Agent    struct {
			Load    bool `json:"loadSession"`
			Session struct {
				Resume *struct{} `json:"resume"`
			} `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
	}
	if err := a.call(ctx, "initialize", map[string]any{
		"protocolVersion": 1, "clientCapabilities": map[string]any{}, "clientInfo": map[string]string{"name": "relay", "version": "0.1.0"},
	}, &initialization, nil); err != nil {
		return err
	}
	if initialization.Protocol != 1 {
		return fmt.Errorf("unsupported Antigravity ACP protocol version %d", initialization.Protocol)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	servers := []map[string]any{}
	if executable != "" {
		servers = append(servers, map[string]any{
			"name": relayServerName(), "command": executable, "args": []string{"mcp"},
			"env": mcpEnvList(Options{Endpoint: endpoint, Secret: a.secret}),
		})
	}
	method := "session/new"
	params := map[string]any{"cwd": cwd, "mcpServers": servers}
	if resume != "" {
		switch {
		case initialization.Agent.Session.Resume != nil:
			method = "session/resume"
		case initialization.Agent.Load:
			method = "session/load"
		default:
			return harnessError("agy", KindSessionNotFound, "Antigravity does not support restoring ACP sessions", nil)
		}
		params["sessionId"] = resume
	}
	var state acpModelState
	err = a.call(ctx, method, params, &state, nil)
	var rpcErr *acpRPCError
	if method == "session/resume" && initialization.Agent.Load && errors.As(err, &rpcErr) && rpcErr.code == -32603 {
		method = "session/load"
		state = acpModelState{}
		err = a.call(ctx, method, params, &state, nil)
	}
	if resume != "" && errors.As(err, &rpcErr) && rpcErr.code == -32002 {
		return harnessError("agy", KindSessionNotFound, err.Error(), err)
	}
	if err != nil {
		return err
	}
	a.id = state.SessionID
	if resume != "" && a.id == "" {
		a.id = resume
	}
	if resume != "" && a.id != resume {
		return harnessError("agy", KindSessionNotFound, "Antigravity returned a different session ID", nil)
	}
	if a.id == "" {
		return harnessError("agy", KindProtocol, "Antigravity returned an unexpected session ID", nil)
	}
	if err := a.setMode(ctx, state); err != nil {
		return err
	}
	config, current, ids := state.modelOptions()
	a.models = ids
	a.model.Store(current)
	if model == "" || model == current {
		return nil
	}
	if len(ids) > 0 && !slices.Contains(ids, model) {
		return fmt.Errorf("Antigravity model %q is unavailable", model)
	}
	method = "session/set_model"
	params = map[string]any{"sessionId": a.id, "modelId": model}
	if config != "" {
		method = "session/set_config_option"
		params = map[string]any{"sessionId": a.id, "configId": config, "value": model}
	}
	a.model.Store("")
	state = acpModelState{}
	if err := a.call(ctx, method, params, &state, nil); err != nil {
		return err
	}
	_, observed, _ := state.modelOptions()
	if observed != "" {
		a.model.Store(observed)
	}
	if a.Model() != "" && a.Model() != model {
		return fmt.Errorf("Antigravity selected %q for requested model %q", a.Model(), model)
	}
	return nil
}

func (a *Agy) setMode(ctx context.Context, state acpModelState) error {
	id := map[Mode]string{ModeAsk: "default", ModeAuto: "auto"}[a.options.Mode]
	if id == "" {
		return nil
	}
	var offered []string
	for _, mode := range state.Modes.Available {
		offered = append(offered, mode.ID)
	}
	if !slices.Contains(offered, id) {
		return a.options.Mode.rejected("agy", "Antigravity", "available: "+strings.Join(offered, ", "))
	}
	if err := a.call(ctx, "session/set_mode", map[string]string{"sessionId": a.id, "modeId": id}, nil, nil); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return harnessError("agy", KindModeRejected, fmt.Sprintf("Antigravity did not apply the %s mode: %s", a.options.Mode, err), err)
	}
	return nil
}

func (a *Agy) ID() string { return a.id }

func (a *Agy) Model() string { return a.model.Load().(string) }

func (a *Agy) Turn(ctx context.Context, input string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	wait, done := grace(ctx)
	defer done()
	stop := context.AfterFunc(ctx, func() {
		_ = a.send(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]string{"sessionId": a.id}})
	})
	defer stop()
	var answer strings.Builder
	var result struct {
		StopReason string `json:"stopReason"`
	}
	err := a.call(wait, "session/prompt", map[string]any{
		"sessionId": a.id, "prompt": []map[string]string{{"type": "text", "text": input}},
	}, &result, &answer)
	if wait.Err() != nil {
		a.Close()
	}
	if ctx.Err() != nil {
		return a.redact(answer.String()), ctx.Err()
	}
	if err != nil {
		return a.redact(answer.String()), err
	}
	if result.StopReason != "end_turn" {
		return a.redact(answer.String()), harnessError("agy", KindProtocol, "Antigravity session/prompt: turn ended with "+result.StopReason, nil)
	}
	return a.redact(answer.String()), nil
}

func (a *Agy) call(ctx context.Context, method string, params, result any, answer *strings.Builder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.nextID++
	if err := a.send(map[string]any{"jsonrpc": "2.0", "id": a.nextID, "method": method, "params": params}); err != nil {
		return err
	}
	id := strconv.Itoa(a.nextID)
	for {
		frame, err := a.receive(ctx)
		if err != nil {
			return fmt.Errorf("Antigravity %s: %w", method, err)
		}
		switch {
		case frame.Method != "" && len(frame.ID) != 0:
			if err := a.answerRequest(frame); err != nil {
				return err
			}
		case frame.Method == "session/update":
			if err := a.update(frame.Params, answer); err != nil {
				return err
			}
		case frame.Method == "" && string(frame.ID) == id:
			if frame.Error != nil {
				detail := a.redact(frame.Error.Message)
				normalized := strings.ToLower(detail)
				rpcErr := &acpRPCError{code: frame.Error.Code, message: fmt.Sprintf("Antigravity %s (%d): %s", method, frame.Error.Code, detail)}
				kind := KindProtocol
				switch {
				case frame.Error.Code == 429 || strings.Contains(normalized, "quota") ||
					strings.Contains(normalized, "resource_exhausted") || strings.Contains(normalized, "rate limit"):
					kind = KindQuota
				case frame.Error.Code == -32000:
					kind = KindAuth
				}
				return harnessError("agy", kind, rpcErr.message, rpcErr)
			}
			if result == nil {
				return nil
			}
			return json.Unmarshal(frame.Result, result)
		}
	}
}

func (a *Agy) update(data json.RawMessage, answer *strings.Builder) error {
	var event struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			acpModelState
			Kind    string          `json:"sessionUpdate"`
			Content json.RawMessage `json:"content"`
			CallID  string          `json:"toolCallId"`
			Title   string          `json:"title"`
			Status  string          `json:"status"`
		} `json:"update"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return fmt.Errorf("decode Antigravity session update: %w", err)
	}
	if a.id == "" || event.SessionID != a.id {
		return nil
	}
	switch event.Update.Kind {
	case "tool_call":
		a.progress.start(event.Update.CallID, event.Update.Title)
	case "tool_call_update":
		if event.Update.Status == "completed" || event.Update.Status == "failed" {
			a.progress.finish(event.Update.CallID)
		}
	case "agent_message_chunk":
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(event.Update.Content, &content); err != nil {
			return fmt.Errorf("decode Antigravity message: %w", err)
		}
		if answer != nil && content.Type == "text" {
			answer.WriteString(content.Text)
		}
	case "config_option_update":
		_, current, _ := event.Update.modelOptions()
		if current != "" {
			a.model.Store(current)
		}
	}
	return nil
}

func (a *Agy) answerRequest(frame acpFrame) error {
	reply := map[string]any{"jsonrpc": "2.0", "id": frame.ID}
	if frame.Method != "session/request_permission" {
		reply["error"] = map[string]any{"code": -32601, "message": "Unsupported Antigravity client method"}
		return a.send(reply)
	}
	var request struct {
		SessionID string          `json:"sessionId"`
		ToolCall  json.RawMessage `json:"toolCall"`
		Options   []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(frame.Params, &request); err != nil {
		return fmt.Errorf("decode Antigravity permission request: %w", err)
	}
	kinds := map[string]string{}
	for _, option := range request.Options {
		if kinds[option.Kind] == "" {
			kinds[option.Kind] = option.ID
		}
	}
	allow, reject := cmp.Or(kinds["allow_once"], kinds["allow_always"]), cmp.Or(kinds["reject_once"], kinds["reject_always"])
	permission := agyRequest(request.ToolCall)
	if kinds["allow_once"] == "" {
		permission.Detail += "\nApproving allows it permanently (allow_always)"
		permission.Grant, permission.Paths = "", nil
	}
	selected := reject
	if request.SessionID == a.id && allow != "" &&
		(a.options.Mode == ModeYolo && kinds["allow_once"] != "" || a.options.approve(permission)) {
		selected = allow
	}
	outcome := map[string]string{"outcome": "cancelled"}
	if selected != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": selected}
	}
	reply["result"] = map[string]any{"outcome": outcome}
	return a.send(reply)
}

func agyRequest(data json.RawMessage) Permission {
	var call struct {
		Kind      string                     `json:"kind"`
		Name      string                     `json:"name"`
		Title     string                     `json:"title"`
		Input     map[string]json.RawMessage `json:"rawInput"`
		Locations []struct {
			Path string `json:"path"`
		} `json:"locations"`
	}
	_ = json.Unmarshal(data, &call)
	text := func(name string) (value string) {
		_ = json.Unmarshal(call.Input[name], &value)
		return value
	}
	switch call.Kind {
	case "execute":
		command := text("CommandLine")
		if !allowedCommandFields(call.Input, "CommandLine", "Cwd", "NotificationTimeoutSeconds", "WaitMsBeforeAsync", "toolAction", "toolSummary") {
			command = ""
		}
		if command != "" {
			return commandPermission(command, "Antigravity", text("Cwd"))
		}
	case "edit":
		var paths []string
		for _, location := range call.Locations {
			paths = append(paths, agyPath(location.Path))
		}
		if path := agyPath(text("Path")); path != "" && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
		if len(paths) != 0 && !slices.Contains(paths, "") {
			return editPermission(paths)
		}
	}
	return toolPermission(cmp.Or(call.Name, call.Title, "without a name"), data)
}

func agyPath(path string) string {
	if len(path) > 2 && path[0] == '/' && path[2] == ':' {
		return path[1:]
	}
	return path
}

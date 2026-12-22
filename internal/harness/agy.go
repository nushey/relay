package harness

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Agy struct {
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	close   sync.Once
	input   *json.Encoder
	output  *json.Decoder
	approve func(string) bool
	secret  string
	id      string
	model   atomic.Value
	nextID  int
	models  []string
}

type AgyError struct {
	Method string
	Code   int
	Detail string
	Quota  bool
}

func (e *AgyError) Error() string {
	return fmt.Sprintf("Antigravity %s (%d): %s", e.Method, e.Code, e.Detail)
}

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
	processCtx, cancel := context.WithCancel(ctx)
	cmd := command(processCtx, "agy", "acp")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start Antigravity: %w", err)
	}
	context.AfterFunc(processCtx, func() {
		_ = stdin.Close()
		_ = stdout.Close()
	})

	a := &Agy{cmd: cmd, cancel: cancel, input: json.NewEncoder(stdin), output: json.NewDecoder(stdout), approve: options.Approve, secret: options.Secret}
	a.model.Store("")
	setupCtx, done := context.WithTimeout(ctx, time.Minute)
	defer done()
	stop := context.AfterFunc(setupCtx, cancel)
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
			"name": "relay_" + strings.ToLower(rand.Text()), "command": executable, "args": []string{"mcp"},
			"env": []map[string]string{{"name": "RELAY_ENDPOINT", "value": endpoint}, {"name": "RELAY_SECRET", "value": a.secret}},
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
			return fmt.Errorf("%w: Antigravity does not support restoring ACP sessions", ErrSessionNotFound)
		}
		params["sessionId"] = resume
	}
	var state acpModelState
	err = a.call(ctx, method, params, &state, nil)
	var rpcErr *AgyError
	if method == "session/resume" && initialization.Agent.Load && errors.As(err, &rpcErr) && rpcErr.Code == -32603 {
		method = "session/load"
		state = acpModelState{}
		err = a.call(ctx, method, params, &state, nil)
	}
	if resume != "" && errors.As(err, &rpcErr) && rpcErr.Code == -32002 {
		return fmt.Errorf("%w: %w", ErrSessionNotFound, err)
	}
	if err != nil {
		return err
	}
	a.id = state.SessionID
	if resume != "" && a.id == "" {
		a.id = resume
	}
	if resume != "" && a.id != resume {
		return fmt.Errorf("%w: Antigravity returned a different session ID", ErrSessionNotFound)
	}
	if a.id == "" {
		return errors.New("Antigravity returned an unexpected session ID")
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

func (a *Agy) ID() string { return a.id }

func (a *Agy) Model() string { return a.model.Load().(string) }

func (a *Agy) Close() {
	a.close.Do(func() {
		a.cancel()
		_ = a.cmd.Wait()
	})
}

func (a *Agy) Turn(ctx context.Context, input string) (string, error) {
	stop := context.AfterFunc(ctx, a.cancel)
	defer stop()
	var answer strings.Builder
	var result struct {
		StopReason string `json:"stopReason"`
	}
	err := a.call(ctx, "session/prompt", map[string]any{
		"sessionId": a.id, "prompt": []map[string]string{{"type": "text", "text": input}},
	}, &result, &answer)
	if err != nil {
		return a.redact(answer.String()), err
	}
	if result.StopReason != "end_turn" {
		return a.redact(answer.String()), &AgyError{Method: "session/prompt", Detail: "turn ended with " + result.StopReason}
	}
	return a.redact(answer.String()), nil
}

func (a *Agy) call(ctx context.Context, method string, params, result any, answer *strings.Builder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.nextID++
	if err := a.input.Encode(map[string]any{"jsonrpc": "2.0", "id": a.nextID, "method": method, "params": params}); err != nil {
		return fmt.Errorf("write Antigravity %s: %w", method, err)
	}
	id := strconv.Itoa(a.nextID)
	for {
		var frame acpFrame
		if err := a.output.Decode(&frame); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("read Antigravity %s response: %w", method, err)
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
				quota := frame.Error.Code == 429 || strings.Contains(normalized, "quota") ||
					strings.Contains(normalized, "resource_exhausted") || strings.Contains(normalized, "rate limit")
				return &AgyError{Method: method, Code: frame.Error.Code, Detail: detail, Quota: quota}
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
		} `json:"update"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return fmt.Errorf("decode Antigravity session update: %w", err)
	}
	if a.id == "" || event.SessionID != a.id {
		return nil
	}
	switch event.Update.Kind {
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
		return a.input.Encode(reply)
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
	prompt := "Antigravity requests permission for " + a.redact(string(request.ToolCall))
	if kinds["allow_once"] == "" {
		prompt += ". Approving allows it permanently (allow_always)"
	}
	selected := reject
	if request.SessionID == a.id && allow != "" && a.approve != nil && a.approve(prompt) {
		selected = allow
	}
	outcome := map[string]string{"outcome": "cancelled"}
	if selected != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": selected}
	}
	reply["result"] = map[string]any{"outcome": outcome}
	return a.input.Encode(reply)
}

func (a *Agy) redact(value string) string {
	if a.secret == "" {
		return value
	}
	return strings.ReplaceAll(value, a.secret, "[redacted]")
}

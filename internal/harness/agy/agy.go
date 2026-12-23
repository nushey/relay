package agy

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
	"sync"
	"sync/atomic"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/process"
)

type Provider struct{}

func (Provider) Name() string { return "agy" }

func (Provider) Open(ctx context.Context, options harness.Options, model, resume string) (harness.Agent, error) {
	return open(ctx, exec.CommandContext, options, model, resume)
}

func (Provider) Discover(ctx context.Context) (harness.Models, error) {
	return discover(ctx, exec.CommandContext, commandsTimeout)
}

func (Provider) Usage(ctx context.Context) harness.ProviderUsage {
	return usage(ctx, exec.CommandContext)
}

type acpPending struct {
	method string
	ch     chan acpFrame
}

type agent struct {
	*process.Process[acpFrame]
	options      harness.Options
	launchedYolo bool
	grace        time.Duration

	stateMu        sync.RWMutex
	id             string
	availableModes []string
	skills         []harness.Skill

	commandsReady chan struct{}
	commandsOnce  sync.Once

	model    atomic.Value
	nextID   atomic.Int64
	models   []string
	progress harness.Tracker

	pendingMu sync.Mutex
	pending   map[string]acpPending

	answerMu sync.Mutex
	answer   *strings.Builder

	handlers  sync.WaitGroup
	done      chan struct{}
	readerErr error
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

const readOnlyGuard = "This task is strictly read-only. Do not create, edit, move, or delete files, and do not run commands that modify the workspace.\n\n"

var commandsTimeout = 1500 * time.Millisecond

func discover(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, wait time.Duration) (harness.Models, error) {
	agy, err := open(ctx, command, harness.Options{}, "", "")
	if err != nil {
		return harness.Models{}, err
	}
	defer agy.Close()
	if len(agy.models) == 0 {
		return harness.Models{}, errors.New("Antigravity did not report available models")
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-agy.commandsReady:
		case <-agy.done:
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	return harness.Models{IDs: agy.models, Skills: agy.Skills()}, nil
}

func usage(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd) harness.ProviderUsage {
	u := harness.ProviderUsage{Provider: "agy"}
	cmd := command(ctx, "agy", "usage", "--json")
	var stderr process.StderrTail
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	data, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			u.Err = ctx.Err().Error()
			return u
		}
		u.Err = stderr.Explain(fmt.Errorf("Antigravity usage failed: %w", err)).Error()
		return u
	}
	var payload struct {
		Status  string `json:"status"`
		Error   string `json:"error"`
		Message string `json:"message"`
		Command struct {
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						Window            string   `json:"window"`
						Name              string   `json:"name"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		u.Err = stderr.Explain(fmt.Errorf("decode Antigravity usage: %w", err)).Error()
		return u
	}
	if payload.Status != "SUCCESS" {
		u.Err = cmp.Or(payload.Error, payload.Message, fmt.Sprintf("Antigravity usage returned status %q", payload.Status))
		return u
	}
	for _, g := range payload.Command.Data.Groups {
		var windows []harness.UsageWindow
		for _, b := range g.Buckets {
			if b.RemainingFraction == nil {
				continue
			}
			windows = append(windows, harness.UsageWindow{
				Label:       cmp.Or(strings.TrimSpace(b.Window), strings.TrimSpace(b.Name)),
				UsedPercent: harness.ClampPercent((1 - *b.RemainingFraction) * 100),
				ResetsAt:    harness.ParseResetTime(b.ResetTime),
			})
		}
		if len(windows) > 0 {
			u.Groups = append(u.Groups, harness.UsageGroup{
				Name:    strings.TrimSpace(g.Name),
				Windows: windows,
			})
		}
	}
	if len(u.Groups) == 0 {
		u.Note = "no usage limits reported"
	}
	return u
}

func open(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, options harness.Options, model, resume string) (*agent, error) {
	args := []string{"acp"}
	launchedYolo := options.Mode == harness.ModeYolo && !options.ReadOnly
	if launchedYolo {
		args = append(args, "--dangerously-skip-permissions")
	}
	if options.ReadOnly {
		args = append(args, "--sandbox")
	}
	p, err := process.Start[acpFrame](ctx, process.Spec{
		Command: command, Name: "Antigravity", Executable: "agy", Args: args, WorkDir: options.WorkDir, Redact: options.Redact,
	})
	if err != nil {
		return nil, err
	}
	a := &agent{
		Process:       p,
		options:       options,
		launchedYolo:  launchedYolo,
		grace:         process.DefaultGrace,
		commandsReady: make(chan struct{}),
		pending:       make(map[string]acpPending),
		done:          make(chan struct{}),
		progress:      harness.NewTracker(options),
	}
	a.model.Store("")
	go a.dispatch()
	setupCtx, done := context.WithTimeout(ctx, time.Minute)
	defer done()
	stop := context.AfterFunc(setupCtx, a.Cancel)
	defer stop()
	if err := a.setup(setupCtx, options.Executable, options.Endpoint, model, resume); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (a *agent) dispatch() {
	defer close(a.done)
	defer func() {
		a.pendingMu.Lock()
		for id, waiter := range a.pending {
			close(waiter.ch)
			delete(a.pending, id)
		}
		a.pendingMu.Unlock()
	}()
	for {
		frame, err := a.Receive(context.Background())
		if err != nil {
			a.readerErr = err
			return
		}
		switch {
		case frame.Method != "" && len(frame.ID) != 0:
			a.handlers.Go(func() {
				if err := a.Send(a.reply(frame)); err != nil {
					a.Cancel()
				}
			})
		case frame.Method == "session/update":
			if err := a.update(frame.Params); err != nil {
				a.readerErr = err
				a.Cancel()
				return
			}
		case frame.Method == "" && len(frame.ID) != 0:
			key := string(frame.ID)
			a.pendingMu.Lock()
			waiter, ok := a.pending[key]
			if ok {
				delete(a.pending, key)
			}
			a.pendingMu.Unlock()
			if !ok {
				continue
			}
			if frame.Error == nil && (waiter.method == "session/new" || waiter.method == "session/resume" || waiter.method == "session/load") {
				var state struct {
					SessionID string `json:"sessionId"`
				}
				if json.Unmarshal(frame.Result, &state) == nil && state.SessionID != "" {
					a.stateMu.Lock()
					if a.id == "" {
						a.id = state.SessionID
					}
					a.stateMu.Unlock()
				}
			}
			waiter.ch <- frame
			close(waiter.ch)
		}
	}
}

func (a *agent) Close() {
	a.Process.Close()
	if a.done != nil {
		<-a.done
	}
	a.handlers.Wait()
}

func (a *agent) setup(ctx context.Context, executable, endpoint, model, resume string) error {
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
	}, &initialization); err != nil {
		return err
	}
	if initialization.Protocol != 1 {
		return fmt.Errorf("unsupported Antigravity ACP protocol version %d", initialization.Protocol)
	}
	cwd := a.options.WorkDir
	if cwd == "" {
		var err error
		if cwd, err = os.Getwd(); err != nil {
			return err
		}
	}
	servers := []map[string]any{}
	if executable != "" {
		servers = append(servers, map[string]any{
			"name": harness.MCPServerName(), "command": executable, "args": []string{"mcp"},
			"env": mcpEnvList(harness.Options{Endpoint: endpoint, Secret: a.options.Secret}),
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
			return harness.NewError("agy", harness.KindSessionNotFound, "Antigravity does not support restoring ACP sessions", nil)
		}
		params["sessionId"] = resume
	}
	var state acpModelState
	err := a.call(ctx, method, params, &state)
	var rpcErr *acpRPCError
	if method == "session/resume" && initialization.Agent.Load && errors.As(err, &rpcErr) && rpcErr.code == -32603 {
		method = "session/load"
		state = acpModelState{}
		err = a.call(ctx, method, params, &state)
	}
	if resume != "" && errors.As(err, &rpcErr) && rpcErr.code == -32002 {
		return harness.NewError("agy", harness.KindSessionNotFound, err.Error(), err)
	}
	if err != nil {
		return err
	}
	id := state.SessionID
	if resume != "" && id == "" {
		id = resume
	}
	if resume != "" && id != resume {
		return harness.NewError("agy", harness.KindSessionNotFound, "Antigravity returned a different session ID", nil)
	}
	if id == "" {
		return harness.NewError("agy", harness.KindProtocol, "Antigravity returned an unexpected session ID", nil)
	}
	var offered []string
	for _, m := range state.Modes.Available {
		if m.ID != "" {
			offered = append(offered, m.ID)
		}
	}
	a.stateMu.Lock()
	a.id = id
	a.availableModes = offered
	a.stateMu.Unlock()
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
	params = map[string]any{"sessionId": a.ID(), "modelId": model}
	if config != "" {
		method = "session/set_config_option"
		params = map[string]any{"sessionId": a.ID(), "configId": config, "value": model}
	}
	a.model.Store("")
	state = acpModelState{}
	if err := a.call(ctx, method, params, &state); err != nil {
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

func (a *agent) setMode(ctx context.Context, state acpModelState) error {
	id := map[harness.Mode]string{harness.ModeAsk: "default", harness.ModeAuto: "auto"}[a.options.Mode]
	if a.options.ReadOnly && id == "" {
		id = "default"
	}
	if id == "" {
		return nil
	}
	var offered []string
	for _, mode := range state.Modes.Available {
		offered = append(offered, mode.ID)
	}
	if !slices.Contains(offered, id) {
		return a.options.Mode.Rejected("agy", "Antigravity", "available: "+strings.Join(offered, ", "))
	}
	if err := a.call(ctx, "session/set_mode", map[string]string{"sessionId": a.ID(), "modeId": id}, nil); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return harness.NewError("agy", harness.KindModeRejected, fmt.Sprintf("Antigravity did not apply the %s mode: %s", a.options.Mode, err), err)
	}
	return nil
}

func (a *agent) SetMode(ctx context.Context, mode harness.Mode) error {
	if !mode.Valid() {
		return mode.Rejected("agy", "Antigravity", "invalid mode")
	}
	if a.launchedYolo || a.options.Mode == harness.ModeYolo || mode == harness.ModeYolo {
		return harness.ErrLiveModeUnsupported
	}
	target := map[harness.Mode]string{harness.ModeAsk: "default", harness.ModeAuto: "auto"}[mode]
	a.stateMu.RLock()
	offered := slices.Clone(a.availableModes)
	sessionID := a.id
	a.stateMu.RUnlock()
	if sessionID == "" {
		return harness.ErrLiveModeUnsupported
	}
	if !slices.Contains(offered, target) {
		return mode.Rejected("agy", "Antigravity", "available: "+strings.Join(offered, ", "))
	}
	if err := a.call(ctx, "session/set_mode", map[string]string{"sessionId": sessionID, "modeId": target}, nil); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return harness.NewError("agy", harness.KindModeRejected, fmt.Sprintf("Antigravity did not apply the %s mode: %s", mode, err), err)
	}
	return nil
}

func (a *agent) ID() string {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.id
}

func (a *agent) Skills() []harness.Skill {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return slices.Clone(a.skills)
}

func (a *agent) Model() string { return a.model.Load().(string) }

func (a *agent) Turn(ctx context.Context, input string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	wait, done := process.Grace(ctx, a.grace)
	defer done()
	sessionID := a.ID()
	if a.options.ReadOnly {
		input = readOnlyGuard + input
	}
	stop := context.AfterFunc(ctx, func() {
		_ = a.Send(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]string{"sessionId": sessionID}})
	})
	defer stop()
	answer := &strings.Builder{}
	a.answerMu.Lock()
	a.answer = answer
	a.answerMu.Unlock()
	var result struct {
		StopReason string `json:"stopReason"`
	}
	err := a.call(wait, "session/prompt", map[string]any{
		"sessionId": sessionID, "prompt": []map[string]string{{"type": "text", "text": input}},
	}, &result)
	a.answerMu.Lock()
	a.answer = nil
	text := answer.String()
	a.answerMu.Unlock()
	if wait.Err() != nil {
		a.Close()
	}
	if ctx.Err() != nil {
		return a.options.Redact(text), ctx.Err()
	}
	if err != nil {
		return a.options.Redact(text), err
	}
	if result.StopReason != "end_turn" {
		return a.options.Redact(text), harness.NewError("agy", harness.KindProtocol, "Antigravity session/prompt: turn ended with "+result.StopReason, nil)
	}
	return a.options.Redact(text), nil
}

func (a *agent) call(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	reqID := a.nextID.Add(1)
	id := strconv.FormatInt(reqID, 10)
	ch := make(chan acpFrame, 1)
	a.pendingMu.Lock()
	select {
	case <-a.done:
		a.pendingMu.Unlock()
		return fmt.Errorf("Antigravity %s: %w", method, a.readerErr)
	default:
		a.pending[id] = acpPending{method: method, ch: ch}
	}
	a.pendingMu.Unlock()
	defer func() {
		a.pendingMu.Lock()
		delete(a.pending, id)
		a.pendingMu.Unlock()
	}()
	if err := a.Send(map[string]any{"jsonrpc": "2.0", "id": reqID, "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case frame, ok := <-ch:
		if !ok {
			if ctx.Err() != nil {
				return fmt.Errorf("Antigravity %s: %w", method, ctx.Err())
			}
			return fmt.Errorf("Antigravity %s: %w", method, a.readerErr)
		}
		if frame.Error != nil {
			detail := a.options.Redact(frame.Error.Message)
			normalized := strings.ToLower(detail)
			rpcErr := &acpRPCError{code: frame.Error.Code, message: fmt.Sprintf("Antigravity %s (%d): %s", method, frame.Error.Code, detail)}
			kind := harness.KindProtocol
			switch {
			case frame.Error.Code == 429 || strings.Contains(normalized, "quota") ||
				strings.Contains(normalized, "resource_exhausted") || strings.Contains(normalized, "rate limit"):
				kind = harness.KindQuota
			case frame.Error.Code == -32000:
				kind = harness.KindAuth
			}
			return harness.NewError("agy", kind, rpcErr.message, rpcErr)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(frame.Result, result)
	case <-a.done:
		if ctx.Err() != nil {
			return fmt.Errorf("Antigravity %s: %w", method, ctx.Err())
		}
		return fmt.Errorf("Antigravity %s: %w", method, a.readerErr)
	case <-ctx.Done():
		return fmt.Errorf("Antigravity %s: %w", method, ctx.Err())
	}
}

func (a *agent) update(data json.RawMessage) error {
	var event struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			acpModelState
			Kind     string          `json:"sessionUpdate"`
			Content  json.RawMessage `json:"content"`
			CallID   string          `json:"toolCallId"`
			Title    string          `json:"title"`
			Status   string          `json:"status"`
			Commands []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"availableCommands"`
		} `json:"update"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return fmt.Errorf("decode Antigravity session update: %w", err)
	}
	id := a.ID()
	if id == "" || event.SessionID != id {
		return nil
	}
	switch event.Update.Kind {
	case "available_commands_update":
		seen := make(map[string]bool)
		var skills []harness.Skill
		for _, cmd := range event.Update.Commands {
			name := harness.CleanSkillText(cmd.Name)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			skills = append(skills, harness.Skill{Name: name, Description: harness.CleanSkillText(cmd.Description)})
		}
		slices.SortFunc(skills, func(x, y harness.Skill) int { return cmp.Compare(x.Name, y.Name) })
		a.stateMu.Lock()
		a.skills = skills
		a.stateMu.Unlock()
		a.commandsOnce.Do(func() { close(a.commandsReady) })
	case "tool_call":
		a.progress.Start(event.Update.CallID, event.Update.Title)
	case "tool_call_update":
		if event.Update.Status == "completed" || event.Update.Status == "failed" {
			a.progress.Finish(event.Update.CallID)
		}
	case "agent_message_chunk":
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(event.Update.Content, &content); err != nil {
			return fmt.Errorf("decode Antigravity message: %w", err)
		}
		if content.Type == "text" {
			a.answerMu.Lock()
			if a.answer != nil {
				a.answer.WriteString(content.Text)
			}
			a.answerMu.Unlock()
		}
	case "config_option_update":
		_, current, _ := event.Update.modelOptions()
		if current != "" {
			a.model.Store(current)
		}
	}
	return nil
}

func (a *agent) reply(frame acpFrame) map[string]any {
	reply := map[string]any{"jsonrpc": "2.0", "id": frame.ID}
	if frame.Method != "session/request_permission" {
		reply["error"] = map[string]any{"code": -32601, "message": "Unsupported Antigravity client method"}
		return reply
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
		reply["error"] = map[string]any{"code": -32602, "message": "Invalid Antigravity permission request"}
		return reply
	}
	kinds := map[string]string{}
	for _, option := range request.Options {
		if kinds[option.Kind] == "" {
			kinds[option.Kind] = option.ID
		}
	}
	allow, reject := cmp.Or(kinds["allow_once"], kinds["allow_always"]), cmp.Or(kinds["reject_once"], kinds["reject_always"])
	var tool struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(request.ToolCall, &tool)
	writes := a.options.ReadOnly && slices.Contains([]string{"edit", "delete", "move"}, tool.Kind)
	permission := toolRequest(request.ToolCall, a.options.GrantRoot)
	if kinds["allow_once"] == "" {
		permission.Detail += "\nApproving allows it permanently (allow_always)"
		permission.Grant, permission.Paths = "", nil
	}
	selected := reject
	if !writes && request.SessionID == a.ID() && allow != "" &&
		(a.launchedYolo && kinds["allow_once"] != "" || a.options.Approve(permission)) {
		selected = allow
	}
	outcome := map[string]string{"outcome": "cancelled"}
	if selected != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": selected}
	}
	reply["result"] = map[string]any{"outcome": outcome}
	return reply
}

func toolRequest(data json.RawMessage, grantRoot string) harness.Permission {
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
		if !harness.AllowedCommandFields(call.Input, "CommandLine", "Cwd", "NotificationTimeoutSeconds", "WaitMsBeforeAsync", "toolAction", "toolSummary") {
			command = ""
		}
		if command != "" {
			return harness.CommandPermission(command, "Antigravity", harness.GrantDir(grantRoot, localPath(text("Cwd"))))
		}
	case "edit":
		var paths []string
		for _, location := range call.Locations {
			paths = append(paths, localPath(location.Path))
		}
		if path := localPath(text("Path")); path != "" && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
		if len(paths) != 0 && !slices.Contains(paths, "") {
			return harness.EditPermission(paths)
		}
	}
	return harness.ToolPermission(cmp.Or(call.Name, call.Title, "without a name"), data)
}

func localPath(path string) string {
	if len(path) > 2 && path[0] == '/' && path[2] == ':' {
		return path[1:]
	}
	return path
}

func mcpEnvList(o harness.Options) []map[string]string {
	return []map[string]string{
		{"name": "RELAY_ENDPOINT", "value": o.Endpoint},
		{"name": "RELAY_SECRET", "value": o.Secret},
	}
}

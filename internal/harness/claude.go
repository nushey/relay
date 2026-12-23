package harness

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type claudeCommand func(context.Context, string, ...string) *exec.Cmd

type claudeModel struct {
	Value    string `json:"value"`
	Resolved string `json:"resolvedModel"`
}

type claudeFrame struct {
	Type            string                     `json:"type"`
	Subtype         string                     `json:"subtype"`
	PermissionMode  string                     `json:"permissionMode"`
	SessionID       string                     `json:"session_id"`
	RequestID       string                     `json:"request_id"`
	Request         json.RawMessage            `json:"request"`
	Response        json.RawMessage            `json:"response"`
	ParentToolUseID string                     `json:"parent_tool_use_id"`
	Error           string                     `json:"error"`
	IsError         bool                       `json:"is_error"`
	Result          string                     `json:"result"`
	Errors          []string                   `json:"errors"`
	StartupFailure  string                     `json:"startup_failure_reason"`
	ModelUsage      map[string]json.RawMessage `json:"modelUsage"`
	Message         struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	RateLimit struct {
		Status string `json:"status"`
	} `json:"rate_limit_info"`
}

type claudeControlResponse struct {
	RequestID string          `json:"request_id"`
	Subtype   string          `json:"subtype"`
	Error     string          `json:"error"`
	Response  json.RawMessage `json:"response"`
}

type claudeActiveTurn struct {
	writeMu     sync.Mutex
	closed      bool
	in          *json.Encoder
	launchedAsk bool
	nextReqID   atomic.Int64
	pendingMu   sync.Mutex
	pending     map[string]chan claudeControlResponse
	done        chan struct{}
}

func (a *claudeActiveTurn) write(msg any) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	if a.closed {
		return ErrLiveModeUnsupported
	}
	return a.in.Encode(msg)
}

func (a *claudeActiveTurn) close() {
	a.writeMu.Lock()
	a.closed = true
	a.writeMu.Unlock()
	a.pendingMu.Lock()
	for id, ch := range a.pending {
		close(ch)
		delete(a.pending, id)
	}
	a.pendingMu.Unlock()
	close(a.done)
}

func (a *claudeActiveTurn) deliver(resp claudeControlResponse) {
	a.pendingMu.Lock()
	ch, ok := a.pending[resp.RequestID]
	if ok {
		delete(a.pending, resp.RequestID)
	}
	a.pendingMu.Unlock()
	if ok {
		ch <- resp
		close(ch)
	}
}

type Claude struct {
	lifetime context.Context
	cancel   context.CancelFunc
	command  claudeCommand
	options  Options
	server   string
	config   []byte
	model    string
	started  bool
	unsure   bool

	turnMu   sync.Mutex
	stateMu  sync.RWMutex
	id       string
	observed string
	mode     Mode
	active   *claudeActiveTurn
}

var claudeEditTools = []string{"Edit", "MultiEdit", "Write", "NotebookEdit"}

const claudeAskRules = `{"permissions":{"ask":["Bash","PowerShell","Edit","Write","NotebookEdit"]}}`

func claudeModeArgs(mode Mode) []string {
	switch mode {
	case ModeAsk:
		return []string{"--permission-mode=manual", "--settings=" + claudeAskRules, "--allow-dangerously-skip-permissions"}
	case ModeAuto:
		return []string{"--permission-mode=auto", "--allow-dangerously-skip-permissions"}
	case ModeYolo:
		return []string{"--permission-mode=bypassPermissions", "--allow-dangerously-skip-permissions"}
	}
	return []string{"--allow-dangerously-skip-permissions"}
}

func claudeModeApplied(mode Mode, reported string) bool {
	switch mode {
	case ModeAsk:
		return reported == "default" || reported == "manual"
	case ModeAuto:
		return reported == "auto"
	case ModeYolo:
		return reported == "bypassPermissions"
	}
	return true
}

func claudeReadOnlyTools(server string) []string {
	if server == "" {
		return nil
	}
	return []string{
		"mcp__" + server + "__list_models",
		"mcp__" + server + "__agent_status",
		"mcp__" + server + "__agent_result",
	}
}

func StartClaude(ctx context.Context, options Options, model, resume string) (*Claude, error) {
	return startClaude(ctx, exec.CommandContext, options, model, resume)
}

func startClaude(ctx context.Context, command claudeCommand, options Options, model, resume string) (*Claude, error) {
	if err := claudeSubscription(ctx, command); err != nil {
		return nil, err
	}
	var server string
	var config []byte
	if options.Executable != "" {
		server = relayServerName()
		var err error
		config, err = json.Marshal(map[string]any{
			"mcpServers": map[string]any{server: map[string]any{
				"type": "stdio", "command": options.Executable, "args": []string{"mcp"},
				"env": mcpEnvMap(options),
			}},
		})
		if err != nil {
			return nil, err
		}
	}
	id := resume
	if resume == "" {
		id = claudeSessionID()
	} else if err := claudeResumable(ctx, command, resume, options.WorkDir); err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	return &Claude{lifetime: lifetime, cancel: cancel, command: command, options: options, server: server, config: config, model: model, id: id, started: resume != "", mode: options.Mode}, nil
}

func claudeSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func claudeResumable(ctx context.Context, command claudeCommand, id, workDir string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return claudeStream(ctx, command, workDir, []string{"--no-session-persistence", "--resume=" + id}, "", func(in *json.Encoder, out *json.Decoder) error {
		if err := in.Encode(map[string]any{
			"type": "control_request", "request_id": "relay-init",
			"request": map[string]string{"subtype": "initialize"},
		}); err != nil {
			return err
		}
		for {
			var event claudeFrame
			if err := out.Decode(&event); err != nil {
				return err
			}
			if event.SessionID != "" && event.SessionID != id {
				return harnessError("claude", KindSessionNotFound, "Claude Code returned a different conversation ID", nil)
			}
			switch event.Type {
			case "control_request":
				if err := claudePermission(in, event, Options{}, ""); err != nil {
					return err
				}
			case "control_response":
				return nil
			case "result":
				if event.missing() {
					return harnessError("claude", KindSessionNotFound, "native session not found: "+id, nil)
				}
				return nil
			}
		}
	})
}

func (f claudeFrame) missing() bool {
	return f.StartupFailure == "resume_target_not_found" ||
		(len(f.Errors) != 0 && strings.HasPrefix(f.Errors[0], "No conversation found with session ID"))
}

func (f claudeFrame) track(progress *tracker) {
	var blocks []struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		ToolUseID string          `json:"tool_use_id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
	}
	if json.Unmarshal(f.Message.Content, &blocks) != nil {
		return
	}
	for _, block := range blocks {
		switch block.Type {
		case "tool_use":
			progress.start(block.ID, claudeTool(block.Name, block.Input))
		case "tool_result":
			progress.finish(block.ToolUseID)
		}
	}
}

func claudeTool(name string, input json.RawMessage) string {
	var fields struct {
		Command  string `json:"command"`
		File     string `json:"file_path"`
		Notebook string `json:"notebook_path"`
		Pattern  string `json:"pattern"`
		Query    string `json:"query"`
		URL      string `json:"url"`
		Task     string `json:"description"`
	}
	_ = json.Unmarshal(input, &fields)
	if detail := cmp.Or(fields.Command, fields.File, fields.Notebook, fields.Pattern, fields.Query, fields.URL, fields.Task); detail != "" {
		return name + ": " + detail
	}
	return name
}

func (c *Claude) Close() {
	c.cancel()
	c.turnMu.Lock()
	defer c.turnMu.Unlock()
}

func (c *Claude) Alive() bool { return c.lifetime.Err() == nil }

func (c *Claude) Model() string {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.observed
}

func (c *Claude) ID() string {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.id
}

func (c *Claude) Turn(ctx context.Context, input string) (string, error) {
	c.turnMu.Lock()
	defer c.turnMu.Unlock()
	if err := c.lifetime.Err(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.lifetime, cancel)
	defer stop()

	if c.unsure {
		switch err := claudeResumable(ctx, c.command, c.ID(), c.options.WorkDir); {
		case err == nil:
			c.started = true
		case errors.Is(err, ErrSessionNotFound):
			c.stateMu.Lock()
			c.id = claudeSessionID()
			c.stateMu.Unlock()
		default:
			return "", err
		}
		c.unsure = false
	}
	first := !c.started
	opts := c.options
	c.stateMu.RLock()
	opts.Mode = c.mode
	c.stateMu.RUnlock()
	args := claudeModeArgs(opts.Mode)
	if opts.ReadOnly {
		args = append(args, "--disallowedTools="+strings.Join(claudeEditTools, ","))
	}
	if c.model != "" {
		args = append(args, "--model="+c.model)
	}
	id := c.ID()
	if c.started {
		args = append(args, "--resume="+id)
	} else {
		args = append(args, "--session-id="+id)
	}
	if len(c.config) != 0 {
		file, err := os.CreateTemp("", "relay-claude-*.json")
		if err != nil {
			return "", err
		}
		defer os.Remove(file.Name())
		_, writeErr := file.Write(c.config)
		if err := errors.Join(writeErr, file.Close()); err != nil {
			return "", err
		}
		args = append(args, "--mcp-config", file.Name())
		if allowed := claudeReadOnlyTools(c.server); len(allowed) != 0 {
			args = append(args, "--allowedTools="+strings.Join(allowed, ","))
		}
	}
	launchedAsk := opts.Mode == ModeAsk
	text, model, reportedID, err := claudeTurnWith(ctx, c.command, args, id, input, opts, c.server, launchedAsk, func(active *claudeActiveTurn) {
		c.stateMu.Lock()
		c.active = active
		c.stateMu.Unlock()
	})
	if reportedID != "" {
		c.started = true
	}
	if first && ctx.Err() != nil {
		c.started, c.unsure = false, true
	}
	c.stateMu.Lock()
	c.observed = model
	c.stateMu.Unlock()
	return text, err
}

func (c *Claude) SetMode(ctx context.Context, mode Mode) error {
	if !mode.Valid() {
		return mode.rejected("claude", "Claude Code", "invalid mode")
	}
	c.stateMu.RLock()
	active := c.active
	c.stateMu.RUnlock()
	if active == nil {
		return ErrLiveModeUnsupported
	}
	if mode == ModeAsk && !active.launchedAsk {
		return ErrLiveModeUnsupported
	}
	target := map[Mode]string{
		ModeAsk:  "manual",
		ModeAuto: "auto",
		ModeYolo: "bypassPermissions",
	}[mode]
	reqID := fmt.Sprintf("relay-mode-%d", active.nextReqID.Add(1))
	ch := make(chan claudeControlResponse, 1)
	active.pendingMu.Lock()
	select {
	case <-active.done:
		active.pendingMu.Unlock()
		return ErrLiveModeUnsupported
	default:
		active.pending[reqID] = ch
	}
	active.pendingMu.Unlock()
	defer func() {
		active.pendingMu.Lock()
		delete(active.pending, reqID)
		active.pendingMu.Unlock()
	}()
	if err := active.write(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request": map[string]string{
			"subtype": "set_permission_mode",
			"mode":    target,
		},
	}); err != nil {
		if errors.Is(err, ErrLiveModeUnsupported) {
			return ErrLiveModeUnsupported
		}
		select {
		case <-active.done:
			return ErrLiveModeUnsupported
		default:
			return err
		}
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return ErrLiveModeUnsupported
		}
		if resp.Subtype != "success" {
			return harnessError("claude", KindModeRejected, fmt.Sprintf("Claude Code did not apply the %s mode: %s", mode, redact(cmp.Or(resp.Error, resp.Subtype), c.options.Secret)), nil)
		}
		c.stateMu.Lock()
		c.mode = mode
		c.stateMu.Unlock()
		return nil
	case <-active.done:
		return ErrLiveModeUnsupported
	case <-ctx.Done():
		return ctx.Err()
	}
}

func ClaudeModels(ctx context.Context) (models, aliases []string, err error) {
	models, aliases, _, err = claudeModels(ctx, exec.CommandContext)
	return models, aliases, err
}

func claudeDiscover(ctx context.Context) (models, aliases []string, skills []Skill, err error) {
	return claudeModels(ctx, exec.CommandContext)
}

func claudeModels(ctx context.Context, command claudeCommand) (models, aliases []string, skills []Skill, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := claudeSubscription(ctx, command); err != nil {
		return nil, nil, nil, err
	}
	err = claudeStream(ctx, command, "", []string{"--no-session-persistence"}, "", func(in *json.Encoder, out *json.Decoder) error {
		err := in.Encode(map[string]any{
			"type": "control_request", "request_id": "relay-init",
			"request": map[string]string{"subtype": "initialize"},
		})
		if err != nil {
			return err
		}
		for {
			var event claudeFrame
			if err := out.Decode(&event); err != nil {
				return err
			}
			if event.Type == "control_request" {
				if err := claudePermission(in, event, Options{}, ""); err != nil {
					return err
				}
			}
			if event.Type != "control_response" {
				continue
			}
			var response struct {
				RequestID string `json:"request_id"`
				Subtype   string `json:"subtype"`
				Response  struct {
					Models   []claudeModel `json:"models"`
					Commands []struct {
						Name            string `json:"name"`
						Description     string `json:"description"`
						MenuDescription string `json:"menuDescription"`
						Builtin         bool   `json:"builtin"`
					} `json:"commands"`
				} `json:"response"`
			}
			if err := json.Unmarshal(event.Response, &response); err != nil {
				return err
			}
			if response.RequestID != "relay-init" {
				continue
			}
			if response.Subtype != "success" || len(response.Response.Models) == 0 {
				return errors.New("Claude Code did not report available models")
			}
			seen := map[string]bool{}
			for _, model := range response.Response.Models {
				id := cmp.Or(model.Resolved, model.Value)
				if id != "" && !seen[id] {
					models = append(models, id)
					seen[id] = true
				}
				if model.Value != "" && model.Value != id {
					aliases = append(aliases, model.Value)
				}
			}
			if len(models) == 0 {
				return errors.New("Claude Code did not report available model identifiers")
			}
			seenSkill := map[string]bool{}
			for _, cmd := range response.Response.Commands {
				name := cleanSkillText(cmd.Name)
				if cmd.Builtin || name == "" || seenSkill[name] {
					continue
				}
				seenSkill[name] = true
				skills = append(skills, Skill{
					Name:        name,
					Description: cmp.Or(cleanSkillText(cmd.MenuDescription), cleanSkillText(cmd.Description)),
				})
			}
			slices.SortFunc(skills, func(a, b Skill) int { return cmp.Compare(a.Name, b.Name) })
			return nil
		}
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return models, aliases, skills, nil
}

func claudeUsageProbe(ctx context.Context) ProviderUsage {
	return claudeUsage(ctx, exec.CommandContext)
}

func claudeUsage(ctx context.Context, command claudeCommand) ProviderUsage {
	u := ProviderUsage{Provider: "claude"}
	if err := claudeSubscription(ctx, command); err != nil {
		u.Err = err.Error()
		return u
	}
	err := claudeStream(ctx, command, "", []string{"--no-session-persistence"}, "", func(in *json.Encoder, out *json.Decoder) error {
		if err := in.Encode(map[string]any{
			"type": "control_request", "request_id": "relay-init",
			"request": map[string]string{"subtype": "initialize"},
		}); err != nil {
			return err
		}
		for {
			var event claudeFrame
			if err := out.Decode(&event); err != nil {
				return err
			}
			if event.Type == "control_request" {
				if err := claudePermission(in, event, Options{}, ""); err != nil {
					return err
				}
				continue
			}
			if event.Type != "control_response" {
				continue
			}
			var response claudeControlResponse
			if err := json.Unmarshal(event.Response, &response); err != nil {
				return err
			}
			if response.RequestID != "relay-init" {
				continue
			}
			if response.Subtype != "success" {
				return harnessError("claude", KindProtocol, fmt.Sprintf("Claude Code initialize failed: %s", cmp.Or(response.Error, response.Subtype)), nil)
			}
			break
		}
		if err := in.Encode(map[string]any{
			"type": "control_request", "request_id": "relay-usage",
			"request": map[string]string{"subtype": "get_usage"},
		}); err != nil {
			return err
		}
		for {
			var event claudeFrame
			if err := out.Decode(&event); err != nil {
				return err
			}
			if event.Type == "control_request" {
				if err := claudePermission(in, event, Options{}, ""); err != nil {
					return err
				}
				continue
			}
			if event.Type != "control_response" {
				continue
			}
			var response claudeControlResponse
			if err := json.Unmarshal(event.Response, &response); err != nil {
				return err
			}
			if response.RequestID != "relay-usage" {
				continue
			}
			if response.Subtype != "success" {
				u.Note = cmp.Or(response.Error, "usage unavailable from Claude Code CLI")
				return nil
			}
			var payload struct {
				SubscriptionType    string                     `json:"subscription_type"`
				RateLimitsAvailable *bool                      `json:"rate_limits_available"`
				RateLimits          map[string]json.RawMessage `json:"rate_limits"`
			}
			if err := json.Unmarshal(response.Response, &payload); err != nil {
				return err
			}
			u.Plan = payload.SubscriptionType
			if payload.RateLimitsAvailable != nil && !*payload.RateLimitsAvailable {
				u.Note = "rate limits unavailable for this Claude Code account"
				return nil
			}
			u.Groups = parseClaudeRateLimits(payload.RateLimits)
			if len(u.Groups) == 0 {
				u.Note = "no usage limits reported"
			}
			return nil
		}
	})
	if err != nil {
		u.Err = err.Error()
	}
	return u
}

func parseClaudeRateLimits(raw map[string]json.RawMessage) []UsageGroup {
	type bucket struct {
		Utilization        *float64 `json:"utilization"`
		UtilizationPrecise *float64 `json:"utilization_precise"`
		ResetsAt           string   `json:"resets_at"`
	}
	parse := func(data json.RawMessage) (UsageWindow, bool) {
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" || trimmed == "null" {
			return UsageWindow{}, false
		}
		var b bucket
		if json.Unmarshal(data, &b) != nil {
			return UsageWindow{}, false
		}
		var used float64
		switch {
		case b.UtilizationPrecise != nil:
			used = *b.UtilizationPrecise
		case b.Utilization != nil:
			used = *b.Utilization
		default:
			return UsageWindow{}, false
		}
		return UsageWindow{
			UsedPercent: clampPercent(used),
			ResetsAt:    parseResetTime(b.ResetsAt),
		}, true
	}

	var mainWindows []UsageWindow
	for _, spec := range []struct {
		key, label string
	}{
		{"five_hour", "5h"},
		{"seven_day", "weekly"},
	} {
		if data, ok := raw[spec.key]; ok {
			if w, valid := parse(data); valid {
				w.Label = spec.label
				mainWindows = append(mainWindows, w)
			}
		}
	}

	var groups []UsageGroup
	if len(mainWindows) > 0 {
		groups = append(groups, UsageGroup{Windows: mainWindows})
	}

	var extraKeys []string
	for k := range raw {
		if k != "five_hour" && k != "seven_day" {
			extraKeys = append(extraKeys, k)
		}
	}
	slices.Sort(extraKeys)
	for _, k := range extraKeys {
		w, valid := parse(raw[k])
		if !valid {
			continue
		}
		groupName, label := k, "usage"
		switch {
		case strings.HasPrefix(k, "seven_day_"):
			groupName = strings.TrimPrefix(k, "seven_day_")
			label = "weekly"
		case strings.HasPrefix(k, "five_hour_"):
			groupName = strings.TrimPrefix(k, "five_hour_")
			label = "5h"
		}
		w.Label = label
		groups = append(groups, UsageGroup{Name: groupName, Windows: []UsageWindow{w}})
	}
	return groups
}

func claudeTurn(ctx context.Context, command claudeCommand, args []string, expected, task string, options Options, server string) (string, string, string, error) {
	return claudeTurnWith(ctx, command, args, expected, task, options, server, options.Mode == ModeAsk, nil)
}

func claudeTurnWith(ctx context.Context, command claudeCommand, args []string, expected, task string, options Options, server string, launchedAsk bool, setActive func(*claudeActiveTurn)) (string, string, string, error) {
	var text, observedModel, id string
	streamCtx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	err := claudeStream(streamCtx, command, options.WorkDir, args, options.Secret, func(in *json.Encoder, out *json.Decoder) error {
		var permissions sync.WaitGroup
		defer permissions.Wait()
		active := &claudeActiveTurn{
			in:          in,
			launchedAsk: launchedAsk,
			pending:     make(map[string]chan claudeControlResponse),
			done:        make(chan struct{}),
		}
		if setActive != nil {
			setActive(active)
			defer func() {
				setActive(nil)
				active.close()
			}()
		} else {
			defer active.close()
		}
		if err := active.write(map[string]any{
			"type": "user", "session_id": expected, "parent_tool_use_id": nil,
			"message": map[string]string{"role": "user", "content": task},
		}); err != nil {
			return err
		}
		var turnError string
		rateLimited := false
		initialized := false
		progress := tracker{report: options.Progress, activity: options.Activity, secret: options.Secret}
		for {
			var event claudeFrame
			if err := out.Decode(&event); err != nil {
				return err
			}
			if expected != "" && event.SessionID != "" && event.SessionID != expected {
				return harnessError("claude", KindSessionNotFound, "Claude Code returned a different conversation ID", nil)
			}
			switch event.Type {
			case "system":
				if event.Subtype == "init" && !initialized {
					initialized = true
					if !claudeModeApplied(options.Mode, event.PermissionMode) {
						return options.Mode.rejected("claude", "Claude Code", event.PermissionMode)
					}
				}
				if event.Subtype == "init" && event.SessionID != "" {
					id = event.SessionID
				}
			case "control_request":
				request := event
				permissions.Go(func() {
					if err := claudePermissionWith(active.write, request, options, server); err != nil && !errors.Is(err, ErrLiveModeUnsupported) {
						abort(err)
					}
				})
			case "control_response":
				var resp claudeControlResponse
				if json.Unmarshal(event.Response, &resp) == nil && resp.RequestID != "" {
					active.deliver(resp)
				}
			case "rate_limit_event":
				if event.RateLimit.Status == "rejected" {
					rateLimited = true
				}
			case "user":
				event.track(&progress)
			case "assistant":
				event.track(&progress)
				if event.ParentToolUseID != "" {
					continue
				}
				if event.Error != "" {
					turnError = event.Error
				} else if event.Message.Model != "" && event.Message.Model != "<synthetic>" {
					observedModel = event.Message.Model
				}
			case "result":
				if event.missing() {
					return harnessError("claude", KindSessionNotFound, "native session not found: "+redact(event.SessionID, options.Secret), nil)
				}
				if event.SessionID != "" && event.StartupFailure == "" {
					id = event.SessionID
				}
				if observedModel == "" && len(event.ModelUsage) == 1 {
					for id := range event.ModelUsage {
						observedModel = id
					}
				}
				if event.IsError || event.Subtype != "success" || rateLimited {
					if rateLimited {
						msg := "Claude Code turn failed (rate_limit)"
						if detail := redact(turnError, options.Secret); detail != "" {
							msg = fmt.Sprintf("Claude Code turn failed (rate_limit: %s)", detail)
						}
						return harnessError("claude", KindQuota, msg, nil)
					}
					if turnError != "" {
						return harnessError("claude", KindProtocol, fmt.Sprintf("Claude Code turn failed (%s)", redact(turnError, options.Secret)), nil)
					}
					if len(event.Errors) != 0 {
						return harnessError("claude", KindProtocol, fmt.Sprintf("Claude Code turn failed: %s", redact(event.Errors[0], options.Secret)), nil)
					}
					if event.Result != "" {
						return harnessError("claude", KindProtocol, fmt.Sprintf("Claude Code turn failed: %s", redact(event.Result, options.Secret)), nil)
					}
					return harnessError("claude", KindProtocol, fmt.Sprintf("Claude Code turn failed (%s)", redact(event.Subtype, options.Secret)), nil)
				}
				text = event.Result
				return nil
			}
		}
	})
	if cause := context.Cause(streamCtx); cause != nil && ctx.Err() == nil {
		err = fmt.Errorf("Claude Code stream: %w", cause)
	}
	return text, observedModel, id, err
}

func claudeSubscription(ctx context.Context, command claudeCommand) error {
	for _, name := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	} {
		if os.Getenv(name) != "" {
			return harnessError("claude", KindAuth, fmt.Sprintf("Claude Code subscription cannot be confirmed with %s set", name), nil)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := command(ctx, "claude", "auth", "status")
	var stderr stderrTail
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var status struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if decodeErr := json.Unmarshal(data, &status); decodeErr != nil {
		if err != nil {
			return stderr.explain(harnessError("claude", KindAuth, fmt.Sprintf("Claude Code authentication check failed: %s", err), err), "")
		}
		return harnessError("claude", KindAuth, "Claude Code returned an invalid authentication status", nil)
	}
	if !status.LoggedIn {
		return harnessError("claude", KindAuth, "Claude Code requires a Claude subscription login", nil)
	}
	if err != nil {
		return stderr.explain(harnessError("claude", KindAuth, fmt.Sprintf("Claude Code authentication check failed: %s", err), err), "")
	}
	if status.AuthMethod != "claude.ai" {
		return harnessError("claude", KindAuth, "Claude Code is authenticated without a Claude subscription", nil)
	}
	return nil
}

func claudePermission(in *json.Encoder, event claudeFrame, options Options, server string) error {
	return claudePermissionWith(in.Encode, event, options, server)
}

func claudePermissionWith(encode func(any) error, event claudeFrame, options Options, server string) error {
	var request struct {
		Subtype  string          `json:"subtype"`
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
		Server   string          `json:"mcp_server_name"`
		Message  string          `json:"message"`
	}
	if err := json.Unmarshal(event.Request, &request); err != nil {
		return err
	}
	if event.RequestID == "" {
		return errors.New("Claude Code sent a permission request without an identifier")
	}
	response := map[string]any{"request_id": event.RequestID, "subtype": "success"}
	switch {
	case request.Subtype == "elicitation":
		if options.Notify != nil {
			options.Notify(redact(fmt.Sprintf("Claude Code MCP server %s requested input that Relay cannot collect: %s", request.Server, request.Message), options.Secret))
		}
		response["response"] = map[string]string{"action": "cancel"}
	case request.Subtype != "can_use_tool":
		response["subtype"] = "error"
		response["error"] = "Unsupported Claude Code control request."
	case request.ToolName == "AskUserQuestion":
		response["response"] = claudeQuestions(request.Input, options.Ask, options.Secret)
	case server != "" && len(request.Input) != 0 && slices.Contains(claudeReadOnlyTools(server), request.ToolName):
		response["response"] = map[string]any{"behavior": "allow", "updatedInput": request.Input}
	case options.ReadOnly && slices.Contains(claudeEditTools, request.ToolName):
		response["response"] = map[string]any{"behavior": "deny", "message": "This task is read-only."}
	case request.ToolName != "" && len(request.Input) != 0 && options.approve(claudeRequest(request.ToolName, request.Input)):
		response["response"] = map[string]any{"behavior": "allow", "updatedInput": request.Input}
	default:
		response["response"] = map[string]any{"behavior": "deny", "message": "The user did not approve this tool use."}
	}
	return encode(map[string]any{"type": "control_response", "response": response})
}

func claudeRequest(tool string, input json.RawMessage) Permission {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(input, &fields)
	text := func(name string) (value string) {
		_ = json.Unmarshal(fields[name], &value)
		return value
	}
	switch tool {
	case "Bash", "PowerShell":
		command := text("command")
		if !allowedCommandFields(fields, "command", "description", "timeout", "run_in_background") {
			command = ""
		}
		if command != "" {
			return commandPermission(command, tool)
		}
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		if path := cmp.Or(text("file_path"), text("notebook_path")); path != "" {
			return editPermission([]string{path})
		}
	}
	return toolPermission(tool, input)
}

func claudeQuestions(input json.RawMessage, ask func([]Question) (map[string][]string, bool), secret string) map[string]any {
	cancelled := map[string]any{"behavior": "deny", "message": "The user cancelled the question."}
	var fields map[string]json.RawMessage
	var request struct {
		Questions []struct {
			Question    string   `json:"question"`
			Header      string   `json:"header"`
			Options     []Choice `json:"options"`
			MultiSelect bool     `json:"multiSelect"`
		} `json:"questions"`
	}
	if json.Unmarshal(input, &fields) != nil || json.Unmarshal(input, &request) != nil || len(request.Questions) == 0 || ask == nil {
		return cancelled
	}
	questions := make([]Question, len(request.Questions))
	for i, q := range request.Questions {
		questions[i] = Question{ID: q.Question, Header: redact(q.Header, secret), Text: redact(q.Question, secret), Choices: q.Options, Multiple: q.MultiSelect, Other: true}
	}
	answers, ok := ask(questions)
	if !ok {
		return cancelled
	}
	joined := make(map[string]string, len(questions))
	for _, q := range questions {
		if len(answers[q.ID]) != 0 {
			joined[q.ID] = strings.Join(answers[q.ID], ", ")
		}
	}
	updated, err := json.Marshal(joined)
	if err != nil {
		return cancelled
	}
	fields["answers"] = updated
	return map[string]any{"behavior": "allow", "updatedInput": fields}
}

func claudeStream(ctx context.Context, command claudeCommand, workDir string, args []string, secret string, exchange func(*json.Encoder, *json.Decoder) error) error {
	args = append([]string{"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--permission-prompt-tool=stdio"}, args...)
	proc, err := launch(ctx, command, workDir, "Claude Code", "claude", args...)
	if err != nil {
		return err
	}
	defer proc.stdin.Close()
	defer proc.stdout.Close()
	defer proc.family.release()
	stopRead := context.AfterFunc(ctx, func() { _ = proc.stdout.Close() })
	defer stopRead()

	protocolErr := exchange(json.NewEncoder(proc.stdin), json.NewDecoder(proc.stdout))
	_ = proc.stdin.Close()
	timer := time.AfterFunc(5*time.Second, func() {
		_ = proc.family.kill()
		_ = proc.stdout.Close()
	})
	defer timer.Stop()
	_, _ = io.Copy(io.Discard, proc.stdout)
	exitErr := proc.cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if protocolErr != nil && !errors.Is(protocolErr, io.EOF) {
		err := fmt.Errorf("Claude Code stream: %w", protocolErr)
		if exitErr != nil {
			return proc.stderr.explain(err, secret)
		}
		return err
	}
	if exitErr != nil {
		return proc.stderr.explain(fmt.Errorf("Claude Code process: %w", exitErr), secret)
	}
	if protocolErr != nil {
		return proc.stderr.explain(errors.New("Claude Code exited before completing its response"), secret)
	}
	return nil
}

package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nushey/relay/internal/harness"
)

func (c *agent) Turn(ctx context.Context, input string) (string, error) {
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
		switch err := checkResumable(ctx, c.command, c.ID(), c.options); {
		case err == nil:
			c.started = true
		case errors.Is(err, harness.ErrSessionNotFound):
			c.stateMu.Lock()
			c.id, c.usage = newSessionID(), harness.ContextUsage{}
			c.stateMu.Unlock()
		default:
			return "", err
		}
		c.unsure = false
	}
	first := !c.started
	opts := c.options
	c.stateMu.RLock()
	opts.Mode, opts.Effort = c.mode, c.effort
	c.stateMu.RUnlock()
	args := modeArgs(opts.Mode)
	if opts.ReadOnly {
		args = append(args, "--disallowedTools="+strings.Join(editTools, ","))
	}
	if c.model != "" {
		args = append(args, "--model="+c.model)
	}
	if opts.Effort != "" {
		args = append(args, "--effort="+opts.Effort)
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
		if allowed := readOnlyTools(c.server); len(allowed) != 0 {
			args = append(args, "--allowedTools="+strings.Join(allowed, ","))
		}
	}
	var usage harness.ContextUsage
	text, model, reportedID, err := runTurn(ctx, c.command, args, id, input, opts, c.server, func(active *activeTurn) {
		c.stateMu.Lock()
		if active == nil && c.active != nil {
			usage = c.active.usage
		}
		c.active = active
		c.stateMu.Unlock()
	})
	if reportedID != "" {
		c.started = true
	}
	if first && (ctx.Err() != nil || errors.Is(err, harness.ErrEffortRejected)) {
		c.started, c.unsure = false, true
	}
	c.stateMu.Lock()
	c.observed = model
	if usage.Used > 0 {
		c.usage = usage
	}
	switch {
	case err == nil:
		c.previous = opts.Effort
	case errors.Is(err, harness.ErrEffortRejected):
		if c.effort == opts.Effort {
			c.effort = c.previous
		}
		c.previous = ""
	}
	c.stateMu.Unlock()
	return text, err
}

const contextLimit = 2 * time.Second

var errContextTimeout = errors.New("context usage request timed out")

type turnReader struct {
	options     harness.Options
	progress    harness.Tracker
	pending     []string
	messageID   string
	replied     bool
	initialized bool
	rateLimited bool
	turnError   string
	text        string
	model       string
	id          string
}

func runTurn(ctx context.Context, command launcher, args []string, expected, task string, options harness.Options, server string, setActive func(*activeTurn)) (string, string, string, error) {
	reader := turnReader{options: options}
	streamCtx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	err := stream(streamCtx, command, options.WorkDir, args, options.Redact, func(in *json.Encoder, out *json.Decoder) error {
		active := &activeTurn{
			in:          in,
			launchedAsk: options.Mode == harness.ModeAsk,
			pending:     make(map[string]chan controlResponse),
			done:        make(chan struct{}),
		}
		setActive(active)
		defer func() {
			setActive(nil)
			active.close()
		}()
		if err := active.write(map[string]any{
			"type": "user", "session_id": expected, "parent_tool_use_id": nil,
			"message": map[string]string{"role": "user", "content": task},
		}); err != nil {
			return err
		}
		reader.progress = harness.NewTracker(options)
		answer := func(event frame, required bool) error {
			request, err := decodeRequest(event)
			if err != nil {
				return err
			}
			go func() {
				if err := answerDecodedRequest(active.write, event.RequestID, request, options, server); err != nil && required && !errors.Is(err, harness.ErrLiveModeUnsupported) {
					abort(err)
				}
			}()
			return nil
		}
		for {
			var event frame
			if err := out.Decode(&event); err != nil {
				return err
			}
			if expected != "" && event.SessionID != "" && event.SessionID != expected {
				return harness.NewError("claude", harness.KindSessionNotFound, "Claude Code returned a different conversation ID", nil)
			}
			switch event.Type {
			case "control_request":
				if err := answer(event, true); err != nil {
					return err
				}
			case "control_response":
				active.receive(event.Response)
			case "system":
				if err := reader.system(event); err != nil {
					return err
				}
			case "rate_limit_event":
				if event.RateLimit.Status == "rejected" {
					reader.rateLimited = true
				}
			case "user":
				reader.track(event)
			case "assistant":
				reader.assistant(event)
			case "result":
				if err := reader.result(event); err != nil {
					return err
				}
				if !options.ReportContext {
					return nil
				}
				timer := time.AfterFunc(contextLimit, func() { abort(errContextTimeout) })
				defer timer.Stop()
				active.readContext(out, func(event frame) { _ = answer(event, false) })
				return nil
			}
		}
	}, effortInspection(options.Effort))
	if !reader.replied {
		reader.release()
	}
	if cause := context.Cause(streamCtx); cause != nil && ctx.Err() == nil {
		switch {
		case !errors.Is(cause, errContextTimeout):
			err = fmt.Errorf("Claude Code stream: %w", cause)
		case !errors.Is(err, harness.ErrEffortRejected):
			err = nil
		}
	}
	return reader.text, reader.model, reader.id, err
}

var effortWarning = regexp.MustCompile(`(?i)warning: (unknown|invalid) --effort value`)

func effortInspection(effort string) func(string) error {
	if effort == "" {
		return nil
	}
	return func(stderr string) error {
		if !effortWarning.MatchString(stderr) {
			return nil
		}
		return harness.NewError("claude", harness.KindEffortRejected, fmt.Sprintf("Claude Code rejected effort %q", effort), nil)
	}
}

func (a *activeTurn) readContext(out *json.Decoder, answer func(frame)) {
	const id = "relay-context"
	if a.write(map[string]any{
		"type": "control_request", "request_id": id,
		"request": map[string]string{"subtype": "get_context_usage"},
	}) != nil {
		return
	}
	for {
		var event frame
		if out.Decode(&event) != nil {
			return
		}
		switch event.Type {
		case "control_request":
			answer(event)
		case "control_response":
			var response controlResponse
			if json.Unmarshal(event.Response, &response) != nil || response.RequestID != id {
				a.receive(event.Response)
				continue
			}
			var usage struct {
				Used   int `json:"totalTokens"`
				Window int `json:"rawMaxTokens"`
			}
			if response.Subtype == "success" && json.Unmarshal(response.Response, &usage) == nil {
				a.usage = harness.ContextUsage{Used: usage.Used, Window: usage.Window}
			}
			return
		}
	}
}

func (r *turnReader) system(event frame) error {
	if event.Subtype == "init" && !r.initialized {
		r.initialized = true
		if !modeApplied(r.options.Mode, event.PermissionMode) {
			return r.options.Mode.Rejected("claude", "Claude Code", event.PermissionMode)
		}
	}
	if event.Subtype == "init" && event.SessionID != "" {
		r.id = event.SessionID
	}
	return nil
}

func (r *turnReader) assistant(event frame) {
	r.track(event)
	if event.ParentToolUseID != "" {
		return
	}
	if event.Error != "" {
		r.turnError = event.Error
	} else if event.Message.Model != "" && event.Message.Model != "<synthetic>" {
		r.model = event.Message.Model
	}
}

func (r *turnReader) result(event frame) error {
	if event.missing() {
		return harness.NewError("claude", harness.KindSessionNotFound, "native session not found: "+r.options.Redact(event.SessionID), nil)
	}
	if event.SessionID != "" && event.StartupFailure == "" {
		r.id = event.SessionID
	}
	if r.model == "" && len(event.ModelUsage) == 1 {
		for id := range event.ModelUsage {
			r.model = id
		}
	}
	if event.IsError || event.Subtype != "success" || r.rateLimited {
		return r.failure(event)
	}
	r.text, r.replied = event.Result, true
	return nil
}

func (r *turnReader) failure(event frame) error {
	if r.rateLimited {
		msg := "Claude Code turn failed (rate_limit)"
		if detail := r.options.Redact(r.turnError); detail != "" {
			msg = fmt.Sprintf("Claude Code turn failed (rate_limit: %s)", detail)
		}
		return harness.NewError("claude", harness.KindQuota, msg, nil)
	}
	if r.turnError != "" {
		return harness.NewError("claude", harness.KindProtocol, fmt.Sprintf("Claude Code turn failed (%s)", r.options.Redact(r.turnError)), nil)
	}
	if len(event.Errors) != 0 {
		return harness.NewError("claude", harness.KindProtocol, fmt.Sprintf("Claude Code turn failed: %s", r.options.Redact(event.Errors[0])), nil)
	}
	if event.Result != "" {
		return harness.NewError("claude", harness.KindProtocol, fmt.Sprintf("Claude Code turn failed: %s", r.options.Redact(event.Result)), nil)
	}
	return harness.NewError("claude", harness.KindProtocol, fmt.Sprintf("Claude Code turn failed (%s)", r.options.Redact(event.Subtype)), nil)
}

func (r *turnReader) track(f frame) {
	var blocks []struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		ID        string          `json:"id"`
		ToolUseID string          `json:"tool_use_id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
	}
	topLevel := f.ParentToolUseID == ""
	assistant := f.Type == "assistant" && topLevel && f.Error == "" && f.Message.Model != "<synthetic>"
	if f.Type == "user" && topLevel || assistant && (f.Message.ID == "" || f.Message.ID != r.messageID) {
		r.release()
	}
	if assistant {
		r.messageID = f.Message.ID
	}
	if json.Unmarshal(f.Message.Content, &blocks) != nil {
		return
	}
	for _, block := range blocks {
		switch block.Type {
		case "text":
			if assistant {
				r.pending = append(r.pending, block.Text)
			}
		case "tool_use":
			if assistant {
				r.release()
			}
			action, paths := toolEvidence(block.Name, block.Input)
			r.progress.Start(block.ID, toolLabel(block.Name, block.Input), action, paths...)
		case "tool_result":
			r.progress.Finish(block.ToolUseID)
		}
	}
}

func (r *turnReader) release() {
	for _, text := range r.pending {
		r.options.Message(harness.LiveMessage{Text: text})
	}
	r.pending = nil
}

func toolLabel(name string, input json.RawMessage) string {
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

func toolEvidence(name string, input json.RawMessage) (harness.Action, []string) {
	var fields struct {
		File      string `json:"file_path"`
		Notebook  string `json:"notebook_path"`
		Directory string `json:"path"`
	}
	_ = json.Unmarshal(input, &fields)
	var action harness.Action
	switch {
	case slices.Contains(editTools, name):
		action = harness.ActionEdit
	case name == "Read" || name == "NotebookRead" || name == "LS":
		action = harness.ActionRead
	case name == "Grep" || name == "Glob":
		action = harness.ActionSearch
	case name == "Bash" || name == "PowerShell":
		return harness.ActionCommand, nil
	case name == "WebFetch" || name == "WebSearch":
		return harness.ActionWeb, nil
	default:
		return harness.ActionTool, nil
	}
	return action, []string{cmp.Or(fields.File, fields.Notebook, fields.Directory)}
}

package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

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
		switch err := checkResumable(ctx, c.command, c.ID(), c.options.WorkDir); {
		case err == nil:
			c.started = true
		case errors.Is(err, harness.ErrSessionNotFound):
			c.stateMu.Lock()
			c.id = newSessionID()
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
	args := modeArgs(opts.Mode)
	if opts.ReadOnly {
		args = append(args, "--disallowedTools="+strings.Join(editTools, ","))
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
		if allowed := readOnlyTools(c.server); len(allowed) != 0 {
			args = append(args, "--allowedTools="+strings.Join(allowed, ","))
		}
	}
	text, model, reportedID, err := runTurn(ctx, c.command, args, id, input, opts, c.server, func(active *activeTurn) {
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

type turnReader struct {
	expected    string
	options     harness.Options
	progress    harness.Tracker
	initialized bool
	rateLimited bool
	turnError   string
	text        string
	model       string
	id          string
}

func runTurn(ctx context.Context, command launcher, args []string, expected, task string, options harness.Options, server string, setActive func(*activeTurn)) (string, string, string, error) {
	reader := turnReader{expected: expected, options: options}
	streamCtx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	err := stream(streamCtx, command, options.WorkDir, args, options.Redact, func(in *json.Encoder, out *json.Decoder) error {
		var permissions sync.WaitGroup
		defer permissions.Wait()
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
				permissions.Go(func() {
					if err := answerRequestWith(active.write, event, options, server); err != nil && !errors.Is(err, harness.ErrLiveModeUnsupported) {
						abort(err)
					}
				})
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
				event.track(&reader.progress)
			case "assistant":
				reader.assistant(event)
			case "result":
				return reader.result(event)
			}
		}
	})
	if cause := context.Cause(streamCtx); cause != nil && ctx.Err() == nil {
		err = fmt.Errorf("Claude Code stream: %w", cause)
	}
	return reader.text, reader.model, reader.id, err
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
	event.track(&r.progress)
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
	r.text = event.Result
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

func (f frame) track(progress *harness.Tracker) {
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
			progress.Start(block.ID, toolLabel(block.Name, block.Input))
		case "tool_result":
			progress.Finish(block.ToolUseID)
		}
	}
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

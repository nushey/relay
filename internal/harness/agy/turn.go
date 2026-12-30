package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/nushey/relay/internal/harness"
)

const readOnlyGuard = "This task is strictly read-only. Do not create, edit, move, or delete files, and do not run commands that modify the workspace.\n\n"

func (a *agent) Turn(ctx context.Context, input string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	wait, done := a.Grace(ctx, a.grace)
	sessionID := a.ID()
	if a.options.ReadOnly {
		input = readOnlyGuard + input
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(cancelled)
		_ = a.Send(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]string{"sessionId": sessionID}})
	})
	answer := &strings.Builder{}
	handlers := &sync.WaitGroup{}
	a.answerMu.Lock()
	a.answer, a.shown = answer, 0
	a.prompt, a.prompted = handlers, true
	a.answerMu.Unlock()
	var result struct {
		StopReason string `json:"stopReason"`
	}
	err := a.call(wait, "session/prompt", map[string]any{
		"sessionId": sessionID, "prompt": []map[string]string{{"type": "text", "text": input}},
	}, &result)
	if !stop() {
		<-cancelled
	}
	a.answerMu.Lock()
	a.answer, a.prompt = nil, nil
	text := answer.String()
	a.answerMu.Unlock()
	answered := make(chan struct{})
	go func() {
		handlers.Wait()
		close(answered)
	}()
	select {
	case <-answered:
	case <-a.done:
	}
	done()
	if ctx.Err() != nil {
		if !a.Alive() {
			a.Process.Close()
			<-a.done
		}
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
		var skills []harness.Skill
		for _, cmd := range event.Update.Commands {
			skills = append(skills, harness.Skill{Name: cmd.Name, Description: harness.CleanSkillText(cmd.Description)})
		}
		skills = harness.NormalizeSkills(skills)
		a.stateMu.Lock()
		a.skills = skills
		a.stateMu.Unlock()
		a.commandsOnce.Do(func() { close(a.commandsReady) })
	case "tool_call":
		a.answerMu.Lock()
		var message harness.LiveMessage
		if a.answer != nil {
			message.ReplyPrefix = a.answer.String()
			message.Text = message.ReplyPrefix[a.shown:]
			a.shown = a.answer.Len()
		}
		a.answerMu.Unlock()
		if message.Text != "" {
			a.options.Message(message)
		}
		action, paths := toolEvidence(data)
		a.progress.Start(event.Update.CallID, event.Update.Title, action, paths...)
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
	case "usage_update":
		var report struct {
			Update struct {
				Used   int `json:"used"`
				Window int `json:"size"`
			} `json:"update"`
		}
		if json.Unmarshal(data, &report) == nil && report.Update.Used > 0 {
			a.usage.Store(harness.ContextUsage{Used: report.Update.Used, Window: report.Update.Window})
		}
	case "config_option_update":
		_, current, _ := event.Update.modelOptions()
		if current != "" {
			a.model.Store(current)
		}
	}
	return nil
}

func toolEvidence(data json.RawMessage) (harness.Action, []string) {
	var event struct {
		Update struct {
			Kind      string `json:"kind"`
			Locations []struct {
				Path string `json:"path"`
			} `json:"locations"`
			Input struct {
				Path string `json:"Path"`
			} `json:"rawInput"`
		} `json:"update"`
	}
	_ = json.Unmarshal(data, &event)
	call := event.Update
	var paths []string
	for _, location := range call.Locations {
		paths = append(paths, localPath(location.Path))
	}
	switch call.Kind {
	case "read":
		return harness.ActionRead, paths
	case "search":
		return harness.ActionSearch, paths
	case "edit":
		return harness.ActionEdit, append(paths, localPath(call.Input.Path))
	case "delete":
		return harness.ActionDelete, paths
	case "move":
		return harness.ActionMove, paths
	case "execute":
		return harness.ActionCommand, nil
	case "fetch":
		return harness.ActionWeb, nil
	}
	return harness.ActionTool, nil
}

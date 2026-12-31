package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/harness"
)

type turnState struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Message string          `json:"message"`
		Info    json.RawMessage `json:"codexErrorInfo"`
	} `json:"error"`
}

type spoken struct {
	turnID string
	answer []string
	shown  int
}

func (s spoken) reply() string { return strings.Join(s.answer, "\n\n") }

func (c *agent) Turn(ctx context.Context, input string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	defer c.claimStream()()
	wait, done := c.Grace(ctx, c.grace)
	defer done()
	text, err := c.turn(ctx, wait, input)
	if ctx.Err() != nil {
		c.Close()
		return text, ctx.Err()
	}
	return text, err
}

func (c *agent) turn(ctx, wait context.Context, input string) (string, error) {
	var started struct {
		Turn turnState `json:"turn"`
	}
	params := map[string]any{
		"threadId": c.threadID,
		"input":    []map[string]string{{"type": "text", "text": input}},
	}
	effort := c.requestedEffort()
	c.said = spoken{}
	if effort != "" {
		params["effort"] = effort
	}
	if err := c.call(wait, "turn/start", params, &started); err != nil {
		if effort != "" && effortRejected(err) {
			c.settleEffort(effort, false)
			return "", harness.NewError("codex", harness.KindEffortRejected, err.Error(), err)
		}
		return c.said.reply(), err
	}
	if started.Turn.ID == "" {
		return "", harness.NewError("codex", harness.KindProtocol, "Codex did not return a turn ID", nil)
	}
	if effort != "" {
		c.settleEffort(effort, true)
	}
	stop := context.AfterFunc(ctx, func() {
		c.HoldTree()
		_ = c.Send(map[string]any{"id": "relay-interrupt", "method": "turn/interrupt", "params": map[string]string{
			"threadId": c.threadID, "turnId": started.Turn.ID,
		}})
	})
	defer stop()
	c.said.turnID = started.Turn.ID
	for {
		var message rpcMessage
		var item *turnItem
		if len(c.early) != 0 {
			early := c.early[0]
			message, item, c.early = early.message, early.item, c.early[1:]
		} else {
			m, err := c.receive(wait)
			if err != nil {
				return c.said.reply(), fmt.Errorf("Codex turn ended without confirmation: %w", err)
			}
			message = m
			if message.Method == "thread/tokenUsage/updated" {
				c.trackUsage(message.Params)
			}
			item = c.trackItem(message)
		}
		c.follow(message, item, started.Turn.ID)
		if !message.turnEvent() {
			continue
		}
		var event struct {
			ThreadID string    `json:"threadId"`
			TurnID   string    `json:"turnId"`
			Turn     turnState `json:"turn"`
			ToModel  string    `json:"toModel"`
		}
		if err := json.Unmarshal(message.Params, &event); err != nil {
			return c.said.reply(), fmt.Errorf("decode Codex turn event: %w", err)
		}
		if event.ThreadID != c.threadID {
			continue
		}
		id := event.TurnID
		if message.Method == "turn/completed" {
			id = event.Turn.ID
		}
		if id != started.Turn.ID {
			continue
		}
		switch message.Method {
		case "model/rerouted":
			if event.ToModel != "" {
				c.model = event.ToModel
			}
		case "turn/completed":
			text := c.said.reply()
			if event.Turn.Status == "completed" {
				return text, nil
			}
			if event.Turn.Error != nil {
				switch string(event.Turn.Error.Info) {
				case `"usageLimitExceeded"`, `"rateLimitExceeded"`, `"sessionBudgetExceeded"`, `"apiKeySpendLimitExceeded"`,
					`"projectSpendLimitExceeded"`, `"organizationSpendLimitExceeded"`, `"gatewaySpendLimitExceeded"`:
					return text, harness.NewError("codex", harness.KindQuota, "Codex quota exhausted: "+c.options.Redact(event.Turn.Error.Message), nil)
				}
				return text, harness.NewError("codex", harness.KindProtocol, fmt.Sprintf("Codex turn %s: %s", event.Turn.Status, c.options.Redact(event.Turn.Error.Message)), nil)
			}
			return text, harness.NewError("codex", harness.KindProtocol, fmt.Sprintf("Codex turn %s", event.Turn.Status), nil)
		}
	}
}

func (c *agent) follow(message rpcMessage, item *turnItem, turnID string) {
	if item != nil && message.from(c.threadID, turnID) {
		switch {
		case message.Method == "item/started" && item.tool():
			c.release()
		case message.Method == "item/completed" && item.Type == "agentMessage" && item.Text != "":
			c.hear(item.Text, item.Phase)
		}
	}
	c.reportItem(message.Method, item)
}

func (c *agent) hear(text, phase string) {
	if phase == "commentary" {
		c.release()
		c.options.Message(harness.LiveMessage{Text: text})
		return
	}
	c.said.answer = append(c.said.answer, c.options.Redact(text))
	if phase == "partial_answer" {
		c.release()
	}
}

func (c *agent) release() {
	if c.said.shown == len(c.said.answer) {
		return
	}
	c.options.Message(harness.LiveMessage{Text: strings.Join(c.said.answer[c.said.shown:], "\n\n"), ReplyPrefix: c.said.reply()})
	c.said.shown = len(c.said.answer)
}

func (c *agent) continueTurn(params json.RawMessage) {
	var request struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
	}
	if json.Unmarshal(params, &request) != nil || request.ThreadID != c.threadID {
		return
	}
	turnID := cmp.Or(request.TurnID, c.said.turnID)
	if turnID == "" || c.said.turnID != "" && turnID != c.said.turnID {
		return
	}
	early := c.early
	c.early = nil
	for _, event := range early {
		if event.item != nil && event.message.from(c.threadID, turnID) {
			c.follow(event.message, event.item, turnID)
		} else {
			c.early = append(c.early, event)
		}
	}
	c.release()
}

func (m rpcMessage) from(threadID, turnID string) bool {
	var scope struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
	}
	return json.Unmarshal(m.Params, &scope) == nil && scope.ThreadID == threadID && scope.TurnID == turnID
}

func effortRejected(err error) bool {
	var rpc *harness.Error
	if !errors.As(err, &rpc) || rpc.Kind != harness.KindProtocol {
		return false
	}
	message := strings.ToLower(rpc.Message)
	mentions := func(term string) bool { return strings.Contains(message, term) }
	return mentions("reasoning effort") || mentions("effort") && slices.ContainsFunc(
		[]string{"invalid", "unsupported", "unknown", "not supported", "not offered", "rejected", "unrecognized", "disallowed"}, mentions)
}

func (m rpcMessage) turnEvent() bool {
	return m.Method == "item/completed" || m.Method == "model/rerouted" || m.Method == "turn/completed"
}

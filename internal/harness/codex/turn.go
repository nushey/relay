package codex

import (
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

func (c *agent) Turn(ctx context.Context, input string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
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
	if effort != "" {
		params["effort"] = effort
	}
	if err := c.call(wait, "turn/start", params, &started); err != nil {
		if effort != "" && effortRejected(err) {
			c.settleEffort(effort, false)
			return "", harness.NewError("codex", harness.KindEffortRejected, err.Error(), err)
		}
		return "", err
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
	var answer []string
	for {
		var message rpcMessage
		if len(c.early) != 0 {
			message, c.early = c.early[0], c.early[1:]
		} else {
			m, err := c.receive(wait)
			if err != nil {
				return strings.Join(answer, "\n\n"), fmt.Errorf("Codex turn ended without confirmation: %w", err)
			}
			if !m.turnEvent() {
				continue
			}
			message = m
		}
		var event struct {
			ThreadID string    `json:"threadId"`
			TurnID   string    `json:"turnId"`
			Turn     turnState `json:"turn"`
			ToModel  string    `json:"toModel"`
			Item     struct {
				Type  string `json:"type"`
				Text  string `json:"text"`
				Phase string `json:"phase"`
			} `json:"item"`
		}
		if err := json.Unmarshal(message.Params, &event); err != nil {
			return strings.Join(answer, "\n\n"), fmt.Errorf("decode Codex turn event: %w", err)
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
		case "item/completed":
			if event.Item.Type == "agentMessage" && event.Item.Phase != "commentary" && event.Item.Text != "" {
				answer = append(answer, event.Item.Text)
			}
		case "model/rerouted":
			if event.ToModel != "" {
				c.model = event.ToModel
			}
		case "turn/completed":
			text := strings.Join(answer, "\n\n")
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

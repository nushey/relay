package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/nushey/relay/internal/harness"
)

type rpcMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type earlyEvent struct {
	message rpcMessage
	item    *turnItem
}

func (c *agent) call(ctx context.Context, method string, params, result any) error {
	c.nextID++
	id := strconv.Itoa(c.nextID)
	if err := c.Send(map[string]any{"id": c.nextID, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		message, err := c.receive(ctx)
		if err != nil {
			return fmt.Errorf("Codex %s: %w", method, err)
		}
		if method == "turn/start" && (message.turnEvent() || message.Method == "item/started") {
			c.early = append(c.early, earlyEvent{message, c.trackItem(message)})
		} else {
			c.track(message)
		}
		if message.Method != "" || string(message.ID) != id {
			continue
		}
		if message.Error != nil {
			msg := fmt.Sprintf("Codex %s (%d): %s", method, message.Error.Code, c.options.Redact(message.Error.Message))
			if message.Error.Code == -32600 && strings.Contains(message.Error.Message, "no rollout found") {
				return harness.NewError("codex", harness.KindSessionNotFound, msg, errors.New(msg))
			}
			return harness.NewError("codex", harness.KindProtocol, msg, nil)
		}
		if result == nil {
			return nil
		}
		if err := json.Unmarshal(message.Result, result); err != nil {
			return fmt.Errorf("decode Codex %s result: %w", method, err)
		}
		return nil
	}
}

func (c *agent) receive(ctx context.Context) (rpcMessage, error) {
	for {
		message, err := c.Process.Receive(ctx)
		if err != nil {
			return message, err
		}
		if len(message.ID) == 0 || message.Method == "" {
			return message, nil
		}
		c.continueTurn(message.Params)
		reply, err := c.reply(message)
		if err != nil {
			reply = map[string]any{"id": message.ID, "error": rpcError{Code: -32602, Message: "Invalid Codex server request"}}
		}
		if err := c.Send(reply); err != nil {
			return message, err
		}
	}
}

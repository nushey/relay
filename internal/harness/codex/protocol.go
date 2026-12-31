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

type turnSpan struct {
	begun, ended context.Context
	begin, end   context.CancelFunc
}

func newTurnSpan() *turnSpan {
	s := &turnSpan{}
	s.begun, s.begin = context.WithCancel(context.Background())
	s.ended, s.end = context.WithCancel(context.Background())
	return s
}

func (c *agent) claimStream() (release func()) {
	c.mu.Lock()
	span := c.span
	c.mu.Unlock()
	span.begin()
	c.stream <- struct{}{}
	return func() {
		c.mu.Lock()
		c.span = newTurnSpan()
		c.mu.Unlock()
		span.end()
		<-c.stream
	}
}

func (c *agent) call(ctx context.Context, method string, params, result any) error {
	sequence := c.nextID.Add(1)
	id := strconv.FormatInt(sequence, 10)
	if err := c.Send(map[string]any{"id": sequence, "method": method, "params": params}); err != nil {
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
		return c.decode(method, message, result)
	}
}

func (c *agent) query(ctx context.Context, method string, params, result any) error {
	sequence := c.nextID.Add(1)
	id := strconv.FormatInt(sequence, 10)
	reply := make(chan rpcMessage, 1)
	c.mu.Lock()
	span := c.span
	c.pending[id] = reply
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	sent := make(chan error, 1)
	go func() { sent <- c.Send(map[string]any{"id": sequence, "method": method, "params": params}) }()
	select {
	case err := <-sent:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		return fmt.Errorf("Codex %s: %w", method, ctx.Err())
	}
	message, err := c.await(ctx, span, reply)
	if err != nil {
		return fmt.Errorf("Codex %s: %w", method, err)
	}
	return c.decode(method, message, result)
}

func (c *agent) await(ctx context.Context, span *turnSpan, reply chan rpcMessage) (rpcMessage, error) {
	if span.begun.Err() == nil {
		select {
		case c.stream <- struct{}{}:
			err := c.readIdle(ctx, span, reply)
			<-c.stream
			if err != nil {
				return rpcMessage{}, err
			}
		case <-span.begun.Done():
		case <-ctx.Done():
		}
	}
	var err error
	select {
	case message := <-reply:
		return message, nil
	case <-ctx.Done():
		err = ctx.Err()
	case <-span.ended.Done():
		err = errors.New("the turn ended before the reply arrived")
	case <-c.Done():
		err = errors.New("the app-server process stopped")
	}
	select {
	case message := <-reply:
		return message, nil
	default:
		return rpcMessage{}, err
	}
}

func (c *agent) readIdle(ctx context.Context, span *turnSpan, reply chan rpcMessage) error {
	read, yield := context.WithCancel(ctx)
	defer yield()
	defer context.AfterFunc(span.begun, yield)()
	for len(reply) == 0 {
		message, err := c.receive(read)
		if err != nil {
			if span.begun.Err() != nil {
				return nil
			}
			return err
		}
		c.track(message)
	}
	return nil
}

func (c *agent) decode(method string, message rpcMessage, result any) error {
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

func (c *agent) deliver(message rpcMessage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := string(message.ID)
	if reply, ok := c.pending[id]; ok {
		delete(c.pending, id)
		reply <- message
	}
}

func (c *agent) receive(ctx context.Context) (rpcMessage, error) {
	for {
		message, err := c.Process.Receive(ctx)
		if err != nil {
			return message, err
		}
		if message.Method == "" {
			c.deliver(message)
			return message, nil
		}
		if len(message.ID) == 0 {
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

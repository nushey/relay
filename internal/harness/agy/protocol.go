package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/nushey/relay/internal/harness"
)

type acpPending struct {
	method string
	ch     chan acpFrame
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
	Name    string           `json:"name"`
	Value   string           `json:"value"`
	Options []acpModelOption `json:"options"`
}

type acpModelState struct {
	SessionID string `json:"sessionId"`
	Models    struct {
		Current   string `json:"currentModelId"`
		Available []struct {
			ID   string `json:"modelId"`
			Name string `json:"name"`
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

func (s acpModelState) selectOption(category string) (config, current string, values []acpModelOption) {
	for _, option := range s.Config {
		if option.Category == category && option.Type == "select" {
			_ = json.Unmarshal(option.Current, &current)
			for _, item := range option.Options {
				if item.Value != "" {
					values = append(values, item)
				}
				for _, nested := range item.Options {
					if nested.Value != "" {
						values = append(values, nested)
					}
				}
			}
			return option.ID, current, values
		}
	}
	return "", "", nil
}

func (s acpModelState) modelOptions() (config, current string, models []harness.ModelSpec) {
	if config, current, options := s.selectOption("model"); config != "" {
		for _, item := range options {
			models = append(models, harness.ModelSpec{ID: item.Value, DisplayName: item.Name})
		}
		return config, current, models
	}
	for _, item := range s.Models.Available {
		if item.ID != "" {
			models = append(models, harness.ModelSpec{ID: item.ID, DisplayName: item.Name})
		}
	}
	return "", s.Models.Current, models
}

func (s acpModelState) thoughtLevelOptions() (configID, current string, levels []string) {
	configID, current, options := s.selectOption("thought_level")
	for _, item := range options {
		levels = append(levels, item.Value)
	}
	return configID, current, levels
}

func (a *agent) dispatch() {
	defer close(a.done)
	defer func() {
		a.pendingMu.Lock()
		for id, waiter := range a.pending {
			close(waiter.ch)
			delete(a.pending, id)
		}
		a.pending = nil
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
			a.answerMu.Lock()
			prompt, late := a.prompt, a.prompt == nil && a.prompted
			if prompt != nil {
				prompt.Add(1)
			}
			a.answerMu.Unlock()
			a.handlers.Go(func() {
				if prompt != nil {
					defer prompt.Done()
				}
				if err := a.Send(a.reply(frame, late)); err != nil {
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

func (a *agent) call(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	reqID := a.nextID.Add(1)
	id := strconv.FormatInt(reqID, 10)
	ch := make(chan acpFrame, 1)
	a.pendingMu.Lock()
	if a.pending == nil {
		a.pendingMu.Unlock()
		return fmt.Errorf("Antigravity %s: %w", method, a.readerErr)
	}
	a.pending[id] = acpPending{method: method, ch: ch}
	a.pendingMu.Unlock()
	defer func() {
		a.pendingMu.Lock()
		delete(a.pending, id)
		a.pendingMu.Unlock()
	}()
	if err := a.Send(map[string]any{"jsonrpc": "2.0", "id": reqID, "method": method, "params": params}); err != nil {
		return err
	}
	var frame acpFrame
	var ok bool
	select {
	case frame, ok = <-ch:
	case <-ctx.Done():
		select {
		case frame, ok = <-ch:
		default:
			return fmt.Errorf("Antigravity %s: %w", method, ctx.Err())
		}
	}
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
}

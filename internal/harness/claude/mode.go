package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/nushey/relay/internal/harness"
)

const askRules = `{"permissions":{"ask":["Bash","PowerShell","Edit","Write","NotebookEdit"]}}`

func modeArgs(mode harness.Mode) []string {
	switch mode {
	case harness.ModeAsk:
		return []string{"--permission-mode=manual", "--settings=" + askRules, "--allow-dangerously-skip-permissions"}
	case harness.ModeAuto:
		return []string{"--permission-mode=auto", "--allow-dangerously-skip-permissions"}
	case harness.ModeYolo:
		return []string{"--permission-mode=bypassPermissions", "--allow-dangerously-skip-permissions"}
	}
	return []string{"--allow-dangerously-skip-permissions"}
}

func modeApplied(mode harness.Mode, reported string) bool {
	switch mode {
	case harness.ModeAsk:
		return reported == "default" || reported == "manual"
	case harness.ModeAuto:
		return reported == "auto"
	case harness.ModeYolo:
		return reported == "bypassPermissions"
	}
	return true
}

type activeTurn struct {
	writeMu     sync.Mutex
	closed      bool
	in          *json.Encoder
	launchedAsk bool
	nextReqID   atomic.Int64
	pendingMu   sync.Mutex
	pending     map[string]chan controlResponse
	done        chan struct{}
	usage       harness.ContextUsage
}

func (a *activeTurn) write(msg any) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	if a.closed {
		return harness.ErrLiveModeUnsupported
	}
	return a.in.Encode(msg)
}

func (a *activeTurn) close() {
	a.writeMu.Lock()
	a.closed = true
	a.writeMu.Unlock()
	a.pendingMu.Lock()
	for id, ch := range a.pending {
		close(ch)
		delete(a.pending, id)
	}
	close(a.done)
	a.pendingMu.Unlock()
}

func (a *activeTurn) deliver(resp controlResponse) {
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

func (a *activeTurn) receive(data json.RawMessage) {
	var resp controlResponse
	if json.Unmarshal(data, &resp) == nil && resp.RequestID != "" {
		a.deliver(resp)
	}
}

func (c *agent) SetMode(ctx context.Context, mode harness.Mode) error {
	if !mode.Valid() {
		return mode.Rejected("claude", "Claude Code", "invalid mode")
	}
	c.stateMu.RLock()
	active := c.active
	c.stateMu.RUnlock()
	if active == nil {
		return harness.ErrLiveModeUnsupported
	}
	if mode == harness.ModeAsk && !active.launchedAsk {
		return harness.ErrLiveModeUnsupported
	}
	target := map[harness.Mode]string{
		harness.ModeAsk:  "manual",
		harness.ModeAuto: "auto",
		harness.ModeYolo: "bypassPermissions",
	}[mode]
	reqID := fmt.Sprintf("relay-mode-%d", active.nextReqID.Add(1))
	ch := make(chan controlResponse, 1)
	active.pendingMu.Lock()
	select {
	case <-active.done:
		active.pendingMu.Unlock()
		return harness.ErrLiveModeUnsupported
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
		if errors.Is(err, harness.ErrLiveModeUnsupported) {
			return harness.ErrLiveModeUnsupported
		}
		select {
		case <-active.done:
			return harness.ErrLiveModeUnsupported
		default:
			return err
		}
	}
	var resp controlResponse
	var ok bool
	select {
	case resp, ok = <-ch:
	case <-ctx.Done():
		select {
		case resp, ok = <-ch:
		default:
			return ctx.Err()
		}
	}
	if !ok {
		return harness.ErrLiveModeUnsupported
	}
	if resp.Subtype != "success" {
		return harness.NewError("claude", harness.KindModeRejected, fmt.Sprintf("Claude Code did not apply the %s mode: %s", mode, c.options.Redact(cmp.Or(resp.Error, resp.Subtype))), nil)
	}
	c.stateMu.Lock()
	c.mode = mode
	c.stateMu.Unlock()
	return nil
}

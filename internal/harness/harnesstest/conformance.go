package harnesstest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
)

const (
	FloodFrames = 2000
	FloodInput  = 1 << 20
	FloodReply  = "flood answered"

	MCPTurnReply = "turn answered"
)

var FloodPad = strings.Repeat("a", 1<<10)

type Conformance struct {
	Name, Prompt, Secret             string
	Approve                          bool
	RedactsApproval, RedactsProgress bool
	Context                          harness.ContextUsage
	Effort, NextEffort               string

	Open, Quota, FailWithSecret func(*testing.T, harness.Options) (harness.Agent, error)
	OpenEffort                  func(*testing.T, harness.Options) (harness.Agent, error)
	MissingSession, RejectMode  func(*testing.T) (harness.Agent, error)
	RejectEffort                func(*testing.T) (harness.Agent, error)
	Flood                       func(*testing.T, harness.Options) (harness.Agent, error)
	Cancel                      func(*testing.T, harness.Options) (harness.Agent, func(*testing.T, string), error)

	MCPServers, FailMCPServers func(*testing.T, harness.Options) (harness.Agent, error)
	MCPDuringTurn              func(*testing.T, harness.Options) (harness.Agent, error)
	MCPExpected                []harness.MCPServer
}

func (c Conformance) Run(t *testing.T) {
	t.Run("lifecycle model and permission", func(t *testing.T) {
		var approved, leaked, approvalRedacted, progressRedacted bool
		opts := harness.Options{
			Secret: c.Secret,
			Host: Host{
				OnApprove: func(p harness.Permission) bool {
					approved = true
					if strings.Contains(p.Action, c.Secret) || strings.Contains(p.Detail, c.Secret) {
						leaked = true
					}
					if strings.Contains(p.Action, "[redacted]") || strings.Contains(p.Detail, "[redacted]") {
						approvalRedacted = true
					}
					return c.Approve
				},
				OnProgress: func(msg string) {
					if strings.Contains(msg, c.Secret) {
						leaked = true
					}
					if strings.Contains(msg, "[redacted]") {
						progressRedacted = true
					}
				},
			},
		}
		agent, err := c.Open(t, opts)
		if err != nil {
			t.Fatal(err)
		}
		if !agent.Alive() {
			t.Fatal("agent reported dead immediately after open")
		}
		if agent.ID() == "" {
			t.Fatal("agent returned empty ID")
		}
		if _, err := agent.Turn(t.Context(), c.Prompt); err != nil {
			agent.Close()
			t.Fatal(err)
		}
		if agent.Model() == "" {
			agent.Close()
			t.Fatal("agent returned empty Model after turn")
		}
		if got := agent.Context(); got.Used <= 0 || got != c.Context {
			agent.Close()
			t.Fatalf("context after turn = %+v, want %+v", got, c.Context)
		}
		if !approved {
			agent.Close()
			t.Fatal("permission callback was not invoked")
		}
		if leaked || (c.RedactsApproval && !approvalRedacted) || (c.RedactsProgress && !progressRedacted) {
			agent.Close()
			t.Fatalf("redaction check failed: leaked=%v approvalRedacted=%v progressRedacted=%v", leaked, approvalRedacted, progressRedacted)
		}
		agent.Close()
		if agent.Alive() {
			t.Fatal("agent reported alive after Close")
		}
	})

	t.Run("output flood before input", func(t *testing.T) {
		agent, err := c.Flood(t, harness.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer agent.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		if reply, err := agent.Turn(ctx, strings.Repeat("a", FloodInput)); err != nil || reply != FloodReply {
			t.Fatalf("flooded turn = %q, %v", reply, err)
		}
	})

	t.Run("quota error", func(t *testing.T) {
		agent, err := c.Quota(t, harness.Options{Secret: c.Secret})
		if err != nil {
			t.Fatal(err)
		}
		defer agent.Close()
		_, err = agent.Turn(t.Context(), c.Prompt)
		var hErr *harness.Error
		if !errors.Is(err, harness.ErrQuota) || !harness.Quota(err) || !errors.As(err, &hErr) || hErr.Harness != c.Name || hErr.Kind != harness.KindQuota {
			t.Fatalf("quota turn error = %v", err)
		}
	})

	t.Run("missing session", func(t *testing.T) {
		agent, err := c.MissingSession(t)
		if agent != nil {
			agent.Close()
		}
		if !errors.Is(err, harness.ErrSessionNotFound) {
			t.Fatalf("missing session error = %v", err)
		}
	})

	t.Run("mode rejection", func(t *testing.T) {
		agent, err := c.RejectMode(t)
		if err == nil {
			defer agent.Close()
			_, err = agent.Turn(t.Context(), "hello")
		}
		if !errors.Is(err, harness.ErrModeRejected) {
			t.Fatalf("mode rejection error = %v", err)
		}
	})

	t.Run("explicit effort", c.runEffort)

	t.Run("effort rejection", func(t *testing.T) {
		if c.RejectEffort == nil {
			t.Fatal("RejectEffort is not set")
		}
		agent, err := c.RejectEffort(t)
		if err == nil {
			defer agent.Close()
			_, err = agent.Turn(t.Context(), "hello")
		}
		if !errors.Is(err, harness.ErrEffortRejected) {
			t.Fatalf("effort rejection error = %v", err)
		}
	})

	t.Run("mid-turn cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		agent, reached, err := c.Cancel(t, harness.Options{Host: Host{OnProgress: func(string) { cancel() }}})
		if err != nil {
			t.Fatal(err)
		}
		var reply string
		result := make(chan error, 1)
		go func() {
			var err error
			reply, err = agent.Turn(ctx, c.Prompt)
			result <- err
		}()
		select {
		case err = <-result:
		case <-time.After(15 * time.Second):
			t.Fatal("cancelled turn did not stop")
		}
		defer agent.Close()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled turn error = %v", err)
		}
		reached(t, reply)
	})

	t.Run("secret redaction in error", func(t *testing.T) {
		var leaked, sawProgRedacted bool
		agent, err := c.FailWithSecret(t, harness.Options{
			Secret: c.Secret,
			Host: Host{OnProgress: func(msg string) {
				if strings.Contains(msg, c.Secret) {
					leaked = true
				}
				if strings.Contains(msg, "[redacted]") {
					sawProgRedacted = true
				}
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer agent.Close()
		_, err = agent.Turn(t.Context(), c.Prompt)
		if err == nil || strings.Contains(err.Error(), c.Secret) || !strings.Contains(err.Error(), "[redacted]") || leaked || (c.RedactsProgress && !sawProgRedacted) {
			t.Fatalf("secret redaction check failed: error=%v progressLeaked=%v sawProgRedacted=%v", err, leaked, sawProgRedacted)
		}
	})

	if c.MCPServers != nil {
		t.Run("MCP servers", c.runMCPServers)
	}
	if c.FailMCPServers != nil {
		t.Run("secret redaction in MCP error", c.runMCPFailure)
	}
	t.Run("MCP servers during a turn", c.runMCPDuringTurn)
}

var MCPLeaks = strings.Join([]string{
	"spawn server --token private-tok failed",
	"Cookie: session=private-tok",
	"Authorization: Token private-tok",
	`{"token":"prefix\"private-suffix"}`,
	"https://user:pass@example.test/mcp?token=private-tok",
	"https://example.test",
}, "\n")

func (c Conformance) runMCPServers(t *testing.T) {
	agent, err := c.MCPServers(t, harness.Options{Secret: c.Secret})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	servers, err := agent.MCPServers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if c.Secret != "" && strings.Contains(fmt.Sprintf("%+v", servers), c.Secret) {
		t.Fatal("MCP servers leaked the secret")
	}
	if !slices.Equal(servers, c.MCPExpected) {
		t.Fatalf("MCP servers = %+v, want %+v", servers, c.MCPExpected)
	}
}

func (c Conformance) runMCPDuringTurn(t *testing.T) {
	if c.MCPDuringTurn == nil {
		t.Fatal("MCPDuringTurn is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	running, listed := make(chan struct{}), make(chan struct{})
	var started sync.Once
	agent, err := c.MCPDuringTurn(t, harness.Options{Secret: c.Secret, Host: Host{
		OnProgress: func(string) { started.Do(func() { close(running) }) },
		OnApprove: func(harness.Permission) bool {
			select {
			case <-listed:
				return true
			case <-ctx.Done():
				return false
			}
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	var reply string
	finished := make(chan error, 1)
	go func() {
		var err error
		reply, err = agent.Turn(ctx, c.Prompt)
		finished <- err
	}()
	select {
	case <-running:
	case err := <-finished:
		t.Fatalf("turn ended before reporting progress: %q, %v", reply, err)
	}
	servers, listErr := agent.MCPServers(ctx)
	close(listed)
	if listErr != nil || !slices.Equal(servers, c.MCPExpected) {
		t.Errorf("MCP servers during a turn = %+v, %v, want %+v", servers, listErr, c.MCPExpected)
	}
	if err := <-finished; err != nil || reply != MCPTurnReply {
		t.Errorf("turn during MCP servers = %q, %v, want %q", reply, err, MCPTurnReply)
	}
}

func (c Conformance) runMCPFailure(t *testing.T) {
	agent, err := c.FailMCPServers(t, harness.Options{Secret: c.Secret})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	_, err = agent.MCPServers(t.Context())
	if err == nil || err.Error() == "" || strings.Contains(err.Error(), c.Secret) {
		t.Fatalf("MCP error redaction check failed: %v", err)
	}
}

func (c Conformance) runEffort(t *testing.T) {
	if c.OpenEffort == nil {
		t.Fatal("OpenEffort is not set")
	}
	agent, err := c.OpenEffort(t, harness.Options{Effort: c.Effort})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	turn := func(want string) {
		t.Helper()
		if _, err := agent.Turn(t.Context(), c.Prompt); err != nil {
			t.Fatal(err)
		}
		if got := agent.Effort(); got != want {
			t.Fatalf("effort after turn = %q, want %q", got, want)
		}
	}
	if got := agent.Effort(); got != c.Effort {
		t.Fatalf("effort after open = %q, want %q", got, c.Effort)
	}
	turn(c.Effort)
	if c.NextEffort == "" {
		return
	}
	switch err := agent.SetEffort(t.Context(), c.NextEffort); {
	case errors.Is(err, harness.ErrLiveEffortUnsupported):
		turn(c.Effort)
	case err != nil:
		t.Fatal(err)
	default:
		turn(c.NextEffort)
	}
}

func CheckApproval(t *testing.T, allow, deny string, answer func(*testing.T, harness.Options) string) {
	t.Helper()
	if reply := answer(t, harness.Options{Secret: "hidden"}); !strings.Contains(reply, deny) {
		t.Fatalf("reply without a host = %s", reply)
	}
	var asked []harness.Permission
	host := Host{OnApprove: func(p harness.Permission) bool { asked = append(asked, p); return true }}
	if reply := answer(t, harness.Options{Secret: "hidden", Host: host}); !strings.Contains(reply, allow) {
		t.Fatalf("approved reply = %s", reply)
	}
	if len(asked) != 1 || strings.Contains(asked[0].Action+asked[0].Detail, "hidden") || !strings.Contains(asked[0].Detail, "[redacted]") {
		t.Fatalf("permissions = %+v", asked)
	}
}

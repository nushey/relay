package codex

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
)

var mcpExpected = []harness.MCPServer{
	{Name: "broken", Status: "failed", Error: "tool discovery failed"},
	{Name: "cached", Status: "starting", Tools: 1, Error: "tool discovery failed"},
	{Name: "idle", ToolsKnown: true},
	{Name: "login", ToolsKnown: true},
	{Name: "omitted", Status: "connected"},
	{Name: "web", Status: "connected", Transport: "http", Tools: 2, ToolsKnown: true},
}

func TestMCPServers(t *testing.T) {
	agent, err := openTest(t, "mcp", harness.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if !strings.HasPrefix(agent.server, "relay_") {
		t.Fatalf("bridge server = %q", agent.server)
	}
	servers, err := agent.MCPServers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(servers, mcpExpected) {
		t.Fatalf("MCP servers = %+v, want %+v", servers, mcpExpected)
	}
}

func TestMCPServersErrors(t *testing.T) {
	for mode, want := range map[string]string{
		"mcp-cycle":      "Codex repeated an MCP server list cursor",
		"mcp-fail":       "Codex MCP server list failed",
		"mcp-leaky-fail": "Codex MCP server list failed",
	} {
		t.Run(mode, func(t *testing.T) {
			agent, err := openTest(t, mode, harness.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close()
			if servers, err := agent.MCPServers(t.Context()); err == nil || err.Error() != want || servers != nil {
				t.Fatalf("MCP servers = %+v, %v", servers, err)
			}
		})
	}
}

func TestMCPServersSuppressesDiagnostics(t *testing.T) {
	agent, err := openTest(t, "mcp-leaky", harness.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	servers, err := agent.MCPServers(t.Context())
	if err != nil || len(servers) != 1 || servers[0].Error != "tool discovery failed" {
		t.Fatalf("MCP servers = %+v, %v", servers, err)
	}
}

func TestMCPServersCancelKeepsAgent(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	agent, err := openTest(t, "mcp-cancel", harness.Options{Host: harnesstest.Host{OnProgress: func(string) { cancel() }}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if _, err := agent.MCPServers(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query error = %v", err)
	}
	if !agent.Alive() {
		t.Fatal("cancelling the query stopped the app-server")
	}
	servers, err := agent.MCPServers(t.Context())
	if want := []harness.MCPServer{{Name: "current", Status: "connected"}}; err != nil || !slices.Equal(servers, want) {
		t.Fatalf("query after cancel = %+v, %v", servers, err)
	}
}

type pendingQuery struct {
	agent                   *agent
	ctx, query              context.Context
	cancelQuery             context.CancelFunc
	running, second, listed chan struct{}
}

func openPendingQuery(t *testing.T, mode string) *pendingQuery {
	t.Helper()
	p := &pendingQuery{running: make(chan struct{}), second: make(chan struct{}), listed: make(chan struct{})}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	p.ctx = ctx
	p.query, p.cancelQuery = context.WithCancel(ctx)
	t.Cleanup(p.cancelQuery)
	reports := 0
	agent, err := openTest(t, mode, harness.Options{Host: harnesstest.Host{
		OnProgress: func(string) {
			if reports++; reports == 1 {
				close(p.running)
			} else {
				close(p.second)
			}
		},
		OnApprove: func(harness.Permission) bool {
			select {
			case <-p.listed:
			case <-ctx.Done():
			}
			return true
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(agent.Close)
	p.agent = agent
	return p
}

func (p *pendingQuery) turn() <-chan error {
	finished := make(chan error, 1)
	go func() {
		reply, err := p.agent.Turn(p.ctx, "delegate")
		if err == nil && reply != harnesstest.MCPTurnReply {
			err = errors.New("unexpected reply " + reply)
		}
		finished <- err
	}()
	return finished
}

func (p *pendingQuery) list() <-chan error {
	finished := make(chan error, 1)
	go func() {
		_, err := p.agent.MCPServers(p.query)
		finished <- err
	}()
	return finished
}

func (p *pendingQuery) await(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-p.ctx.Done():
		t.Fatal("the fake CLI did not report progress")
	}
}

func TestMCPServersReturnsWhenTurnEnds(t *testing.T) {
	p := openPendingQuery(t, "mcp-turn-unanswered")
	turn := p.turn()
	p.await(t, p.running)
	if err := <-p.list(); err == nil || p.ctx.Err() != nil {
		t.Fatalf("unanswered query = %v, context %v", err, p.ctx.Err())
	}
	if err := <-turn; err != nil {
		t.Fatal(err)
	}
}

func TestMCPServersReturnsWhenProcessDies(t *testing.T) {
	p := openPendingQuery(t, "mcp-turn-exit")
	turn := p.turn()
	p.await(t, p.running)
	if err := <-p.list(); err == nil || p.ctx.Err() != nil {
		t.Fatalf("query on a dead process = %v, context %v", err, p.ctx.Err())
	}
	close(p.listed)
	if err := <-turn; err == nil {
		t.Fatal("turn on a dead process succeeded")
	}
}

func TestMCPServersCancelKeepsTurn(t *testing.T) {
	p := openPendingQuery(t, "mcp-turn-cancel")
	turn := p.turn()
	p.await(t, p.running)
	query := p.list()
	p.await(t, p.second)
	p.cancelQuery()
	if err := <-query; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query error = %v", err)
	}
	close(p.listed)
	if err := <-turn; err != nil {
		t.Fatal(err)
	}
}

func TestMCPServersDoesNotDelayTurn(t *testing.T) {
	p := openPendingQuery(t, "mcp-before-turn")
	query := p.list()
	p.await(t, p.running)
	if err := <-p.turn(); err != nil {
		t.Fatal(err)
	}
	if err := <-query; err == nil || p.ctx.Err() != nil {
		t.Fatalf("unanswered query = %v, context %v", err, p.ctx.Err())
	}
}

func TestMCPServersDeadlineCoversABlockedWrite(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("RELAY_TEST_GATE", listener.Addr().String())
	p := openPendingQuery(t, "mcp-blocked-write")
	turn := p.turn()
	p.await(t, p.running)
	padded := make(chan error, 1)
	go func() {
		padded <- p.agent.Send(map[string]any{"method": "pad", "params": strings.Repeat("a", 4<<20)})
	}()
	p.await(t, p.second)

	query, cancel := context.WithTimeout(p.ctx, 100*time.Millisecond)
	defer cancel()
	p.query = query
	select {
	case err := <-p.list():
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("query behind a blocked write = %v", err)
		}
	case <-p.ctx.Done():
		t.Fatal("the deadline did not release the query")
	}
	if !p.agent.Alive() {
		t.Fatal("the deadline stopped the app-server")
	}

	gate, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	gate.Close()
	if err := <-padded; err != nil {
		t.Fatal(err)
	}
	servers, err := p.agent.MCPServers(p.ctx)
	if want := []harness.MCPServer{{Name: "current", Status: "connected"}}; err != nil || !slices.Equal(servers, want) {
		t.Fatalf("query after the blocked write = %+v, %v", servers, err)
	}
	if err := <-turn; err != nil {
		t.Fatal(err)
	}
}

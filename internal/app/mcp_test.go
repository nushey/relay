package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestMCPCommandRejectsArguments(t *testing.T) {
	var out strings.Builder
	a, agent := contextApp(t, tempStore(t, false), &out)
	agent.OnMCPServers = func(context.Context) ([]harness.MCPServer, error) {
		t.Fatal("queried despite arguments")
		return nil, nil
	}
	want := "unknown command /mcp extra. /mcp takes no arguments"
	if handled, err := a.command(t.Context(), "/mcp extra"); !handled || err == nil || err.Error() != want {
		t.Fatalf("/mcp extra = %v, %v", handled, err)
	}
	if out.Len() != 0 {
		t.Fatalf("output = %q", out.String())
	}
}

func TestMCPCommandWithoutAThread(t *testing.T) {
	var out strings.Builder
	a := newApp(nil, nil, captureUI(&out))
	if handled, err := a.command(t.Context(), "/mcp"); !handled || err != nil {
		t.Fatalf("/mcp = %v, %v", handled, err)
	}
	if out.String() != "No active model thread. Use /model CLI/model.\n" {
		t.Fatalf("output = %q", out.String())
	}
}

func TestMCPCommandOutput(t *testing.T) {
	for name, step := range map[string]struct {
		servers []harness.MCPServer
		want    string
	}{
		"empty": {nil, "MCP · fake/m\n  no MCP servers reported\n"},
		"populated": {[]harness.MCPServer{
			{Name: "docs", Status: "connected", Transport: "http", Tools: 7, ToolsKnown: true},
			{Name: "files", Status: "connected", Tools: 1, ToolsKnown: true},
			{Name: "idle", Status: "failed", Transport: "stdio", ToolsKnown: true, Error: "handshake failed"},
			{Name: "local", Status: "enabled", Transport: "stdio", Tools: 3},
			{Name: "quiet", ToolsKnown: true},
			{Name: "silent"},
		}, "MCP · fake/m\n" +
			"  docs · connected · http · 7 tools\n" +
			"  files · connected · 1 tool\n" +
			"  idle · failed · stdio · 0 tools\n" +
			"    error: handshake failed\n" +
			"  local · enabled · stdio\n" +
			"  quiet · 0 tools\n" +
			"  silent\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var out strings.Builder
			a, agent := contextApp(t, tempStore(t, false), &out)
			var works []tui.Work
			ui := captureUI(&out)
			ui.Work = func(w tui.Work) { works = append(works, w) }
			a.setUI(ui)
			agent.OnMCPServers = func(context.Context) ([]harness.MCPServer, error) { return step.servers, nil }
			run(t, a, "/mcp")
			if out.String() != step.want {
				t.Fatalf("/mcp = %q, want %q", out.String(), step.want)
			}
			if len(works) != 2 || works[0].Agent != "MCP" || works[0].Cancel == nil || works[1].Agent != "" {
				t.Fatalf("work lifecycle = %+v", works)
			}
		})
	}
}

func TestMCPCommandReportsQueryErrors(t *testing.T) {
	var out strings.Builder
	a, agent := contextApp(t, tempStore(t, false), &out)
	failure := errors.New("list MCP servers: boom")
	agent.OnMCPServers = func(context.Context) ([]harness.MCPServer, error) { return nil, failure }
	if handled, err := a.command(t.Context(), "/mcp"); !handled || !errors.Is(err, failure) {
		t.Fatalf("/mcp = %v, %v", handled, err)
	}
	if out.Len() != 0 {
		t.Fatalf("output = %q", out.String())
	}
}

func TestMCPCommandCancellation(t *testing.T) {
	var out strings.Builder
	a, agent := contextApp(t, tempStore(t, false), &out)
	var works []tui.Work
	ui := captureUI(&out)
	ui.Work = func(w tui.Work) {
		works = append(works, w)
		if w.Cancel != nil {
			w.Cancel()
		}
	}
	a.setUI(ui)
	agent.OnMCPServers = func(ctx context.Context) ([]harness.MCPServer, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	run(t, a, "/mcp")
	if out.String() != "MCP check cancelled.\n" {
		t.Fatalf("output = %q", out.String())
	}
	if len(works) != 2 || works[1].Cancel != nil {
		t.Fatalf("work not cleared: %+v", works)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out.Reset()
	if _, err := a.command(ctx, "/mcp"); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatalf("/mcp after shutdown = %v, output %q", err, out.String())
	}
}

func TestMCPCommandIsReadOnlyDuringAQuotaPause(t *testing.T) {
	store := tempStore(t, false)
	a, inputs := pausedPrincipal(t, store)
	agent := a.conversation.agent.(*harnesstest.Agent)
	agent.OnMCPServers = func(context.Context) ([]harness.MCPServer, error) {
		return []harness.MCPServer{{Name: "docs", Status: "connected"}}, nil
	}
	var out strings.Builder
	a.setUI(captureUI(&out))
	state := func() (session.History, session.History) {
		t.Helper()
		saved, err := store.Load(a.conversation.id())
		if err != nil {
			t.Fatal(err)
		}
		return saved, a.conversation.snapshot()
	}
	saved, live := state()
	turns := len(*inputs)
	run(t, a, "/mcp")
	savedAfter, liveAfter := state()
	if !reflect.DeepEqual(saved, savedAfter) || !reflect.DeepEqual(live, liveAfter) {
		t.Fatalf("history changed:\n%+v\n%+v", live, liveAfter)
	}
	if !a.coord.IsPaused() || a.conversation.agent != harness.Agent(agent) || len(*inputs) != turns {
		t.Fatal("/mcp changed the pause, thread, or turns")
	}
	if !strings.Contains(out.String(), "docs · connected") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestMCPCommandIsReadOnlyDuringAPausedDelegation(t *testing.T) {
	r := parallelApp(t, false, session.AccessRead, []string{"step"}, func(context.Context, harness.Options, string) (string, error) {
		return "", harness.ErrQuota
	})
	r.run(t, "go")
	agent := r.conversation.agent.(*harnesstest.Agent)
	agent.OnMCPServers = func(context.Context) ([]harness.MCPServer, error) {
		return []harness.MCPServer{{Name: "docs", Status: "connected"}}, nil
	}
	state := func() (session.History, session.History, any) {
		t.Helper()
		saved, err := r.store.Load(r.conversation.id())
		if err != nil {
			t.Fatal(err)
		}
		return saved, r.conversation.snapshot(), r.coord.Snapshot()
	}
	saved, live, jobs := state()
	if !r.coord.IsPaused() || len(saved.PausedJobs) != 1 {
		t.Fatalf("delegation not paused: %+v", saved)
	}
	run(t, r.app, "/mcp")
	savedAfter, liveAfter, jobsAfter := state()
	if !reflect.DeepEqual(saved, savedAfter) || !reflect.DeepEqual(live, liveAfter) || !reflect.DeepEqual(jobs, jobsAfter) {
		t.Fatalf("state changed:\n%+v\n%+v", live, liveAfter)
	}
	if !r.coord.IsPaused() || r.conversation.agent != harness.Agent(agent) || !strings.Contains(r.log(), "docs · connected") {
		t.Fatalf("output = %q", r.log())
	}
}

package integration

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nushey/relay/internal/session"
)

const (
	simulatedHistory = "RELAY_SIM_HISTORY"
	historyQuery     = "grammar recursive-descent"
)

type historyRead struct {
	Before, After []byte
	Pages         []session.HistoryPage
}

func TestSessionHistoryDuringReplacementTurnAcrossProcesses(t *testing.T) {
	r := newRecovery(t)
	decision := "decision: the grammar stays recursive-descent"
	steps := []string{delegatePrefix + "alpha", decision}
	for _, topic := range []string{"tokens", "errors", "spans", "printer", "tests", "docs"} {
		steps = append(steps, "notes on "+topic+": "+strings.Repeat("x", 5000))
	}

	first := r.run([]string{codexTarget}, pendingRequest, append(steps, pendingRequest)...)
	paused := r.saved()
	decided := slices.IndexFunc(first.turns, func(turn simulatedTurn) bool { return strings.HasSuffix(turn.Input, decision) })
	job := jobsByTask(paused)[workerPrefix+"alpha"]
	if paused.Principal == nil || job.State != session.StateCompleted || decided < 0 {
		t.Fatalf("pause = %+v, job = %+v\n%s", paused.Principal, job, first.output)
	}
	want := []session.HistoryMessage{
		{Role: session.RoleUser, Text: decision},
		{Role: session.RoleOrchestrator, Text: "answer to " + first.turns[decided].Input},
	}

	report := filepath.Join(t.TempDir(), "history.json")
	t.Setenv(simulatedHistory, report)
	switched := r.run([]string{"resume"}, "", "/recover", "#1", claudeTarget, "#1")
	if len(switched.turns) != 1 || switched.turns[0].CLI != "claude" {
		t.Fatalf("turns = %+v, want only the replacement turn\n%s", switched.turns, switched.output)
	}
	received := switched.turns[0].Input
	if strings.Contains(received, decision) || !strings.Contains(received, "session_history") {
		t.Errorf("handoff must omit the decision and mention session_history:\n%s", received)
	}
	if !strings.HasSuffix(received, "\n\n"+paused.Principal.Input) || strings.Count(received, pendingRequest) != 1 {
		t.Errorf("pending input was not delivered once:\n%s", received)
	}

	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("read history report: %v\n%s", err, switched.output)
	}
	var read historyRead
	if err := json.Unmarshal(data, &read); err != nil {
		t.Fatal(err)
	}
	var recovered []session.HistoryMessage
	for _, page := range read.Pages {
		for _, exchange := range page.Exchanges {
			recovered = append(recovered, exchange.Messages...)
		}
	}
	if !reflect.DeepEqual(recovered, want) {
		t.Errorf("recovered = %+v, want %+v", recovered, want)
	}
	var before, after session.History
	if err := json.Unmarshal(read.Before, &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(read.After, &after); err != nil {
		t.Fatal(err)
	}
	if before.Principal == nil || before.Principal.Input != paused.Principal.Input || before.Handoff == "" || !reflect.DeepEqual(before.Jobs, paused.Jobs) {
		t.Errorf("state during the replacement turn: pause = %+v, handoff = %q, jobs = %+v", before.Principal, before.Handoff, before.Jobs)
	}
	if !reflect.DeepEqual(after, before) || string(read.After) != string(read.Before) {
		t.Errorf("session_history changed the saved session:\n%s\n%s", read.Before, read.After)
	}

	done := r.saved()
	if done.Principal != nil || done.Handoff != "" || !reflect.DeepEqual(done.Jobs, paused.Jobs) {
		t.Fatalf("pause = %+v, handoff = %q, jobs = %+v, want %+v", done.Principal, done.Handoff, done.Jobs, paused.Jobs)
	}
}

func readHistory(args []string, report string) {
	at := slices.Index(args, "--mcp-config")
	check(at >= 0 && at+1 < len(args), "missing MCP config: %q", args)
	data, err := os.ReadFile(args[at+1])
	check(err == nil, "read MCP config: %v", err)
	var config struct {
		Servers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	err = json.Unmarshal(data, &config)
	check(err == nil && len(config.Servers) == 1, "decode MCP config: %v: %s", err, data)

	ctx := context.Background()
	var client *mcp.ClientSession
	for _, server := range config.Servers {
		command := exec.Command(server.Command, server.Args...)
		command.Env = os.Environ()
		for key, value := range server.Env {
			command.Env = append(command.Env, key+"="+value)
		}
		command.Stderr = os.Stderr
		client, err = mcp.NewClient(&mcp.Implementation{Name: "simulated-claude", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: command}, nil)
		check(err == nil, "connect to Relay MCP: %v", err)
	}

	read := historyRead{Before: savedSessionBytes()}
	arguments := map[string]any{"query": historyQuery}
	for {
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "session_history", Arguments: arguments})
		check(err == nil && !result.IsError && len(result.Content) == 1, "session_history: %v: %+v", err, result)
		text, ok := result.Content[0].(*mcp.TextContent)
		check(ok, "unexpected session_history content: %+v", result.Content[0])
		var page session.HistoryPage
		err = json.Unmarshal([]byte(text.Text), &page)
		check(err == nil, "decode history page: %v", err)
		read.Pages = append(read.Pages, page)
		if page.NextCursor == "" {
			break
		}
		arguments["cursor"] = page.NextCursor
	}
	read.After = savedSessionBytes()
	check(client.Close() == nil, "close Relay MCP")

	data, err = json.Marshal(read)
	check(err == nil, "encode history report: %v", err)
	err = os.WriteFile(report, data, 0o600)
	check(err == nil, "write history report: %v", err)
}

func savedSessionBytes() []byte {
	config, err := os.UserConfigDir()
	check(err == nil, "config directory: %v", err)
	matches, err := filepath.Glob(filepath.Join(config, "relay", "projects", "*", "*.json"))
	check(err == nil && len(matches) == 1, "saved session files = %q, err = %v", matches, err)
	data, err := os.ReadFile(matches[0])
	check(err == nil, "read saved session: %v", err)
	return data
}

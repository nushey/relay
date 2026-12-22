package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nushey/relay/internal/session"
)

func TestRelayStdio(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "mcp" {
		return
	}
	if err := Serve(t.Context()); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func connect(t *testing.T, ch Channel) func(context.Context, string, any, any) error {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestRelayStdio$", "--", "mcp")
	cmd.Env = append(os.Environ(), "RELAY_ENDPOINT="+ch.Endpoint, "RELAY_SECRET="+ch.Secret)
	client := mcp.NewClient(&mcp.Implementation{Name: "relay-test", Version: "1"}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	conn, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	list, err := conn.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		wantReadOnly := tool.Name != "delegate"
		gotReadOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint
		if gotReadOnly != wantReadOnly {
			t.Fatalf("tool %s ReadOnlyHint = %v, want %v", tool.Name, gotReadOnly, wantReadOnly)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"agent_result", "agent_status", "delegate", "list_models"}) {
		t.Fatal(names)
	}
	return func(ctx context.Context, name string, args, out any) error {
		r, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			return err
		}
		if r.IsError {
			return errors.New("tool call rejected: " + name)
		}
		data, err := json.Marshal(r.StructuredContent)
		if err != nil {
			return err
		}
		return json.Unmarshal(data, out)
	}
}

func startChannel(t *testing.T) (*session.Coordinator, Channel) {
	t.Helper()
	c := session.New(map[string][]string{"claude": {"candidate"}})
	ch, stop, err := Listen(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop() })
	return c, ch
}

func TestAgentResultKeepsRawFailureLocal(t *testing.T) {
	c, ch := startChannel(t)
	call := connect(t, ch)
	const raw = "Authorization: Bearer synthetic-provider-secret, native ID abc"
	c.Restore(&session.History{Jobs: []session.Job{{ID: "job", State: "failed", Native: "abc", Result: raw, Error: raw}}})
	for range 2 {
		var result map[string]any
		if err := call(t.Context(), "agent_result", query{ID: "job"}, &result); err != nil {
			t.Fatal(err)
		}
		if result["state"] != "failed" || result["result"] != nil || result["error"] != nil || result["native_id"] != nil {
			t.Fatal(result)
		}
	}
	job, err := c.Lookup("job")
	if err != nil || job.Error != raw {
		t.Fatal(job, err)
	}
}

func TestIsolatedHandoff(t *testing.T) {
	c, ch := startChannel(t)
	_, other := startChannel(t)
	call := connect(t, ch)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var list catalog
	if err := call(ctx, "list_models", struct{}{}, &list); err != nil || !slices.Equal(list.Models["claude"], []string{"candidate"}) {
		t.Fatal(list, err)
	}
	var job session.Job
	calls := 0
	request := session.Request{Model: "candidate", Task: "do this", Context: "in this project"}
	turn := func(ctx context.Context, input string) (string, error) {
		calls++
		if calls == 1 {
			invalid := session.Request{Model: "unknown", Task: "do this"}
			if call(ctx, "delegate", invalid, &job) == nil {
				t.Fatal("unavailable model accepted")
			}
			if err := call(ctx, "delegate", request, &job); err != nil || job.ID == "" || job.State != "queued" {
				t.Fatal(job, err)
			}
			if call(ctx, "delegate", request, &job) == nil {
				t.Fatal("duplicate accepted")
			}
			return "yield", nil
		}
		if calls != 2 || !strings.Contains(input, job.ID) {
			t.Fatal(input)
		}
		var result session.Job
		q := query{ID: job.ID}
		wrong := Channel{ch.Endpoint, other.Secret}
		for _, unauthorized := range []Channel{wrong, other} {
			if unauthorized.call(ctx, "agent_result", q, &result) == nil {
				t.Fatal("session leak")
			}
		}
		for range 2 {
			if err := call(ctx, "agent_result", q, &result); err != nil || result.Result != "done" || result.Observed != "actual" || result.State != "completed" {
				t.Fatal(result, err)
			}
		}
		return result.Result, nil
	}
	runs := 0
	work := func(ctx context.Context, job session.Job, task string) (string, string, error) {
		runs++
		if calls != 1 || job.Harness != "claude" || job.Model != request.Model || !strings.Contains(task, request.Context) {
			t.Fatal(job, task)
		}
		var status session.Job
		if err := call(ctx, "agent_status", query{job.ID}, &status); err != nil || status.State != "running" {
			t.Fatal(status, err)
		}
		if _, err := c.Chat(ctx, "overlap", nil, nil, nil); err == nil {
			t.Fatal("overlapping turn")
		}
		return "done", "actual", nil
	}
	var states []string
	answer, err := c.Chat(ctx, "start", turn, work, func(j session.Job) { states = append(states, j.State) })
	if err != nil || answer != "done" || runs != 1 || !slices.Equal(states, []string{"running", "completed"}) {
		t.Fatal(answer, err, runs, states)
	}
}

func TestFailedTurnCancelsPendingWork(t *testing.T) {
	c, _ := startChannel(t)
	stopped := errors.New("lost orchestrator")
	turn := func(context.Context, string) (string, error) {
		if _, err := c.Delegate(session.Request{Task: "task", Model: "candidate"}); err != nil {
			t.Fatal(err)
		}
		return "", stopped
	}
	var state string
	_, err := c.Chat(t.Context(), "start", turn, nil, func(j session.Job) { state = j.State })
	if !errors.Is(err, stopped) || state != "cancelled" {
		t.Fatal(state, err)
	}
}

func TestChainedDelegationsOverMCP(t *testing.T) {
	c, ch := startChannel(t)
	call := connect(t, ch)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var ids []string
	turns, running := 0, false
	turn := func(ctx context.Context, input string) (string, error) {
		if running {
			t.Fatal("turn overlaps delegation")
		}
		turns++
		if turns > 1 {
			id := ids[len(ids)-1]
			if !strings.Contains(input, id) {
				t.Fatal(input)
			}
			for range 2 {
				var result session.Job
				if err := call(ctx, "agent_result", query{ID: id}, &result); err != nil || result.State != "completed" || result.Result != "result "+id {
					t.Fatal(result, err)
				}
			}
		}
		if turns > 3 {
			return "all done", nil
		}
		var job session.Job
		request := session.Request{Model: "candidate", Task: "step " + strconv.Itoa(turns)}
		if err := call(ctx, "delegate", request, &job); err != nil || job.State != "queued" {
			t.Fatal(job, err)
		}
		if call(ctx, "delegate", request, &session.Job{}) == nil {
			t.Fatal("duplicate accepted")
		}
		ids = append(ids, job.ID)
		return "queued", nil
	}
	runs := 0
	work := func(ctx context.Context, job session.Job, task string) (string, string, error) {
		running = true
		defer func() { running = false }()
		runs++
		if !strings.Contains(task, "step "+strconv.Itoa(runs)) {
			t.Fatal(task)
		}
		return "result " + ids[len(ids)-1], job.Model, nil
	}
	answer, err := c.Chat(ctx, "start", turn, work, func(session.Job) {})
	if err != nil || answer != "all done" || runs != 3 || turns != 4 || len(slices.Compact(slices.Sorted(slices.Values(ids)))) != 3 {
		t.Fatal(answer, err, runs, turns, ids)
	}
}

func TestResultOverMCPHidesNativeIDAndSecret(t *testing.T) {
	c, ch := startChannel(t)
	call := connect(t, ch)
	c.Restore(&session.History{Jobs: []session.Job{{
		ID: "j1", Harness: "claude", Model: "candidate", State: "completed",
		Native: "native-secret-7", Result: "done ref native-secret-7 key " + ch.Secret,
		Denied: []string{"run a command: echo " + ch.Secret},
	}}})
	var out map[string]any
	if err := call(t.Context(), "agent_result", query{ID: "j1"}, &out); err != nil {
		t.Fatal(err)
	}
	res, _ := out["result"].(string)
	if strings.Contains(res, "native-secret-7") || strings.Contains(res, ch.Secret) || !strings.Contains(res, "[redacted]") {
		t.Fatalf("result leaked secret/native ID: %q", res)
	}
	if denied, _ := out["denied_actions"].([]any); len(denied) != 1 || denied[0] != "run a command: echo [redacted]" {
		t.Fatalf("denied actions = %v", out["denied_actions"])
	}
	clear(out)
	if err := call(t.Context(), "agent_status", query{ID: "j1"}, &out); err != nil || out["denied_actions"] != nil {
		t.Fatal(out, err)
	}
}

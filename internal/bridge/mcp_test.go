package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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

func dial(t *testing.T, ch Channel) *mcp.ClientSession {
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
	return conn
}

func connect(t *testing.T, ch Channel) func(context.Context, string, any, any) error {
	t.Helper()
	conn := dial(t, ch)
	list, err := conn.ListTools(t.Context(), nil)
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
		if tool.Name == "delegate" || tool.Name == "session_history" {
			raw, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			var schema struct {
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			}
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			var gotProps []string
			for k := range schema.Properties {
				gotProps = append(gotProps, k)
			}
			slices.Sort(gotProps)
			wantProps, wantRequired := []string{"access", "context", "effort", "harness", "model", "role", "task"}, []string{"task"}
			if tool.Name == "session_history" {
				wantProps, wantRequired = []string{"cursor", "query"}, nil
			}
			if !slices.Equal(gotProps, wantProps) {
				t.Fatalf("%s schema properties = %v, want %v", tool.Name, gotProps, wantProps)
			}
			if !slices.Equal(schema.Required, wantRequired) {
				t.Fatalf("%s schema required = %v, want %v", tool.Name, schema.Required, wantRequired)
			}
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"agent_result", "agent_status", "delegate", "list_models", "session_history"}) {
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
	c.Restore(&session.History{Jobs: []session.Job{{ID: "job", State: session.StateFailed, Native: "abc", Result: raw, Error: raw}}})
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
	var list session.Catalog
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
			if err := call(ctx, "delegate", request, &job); err != nil || job.ID == "" || job.State != session.StateQueued {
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
			if err := call(ctx, "agent_result", q, &result); err != nil || result.Result != "done" || result.Observed != "actual" || result.State != session.StateCompleted {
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
		if err := call(ctx, "agent_status", query{job.ID}, &status); err != nil || status.State != session.StateRunning {
			t.Fatal(status, err)
		}
		if _, err := c.Chat(ctx, "overlap", nil, nil); err == nil {
			t.Fatal("overlapping turn")
		}
		return "done", "actual", nil
	}
	c.Hooks = runHooks(work)
	var states []session.JobState
	answer, err := c.Chat(ctx, "start", turn, func(j session.Job) { states = append(states, j.State) })
	if err != nil || answer != "done" || runs != 1 || !slices.Equal(states, []session.JobState{session.StateRunning, session.StateCompleted}) {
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
	var state session.JobState
	_, err := c.Chat(t.Context(), "start", turn, func(j session.Job) { state = j.State })
	if !errors.Is(err, stopped) || state != session.StateCancelled {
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
				if err := call(ctx, "agent_result", query{ID: id}, &result); err != nil || result.State != session.StateCompleted || result.Result != "result "+id {
					t.Fatal(result, err)
				}
			}
		}
		if turns > 3 {
			return "all done", nil
		}
		var job session.Job
		request := session.Request{Model: "candidate", Task: "step " + strconv.Itoa(turns)}
		if err := call(ctx, "delegate", request, &job); err != nil || job.State != session.StateQueued {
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
	c.Hooks = runHooks(work)
	answer, err := c.Chat(ctx, "start", turn, func(session.Job) {})
	if err != nil || answer != "all done" || runs != 3 || turns != 4 || len(slices.Compact(slices.Sorted(slices.Values(ids)))) != 3 {
		t.Fatal(answer, err, runs, turns, ids)
	}
}

func TestResultOverMCPHidesNativeIDAndSecret(t *testing.T) {
	c, ch := startChannel(t)
	call := connect(t, ch)
	c.Restore(&session.History{Jobs: []session.Job{{
		ID: "j1", Harness: "claude", Model: "candidate", State: session.StateCompleted,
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

func TestParallelBatchOverMCP(t *testing.T) {
	c, ch := startChannel(t)
	call := connect(t, ch)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	request := func(access string) session.Request {
		return session.Request{Model: "candidate", Task: "review", Access: session.Access(access)}
	}
	var ids []string
	turn := func(ctx context.Context, input string) (string, error) {
		if ids != nil {
			for _, id := range ids {
				if !strings.Contains(input, id) {
					t.Fatal(input)
				}
			}
			return "done", nil
		}
		for _, access := range []string{"admin", "read", "write"} {
			var job delegation
			err := call(ctx, "delegate", request(access), &job)
			if access != "read" {
				if access == "admin" && err == nil {
					t.Fatal("invalid access accepted")
				}
				continue
			}
			if err != nil || job.Access != "read" {
				t.Fatal(job, err)
			}
			ids = append(ids, job.ID)
		}
		if ch.call(ctx, "delegate", request("write"), &delegation{}) == nil {
			t.Fatal("mixed batch accepted without worktrees")
		}
		for len(ids) < 8 {
			var job delegation
			if err := call(ctx, "delegate", request("read"), &job); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, job.ID)
		}
		if err := ch.call(ctx, "delegate", request("read"), &delegation{}); err == nil || !strings.Contains(err.Error(), "batch is full") {
			t.Fatal(err)
		}
		return "", nil
	}
	work := func(context.Context, session.Job, string) (string, string, error) { return "ok", "", nil }
	c.Hooks = runHooks(work)
	if answer, err := c.Chat(ctx, "start", turn, func(session.Job) {}); err != nil || answer != "done" || len(ids) != 8 {
		t.Fatal(answer, err, ids)
	}
}

func TestBatchMetadataIsRedactedAndScoped(t *testing.T) {
	c, ch := startChannel(t)
	call := connect(t, ch)
	leak := "native-9 " + ch.Secret
	c.Restore(&session.History{Jobs: []session.Job{{
		ID: "j1", State: session.StateCompleted, Native: "native-9", Observed: leak, Access: session.AccessWrite,
		ConflictFiles: []string{leak}, WorktreePath: "/wt/" + leak, PatchPath: "/patches/" + leak,
	}}})
	for name, paths := range map[string]bool{"agent_result": true, "agent_status": false} {
		var out map[string]any
		if err := call(t.Context(), name, query{ID: "j1"}, &out); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(out)
		if err != nil || strings.Contains(string(raw), "native-9") || strings.Contains(string(raw), ch.Secret) {
			t.Fatal(string(raw), err)
		}
		if out["access"] != "write" || out["conflict_files"] == nil || (out["worktree_path"] != nil) != paths || (out["patch_path"] != nil) != paths {
			t.Fatal(name, out)
		}
	}
}

func TestAgentResultKeepsCompletedResultWithLocalNotice(t *testing.T) {
	c, ch := startChannel(t)
	call := connect(t, ch)
	c.Restore(&session.History{Jobs: []session.Job{{ID: "job", State: session.StateCompleted, Result: "findings", Error: "not integrated: synthetic raw detail", WorktreePath: "/wt/job"}}})
	var result map[string]any
	if err := call(t.Context(), "agent_result", query{ID: "job"}, &result); err != nil {
		t.Fatal(err)
	}
	if result["result"] != "findings" || result["error"] != nil || result["worktree_path"] != "/wt/job" || strings.Contains(fmt.Sprint(result), "synthetic raw detail") {
		t.Fatal(result)
	}
}

func TestDelegateEffortOverMCP(t *testing.T) {
	c, ch := startChannel(t)
	c.SetModelSpecs(map[string][]session.ModelSpec{"claude": {{ID: "candidate", Effort: session.EffortSpec{Levels: []string{"low", "high"}}}}})
	call := connect(t, ch)
	turn := func(ctx context.Context, _ string) (string, error) {
		var out map[string]any
		err := call(ctx, "delegate", session.Request{Model: "candidate", Task: "t", Effort: "max"}, &out)
		if err == nil {
			t.Fatal("unsupported effort accepted", out)
		}
		if err := call(ctx, "delegate", session.Request{Model: "candidate", Task: "t", Effort: "high"}, &out); err != nil || out["effort"] != "high" {
			t.Fatal(out, err)
		}
		id, _ := out["id"].(string)
		for _, tool := range []string{"agent_status", "agent_result"} {
			clear(out)
			if err := call(ctx, tool, query{ID: id}, &out); err != nil || out["effort"] != "high" {
				t.Fatal(tool, out, err)
			}
		}
		return "", errors.New("stop")
	}
	if _, err := c.Chat(t.Context(), "start", turn, func(session.Job) {}); err == nil {
		t.Fatal("turn error lost")
	}
}

func TestListModelsCatalogOverMCP(t *testing.T) {
	c := session.New(map[string][]string{"claude": {"candidate", "plain"}, "codex": {"spent"}})
	c.SetModelSpecs(map[string][]session.ModelSpec{"claude": {
		{ID: "candidate", Effort: session.EffortSpec{Levels: []string{"low", "high"}, Default: "low"}},
		{ID: "plain"},
	}})
	c.SetRoutes(map[session.RouteRole]session.Route{
		session.RouteImplementation: {Model: "claude/candidate", Effort: "high"},
		session.RouteCodeReview:     {Model: "codex/spent"},
		session.RouteResearch:       {Model: "claude/gone"},
	})
	reset := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	c.Runtime = func() session.RuntimeState {
		return session.RuntimeState{
			Active: session.ActiveTarget{Harness: "claude", Model: "candidate", Effort: "low"},
			Quota: map[string]session.Quota{
				"claude": {Remaining: map[string]int{"5h": 40}},
				"codex":  {Remaining: map[string]int{"5h": 0}, Exhausted: true, ResetsAt: reset},
			},
		}
	}
	c.Restore(&session.History{Jobs: []session.Job{{ID: "job", State: session.StateCompleted, Native: "native-secret-7"}}})
	ch, stop, err := Listen(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop() })
	call := connect(t, ch)
	var got map[string]any
	if err := call(t.Context(), "list_models", struct{}{}, &got); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(`{
		"models": {"claude": ["candidate", "plain"], "codex": ["spent"]},
		"efforts": {"claude": {"candidate": {"levels": ["low", "high"], "default": "low"}}},
		"active": {"harness": "claude", "model": "candidate", "effort": "low"},
		"quota": {
			"claude": {"remaining": {"5h": 40}, "exhausted": false},
			"codex": {"remaining": {"5h": 0}, "exhausted": true, "resets_at": "2030-01-02T03:04:05Z"}
		},
		"routes": {
			"implementation": {"model": "claude/candidate", "effort": "high", "available": true, "exhausted": false},
			"code-review": {"model": "codex/spent", "available": true, "exhausted": true},
			"research": {"model": "claude/gone", "available": false, "exhausted": false}
		}
	}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("list_models = %v, want %v", got, want)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "native-secret-7") || strings.Contains(string(raw), ch.Secret) {
		t.Fatal(string(raw), err)
	}
}

func TestDelegateRoleOverMCP(t *testing.T) {
	c := session.New(map[string][]string{"claude": {"candidate", "other"}, "codex": {"spent"}})
	levels := session.EffortSpec{Levels: []string{"low", "high"}}
	c.SetModelSpecs(map[string][]session.ModelSpec{"claude": {{ID: "candidate", Effort: levels}, {ID: "other", Effort: levels}}})
	c.SetRoutes(map[session.RouteRole]session.Route{
		session.RouteImplementation: {Model: "claude/candidate", Effort: "high"},
		session.RouteCodeReview:     {Model: "codex/spent"},
		session.RouteResearch:       {Model: "claude/gone"},
	})
	c.Runtime = func() session.RuntimeState {
		return session.RuntimeState{Quota: map[string]session.Quota{"codex": {Exhausted: true, ResetsAt: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}}}
	}
	ch, stop, err := Listen(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop() })
	call := connect(t, ch)
	turn := func(ctx context.Context, _ string) (string, error) {
		rejected := func(request session.Request, wants ...string) {
			t.Helper()
			err := ch.call(ctx, "delegate", request, &delegation{})
			if err == nil {
				t.Fatal("accepted", request)
			}
			for _, want := range wants {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %v, want %q", err, want)
				}
			}
			if call(ctx, "delegate", request, &delegation{}) == nil {
				t.Fatal("accepted over MCP", request)
			}
		}
		alternatives := "other available alternatives (quota unverified): claude/candidate, claude/other"
		exhausted := []string{"quota exhausted for codex/spent (provider codex), resets 2030-01-02T03:04:05Z", alternatives}
		rejected(session.Request{Role: session.RouteCodeReview, Task: "t"}, exhausted...)
		rejected(session.Request{Model: "spent", Task: "t"}, exhausted...)
		rejected(session.Request{Role: session.RouteResearch, Task: "t"}, "target unavailable: claude/gone", alternatives)
		rejected(session.Request{Model: "gone", Task: "t"}, "target unavailable: gone", alternatives)
		rejected(session.Request{Role: session.RouteAcceptanceReview, Task: "t"}, "no route configured")
		rejected(session.Request{Role: "nope", Task: "t"}, "unknown role")

		for _, tc := range []struct {
			request       session.Request
			model, effort string
		}{
			{session.Request{Role: session.RouteImplementation, Task: "t"}, "candidate", "high"},
			{session.Request{Role: session.RouteImplementation, Task: "u", Effort: "low"}, "candidate", "low"},
			{session.Request{Role: session.RouteImplementation, Model: "other", Task: "v"}, "other", ""},
		} {
			var job delegation
			tc.request.Access = session.AccessRead
			if err := call(ctx, "delegate", tc.request, &job); err != nil || job.Harness != "claude" || job.Model != tc.model || job.Effort != tc.effort {
				t.Fatal(tc.request, job, err)
			}
		}
		return "", errors.New("stop")
	}
	if _, err := c.Chat(t.Context(), "start", turn, func(session.Job) {}); err == nil {
		t.Fatal("turn error lost")
	}
}

type historySource struct {
	active session.ActiveHistory
	saved  map[string]session.History
}

func (s *historySource) Active() session.ActiveHistory { return s.active }

func (s *historySource) Load(id string) (session.History, error) {
	h, ok := s.saved[id]
	if !ok {
		return session.History{}, errors.New("open /private/raw-load-error: denied")
	}
	return h, nil
}

func said(role session.Role, text string) session.Entry {
	return session.Entry{Role: role, Text: text}
}

func readHistory(t *testing.T, conn *mcp.ClientSession, request session.HistoryRequest) (session.HistoryPage, string) {
	t.Helper()
	r, err := conn.CallTool(t.Context(), &mcp.CallToolParams{Name: "session_history", Arguments: request})
	if err != nil || r.IsError || len(r.Content) != 1 {
		t.Fatal(r, err)
	}
	content, ok := r.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content = %T", r.Content[0])
	}
	if n := utf8.RuneCountInString(content.Text); n > 12000 {
		t.Fatalf("MCP text has %d characters", n)
	}
	raw, err := json.Marshal(r.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var text, structured any
	if err := json.Unmarshal([]byte(content.Text), &text); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &structured); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(text, structured) {
		t.Fatalf("text = %s, structured = %s", content.Text, raw)
	}
	var page session.HistoryPage
	if err := json.Unmarshal([]byte(content.Text), &page); err != nil {
		t.Fatal(err)
	}
	return page, content.Text
}

func rejectedHistory(t *testing.T, conn *mcp.ClientSession, request session.HistoryRequest, want error) {
	t.Helper()
	r, err := conn.CallTool(t.Context(), &mcp.CallToolParams{Name: "session_history", Arguments: request})
	if err != nil || !r.IsError || r.StructuredContent != nil || len(r.Content) != 1 {
		t.Fatal(r, err)
	}
	if content, ok := r.Content[0].(*mcp.TextContent); !ok || content.Text != "session_history: "+want.Error() {
		t.Fatalf("error = %+v, want %v", r.Content[0], want)
	}
}

func TestSessionHistoryOverMCPIsAuthenticatedAndRedacted(t *testing.T) {
	c, ch := startChannel(t)
	_, other := startChannel(t)
	conn := dial(t, ch)
	rejectedHistory(t, conn, session.HistoryRequest{}, session.ErrHistoryUnavailable)

	hidden := []string{ch.Secret, "native-live", "native-saved", "native-job", "native-earlier", "native-earlier-job"}
	leak := strings.Join(hidden, " ")
	c.Source = &historySource{
		active: session.ActiveHistory{Chat: "chat", NativeID: "native-live", History: session.History{
			ID: "now", NativeID: "native-saved",
			Renewal: &session.Renewal{Previous: "before", Entries: 2},
			Entries: []session.Entry{said(session.RoleUser, "current "+leak), {Role: session.RoleSubagent, JobID: "j1"}},
			Jobs:    []session.Job{{ID: "j1", Harness: "claude", Model: "candidate", Native: "native-job", Task: "task " + leak, State: session.StateFailed, Error: "raw-job-error", Result: "raw-job-result"}},
		}},
		saved: map[string]session.History{"before": {
			ID: "before", NativeID: "native-earlier",
			Renewal: &session.Renewal{Previous: "missing"},
			Entries: []session.Entry{said(session.RoleUser, "earlier "+leak), said(session.RoleOrchestrator, leak)},
			Jobs:    []session.Job{{ID: "j0", Native: "native-earlier-job"}},
		}},
	}

	for _, unauthorized := range []Channel{{ch.Endpoint, other.Secret}, {ch.Endpoint, "wrong"}} {
		var page session.HistoryPage
		err := unauthorized.call(t.Context(), "session_history", session.HistoryRequest{}, &page)
		if err == nil || err.Error() != "session_history: invalid session" || page.Exchanges != nil {
			t.Fatal(page, err)
		}
	}

	page, text := readHistory(t, conn, session.HistoryRequest{})
	for _, value := range append(slices.Clone(hidden), "raw-job", "raw-load-error") {
		if strings.Contains(text, value) {
			t.Fatalf("leaked %q: %s", value, text)
		}
	}
	if len(page.Exchanges) != 2 || len(page.Notes) != 1 || !strings.Contains(text, "[redacted]") {
		t.Fatal(text)
	}
	for _, value := range hidden {
		if found, text := readHistory(t, conn, session.HistoryRequest{Query: value}); len(found.Exchanges) != 0 {
			t.Fatalf("search confirmed a hidden value: %s", text)
		}
	}

	rejectedHistory(t, conn, session.HistoryRequest{Cursor: "native-live"}, session.ErrHistoryCursor)
	err := ch.call(t.Context(), "session_history", map[string]int{"query": 7}, &session.HistoryPage{})
	if err == nil || err.Error() != "session_history: "+session.ErrHistoryUnavailable.Error() {
		t.Fatal(err)
	}
}

func TestSessionHistoryOverMCPScopesCursors(t *testing.T) {
	c, ch := startChannel(t)
	conn := dial(t, ch)
	long := func(label string) string { return label + " shared " + strings.Repeat("x", 7000) }
	first := session.History{ID: "first", Entries: []session.Entry{
		said(session.RoleUser, long("first-old")),
		said(session.RoleUser, long("first-new")),
		said(session.RoleUser, long("after-cutoff")),
	}}
	second := session.History{ID: "second", Entries: []session.Entry{
		said(session.RoleUser, long("second-old")),
		said(session.RoleUser, long("second-new")),
	}}
	renewed := session.History{
		ID: "renewed", Renewal: &session.Renewal{Previous: "first", Entries: 2},
		Entries: []session.Entry{said(session.RoleUser, long("renewed"))},
	}
	source := &historySource{
		active: session.ActiveHistory{Chat: "renewed", History: renewed},
		saved:  map[string]session.History{"first": first, "second": second},
	}
	c.Source = source

	page, _ := readHistory(t, conn, session.HistoryRequest{Query: "shared"})
	cursor := page.NextCursor
	if cursor == "" {
		t.Fatal(page)
	}
	rejected := func(request session.HistoryRequest) {
		t.Helper()
		rejectedHistory(t, conn, request, session.ErrHistoryCursor)
	}
	for _, query := range []string{"", "other", "Shared"} {
		rejected(session.HistoryRequest{Query: query, Cursor: cursor})
	}

	payload, mac, _ := strings.Cut(cursor, ".")
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []map[string]int{{"Chat": 1, "Start": 2}, {"Boundary": 3}, {"Offset": 1}} {
		var position map[string]int
		if err := json.Unmarshal(raw, &position); err != nil {
			t.Fatal(err)
		}
		for field, value := range change {
			position[field] = value
		}
		altered, err := json.Marshal(position)
		if err != nil {
			t.Fatal(err)
		}
		rejected(session.HistoryRequest{Query: "shared", Cursor: base64.RawURLEncoding.EncodeToString(altered) + "." + mac})
	}
	rejected(session.HistoryRequest{Query: "shared", Cursor: payload + "." + strings.Repeat("A", len(mac))})

	source.active = session.ActiveHistory{Chat: "second", History: second}
	rejected(session.HistoryRequest{Query: "shared", Cursor: cursor})
	foreign, _ := readHistory(t, conn, session.HistoryRequest{Query: "shared"})
	source.active = session.ActiveHistory{Chat: "renewed", History: renewed}
	rejected(session.HistoryRequest{Query: "shared", Cursor: foreign.NextCursor})

	extended := renewed
	extended.Renewal = &session.Renewal{Previous: "first", Entries: 3}
	source.active.History = extended
	rejected(session.HistoryRequest{Query: "shared", Cursor: cursor})
	source.active.History = renewed

	var seen []string
	request := session.HistoryRequest{}
	for range 10 {
		page, _ := readHistory(t, conn, request)
		var labels []string
		for _, exchange := range page.Exchanges {
			for _, message := range exchange.Messages {
				label, _, _ := strings.Cut(message.Text, " ")
				labels = append(labels, label)
			}
		}
		seen = append(labels, seen...)
		if request.Cursor = page.NextCursor; request.Cursor == "" {
			break
		}
		source.active.History.Entries = append(slices.Clone(source.active.History.Entries), said(session.RoleUser, "appended"))
	}
	if want := []string{"first-old", "first-new", "renewed"}; !slices.Equal(seen, want) {
		t.Fatalf("seen = %v, want %v", seen, want)
	}
}

func TestSessionHistoryOverMCPTextBudget(t *testing.T) {
	const sample = "say \"hi\" \\ path\nline\t<a&b> é 漢 🙂 \u2028 "
	for name, renewal := range map[string]*session.Renewal{"plain": nil, "with note": {Previous: "missing"}} {
		t.Run(name, func(t *testing.T) {
			c, ch := startChannel(t)
			conn := dial(t, ch)
			source := &historySource{}
			c.Source = source
			read := func(message string) (pages []session.HistoryPage, sizes []int) {
				t.Helper()
				source.active = session.ActiveHistory{Chat: "chat", History: session.History{
					ID: "now", Renewal: renewal, Entries: []session.Entry{said(session.RoleUser, message)},
				}}
				var request session.HistoryRequest
				var rebuilt strings.Builder
				for range 100 {
					page, text := readHistory(t, conn, request)
					pages, sizes = append(pages, page), append(sizes, utf8.RuneCountInString(text))
					if len(page.Exchanges) != 1 || len(page.Exchanges[0].Messages) != 1 || (len(page.Notes) == 1) != (renewal != nil) {
						t.Fatal(text)
					}
					rebuilt.WriteString(page.Exchanges[0].Messages[0].Text)
					if request.Cursor = page.NextCursor; request.Cursor == "" {
						break
					}
				}
				if rebuilt.String() != message || request.Cursor != "" {
					t.Fatalf("rebuilt %d of %d bytes", rebuilt.Len(), len(message))
				}
				for _, page := range pages {
					if page.Exchanges[0].Partial != (len(pages) > 1) {
						t.Fatal("wrong partial marker")
					}
				}
				return pages, sizes
			}

			base := strings.Repeat(sample, 100)
			_, sizes := read(base)
			exact := base + strings.Repeat("a", 12000-sizes[0])
			if pages, sizes := read(exact); len(pages) != 1 || sizes[0] != 12000 {
				t.Fatalf("exact fit: pages = %d, sizes = %v", len(pages), sizes)
			}
			if pages, _ := read(exact + "a"); len(pages) != 2 {
				t.Fatalf("one over: pages = %d", len(pages))
			}
			if pages, _ := read(strings.Repeat(sample, 1000)); len(pages) < 3 {
				t.Fatalf("oversized: pages = %d", len(pages))
			}
		})
	}
}

type runHooks func(context.Context, session.Job, string) (string, string, error)

func (runHooks) Prepare(context.Context, []session.Job) (session.BatchPlan, error) {
	return session.BatchPlan{}, nil
}

func (h runHooks) Run(ctx context.Context, _ session.BatchPlan, job session.Job, task string) (string, string, error) {
	return h(ctx, job, task)
}

func (runHooks) Integrate(context.Context, session.BatchPlan, []session.Job) (session.BatchOutcome, error) {
	return session.BatchOutcome{}, nil
}

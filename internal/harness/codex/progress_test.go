package codex

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
)

func TestContextUsageIgnoresAnEmptyThreadID(t *testing.T) {
	c := &agent{}
	for _, params := range []string{`{"tokenUsage":{"last":{"totalTokens":10}}}`, `{"threadId":"","tokenUsage":{"last":{"totalTokens":10}}}`} {
		c.track(rpcMessage{Method: "thread/tokenUsage/updated", Params: json.RawMessage(params)})
		if got := c.Context(); got != (harness.ContextUsage{}) {
			t.Fatalf("context after %s = %+v", params, got)
		}
	}
}

func TestContextUsageFromTokenNotifications(t *testing.T) {
	c := &agent{threadID: "thread-1"}
	for _, step := range []struct {
		params string
		want   harness.ContextUsage
	}{
		{`{"threadId":"thread-1","tokenUsage":{"last":{"totalTokens":10},"modelContextWindow":100}}`, harness.ContextUsage{Used: 10, Window: 100}},
		{`{"threadId":"other","tokenUsage":{"last":{"totalTokens":90},"modelContextWindow":100}}`, harness.ContextUsage{Used: 10, Window: 100}},
		{`{"threadId":"thread-1","tokenUsage":{"last":{"totalTokens":"many"}}}`, harness.ContextUsage{Used: 10, Window: 100}},
		{`{"threadId":"thread-1"}`, harness.ContextUsage{Used: 10, Window: 100}},
		{`{"threadId":"thread-1","tokenUsage":{"last":{"totalTokens":20},"modelContextWindow":null}}`, harness.ContextUsage{Used: 20}},
	} {
		c.track(rpcMessage{Method: "thread/tokenUsage/updated", Params: json.RawMessage(step.params)})
		if got := c.Context(); got != step.want {
			t.Fatalf("context after %s = %+v, want %+v", step.params, got, step.want)
		}
	}
}

func TestActivityEvidenceFromItems(t *testing.T) {
	root := t.TempDir()
	file := filepath.ToSlash(filepath.Join(root, "a.go"))
	for _, step := range []struct {
		item   string
		action harness.Action
		paths  []string
	}{
		{`{"id":"x","type":"fileChange","changes":[{"path":"` + file + `","kind":{"type":"update","move_path":"b.go"},"diff":"private"}]}`, harness.ActionEdit, []string{"a.go", "b.go"}},
		{`{"id":"x","type":"commandExecution","command":"echo secret","commandActions":[{"type":"read","command":"cat a.go","name":"a.go","path":"` + file + `"},{"type":"search","command":"rg q","query":"q","path":"src"},{"type":"unknown","command":"x"}]}`, harness.ActionCommand, []string{"a.go"}},
		{`{"id":"x","type":"webSearch","query":"private query"}`, harness.ActionWeb, nil},
		{`{"id":"x","type":"mcpToolCall","server":"s","tool":"t","arguments":{"path":"a.go"}}`, harness.ActionTool, nil},
	} {
		var got []harness.ActivityEvent
		c := &agent{threadID: "t", progress: harness.NewTracker(harness.Options{GrantRoot: root, WorkDir: root, Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) { got = append(got, e) }}})}
		for _, method := range []string{"item/started", "item/completed"} {
			c.track(rpcMessage{Method: method, Params: json.RawMessage(`{"threadId":"t","item":` + step.item + `}`)})
		}
		if len(got) != 2 || !got[1].Done {
			t.Fatalf("events = %+v", got)
		}
		for _, activity := range got {
			if activity.Action != step.action || !reflect.DeepEqual(activity.Paths, step.paths) {
				t.Errorf("%s evidence = %q %q, want %q %q", step.item, activity.Action, activity.Paths, step.action, step.paths)
			}
		}
	}
}

func TestWebActivityLabels(t *testing.T) {
	for _, step := range []struct {
		name, started, completed, first, last string
	}{
		{"search query", `"query":""`, `"query":"go 1.26","action":{"type":"search","query":"ignored"}`, "Web search", "Web search: go 1.26"},
		{"action query", `"query":"","action":null`, `"query":"","action":{"type":"search","query":"go docs","queries":null}`, "Web search", "Web search: go docs"},
		{"action queries", `"query":""`, `"action":{"type":"search","queries":["a","b"]}`, "Web search", "Web search: a, b"},
		{"open page", `"query":""`, `"query":"https://go.dev","action":{"type":"openPage","url":"https://go.dev"}`, "Web search", "Web fetch: https://go.dev"},
		{"find in page", `"query":""`, `"action":{"type":"findInPage","pattern":"iter","url":"https://go.dev"}`, "Web search", "Find in page: iter (https://go.dev)"},
		{"find pattern", `"query":""`, `"action":{"type":"findInPage","pattern":"iter","url":null}`, "Web search", "Find in page: iter"},
		{"find url", `"query":""`, `"action":{"type":"findInPage","url":"https://go.dev"}`, "Web search", "Find in page: https://go.dev"},
		{"other", `"query":""`, `"query":"","action":{"type":"other"}`, "Web search", "Web search"},
		{"keeps started detail", `"query":"early"`, `"query":""`, "Web search: early", "Web search: early"},
		{"secret", `"query":""`, `"action":{"type":"openPage","url":"https://go.dev/?key=hidden"}`, "Web search", "Web fetch: https://go.dev/?key=[redacted]"},
	} {
		t.Run(step.name, func(t *testing.T) {
			root := t.TempDir()
			var got []harness.ActivityEvent
			c := &agent{threadID: "t", progress: harness.NewTracker(harness.Options{Secret: "hidden", GrantRoot: root, WorkDir: root, Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) { got = append(got, e) }}})}
			for _, event := range []struct{ method, fields string }{{"item/started", step.started}, {"item/completed", step.completed}} {
				c.track(rpcMessage{Method: event.method, Params: json.RawMessage(`{"threadId":"t","item":{"id":"x","type":"webSearch",` + event.fields + `}}`)})
			}
			want := []harness.ActivityEvent{
				{ID: "x", Label: step.first, Action: harness.ActionWeb},
				{ID: "x", Label: step.last, Action: harness.ActionWeb, Done: true},
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("events = %+v, want %+v", got, want)
			}
		})
	}
}

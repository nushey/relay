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

package codex

import (
	"encoding/json"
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

func TestWebSearchTakesItsQueryOnCompletion(t *testing.T) {
	for item, want := range map[string]string{
		`"query":"bubble tea v2"`: "Web search: bubble tea v2",
		`"query":"","action":{"type":"search","queries":["one","two"]}`:   "Web search: one, two",
		`"query":"","action":{"type":"open_page","url":"https://e.test"}`: "Web search: https://e.test",
		`"query":"","action":null`:                                        "Web search:",
	} {
		var events []harness.ActivityEvent
		options := harness.Options{Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) { events = append(events, e) }}}
		c := &agent{threadID: "t", progress: harness.NewTracker(options)}
		c.track(rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"t","item":{"id":"w","type":"webSearch","query":""}}`)})
		c.track(rpcMessage{Method: "item/completed", Params: json.RawMessage(`{"threadId":"t","item":{"id":"w","type":"webSearch",` + item + `}}`)})
		if wants := []harness.ActivityEvent{{ID: "w", Label: "Web search:"}, {ID: "w", Label: want, Done: true}}; !reflect.DeepEqual(events, wants) {
			t.Fatalf("events for %s = %+v, want %+v", item, events, wants)
		}
	}
}

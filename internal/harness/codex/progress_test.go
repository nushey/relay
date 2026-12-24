package codex

import (
	"encoding/json"
	"testing"

	"github.com/nushey/relay/internal/harness"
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

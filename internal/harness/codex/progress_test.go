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

func TestItemsBecomeSteps(t *testing.T) {
	step := func(kind harness.StepKind, detail string, files ...string) harness.Step {
		return harness.Step{Kind: kind, Detail: detail, Files: files}
	}
	for _, tc := range []struct {
		started, completed string
		start, end         harness.Step
		failure            string
	}{
		{`"type":"commandExecution","command":"bash -lc 'go vet'","commandActions":[{"type":"unknown","command":"go vet"}]`, `"status":"failed","exitCode":2`,
			step(harness.StepRun, "go vet"), step(harness.StepRun, "go vet"), "exit 2"},
		{`"type":"commandExecution","command":"cat a.go","commandActions":[{"type":"read","command":"cat a.go","path":"a.go"}]`, `"status":"completed","exitCode":0`,
			step(harness.StepRead, "a.go", "a.go"), step(harness.StepRead, "a.go", "a.go"), ""},
		{`"type":"commandExecution","command":"rg view","commandActions":[{"type":"search","command":"rg view","query":"view","path":null}]`, `"status":"failed","exitCode":1`,
			step(harness.StepSearch, "view"), step(harness.StepSearch, "view"), ""},
		{`"type":"commandExecution","command":"rm a"`, `"status":"declined","exitCode":null`,
			step(harness.StepRun, "rm a"), step(harness.StepRun, "rm a"), "denied"},
		{`"type":"fileChange","changes":[{"path":"a.go","kind":{"type":"update","move_path":"b.go"}}]`, `"status":"failed"`,
			step(harness.StepEdit, "a.go, b.go", "a.go", "b.go"), step(harness.StepEdit, "a.go, b.go", "a.go", "b.go"), "failed"},
		{`"type":"mcpToolCall","server":"docs","tool":"find"`, `"status":"completed"`,
			step(harness.StepMCP, "docs/find"), step(harness.StepMCP, "docs/find"), ""},
		{`"type":"webSearch","query":""`, `"query":"bubble tea v2"`,
			step(harness.StepWeb, ""), step(harness.StepWeb, "bubble tea v2"), ""},
		{`"type":"webSearch","query":""`, `"action":{"type":"search","queries":["one","two"]}`,
			step(harness.StepWeb, ""), step(harness.StepWeb, "one, two"), ""},
		{`"type":"webSearch","query":""`, `"action":{"type":"openPage","url":"https://e.test"}`,
			step(harness.StepWeb, ""), step(harness.StepWeb, "https://e.test"), ""},
		{`"type":"webSearch","query":""`, `"action":null`,
			step(harness.StepWeb, ""), step(harness.StepWeb, ""), ""},
	} {
		var events []harness.ActivityEvent
		options := harness.Options{Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) { events = append(events, e) }}}
		c := &agent{threadID: "t", progress: harness.NewTracker(options)}
		c.track(rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"t","item":{"id":"i",` + tc.started + `}}`)})
		c.track(rpcMessage{Method: "item/completed", Params: json.RawMessage(`{"threadId":"t","item":{"id":"i",` + tc.started + `,` + tc.completed + `}}`)})
		if wants := []harness.ActivityEvent{{ID: "i", Step: tc.start}, {ID: "i", Step: tc.end, Failure: tc.failure, Done: true}}; !reflect.DeepEqual(events, wants) {
			t.Fatalf("events for %s = %+v, want %+v", tc.started, events, wants)
		}
	}
}

package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/testkit"
)

func TestSurvivingChild(t *testing.T) { testkit.SurvivingChild() }

type testHost struct {
	approve  func(Permission) bool
	ask      func([]Question) (map[string][]string, bool)
	notify   func(string)
	progress func(string)
	activity func(ActivityEvent)
}

func (h testHost) Approve(p Permission) bool { return h.approve != nil && h.approve(p) }

func (h testHost) Ask(questions []Question) (map[string][]string, bool) {
	if h.ask == nil {
		return nil, false
	}
	return h.ask(questions)
}

func (h testHost) Notify(message string) {
	if h.notify != nil {
		h.notify(message)
	}
}

func (h testHost) Progress(tool string) {
	if h.progress != nil {
		h.progress(tool)
	}
}

func (h testHost) Activity(e ActivityEvent) {
	if h.activity != nil {
		h.activity(e)
	}
}

type fakeProvider struct {
	Provider
	name     string
	discover func(context.Context) (Models, error)
	usage    func(context.Context) ProviderUsage
}

func (p fakeProvider) Name() string { return p.name }

func (p fakeProvider) Discover(ctx context.Context) (Models, error) { return p.discover(ctx) }

func (p fakeProvider) Usage(ctx context.Context) ProviderUsage { return p.usage(ctx) }

func answerClaude(t *testing.T, options Options, request string) string {
	t.Helper()
	var out strings.Builder
	if err := claudePermission(json.NewEncoder(&out), claudeFrame{RequestID: "r1", Request: json.RawMessage(request)}, options, ""); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func encodeReply(t *testing.T, reply map[string]any) string {
	t.Helper()
	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func answerCodex(t *testing.T, options Options, method, params string) string {
	t.Helper()
	c := &Codex{options: options}
	reply, err := c.reply(codexMessage{ID: json.RawMessage(`1`), Method: method, Params: json.RawMessage(params)})
	if err != nil {
		t.Fatal(err)
	}
	return encodeReply(t, reply)
}

func answerAgy(t *testing.T, options Options, params string) string {
	t.Helper()
	a := &Agy{id: "s", options: options}
	return encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`1`), Method: "session/request_permission", Params: json.RawMessage(params)}))
}

func TestMissingHost(t *testing.T) {
	for name, reply := range map[string]struct{ got, want string }{
		"claude question": {
			answerClaude(t, Options{}, `{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which?"}]}}`),
			`The user cancelled the question.`,
		},
		"claude elicitation": {
			answerClaude(t, Options{}, `{"subtype":"elicitation","mcp_server_name":"docs","message":"Sign in"}`),
			`"action":"cancel"`,
		},
		"codex question": {
			answerCodex(t, Options{}, "item/tool/requestUserInput", `{"questions":[{"id":"q","question":"Which?"}]}`),
			`The user cancelled the request`,
		},
		"codex elicitation": {
			answerCodex(t, Options{}, "mcpServer/elicitation/request", `{"serverName":"docs","message":"Sign in"}`),
			`"action":"cancel"`,
		},
	} {
		if !strings.Contains(reply.got, reply.want) {
			t.Errorf("%s = %s, want %s", name, reply.got, reply.want)
		}
	}
	var progress tracker
	progress.start("t1", "go test")
	progress.finish("t1")
}

func TestApprovals(t *testing.T) {
	codex := func(method, params string) func(*testing.T, Options) string {
		return func(t *testing.T, options Options) string { return answerCodex(t, options, method, params) }
	}
	for _, test := range []struct {
		name, allow, deny string
		answer            func(*testing.T, Options) string
	}{
		{"claude", `"behavior":"allow"`, `"behavior":"deny"`, func(t *testing.T, options Options) string {
			return answerClaude(t, options, `{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"echo hidden"}}`)
		}},
		{"codex command", `"decision":"accept"`, `"decision":"decline"`,
			codex("item/commandExecution/requestApproval", `{"command":"echo hidden"}`)},
		{"codex file change", `"decision":"accept"`, `"decision":"decline"`,
			codex("item/fileChange/requestApproval", `{"reason":"hidden"}`)},
		{"codex permissions", `"permissions":{"network":true}`, `"permissions":{}`,
			codex("item/permissions/requestApproval", `{"permissions":{"network":true},"reason":"hidden"}`)},
		{"codex MCP tool", `"action":"accept"`, `"action":"decline"`,
			codex("mcpServer/elicitation/request", `{"serverName":"docs","_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"publish","tool_params":{"key":"hidden"}}}`)},
		{"agy", `"optionId":"yes"`, `"optionId":"no"`, func(t *testing.T, options Options) string {
			return answerAgy(t, options, `{"sessionId":"s","toolCall":{"kind":"execute","rawInput":{"CommandLine":"echo hidden"}},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if reply := test.answer(t, Options{Secret: "hidden"}); !strings.Contains(reply, test.deny) {
				t.Fatalf("reply without a host = %s", reply)
			}
			var asked []Permission
			host := testHost{approve: func(p Permission) bool { asked = append(asked, p); return true }}
			if reply := test.answer(t, Options{Secret: "hidden", Host: host}); !strings.Contains(reply, test.allow) {
				t.Fatalf("approved reply = %s", reply)
			}
			if len(asked) != 1 || strings.Contains(asked[0].Action+asked[0].Detail, "hidden") || !strings.Contains(asked[0].Detail, "[redacted]") {
				t.Fatalf("permissions = %+v", asked)
			}
		})
	}
}

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
)

func TestCodexRequestsAreReadable(t *testing.T) {
	const edit = "item/fileChange/requestApproval"
	const command = "item/commandExecution/requestApproval"
	c := &agent{threadID: "thread-1"}
	c.track(rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread-1","item":{"id":"e1","type":"fileChange","changes":[{"path":"/p/a.go","kind":{"type":"update","move_path":"/p/b.go"}}]}}`)})
	for _, test := range []struct {
		method, params string
		want           harness.Permission
	}{
		{edit, `{"itemId":"e1"}`, harness.Permission{Action: "edit files", Detail: "/p/a.go\n/p/b.go", Paths: []string{"/p/a.go", "/p/b.go"}}},
		{edit, `{"itemId":"e1","grantRoot":"/p"}`, harness.Permission{Action: "edit files", Detail: "/p/a.go\n/p/b.go\nAlso allows later writes under /p"}},
		{edit, `{"itemId":"e2"}`, harness.Permission{Action: "use the tool " + edit, Detail: "{\n  \"itemId\": \"e2\"\n}"}},
		{command, `{"itemId":"c1","kind":"command","command":"pwsh -Command 'go test'","cwd":"/p","commandActions":[{"type":"unknown","command":"go test"}]}`,
			harness.Permission{Action: "run a command", Detail: "go test", Grant: "Codex\x00/p\x00pwsh -Command 'go test'"}},
		{command, `{"command":"rm x","commandActions":[{"type":"unknown","command":"go test"}],"approvalId":"retry"}`, harness.Permission{Action: "run a command", Detail: "rm x"}},
		{command, `{"command":"curl x","networkApprovalContext":{"host":"example.com"}}`, harness.Permission{Action: "access the network", Detail: "example.com\ncurl x"}},
		{command, `{"kind":"writeStdin","command":"y"}`, harness.Permission{Action: "use the tool " + command, Detail: "{\n  \"kind\": \"writeStdin\",\n  \"command\": \"y\"\n}"}},
	} {
		if got, err := c.permission(rpcMessage{Method: test.method, Params: json.RawMessage(test.params)}); err != nil || !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s = %+v, %v", test.params, got, err)
		}
	}
	for allow, want := range map[bool]string{
		true:  `{"id":1,"result":{"_meta":null,"action":"accept","content":{}}}`,
		false: `{"id":1,"result":{"_meta":null,"action":"decline","content":null}}`,
	} {
		var asked harness.Permission
		options := harness.Options{Host: harnesstest.Host{OnApprove: func(p harness.Permission) bool { asked = p; return allow }}}
		got := sent(t, options, `{"id":1,"method":"mcpServer/elicitation/request","params":{"serverName":"relay_x","message":"Allow?","_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"delegate","tool_params":{"task":"x"}}}}`)
		if got != want+"\n" || asked.Action != "use the tool relay_x/delegate" || !strings.Contains(asked.Detail, `"task": "x"`) || asked.Grant != "" {
			t.Fatalf("reply = %q, permission = %+v", got, asked)
		}
	}
}

func TestCodexReadOnly(t *testing.T) {
	for mode, policy := range map[harness.Mode]string{
		harness.ModeAsk:  "untrusted user read-only",
		harness.ModeAuto: "never user read-only",
		harness.ModeYolo: "never user read-only",
	} {
		c, err := openTest(t, "policy:"+policy, harness.Options{Mode: mode, ReadOnly: true, WorkDir: t.TempDir()})
		if err != nil {
			t.Fatal(mode, err)
		}
		c.Close()
	}

	var asked []harness.Permission
	options := harness.Options{ReadOnly: true, GrantRoot: "/repo", Host: harnesstest.Host{OnApprove: func(p harness.Permission) bool {
		asked = append(asked, p)
		return true
	}}}
	replies := sent(t, options,
		`{"id":1,"method":"item/fileChange/requestApproval","params":{"itemId":"e1"}}`,
		`{"id":1,"method":"item/permissions/requestApproval","params":{"permissions":{"fileSystem":{"write":["/repo"]}}}}`,
		`{"id":1,"method":"item/commandExecution/requestApproval","params":{"command":"go test","cwd":"/repo/pkg"}}`,
	)
	want := `{"id":1,"result":{"decision":"decline"}}` + "\n" +
		`{"id":1,"result":{"permissions":{},"scope":"turn"}}` + "\n" +
		`{"id":1,"result":{"decision":"accept"}}` + "\n"
	if replies != want || len(asked) != 1 || asked[0].Grant != "Codex\x00pkg\x00go test" {
		t.Fatalf("replies = %q, asked = %+v", replies, asked)
	}
}

func answer(t *testing.T, options harness.Options, method, params string) string {
	t.Helper()
	return sent(t, options, fmt.Sprintf(`{"id":1,"method":%q,"params":%s}`, method, params))
}

func TestMissingHost(t *testing.T) {
	for name, test := range map[string]struct{ method, params, want string }{
		"question": {
			"item/tool/requestUserInput", `{"questions":[{"id":"q","question":"Which?"}]}`,
			`The user cancelled the request`,
		},
		"elicitation": {
			"mcpServer/elicitation/request", `{"serverName":"docs","message":"Sign in"}`,
			`"action":"cancel"`,
		},
	} {
		if got := answer(t, harness.Options{}, test.method, test.params); !strings.Contains(got, test.want) {
			t.Errorf("%s = %s, want %s", name, got, test.want)
		}
	}
}

func TestApprovals(t *testing.T) {
	for _, test := range []struct{ name, allow, deny, method, params string }{
		{"command", `"decision":"accept"`, `"decision":"decline"`,
			"item/commandExecution/requestApproval", `{"command":"echo hidden"}`},
		{"file change", `"decision":"accept"`, `"decision":"decline"`,
			"item/fileChange/requestApproval", `{"reason":"hidden"}`},
		{"permissions", `"permissions":{"network":true}`, `"permissions":{}`,
			"item/permissions/requestApproval", `{"permissions":{"network":true},"reason":"hidden"}`},
		{"MCP tool", `"action":"accept"`, `"action":"decline"`,
			"mcpServer/elicitation/request", `{"serverName":"docs","_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"publish","tool_params":{"key":"hidden"}}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			harnesstest.CheckApproval(t, test.allow, test.deny, func(t *testing.T, options harness.Options) string {
				return answer(t, options, test.method, test.params)
			})
		})
	}
}

func TestReplyRejectsUnreadableRequests(t *testing.T) {
	for method, want := range map[string]string{
		"item/commandExecution/requestApproval": "decode Codex approval request",
		"item/permissions/requestApproval":      "decode Codex permissions request",
		"item/tool/requestUserInput":            "decode Codex user input request",
		"mcpServer/elicitation/request":         "decode Codex elicitation request",
	} {
		c := &agent{}
		reply, err := c.reply(rpcMessage{ID: json.RawMessage(`1`), Method: method, Params: json.RawMessage(`[]`)})
		if reply != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, %v", method, reply, err)
		}
	}
	got, want := answer(t, harness.Options{}, "item/unknown", `{}`), `{"error":{"code":-32601,"message":"Unsupported Codex server request"},"id":1}`+"\n"
	if got != want {
		t.Errorf("unsupported request = %s, want %s", got, want)
	}
}

func TestCodexAnswersMalformedRequests(t *testing.T) {
	c, err := openTest(t, "malformed", harness.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, input := range []string{"delegate", "read result"} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		answer, err := c.Turn(ctx, input)
		cancel()
		if err != nil || answer != "answer to "+input {
			t.Fatalf("Turn(%q) = %q, %v", input, answer, err)
		}
	}
}

func TestCodexRedactsQuestionChoices(t *testing.T) {
	var asked []harness.Question
	options := harness.Options{Secret: "hidden", Host: harnesstest.Host{OnAsk: func(questions []harness.Question) (map[string][]string, bool) {
		asked = questions
		return map[string][]string{"q": {questions[0].Choices[0].Label}}, true
	}}}
	got := answer(t, options, "item/tool/requestUserInput", `{"questions":[{"id":"q","header":"hidden","question":"Use hidden?","options":[{"label":"Use hidden","description":"Sends hidden"}]}]}`)
	want := []harness.Question{{ID: "q", Header: "[redacted]", Text: "Use [redacted]?", Choices: []harness.Choice{{Label: "Use [redacted]", Description: "Sends [redacted]"}}}}
	if !reflect.DeepEqual(asked, want) {
		t.Errorf("questions = %+v", asked)
	}
	if reply := `{"id":1,"result":{"answers":{"q":{"answers":["Use hidden"]}}}}` + "\n"; got != reply {
		t.Errorf("reply = %s", got)
	}
}

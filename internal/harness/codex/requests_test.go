package codex

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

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
		c := &agent{options: harness.Options{Host: harnesstest.Host{OnApprove: func(p harness.Permission) bool { asked = p; return allow }}}}
		reply, err := c.reply(rpcMessage{ID: json.RawMessage(`1`), Method: "mcpServer/elicitation/request", Params: json.RawMessage(`{"serverName":"relay_x","message":"Allow?","_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"delegate","tool_params":{"task":"x"}}}`)})
		if got := encodeReply(t, reply); err != nil || got != want || asked.Action != "use the tool relay_x/delegate" || !strings.Contains(asked.Detail, `"task": "x"`) || asked.Grant != "" {
			t.Fatalf("reply = %s, permission = %+v, %v", got, asked, err)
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

	var replies []string
	var asked []harness.Permission
	c := &agent{options: harness.Options{ReadOnly: true, GrantRoot: "/repo", Host: harnesstest.Host{OnApprove: func(p harness.Permission) bool {
		asked = append(asked, p)
		return true
	}}}}
	for _, request := range []struct{ method, params string }{
		{"item/fileChange/requestApproval", `{"itemId":"e1"}`},
		{"item/permissions/requestApproval", `{"permissions":{"fileSystem":{"write":["/repo"]}}}`},
		{"item/commandExecution/requestApproval", `{"command":"go test","cwd":"/repo/pkg"}`},
	} {
		reply, err := c.reply(rpcMessage{ID: json.RawMessage(`1`), Method: request.method, Params: json.RawMessage(request.params)})
		if err != nil {
			t.Fatal(err)
		}
		replies = append(replies, encodeReply(t, reply))
	}
	want := []string{
		`{"id":1,"result":{"decision":"decline"}}`,
		`{"id":1,"result":{"permissions":{},"scope":"turn"}}`,
		`{"id":1,"result":{"decision":"accept"}}`,
	}
	if !reflect.DeepEqual(replies, want) || len(asked) != 1 || asked[0].Grant != "Codex\x00pkg\x00go test" {
		t.Fatalf("replies = %s, asked = %+v", replies, asked)
	}
}

func answer(t *testing.T, options harness.Options, method, params string) string {
	t.Helper()
	c := &agent{options: options}
	reply, err := c.reply(rpcMessage{ID: json.RawMessage(`1`), Method: method, Params: json.RawMessage(params)})
	if err != nil {
		t.Fatal(err)
	}
	return encodeReply(t, reply)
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
	got, want := answer(t, harness.Options{}, "item/unknown", `{}`), `{"error":{"code":-32601,"message":"Unsupported Codex server request"},"id":1}`
	if got != want {
		t.Errorf("unsupported request = %s, want %s", got, want)
	}
}

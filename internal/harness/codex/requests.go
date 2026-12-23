package codex

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nushey/relay/internal/harness"
)

func (c *agent) reply(message rpcMessage) (map[string]any, error) {
	reply := map[string]any{"id": message.ID}
	var err error
	switch message.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		reply["result"], err = c.decideApproval(message)
	case "item/permissions/requestApproval":
		reply["result"], err = c.grantPermissions(message.Params)
	case "item/tool/requestUserInput":
		var answers map[string]any
		if answers, err = c.answerQuestions(message.Params); answers == nil {
			reply["error"] = rpcError{Code: -32800, Message: "The user cancelled the request"}
		} else {
			reply["result"] = answers
		}
	case "mcpServer/elicitation/request":
		reply["result"], err = c.answerElicitation(message.Params)
	default:
		reply["error"] = rpcError{Code: -32601, Message: "Unsupported Codex server request"}
	}
	if err != nil {
		return nil, err
	}
	return reply, nil
}

func (c *agent) decideApproval(message rpcMessage) (map[string]string, error) {
	request, err := c.permission(message)
	if err != nil {
		return nil, err
	}
	decision := "decline"
	writes := c.options.ReadOnly && message.Method == "item/fileChange/requestApproval"
	if !writes && c.options.Approve(request) {
		decision = "accept"
	}
	return map[string]string{"decision": decision}, nil
}

func (c *agent) grantPermissions(params json.RawMessage) (map[string]any, error) {
	var request struct {
		Permissions json.RawMessage `json:"permissions"`
		Reason      string          `json:"reason"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, fmt.Errorf("decode Codex permissions request: %w", err)
	}
	var scopes map[string]json.RawMessage
	_ = json.Unmarshal(request.Permissions, &scopes)
	writes := c.options.ReadOnly && scopes["fileSystem"] != nil && string(scopes["fileSystem"]) != "null"
	granted := json.RawMessage(`{}`)
	if !writes && len(request.Permissions) > 0 && c.options.Approve(harness.Permission{
		Action: "get additional permissions for this turn",
		Detail: withReason(harness.ToolPermission("", request.Permissions).Detail, request.Reason),
	}) {
		granted = request.Permissions
	}
	return map[string]any{"permissions": granted, "scope": "turn"}, nil
}

func (c *agent) answerQuestions(params json.RawMessage) (map[string]any, error) {
	var request struct {
		Questions []struct {
			ID       string           `json:"id"`
			Header   string           `json:"header"`
			Question string           `json:"question"`
			IsOther  bool             `json:"isOther"`
			IsSecret bool             `json:"isSecret"`
			Options  []harness.Choice `json:"options"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, fmt.Errorf("decode Codex user input request: %w", err)
	}
	questions := make([]harness.Question, len(request.Questions))
	for i, q := range request.Questions {
		questions[i] = harness.Question{ID: q.ID, Header: c.options.Redact(q.Header), Text: c.options.Redact(q.Question), Choices: q.Options, Other: q.IsOther, Secret: q.IsSecret}
	}
	var answers map[string][]string
	ok := false
	if len(questions) > 0 {
		answers, ok = c.options.Ask(questions)
	}
	if !ok {
		return nil, nil
	}
	result := make(map[string]any, len(questions))
	for _, q := range questions {
		result[q.ID] = map[string][]string{"answers": append([]string{}, answers[q.ID]...)}
	}
	return map[string]any{"answers": result}, nil
}

func (c *agent) answerElicitation(params json.RawMessage) (map[string]any, error) {
	var request struct {
		ServerName string `json:"serverName"`
		Message    string `json:"message"`
		Meta       struct {
			Kind  string          `json:"codex_approval_kind"`
			Tool  string          `json:"tool_name"`
			Input json.RawMessage `json:"tool_params"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, fmt.Errorf("decode Codex elicitation request: %w", err)
	}
	if request.Meta.Kind == "mcp_tool_call" {
		tool := strings.Trim(request.ServerName+"/"+request.Meta.Tool, "/")
		result := map[string]any{"action": "decline", "content": nil, "_meta": nil}
		if c.options.Approve(harness.ToolPermission(tool, request.Meta.Input)) {
			result["action"], result["content"] = "accept", map[string]any{}
		}
		return result, nil
	}
	c.options.Notify(c.options.Redact(fmt.Sprintf("Codex MCP server %s requested input that Relay cannot collect: %s", request.ServerName, request.Message)))
	return map[string]any{"action": "cancel", "content": nil, "_meta": nil}, nil
}

func (c *agent) permission(message rpcMessage) (harness.Permission, error) {
	var request struct {
		turnItem
		ItemID     string `json:"itemId"`
		Kind       string `json:"kind"`
		ApprovalID string `json:"approvalId"`
		Directory  string `json:"cwd"`
		Reason     string `json:"reason"`
		GrantRoot  string `json:"grantRoot"`
		Network    *struct {
			Host string `json:"host"`
		} `json:"networkApprovalContext"`
	}
	if err := json.Unmarshal(message.Params, &request); err != nil {
		return harness.Permission{}, fmt.Errorf("decode Codex approval request: %w", err)
	}
	var p harness.Permission
	switch paths := c.edits[request.ItemID]; {
	case message.Method == "item/fileChange/requestApproval" && len(paths) != 0:
		p = harness.EditPermission(paths)
		if request.GrantRoot != "" {
			p.Detail += "\nAlso allows later writes under " + request.GrantRoot
			p.Paths = nil
		}
	case request.Network != nil:
		p = harness.Permission{Action: "access the network", Detail: strings.TrimSpace(request.Network.Host + "\n" + request.Command)}
	case request.Command != "" && (request.Kind == "" || request.Kind == "command"):
		p = harness.CommandPermission(request.Command, "Codex", harness.GrantDir(c.options.GrantRoot, request.Directory))
		if inner := request.command(); strings.Contains(request.Command, inner) {
			p.Detail = inner
		}
		if request.ApprovalID != "" {
			p.Grant = ""
		}
	default:
		p = harness.ToolPermission(message.Method, message.Params)
	}
	p.Detail = withReason(p.Detail, request.Reason)
	return p, nil
}

func withReason(detail, reason string) string {
	if reason == "" {
		return detail
	}
	return detail + "\nReason: " + reason
}

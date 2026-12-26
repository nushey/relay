package agy

import (
	"cmp"
	"encoding/json"
	"slices"

	"github.com/nushey/relay/internal/harness"
)

func (a *agent) reply(frame acpFrame, late bool) map[string]any {
	reply := map[string]any{"jsonrpc": "2.0", "id": frame.ID}
	if frame.Method != "session/request_permission" {
		reply["error"] = map[string]any{"code": -32601, "message": "Unsupported Antigravity client method"}
		return reply
	}
	var request struct {
		SessionID string          `json:"sessionId"`
		ToolCall  json.RawMessage `json:"toolCall"`
		Options   []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(frame.Params, &request); err != nil {
		reply["error"] = map[string]any{"code": -32602, "message": "Invalid Antigravity permission request"}
		return reply
	}
	kinds := map[string]string{}
	for _, option := range request.Options {
		if kinds[option.Kind] == "" {
			kinds[option.Kind] = option.ID
		}
	}
	allow, reject := cmp.Or(kinds["allow_once"], kinds["allow_always"]), cmp.Or(kinds["reject_once"], kinds["reject_always"])
	var tool struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(request.ToolCall, &tool)
	writes := a.options.ReadOnly && slices.Contains([]string{"edit", "delete", "move"}, tool.Kind)
	permission := toolRequest(request.ToolCall, a.options.GrantRoot)
	if kinds["allow_once"] == "" {
		permission.Detail += "\nApproving allows it permanently (allow_always)"
		permission.Grant, permission.Paths = "", nil
	}
	selected := reject
	if !late && !writes && request.SessionID == a.ID() && allow != "" &&
		(a.options.Mode == harness.ModeYolo && kinds["allow_once"] != "" || a.options.Approve(permission)) {
		selected = allow
	}
	outcome := map[string]string{"outcome": "cancelled"}
	if selected != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": selected}
	}
	reply["result"] = map[string]any{"outcome": outcome}
	return reply
}

type toolCall struct {
	Kind      string                     `json:"kind"`
	Name      string                     `json:"name"`
	Title     string                     `json:"title"`
	Input     map[string]json.RawMessage `json:"rawInput"`
	Locations []struct {
		Path string `json:"path"`
	} `json:"locations"`
}

func (c toolCall) text(name string) (value string) {
	_ = json.Unmarshal(c.Input[name], &value)
	return value
}

func (c toolCall) step() harness.Step {
	kinds := map[string]harness.StepKind{
		"execute": harness.StepRun, "read": harness.StepRead, "edit": harness.StepEdit, "delete": harness.StepEdit,
		"move": harness.StepEdit, "search": harness.StepSearch, "fetch": harness.StepWeb,
	}
	step := harness.Step{Kind: cmp.Or(kinds[c.Kind], harness.StepTool), Detail: cmp.Or(c.Title, c.Name)}
	switch step.Kind {
	case harness.StepRun:
		step.Detail = cmp.Or(c.text("CommandLine"), step.Detail)
	case harness.StepRead, harness.StepEdit:
		for _, location := range c.Locations {
			if path := localPath(location.Path); path != "" {
				step.Files = append(step.Files, path)
			}
		}
	}
	return step
}

func toolRequest(data json.RawMessage, grantRoot string) harness.Permission {
	var call toolCall
	_ = json.Unmarshal(data, &call)
	text := call.text
	switch call.Kind {
	case "execute":
		command := text("CommandLine")
		if !harness.AllowedCommandFields(call.Input, "CommandLine", "Cwd", "NotificationTimeoutSeconds", "WaitMsBeforeAsync", "toolAction", "toolSummary") {
			command = ""
		}
		if command != "" {
			return harness.CommandPermission(command, "Antigravity", harness.GrantDir(grantRoot, localPath(text("Cwd"))))
		}
	case "edit":
		var paths []string
		for _, location := range call.Locations {
			paths = append(paths, localPath(location.Path))
		}
		if path := localPath(text("Path")); path != "" && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
		if len(paths) != 0 && !slices.Contains(paths, "") {
			return harness.EditPermission(paths)
		}
	}
	return harness.ToolPermission(cmp.Or(call.Name, call.Title, "without a name"), data)
}

func localPath(path string) string {
	if len(path) > 2 && path[0] == '/' && path[2] == ':' {
		return path[1:]
	}
	return path
}

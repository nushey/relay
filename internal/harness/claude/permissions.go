package claude

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nushey/relay/internal/harness"
)

var editTools = []string{"Edit", "MultiEdit", "Write", "NotebookEdit"}

func readOnlyTools(server string) []string {
	if server == "" {
		return nil
	}
	return []string{
		"mcp__" + server + "__list_models",
		"mcp__" + server + "__agent_status",
		"mcp__" + server + "__agent_result",
		"mcp__" + server + "__session_history",
	}
}

type controlRequest struct {
	Subtype  string          `json:"subtype"`
	ToolName string          `json:"tool_name"`
	Input    json.RawMessage `json:"input"`
	Server   string          `json:"mcp_server_name"`
	Message  string          `json:"message"`
}

func decodeRequest(event frame) (controlRequest, error) {
	var request controlRequest
	if err := json.Unmarshal(event.Request, &request); err != nil {
		return request, err
	}
	if event.RequestID == "" {
		return request, errors.New("Claude Code sent a permission request without an identifier")
	}
	return request, nil
}

func answerRequest(in *json.Encoder, event frame, options harness.Options, server string) error {
	request, err := decodeRequest(event)
	if err != nil {
		return err
	}
	return answerDecodedRequest(in.Encode, event.RequestID, request, options, server)
}

func answerDecodedRequest(encode func(any) error, id string, request controlRequest, options harness.Options, server string) error {
	response := map[string]any{"request_id": id, "subtype": "success"}
	switch {
	case request.Subtype == "elicitation":
		options.Notify(options.Redact(fmt.Sprintf("Claude Code MCP server %s requested input that Relay cannot collect: %s", request.Server, request.Message)))
		response["response"] = map[string]string{"action": "cancel"}
	case request.Subtype != "can_use_tool":
		response["subtype"] = "error"
		response["error"] = "Unsupported Claude Code control request."
	case request.ToolName == "AskUserQuestion":
		response["response"] = answerQuestions(request.Input, options)
	case server != "" && len(request.Input) != 0 && slices.Contains(readOnlyTools(server), request.ToolName):
		response["response"] = map[string]any{"behavior": "allow", "updatedInput": request.Input}
	case options.ReadOnly && slices.Contains(editTools, request.ToolName):
		response["response"] = map[string]any{"behavior": "deny", "message": "This task is read-only."}
	case request.ToolName != "" && len(request.Input) != 0 && options.Approve(toolRequest(request.ToolName, request.Input)):
		response["response"] = map[string]any{"behavior": "allow", "updatedInput": request.Input}
	default:
		response["response"] = map[string]any{"behavior": "deny", "message": "The user did not approve this tool use."}
	}
	return encode(map[string]any{"type": "control_response", "response": response})
}

func toolRequest(tool string, input json.RawMessage) harness.Permission {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(input, &fields)
	text := func(name string) (value string) {
		_ = json.Unmarshal(fields[name], &value)
		return value
	}
	switch tool {
	case "Bash", "PowerShell":
		command := text("command")
		if !harness.AllowedCommandFields(fields, "command", "description", "timeout", "run_in_background") {
			command = ""
		}
		if command != "" {
			return harness.CommandPermission(command, tool)
		}
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		if path := cmp.Or(text("file_path"), text("notebook_path")); path != "" {
			return harness.EditPermission([]string{path})
		}
	}
	return harness.ToolPermission(tool, input)
}

func answerQuestions(input json.RawMessage, options harness.Options) map[string]any {
	cancelled := map[string]any{"behavior": "deny", "message": "The user cancelled the question."}
	var fields map[string]json.RawMessage
	var request struct {
		Questions []struct {
			Question    string           `json:"question"`
			Header      string           `json:"header"`
			Options     []harness.Choice `json:"options"`
			MultiSelect bool             `json:"multiSelect"`
		} `json:"questions"`
	}
	if json.Unmarshal(input, &fields) != nil || json.Unmarshal(input, &request) != nil || len(request.Questions) == 0 {
		return cancelled
	}
	questions := make([]harness.Question, len(request.Questions))
	for i, q := range request.Questions {
		questions[i] = harness.Question{ID: q.Question, Header: q.Header, Text: q.Question, Choices: q.Options, Multiple: q.MultiSelect, Other: true}
	}
	answers, ok := options.Ask(questions)
	if !ok {
		return cancelled
	}
	joined := make(map[string]string, len(questions))
	for _, q := range questions {
		if len(answers[q.ID]) != 0 {
			joined[q.ID] = strings.Join(answers[q.ID], ", ")
		}
	}
	updated, err := json.Marshal(joined)
	if err != nil {
		return cancelled
	}
	fields["answers"] = updated
	return map[string]any{"behavior": "allow", "updatedInput": fields}
}

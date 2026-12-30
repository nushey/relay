package codex

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/nushey/relay/internal/harness"
)

type turnItem struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Text    string `json:"text"`
	Phase   string `json:"phase"`
	Command string `json:"command"`
	Actions []struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Path    string `json:"path"`
	} `json:"commandActions"`
	Changes []struct {
		Path string `json:"path"`
		Kind struct {
			Move string `json:"move_path"`
		} `json:"kind"`
	} `json:"changes"`
	Server string          `json:"server"`
	Tool   string          `json:"tool"`
	Query  string          `json:"query"`
	Action json.RawMessage `json:"action"`
}

func (i turnItem) tool() bool {
	switch i.Type {
	case "commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall", "collabAgentToolCall", "webSearch", "imageView", "imageGeneration", "sleep":
		return true
	}
	return false
}

func (i turnItem) command() string {
	if len(i.Actions) == 1 && i.Actions[0].Command != "" {
		return i.Actions[0].Command
	}
	return i.Command
}

func (i turnItem) readPaths() []string {
	var paths []string
	for _, action := range i.Actions {
		if action.Type == "read" {
			paths = append(paths, action.Path)
		}
	}
	return paths
}

func (i turnItem) paths() []string {
	var paths []string
	for _, change := range i.Changes {
		paths = append(paths, change.Path)
		if change.Kind.Move != "" {
			paths = append(paths, change.Kind.Move)
		}
	}
	return paths
}

func (i turnItem) webLabel() string {
	var action struct {
		Type    string   `json:"type"`
		Query   string   `json:"query"`
		Queries []string `json:"queries"`
		URL     string   `json:"url"`
		Pattern string   `json:"pattern"`
	}
	if json.Unmarshal(i.Action, &action) != nil {
		action.Type = ""
	}
	switch {
	case action.Type == "openPage" && action.URL != "":
		return "Web fetch: " + action.URL
	case action.Type == "findInPage" && action.Pattern != "" && action.URL != "":
		return "Find in page: " + action.Pattern + " (" + action.URL + ")"
	case action.Type == "findInPage" && action.Pattern+action.URL != "":
		return "Find in page: " + action.Pattern + action.URL
	}
	if query := cmp.Or(i.Query, action.Query, strings.Join(action.Queries, ", ")); query != "" {
		return "Web search: " + query
	}
	return ""
}

func (c *agent) trackUsage(params json.RawMessage) {
	var event struct {
		ThreadID string `json:"threadId"`
		Usage    struct {
			Last struct {
				Total int `json:"totalTokens"`
			} `json:"last"`
			Window int `json:"modelContextWindow"`
		} `json:"tokenUsage"`
	}
	if json.Unmarshal(params, &event) != nil || event.ThreadID == "" || event.ThreadID != c.threadID || event.Usage.Last.Total <= 0 {
		return
	}
	c.usage.Store(harness.ContextUsage{Used: event.Usage.Last.Total, Window: event.Usage.Window})
}

func (c *agent) track(message rpcMessage) {
	if message.Method == "thread/tokenUsage/updated" {
		c.trackUsage(message.Params)
		return
	}
	c.reportItem(message.Method, c.trackItem(message))
}

func (c *agent) trackItem(message rpcMessage) *turnItem {
	if message.Method != "item/started" && message.Method != "item/completed" {
		return nil
	}
	var event struct {
		ThreadID string   `json:"threadId"`
		Item     turnItem `json:"item"`
	}
	if json.Unmarshal(message.Params, &event) != nil || event.ThreadID != c.threadID {
		return nil
	}
	item := &event.Item
	if message.Method == "item/completed" {
		delete(c.edits, item.ID)
	} else if item.Type == "fileChange" {
		if c.edits == nil {
			c.edits = map[string][]string{}
		}
		c.edits[item.ID] = item.paths()
	}
	return item
}

func (c *agent) reportItem(method string, item *turnItem) {
	if item == nil {
		return
	}
	if method == "item/completed" {
		label := ""
		if item.Type == "webSearch" {
			label = item.webLabel()
		}
		c.progress.FinishWithLabel(item.ID, label)
		return
	}
	switch item.Type {
	case "commandExecution":
		c.progress.Start(item.ID, "Command: "+item.command(), harness.ActionCommand, item.readPaths()...)
	case "fileChange":
		paths := item.paths()
		c.progress.Start(item.ID, "Edit: "+strings.Join(paths, ", "), harness.ActionEdit, paths...)
	case "mcpToolCall":
		c.progress.Start(item.ID, "MCP: "+item.Server+"/"+item.Tool, harness.ActionTool)
	case "webSearch":
		c.progress.Start(item.ID, cmp.Or(item.webLabel(), "Web search"), harness.ActionWeb)
	}
}

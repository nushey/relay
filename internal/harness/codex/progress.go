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
	Command string `json:"command"`
	Actions []struct {
		Command string `json:"command"`
	} `json:"commandActions"`
	Changes []struct {
		Path string `json:"path"`
		Kind struct {
			Move string `json:"move_path"`
		} `json:"kind"`
	} `json:"changes"`
	Server string `json:"server"`
	Tool   string `json:"tool"`
	Query  string `json:"query"`
	Action struct {
		Queries []string `json:"queries"`
		URL     string   `json:"url"`
	} `json:"action"`
}

func (i turnItem) search() string {
	return cmp.Or(i.Query, strings.Join(i.Action.Queries, ", "), i.Action.URL)
}

func (i turnItem) command() string {
	if len(i.Actions) == 1 && i.Actions[0].Command != "" {
		return i.Actions[0].Command
	}
	return i.Command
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
	if message.Method != "item/started" && message.Method != "item/completed" {
		return
	}
	var event struct {
		ThreadID string   `json:"threadId"`
		Item     turnItem `json:"item"`
	}
	if json.Unmarshal(message.Params, &event) != nil || event.ThreadID != c.threadID {
		return
	}
	item := event.Item
	if message.Method == "item/completed" {
		if search := item.search(); item.Type == "webSearch" && search != "" {
			c.progress.Rename(item.ID, "Web search: "+search)
		}
		c.progress.Finish(item.ID)
		delete(c.edits, item.ID)
		return
	}
	switch item.Type {
	case "commandExecution":
		c.progress.Start(item.ID, "Command: "+item.command())
	case "fileChange":
		if c.edits == nil {
			c.edits = map[string][]string{}
		}
		c.edits[item.ID] = item.paths()
		c.progress.Start(item.ID, "Edit: "+strings.Join(item.paths(), ", "))
	case "mcpToolCall":
		c.progress.Start(item.ID, "MCP: "+item.Server+"/"+item.Tool)
	case "webSearch":
		c.progress.Start(item.ID, "Web search: "+item.search())
	}
}

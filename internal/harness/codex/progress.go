package codex

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nushey/relay/internal/harness"
)

type turnItem struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Command string `json:"command"`
	Actions []struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Path    string `json:"path"`
		Query   string `json:"query"`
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
	Status   string `json:"status"`
	ExitCode int    `json:"exitCode"`
}

func (i turnItem) step() (harness.Step, bool) {
	switch i.Type {
	case "commandExecution":
		if len(i.Actions) == 1 {
			switch action := i.Actions[0]; {
			case action.Type == "read" && action.Path != "":
				return harness.Step{Kind: harness.StepRead, Files: []string{action.Path}}, true
			case action.Type == "search" && action.Query != "":
				return harness.Step{Kind: harness.StepSearch, Detail: action.Query}, true
			}
		}
		return harness.Step{Kind: harness.StepRun, Detail: i.command()}, true
	case "fileChange":
		return harness.Step{Kind: harness.StepEdit, Files: i.paths()}, true
	case "mcpToolCall":
		return harness.Step{Kind: harness.StepMCP, Detail: i.Server + "/" + i.Tool}, true
	case "webSearch":
		return harness.Step{Kind: harness.StepWeb, Detail: i.search()}, true
	}
	return harness.Step{}, false
}

func (i turnItem) outcome() harness.Outcome {
	outcome := harness.Outcome{}
	if i.Type == "webSearch" {
		outcome.Detail = i.search()
	}
	step, _ := i.step()
	switch {
	case i.Status == "declined":
		outcome.Failure = "denied"
	case i.Status != "failed", step.Kind == harness.StepSearch && i.ExitCode == 1:
	case i.ExitCode != 0:
		outcome.Failure = fmt.Sprintf("exit %d", i.ExitCode)
	default:
		outcome.Failure = "failed"
	}
	return outcome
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
		c.progress.Finish(item.ID, item.outcome())
		delete(c.edits, item.ID)
		return
	}
	if item.Type == "fileChange" {
		if c.edits == nil {
			c.edits = map[string][]string{}
		}
		c.edits[item.ID] = item.paths()
	}
	if step, ok := item.step(); ok {
		c.progress.Start(item.ID, step)
	}
}

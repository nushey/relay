package bridge

import (
	"context"
	"errors"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nushey/relay/internal/session"
)

func register[In, Out any](s *mcp.Server, ch Channel, name, description string, readOnly bool) {
	tool := &mcp.Tool{Name: name, Description: description}
	if readOnly {
		tool.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
	}
	mcp.AddTool(s, tool,
		func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, Out, error) {
			var out Out
			err := ch.call(ctx, name, input, &out)
			return nil, out, err
		})
}

func Serve(ctx context.Context) error {
	ch := Channel{os.Getenv("RELAY_ENDPOINT"), os.Getenv("RELAY_SECRET")}
	if ch.Endpoint == "" || ch.Secret == "" {
		return errors.New("MCP requires a running Relay session")
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "relay", Version: "0.1.0"}, nil)
	register[struct{}, catalog](s, ch, "list_models", "List discovered model IDs grouped by harness.", true)
	register[session.Request, delegation](s, ch, "delegate", "Queue a single-turn delegation with harness and model from list_models. Set automatic=true with optional role (plan, implement, review) when choosing automatically; set automatic=false to honor a user-specified model. End your turn immediately after queuing; Relay runs it and returns its ID and state in this thread.", false)
	register[query, delegation](s, ch, "agent_status", "Read a delegation's state by id.", true)
	register[query, delegation](s, ch, "agent_result", "Read the recorded result by id without rerunning work. denied_actions lists what the user did not allow.", true)
	return s.Run(ctx, &mcp.StdioTransport{})
}

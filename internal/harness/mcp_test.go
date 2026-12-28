package harness

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestMCPServer(t *testing.T) {
	name := MCPServerName()
	if !strings.HasPrefix(name, "relay_") || name != strings.ToLower(name) || name == MCPServerName() {
		t.Errorf("server name = %q", name)
	}
	if got := MCPEnv(Options{Endpoint: "endpoint", Secret: "secret"}); !reflect.DeepEqual(got, map[string]string{"RELAY_ENDPOINT": "endpoint", "RELAY_SECRET": "secret"}) {
		t.Errorf("environment = %v", got)
	}
}

func TestNormalizeMCPServers(t *testing.T) {
	got := NormalizeMCPServers([]MCPServer{
		{Name: " zeta ", Status: " connected\n", Transport: " stdio ", Tools: 2, ToolsKnown: true, Error: " boom "},
		{Name: "  "},
		{Name: "alpha", Status: "enabled"},
		{Name: "zeta", Status: "failed"},
	})
	want := []MCPServer{
		{Name: "alpha", Status: "enabled"},
		{Name: "zeta", Status: "connected", Transport: "stdio", Tools: 2, ToolsKnown: true, Error: "boom"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("servers = %+v, want %+v", got, want)
	}
}

func TestMCPError(t *testing.T) {
	for _, leak := range []string{
		"spawn server --token private-tok failed",
		"Cookie: session=private-tok",
		"Authorization: Token private-tok",
		`{"token":"prefix\"private-suffix"}`,
		"https://user:pass@example.test/mcp?token=private-tok",
		"https://example.test",
		"bridge-secret",
	} {
		cause := NewError("claude", KindAuth, leak, context.Canceled)
		err := MCPError("claude", "safe summary", cause)
		if err.Error() != "safe summary" || !errors.Is(err, ErrAuth) || !errors.Is(err, context.Canceled) {
			t.Errorf("MCPError(%q) = %v", leak, err)
		}
	}
	if err := MCPError("agy", "safe summary", errors.New("boom")); errors.Is(err, ErrAuth) || err.Error() != "safe summary" {
		t.Errorf("untyped error = %v", err)
	}
}

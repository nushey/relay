package harness

import (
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

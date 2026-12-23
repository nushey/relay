package harness

import (
	"crypto/rand"
	"strings"
)

func MCPServerName() string {
	return "relay_" + strings.ToLower(rand.Text())
}

func MCPEnv(o Options) map[string]string {
	return map[string]string{"RELAY_ENDPOINT": o.Endpoint, "RELAY_SECRET": o.Secret}
}

package harness

import (
	"cmp"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
)

type MCPServer struct {
	Name, Status, Transport string
	Tools                   int
	ToolsKnown              bool
	Error                   string
}

func NormalizeMCPServers(servers []MCPServer) []MCPServer {
	seen := make(map[string]bool)
	var normalized []MCPServer
	for _, server := range servers {
		server.Name = strings.TrimSpace(server.Name)
		if server.Name == "" || seen[server.Name] {
			continue
		}
		seen[server.Name] = true
		server.Status = strings.TrimSpace(server.Status)
		server.Transport = strings.TrimSpace(server.Transport)
		server.Error = strings.TrimSpace(server.Error)
		normalized = append(normalized, server)
	}
	slices.SortFunc(normalized, func(a, b MCPServer) int { return cmp.Compare(a.Name, b.Name) })
	return normalized
}

func MCPError(name, message string, err error) error {
	kind := KindProtocol
	var typed *Error
	if errors.As(err, &typed) {
		kind = typed.Kind
	}
	return NewError(name, kind, message, err)
}

func MCPServerName() string {
	return "relay_" + strings.ToLower(rand.Text())
}

func MCPEnv(o Options) map[string]string {
	return map[string]string{"RELAY_ENDPOINT": o.Endpoint, "RELAY_SECRET": o.Secret}
}

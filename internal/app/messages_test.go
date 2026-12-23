package app

import (
	"testing"

	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestTuiRole(t *testing.T) {
	cases := map[session.Role]tui.Role{
		session.RoleSystem:       tui.RoleSystem,
		session.RoleUser:         tui.RoleUser,
		session.RoleOrchestrator: tui.RoleOrchestrator,
		session.RoleSubagent:     tui.RoleSubagent,
		session.RoleError:        tui.RoleError,
		session.RoleDiff:         tui.RoleDiff,
		session.Role("unknown"):  tui.RoleSystem,
	}
	for in, want := range cases {
		if got := tuiRole(in); got != want {
			t.Fatalf("tuiRole(%q) = %v, want %v", in, got, want)
		}
	}
}

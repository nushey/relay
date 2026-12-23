package testkit

import "testing"

func IsolateConfig(t testing.TB) {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

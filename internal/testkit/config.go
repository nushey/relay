package testkit

import (
	"path/filepath"
	"runtime"
	"testing"
)

func IsolateConfig(t testing.TB) {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if runtime.GOOS == "darwin" {
		t.Setenv("HOME", t.TempDir())
	}
}

func SamePath(a, b string) bool {
	if resolved, err := filepath.EvalSymlinks(a); err == nil {
		a = resolved
	}
	if resolved, err := filepath.EvalSymlinks(b); err == nil {
		b = resolved
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

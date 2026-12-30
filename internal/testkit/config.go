package testkit

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func IsolateConfig(t testing.TB) {
	t.Helper()
	if runtime.GOOS == "windows" {
		root, err := os.MkdirTemp("", "r")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := removeTempDir(root); err != nil {
				t.Errorf("remove temp config dir %s: %v", root, err)
			}
		})
		for _, pair := range [][2]string{{"APPDATA", "a"}, {"XDG_CONFIG_HOME", "x"}} {
			dir := filepath.Join(root, pair[1])
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv(pair[0], dir)
		}
		return
	}
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if runtime.GOOS == "darwin" {
		t.Setenv("HOME", t.TempDir())
	}
}

func removeTempDir(dir string) error {
	err := os.RemoveAll(dir)
	if err == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr == nil {
			_ = os.Chmod(path, 0700)
		}
		return nil
	})
	return os.RemoveAll(dir)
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

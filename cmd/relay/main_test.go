package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"

	"github.com/nushey/relay/internal/testkit"
)

func TestResolveVersion(t *testing.T) {
	build := func(version string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version}}
	}
	for name, test := range map[string]struct {
		injected string
		build    *debug.BuildInfo
		want     string
	}{
		"injected":       {"v0.4.0", build("v0.3.0"), "v0.4.0"},
		"module version": {"", build("v0.3.0"), "v0.3.0"},
		"devel":          {"", build("(devel)"), "dev"},
		"empty":          {"", build(""), "dev"},
		"no build info":  {"", nil, "dev"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := resolveVersion(test.injected, test.build); got != test.want {
				t.Fatalf("version = %q, want %q", got, test.want)
			}
		})
	}
}

func TestVersionCommandLeavesNoState(t *testing.T) {
	testkit.IsolateConfig(t)
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	args, stdout, injected := os.Args, os.Stdout, version
	defer func() { os.Args, os.Stdout, version = args, stdout, injected }()
	os.Args, os.Stdout, version = []string{"relay", "version"}, write, "v0.4.0"
	main()
	_ = write.Close()
	output, err := io.ReadAll(read)
	if err != nil || string(output) != "relay v0.4.0\n" {
		t.Fatalf("output = %q, %v", output, err)
	}
	if _, err := os.Stat(filepath.Join(config, "relay")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("version created Relay state: %v", err)
	}
}

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"

	"github.com/nushey/relay/internal/app"
	"github.com/nushey/relay/internal/bridge"
	"github.com/nushey/relay/internal/tui"
)

var version string

func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		build, _ := debug.ReadBuildInfo()
		fmt.Println("relay", resolveVersion(version, build))
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	run := func(ctx context.Context, ask func(tui.Prompt) string, ui tui.UI) error {
		return app.Run(ctx, os.Args[1:], ask, ui)
	}
	var err error
	if len(os.Args) == 2 && os.Args[1] == "mcp" {
		err = bridge.Serve(ctx)
	} else if info, statErr := os.Stdin.Stat(); statErr == nil && info.Mode()&os.ModeCharDevice != 0 {
		err = tui.Run(ctx, app.TUIConfig(), run)
	} else {
		err = tui.RunPlain(ctx, os.Stdin, os.Stdout, run)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func resolveVersion(injected string, build *debug.BuildInfo) string {
	if injected != "" {
		return injected
	}
	if build != nil && build.Main.Version != "" && build.Main.Version != "(devel)" {
		return build.Main.Version
	}
	return "dev"
}

package main

import (
	"bufio"
	"context"
	"fmt"
	"github.com/nushey/relay/internal/bridge"
	"github.com/nushey/relay/internal/tui"
	"os"
	"os/signal"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	var err error
	if len(os.Args) == 2 && os.Args[1] == "mcp" {
		err = bridge.Serve(ctx)
	} else if info, statErr := os.Stdin.Stat(); statErr == nil && info.Mode()&os.ModeCharDevice != 0 {
		err = tui.Run(ctx, tui.Config{
			PickTrigger: "/model",
			FormatPick:  func(target string) string { return "/model " + target },
		}, dialog)
	} else {
		input := bufio.NewScanner(os.Stdin)
		input.Buffer(nil, 1<<20)
		plain := tui.UI{Emit: func(e tui.Entry) {
			if e.Title != "" && (e.Role == tui.RoleDiff || e.Role == tui.RoleSubagent) {
				fmt.Println(e.Title)
			}
			if e.Text != "" {
				fmt.Println(e.Text)
			}
		}}
		err = dialog(ctx, func(prompt tui.Prompt) string {
			fmt.Print(prompt.Text)
			return readInput(input, prompt.Kind)
		}, plain)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func readInput(input *bufio.Scanner, kind tui.Kind) string {
	if input.Scan() {
		return input.Text()
	}
	if kind == tui.Chat {
		return "/exit"
	}
	return ""
}

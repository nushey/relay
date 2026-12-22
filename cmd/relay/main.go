package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"github.com/nushey/relay/internal/bridge"
	"github.com/nushey/relay/internal/tui"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	var err error
	if len(os.Args) == 2 && os.Args[1] == "mcp" {
		err = bridge.Serve(ctx)
	} else if info, statErr := os.Stdin.Stat(); statErr == nil && info.Mode()&os.ModeCharDevice != 0 {
		err = tui.Run(ctx, tui.Config{
			PickTrigger:    "/model",
			FormatPick:     func(target string) string { return "/model " + target },
			DefaultTrigger: "/default",
			FormatDefault:  func(target string) string { return "/default " + target },
			SkillTrigger:   "/skill",
			FormatSkill:    func(name string) string { return "/" + name + " " },
			Commands:       commandHints,
		}, dialog)
	} else {
		input := bufio.NewScanner(os.Stdin)
		input.Buffer(nil, 1<<20)
		plain := tui.UI{Emit: func(e tui.Entry) {
			if title := plainTitle(e); title != "" {
				fmt.Println(title)
			}
			if e.Text != "" {
				fmt.Println(e.Text)
			}
		}}
		err = dialog(ctx, func(prompt tui.Prompt) string {
			return askPlain(prompt, input, os.Stdout)
		}, plain)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func askPlain(prompt tui.Prompt, input *bufio.Scanner, out io.Writer) string {
	if prompt.Kind == tui.Select {
		for i, opt := range prompt.Options {
			label := opt.Label
			if opt.Active {
				label += " · active"
			}
			fmt.Fprintf(out, "%d  %s\n", i+1, label)
		}
		fmt.Fprint(out, prompt.Text+": ")
		raw := strings.TrimSpace(readInput(input, prompt.Kind))
		if raw == "" {
			return ""
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > len(prompt.Options) {
			return "\x00" + raw
		}
		return prompt.Options[n-1].Value
	}
	fmt.Fprint(out, prompt.Text)
	return readInput(input, prompt.Kind)
}

func plainTitle(e tui.Entry) string {
	if e.Role == tui.RolePermission {
		switch {
		case e.Title != "" && e.Action != "":
			return e.Title + " wants to " + e.Action
		case e.Action != "":
			return e.Action
		}
	}
	if e.Title != "" && (e.Role == tui.RoleDiff || e.Role == tui.RoleSubagent || e.Role == tui.RolePermission || e.Role == tui.RoleQuestion) {
		return e.Title
	}
	return ""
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

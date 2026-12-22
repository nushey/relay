package main

import (
	"bufio"
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nushey/relay/internal/tui"
)

func TestPlainAskHonoursPromptContext(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	ask := plainAsk(bufio.NewScanner(reader), &strings.Builder{})
	ctx, cancel := context.WithCancel(t.Context())
	answers := make(chan string, 2)
	for range 2 {
		go func() { answers <- ask(tui.Prompt{Kind: tui.Question, Ctx: ctx}) }()
	}
	cancel()
	for range 2 {
		if got := <-answers; got != "" {
			t.Fatalf("cancelled prompt answered %q", got)
		}
	}
	go io.WriteString(writer, "next\n")
	if got := ask(tui.Prompt{Kind: tui.Chat}); got != "next" {
		t.Fatalf("next prompt = %q", got)
	}
}

type writeLog struct{ writes []string }

func (w *writeLog) Write(data []byte) (int, error) {
	w.writes = append(w.writes, string(data))
	return len(data), nil
}

func TestPlainPromptsShareTheOutputLock(t *testing.T) {
	var log writeLog
	ui, out := plainOutput(&log)
	ask := plainAsk(bufio.NewScanner(strings.NewReader("1\n")), out)
	var emitters sync.WaitGroup
	for range 4 {
		emitters.Go(func() { ui.Emit(tui.Entry{Role: tui.RoleSystem, Text: "working"}) })
	}
	ask(tui.Prompt{Kind: tui.Select, Text: "Pick", Options: []tui.SelectOption{{Label: "one"}, {Label: "two"}}})
	emitters.Wait()
	if !slices.Contains(log.writes, "1  one\n2  two\nPick: ") {
		t.Fatalf("writes = %q", log.writes)
	}
}

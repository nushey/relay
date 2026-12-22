package main

import (
	"bufio"
	"context"
	"io"
	"strings"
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

package tui

import (
	"bufio"
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestPlainAskHonoursPromptContext(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	ask := plainAsk(bufio.NewScanner(reader), &strings.Builder{})
	ctx, cancel := context.WithCancel(t.Context())
	answers := make(chan string, 2)
	for range 2 {
		go func() { answers <- ask(Prompt{Kind: Question, Ctx: ctx}) }()
	}
	cancel()
	for range 2 {
		if got := <-answers; got != "" {
			t.Fatalf("cancelled prompt answered %q", got)
		}
	}
	go io.WriteString(writer, "next\n")
	if got := ask(Prompt{Kind: Chat}); got != "next" {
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
	ui, out := PlainOutput(&log)
	ask := plainAsk(bufio.NewScanner(strings.NewReader("1\n")), out)
	var emitters sync.WaitGroup
	for range 4 {
		emitters.Go(func() { ui.Emit(Entry{Role: RoleSystem, Text: "working"}) })
	}
	ask(Prompt{Kind: Select, Text: "Pick", Options: []SelectOption{{Label: "one"}, {Label: "two"}}})
	emitters.Wait()
	if !slices.Contains(log.writes, "1  one\n2  two\nPick: ") {
		t.Fatalf("writes = %q", log.writes)
	}
}

func TestEndOfInputCancelsPrompts(t *testing.T) {
	input := bufio.NewScanner(strings.NewReader("choice\n"))
	if got := readInput(input, Question); got != "choice" {
		t.Fatal(got)
	}
	for _, kind := range []Kind{Question, Permission, Confirm, Select} {
		if got := readInput(input, kind); got != "" {
			t.Fatalf("EOF for %v returned %q", kind, got)
		}
	}
	if got := readInput(input, Chat); got != "/exit" {
		t.Fatal(got)
	}
}

func TestAskPlainSelect(t *testing.T) {
	prompt := Prompt{
		Kind: Select,
		Text: "Resume session",
		Options: []SelectOption{
			{Label: "first", Value: "id-1"},
			{Label: "second", Value: "id-2", Active: true},
		},
	}
	cases := []struct {
		in      string
		want    string
		invalid bool
	}{
		{in: "2\n", want: "id-2"},
		{in: "0\n", invalid: true},
		{in: "3\n", invalid: true},
		{in: "abc\n", invalid: true},
		{in: "\n", want: ""},
		{in: "", want: ""},
	}
	for _, tc := range cases {
		var out strings.Builder
		got := askPlain(prompt, bufio.NewScanner(strings.NewReader(tc.in)), &out)
		if tc.invalid {
			if got == "" || got == "id-1" || got == "id-2" {
				t.Fatalf("askPlain(%q) = %q, want non-empty invalid sentinel", tc.in, got)
			}
		} else if got != tc.want {
			t.Fatalf("askPlain(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if !strings.Contains(out.String(), "1  first\n2  second · active\nResume session: ") {
			t.Fatalf("unexpected plain select output: %q", out.String())
		}
	}
}

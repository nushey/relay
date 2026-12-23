package tui

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

func RunPlain(ctx context.Context, in io.Reader, out io.Writer, run func(context.Context, func(Prompt) string, UI) error) error {
	input := bufio.NewScanner(in)
	input.Buffer(nil, 1<<20)
	ui, locked := PlainOutput(out)
	return run(ctx, plainAsk(input, locked), ui)
}

type lockedWriter struct {
	mu  *sync.Mutex
	out io.Writer
}

func (w lockedWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.Write(data)
}

func PlainOutput(out io.Writer) (UI, io.Writer) {
	var mu sync.Mutex
	return UI{Emit: func(e Entry) {
		mu.Lock()
		defer mu.Unlock()
		if title := plainTitle(e); title != "" {
			fmt.Fprintln(out, title)
		}
		if e.Text != "" {
			fmt.Fprintln(out, e.Text)
		}
	}}, lockedWriter{&mu, out}
}

type flushingLines struct {
	lineSource
	pending *bytes.Buffer
	out     io.Writer
}

func (f flushingLines) Scan() bool {
	_, _ = f.pending.WriteTo(f.out)
	return f.lineSource.Scan()
}

type lineSource interface {
	Scan() bool
	Text() string
}

type cancellableLines struct {
	done  <-chan struct{}
	lines <-chan string
	text  string
}

func (c *cancellableLines) Scan() bool {
	select {
	case line, ok := <-c.lines:
		c.text = line
		return ok
	case <-c.done:
		return false
	}
}

func (c *cancellableLines) Text() string { return c.text }

func plainAsk(input lineSource, out io.Writer) func(Prompt) string {
	turn := make(chan struct{}, 1)
	lines := make(chan string)
	read := sync.OnceFunc(func() {
		go func() {
			for input.Scan() {
				lines <- input.Text()
			}
			close(lines)
		}()
	})
	return func(prompt Prompt) string {
		ctx := cmp.Or(prompt.Ctx, context.Background())
		select {
		case turn <- struct{}{}:
		case <-ctx.Done():
			return ""
		}
		defer func() { <-turn }()
		if ctx.Err() != nil {
			return ""
		}
		read()
		var pending bytes.Buffer
		defer func() { _, _ = pending.WriteTo(out) }()
		return askPlain(prompt, flushingLines{&cancellableLines{done: ctx.Done(), lines: lines}, &pending, out}, &pending)
	}
}

func askPlain(prompt Prompt, input lineSource, out io.Writer) string {
	if prompt.Kind == Select {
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

func plainTitle(e Entry) string {
	if e.Role == RolePermission {
		switch {
		case e.Title != "" && e.Action != "":
			return e.Title + " wants to " + e.Action
		case e.Action != "":
			return e.Action
		}
	}
	if e.Title != "" && (e.Role == RoleDiff || e.Role == RoleSubagent || e.Role == RolePermission || e.Role == RoleQuestion) {
		return e.Title
	}
	return ""
}

func readInput(input lineSource, kind Kind) string {
	if input.Scan() {
		return input.Text()
	}
	if kind == Chat {
		return "/exit"
	}
	return ""
}

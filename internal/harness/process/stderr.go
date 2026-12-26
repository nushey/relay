package process

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	stderrKept  = 8192
	stderrShown = 600
)

type StderrTail struct {
	mu     sync.Mutex
	data   []byte
	redact func(string) string
	watch  *stderrWatch
}

func (t *StderrTail) Write(data []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.watch != nil {
		t.watch.observe(data)
	}
	t.data = append(t.data, data...)
	if extra := len(t.data) - stderrKept; extra > 0 {
		t.data = append([]byte(nil), t.data[extra:]...)
	}
	return len(data), nil
}

func (t *StderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}

func (t *StderrTail) Explain(err error) error {
	output := t.String()
	if t.redact != nil {
		output = t.redact(output)
	}
	text := []rune(strings.TrimSpace(strings.ToValidUTF8(output, "")))
	if len(text) == 0 {
		return err
	}
	if len(text) > stderrShown {
		text = append([]rune("…"), text[len(text)-stderrShown:]...)
	}
	return fmt.Errorf("%w\nstderr: %s", err, string(text))
}

type stderrWatch struct {
	inspections []func(string) error
	line        []byte
	rejected    atomic.Pointer[error]
}

func (w *stderrWatch) observe(data []byte) {
	if w.err() != nil {
		return
	}
	text := append(w.line, data...)
	for _, inspection := range w.inspections {
		if err := inspection(string(text)); err != nil {
			w.rejected.Store(&err)
			return
		}
	}
	partial := text[bytes.LastIndexByte(text, '\n')+1:]
	w.line = append(w.line[:0], partial[max(0, len(partial)-stderrKept):]...)
}

func (w *stderrWatch) err() error {
	if err := w.rejected.Load(); err != nil {
		return *err
	}
	return nil
}

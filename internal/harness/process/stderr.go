package process

import (
	"fmt"
	"strings"
	"sync"
)

const (
	stderrKept  = 8192
	stderrShown = 600
)

type StderrTail struct {
	mu     sync.Mutex
	data   []byte
	redact func(string) string
}

func (t *StderrTail) Write(data []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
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

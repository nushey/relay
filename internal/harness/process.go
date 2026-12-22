package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	stderrKept  = 8192
	stderrShown = 600
)

var cancelGrace = 5 * time.Second

func grace(ctx context.Context) (context.Context, func()) {
	wait, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-time.After(cancelGrace):
			cancel()
		case <-wait.Done():
		}
	})
	return wait, func() {
		stop()
		cancel()
	}
}

type stderrTail struct {
	mu   sync.Mutex
	data []byte
}

func (t *stderrTail) Write(data []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, data...)
	if extra := len(t.data) - stderrKept; extra > 0 {
		t.data = append([]byte(nil), t.data[extra:]...)
	}
	return len(data), nil
}

func (t *stderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}

func (t *stderrTail) explain(err error, secret string) error {
	text := []rune(strings.TrimSpace(strings.ToValidUTF8(redact(t.String(), secret), "")))
	if len(text) == 0 {
		return err
	}
	if len(text) > stderrShown {
		text = append([]rune("…"), text[len(text)-stderrShown:]...)
	}
	return fmt.Errorf("%w\nstderr: %s", err, string(text))
}

func redact(text, secret string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[redacted]")
}

type process[Frame any] struct {
	name    string
	secret  string
	ctx     context.Context
	cancel  context.CancelFunc
	writing sync.Mutex
	input   *json.Encoder
	frames  chan Frame
	stderr  stderrTail
	failure error
	done    chan struct{}
}

func startProcess[Frame any](ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, name, secret, executable string, args ...string) (*process[Frame], error) {
	ctx, cancel := context.WithCancel(ctx)
	p := &process[Frame]{name: name, secret: secret, ctx: ctx, cancel: cancel, frames: make(chan Frame, 256), done: make(chan struct{})}
	cmd := command(ctx, executable, args...)
	cmd.Stderr = &p.stderr
	cmd.WaitDelay = 5 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = stdin.Close()
		return nil, err
	}
	family := trackTree(cmd)
	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	family.started()
	context.AfterFunc(ctx, func() {
		_ = stdin.Close()
		_ = stdout.Close()
	})
	p.input = json.NewEncoder(stdin)
	go p.read(cmd, family, json.NewDecoder(stdout))
	return p, nil
}

func (p *process[Frame]) read(cmd *exec.Cmd, family *tree, output *json.Decoder) {
	defer close(p.done)
	defer close(p.frames)
	defer family.release()
	for {
		var frame Frame
		if err := output.Decode(&frame); err != nil {
			p.failure = fmt.Errorf("read %s output: %w", p.name, err)
			if errors.Is(err, io.EOF) {
				p.failure = fmt.Errorf("%s process closed its output", p.name)
			}
			break
		}
		select {
		case p.frames <- frame:
			continue
		case <-p.ctx.Done():
			p.failure = p.ctx.Err()
		}
		break
	}
	p.cancel()
	_ = cmd.Wait()
}

func (p *process[Frame]) receive(ctx context.Context) (Frame, error) {
	select {
	case frame, ok := <-p.frames:
		if ok {
			return frame, nil
		}
		<-p.done
		if ctx.Err() != nil {
			return frame, ctx.Err()
		}
		return frame, p.stderr.explain(p.failure, p.secret)
	case <-ctx.Done():
		var frame Frame
		return frame, ctx.Err()
	}
}

func (p *process[Frame]) send(message any) error {
	p.writing.Lock()
	err := p.input.Encode(message)
	p.writing.Unlock()
	if err == nil {
		return nil
	}
	err = fmt.Errorf("write %s request: %w", p.name, err)
	if p.done == nil {
		return err
	}
	p.Close()
	return p.stderr.explain(err, p.secret)
}

func (p *process[Frame]) redact(text string) string { return redact(text, p.secret) }

func (p *process[Frame]) Alive() bool { return p.ctx.Err() == nil }

func (p *process[Frame]) Close() {
	p.cancel()
	<-p.done
}

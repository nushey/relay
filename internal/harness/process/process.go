package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	stderrKept  = 8192
	stderrShown = 600
)

const DefaultGrace = 5 * time.Second

func Grace(ctx context.Context, limit time.Duration) (context.Context, func()) {
	wait, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-time.After(limit):
			cancel()
		case <-wait.Done():
		}
	})
	return wait, func() {
		stop()
		cancel()
	}
}

type StderrTail struct {
	mu   sync.Mutex
	data []byte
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
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}

func (t *StderrTail) Explain(err error, redact func(string) string) error {
	if t == nil {
		return err
	}
	output := t.String()
	if redact != nil {
		output = redact(output)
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

type Launched struct {
	Cmd    *exec.Cmd
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr *StderrTail
	family *tree
}

func (l Launched) Kill() { _ = l.family.kill() }

func (l Launched) Release() { l.family.release() }

func isolate(cmd *exec.Cmd, workDir string) {
	if workDir == "" {
		return
	}
	cmd.Dir = workDir
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"}, strings.ToUpper(name))
	})
}

func RunCommand(ctx context.Context, workDir, command string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := shellCommand(ctx, command)
	isolate(cmd, workDir)
	output := &StderrTail{}
	cmd.Stdout, cmd.Stderr = output, output
	cmd.WaitDelay = 5 * time.Second
	family := trackTree(cmd)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start command: %w", err)
	}
	family.started()
	err := cmd.Wait()
	family.release()
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case errors.Is(err, exec.ErrWaitDelay):
		err = nil
	}
	if err != nil {
		return output.String(), fmt.Errorf("run command: %w", err)
	}
	return output.String(), nil
}

func Launch(ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, workDir, name, executable string, args ...string) (Launched, error) {
	stderr := &StderrTail{}
	cmd := command(ctx, executable, args...)
	isolate(cmd, workDir)
	cmd.Stderr = stderr
	cmd.WaitDelay = 5 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Launched{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return Launched{}, err
	}
	family := trackTree(cmd)
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return Launched{}, fmt.Errorf("start %s: %w", name, err)
	}
	family.started()
	return Launched{Cmd: cmd, Stdin: stdin, Stdout: stdout, Stderr: stderr, family: family}, nil
}

type Process[Frame any] struct {
	name    string
	redact  func(string) string
	ctx     context.Context
	cancel  context.CancelFunc
	writing sync.Mutex
	input   *json.Encoder
	family  *tree
	frames  chan Frame
	stderr  *StderrTail
	failure error
	done    chan struct{}
}

func Start[Frame any](ctx context.Context, command func(context.Context, string, ...string) *exec.Cmd, workDir, name string, redact func(string) string, executable string, args ...string) (*Process[Frame], error) {
	ctx, cancel := context.WithCancel(ctx)
	proc, err := Launch(ctx, command, workDir, name, executable, args...)
	if err != nil {
		cancel()
		return nil, err
	}
	p := &Process[Frame]{
		name: name, redact: redact, ctx: ctx, cancel: cancel,
		frames: make(chan Frame, 256), done: make(chan struct{}),
		family: proc.family, stderr: proc.Stderr, input: json.NewEncoder(proc.Stdin),
	}
	context.AfterFunc(ctx, func() {
		_ = proc.Stdin.Close()
		_ = proc.Stdout.Close()
	})
	go p.read(proc.Cmd, json.NewDecoder(proc.Stdout))
	return p, nil
}

func (p *Process[Frame]) read(cmd *exec.Cmd, output *json.Decoder) {
	defer close(p.done)
	defer close(p.frames)
	defer p.family.release()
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

func (p *Process[Frame]) Receive(ctx context.Context) (Frame, error) {
	select {
	case frame, ok := <-p.frames:
		if ok {
			return frame, nil
		}
		<-p.done
		if ctx.Err() != nil {
			return frame, ctx.Err()
		}
		return frame, p.stderr.Explain(p.failure, p.redact)
	case <-ctx.Done():
		var frame Frame
		return frame, ctx.Err()
	}
}

func (p *Process[Frame]) Send(message any) error {
	p.writing.Lock()
	err := p.input.Encode(message)
	p.writing.Unlock()
	if err == nil {
		return nil
	}
	err = fmt.Errorf("write %s request: %w", p.name, err)
	p.Close()
	return p.stderr.Explain(err, p.redact)
}

func (p *Process[Frame]) Stderr() string { return p.stderr.String() }

func (p *Process[Frame]) HoldTree() { p.family.hold() }

func (p *Process[Frame]) Cancel() { p.cancel() }

func (p *Process[Frame]) Alive() bool { return p.ctx.Err() == nil }

func (p *Process[Frame]) Close() {
	p.cancel()
	<-p.done
}

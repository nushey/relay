package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

const DefaultGrace = 5 * time.Second

type Process[Frame any] struct {
	name    string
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

func Start[Frame any](ctx context.Context, spec Spec) (*Process[Frame], error) {
	ctx, cancel := context.WithCancel(ctx)
	proc, err := launch(ctx, spec)
	if err != nil {
		cancel()
		return nil, err
	}
	p := &Process[Frame]{
		name: spec.Name, ctx: ctx, cancel: cancel,
		frames: make(chan Frame, 256), done: make(chan struct{}),
		family: proc.family, stderr: proc.stderr, input: json.NewEncoder(proc.stdin),
	}
	context.AfterFunc(ctx, func() {
		_ = proc.stdin.Close()
		_ = proc.stdout.Close()
	})
	go p.read(proc.cmd, json.NewDecoder(proc.stdout))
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
		return frame, p.stderr.Explain(p.failure)
	case <-ctx.Done():
		var frame Frame
		return frame, ctx.Err()
	}
}

func (p *Process[Frame]) Grace(ctx context.Context, limit time.Duration) (context.Context, func()) {
	wait, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var mu sync.Mutex
	var timer *time.Timer
	finished := false
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		if finished {
			return
		}
		timer = time.AfterFunc(limit, func() {
			mu.Lock()
			defer mu.Unlock()
			if !finished {
				p.cancel()
				cancel()
			}
		})
	})
	return wait, func() {
		stop()
		mu.Lock()
		defer mu.Unlock()
		finished = true
		if timer != nil {
			timer.Stop()
		}
		cancel()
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
	return p.stderr.Explain(err)
}

func (p *Process[Frame]) Stderr() string { return p.stderr.String() }

func (p *Process[Frame]) HoldTree() { p.family.hold() }

func (p *Process[Frame]) Cancel() { p.cancel() }

func (p *Process[Frame]) Alive() bool { return p.ctx.Err() == nil }

func (p *Process[Frame]) Done() <-chan struct{} { return p.done }

func (p *Process[Frame]) Close() {
	p.cancel()
	<-p.done
}

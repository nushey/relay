package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

func Stream(ctx context.Context, spec Spec, grace time.Duration, exchange func(*json.Encoder, *json.Decoder) error, inspections ...func(stderr string) error) error {
	watch := &stderrWatch{inspections: inspections}
	spec.watch = watch
	proc, err := launch(ctx, spec)
	if err != nil {
		return err
	}
	defer proc.stdin.Close()
	defer proc.stdout.Close()
	defer proc.family.release()
	stopRead := context.AfterFunc(ctx, func() { _ = proc.stdout.Close() })
	defer stopRead()

	protocolErr := exchange(json.NewEncoder(proc.stdin), json.NewDecoder(inspectedReader{proc.stdout, watch}))
	_ = proc.stdin.Close()
	if watch.err() != nil {
		_ = proc.family.kill()
	}
	timer := time.AfterFunc(grace, func() {
		_ = proc.family.kill()
		_ = proc.stdout.Close()
	})
	defer timer.Stop()
	_, _ = io.Copy(io.Discard, proc.stdout)
	exitErr := proc.cmd.Wait()
	if ctx.Err() != nil {
		if rejected := watch.err(); rejected != nil {
			return errors.Join(rejected, ctx.Err())
		}
		return ctx.Err()
	}
	if err := watch.err(); err != nil {
		return err
	}
	if protocolErr != nil && !errors.Is(protocolErr, io.EOF) {
		err := fmt.Errorf("%s stream: %w", spec.Name, protocolErr)
		if exitErr != nil {
			return proc.stderr.Explain(err)
		}
		return err
	}
	if exitErr != nil {
		return proc.stderr.Explain(fmt.Errorf("%s process: %w", spec.Name, exitErr))
	}
	if protocolErr != nil {
		return proc.stderr.Explain(fmt.Errorf("%s exited before completing its response", spec.Name))
	}
	return nil
}

type inspectedReader struct {
	output io.Reader
	watch  *stderrWatch
}

func (r inspectedReader) Read(data []byte) (int, error) {
	n, err := r.output.Read(data)
	if rejected := r.watch.err(); rejected != nil {
		return 0, rejected
	}
	return n, err
}

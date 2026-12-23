package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

func Stream(ctx context.Context, spec Spec, grace time.Duration, exchange func(*json.Encoder, *json.Decoder) error) error {
	proc, err := launch(ctx, spec)
	if err != nil {
		return err
	}
	defer proc.stdin.Close()
	defer proc.stdout.Close()
	defer proc.family.release()
	stopRead := context.AfterFunc(ctx, func() { _ = proc.stdout.Close() })
	defer stopRead()

	protocolErr := exchange(json.NewEncoder(proc.stdin), json.NewDecoder(proc.stdout))
	_ = proc.stdin.Close()
	timer := time.AfterFunc(grace, func() {
		_ = proc.family.kill()
		_ = proc.stdout.Close()
	})
	defer timer.Stop()
	_, _ = io.Copy(io.Discard, proc.stdout)
	exitErr := proc.cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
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

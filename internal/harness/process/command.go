package process

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type Spec struct {
	Command          func(context.Context, string, ...string) *exec.Cmd
	Name, Executable string
	Args             []string
	WorkDir          string
	Redact           func(string) string
	watch            *stderrWatch
}

type launched struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *StderrTail
	family *tree
}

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

func launch(ctx context.Context, spec Spec) (launched, error) {
	stderr := &StderrTail{redact: spec.Redact, watch: spec.watch}
	cmd := spec.Command(ctx, spec.Executable, spec.Args...)
	isolate(cmd, spec.WorkDir)
	cmd.Stderr = stderr
	cmd.WaitDelay = 5 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return launched{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return launched{}, err
	}
	family := trackTree(cmd)
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return launched{}, fmt.Errorf("start %s: %w", spec.Name, err)
	}
	family.started()
	return launched{cmd: cmd, stdin: stdin, stdout: drainOutput(stdout), stderr: stderr, family: family}, nil
}

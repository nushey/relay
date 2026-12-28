//go:build unix

package process

import (
	"context"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"time"
)

const reapLimit = 5 * time.Second

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", command)
}

type tree struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	held []int
}

func trackTree(cmd *exec.Cmd) *tree {
	t := &tree{cmd: cmd}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = t.kill
	return t
}

func (t *tree) started() {}

func (t *tree) hold() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.held = append(t.held, descendants(t.cmd.Process.Pid)...)
}

func (t *tree) kill() error {
	t.hold()
	t.mu.Lock()
	defer t.mu.Unlock()
	err := t.cmd.Process.Kill()
	_ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
	for _, pid := range t.held {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	return err
}

func (t *tree) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	targets := append([]int{-t.cmd.Process.Pid}, t.held...)
	for deadline := time.Now().Add(reapLimit); len(targets) != 0 && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		targets = slices.DeleteFunc(targets, func(target int) bool {
			return syscall.Kill(target, syscall.SIGKILL) == syscall.ESRCH
		})
	}
	t.held = nil
}

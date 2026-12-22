package harness

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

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

func (t *tree) release() {}

func descendants(root int) []int {
	entries, _ := os.ReadDir("/proc")
	children := map[int][]int{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat, _ := os.ReadFile("/proc/" + entry.Name() + "/stat")
		fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
		if len(fields) > 1 {
			parent, _ := strconv.Atoi(fields[1])
			children[parent] = append(children[parent], pid)
		}
	}
	found := children[root]
	for i := 0; i < len(found); i++ {
		found = append(found, children[found[i]]...)
	}
	return found
}

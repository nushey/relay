package harness

import (
	"os/exec"
	"sync"

	"golang.org/x/sys/windows"
)

type tree struct {
	mu  sync.Mutex
	cmd *exec.Cmd
	job windows.Handle
}

func trackTree(cmd *exec.Cmd) *tree {
	t := &tree{cmd: cmd}
	cmd.Cancel = t.kill
	return t
}

func (t *tree) started() {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(t.cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, process)
		_ = windows.CloseHandle(process)
	}
	if err != nil {
		_ = windows.CloseHandle(job)
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.job = job
}

func (t *tree) kill() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job != 0 {
		return windows.TerminateJobObject(t.job, 1)
	}
	return t.cmd.Process.Kill()
}

func (t *tree) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job != 0 {
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
}

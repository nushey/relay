package harness

import (
	"context"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const reapLimit = 5 * time.Second

type jobAccounting struct {
	userTime, kernelTime, periodUserTime, periodKernelTime int64
	pageFaults, processes, active, terminated              uint32
}

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /S /C "` + command + `"`}
	return cmd
}

type tree struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	job  windows.Handle
	held []windows.Handle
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
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = windows.CloseHandle(job)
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

func (t *tree) hold() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.held = append(t.held, descendants(uint32(t.cmd.Process.Pid))...)
}

func (t *tree) kill() error {
	t.hold()
	t.mu.Lock()
	defer t.mu.Unlock()
	var err error
	if t.job != 0 {
		err = windows.TerminateJobObject(t.job, 1)
	} else {
		err = t.cmd.Process.Kill()
	}
	for _, process := range t.held {
		_ = windows.TerminateProcess(process, 1)
	}
	return err
}

func (t *tree) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	deadline := time.Now().Add(reapLimit)
	if t.job != 0 {
		_ = windows.TerminateJobObject(t.job, 1)
		for time.Now().Before(deadline) {
			var accounting jobAccounting
			if windows.QueryInformationJobObject(t.job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil) != nil || accounting.active == 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
	for _, process := range t.held {
		_ = windows.TerminateProcess(process, 1)
		_, _ = windows.WaitForSingleObject(process, uint32(max(time.Until(deadline), 0).Milliseconds()))
		_ = windows.CloseHandle(process)
	}
	t.held = nil
}

func descendants(root uint32) []windows.Handle {
	parent, born, err := openProcess(root)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(parent)
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)
	children := map[uint32][]uint32{}
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
	}
	type member struct {
		pid  uint32
		born int64
	}
	var found []windows.Handle
	for pending := []member{{root, born}}; len(pending) != 0; pending = pending[1:] {
		for _, pid := range children[pending[0].pid] {
			process, created, err := openProcess(pid)
			if err != nil {
				continue
			}
			if created < pending[0].born {
				_ = windows.CloseHandle(process)
				continue
			}
			found = append(found, process)
			pending = append(pending, member{pid, created})
		}
	}
	return found
}

func openProcess(pid uint32) (windows.Handle, int64, error) {
	process, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, 0, err
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
		_ = windows.CloseHandle(process)
		return 0, 0, err
	}
	return process, created.Nanoseconds(), nil
}

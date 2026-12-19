//go:build windows

package mcp

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const stdioJobProcessAccess = windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE | windows.PROCESS_SUSPEND_RESUME | windows.SYNCHRONIZE

var stdioResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// prepareStdioProcessForStart creates the child suspended so the job object can
// claim it before it can spawn descendants. The job is what lets Close still
// terminate grandchildren after the direct child has already exited.
func prepareStdioProcessForStart(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
}

// stdioProcessTree owns the Windows Job Object holding one child generation.
// Closing the handle with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE terminates any
// descendants still in the job; a nil receiver is a no-op so platforms without
// jobs can share the same call sites.
type stdioProcessTree struct {
	mu  sync.Mutex
	job windows.Handle
}

// attachStdioProcessTree claims the freshly started suspended child into a
// kill-on-close Job Object and resumes it. If the job cannot be configured the
// child is still resumed (Close then falls back to TerminateCommandTree); only
// a failed resume is returned as an error, because a suspended child can never
// make progress.
func attachStdioProcessTree(cmd *exec.Cmd) (*stdioProcessTree, error) {
	if cmd == nil || cmd.Process == nil {
		return nil, nil
	}
	proc, err := windows.OpenProcess(stdioJobProcessAccess, false, uint32(cmd.Process.Pid))
	if err != nil {
		return nil, fmt.Errorf("open suspended stdio process %d: %w", cmd.Process.Pid, err)
	}
	if proc == 0 || proc == windows.InvalidHandle {
		return nil, fmt.Errorf("open suspended stdio process %d: invalid handle", cmd.Process.Pid)
	}
	var job windows.Handle
	if created, createErr := windows.CreateJobObject(nil, nil); createErr == nil && created != 0 {
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		ret, setErr := windows.SetInformationJobObject(
			created,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		)
		if setErr == nil && ret != 0 {
			if assignErr := windows.AssignProcessToJobObject(created, proc); assignErr == nil {
				job = created
			}
		}
		if job == 0 {
			_ = windows.CloseHandle(created)
		}
	}
	if resumeErr := resumeWindowsProcess(proc); resumeErr != nil {
		_ = windows.TerminateProcess(proc, 1)
		_ = windows.CloseHandle(proc)
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		return nil, fmt.Errorf("resume suspended stdio process: %w", resumeErr)
	}
	if job == 0 {
		_ = windows.CloseHandle(proc)
		return nil, nil
	}
	tree := &stdioProcessTree{job: job}
	go tree.watchProcessExit(proc)
	return tree, nil
}

// reapStdioDescendantsOnExit is a no-op on Windows: closing the Job Object
// handle (JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE) in finishProcess terminates any
// remaining descendants, and watchProcessExit already does so as soon as the
// direct child exits.
func reapStdioDescendantsOnExit(cmd *exec.Cmd, tree *stdioProcessTree) {}

func resumeWindowsProcess(proc windows.Handle) error {
	if err := stdioResumeProcess.Find(); err != nil {
		return fmt.Errorf("locate NtResumeProcess: %w", err)
	}
	status, _, _ := stdioResumeProcess.Call(uintptr(proc))
	if status != 0 {
		return fmt.Errorf("NtResumeProcess returned NTSTATUS 0x%x", uint32(status))
	}
	return nil
}

// watchProcessExit waits for the direct child to exit and then terminates the
// job so descendants that inherited stdio pipes cannot keep Cmd.Wait blocked
// (which would leave the transport looking alive after its server is gone).
// The watcher owns proc and closes it when the wait finishes.
func (t *stdioProcessTree) watchProcessExit(proc windows.Handle) {
	defer func() { _ = windows.CloseHandle(proc) }()
	_, _ = windows.WaitForSingleObject(proc, windows.INFINITE)
	t.terminate()
}

func (t *stdioProcessTree) terminate() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.job != 0 {
		_ = windows.TerminateJobObject(t.job, 1)
	}
	t.mu.Unlock()
}

func (t *stdioProcessTree) close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	job := t.job
	t.job = 0
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
	t.mu.Unlock()
}

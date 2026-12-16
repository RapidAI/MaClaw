//go:build !windows

package guiapp

import (
	"os"
	"os/exec"
	"syscall"
)

func newLocalACPBatCommand(command string, args []string) *exec.Cmd {
	return exec.Command(command, args...)
}

// configureLocalACPCommand puts the agent in its own process group so the
// whole tree can be killed on Close.
func configureLocalACPCommand(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// terminateLocalACPProcessTree kills the agent's process group (children
// included) and falls back to killing the root process.
func terminateLocalACPProcessTree(p *os.Process) {
	if p == nil {
		return
	}
	_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
	_ = p.Kill()
}

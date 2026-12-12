//go:build unix

package screen

import (
	"os/exec"
	"syscall"
)

func configureChildProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminateChildProcess(cmd *exec.Cmd, sig syscall.Signal) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return
	}
	// Signal the entire process group first so Xvfb/x11vnc children do not linger.
	_ = syscall.Kill(-pid, sig)
	_ = cmd.Process.Signal(sig)
}

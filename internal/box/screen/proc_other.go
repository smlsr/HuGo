//go:build !unix

package screen

import (
	"os/exec"
	"syscall"
)

func configureChildProcess(_ *exec.Cmd) {}

func terminateChildProcess(cmd *exec.Cmd, _ syscall.Signal) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

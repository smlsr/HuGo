//go:build unix

package exec

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
}

// killProcessGroup terminates the entire process group (-pgid) while the group
// leader is still un-reaped (preventing PID/PGID reuse). It sends SIGTERM,
// waits up to grace (or until pipesDone closes), and finishes with SIGKILL so
// no child or grandchild in the group survives.
func killProcessGroup(pgid int, grace time.Duration, pipesDone <-chan struct{}) {
	if pgid <= 0 {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	if grace > 0 {
		timer := time.NewTimer(grace)
		select {
		case <-pipesDone:
			timer.Stop()
		case <-timer.C:
		}
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}

// waitProcessGroupGone briefly polls until the kernel reports ESRCH for -pgid
// after the leader has been reaped by cmd.Wait.
func waitProcessGroupGone(pgid int) {
	if pgid <= 0 {
		return
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func exitCodeFromWaitError(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				return 128 + int(ws.Signal())
			}
			return ws.ExitStatus()
		}
		return exitErr.ExitCode()
	}
	return -1
}

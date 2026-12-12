//go:build !unix

package exec

import (
	"errors"
	"os"
	"os/exec"
	"time"
)

func configureProcessGroup(_ *exec.Cmd) {}

func killProcessGroup(pid int, _ time.Duration, _ <-chan struct{}) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

func waitProcessGroupGone(_ int) {}

func exitCodeFromWaitError(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

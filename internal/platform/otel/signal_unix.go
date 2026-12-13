//go:build unix

package otel

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// ErrReloadUnsupported is returned when hot reload via SIGHUP is unsupported
// or not configured, allowing the supervisor to fall back to supervised restart.
var ErrReloadUnsupported = errors.New("otel hot reload unsupported")

// SendSIGHUP sends SIGHUP to pid to trigger collector configuration reload.
func SendSIGHUP(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid collector pid %d", pid)
	}
	if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
		return fmt.Errorf("send SIGHUP to pid %d: %w", pid, err)
	}
	return nil
}

// SendRestartSignal sends SIGUSR1 to the entrypoint supervisor process so it
// performs a supervised restart of otelcol-contrib without dropping healthshim.
func SendRestartSignal(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid collector pid %d", pid)
	}
	if err := syscall.Kill(pid, syscall.SIGUSR1); err != nil {
		return fmt.Errorf("send SIGUSR1 to pid %d: %w", pid, err)
	}
	return nil
}

// ReadPIDFile reads a positive integer PID from path.
func ReadPIDFile(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read pid file %s: %w", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid pid in %s", path)
	}
	return pid, nil
}

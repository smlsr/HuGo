//go:build !unix

package otel

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ErrReloadUnsupported is returned when hot reload via SIGHUP is unsupported
// on the host platform, allowing the supervisor to fall back to restart.
var ErrReloadUnsupported = errors.New("otel hot reload unsupported on this platform")

// SendSIGHUP returns ErrReloadUnsupported on non-Unix platforms.
func SendSIGHUP(_ int) error {
	return ErrReloadUnsupported
}

// SendRestartSignal returns ErrReloadUnsupported on non-Unix platforms.
func SendRestartSignal(_ int) error {
	return ErrReloadUnsupported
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

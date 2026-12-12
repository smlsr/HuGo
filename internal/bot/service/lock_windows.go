//go:build windows

package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	winProcessQueryLimitedInformation = 0x1000
	winStillActive                    = 259
)

type platformLock struct {
	file *os.File
	path string
	pid  int
}

func acquirePlatformLock(dataDir string) (*platformLock, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("service lock: data directory is required")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("service lock: create data dir: %w", err)
	}
	lockPath := filepath.Join(dataDir, pidFileName)

	if running, pid, _ := inspectPlatformLock(dataDir); running {
		return nil, &AlreadyRunningError{PID: pid}
	}

	_ = os.Remove(lockPath)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			pid, _ := readPIDFile(lockPath)
			return nil, &AlreadyRunningError{PID: pid}
		}
		return nil, fmt.Errorf("service lock: create pid file: %w", err)
	}

	pid := os.Getpid()
	if _, err := fmt.Fprintf(f, "%d\n", pid); err != nil {
		_ = f.Close()
		_ = os.Remove(lockPath)
		return nil, fmt.Errorf("service lock: write pid: %w", err)
	}
	_ = f.Sync()
	return &platformLock{file: f, path: lockPath, pid: pid}, nil
}

func (l *platformLock) release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	err := f.Close()
	if cur, rErr := readPIDFile(l.path); rErr == nil && cur == l.pid {
		_ = os.Remove(l.path)
	}
	return err
}

func inspectPlatformLock(dataDir string) (running bool, pid int, source string) {
	lockPath := filepath.Join(dataDir, pidFileName)
	p, err := readPIDFile(lockPath)
	if err != nil || p <= 0 {
		return false, 0, ""
	}
	if isProcessAlive(p) {
		return true, p, "pid_file"
	}
	return false, 0, ""
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(winProcessQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == winStillActive
}

func readPIDFile(path string) (int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return 0, errors.New("empty pid file")
	}
	return strconv.Atoi(s)
}

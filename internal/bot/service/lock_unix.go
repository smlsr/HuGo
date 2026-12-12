//go:build !windows

package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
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
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("service lock: open pid file: %w", err)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			pid := readPIDWithRetry(lockPath)
			return nil, &AlreadyRunningError{PID: pid}
		}
		return nil, fmt.Errorf("service lock: flock: %w", err)
	}

	pid := os.Getpid()
	if err := f.Truncate(0); err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, fmt.Errorf("service lock: truncate pid file: %w", err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, fmt.Errorf("service lock: seek pid file: %w", err)
	}
	if _, err := fmt.Fprintf(f, "%d\n", pid); err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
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
	if cur, err := readPIDFile(l.path); err == nil && cur == l.pid {
		_ = os.Remove(l.path)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return f.Close()
}

func inspectPlatformLock(dataDir string) (running bool, pid int, source string) {
	lockPath := filepath.Join(dataDir, pidFileName)
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, 0, ""
		}
		if p, pErr := readPIDFile(lockPath); pErr == nil && p > 0 && isProcessAlive(p) {
			return true, p, "pid_file"
		}
		return false, 0, ""
	}
	defer func() { _ = f.Close() }()

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return true, readPIDWithRetry(lockPath), "pid_lock"
		}
		return false, 0, ""
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)

	if p, pErr := readPIDFile(lockPath); pErr == nil && p > 0 && p != os.Getpid() && isProcessAlive(p) {
		return true, p, "pid_file"
	}
	return false, 0, ""
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func readPIDWithRetry(path string) int {
	for i := 0; i < 10; i++ {
		if pid, err := readPIDFile(path); err == nil && pid > 0 {
			return pid
		}
		time.Sleep(5 * time.Millisecond)
	}
	return 0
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

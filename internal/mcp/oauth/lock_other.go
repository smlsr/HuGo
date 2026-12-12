//go:build !unix

package mcpoauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type fileLock struct {
	file *os.File
	path string
}

// acquireFileLock provides best-effort cross-process lock coordination on
// non-Unix platforms using exclusive lock-file creation with stale cleanup.
func acquireFileLock(ctx context.Context, lockDir, key string) (*fileLock, error) {
	if lockDir == "" {
		return nil, nil
	}
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, fmt.Errorf("mcp oauth: create lock dir: %w", err)
	}
	sum := sha256.Sum256([]byte(key))
	lockPath := filepath.Join(lockDir, hex.EncodeToString(sum[:16])+".lock")

	backoff := 5 * time.Millisecond
	const maxBackoff = 50 * time.Millisecond
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err == nil {
			return &fileLock{file: f, path: lockPath}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("mcp oauth: open lock file: %w", err)
		}
		if info, statErr := os.Stat(lockPath); statErr == nil && time.Since(info.ModTime()) > 2*time.Minute {
			_ = os.Remove(lockPath)
			continue
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctxDone(ctx):
			timer.Stop()
			return nil, ctx.Err()
		}
		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

func (l *fileLock) release() {
	if l == nil {
		return
	}
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	if l.path != "" {
		_ = os.Remove(l.path)
		l.path = ""
	}
}

func ctxDone(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	return ctx.Done()
}

//go:build unix

package mcpoauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type fileLock struct {
	file *os.File
}

// acquireFileLock acquires an exclusive cross-process advisory lock (flock)
// scoped to key under lockDir, polling with bounded backoff so context
// cancellation is honored promptly without leaking goroutines.
//
// The lock file is intentionally left on disk after unlock to preserve inode
// identity across concurrent openers on Unix filesystems.
func acquireFileLock(ctx context.Context, lockDir, key string) (*fileLock, error) {
	if lockDir == "" {
		return nil, nil
	}
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, fmt.Errorf("mcp oauth: create lock dir: %w", err)
	}
	sum := sha256.Sum256([]byte(key))
	lockPath := filepath.Join(lockDir, hex.EncodeToString(sum[:16])+".lock")

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("mcp oauth: open lock file: %w", err)
	}

	backoff := 2 * time.Millisecond
	const maxBackoff = 25 * time.Millisecond
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &fileLock{file: f}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("mcp oauth: flock: %w", err)
		}
		if ctx != nil && ctx.Err() != nil {
			_ = f.Close()
			return nil, ctx.Err()
		}

		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctxDone(ctx):
			timer.Stop()
			_ = f.Close()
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
	if l == nil || l.file == nil {
		return
	}
	f := l.file
	l.file = nil
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

func ctxDone(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	return ctx.Done()
}

//go:build !windows

// Package ipc provides cross-platform local IPC (Unix domain sockets on
// POSIX systems, Windows named pipes on Windows) using Go standard library
// packages only so thin CLI binaries can dial hugod without importing SQLite
// or OpenTelemetry.
package ipc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultSocketPath returns the default local IPC endpoint for dataDir on Unix.
func DefaultSocketPath(dataDir string) string {
	return filepath.Join(dataDir, "hugod.sock")
}

// Listen binds a Unix domain socket at socketPath with owner-only (0600)
// permissions. If a stale socket file exists from a crashed process it is
// removed safely; if another process is actively listening or if socketPath
// points to a non-socket file, Listen returns an error without clobbering it.
func Listen(socketPath string) (net.Listener, func(), error) {
	socketPath = strings.TrimSpace(socketPath)
	if socketPath == "" {
		return nil, nil, errors.New("hugod: socket path must not be empty")
	}

	parent := filepath.Dir(socketPath)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, nil, fmt.Errorf("hugod: create socket directory %q: %w", parent, err)
	}

	if fi, err := os.Lstat(socketPath); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, nil, fmt.Errorf("hugod: socket path %q exists and is not a Unix socket", socketPath)
		}
		conn, dialErr := net.DialTimeout("unix", socketPath, 250*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return nil, nil, fmt.Errorf("hugod: another process is already listening on %q", socketPath)
		}
		if rmErr := os.Remove(socketPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("hugod: remove stale socket %q: %w", socketPath, rmErr)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("hugod: stat socket path %q: %w", socketPath, err)
	}

	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, nil, fmt.Errorf("hugod: listen unix %q: %w", socketPath, err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(socketPath)
		return nil, nil, fmt.Errorf("hugod: chmod socket %q: %w", socketPath, err)
	}

	cleanup := func() {
		_ = ln.Close()
		_ = os.Remove(socketPath)
	}
	return ln, cleanup, nil
}

// Dial dials a Unix domain socket at socketPath.
func Dial(ctx context.Context, socketPath string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", strings.TrimSpace(socketPath))
}

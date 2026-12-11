package app

import (
	"context"
	"net"

	"github.com/hugo-ai/hugo/internal/bot/app/ipc"
)

// DefaultSocketPath returns the default local IPC endpoint for dataDir
// (Unix domain socket on POSIX systems, named pipe on Windows).
func DefaultSocketPath(dataDir string) string {
	return ipc.DefaultSocketPath(dataDir)
}

// ListenIPC creates a local-only IPC listener (0600 Unix domain socket or
// Windows named pipe).
func ListenIPC(socketPath string) (net.Listener, func(), error) {
	return ipc.Listen(socketPath)
}

// DialIPC connects to hugod's local IPC endpoint.
func DialIPC(ctx context.Context, socketPath string) (net.Conn, error) {
	return ipc.Dial(ctx, socketPath)
}

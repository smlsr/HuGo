//go:build windows

package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	pipeAccessDuplex       = 0x00000003
	pipeTypeByte           = 0x00000000
	pipeReadmodeByte       = 0x00000000
	pipeWait               = 0x00000000
	pipeRejectRemoteClient = 0x00000008
	pipeUnlimitedInstances = 255
	errPipeConnected       = syscall.Errno(535)
	errPipeBusy            = syscall.Errno(231)
	pipeBufSize            = 65536
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procCreateNamedPipeW    = kernel32.NewProc("CreateNamedPipeW")
	procConnectNamedPipe    = kernel32.NewProc("ConnectNamedPipe")
	procDisconnectNamedPipe = kernel32.NewProc("DisconnectNamedPipe")
	procWaitNamedPipeW      = kernel32.NewProc("WaitNamedPipeW")
	procFlushFileBuffers    = kernel32.NewProc("FlushFileBuffers")
	procCancelIoEx          = kernel32.NewProc("CancelIoEx")
)

// DefaultSocketPath returns the default Windows named pipe path for hugod.
func DefaultSocketPath(_ string) string {
	return `\\.\pipe\hugod`
}

// ListenIPC creates a local-only Windows named pipe listener.
func ListenIPC(pipePath string) (net.Listener, func(), error) {
	pipePath = normalizePipePath(pipePath)
	if pipePath == "" {
		return nil, nil, errors.New("hugod: named pipe path must not be empty")
	}

	first, err := createNamedPipe(pipePath)
	if err != nil {
		return nil, nil, fmt.Errorf("hugod: create named pipe %q: %w", pipePath, err)
	}

	ln := &namedPipeListener{
		path:    pipePath,
		pending: first,
	}
	cleanup := func() {
		_ = ln.Close()
	}
	return ln, cleanup, nil
}

// DialIPC connects to a Windows named pipe at pipePath.
func DialIPC(ctx context.Context, pipePath string) (net.Conn, error) {
	pipePath = normalizePipePath(pipePath)
	if pipePath == "" {
		return nil, errors.New("hugod: named pipe path must not be empty")
	}
	namePtr, err := syscall.UTF16PtrFromString(pipePath)
	if err != nil {
		return nil, err
	}

	for {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		h, createErr := syscall.CreateFile(
			namePtr,
			syscall.GENERIC_READ|syscall.GENERIC_WRITE,
			0,
			nil,
			syscall.OPEN_EXISTING,
			0,
			0,
		)
		if createErr == nil {
			return &namedPipeConn{
				file: os.NewFile(uintptr(h), pipePath),
				addr: namedPipeAddr(pipePath),
			}, nil
		}
		if createErr != errPipeBusy {
			return nil, createErr
		}
		_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(250))
	}
}

func normalizePipePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, `\\.\pipe\`) {
		return trimmed
	}
	name := strings.TrimLeft(strings.ReplaceAll(trimmed, "/", `\`), `\`)
	return `\\.\pipe\` + name
}

func createNamedPipe(pipePath string) (syscall.Handle, error) {
	namePtr, err := syscall.UTF16PtrFromString(pipePath)
	if err != nil {
		return syscall.InvalidHandle, err
	}
	r, _, callErr := procCreateNamedPipeW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(pipeAccessDuplex),
		uintptr(pipeTypeByte|pipeReadmodeByte|pipeWait|pipeRejectRemoteClient),
		uintptr(pipeUnlimitedInstances),
		uintptr(pipeBufSize),
		uintptr(pipeBufSize),
		0,
		0,
	)
	h := syscall.Handle(r)
	if h == syscall.InvalidHandle {
		return syscall.InvalidHandle, callErr
	}
	return h, nil
}

type namedPipeAddr string

func (a namedPipeAddr) Network() string { return "pipe" }
func (a namedPipeAddr) String() string  { return string(a) }

type namedPipeListener struct {
	path    string
	mu      sync.Mutex
	closed  bool
	pending syscall.Handle
	active  syscall.Handle
}

func (l *namedPipeListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, net.ErrClosed
	}
	h := l.pending
	l.pending = syscall.InvalidHandle
	if h == syscall.InvalidHandle {
		var err error
		h, err = createNamedPipe(l.path)
		if err != nil {
			l.mu.Unlock()
			return nil, err
		}
	}
	l.active = h
	l.mu.Unlock()

	r, _, callErr := procConnectNamedPipe.Call(uintptr(h), 0)

	l.mu.Lock()
	l.active = syscall.InvalidHandle
	closed := l.closed
	l.mu.Unlock()

	if r == 0 && callErr != errPipeConnected {
		_ = syscall.CloseHandle(h)
		if closed {
			return nil, net.ErrClosed
		}
		return nil, callErr
	}

	return &namedPipeConn{
		file:   os.NewFile(uintptr(h), l.path),
		addr:   namedPipeAddr(l.path),
		server: true,
	}, nil
}

func (l *namedPipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	pending := l.pending
	l.pending = syscall.InvalidHandle
	active := l.active
	l.mu.Unlock()

	if pending != syscall.InvalidHandle {
		_ = syscall.CloseHandle(pending)
	}
	if active != syscall.InvalidHandle {
		_, _, _ = procCancelIoEx.Call(uintptr(active), 0)
		_ = syscall.CloseHandle(active)
	}
	return nil
}

func (l *namedPipeListener) Addr() net.Addr {
	return namedPipeAddr(l.path)
}

type namedPipeConn struct {
	file   *os.File
	addr   namedPipeAddr
	server bool
}

func (c *namedPipeConn) Read(b []byte) (int, error)  { return c.file.Read(b) }
func (c *namedPipeConn) Write(b []byte) (int, error) { return c.file.Write(b) }
func (c *namedPipeConn) Close() error {
	if c.server {
		_, _, _ = procFlushFileBuffers.Call(c.file.Fd())
		_, _, _ = procDisconnectNamedPipe.Call(c.file.Fd())
	}
	return c.file.Close()
}
func (c *namedPipeConn) LocalAddr() net.Addr                { return c.addr }
func (c *namedPipeConn) RemoteAddr() net.Addr               { return c.addr }
func (c *namedPipeConn) SetDeadline(_ time.Time) error      { return nil }
func (c *namedPipeConn) SetReadDeadline(_ time.Time) error  { return nil }
func (c *namedPipeConn) SetWriteDeadline(_ time.Time) error { return nil }

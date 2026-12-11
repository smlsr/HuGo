//go:build windows

package ipc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	pipeAccessDuplex          = 0x00000003
	fileFlagFirstPipeInstance = 0x00080000
	fileFlagOverlapped        = 0x40000000
	pipeTypeByte              = 0x00000000
	pipeReadmodeByte          = 0x00000000
	pipeWait                  = 0x00000000
	pipeRejectRemoteClient    = 0x00000008
	pipeUnlimitedInstances    = 255
	pipeBufSize               = 65536

	sddlRevision1 = 1
	// Owner-only protected DACL: allow full access to Owner Rights, Local System,
	// and Builtin Administrators; deny Everyone/remote principals.
	pipeOwnerSDDL = "D:P(A;;GA;;;OW)(A;;GA;;;SY)(A;;GA;;;BA)"

	errPipeConnected   = syscall.Errno(535)
	errPipeBusy        = syscall.Errno(231)
	errBrokenPipe      = syscall.Errno(109)
	errNoData          = syscall.Errno(232)
	errOperationAbort  = syscall.Errno(995)
	errHandleEOF       = syscall.Errno(38)
	windowsInfinite    = 0xFFFFFFFF
	waitObject0        = 0x00000000
	waitTimeout        = 0x00000102
	waitFailed         = 0xFFFFFFFF
	dialBusyWaitStepMS = 50
)

var (
	kernel32                   = syscall.NewLazyDLL("kernel32.dll")
	procCreateNamedPipeW       = kernel32.NewProc("CreateNamedPipeW")
	procConnectNamedPipe       = kernel32.NewProc("ConnectNamedPipe")
	procWaitNamedPipeW         = kernel32.NewProc("WaitNamedPipeW")
	procCancelIoEx             = kernel32.NewProc("CancelIoEx")
	procCreateEventW           = kernel32.NewProc("CreateEventW")
	procSetEvent               = kernel32.NewProc("SetEvent")
	procWaitForMultipleObjects = kernel32.NewProc("WaitForMultipleObjects")
	procGetOverlappedResult    = kernel32.NewProc("GetOverlappedResult")
	procReadFile               = kernel32.NewProc("ReadFile")
	procWriteFile              = kernel32.NewProc("WriteFile")
	advapi32                   = syscall.NewLazyDLL("advapi32.dll")
	procConvertStringSDToSDW   = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
)

// DefaultSocketPath returns the default Windows named pipe path for hugod.
func DefaultSocketPath(_ string) string {
	return `\\.\pipe\hugod`
}

// Listen creates a local-only, owner-restricted, overlapped Windows named pipe listener.
func Listen(pipePath string) (net.Listener, func(), error) {
	pipePath = normalizePipePath(pipePath)
	if pipePath == "" {
		return nil, nil, errors.New("hugod: named pipe path must not be empty")
	}

	first, err := createNamedPipe(pipePath, true)
	if err != nil {
		return nil, nil, fmt.Errorf("hugod: create named pipe %q: %w", pipePath, err)
	}

	closeEv, err := createEvent(true)
	if err != nil {
		_ = syscall.CloseHandle(first)
		return nil, nil, fmt.Errorf("hugod: create pipe close event: %w", err)
	}

	ln := &namedPipeListener{
		path:    pipePath,
		pending: first,
		closeEv: closeEv,
	}
	cleanup := func() {
		_ = ln.Close()
	}
	return ln, cleanup, nil
}

// Dial connects to an overlapped Windows named pipe at pipePath.
func Dial(ctx context.Context, pipePath string) (net.Conn, error) {
	pipePath = normalizePipePath(pipePath)
	if pipePath == "" {
		return nil, errors.New("hugod: named pipe path must not be empty")
	}
	namePtr, err := syscall.UTF16PtrFromString(pipePath)
	if err != nil {
		return nil, err
	}

	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		h, createErr := syscall.CreateFile(
			namePtr,
			syscall.GENERIC_READ|syscall.GENERIC_WRITE,
			0,
			nil,
			syscall.OPEN_EXISTING,
			fileFlagOverlapped,
			0,
		)
		if createErr == nil {
			conn, err := newNamedPipeConn(h, pipePath, false)
			if err != nil {
				_ = syscall.CloseHandle(h)
				return nil, err
			}
			return conn, nil
		}
		if createErr != errPipeBusy {
			return nil, createErr
		}
		waitMS := uint32(dialBusyWaitStepMS)
		if ctx != nil {
			if dl, ok := ctx.Deadline(); ok {
				rem := time.Until(dl)
				if rem <= 0 {
					return nil, context.DeadlineExceeded
				}
				if ms := rem.Milliseconds(); ms > 0 && ms < int64(waitMS) {
					waitMS = uint32(ms)
				}
			}
		}
		_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(waitMS))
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

func buildOwnerSecurityDescriptor() (uintptr, error) {
	sddlPtr, err := syscall.UTF16PtrFromString(pipeOwnerSDDL)
	if err != nil {
		return 0, err
	}
	var sdPtr uintptr
	r, _, callErr := procConvertStringSDToSDW.Call(
		uintptr(unsafe.Pointer(sddlPtr)),
		uintptr(sddlRevision1),
		uintptr(unsafe.Pointer(&sdPtr)),
		0,
	)
	if r == 0 {
		return 0, fmt.Errorf("ConvertStringSecurityDescriptorToSecurityDescriptorW: %w", callErr)
	}
	return sdPtr, nil
}

func createNamedPipe(pipePath string, firstInstance bool) (syscall.Handle, error) {
	namePtr, err := syscall.UTF16PtrFromString(pipePath)
	if err != nil {
		return syscall.InvalidHandle, err
	}
	sdPtr, err := buildOwnerSecurityDescriptor()
	if err != nil {
		return syscall.InvalidHandle, err
	}
	defer func() {
		_, _ = syscall.LocalFree(syscall.Handle(sdPtr))
	}()

	sa := syscall.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(syscall.SecurityAttributes{})),
		SecurityDescriptor: sdPtr,
		InheritHandle:      0,
	}

	openMode := uint32(pipeAccessDuplex | fileFlagOverlapped)
	if firstInstance {
		openMode |= fileFlagFirstPipeInstance
	}

	r, _, callErr := procCreateNamedPipeW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(openMode),
		uintptr(pipeTypeByte|pipeReadmodeByte|pipeWait|pipeRejectRemoteClient),
		uintptr(pipeUnlimitedInstances),
		uintptr(pipeBufSize),
		uintptr(pipeBufSize),
		0,
		uintptr(unsafe.Pointer(&sa)),
	)
	h := syscall.Handle(r)
	if h == syscall.InvalidHandle {
		return syscall.InvalidHandle, callErr
	}
	return h, nil
}

func createEvent(manualReset bool) (syscall.Handle, error) {
	mr := uintptr(0)
	if manualReset {
		mr = 1
	}
	r, _, callErr := procCreateEventW.Call(0, mr, 0, 0)
	if r == 0 {
		return 0, callErr
	}
	return syscall.Handle(r), nil
}

type namedPipeAddr string

func (a namedPipeAddr) Network() string { return "pipe" }
func (a namedPipeAddr) String() string  { return string(a) }

type pipeTimeoutError struct {
	op string
}

func (e *pipeTimeoutError) Error() string   { return fmt.Sprintf("named pipe %s: i/o timeout", e.op) }
func (e *pipeTimeoutError) Timeout() bool   { return true }
func (e *pipeTimeoutError) Temporary() bool { return true }
func (e *pipeTimeoutError) Unwrap() error   { return os.ErrDeadlineExceeded }

type namedPipeListener struct {
	path     string
	mu       sync.Mutex
	closed   bool
	activeIO int
	pending  syscall.Handle
	closeEv  syscall.Handle
}

func (l *namedPipeListener) endOp() {
	l.mu.Lock()
	l.activeIO--
	shouldFinalize := l.closed && l.activeIO == 0
	pending := syscall.InvalidHandle
	closeEv := syscall.Handle(0)
	if shouldFinalize {
		pending = l.pending
		l.pending = syscall.InvalidHandle
		closeEv = l.closeEv
		l.closeEv = 0
	}
	l.mu.Unlock()

	if pending != syscall.InvalidHandle {
		_ = syscall.CloseHandle(pending)
	}
	if closeEv != 0 {
		_ = syscall.CloseHandle(closeEv)
	}
}

func (l *namedPipeListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, net.ErrClosed
	}
	h := l.pending
	l.pending = syscall.InvalidHandle
	closeEv := l.closeEv
	l.activeIO++
	l.mu.Unlock()
	defer l.endOp()

	if h == syscall.InvalidHandle {
		var err error
		h, err = createNamedPipe(l.path, false)
		if err != nil {
			return nil, err
		}
	}

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = syscall.CloseHandle(h)
		return nil, net.ErrClosed
	}
	l.mu.Unlock()

	connectEv, err := createEvent(true)
	if err != nil {
		_ = syscall.CloseHandle(h)
		return nil, err
	}
	defer func() { _ = syscall.CloseHandle(connectEv) }()

	ov := &syscall.Overlapped{HEvent: connectEv}
	var pinner runtime.Pinner
	pinner.Pin(ov)
	defer func() {
		runtime.KeepAlive(ov)
		pinner.Unpin()
	}()

	r, _, callErr := procConnectNamedPipe.Call(uintptr(h), uintptr(unsafe.Pointer(ov)))
	if r == 0 {
		switch callErr {
		case errPipeConnected:
			// Client connected between CreateNamedPipeW and ConnectNamedPipe.
		case syscall.ERROR_IO_PENDING:
			handles := [2]syscall.Handle{connectEv, closeEv}
			waitRes, _, waitErr := procWaitForMultipleObjects.Call(
				uintptr(len(handles)),
				uintptr(unsafe.Pointer(&handles[0])),
				0,
				uintptr(windowsInfinite),
			)
			if waitRes == waitObject0+1 {
				_, _, _ = procCancelIoEx.Call(uintptr(h), uintptr(unsafe.Pointer(ov)))
				var dummy uint32
				_, _, _ = procGetOverlappedResult.Call(uintptr(h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(&dummy)), 1)
				_ = syscall.CloseHandle(h)
				return nil, net.ErrClosed
			}
			if waitRes != waitObject0 {
				_, _, _ = procCancelIoEx.Call(uintptr(h), uintptr(unsafe.Pointer(ov)))
				var dummy uint32
				_, _, _ = procGetOverlappedResult.Call(uintptr(h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(&dummy)), 1)
				_ = syscall.CloseHandle(h)
				return nil, waitErr
			}
			var dummy uint32
			gr, _, grErr := procGetOverlappedResult.Call(uintptr(h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(&dummy)), 1)
			if gr == 0 {
				_ = syscall.CloseHandle(h)
				l.mu.Lock()
				closed := l.closed
				l.mu.Unlock()
				if closed {
					return nil, net.ErrClosed
				}
				return nil, grErr
			}
		default:
			_ = syscall.CloseHandle(h)
			l.mu.Lock()
			closed := l.closed
			l.mu.Unlock()
			if closed {
				return nil, net.ErrClosed
			}
			return nil, callErr
		}
	}

	// Pre-allocate the next listening instance so back-to-back clients never see
	// ERROR_FILE_NOT_FOUND while this connection is being handed to http.Server.
	l.mu.Lock()
	if !l.closed && l.pending == syscall.InvalidHandle {
		if nextH, nextErr := createNamedPipe(l.path, false); nextErr == nil {
			l.pending = nextH
		}
	}
	l.mu.Unlock()

	conn, err := newNamedPipeConn(h, l.path, true)
	if err != nil {
		_ = syscall.CloseHandle(h)
		return nil, err
	}
	return conn, nil
}

func (l *namedPipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	l.activeIO++
	closeEv := l.closeEv
	pending := l.pending
	l.pending = syscall.InvalidHandle
	l.mu.Unlock()
	defer l.endOp()

	if closeEv != 0 {
		_, _, _ = procSetEvent.Call(uintptr(closeEv))
	}
	if pending != syscall.InvalidHandle {
		_ = syscall.CloseHandle(pending)
	}
	return nil
}

func (l *namedPipeListener) Addr() net.Addr {
	return namedPipeAddr(l.path)
}

type namedPipeConn struct {
	addr   namedPipeAddr
	server bool

	mu              sync.Mutex
	h               syscall.Handle
	closed          bool
	activeIO        int
	closeEv         syscall.Handle
	readDeadline    time.Time
	readDeadlineEv  syscall.Handle
	writeDeadline   time.Time
	writeDeadlineEv syscall.Handle

	readMu  sync.Mutex
	writeMu sync.Mutex
}

func newNamedPipeConn(h syscall.Handle, pipePath string, server bool) (*namedPipeConn, error) {
	closeEv, err := createEvent(true)
	if err != nil {
		return nil, err
	}
	readEv, err := createEvent(false)
	if err != nil {
		_ = syscall.CloseHandle(closeEv)
		return nil, err
	}
	writeEv, err := createEvent(false)
	if err != nil {
		_ = syscall.CloseHandle(readEv)
		_ = syscall.CloseHandle(closeEv)
		return nil, err
	}
	return &namedPipeConn{
		addr:            namedPipeAddr(pipePath),
		server:          server,
		h:               h,
		closeEv:         closeEv,
		readDeadlineEv:  readEv,
		writeDeadlineEv: writeEv,
	}, nil
}

func (c *namedPipeConn) beginIO() (syscall.Handle, syscall.Handle, syscall.Handle, syscall.Handle, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.h == syscall.InvalidHandle {
		return syscall.InvalidHandle, 0, 0, 0, net.ErrClosed
	}
	c.activeIO++
	return c.h, c.closeEv, c.readDeadlineEv, c.writeDeadlineEv, nil
}

func (c *namedPipeConn) endIO() {
	c.mu.Lock()
	c.activeIO--
	shouldClose := c.closed && c.activeIO == 0
	var h, closeEv, readEv, writeEv syscall.Handle
	if shouldClose {
		h = c.h
		c.h = syscall.InvalidHandle
		closeEv = c.closeEv
		c.closeEv = 0
		readEv = c.readDeadlineEv
		c.readDeadlineEv = 0
		writeEv = c.writeDeadlineEv
		c.writeDeadlineEv = 0
	}
	c.mu.Unlock()

	if shouldClose {
		if h != syscall.InvalidHandle {
			_ = syscall.CloseHandle(h)
		}
		if closeEv != 0 {
			_ = syscall.CloseHandle(closeEv)
		}
		if readEv != 0 {
			_ = syscall.CloseHandle(readEv)
		}
		if writeEv != 0 {
			_ = syscall.CloseHandle(writeEv)
		}
	}
}

func (c *namedPipeConn) getDeadline(isWrite bool) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if isWrite {
		return c.writeDeadline
	}
	return c.readDeadline
}

func (c *namedPipeConn) Read(b []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	return c.doOverlappedIO(b, false)
}

func (c *namedPipeConn) Write(b []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.doOverlappedIO(b, true)
}

func (c *namedPipeConn) doOverlappedIO(b []byte, isWrite bool) (int, error) {
	h, closeEv, readEv, writeEv, err := c.beginIO()
	if err != nil {
		return 0, err
	}
	defer c.endIO()

	opName := "read"
	deadlineEv := readEv
	ioProc := procReadFile
	if isWrite {
		opName = "write"
		deadlineEv = writeEv
		ioProc = procWriteFile
	}

	if dl := c.getDeadline(isWrite); !dl.IsZero() && !time.Now().Before(dl) {
		return 0, &pipeTimeoutError{op: opName}
	}
	if len(b) == 0 {
		return 0, nil
	}

	ev, err := createEvent(true)
	if err != nil {
		return 0, err
	}
	defer func() { _ = syscall.CloseHandle(ev) }()

	ioLen := len(b)
	const maxChunk = 1 << 30
	if ioLen > maxChunk {
		ioLen = maxChunk
	}
	// Allocate a dedicated heap buffer and pin both &ioBuf[0] and ov for the
	// entire lifetime of the overlapped kernel request (until GetOverlappedResult
	// returns) so Go's GC and stack mover can never collect or relocate them.
	ioBuf := make([]byte, ioLen)
	if isWrite {
		copy(ioBuf, b[:ioLen])
	}
	ov := &syscall.Overlapped{HEvent: ev}

	var pinner runtime.Pinner
	pinner.Pin(&ioBuf[0])
	pinner.Pin(ov)
	defer func() {
		runtime.KeepAlive(ioBuf)
		runtime.KeepAlive(ov)
		pinner.Unpin()
	}()

	finishRead := func(done uint32) int {
		n := int(done)
		if n > ioLen {
			n = ioLen
		}
		if !isWrite && n > 0 {
			copy(b[:n], ioBuf[:n])
		}
		return n
	}

	var done uint32

	// Pass uintptr(unsafe.Pointer(...)) inline inside Call() so uintptrescapes
	// holds, and pass 0 for lpNumberOfBytesTransferred per MSDN when using
	// OVERLAPPED, then retrieve the byte count via GetOverlappedResult.
	r, _, callErr := ioProc.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&ioBuf[0])),
		uintptr(ioLen),
		0,
		uintptr(unsafe.Pointer(ov)),
	)
	if r != 0 {
		gr, _, grErr := procGetOverlappedResult.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(ov)),
			uintptr(unsafe.Pointer(&done)),
			1,
		)
		if gr != 0 {
			return finishRead(done), nil
		}
		return 0, mapPipeErr(grErr, isWrite)
	}
	if callErr != syscall.ERROR_IO_PENDING {
		return 0, mapPipeErr(callErr, isWrite)
	}

	handles := [3]syscall.Handle{ev, closeEv, deadlineEv}
	timedOut := false
	closed := false

	for {
		timeoutMS := uint32(windowsInfinite)
		if dl := c.getDeadline(isWrite); !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				timedOut = true
				break
			}
			ms := rem.Milliseconds()
			if ms < 1 {
				ms = 1
			}
			if ms > 0x7FFFFFFF {
				ms = 0x7FFFFFFF
			}
			timeoutMS = uint32(ms)
		}

		waitRes, _, waitErr := procWaitForMultipleObjects.Call(
			uintptr(len(handles)),
			uintptr(unsafe.Pointer(&handles[0])),
			0,
			uintptr(timeoutMS),
		)
		switch waitRes {
		case waitObject0:
			gr, _, grErr := procGetOverlappedResult.Call(
				uintptr(h),
				uintptr(unsafe.Pointer(ov)),
				uintptr(unsafe.Pointer(&done)),
				1,
			)
			if gr != 0 {
				return finishRead(done), nil
			}
			return 0, mapPipeErr(grErr, isWrite)
		case waitObject0 + 1:
			closed = true
			goto cancelOp
		case waitObject0 + 2:
			// Deadline changed; re-evaluate remaining wait time.
			continue
		case waitTimeout:
			timedOut = true
			goto cancelOp
		default:
			_, _, _ = procCancelIoEx.Call(uintptr(h), uintptr(unsafe.Pointer(ov)))
			_, _, _ = procGetOverlappedResult.Call(uintptr(h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(&done)), 1)
			if waitRes == waitFailed {
				return 0, waitErr
			}
			return 0, fmt.Errorf("named pipe %s: unexpected wait result %d", opName, waitRes)
		}
	}

cancelOp:
	_, _, _ = procCancelIoEx.Call(uintptr(h), uintptr(unsafe.Pointer(ov)))
	// Always block on GetOverlappedResult before unpinning ioBuf/ov and closing
	// ev so the kernel has finished writing to them before Go reclaims memory.
	gr, _, grErr := procGetOverlappedResult.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(ov)),
		uintptr(unsafe.Pointer(&done)),
		1,
	)
	if gr != 0 {
		return finishRead(done), nil
	}
	if closed {
		return 0, net.ErrClosed
	}
	if timedOut {
		return 0, &pipeTimeoutError{op: opName}
	}
	return 0, mapPipeErr(grErr, isWrite)
}

func mapPipeErr(err error, isWrite bool) error {
	if err == nil {
		return nil
	}
	if !isWrite && (err == errBrokenPipe || err == errHandleEOF) {
		return io.EOF
	}
	if err == errOperationAbort {
		return net.ErrClosed
	}
	if err == errNoData {
		return net.ErrClosed
	}
	return err
}

func (c *namedPipeConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.activeIO++
	h := c.h
	closeEv := c.closeEv
	c.mu.Unlock()
	defer c.endIO()

	if closeEv != 0 {
		_, _, _ = procSetEvent.Call(uintptr(closeEv))
	}
	if h != syscall.InvalidHandle {
		_, _, _ = procCancelIoEx.Call(uintptr(h), 0)
	}
	return nil
}

func (c *namedPipeConn) LocalAddr() net.Addr  { return c.addr }
func (c *namedPipeConn) RemoteAddr() net.Addr { return c.addr }

func (c *namedPipeConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	c.readDeadline = t
	c.writeDeadline = t
	if c.readDeadlineEv != 0 {
		_, _, _ = procSetEvent.Call(uintptr(c.readDeadlineEv))
	}
	if c.writeDeadlineEv != 0 {
		_, _, _ = procSetEvent.Call(uintptr(c.writeDeadlineEv))
	}
	return nil
}

func (c *namedPipeConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	c.readDeadline = t
	if c.readDeadlineEv != 0 {
		_, _, _ = procSetEvent.Call(uintptr(c.readDeadlineEv))
	}
	return nil
}

func (c *namedPipeConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	c.writeDeadline = t
	if c.writeDeadlineEv != 0 {
		_, _, _ = procSetEvent.Call(uintptr(c.writeDeadlineEv))
	}
	return nil
}

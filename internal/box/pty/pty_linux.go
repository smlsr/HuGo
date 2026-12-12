//go:build linux

package pty

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

type linuxWinsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

type linuxPTY struct {
	master *os.File
	cmd    *exec.Cmd
	pid    int
}

func startOSPTY(shell []string, cwd string, env []string, cols, rows uint16) (osPTY, error) {
	if len(shell) == 0 {
		return nil, fmt.Errorf("pty: shell command required")
	}

	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("pty: open /dev/ptmx: %w", err)
	}

	cleanupMaster := true
	defer func() {
		if cleanupMaster {
			_ = master.Close()
		}
	}()

	var ptn uint32
	if err := controlFile(master, func(fd uintptr) error {
		var unlock int32
		if _, _, errno := syscall.Syscall(
			syscall.SYS_IOCTL,
			fd,
			uintptr(syscall.TIOCSPTLCK),
			uintptr(unsafe.Pointer(&unlock)),
		); errno != 0 {
			return fmt.Errorf("pty: unlock pts: %w", errno)
		}
		if _, _, errno := syscall.Syscall(
			syscall.SYS_IOCTL,
			fd,
			uintptr(syscall.TIOCGPTN),
			uintptr(unsafe.Pointer(&ptn)),
		); errno != 0 {
			return fmt.Errorf("pty: query pts number: %w", errno)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	if err := setMasterWinsize(master, cols, rows); err != nil {
		return nil, err
	}

	slavePath := fmt.Sprintf("/dev/pts/%d", ptn)
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("pty: open slave %s: %w", slavePath, err)
	}
	defer func() { _ = slave.Close() }()

	cmd := exec.Command(shell[0], shell[1:]...)
	cmd.Dir = cwd
	cmd.Env = env
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("pty: start shell %q: %w", shell[0], err)
	}

	cleanupMaster = false
	return &linuxPTY{
		master: master,
		cmd:    cmd,
		pid:    cmd.Process.Pid,
	}, nil
}

func controlFile(f *os.File, fn func(fd uintptr) error) error {
	raw, err := f.SyscallConn()
	if err != nil {
		return fmt.Errorf("pty: syscall conn: %w", err)
	}
	var opErr error
	if err := raw.Control(func(fd uintptr) {
		opErr = fn(fd)
	}); err != nil {
		return err
	}
	return opErr
}

func setMasterWinsize(master *os.File, cols, rows uint16) error {
	ws := linuxWinsize{Row: rows, Col: cols}
	return controlFile(master, func(fd uintptr) error {
		if _, _, errno := syscall.Syscall(
			syscall.SYS_IOCTL,
			fd,
			uintptr(syscall.TIOCSWINSZ),
			uintptr(unsafe.Pointer(&ws)),
		); errno != 0 {
			return fmt.Errorf("pty: set winsize: %w", errno)
		}
		return nil
	})
}

func getMasterWinsize(master *os.File) (cols, rows uint16, err error) {
	var ws linuxWinsize
	err = controlFile(master, func(fd uintptr) error {
		if _, _, errno := syscall.Syscall(
			syscall.SYS_IOCTL,
			fd,
			uintptr(syscall.TIOCGWINSZ),
			uintptr(unsafe.Pointer(&ws)),
		); errno != 0 {
			return fmt.Errorf("pty: get winsize: %w", errno)
		}
		return nil
	})
	return ws.Col, ws.Row, err
}

func (p *linuxPTY) Read(buf []byte) (int, error) {
	n, err := p.master.Read(buf)
	if err != nil && errors.Is(err, syscall.EIO) {
		return n, os.ErrClosed
	}
	return n, err
}

func (p *linuxPTY) Write(buf []byte) (int, error) {
	return p.master.Write(buf)
}

func (p *linuxPTY) Resize(cols, rows uint16) error {
	return setMasterWinsize(p.master, cols, rows)
}

func (p *linuxPTY) Size() (uint16, uint16, error) {
	return getMasterWinsize(p.master)
}

func (p *linuxPTY) PID() int {
	return p.pid
}

func (p *linuxPTY) Terminate() {
	if p.pid > 0 {
		// Signal the entire process group created via Setsid.
		_ = syscall.Kill(-p.pid, syscall.SIGHUP)
		_ = syscall.Kill(-p.pid, syscall.SIGTERM)
	}
}

func (p *linuxPTY) Kill() {
	if p.pid > 0 {
		_ = syscall.Kill(-p.pid, syscall.SIGKILL)
	}
}

func (p *linuxPTY) CloseMaster() error {
	return p.master.Close()
}

func (p *linuxPTY) Wait() (int, error) {
	err := p.cmd.Wait()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return -1, err
}

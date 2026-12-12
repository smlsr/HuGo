package screen

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultDisplayBase    = 20
	maxDisplayScanRange   = 200
	defaultStartTimeout   = 5 * time.Second
	defaultCaptureTimeout = 3 * time.Second
	defaultInputTimeout   = 5 * time.Second
	maxInputTextBytes     = 16 * 1024
	maxWheelClicks        = 20
	maxRFBNameBytes       = 64 * 1024
	maxRFBFrameBytes      = 64 * 1024 * 1024
)

var safeKeysymRE = regexp.MustCompile(`^[A-Za-z0-9_+]+$`)

// DisplayHandle describes a running per-bot display and its optional loopback VNC server.
type DisplayHandle struct {
	BotID   string
	Display string
	Width   int
	Height  int
	VNCAddr string
}

// BrowserFrameSource supplies CDP screencast frames for ScreenModeBrowser when
// wired by BOX-CHROME / BRW-LIVE. When nil, ScreenModeBrowser falls back to the
// bot's desktop display capture.
type BrowserFrameSource func(ctx context.Context, botID string) ([]byte, string, int, int, error)

// Backend abstracts OS-level display, VNC, frame capture, and input injection so
// Service can run with real Xvfb/x11vnc/xdotool inside the companion computer
// image or with deterministic fakes in hermetic unit tests.
type Backend interface {
	// EnsureDisplay lazily starts (or reuses) the display for botID.
	// When needVNC is true, loopback x11vnc is also started if not running.
	EnsureDisplay(ctx context.Context, botID string, width, height int, needVNC bool) (DisplayHandle, error)
	// StopDisplay stops the display and VNC server for botID if running.
	StopDisplay(botID string) error
	// CaptureFrame captures a single encoded frame for the given display and mode.
	CaptureFrame(ctx context.Context, handle DisplayHandle, mode ports.ScreenMode) (data []byte, format string, width, height int, err error)
	// DispatchInput injects a pointer or keyboard event into handle's display.
	DispatchInput(ctx context.Context, handle DisplayHandle, req ports.InputRequest) error
	// Close stops all displays and child processes owned by the backend.
	Close() error
}

// OSBackendConfig configures the production Xvfb + x11vnc + xdotool backend.
type OSBackendConfig struct {
	XvfbBin            string
	X11VNCBin          string
	XdotoolBin         string
	DisplayBase        int
	StartTimeout       time.Duration
	CaptureTimeout     time.Duration
	InputTimeout       time.Duration
	BrowserFrameSource BrowserFrameSource
}

type managedProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (p *managedProcess) alive() bool {
	if p == nil || p.done == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *managedProcess) stop() {
	if p == nil || p.cmd == nil {
		return
	}
	if !p.alive() {
		return
	}
	terminateChildProcess(p.cmd, syscall.SIGTERM)
	select {
	case <-p.done:
		return
	case <-time.After(1500 * time.Millisecond):
	}
	terminateChildProcess(p.cmd, syscall.SIGKILL)
	select {
	case <-p.done:
	case <-time.After(1500 * time.Millisecond):
	}
}

type osDisplay struct {
	handle     DisplayHandle
	displayNum int
	xvfb       *managedProcess
	x11vnc     *managedProcess
}

// OSBackend manages lazy per-bot Xvfb displays, loopback x11vnc servers, RFB
// frame capture, and xdotool pointer/keyboard injection.
type OSBackend struct {
	xvfbBin            string
	x11vncBin          string
	xdotoolBin         string
	displayBase        int
	startTimeout       time.Duration
	captureTimeout     time.Duration
	inputTimeout       time.Duration
	browserFrameSource BrowserFrameSource

	mu        sync.Mutex
	closed    bool
	displays  map[string]*osDisplay
	usedNums  map[int]bool
	botStarts map[string]*sync.Mutex
}

// NewOSBackend creates an OSBackend configured with sane defaults.
func NewOSBackend(cfg OSBackendConfig) *OSBackend {
	xvfb := strings.TrimSpace(cfg.XvfbBin)
	if xvfb == "" {
		xvfb = "Xvfb"
	}
	vnc := strings.TrimSpace(cfg.X11VNCBin)
	if vnc == "" {
		vnc = "x11vnc"
	}
	xdotool := strings.TrimSpace(cfg.XdotoolBin)
	if xdotool == "" {
		xdotool = "xdotool"
	}
	base := cfg.DisplayBase
	if base <= 0 {
		base = defaultDisplayBase
	}
	startTimeout := cfg.StartTimeout
	if startTimeout <= 0 {
		startTimeout = defaultStartTimeout
	}
	captureTimeout := cfg.CaptureTimeout
	if captureTimeout <= 0 {
		captureTimeout = defaultCaptureTimeout
	}
	inputTimeout := cfg.InputTimeout
	if inputTimeout <= 0 {
		inputTimeout = defaultInputTimeout
	}
	return &OSBackend{
		xvfbBin:            xvfb,
		x11vncBin:          vnc,
		xdotoolBin:         xdotool,
		displayBase:        base,
		startTimeout:       startTimeout,
		captureTimeout:     captureTimeout,
		inputTimeout:       inputTimeout,
		browserFrameSource: cfg.BrowserFrameSource,
		displays:           make(map[string]*osDisplay),
		usedNums:           make(map[int]bool),
		botStarts:          make(map[string]*sync.Mutex),
	}
}

func (b *OSBackend) botStartLock(botID string) *sync.Mutex {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, ok := b.botStarts[botID]
	if !ok {
		m = &sync.Mutex{}
		b.botStarts[botID] = m
	}
	return m
}

// EnsureDisplay lazily starts Xvfb (and loopback x11vnc when needVNC is true) for botID.
func (b *OSBackend) EnsureDisplay(ctx context.Context, botID string, width, height int, needVNC bool) (DisplayHandle, error) {
	if err := ctx.Err(); err != nil {
		return DisplayHandle{}, err
	}
	if width <= 0 {
		width = defaultWidth
	}
	if height <= 0 {
		height = defaultHeight
	}

	botMu := b.botStartLock(botID)
	botMu.Lock()
	defer botMu.Unlock()

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return DisplayHandle{}, ports.ErrComputerNotRunning
	}
	existing := b.displays[botID]
	if existing != nil && existing.xvfb.alive() {
		if !needVNC || (existing.x11vnc != nil && existing.x11vnc.alive() && existing.handle.VNCAddr != "") {
			h := existing.handle
			b.mu.Unlock()
			return h, nil
		}
		// Existing Xvfb is alive; need to lazily start x11vnc for it.
		dispStr := existing.handle.Display
		b.mu.Unlock()

		vncProc, vncAddr, err := b.startX11VNC(ctx, dispStr)
		if err != nil {
			return DisplayHandle{}, err
		}
		b.mu.Lock()
		if b.closed || b.displays[botID] != existing {
			b.mu.Unlock()
			vncProc.stop()
			return DisplayHandle{}, ports.ErrComputerNotRunning
		}
		if existing.x11vnc != nil {
			existing.x11vnc.stop()
		}
		existing.x11vnc = vncProc
		existing.handle.VNCAddr = vncAddr
		h := existing.handle
		b.mu.Unlock()
		return h, nil
	}

	// Reclaim dead display slot if a previous Xvfb crashed.
	if existing != nil {
		if existing.x11vnc != nil {
			existing.x11vnc.stop()
		}
		delete(b.displays, botID)
		delete(b.usedNums, existing.displayNum)
	}

	dispNum, err := b.allocateDisplayNumLocked()
	if err != nil {
		b.mu.Unlock()
		return DisplayHandle{}, err
	}
	b.usedNums[dispNum] = true
	b.mu.Unlock()

	displayStr := fmt.Sprintf(":%d", dispNum)
	xvfbProc, err := b.startXvfb(ctx, dispNum, displayStr, width, height)
	if err != nil {
		b.mu.Lock()
		delete(b.usedNums, dispNum)
		b.mu.Unlock()
		return DisplayHandle{}, err
	}

	var vncProc *managedProcess
	var vncAddr string
	if needVNC {
		vncProc, vncAddr, err = b.startX11VNC(ctx, displayStr)
		if err != nil {
			xvfbProc.stop()
			b.mu.Lock()
			delete(b.usedNums, dispNum)
			b.mu.Unlock()
			return DisplayHandle{}, err
		}
	}

	handle := DisplayHandle{
		BotID:   botID,
		Display: displayStr,
		Width:   width,
		Height:  height,
		VNCAddr: vncAddr,
	}

	b.mu.Lock()
	if b.closed {
		delete(b.usedNums, dispNum)
		b.mu.Unlock()
		if vncProc != nil {
			vncProc.stop()
		}
		xvfbProc.stop()
		return DisplayHandle{}, ports.ErrComputerNotRunning
	}
	b.displays[botID] = &osDisplay{
		handle:     handle,
		displayNum: dispNum,
		xvfb:       xvfbProc,
		x11vnc:     vncProc,
	}
	b.mu.Unlock()

	return handle, nil
}

func (b *OSBackend) allocateDisplayNumLocked() (int, error) {
	for offset := 0; offset < maxDisplayScanRange; offset++ {
		num := b.displayBase + offset
		if b.usedNums[num] {
			continue
		}
		if _, err := os.Stat(fmt.Sprintf("/tmp/.X11-unix/X%d", num)); err == nil {
			continue
		}
		if _, err := os.Stat(fmt.Sprintf("/tmp/.X%d-lock", num)); err == nil {
			continue
		}
		return num, nil
	}
	return 0, errors.New("screen: no available Xvfb display numbers")
}

func (b *OSBackend) startXvfb(ctx context.Context, dispNum int, displayStr string, width, height int) (*managedProcess, error) {
	binPath, err := exec.LookPath(b.xvfbBin)
	if err != nil {
		return nil, fmt.Errorf("screen: Xvfb binary not found: %w", err)
	}

	args := []string{
		displayStr,
		"-screen", "0", fmt.Sprintf("%dx%dx24", width, height),
		"-nolisten", "tcp",
		"-ac",
		"-noreset",
	}
	cmd := exec.Command(binPath, args...)
	cmd.Env = sanitizedDisplayEnv(displayStr)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	configureChildProcess(cmd)

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("screen: start Xvfb %s: %w", displayStr, err)
	}

	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	proc := &managedProcess{cmd: cmd, done: done}

	sockPath := fmt.Sprintf("/tmp/.X11-unix/X%d", dispNum)
	deadline := time.NewTimer(b.startTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	for {
		if _, err := os.Stat(sockPath); err == nil {
			return proc, nil
		}
		select {
		case <-ctx.Done():
			proc.stop()
			return nil, ctx.Err()
		case <-done:
			return nil, fmt.Errorf("screen: Xvfb %s exited before becoming ready", displayStr)
		case <-deadline.C:
			proc.stop()
			return nil, fmt.Errorf("screen: timed out waiting for Xvfb %s socket", displayStr)
		case <-ticker.C:
		}
	}
}

func (b *OSBackend) startX11VNC(ctx context.Context, displayStr string) (*managedProcess, string, error) {
	binPath, err := exec.LookPath(b.x11vncBin)
	if err != nil {
		return nil, "", fmt.Errorf("screen: x11vnc binary not found: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		port, err := pickFreeLoopbackPort()
		if err != nil {
			return nil, "", err
		}
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		args := []string{
			"-display", displayStr,
			"-listen", "127.0.0.1",
			"-localhost",
			"-rfbport", strconv.Itoa(port),
			"-forever",
			"-shared",
			"-nopw",
			"-noxdamage",
			"-quiet",
		}
		cmd := exec.Command(binPath, args...)
		cmd.Env = sanitizedDisplayEnv(displayStr)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		configureChildProcess(cmd)

		if err := cmd.Start(); err != nil {
			lastErr = fmt.Errorf("screen: start x11vnc on %s: %w", displayStr, err)
			continue
		}

		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		proc := &managedProcess{cmd: cmd, done: done}

		if err := waitTCPReady(ctx, addr, done, b.startTimeout); err != nil {
			proc.stop()
			lastErr = fmt.Errorf("screen: wait for x11vnc %s: %w", addr, err)
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			continue
		}
		return proc, addr, nil
	}
	return nil, "", lastErr
}

// StopDisplay terminates x11vnc and Xvfb for botID.
func (b *OSBackend) StopDisplay(botID string) error {
	b.mu.Lock()
	d, ok := b.displays[botID]
	if ok {
		delete(b.displays, botID)
		delete(b.usedNums, d.displayNum)
	}
	b.mu.Unlock()
	if !ok {
		return nil
	}
	if d.x11vnc != nil {
		d.x11vnc.stop()
	}
	if d.xvfb != nil {
		d.xvfb.stop()
	}
	return nil
}

// Close terminates every running display and VNC server managed by OSBackend.
func (b *OSBackend) Close() error {
	b.mu.Lock()
	b.closed = true
	toStop := make([]*osDisplay, 0, len(b.displays))
	for k, d := range b.displays {
		toStop = append(toStop, d)
		delete(b.displays, k)
		delete(b.usedNums, d.displayNum)
	}
	b.mu.Unlock()

	for _, d := range toStop {
		if d.x11vnc != nil {
			d.x11vnc.stop()
		}
		if d.xvfb != nil {
			d.xvfb.stop()
		}
	}
	return nil
}

// CaptureFrame grabs a PNG frame from CDP (if configured for browser mode) or
// from loopback x11vnc via RFC 6143 RFB 3.8.
func (b *OSBackend) CaptureFrame(ctx context.Context, handle DisplayHandle, mode ports.ScreenMode) ([]byte, string, int, int, error) {
	if mode == ports.ScreenModeBrowser && b.browserFrameSource != nil {
		return b.browserFrameSource(ctx, handle.BotID)
	}
	if handle.VNCAddr == "" {
		return nil, "", 0, 0, errors.New("screen: no VNC server attached to display")
	}
	capCtx, cancel := context.WithTimeout(ctx, b.captureTimeout)
	defer cancel()
	data, w, h, err := CaptureRFBFrame(capCtx, handle.VNCAddr)
	if err != nil {
		return nil, "", 0, 0, err
	}
	return data, "png", w, h, nil
}

// DispatchInput injects a validated pointer or keyboard event via xdotool.
func (b *OSBackend) DispatchInput(ctx context.Context, handle DisplayHandle, req ports.InputRequest) error {
	args, err := BuildXdotoolArgs(req)
	if err != nil {
		return err
	}
	binPath, err := exec.LookPath(b.xdotoolBin)
	if err != nil {
		return fmt.Errorf("screen: xdotool binary not found: %w", err)
	}
	inCtx, cancel := context.WithTimeout(ctx, b.inputTimeout)
	defer cancel()

	cmd := exec.CommandContext(inCtx, binPath, args...)
	cmd.Env = sanitizedDisplayEnv(handle.Display)
	cmd.Stdout = io.Discard
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("screen: xdotool %s failed: %w", req.Kind, err)
	}
	return nil
}

// BuildXdotoolArgs validates req and constructs safe, flag-injection-proof
// arguments for exec.Command("xdotool", args...).
func BuildXdotoolArgs(req ports.InputRequest) ([]string, error) {
	if req.X < 0 || req.Y < 0 {
		return nil, fmt.Errorf("%w: negative coordinates are not allowed", ports.ErrInvalidInput)
	}

	mods, err := normalizeModifiers(req.Modifiers)
	if err != nil {
		return nil, err
	}

	switch req.Kind {
	case ports.InputKindMouseMove:
		return []string{"mousemove", "--sync", "--", strconv.Itoa(req.X), strconv.Itoa(req.Y)}, nil

	case ports.InputKindMouseDown:
		btn, err := normalizeMouseButton(req.Button)
		if err != nil {
			return nil, err
		}
		return wrapModifiers(mods, []string{
			"mousemove", "--sync", "--", strconv.Itoa(req.X), strconv.Itoa(req.Y),
			"mousedown", btn,
		}), nil

	case ports.InputKindMouseUp:
		btn, err := normalizeMouseButton(req.Button)
		if err != nil {
			return nil, err
		}
		return wrapModifiers(mods, []string{
			"mousemove", "--sync", "--", strconv.Itoa(req.X), strconv.Itoa(req.Y),
			"mouseup", btn,
		}), nil

	case ports.InputKindClick:
		btn, err := normalizeMouseButton(req.Button)
		if err != nil {
			return nil, err
		}
		if len(mods) == 0 {
			return []string{
				"mousemove", "--sync", "--", strconv.Itoa(req.X), strconv.Itoa(req.Y),
				"click", "--clearmodifiers", btn,
			}, nil
		}
		return wrapModifiers(mods, []string{
			"mousemove", "--sync", "--", strconv.Itoa(req.X), strconv.Itoa(req.Y),
			"click", btn,
		}), nil

	case ports.InputKindWheel:
		if req.DeltaX == 0 && req.DeltaY == 0 {
			return nil, fmt.Errorf("%w: wheel event requires non-zero delta_x or delta_y", ports.ErrInvalidInput)
		}
		args := []string{"mousemove", "--sync", "--", strconv.Itoa(req.X), strconv.Itoa(req.Y)}
		if req.DeltaY != 0 {
			btn := "5" // scroll down
			repeat := req.DeltaY
			if repeat < 0 {
				btn = "4" // scroll up
				repeat = -repeat
			}
			if repeat > maxWheelClicks {
				repeat = maxWheelClicks
			}
			args = append(args, "click", "--repeat", strconv.Itoa(repeat), btn)
		}
		if req.DeltaX != 0 {
			btn := "7" // scroll right
			repeat := req.DeltaX
			if repeat < 0 {
				btn = "6" // scroll left
				repeat = -repeat
			}
			if repeat > maxWheelClicks {
				repeat = maxWheelClicks
			}
			args = append(args, "click", "--repeat", strconv.Itoa(repeat), btn)
		}
		return wrapModifiers(mods, args), nil

	case ports.InputKindKeyDown:
		key, err := validateKeysym(req.Key)
		if err != nil {
			return nil, err
		}
		return wrapModifiers(mods, []string{"keydown", "--", key}), nil

	case ports.InputKindKeyUp:
		key, err := validateKeysym(req.Key)
		if err != nil {
			return nil, err
		}
		return wrapModifiers(mods, []string{"keyup", "--", key}), nil

	case ports.InputKindType:
		if req.Text == "" {
			return nil, fmt.Errorf("%w: type event requires non-empty text", ports.ErrInvalidInput)
		}
		if len(req.Text) > maxInputTextBytes {
			return nil, fmt.Errorf("%w: type text exceeds %d bytes", ports.ErrInvalidInput, maxInputTextBytes)
		}
		if strings.ContainsRune(req.Text, '\x00') {
			return nil, fmt.Errorf("%w: type text cannot contain NUL bytes", ports.ErrInvalidInput)
		}
		return []string{"type", "--clearmodifiers", "--delay", "0", "--", req.Text}, nil

	default:
		return nil, fmt.Errorf("%w: unsupported input kind %q", ports.ErrInvalidInput, req.Kind)
	}
}

func normalizeMouseButton(btn string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(btn)) {
	case "", "left", "1":
		return "1", nil
	case "middle", "2":
		return "2", nil
	case "right", "3":
		return "3", nil
	default:
		return "", fmt.Errorf("%w: invalid mouse button %q", ports.ErrInvalidInput, btn)
	}
}

func normalizeModifiers(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, m := range raw {
		var mapped string
		switch strings.ToLower(strings.TrimSpace(m)) {
		case "ctrl", "control":
			mapped = "Control_L"
		case "shift":
			mapped = "Shift_L"
		case "alt":
			mapped = "Alt_L"
		case "meta", "super":
			mapped = "Super_L"
		default:
			return nil, fmt.Errorf("%w: invalid modifier %q", ports.ErrInvalidInput, m)
		}
		if !seen[mapped] {
			seen[mapped] = true
			out = append(out, mapped)
		}
	}
	return out, nil
}

func wrapModifiers(mods []string, body []string) []string {
	if len(mods) == 0 {
		return body
	}
	args := make([]string, 0, len(body)+len(mods)*4)
	for _, m := range mods {
		args = append(args, "keydown", "--", m)
	}
	args = append(args, body...)
	for i := len(mods) - 1; i >= 0; i-- {
		args = append(args, "keyup", "--", mods[i])
	}
	return args
}

func validateKeysym(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > 64 {
		return "", fmt.Errorf("%w: key must be 1..64 characters", ports.ErrInvalidInput)
	}
	if strings.HasPrefix(key, "-") || !safeKeysymRE.MatchString(key) {
		return "", fmt.Errorf("%w: invalid key symbol", ports.ErrInvalidInput)
	}
	return key, nil
}

// sanitizedDisplayEnv builds a minimal child process environment with DISPLAY set
// and without leaking daemon tokens, API keys, or secrets.
func sanitizedDisplayEnv(display string) []string {
	env := []string{"DISPLAY=" + display}
	for _, key := range []string{"PATH", "HOME", "USER", "LANG", "LC_ALL", "TZ", "XAUTHORITY", "XDG_RUNTIME_DIR"} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}

func pickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("screen: allocate loopback port: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func waitTCPReady(ctx context.Context, addr string, procDone <-chan struct{}, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	dialer := &net.Dialer{Timeout: 150 * time.Millisecond}
	for {
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-procDone:
			return errors.New("process exited before listening")
		case <-deadline.C:
			return errors.New("timed out waiting for TCP listener")
		case <-ticker.C:
		}
	}
}

// CaptureRFBFrame connects to a loopback RFB 3.8 / VNC server (such as x11vnc
// started with -localhost -listen 127.0.0.1 -nopw), captures a single full
// framebuffer update using Raw encoding, and encodes it as PNG.
func CaptureRFBFrame(ctx context.Context, addr string) ([]byte, int, int, error) {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("screen: dial rfb %s: %w", addr, err)
	}
	defer conn.Close()

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(defaultCaptureTimeout))
	}
	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	defer stopCancel()

	// 1. ProtocolVersion handshake (12 bytes each direction).
	var srvVer [12]byte
	if _, err := io.ReadFull(conn, srvVer[:]); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb read version: %w", err)
	}
	if !bytes.HasPrefix(srvVer[:], []byte("RFB ")) {
		return nil, 0, 0, errors.New("screen: invalid rfb protocol banner")
	}
	if _, err := conn.Write([]byte("RFB 003.008\n")); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb write version: %w", err)
	}

	// 2. Security handshake (RFB 3.8: SecurityType None = 1 on loopback).
	var numSec [1]byte
	if _, err := io.ReadFull(conn, numSec[:]); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb read security count: %w", err)
	}
	if numSec[0] == 0 {
		return nil, 0, 0, errors.New("screen: rfb server rejected connection")
	}
	secTypes := make([]byte, int(numSec[0]))
	if _, err := io.ReadFull(conn, secTypes); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb read security types: %w", err)
	}
	hasNone := false
	for _, st := range secTypes {
		if st == 1 {
			hasNone = true
			break
		}
	}
	if !hasNone {
		return nil, 0, 0, errors.New("screen: rfb server does not allow loopback None security")
	}
	if _, err := conn.Write([]byte{1}); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb select security type: %w", err)
	}
	var secResult uint32
	if err := binary.Read(conn, binary.BigEndian, &secResult); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb read security result: %w", err)
	}
	if secResult != 0 {
		return nil, 0, 0, fmt.Errorf("screen: rfb security result %d", secResult)
	}

	// 3. ClientInit (shared-flag = 1).
	if _, err := conn.Write([]byte{1}); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb write client init: %w", err)
	}

	// 4. ServerInit: width(2), height(2), pixel-format(16), name-length(4), name(n).
	var initHdr [24]byte
	if _, err := io.ReadFull(conn, initHdr[:]); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb read server init: %w", err)
	}
	fbWidth := int(binary.BigEndian.Uint16(initHdr[0:2]))
	fbHeight := int(binary.BigEndian.Uint16(initHdr[2:4]))
	nameLen := binary.BigEndian.Uint32(initHdr[20:24])
	if fbWidth <= 0 || fbHeight <= 0 || fbWidth > 8192 || fbHeight > 8192 {
		return nil, 0, 0, fmt.Errorf("screen: rfb invalid framebuffer size %dx%d", fbWidth, fbHeight)
	}
	if int64(fbWidth)*int64(fbHeight)*4 > maxRFBFrameBytes {
		return nil, 0, 0, errors.New("screen: rfb framebuffer exceeds maximum allowed size")
	}
	if nameLen > maxRFBNameBytes {
		return nil, 0, 0, errors.New("screen: rfb desktop name too large")
	}
	if nameLen > 0 {
		if _, err := io.CopyN(io.Discard, conn, int64(nameLen)); err != nil {
			return nil, 0, 0, fmt.Errorf("screen: rfb read desktop name: %w", err)
		}
	}

	// 5. SetPixelFormat (msg 0): 32bpp, depth 24, little-endian, true-color,
	// R shift 0, G shift 8, B shift 16 => directly matches Go image.RGBA byte order.
	var setPF [20]byte
	setPF[0] = 0 // SetPixelFormat
	setPF[4] = 32
	setPF[5] = 24
	setPF[6] = 0 // big-endian-flag = 0 (little-endian)
	setPF[7] = 1 // true-colour-flag = 1
	binary.BigEndian.PutUint16(setPF[8:10], 255)
	binary.BigEndian.PutUint16(setPF[10:12], 255)
	binary.BigEndian.PutUint16(setPF[12:14], 255)
	setPF[14] = 0  // red-shift
	setPF[15] = 8  // green-shift
	setPF[16] = 16 // blue-shift
	if _, err := conn.Write(setPF[:]); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb set pixel format: %w", err)
	}

	// 6. SetEncodings (msg 2): Raw (0) only.
	var setEnc [8]byte
	setEnc[0] = 2
	binary.BigEndian.PutUint16(setEnc[2:4], 1)
	binary.BigEndian.PutUint32(setEnc[4:8], 0)
	if _, err := conn.Write(setEnc[:]); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb set encodings: %w", err)
	}

	// 7. FramebufferUpdateRequest (msg 3): full non-incremental update.
	var fbuReq [10]byte
	fbuReq[0] = 3
	fbuReq[1] = 0 // incremental = 0
	binary.BigEndian.PutUint16(fbuReq[2:4], 0)
	binary.BigEndian.PutUint16(fbuReq[4:6], 0)
	binary.BigEndian.PutUint16(fbuReq[6:8], uint16(fbWidth))
	binary.BigEndian.PutUint16(fbuReq[8:10], uint16(fbHeight))
	if _, err := conn.Write(fbuReq[:]); err != nil {
		return nil, 0, 0, fmt.Errorf("screen: rfb request framebuffer: %w", err)
	}

	// 8. Read server messages until FramebufferUpdate (msg 0).
	img := image.NewRGBA(image.Rect(0, 0, fbWidth, fbHeight))
	for {
		var msgType [1]byte
		if _, err := io.ReadFull(conn, msgType[:]); err != nil {
			return nil, 0, 0, fmt.Errorf("screen: rfb read message type: %w", err)
		}
		switch msgType[0] {
		case 0: // FramebufferUpdate
			var hdr [3]byte
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return nil, 0, 0, fmt.Errorf("screen: rfb read fbu header: %w", err)
			}
			numRects := int(binary.BigEndian.Uint16(hdr[1:3]))
			for i := 0; i < numRects; i++ {
				var rh [12]byte
				if _, err := io.ReadFull(conn, rh[:]); err != nil {
					return nil, 0, 0, fmt.Errorf("screen: rfb read rect header: %w", err)
				}
				rx := int(binary.BigEndian.Uint16(rh[0:2]))
				ry := int(binary.BigEndian.Uint16(rh[2:4]))
				rw := int(binary.BigEndian.Uint16(rh[4:6]))
				rhgt := int(binary.BigEndian.Uint16(rh[6:8]))
				enc := int32(binary.BigEndian.Uint32(rh[8:12]))
				if enc != 0 {
					return nil, 0, 0, fmt.Errorf("screen: rfb unexpected encoding %d", enc)
				}
				if rx+rw > fbWidth || ry+rhgt > fbHeight {
					return nil, 0, 0, errors.New("screen: rfb rectangle out of bounds")
				}
				rowBytes := rw * 4
				rowBuf := make([]byte, rowBytes)
				for y := 0; y < rhgt; y++ {
					if _, err := io.ReadFull(conn, rowBuf); err != nil {
						return nil, 0, 0, fmt.Errorf("screen: rfb read pixels: %w", err)
					}
					dstOff := img.PixOffset(rx, ry+y)
					for px := 0; px < rw; px++ {
						srcOff := px * 4
						img.Pix[dstOff+srcOff] = rowBuf[srcOff]
						img.Pix[dstOff+srcOff+1] = rowBuf[srcOff+1]
						img.Pix[dstOff+srcOff+2] = rowBuf[srcOff+2]
						img.Pix[dstOff+srcOff+3] = 0xff
					}
				}
			}
			var out bytes.Buffer
			if err := png.Encode(&out, img); err != nil {
				return nil, 0, 0, fmt.Errorf("screen: encode png: %w", err)
			}
			return out.Bytes(), fbWidth, fbHeight, nil

		case 1: // SetColourMapEntries: pad(1), first(2), count(2), count*6 bytes
			var hdr [5]byte
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return nil, 0, 0, err
			}
			cnt := int64(binary.BigEndian.Uint16(hdr[3:5]))
			if _, err := io.CopyN(io.Discard, conn, cnt*6); err != nil {
				return nil, 0, 0, err
			}

		case 2: // Bell (no payload)
			continue

		case 3: // ServerCutText: pad(3), len(4), text(len)
			var hdr [7]byte
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return nil, 0, 0, err
			}
			cutLen := binary.BigEndian.Uint32(hdr[3:7])
			if cutLen > maxRFBNameBytes {
				return nil, 0, 0, errors.New("screen: rfb server cut text too large")
			}
			if _, err := io.CopyN(io.Discard, conn, int64(cutLen)); err != nil {
				return nil, 0, 0, err
			}

		default:
			return nil, 0, 0, fmt.Errorf("screen: rfb unsupported server message %d", msgType[0])
		}
	}
}

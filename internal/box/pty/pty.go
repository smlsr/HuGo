// Package pty implements the hugo-boxd interactive terminal (PTY) RPC service
// (BOX-PTY, docs/spec/DESIGN.md, docs/spec/PORTS.md).
//
// Each session allocates a real OS pseudo-terminal confined to BoxHomeDir,
// supports live window resizing (TIOCSWINSZ), closes automatically after
// DefaultIdleTimeout (30 minutes) of inactivity, and writes start and end
// audit events attributed to the requesting actor.
package pty

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultIdleTimeout is the inactivity duration after which an interactive
	// PTY session is automatically closed and audited (BOX-PTY AC-2).
	DefaultIdleTimeout = 30 * time.Minute

	// DefaultCols and DefaultRows are applied when PTYOpenRequest leaves dimensions unset.
	DefaultCols uint16 = 80
	DefaultRows uint16 = 24

	// MaxDimension caps terminal width and height to prevent abusive ioctl payloads.
	MaxDimension uint16 = 1000

	// MethodPTYInput writes raw terminal bytes to an open PTY session.
	MethodPTYInput = "pty.input"

	// MethodPTYClose closes an open PTY session explicitly.
	MethodPTYClose = "pty.close"

	// NotifyPTYStarted is emitted on the pty.open stream immediately after session creation.
	NotifyPTYStarted = "pty.started"

	// NotifyPTYChunk is emitted on the pty.open stream for each PTY output chunk.
	NotifyPTYChunk = "pty.chunk"

	ptyLogEvent = "box.box_pty"

	// AuditActionStart and AuditActionEnd identify PTY session audit records.
	AuditActionStart = "pty.session.start"
	AuditActionEnd   = "pty.session.end"

	defaultReadBufSize = 4096
	defaultOutputQueue = 64
	terminateGrace     = 500 * time.Millisecond
	auditWriteTimeout  = 5 * time.Second
)

// AuditKind distinguishes the lifecycle phase of a PTY session audit event.
type AuditKind string

const (
	AuditKindStart AuditKind = "start"
	AuditKindEnd   AuditKind = "end"
)

// CloseReason explains why a PTY session ended.
type CloseReason string

const (
	CloseReasonExited      CloseReason = "exited"
	CloseReasonClientClose CloseReason = "client_close"
	CloseReasonIdleTimeout CloseReason = "idle_timeout"
	CloseReasonCanceled    CloseReason = "canceled"
	CloseReasonShutdown    CloseReason = "shutdown"
)

// AuditEvent captures the start or end of an interactive PTY session for the audit log.
// Raw terminal input/output is never recorded here.
type AuditEvent struct {
	Kind       AuditKind   `json:"kind"`
	Action     string      `json:"action"`
	SessionID  string      `json:"session_id"`
	Actor      string      `json:"actor"`
	AccountID  string      `json:"account_id,omitempty"`
	BotID      string      `json:"bot_id,omitempty"`
	RunID      string      `json:"run_id,omitempty"`
	Cwd        string      `json:"cwd,omitempty"`
	Cols       uint16      `json:"cols,omitempty"`
	Rows       uint16      `json:"rows,omitempty"`
	Reason     CloseReason `json:"reason,omitempty"`
	ExitCode   *int        `json:"exit_code,omitempty"`
	At         time.Time   `json:"at"`
	DurationMs int64       `json:"duration_ms,omitempty"`
}

// AuditSink persists PTY session start and end audit events.
type AuditSink interface {
	WriteAudit(ctx context.Context, ev AuditEvent) error
}

// MemoryAuditSink is a concurrency-safe in-memory AuditSink for tests and inspection.
type MemoryAuditSink struct {
	mu     sync.Mutex
	events []AuditEvent
}

// NewMemoryAuditSink creates an empty MemoryAuditSink.
func NewMemoryAuditSink() *MemoryAuditSink {
	return &MemoryAuditSink{}
}

// WriteAudit appends ev to the in-memory log.
func (m *MemoryAuditSink) WriteAudit(ctx context.Context, ev AuditEvent) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if ev.ExitCode != nil {
		code := *ev.ExitCode
		ev.ExitCode = &code
	}
	m.events = append(m.events, ev)
	return nil
}

// Events returns a snapshot copy of all recorded audit events.
func (m *MemoryAuditSink) Events() []AuditEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AuditEvent, len(m.events))
	for i, ev := range m.events {
		if ev.ExitCode != nil {
			code := *ev.ExitCode
			ev.ExitCode = &code
		}
		out[i] = ev
	}
	return out
}

// SessionInfo describes a newly opened PTY session emitted via NotifyPTYStarted.
type SessionInfo struct {
	SessionID string    `json:"session_id"`
	Actor     string    `json:"actor"`
	Cwd       string    `json:"cwd"`
	Cols      uint16    `json:"cols"`
	Rows      uint16    `json:"rows"`
	StartedAt time.Time `json:"started_at"`
}

// SessionResult is the terminal payload returned when a PTY session ends.
type SessionResult struct {
	SessionID   string      `json:"session_id"`
	ExitCode    int         `json:"exit_code"`
	CloseReason CloseReason `json:"close_reason"`
	StartedAt   time.Time   `json:"started_at"`
	EndedAt     time.Time   `json:"ended_at"`
}

// InputResult reports the outcome of a pty.input RPC.
type InputResult struct {
	SessionID    string `json:"session_id"`
	BytesWritten int    `json:"bytes_written"`
}

// ResizeResult reports the applied dimensions of a pty.resize RPC.
type ResizeResult struct {
	SessionID string `json:"session_id"`
	Cols      uint16 `json:"cols"`
	Rows      uint16 `json:"rows"`
}

// CloseRequest closes an active PTY session via pty.close.
type CloseRequest struct {
	SessionID string `json:"session_id"`
	Reason    string `json:"reason,omitempty"`
}

// osPTY abstracts the OS-level pseudo-terminal handle so Linux PTY ioctls stay isolated.
type osPTY interface {
	Read(buf []byte) (int, error)
	Write(buf []byte) (int, error)
	Resize(cols, rows uint16) error
	Size() (cols, rows uint16, err error)
	PID() int
	Terminate()
	Kill()
	CloseMaster() error
	Wait() (int, error)
}

// Config configures a PTY Service.
type Config struct {
	// HomeDir confines PTY working directories (defaults to HUGO_BOX_HOME, HOME, or ports.BoxHomeDir).
	HomeDir string

	// Shell overrides the default interactive shell argv (defaults to /bin/bash or /bin/sh).
	Shell []string

	// Env supplies additional environment variables merged into the sanitized shell environment.
	Env map[string]string

	// IdleTimeout overrides DefaultIdleTimeout (30m) when positive.
	IdleTimeout time.Duration

	// MaxIdleTimeout caps per-request IdleTimeoutSeconds (defaults to DefaultIdleTimeout).
	MaxIdleTimeout time.Duration

	// Clock overrides wall time and idle timers (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Audit persists session start and end events with actor attribution.
	Audit AuditSink

	// AccountID, BotID, and RunID optionally enrich structured box.box_pty logs and audit events.
	AccountID string
	BotID     string
	RunID     string

	// Logger overrides the structured HUGO logger.
	Logger *slog.Logger
}

// Service manages interactive PTY sessions and serves hugo-boxd PTY JSON-RPC methods.
type Service struct {
	homeDir        string
	shell          []string
	extraEnv       map[string]string
	idleTimeout    time.Duration
	maxIdleTimeout time.Duration
	clock          ports.Clock
	audit          AuditSink
	accountID      string
	botID          string
	runID          string
	logger         *slog.Logger

	mu       sync.RWMutex
	closed   bool
	sessions map[string]*Session
}

// NewService constructs a PTY Service from cfg.
func NewService(cfg Config) (*Service, error) {
	homeDir := strings.TrimSpace(cfg.HomeDir)
	if homeDir == "" {
		homeDir = strings.TrimSpace(os.Getenv("HUGO_BOX_HOME"))
	}
	if homeDir == "" {
		homeDir = strings.TrimSpace(os.Getenv("HOME"))
	}
	if homeDir == "" {
		homeDir = ports.BoxHomeDir
	}
	absHome, err := filepath.Abs(homeDir)
	if err != nil {
		return nil, fmt.Errorf("pty: resolve home dir: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(absHome); err == nil {
		absHome = resolved
	}

	shell := slices.Clone(cfg.Shell)
	if len(shell) == 0 {
		shell = defaultShell()
	}

	idleTimeout := cfg.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = DefaultIdleTimeout
	}
	maxIdle := cfg.MaxIdleTimeout
	if maxIdle <= 0 {
		maxIdle = DefaultIdleTimeout
	}
	if idleTimeout > maxIdle {
		maxIdle = idleTimeout
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugo-boxd",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	var extraEnv map[string]string
	if len(cfg.Env) > 0 {
		extraEnv = make(map[string]string, len(cfg.Env))
		for k, v := range cfg.Env {
			extraEnv[k] = v
		}
	}

	return &Service{
		homeDir:        filepath.Clean(absHome),
		shell:          shell,
		extraEnv:       extraEnv,
		idleTimeout:    idleTimeout,
		maxIdleTimeout: maxIdle,
		clock:          clk,
		audit:          cfg.Audit,
		accountID:      strings.TrimSpace(cfg.AccountID),
		botID:          strings.TrimSpace(cfg.BotID),
		runID:          strings.TrimSpace(cfg.RunID),
		logger:         logger,
		sessions:       make(map[string]*Session),
	}, nil
}

// Register wires pty.open, pty.input, pty.resize, and pty.close onto srv.
func (s *Service) Register(srv *boxproto.Server) {
	if srv == nil {
		return
	}
	srv.RegisterStream(ports.BoxMethodPTYOpen, s.handleOpenRPC)
	srv.RegisterUnary(MethodPTYInput, s.handleInputRPC)
	srv.RegisterUnary(ports.BoxMethodPTYResize, s.handleResizeRPC)
	srv.RegisterUnary(MethodPTYClose, s.handleCloseRPC)
}

// Close terminates all active PTY sessions and waits for their audit end events to complete.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	active := make([]*Session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		active = append(active, sess)
	}
	s.mu.Unlock()

	for _, sess := range active {
		sess.closeWithReason(CloseReasonShutdown)
		sess.Wait()
	}
	return nil
}

// ActiveCount returns the number of currently open PTY sessions.
func (s *Service) ActiveCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions)
}

// Session represents a live interactive PTY session.
type Session struct {
	svc         *Service
	id          string
	actor       string
	cwd         string
	startedAt   time.Time
	idleTimeout time.Duration
	pt          osPTY

	mu           sync.Mutex
	cols         uint16
	rows         uint16
	lastActivity time.Time
	closeReason  CloseReason
	result       SessionResult

	outputCh  chan ports.PTYChunk
	closingCh chan struct{}
	doneCh    chan struct{}

	closeOnce sync.Once
	ioWG      sync.WaitGroup
}

// ID returns the unique session identifier.
func (sess *Session) ID() string { return sess.id }

// Actor returns the actor who opened this PTY session.
func (sess *Session) Actor() string { return sess.actor }

// Cwd returns the resolved working directory inside BoxHomeDir.
func (sess *Session) Cwd() string { return sess.cwd }

// StartedAt returns the UTC start timestamp of this session.
func (sess *Session) StartedAt() time.Time { return sess.startedAt }

// Output returns the channel streaming raw PTY output chunks until the session ends.
func (sess *Session) Output() <-chan ports.PTYChunk { return sess.outputCh }

// Size returns the current OS-level PTY dimensions.
func (sess *Session) Size() (cols, rows uint16, err error) {
	return sess.pt.Size()
}

// Open allocates and starts an interactive PTY session confined to BoxHomeDir,
// writes the audit start event, and arms the idle close timer.
func (s *Service) Open(ctx context.Context, req ports.PTYOpenRequest) (*Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		return nil, fmt.Errorf("pty: actor is required: %w", ports.ErrInvalidInput)
	}
	if req.IdleTimeoutSeconds < 0 {
		return nil, fmt.Errorf("pty: idle_timeout_seconds must be non-negative: %w", ports.ErrInvalidInput)
	}

	cols := req.Cols
	if cols == 0 {
		cols = DefaultCols
	}
	rows := req.Rows
	if rows == 0 {
		rows = DefaultRows
	}
	if cols > MaxDimension || rows > MaxDimension {
		return nil, fmt.Errorf("pty: dimensions %dx%d exceed max %d: %w", cols, rows, MaxDimension, ports.ErrInvalidInput)
	}

	idleTimeout := s.idleTimeout
	if req.IdleTimeoutSeconds > 0 {
		requested := time.Duration(req.IdleTimeoutSeconds) * time.Second
		if requested > s.maxIdleTimeout {
			requested = s.maxIdleTimeout
		}
		idleTimeout = requested
	}

	cwd, err := s.resolveCwd(req.Cwd)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return nil, fmt.Errorf("pty: service is closed: %w", ports.ErrComputerNotRunning)
	}

	sessionID, err := newSessionID()
	if err != nil {
		return nil, err
	}

	env := buildShellEnv(s.homeDir, s.extraEnv)
	pt, err := startOSPTY(s.shell, cwd, env, cols, rows)
	if err != nil {
		return nil, err
	}

	startedAt := s.clock.Now().UTC()
	sess := &Session{
		svc:          s,
		id:           sessionID,
		actor:        actor,
		cwd:          cwd,
		startedAt:    startedAt,
		idleTimeout:  idleTimeout,
		pt:           pt,
		cols:         cols,
		rows:         rows,
		lastActivity: startedAt,
		outputCh:     make(chan ports.PTYChunk, defaultOutputQueue),
		closingCh:    make(chan struct{}),
		doneCh:       make(chan struct{}),
	}

	startEv := AuditEvent{
		Kind:      AuditKindStart,
		Action:    AuditActionStart,
		SessionID: sessionID,
		Actor:     actor,
		AccountID: s.accountID,
		BotID:     s.botID,
		RunID:     s.runID,
		Cwd:       cwd,
		Cols:      cols,
		Rows:      rows,
		At:        startedAt,
	}
	if err := s.emitAudit(ctx, startEv); err != nil {
		pt.Terminate()
		_ = pt.CloseMaster()
		pt.Kill()
		_, _ = pt.Wait()
		return nil, fmt.Errorf("pty: audit start failed: %w", err)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		pt.Terminate()
		_ = pt.CloseMaster()
		pt.Kill()
		exitCode, _ := pt.Wait()
		codeCopy := exitCode
		auditCtx, cancel := context.WithTimeout(context.Background(), auditWriteTimeout)
		_ = s.emitAudit(auditCtx, AuditEvent{
			Kind:      AuditKindEnd,
			Action:    AuditActionEnd,
			SessionID: sessionID,
			Actor:     actor,
			AccountID: s.accountID,
			BotID:     s.botID,
			RunID:     s.runID,
			Cwd:       cwd,
			Cols:      cols,
			Rows:      rows,
			Reason:    CloseReasonShutdown,
			ExitCode:  &codeCopy,
			At:        s.clock.Now().UTC(),
		})
		cancel()
		return nil, fmt.Errorf("pty: service is closed: %w", ports.ErrComputerNotRunning)
	}
	s.sessions[sessionID] = sess
	s.mu.Unlock()

	sess.startLoops()
	return sess, nil
}

// Write sends raw terminal bytes to sessionID and resets its idle timer.
func (s *Service) Write(ctx context.Context, sessionID string, data []byte) (int, error) {
	if ctx != nil && ctx.Err() != nil {
		return 0, ctx.Err()
	}
	sess, err := s.getSession(sessionID)
	if err != nil {
		return 0, err
	}
	return sess.Write(data)
}

// Resize updates the window dimensions of sessionID via TIOCSWINSZ and resets its idle timer.
func (s *Service) Resize(ctx context.Context, req ports.PTYResizeRequest) (*ResizeResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if strings.TrimSpace(req.SessionID) == "" || req.Cols == 0 || req.Rows == 0 {
		return nil, fmt.Errorf("pty: session_id, cols, and rows are required: %w", ports.ErrInvalidInput)
	}
	if req.Cols > MaxDimension || req.Rows > MaxDimension {
		return nil, fmt.Errorf("pty: dimensions %dx%d exceed max %d: %w", req.Cols, req.Rows, MaxDimension, ports.ErrInvalidInput)
	}
	sess, err := s.getSession(req.SessionID)
	if err != nil {
		return nil, err
	}
	if err := sess.Resize(req.Cols, req.Rows); err != nil {
		return nil, err
	}
	return &ResizeResult{
		SessionID: sess.id,
		Cols:      req.Cols,
		Rows:      req.Rows,
	}, nil
}

// CloseSession closes sessionID explicitly and waits for its teardown and audit end event.
func (s *Service) CloseSession(ctx context.Context, sessionID string, reason CloseReason) (SessionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return SessionResult{}, ctx.Err()
	}
	sess, err := s.getSession(sessionID)
	if err != nil {
		return SessionResult{}, err
	}
	if reason == "" {
		reason = CloseReasonClientClose
	}
	sess.closeWithReason(reason)
	return sess.Wait(), nil
}

func (s *Service) getSession(sessionID string) (*Session, error) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil, fmt.Errorf("pty: session_id is required: %w", ports.ErrInvalidInput)
	}
	s.mu.RLock()
	sess, ok := s.sessions[id]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("pty: session %q: %w", id, ports.ErrNotFound)
	}
	return sess, nil
}

// Write writes bytes to the PTY master and resets the session idle timer.
func (sess *Session) Write(data []byte) (int, error) {
	select {
	case <-sess.closingCh:
		return 0, os.ErrClosed
	default:
	}
	n, err := sess.pt.Write(data)
	if err == nil && n > 0 {
		sess.touchActivity()
	}
	return n, err
}

// Resize updates the PTY window dimensions and resets the session idle timer.
func (sess *Session) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 || cols > MaxDimension || rows > MaxDimension {
		return fmt.Errorf("pty: invalid dimensions %dx%d: %w", cols, rows, ports.ErrInvalidInput)
	}
	select {
	case <-sess.closingCh:
		return os.ErrClosed
	default:
	}
	if err := sess.pt.Resize(cols, rows); err != nil {
		return err
	}
	sess.mu.Lock()
	sess.cols = cols
	sess.rows = rows
	sess.mu.Unlock()
	sess.touchActivity()
	return nil
}

// Close initiates clean session termination with CloseReasonClientClose.
func (sess *Session) Close() error {
	sess.closeWithReason(CloseReasonClientClose)
	sess.Wait()
	return nil
}

// Wait blocks until the session has fully exited and its audit end event has been written.
func (sess *Session) Wait() SessionResult {
	<-sess.doneCh
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.result
}

func (sess *Session) touchActivity() {
	now := sess.svc.clock.Now().UTC()
	sess.mu.Lock()
	if now.After(sess.lastActivity) {
		sess.lastActivity = now
	}
	sess.mu.Unlock()
}

func (sess *Session) getLastActivity() time.Time {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.lastActivity
}

func (sess *Session) closeWithReason(reason CloseReason) {
	sess.closeOnce.Do(func() {
		sess.mu.Lock()
		if sess.closeReason == "" {
			sess.closeReason = reason
		}
		sess.mu.Unlock()

		close(sess.closingCh)
		sess.pt.Terminate()
		_ = sess.pt.CloseMaster()
	})
}

func (sess *Session) startLoops() {
	sess.ioWG.Add(2)
	go sess.readLoop()
	go sess.idleLoop()
	go sess.waitLoop()
}

func (sess *Session) readLoop() {
	defer sess.ioWG.Done()
	defer close(sess.outputCh)

	buf := make([]byte, defaultReadBufSize)
	for {
		n, err := sess.pt.Read(buf)
		if n > 0 {
			chunk := ports.PTYChunk{
				SessionID: sess.id,
				Data:      append([]byte(nil), buf[:n]...),
			}
			select {
			case sess.outputCh <- chunk:
			case <-sess.closingCh:
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (sess *Session) idleLoop() {
	defer sess.ioWG.Done()

	waitDur := sess.idleTimeout
	for {
		timerCh := sess.svc.clock.After(waitDur)
		select {
		case <-sess.closingCh:
			return
		case <-timerCh:
			elapsed := sess.svc.clock.Now().UTC().Sub(sess.getLastActivity())
			if elapsed < sess.idleTimeout {
				waitDur = sess.idleTimeout - elapsed
				continue
			}
			sess.closeWithReason(CloseReasonIdleTimeout)
			return
		}
	}
}

func (sess *Session) waitLoop() {
	waitCh := make(chan int, 1)
	go func() {
		code, _ := sess.pt.Wait()
		waitCh <- code
	}()

	var exitCode int
	select {
	case exitCode = <-waitCh:
		sess.closeWithReason(CloseReasonExited)
	case <-sess.closingCh:
		select {
		case exitCode = <-waitCh:
		case <-time.After(terminateGrace):
			sess.pt.Kill()
			exitCode = <-waitCh
		}
	}

	sess.ioWG.Wait()

	endedAt := sess.svc.clock.Now().UTC()
	sess.mu.Lock()
	reason := sess.closeReason
	if reason == "" {
		reason = CloseReasonExited
	}
	cols := sess.cols
	rows := sess.rows
	sess.result = SessionResult{
		SessionID:   sess.id,
		ExitCode:    exitCode,
		CloseReason: reason,
		StartedAt:   sess.startedAt,
		EndedAt:     endedAt,
	}
	sess.mu.Unlock()

	sess.svc.removeSession(sess.id)

	durationMs := endedAt.Sub(sess.startedAt).Milliseconds()
	if durationMs < 0 {
		durationMs = 0
	}
	codeCopy := exitCode
	endEv := AuditEvent{
		Kind:       AuditKindEnd,
		Action:     AuditActionEnd,
		SessionID:  sess.id,
		Actor:      sess.actor,
		AccountID:  sess.svc.accountID,
		BotID:      sess.svc.botID,
		RunID:      sess.svc.runID,
		Cwd:        sess.cwd,
		Cols:       cols,
		Rows:       rows,
		Reason:     reason,
		ExitCode:   &codeCopy,
		At:         endedAt,
		DurationMs: durationMs,
	}
	auditCtx, cancel := context.WithTimeout(context.Background(), auditWriteTimeout)
	_ = sess.svc.emitAudit(auditCtx, endEv)
	cancel()

	close(sess.doneCh)
}

func (s *Service) removeSession(sessionID string) {
	s.mu.Lock()
	delete(s.sessions, sessionID)
	s.mu.Unlock()
}

func (s *Service) emitAudit(ctx context.Context, ev AuditEvent) error {
	var err error
	if s.audit != nil {
		err = s.audit.WriteAudit(ctx, ev)
	}

	outcome := string(ev.Kind)
	if ev.Reason != "" {
		outcome = string(ev.Reason)
	}
	if err != nil {
		outcome = "audit_error"
	}

	s.logger.InfoContext(ctx, ptyLogEvent,
		slog.String("account_id", s.accountID),
		slog.String("bot_id", s.botID),
		slog.String("run_id", s.runID),
		slog.String("outcome", outcome),
		slog.String("action", ev.Action),
		slog.String("session_id", ev.SessionID),
		slog.String("actor", ev.Actor),
	)
	return err
}

func (s *Service) handleOpenRPC(ctx context.Context, params json.RawMessage, send boxproto.StreamSender) (any, error) {
	var req ports.PTYOpenRequest
	if len(params) > 0 {
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, fmt.Errorf("pty: invalid open params: %w", ports.ErrInvalidInput)
		}
	}

	sess, err := s.Open(ctx, req)
	if err != nil {
		return nil, err
	}

	sess.mu.Lock()
	cols, rows := sess.cols, sess.rows
	sess.mu.Unlock()
	info := SessionInfo{
		SessionID: sess.id,
		Actor:     sess.actor,
		Cwd:       sess.cwd,
		Cols:      cols,
		Rows:      rows,
		StartedAt: sess.startedAt,
	}
	if err := send.SendNotification(NotifyPTYStarted, info); err != nil {
		sess.closeWithReason(CloseReasonCanceled)
		return sess.Wait(), err
	}

	for {
		select {
		case <-ctx.Done():
			sess.closeWithReason(CloseReasonCanceled)
			return sess.Wait(), nil
		case chunk, ok := <-sess.Output():
			if !ok {
				return sess.Wait(), nil
			}
			if err := send.SendNotification(NotifyPTYChunk, chunk); err != nil {
				sess.closeWithReason(CloseReasonCanceled)
				return sess.Wait(), err
			}
		}
	}
}

func (s *Service) handleInputRPC(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.PTYChunk
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("pty: invalid input params: %w", ports.ErrInvalidInput)
	}
	n, err := s.Write(ctx, req.SessionID, req.Data)
	if err != nil {
		return nil, err
	}
	return &InputResult{
		SessionID:    req.SessionID,
		BytesWritten: n,
	}, nil
}

func (s *Service) handleResizeRPC(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.PTYResizeRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("pty: invalid resize params: %w", ports.ErrInvalidInput)
	}
	return s.Resize(ctx, req)
}

func (s *Service) handleCloseRPC(ctx context.Context, params json.RawMessage) (any, error) {
	var req CloseRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("pty: invalid close params: %w", ports.ErrInvalidInput)
	}
	res, err := s.CloseSession(ctx, req.SessionID, CloseReasonClientClose)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func (s *Service) resolveCwd(requested string) (string, error) {
	home := s.homeDir
	if resolvedHome, err := filepath.EvalSymlinks(home); err == nil {
		home = filepath.Clean(resolvedHome)
	}
	candidate := strings.TrimSpace(requested)
	if candidate == "" {
		candidate = home
	} else if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(home, candidate)
	}
	candidate = filepath.Clean(candidate)

	if !isWithinRoot(home, candidate) {
		return "", fmt.Errorf("pty: cwd %q: %w", requested, ports.ErrPathEscape)
	}

	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("pty: cwd %q: %w", requested, ports.ErrBoxFileNotFound)
		}
		return "", fmt.Errorf("pty: resolve cwd: %w", err)
	}
	resolved = filepath.Clean(resolved)
	if !isWithinRoot(home, resolved) {
		return "", fmt.Errorf("pty: cwd %q resolves outside home: %w", requested, ports.ErrPathEscape)
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("pty: stat cwd: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("pty: cwd %q: %w", requested, ports.ErrBoxNotDir)
	}
	return resolved, nil
}

func isWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func defaultShell() []string {
	if _, err := os.Stat("/bin/bash"); err == nil {
		return []string{"/bin/bash"}
	}
	return []string{"/bin/sh"}
}

func newSessionID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("pty: generate session id: %w", err)
	}
	return "pty_" + hex.EncodeToString(raw[:]), nil
}

var blockedEnvExact = map[string]struct{}{
	"HUGO_BOX_TOKEN":      {},
	"SESSION_SIGNING_KEY": {},
	"DATABASE_URL":        {},
	"REDIS_URL":           {},
	"OPENAI_API_KEY":      {},
	"ANTHROPIC_API_KEY":   {},
	"GEMINI_API_KEY":      {},
	"XAI_API_KEY":         {},
	"BIFROST_API_KEY":     {},
	"E2B_API_KEY":         {},
	"FLY_API_TOKEN":       {},
}

var blockedEnvSuffixes = []string{
	"_SECRET",
	"_TOKEN",
	"_PASSWORD",
	"_API_KEY",
	"_PRIVATE_KEY",
}

func isBlockedEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if _, blocked := blockedEnvExact[upper]; blocked {
		return true
	}
	for _, suffix := range blockedEnvSuffixes {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}
	return false
}

func buildShellEnv(homeDir string, overrides map[string]string) []string {
	merged := make(map[string]string)
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || isBlockedEnvKey(k) {
			continue
		}
		merged[k] = v
	}
	merged["HOME"] = homeDir
	if _, ok := merged["TERM"]; !ok {
		merged["TERM"] = "xterm-256color"
	}
	if _, ok := merged["COLORTERM"]; !ok {
		merged["COLORTERM"] = "truecolor"
	}
	for k, v := range overrides {
		if isBlockedEnvKey(k) {
			continue
		}
		merged[k] = v
	}
	out := make([]string, 0, len(merged))
	for k, v := range merged {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

// Package exec implements the hugo-boxd Exec RPC service (BOX-EXEC):
// argv execution with home-confined cwd, merged sanitized env, bounded timeout,
// concurrent streamed stdout/stderr chunks, 10 MB combined output cap, and
// process-group termination on timeout or cancellation.
package exec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// StreamNotifyExecChunk is the JSON-RPC 2.0 notification method emitted for
	// each streamed stdout/stderr chunk on an exec.run yamux stream.
	StreamNotifyExecChunk = "exec.chunk"

	// EventBoxExec is the canonical structured log event emitted for Exec outcomes.
	EventBoxExec = "box.box_exec"

	// DefaultTimeout bounds command execution when ExecRequest.TimeoutMs is 0.
	DefaultTimeout = 30 * time.Second

	// MaxTimeout is the upper bound on per-invocation execution timeout.
	MaxTimeout = 10 * time.Minute

	// DefaultKillGracePeriod is the grace window between SIGTERM and SIGKILL
	// sent to a timed-out or canceled process group.
	DefaultKillGracePeriod = 100 * time.Millisecond

	// DefaultChunkSize is the per-read buffer size for streaming stdout/stderr pipes.
	DefaultChunkSize = 32 * 1024
)

// sensitiveInheritedEnvKeys are stripped from the inherited daemon environment so
// child commands cannot read hugo-boxd or companion-link credentials from `env`.
var sensitiveInheritedEnvKeys = map[string]struct{}{
	"HUGO_BOX_TOKEN":      {},
	"HUGO_COMPANION_LINK": {},
}

// Config configures a hugo-boxd Exec Service.
type Config struct {
	// HomeDir confines ExecRequest.Cwd (defaults to HUGO_BOX_HOME, HOME, or ports.BoxHomeDir).
	HomeDir string
	// DefaultTimeout bounds execution when TimeoutMs is 0 (defaults to DefaultTimeout).
	DefaultTimeout time.Duration
	// MaxTimeout caps caller-requested TimeoutMs (defaults to MaxTimeout).
	MaxTimeout time.Duration
	// MaxOutputBytes caps combined stdout+stderr bytes streamed per invocation.
	// Defaults to and cannot exceed ports.ExecMaxOutputBytes (10 MB).
	MaxOutputBytes int
	// KillGracePeriod bounds the wait between SIGTERM and SIGKILL on cancel/timeout.
	KillGracePeriod time.Duration
	// ChunkSize sets the pipe read buffer size (defaults to DefaultChunkSize).
	ChunkSize int
	// BaseEnv overrides os.Environ() when non-nil (sensitive daemon keys are still stripped).
	BaseEnv []string
	// Logger overrides the structured HUGO logger.
	Logger *slog.Logger
	// Tracer overrides the OpenTelemetry tracer.
	Tracer trace.Tracer
}

// Service implements hugo-boxd's exec.run streaming RPC.
type Service struct {
	homeDir         string
	resolvedHomeDir string
	defaultTimeout  time.Duration
	maxTimeout      time.Duration
	maxOutputBytes  int
	killGracePeriod time.Duration
	chunkSize       int
	baseEnv         []string
	hasCustomEnv    bool
	logger          *slog.Logger
	tracer          trace.Tracer
}

// DefaultHomeDir resolves the confined home directory for hugo-boxd.
func DefaultHomeDir() string {
	if v := strings.TrimSpace(os.Getenv("HUGO_BOX_HOME")); v != "" {
		return filepath.Clean(v)
	}
	if v := strings.TrimSpace(os.Getenv("HOME")); v != "" {
		return filepath.Clean(v)
	}
	return ports.BoxHomeDir
}

// New constructs an Exec Service validated against cfg.
func New(cfg Config) (*Service, error) {
	homeDir := strings.TrimSpace(cfg.HomeDir)
	if homeDir == "" {
		homeDir = DefaultHomeDir()
	}
	if strings.ContainsRune(homeDir, '\x00') {
		return nil, fmt.Errorf("%w: home directory contains NUL byte", ports.ErrInvalidInput)
	}
	absHome, err := filepath.Abs(homeDir)
	if err != nil {
		return nil, fmt.Errorf("box/exec: resolve home dir: %w", err)
	}
	absHome = filepath.Clean(absHome)

	resolvedHome := absHome
	if eval, evalErr := filepath.EvalSymlinks(absHome); evalErr == nil {
		resolvedHome = filepath.Clean(eval)
	}

	maxTimeout := cfg.MaxTimeout
	if maxTimeout <= 0 {
		maxTimeout = MaxTimeout
	}
	defaultTimeout := cfg.DefaultTimeout
	if defaultTimeout <= 0 {
		defaultTimeout = DefaultTimeout
	}
	if defaultTimeout > maxTimeout {
		defaultTimeout = maxTimeout
	}

	maxOut := cfg.MaxOutputBytes
	if maxOut <= 0 || maxOut > ports.ExecMaxOutputBytes {
		maxOut = ports.ExecMaxOutputBytes
	}

	grace := cfg.KillGracePeriod
	if grace <= 0 {
		grace = DefaultKillGracePeriod
	}

	chunkSize := cfg.ChunkSize
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}

	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugo-boxd",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer("hugo.box.exec")
	}

	var baseEnv []string
	hasCustomEnv := cfg.BaseEnv != nil
	if hasCustomEnv {
		baseEnv = append([]string(nil), cfg.BaseEnv...)
	}

	return &Service{
		homeDir:         absHome,
		resolvedHomeDir: resolvedHome,
		defaultTimeout:  defaultTimeout,
		maxTimeout:      maxTimeout,
		maxOutputBytes:  maxOut,
		killGracePeriod: grace,
		chunkSize:       chunkSize,
		baseEnv:         baseEnv,
		hasCustomEnv:    hasCustomEnv,
		logger:          logger,
		tracer:          tracer,
	}, nil
}

// Wire registers the default Exec Service onto srv for ports.BoxMethodExec ("exec.run").
func Wire(srv *boxproto.Server) error {
	if srv == nil {
		return fmt.Errorf("%w: boxproto server is required", ports.ErrInvalidInput)
	}
	svc, err := New(Config{})
	if err != nil {
		return err
	}
	svc.Register(srv)
	return nil
}

// Register binds this Service to ports.BoxMethodExec ("exec.run") on srv.
func (s *Service) Register(srv *boxproto.Server) {
	if srv == nil {
		return
	}
	srv.RegisterStream(ports.BoxMethodExec, s.HandleStream)
}

// HandleStream implements boxproto.StreamHandler for ports.BoxMethodExec ("exec.run").
func (s *Service) HandleStream(ctx context.Context, params json.RawMessage, send boxproto.StreamSender) (any, error) {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("%w: exec params required", ports.ErrInvalidInput)
	}
	var req ports.ExecRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return nil, fmt.Errorf("%w: invalid exec params", ports.ErrInvalidInput)
	}

	emit := func(chunk ports.ExecChunk) error {
		if send == nil {
			return nil
		}
		return send.SendNotification(StreamNotifyExecChunk, chunk)
	}
	return s.execWithEmitter(ctx, req, emit)
}

// Exec runs req, streaming stdout/stderr chunks to out (when non-nil) and always
// closing out before returning.
func (s *Service) Exec(ctx context.Context, req ports.ExecRequest, out chan<- ports.ExecChunk) (*ports.ExecResult, error) {
	if out != nil {
		defer close(out)
	}
	var sendMu sync.Mutex
	emit := func(chunk ports.ExecChunk) error {
		if out == nil {
			return nil
		}
		sendMu.Lock()
		defer sendMu.Unlock()
		select {
		case out <- chunk:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.execWithEmitter(ctx, req, emit)
}

func (s *Service) execWithEmitter(ctx context.Context, req ports.ExecRequest, emit func(ports.ExecChunk) error) (*ports.ExecResult, error) {
	ctx, span := s.tracer.Start(ctx, "box.exec.run")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "canceled")
		s.logOutcome(ctx, "canceled", -1, false, false)
		return nil, err
	}

	if err := validateArgv(req.Argv); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		s.logOutcome(ctx, "invalid_input", -1, false, false)
		return nil, err
	}

	timeout, err := s.resolveTimeout(req.TimeoutMs)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		s.logOutcome(ctx, "invalid_input", -1, false, false)
		return nil, err
	}

	cwd, err := s.resolveCwd(req.Cwd)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_cwd")
		s.logOutcome(ctx, "invalid_cwd", -1, false, false)
		return nil, err
	}

	env, err := s.buildEnv(req.Env)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_env")
		s.logOutcome(ctx, "invalid_env", -1, false, false)
		return nil, err
	}

	cmd := exec.Command(req.Argv[0], req.Argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = env
	configureProcessGroup(cmd)
	if len(req.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(req.Stdin)
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "pipe_error")
		s.logOutcome(ctx, "pipe_error", -1, false, false)
		return nil, fmt.Errorf("box/exec: stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "pipe_error")
		s.logOutcome(ctx, "pipe_error", -1, false, false)
		return nil, fmt.Errorf("box/exec: stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "start_failed")
		s.logOutcome(ctx, "start_failed", -1, false, false)
		return nil, fmt.Errorf("box/exec: start command: %w", err)
	}

	pgid := cmd.Process.Pid

	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()

	var (
		timedOut atomic.Bool
		canceled atomic.Bool
	)

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	pipesDone := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-pipesDone:
			return
		case <-timer.C:
			timedOut.Store(true)
			killProcessGroup(pgid, s.killGracePeriod, pipesDone)
		case <-execCtx.Done():
			canceled.Store(true)
			killProcessGroup(pgid, s.killGracePeriod, pipesDone)
		}
	}()

	limiter := &outputLimiter{limit: s.maxOutputBytes}
	var (
		emitErrMu sync.Mutex
		emitErr   error
		readWG    sync.WaitGroup
	)
	hasEmitErr := func() bool {
		emitErrMu.Lock()
		defer emitErrMu.Unlock()
		return emitErr != nil
	}
	recordEmitErr := func(e error) {
		if e == nil {
			return
		}
		emitErrMu.Lock()
		if emitErr == nil {
			emitErr = e
		}
		emitErrMu.Unlock()
		cancelExec()
	}

	pump := func(streamName string, r io.Reader) {
		defer readWG.Done()
		buf := make([]byte, s.chunkSize)
		for {
			n, rErr := r.Read(buf)
			if n > 0 && !hasEmitErr() {
				chunkData := limiter.take(buf[:n])
				if len(chunkData) > 0 {
					if sendErr := emit(ports.ExecChunk{
						Stream: streamName,
						Data:   chunkData,
					}); sendErr != nil {
						recordEmitErr(sendErr)
					}
				}
			}
			if rErr != nil {
				return
			}
		}
	}

	readWG.Add(2)
	go pump(ports.ExecStreamStdout, stdoutPipe)
	go pump(ports.ExecStreamStderr, stderrPipe)

	readWG.Wait()
	close(pipesDone)
	<-watcherDone
	waitErr := cmd.Wait()

	if timedOut.Load() || canceled.Load() {
		waitProcessGroupGone(pgid)
	}

	truncated := limiter.isTruncated()

	if timedOut.Load() {
		res := &ports.ExecResult{
			ExitCode:  -1,
			TimedOut:  true,
			Truncated: truncated,
		}
		span.SetAttributes(
			attribute.Bool("timed_out", true),
			attribute.Bool("truncated", truncated),
			attribute.Int("exit_code", -1),
		)
		span.SetStatus(codes.Ok, "timeout")
		s.logOutcome(ctx, "timeout", -1, true, truncated)
		return res, nil
	}

	if ctx.Err() != nil {
		span.RecordError(ctx.Err())
		span.SetStatus(codes.Error, "canceled")
		s.logOutcome(ctx, "canceled", -1, false, truncated)
		return nil, ctx.Err()
	}

	emitErrMu.Lock()
	sendFailure := emitErr
	emitErrMu.Unlock()
	if sendFailure != nil {
		span.RecordError(sendFailure)
		span.SetStatus(codes.Error, "stream_send_failed")
		s.logOutcome(ctx, "stream_send_failed", -1, false, truncated)
		return nil, sendFailure
	}

	exitCode := exitCodeFromWaitError(waitErr)
	res := &ports.ExecResult{
		ExitCode:  exitCode,
		TimedOut:  false,
		Truncated: truncated,
	}
	outcome := "ok"
	if exitCode != 0 {
		outcome = "nonzero_exit"
	}
	span.SetAttributes(
		attribute.Bool("timed_out", false),
		attribute.Bool("truncated", truncated),
		attribute.Int("exit_code", exitCode),
	)
	span.SetStatus(codes.Ok, outcome)
	s.logOutcome(ctx, outcome, exitCode, false, truncated)
	return res, nil
}

type outputLimiter struct {
	mu        sync.Mutex
	limit     int
	total     int
	truncated bool
}

func (l *outputLimiter) take(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	remaining := l.limit - l.total
	if remaining <= 0 {
		l.truncated = true
		return nil
	}
	n := len(src)
	if n > remaining {
		n = remaining
		l.truncated = true
	}
	l.total += n
	out := make([]byte, n)
	copy(out, src[:n])
	return out
}

func (l *outputLimiter) isTruncated() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.truncated
}

func validateArgv(argv []string) error {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return fmt.Errorf("%w: argv[0] must be non-empty", ports.ErrInvalidInput)
	}
	for _, arg := range argv {
		if strings.ContainsRune(arg, '\x00') {
			return fmt.Errorf("%w: argv contains NUL byte", ports.ErrInvalidInput)
		}
	}
	return nil
}

func (s *Service) resolveTimeout(timeoutMs int) (time.Duration, error) {
	if timeoutMs < 0 {
		return 0, fmt.Errorf("%w: timeout_ms must be non-negative", ports.ErrInvalidInput)
	}
	if timeoutMs == 0 {
		return s.defaultTimeout, nil
	}
	maxMs := int(s.maxTimeout / time.Millisecond)
	if timeoutMs >= maxMs {
		return s.maxTimeout, nil
	}
	return time.Duration(timeoutMs) * time.Millisecond, nil
}

func (s *Service) resolveCwd(raw string) (string, error) {
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: cwd contains NUL byte", ports.ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(raw)
	target := s.homeDir
	if trimmed != "" {
		if filepath.IsAbs(trimmed) {
			target = filepath.Clean(trimmed)
		} else {
			target = filepath.Join(s.homeDir, trimmed)
		}
	}

	resolvedHome := s.resolvedHomeDir
	if eval, err := filepath.EvalSymlinks(s.homeDir); err == nil {
		resolvedHome = filepath.Clean(eval)
	}

	if !withinDir(target, s.homeDir) && !withinDir(target, resolvedHome) {
		return "", fmt.Errorf("%w: cwd escapes home directory", ports.ErrPathEscape)
	}

	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		if ancestorEscapesHome(target, resolvedHome) {
			return "", fmt.Errorf("%w: cwd symlink escapes home directory", ports.ErrPathEscape)
		}
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: cwd does not exist", ports.ErrBoxFileNotFound)
		}
		return "", fmt.Errorf("box/exec: resolve cwd: %w", err)
	}
	realTarget = filepath.Clean(realTarget)
	if !withinDir(realTarget, resolvedHome) {
		return "", fmt.Errorf("%w: cwd symlink escapes home directory", ports.ErrPathEscape)
	}

	info, err := os.Stat(realTarget)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: cwd does not exist", ports.ErrBoxFileNotFound)
		}
		return "", fmt.Errorf("box/exec: stat cwd: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: cwd is not a directory", ports.ErrBoxNotDir)
	}
	return realTarget, nil
}

func withinDir(path, root string) bool {
	if path == root {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(root, sep) {
		return strings.HasPrefix(path, root)
	}
	return strings.HasPrefix(path, root+sep)
}

func ancestorEscapesHome(path, resolvedHome string) bool {
	cur := filepath.Clean(path)
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
		if eval, err := filepath.EvalSymlinks(cur); err == nil {
			return !withinDir(filepath.Clean(eval), resolvedHome)
		}
	}
}

func (s *Service) buildEnv(overrides map[string]string) ([]string, error) {
	var rawBase []string
	if s.hasCustomEnv {
		rawBase = s.baseEnv
	} else {
		rawBase = os.Environ()
	}

	merged := make(map[string]string, len(rawBase)+len(overrides))
	for _, kv := range rawBase {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if _, sensitive := sensitiveInheritedEnvKeys[k]; sensitive {
			continue
		}
		merged[k] = v
	}

	for k, v := range overrides {
		if k == "" || strings.ContainsRune(k, '=') || strings.ContainsRune(k, '\x00') || strings.ContainsRune(v, '\x00') {
			return nil, fmt.Errorf("%w: invalid environment variable", ports.ErrInvalidInput)
		}
		merged[k] = v
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out, nil
}

func (s *Service) logOutcome(ctx context.Context, outcome string, exitCode int, timedOut, truncated bool) {
	s.logger.InfoContext(ctx, EventBoxExec,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.Int("exit_code", exitCode),
		slog.Bool("timed_out", timedOut),
		slog.Bool("truncated", truncated),
	)
}

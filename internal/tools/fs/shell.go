// Package fs implements HUGO's built-in shell and workspace-confined file tools
// (`shell`, `read_file`, `write_file`, `list_dir`) over pkg/ports.Box so they run
// identically on host, Docker, and companion computers.
package fs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ToolShell is the registered built-in tool name for executing shell commands on the bot's computer.
	ToolShell = "shell"
	// ToolReadFile is the registered built-in tool name for reading files confined to the bot workspace.
	ToolReadFile = "read_file"
	// ToolWriteFile is the registered built-in tool name for writing files confined to the bot workspace.
	ToolWriteFile = "write_file"
	// ToolListDir is the registered built-in tool name for listing directories confined to the bot workspace.
	ToolListDir = "list_dir"

	// DefaultWorkspaceDir is the default workspace directory inside ports.BoxHomeDir.
	DefaultWorkspaceDir = ports.BoxHomeDir + "/workspace"
	// DefaultShellTimeout bounds shell execution when callers omit timeout_ms and timeout_sec.
	DefaultShellTimeout = 30 * time.Second
	// MaxShellTimeout is the upper bound on per-invocation shell execution timeout.
	MaxShellTimeout = 10 * time.Minute
	// DefaultShellBinary is the interpreter used when a shell command string contains shell metacharacters.
	DefaultShellBinary = "sh"

	// ActivityKindShellOutput identifies streaming stdout/stderr chunk activity events emitted by `shell`.
	ActivityKindShellOutput = "shell.output"
	// EventRunToolsFS is the canonical structured log event name for RUN-TOOLS-FS tool outcomes.
	EventRunToolsFS = "run.run_tools_fs"

	execChunkBuffer = 32
)

var (
	// ErrNilBox is returned when constructing a Toolset without a ports.Box.
	ErrNilBox = fmt.Errorf("%w: box is required", ports.ErrInvalidInput)
	// ErrInvalidWorkspace is returned when Config.WorkspaceDir lies outside ports.BoxHomeDir.
	ErrInvalidWorkspace = fmt.Errorf("%w: workspace directory escapes box home", ports.ErrPathEscape)
	// ErrTimeout is returned when a shell command exceeds its configured execution timeout.
	ErrTimeout = errors.New("fs: shell command timed out")
)

var shellInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"argv":{"description":"Explicit executable and arguments array (mutually exclusive with command/cmd).","items":{"type":"string"},"type":"array"},"cmd":{"description":"Alias for command.","type":"string"},"command":{"description":"Command line to execute on the bot's computer.","type":"string"},"cwd":{"description":"Working directory relative to or inside the bot workspace.","type":"string"},"env":{"additionalProperties":{"type":"string"},"description":"Additional environment variables for the command.","type":"object"},"stdin":{"description":"Optional standard input text passed to the process.","type":"string"},"timeout_ms":{"description":"Execution timeout in milliseconds.","minimum":1,"type":"integer"},"timeout_sec":{"description":"Execution timeout in seconds.","minimum":1,"type":"integer"}},"type":"object"}`)

var reHeaderSecret = regexp.MustCompile(`(?i)\b(cookie|set-cookie|x-bf-vk|x-api-key|x-hugo-token|x-auth-token)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\r\n;,"'}\]]+))`)

// ActivityEvent represents a live activity update emitted while a built-in tool runs
// (such as each streamed stdout/stderr chunk produced by `shell`).
type ActivityEvent struct {
	AccountID      string    `json:"account_id,omitempty"`
	BotID          string    `json:"bot_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	RunID          string    `json:"run_id,omitempty"`
	CallID         string    `json:"call_id,omitempty"`
	Tool           string    `json:"tool"`
	Kind           string    `json:"kind"`
	Stream         string    `json:"stream,omitempty"`
	ChunkIndex     int       `json:"chunk_index"`
	Data           string    `json:"data"`
	At             time.Time `json:"at"`
}

// ActivitySink receives streaming ActivityEvent updates emitted during tool execution.
type ActivitySink interface {
	Emit(ctx context.Context, ev ActivityEvent) error
}

// ActivitySinkFunc adapts a plain function to ActivitySink.
type ActivitySinkFunc func(ctx context.Context, ev ActivityEvent) error

// Emit invokes f(ctx, ev).
func (f ActivitySinkFunc) Emit(ctx context.Context, ev ActivityEvent) error {
	if f == nil {
		return nil
	}
	return f(ctx, ev)
}

// MemoryActivitySink is a concurrency-safe in-memory ActivitySink for tests and embedded callers.
type MemoryActivitySink struct {
	mu     sync.Mutex
	events []ActivityEvent
}

// NewMemoryActivitySink creates an empty MemoryActivitySink.
func NewMemoryActivitySink() *MemoryActivitySink {
	return &MemoryActivitySink{}
}

// Emit appends ev to the sink.
func (s *MemoryActivitySink) Emit(_ context.Context, ev ActivityEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return nil
}

// Events returns a copy of all emitted ActivityEvent values in order.
func (s *MemoryActivitySink) Events() []ActivityEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ActivityEvent, len(s.events))
	copy(out, s.events)
	return out
}

// BusActivitySink publishes ActivityEvent JSON payloads onto a ports.Bus topic.
type BusActivitySink struct {
	bus   ports.Bus
	topic string
}

// NewBusActivitySink returns an ActivitySink publishing ActivityEvent payloads to bus.
// When topic is empty, events publish to "activity.<bot_id>" (or "activity.tools" if BotID is empty).
func NewBusActivitySink(bus ports.Bus, topic string) *BusActivitySink {
	return &BusActivitySink{
		bus:   bus,
		topic: strings.TrimSpace(topic),
	}
}

// Emit marshals ev as JSON and publishes it on the configured ports.Bus.
func (s *BusActivitySink) Emit(ctx context.Context, ev ActivityEvent) error {
	if s == nil || s.bus == nil {
		return nil
	}
	topic := s.topic
	if topic == "" {
		if ev.BotID != "" {
			topic = "activity." + ev.BotID
		} else {
			topic = "activity.tools"
		}
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("fs: marshal activity event: %w", err)
	}
	return s.bus.Publish(ctx, topic, payload)
}

// Config configures a Toolset backed by ports.Box.
type Config struct {
	// Box is the target computer connection (required).
	Box ports.Box
	// WorkspaceDir confines file tools and shell cwd inside ports.BoxHomeDir.
	// Defaults to DefaultWorkspaceDir ("/home/hugo/workspace").
	WorkspaceDir string
	// Activity optionally receives one ActivityEvent per streamed shell output chunk.
	Activity ActivitySink
	// DefaultTimeout is used when a shell call does not specify a timeout. Defaults to DefaultShellTimeout.
	DefaultTimeout time.Duration
	// MaxTimeout caps any caller-requested shell timeout. Defaults to MaxShellTimeout.
	MaxTimeout time.Duration
	// MaxOutputBytes caps combined stdout+stderr bytes retained in ShellResult. Defaults to ports.ExecMaxOutputBytes.
	MaxOutputBytes int
	// ShellBinary selects the shell executable for metacharacter command lines. Defaults to DefaultShellBinary ("sh").
	ShellBinary string
	// Clock supplies timestamps and optional deterministic timeout timers. Defaults to real UTC clock.
	Clock ports.Clock
	// Telemetry wires optional OTel tracer and structured logger.
	Telemetry *telemetry.Providers
	// Scrub optionally performs additional secret redaction before output enters tool results or activity events.
	Scrub func(string) string
}

// Toolset binds `shell`, `read_file`, `write_file`, and `list_dir` to a ports.Box
// confined to a bot workspace.
type Toolset struct {
	box            ports.Box
	workspaceDir   string
	activity       ActivitySink
	defaultTimeout time.Duration
	maxTimeout     time.Duration
	maxOutputBytes int
	shellBinary    string
	clock          ports.Clock
	tracer         trace.Tracer
	logger         *slog.Logger
	scrubFn        func(string) string
}

// New constructs a Toolset validated against cfg.
func New(cfg Config) (*Toolset, error) {
	if cfg.Box == nil {
		return nil, ErrNilBox
	}
	wsDir, err := normalizeWorkspaceDir(cfg.WorkspaceDir)
	if err != nil {
		return nil, err
	}

	maxTimeout := cfg.MaxTimeout
	if maxTimeout <= 0 {
		maxTimeout = MaxShellTimeout
	}
	defaultTimeout := cfg.DefaultTimeout
	if defaultTimeout <= 0 {
		defaultTimeout = DefaultShellTimeout
	}
	if defaultTimeout > maxTimeout {
		defaultTimeout = maxTimeout
	}

	maxOut := cfg.MaxOutputBytes
	if maxOut <= 0 || maxOut > ports.ExecMaxOutputBytes {
		maxOut = ports.ExecMaxOutputBytes
	}

	shellBin := strings.TrimSpace(cfg.ShellBinary)
	if shellBin == "" {
		shellBin = DefaultShellBinary
	}

	var (
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.tools.fs")
		}
		logger = cfg.Telemetry.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.tools.fs")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	return &Toolset{
		box:            cfg.Box,
		workspaceDir:   wsDir,
		activity:       cfg.Activity,
		defaultTimeout: defaultTimeout,
		maxTimeout:     maxTimeout,
		maxOutputBytes: maxOut,
		shellBinary:    shellBin,
		clock:          cfg.Clock,
		tracer:         tracer,
		logger:         logger,
		scrubFn:        cfg.Scrub,
	}, nil
}

// WorkspaceDir returns the normalized absolute workspace root inside ports.BoxHomeDir.
func (t *Toolset) WorkspaceDir() string {
	return t.workspaceDir
}

// Register adds `shell`, `read_file`, `write_file`, and `list_dir` to reg with
// canonical schemas, action kinds, annotations, and untrusted-content markers.
func (t *Toolset) Register(reg *loop.ToolRegistry) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	type spec struct {
		name        string
		handler     loop.ToolHandler
		annotations *ports.ToolAnnotations
		opts        []loop.ToolOption
	}
	entries := []spec{
		{
			name:    ToolShell,
			handler: t.ShellHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Shell",
				ReadOnlyHint:    false,
				DestructiveHint: boolPtr(true),
				OpenWorldHint:   boolPtr(true),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Run a command on the bot's computer inside the bot workspace and stream stdout/stderr output."),
				loop.WithInputSchema(shellInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindExec),
				loop.WithUntrusted("shell"),
			},
		},
		{
			name:    ToolReadFile,
			handler: t.ReadFileHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Read File",
				ReadOnlyHint:    true,
				IdempotentHint:  true,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Read a file confined to the bot workspace on the bot's computer."),
				loop.WithInputSchema(readFileInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindRead),
				loop.WithUntrusted("file"),
			},
		},
		{
			name:    ToolWriteFile,
			handler: t.WriteFileHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Write File",
				ReadOnlyHint:    false,
				IdempotentHint:  true,
				DestructiveHint: boolPtr(true),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Write a file confined to the bot workspace on the bot's computer."),
				loop.WithInputSchema(writeFileInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindChange),
			},
		},
		{
			name:    ToolListDir,
			handler: t.ListDirHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "List Directory",
				ReadOnlyHint:    true,
				IdempotentHint:  true,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("List files and directories confined to the bot workspace on the bot's computer."),
				loop.WithInputSchema(listDirInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindRead),
				loop.WithUntrusted("file"),
			},
		},
	}

	registered := make([]string, 0, len(entries))
	for _, e := range entries {
		if err := reg.Register(e.name, e.handler, e.annotations, e.opts...); err != nil {
			for _, name := range registered {
				reg.Unregister(name)
			}
			return err
		}
		registered = append(registered, e.name)
	}
	return nil
}

// ShellArgs defines the JSON input accepted by the `shell` tool.
type ShellArgs struct {
	Command    string            `json:"command,omitempty"`
	Cmd        string            `json:"cmd,omitempty"`
	Argv       []string          `json:"argv,omitempty"`
	Cwd        string            `json:"cwd,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	TimeoutMs  int               `json:"timeout_ms,omitempty"`
	TimeoutSec int               `json:"timeout_sec,omitempty"`
	Stdin      string            `json:"stdin,omitempty"`
}

// ShellResult captures the outcome and scrubbed output of a `shell` execution.
type ShellResult struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr,omitempty"`
	TimedOut  bool   `json:"timed_out,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
}

// ShellHandler implements loop.ToolHandler for the `shell` tool.
func (t *Toolset) ShellHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args ShellArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: fmt.Sprintf("invalid shell arguments: %v", err),
			IsError: true,
			Summary: "shell invalid arguments",
		}, err
	}

	res, chunks, err := t.execShell(ctx, tc, args)
	payload, marshalErr := json.Marshal(res)
	if marshalErr != nil {
		return loop.ToolResult{
			Content: "failed to encode shell result",
			IsError: true,
			Summary: "shell encode error",
		}, marshalErr
	}

	meta := map[string]string{
		"exit_code": strconv.Itoa(res.ExitCode),
		"chunks":    strconv.Itoa(chunks),
		"timed_out": strconv.FormatBool(res.TimedOut),
	}

	if err != nil {
		summary := "shell failed"
		if errors.Is(err, ErrTimeout) {
			summary = "shell timed out"
		} else if errors.Is(err, ports.ErrPathEscape) {
			summary = "shell cwd path escape"
		}
		content := string(payload)
		if !res.TimedOut && res.Stdout == "" && res.Stderr == "" && res.Cwd == "" {
			content = t.scrub(err.Error())
		}
		return loop.ToolResult{
			Content:   content,
			IsError:   true,
			Untrusted: true,
			Source:    "shell",
			Summary:   summary,
			Metadata:  meta,
		}, err
	}

	isErr := res.TimedOut || res.ExitCode != 0
	summary := fmt.Sprintf("shell exited %d", res.ExitCode)
	return loop.ToolResult{
		Content:   string(payload),
		IsError:   isErr,
		Untrusted: true,
		Source:    "shell",
		Summary:   summary,
		Metadata:  meta,
	}, nil
}

// Shell executes args directly on the Toolset's ports.Box and streams each output
// chunk into the configured ActivitySink.
func (t *Toolset) Shell(ctx context.Context, tc loop.ToolContext, args ShellArgs) (ShellResult, error) {
	res, _, err := t.execShell(ctx, tc, args)
	return res, err
}

func (t *Toolset) execShell(ctx context.Context, tc loop.ToolContext, args ShellArgs) (ShellResult, int, error) {
	ctx, span := t.tracer.Start(ctx, "tools.fs.shell",
		trace.WithAttributes(attribute.String("tool", ToolShell)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		t.logOutcome(ctx, tc, ToolShell, "cancelled", -1)
		return ShellResult{ExitCode: -1}, 0, err
	}

	argv, err := t.resolveShellArgv(args)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, tc, ToolShell, "invalid_input", -1)
		return ShellResult{ExitCode: -1}, 0, err
	}

	cwd := t.workspaceDir
	if strings.TrimSpace(args.Cwd) != "" {
		resolvedCwd, pathErr := resolveWorkspacePath(t.workspaceDir, args.Cwd, true)
		if pathErr != nil {
			span.RecordError(pathErr)
			span.SetStatus(codes.Error, "path_escape")
			t.logOutcome(ctx, tc, ToolShell, "path_escape", -1)
			return ShellResult{ExitCode: -1}, 0, pathErr
		}
		cwd = resolvedCwd
	}
	if err := t.checkExistingConfinement(ctx, cwd); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "path_escape")
		t.logOutcome(ctx, tc, ToolShell, "path_escape", -1)
		return ShellResult{ExitCode: -1}, 0, err
	}

	timeout, err := t.resolveShellTimeout(args)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_timeout")
		t.logOutcome(ctx, tc, ToolShell, "invalid_input", -1)
		return ShellResult{ExitCode: -1}, 0, err
	}

	timeoutMs := int(timeout / time.Millisecond)
	if timeoutMs <= 0 {
		timeoutMs = 1
	}

	execReq := ports.ExecRequest{
		Argv:      argv,
		Cwd:       cwd,
		Env:       cloneStringMap(args.Env),
		TimeoutMs: timeoutMs,
	}
	if args.Stdin != "" {
		execReq.Stdin = []byte(args.Stdin)
	}

	execCtx, cancelExec, didTimeout := t.withExecTimeout(ctx, timeout)
	defer cancelExec()

	chunksCh := make(chan ports.ExecChunk, execChunkBuffer)
	var (
		stdoutBuf  bytes.Buffer
		stderrBuf  bytes.Buffer
		totalBytes int
		chunkCount int
		truncated  bool
	)

	consumeDone := make(chan struct{})
	go func() {
		defer close(consumeDone)
		for ch := range chunksCh {
			stream := ch.Stream
			if stream == "" {
				stream = ports.ExecStreamStdout
			}
			chunkText := t.scrub(string(ch.Data))
			if stream == ports.ExecStreamStderr {
				appendBounded(&stderrBuf, chunkText, t.maxOutputBytes, &totalBytes, &truncated)
			} else {
				appendBounded(&stdoutBuf, chunkText, t.maxOutputBytes, &totalBytes, &truncated)
			}
			idx := chunkCount
			chunkCount++
			if t.activity != nil {
				ev := ActivityEvent{
					AccountID:      tc.AccountID,
					BotID:          tc.BotID,
					ConversationID: tc.ConversationID,
					RunID:          tc.RunID,
					CallID:         tc.Call.ID,
					Tool:           ToolShell,
					Kind:           ActivityKindShellOutput,
					Stream:         stream,
					ChunkIndex:     idx,
					Data:           chunkText,
					At:             t.nowUTC(),
				}
				_ = t.activity.Emit(ctx, ev)
			}
		}
	}()

	execRes, execErr := t.box.Exec(execCtx, execReq, chunksCh)
	<-consumeDone
	cancelExec()

	// Re-scrub accumulated buffers so secrets split across chunk boundaries are also redacted.
	stdoutStr := t.scrub(stdoutBuf.String())
	stderrStr := t.scrub(stderrBuf.String())

	timedOut := (execRes != nil && execRes.TimedOut) ||
		(execErr != nil && ctx.Err() == nil && (didTimeout() || errors.Is(execErr, context.DeadlineExceeded)))

	if timedOut {
		res := ShellResult{
			ExitCode:  -1,
			Stdout:    stdoutStr,
			Stderr:    stderrStr,
			TimedOut:  true,
			Truncated: truncated || (execRes != nil && execRes.Truncated),
			Cwd:       cwd,
		}
		span.SetAttributes(
			attribute.Bool("timed_out", true),
			attribute.Int("exit_code", -1),
		)
		span.RecordError(ErrTimeout)
		span.SetStatus(codes.Error, "timeout")
		t.logOutcome(ctx, tc, ToolShell, "timeout", -1)
		return res, chunkCount, fmt.Errorf("%w after %s", ErrTimeout, timeout)
	}

	if execErr != nil {
		outcome := "error"
		if ctx.Err() != nil {
			outcome = "cancelled"
		} else if errors.Is(execErr, ports.ErrPathEscape) {
			outcome = "path_escape"
		}
		span.RecordError(execErr)
		span.SetStatus(codes.Error, outcome)
		t.logOutcome(ctx, tc, ToolShell, outcome, -1)
		return ShellResult{
			ExitCode:  -1,
			Stdout:    stdoutStr,
			Stderr:    stderrStr,
			Truncated: truncated,
			Cwd:       cwd,
		}, chunkCount, execErr
	}

	exitCode := 0
	resTruncated := truncated
	if execRes != nil {
		exitCode = execRes.ExitCode
		resTruncated = resTruncated || execRes.Truncated
	}

	res := ShellResult{
		ExitCode:  exitCode,
		Stdout:    stdoutStr,
		Stderr:    stderrStr,
		TimedOut:  false,
		Truncated: resTruncated,
		Cwd:       cwd,
	}

	outcome := "ok"
	if exitCode != 0 {
		outcome = "nonzero_exit"
	}
	span.SetAttributes(
		attribute.Bool("timed_out", false),
		attribute.Int("exit_code", exitCode),
	)
	span.SetStatus(codes.Ok, outcome)
	t.logOutcome(ctx, tc, ToolShell, outcome, exitCode)
	return res, chunkCount, nil
}

func (t *Toolset) withExecTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc, func() bool) {
	if t.clock == nil {
		execCtx, cancel := context.WithTimeout(ctx, timeout)
		return execCtx, cancel, func() bool {
			return errors.Is(execCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
		}
	}

	execCtx, cancel := context.WithCancel(ctx)
	var (
		mu       sync.Mutex
		timedOut bool
		done     = make(chan struct{})
	)
	timerCh := t.clock.After(timeout)
	go func() {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-timerCh:
			mu.Lock()
			timedOut = true
			mu.Unlock()
			cancel()
		}
	}()
	cleanup := func() {
		select {
		case <-done:
		default:
			close(done)
		}
		cancel()
	}
	checkTimeout := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return timedOut
	}
	return execCtx, cleanup, checkTimeout
}

func (t *Toolset) resolveShellTimeout(args ShellArgs) (time.Duration, error) {
	if args.TimeoutMs < 0 || args.TimeoutSec < 0 {
		return 0, fmt.Errorf("%w: timeout must be positive", ports.ErrInvalidInput)
	}
	if args.TimeoutMs > 0 && args.TimeoutSec > 0 {
		return 0, fmt.Errorf("%w: specify either timeout_ms or timeout_sec, not both", ports.ErrInvalidInput)
	}
	timeout := t.defaultTimeout
	if args.TimeoutMs > 0 {
		maxMs := int(t.maxTimeout / time.Millisecond)
		if args.TimeoutMs >= maxMs {
			timeout = t.maxTimeout
		} else {
			timeout = time.Duration(args.TimeoutMs) * time.Millisecond
		}
	} else if args.TimeoutSec > 0 {
		maxSec := int(t.maxTimeout / time.Second)
		if args.TimeoutSec >= maxSec {
			timeout = t.maxTimeout
		} else {
			timeout = time.Duration(args.TimeoutSec) * time.Second
		}
	}
	if timeout > t.maxTimeout {
		timeout = t.maxTimeout
	}
	return timeout, nil
}

func (t *Toolset) resolveShellArgv(args ShellArgs) ([]string, error) {
	cmdText := strings.TrimSpace(args.Command)
	cmdAlias := strings.TrimSpace(args.Cmd)
	if cmdText != "" && cmdAlias != "" && cmdText != cmdAlias {
		return nil, fmt.Errorf("%w: specify either command or cmd, not both", ports.ErrInvalidInput)
	}
	if cmdText == "" {
		cmdText = cmdAlias
	}
	if len(args.Argv) > 0 && cmdText != "" {
		return nil, fmt.Errorf("%w: specify either argv or command, not both", ports.ErrInvalidInput)
	}
	if len(args.Argv) > 0 {
		if strings.TrimSpace(args.Argv[0]) == "" {
			return nil, fmt.Errorf("%w: argv[0] must be non-empty", ports.ErrInvalidInput)
		}
		argv := make([]string, len(args.Argv))
		copy(argv, args.Argv)
		return argv, nil
	}
	if cmdText == "" {
		return nil, fmt.Errorf("%w: command or argv is required", ports.ErrInvalidInput)
	}
	return parseShellCommand(cmdText, t.shellBinary), nil
}

// parseShellCommand splits simple command lines (such as `echo hi`) into direct argv so
// they execute directly on both real hosts and ports/computer/fake.Box without requiring /bin/sh.
// Commands containing shell metacharacters, pipelines, redirections, variable expansions, or
// leading env assignments wrap in `<shellBinary> -c <command>`.
func parseShellCommand(command, shellBinary string) []string {
	if hasShellMeta(command) {
		return []string{shellBinary, "-c", command}
	}
	tokens, ok := tokenizeSimpleCommand(command)
	if !ok || len(tokens) == 0 {
		return []string{shellBinary, "-c", command}
	}
	if strings.ContainsRune(tokens[0], '=') {
		return []string{shellBinary, "-c", command}
	}
	return tokens
}

func hasShellMeta(s string) bool {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			switch c {
			case '\\':
				escaped = true
			case '"':
				inDouble = false
			case '$', '`':
				return true
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '|', '&', ';', '<', '>', '(', ')', '`', '$', '\n', '\r', '*', '?', '[', ']', '~', '{', '}', '#':
			return true
		}
	}
	return inSingle || inDouble || escaped
}

func tokenizeSimpleCommand(s string) ([]string, bool) {
	var (
		tokens   []string
		cur      strings.Builder
		hasToken bool
		inSingle bool
		inDouble bool
		escaped  bool
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
			hasToken = true
			escaped = false
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
			hasToken = true
			continue
		}
		if inDouble {
			switch c {
			case '\\':
				if i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
					escaped = true
				} else {
					cur.WriteByte(c)
				}
			case '"':
				inDouble = false
			default:
				cur.WriteByte(c)
			}
			hasToken = true
			continue
		}
		switch c {
		case ' ', '\t':
			if hasToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				hasToken = false
			}
		case '\\':
			escaped = true
			hasToken = true
		case '\'':
			inSingle = true
			hasToken = true
		case '"':
			inDouble = true
			hasToken = true
		default:
			cur.WriteByte(c)
			hasToken = true
		}
	}
	if inSingle || inDouble || escaped {
		return nil, false
	}
	if hasToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, true
}

func appendBounded(dst *bytes.Buffer, text string, limit int, total *int, truncated *bool) {
	if len(text) == 0 {
		return
	}
	if *total >= limit {
		*truncated = true
		return
	}
	remaining := limit - *total
	if len(text) > remaining {
		cut := remaining
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		if cut > 0 {
			dst.WriteString(text[:cut])
			*total += cut
		}
		*truncated = true
		return
	}
	dst.WriteString(text)
	*total += len(text)
}

func (t *Toolset) scrub(s string) string {
	if s == "" {
		return s
	}
	out := s
	if t.scrubFn != nil {
		out = t.scrubFn(out)
	}
	out = reHeaderSecret.ReplaceAllStringFunc(out, func(match string) string {
		parts := reHeaderSecret.FindStringSubmatch(match)
		if len(parts) < 6 {
			return telemetry.RedactedPlaceholder
		}
		prefix := parts[1] + parts[2]
		switch {
		case parts[3] != "":
			return prefix + `"` + telemetry.RedactedPlaceholder + `"`
		case parts[4] != "":
			return prefix + `'` + telemetry.RedactedPlaceholder + `'`
		default:
			return prefix + telemetry.RedactedPlaceholder
		}
	})
	return telemetry.ScrubString(out, false)
}

func (t *Toolset) nowUTC() time.Time {
	if t.clock != nil {
		return t.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (t *Toolset) logOutcome(ctx context.Context, tc loop.ToolContext, tool, outcome string, exitCode int) {
	attrs := []any{
		slog.String("account_id", tc.AccountID),
		slog.String("bot_id", tc.BotID),
		slog.String("run_id", tc.RunID),
		slog.String("tool", tool),
		slog.String("outcome", outcome),
	}
	if tool == ToolShell {
		attrs = append(attrs, slog.Int("exit_code", exitCode))
	}
	t.logger.InfoContext(ctx, EventRunToolsFS, attrs...)
}

func normalizeWorkspaceDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultWorkspaceDir, nil
	}
	if strings.ContainsRune(trimmed, '\x00') || strings.ContainsRune(trimmed, '\\') {
		return "", ErrInvalidWorkspace
	}
	if !strings.HasPrefix(trimmed, "/") {
		return "", ErrInvalidWorkspace
	}
	cleaned := path.Clean(trimmed)
	if cleaned != ports.BoxHomeDir && !strings.HasPrefix(cleaned, ports.BoxHomeDir+"/") {
		return "", ErrInvalidWorkspace
	}
	return cleaned, nil
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func boolPtr(v bool) *bool { return &v }

package stdio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// BoxTransport runs a stdio MCP server configured with runs_on: computer by
// invoking the command through ports.Box.Exec and bridging JSON-RPC 2.0 stdio
// frames over ExecRequest.Stdin and streamed ports.ExecChunk stdout/stderr.
type BoxTransport struct {
	ServerName string
	AccountID  string
	BotID      string
	RunID      string

	Box     ports.Box
	Command string
	Args    []string
	Cwd     string

	// Env carries already-resolved environment variables forwarded to Box.Exec.
	// Values are never logged.
	Env map[string]string

	// SecretEnv optionally maps env var names to ports.SecretRef URIs resolved
	// via Secrets at Connect time. Values are never logged.
	SecretEnv map[string]string
	Secrets   ports.Secrets

	InitTimeout   time.Duration
	CallTimeout   time.Duration
	ClientName    string
	ClientVersion string

	Logger *slog.Logger
	Clock  ports.Clock
	Tracer trace.Tracer

	// OnExec is an optional hook invoked immediately before each Box.Exec call
	// (1-based). Useful in tests to verify zero retry storms.
	OnExec func(attempt int)
}

// LogValue implements slog.LogValuer without exposing Env, SecretEnv, or raw args.
func (t BoxTransport) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("server", t.ServerName),
		slog.String("placement", string(registry.RunsOnComputer)),
		slog.String("command", filepath.Base(strings.TrimSpace(t.Command))),
		slog.Int("arg_count", len(t.Args)),
		slog.Int("env_count", len(t.Env)+len(t.SecretEnv)),
		slog.String("cwd", t.Cwd),
	)
}

// Connect verifies the stdio MCP server inside the companion computer via a
// single ports.Box.Exec initialize handshake and returns a live *BoxSession.
//
// If the command fails to start, exits non-zero, or exits before returning an
// initialize response, Connect returns *UnreachableError (wrapping ErrUnreachable)
// with the scrubbed last stderr line and zero retries.
func (t BoxTransport) Connect(ctx context.Context) (*BoxSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t.Box == nil {
		return nil, fmt.Errorf("%w: computer box is required", ports.ErrInvalidInput)
	}
	cmdName := strings.TrimSpace(t.Command)
	if cmdName == "" {
		return nil, fmt.Errorf("%w: stdio command is required", ports.ErrInvalidInput)
	}

	resolvedEnv, err := resolveTransportEnv(ctx, t.Env, t.SecretEnv, t.Secrets)
	if err != nil {
		return nil, err
	}

	scrubber := newSecretScrubber(resolvedEnv)
	logger := t.Logger
	if logger == nil {
		logger = telemetry.NewLogger("hugod", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	}
	tracer := t.Tracer
	if tracer == nil {
		tracer = otel.Tracer("github.com/hugo-ai/hugo/internal/mcp/stdio")
	}

	initTimeout := t.InitTimeout
	if initTimeout <= 0 {
		initTimeout = DefaultInitTimeout
	}
	callTimeout := t.CallTimeout
	if callTimeout <= 0 {
		callTimeout = DefaultCallTimeout
	}
	cwd := strings.TrimSpace(t.Cwd)
	if cwd == "" {
		cwd = ports.BoxHomeDir
	}
	clientName := strings.TrimSpace(t.ClientName)
	if clientName == "" {
		clientName = DefaultClientName
	}
	clientVersion := strings.TrimSpace(t.ClientVersion)
	if clientVersion == "" {
		clientVersion = buildinfo.FullVersion()
	}

	argv := make([]string, 0, 1+len(t.Args))
	argv = append(argv, cmdName)
	argv = append(argv, t.Args...)

	ctx, span := tracer.Start(ctx, "mcp.stdio.connect",
		trace.WithAttributes(
			attribute.String("mcp.transport", string(registry.TransportStdio)),
			attribute.String("mcp.placement", string(registry.RunsOnComputer)),
		),
	)
	defer span.End()

	sessionCtx, sessionCancel := context.WithCancel(context.Background())
	s := &BoxSession{
		serverName:    t.ServerName,
		accountID:     t.AccountID,
		botID:         t.BotID,
		runID:         t.RunID,
		box:           t.Box,
		argv:          argv,
		cwd:           cwd,
		env:           cloneEnvMap(resolvedEnv),
		initTimeout:   initTimeout,
		callTimeout:   callTimeout,
		clientName:    clientName,
		clientVersion: clientVersion,
		scrubber:      scrubber,
		logger:        logger,
		tracer:        tracer,
		onExec:        t.OnExec,
		sessionCtx:    sessionCtx,
		sessionCancel: sessionCancel,
	}

	initCtx := ctx
	var cancel context.CancelFunc
	if initTimeout > 0 {
		initCtx, cancel = context.WithTimeout(ctx, initTimeout)
		defer cancel()
	}

	raw, err := s.execInitialize(initCtx)
	if err != nil {
		sessionCancel()
		span.RecordError(err)
		span.SetStatus(codes.Error, "unreachable")
		var exitCode *int
		var uErr *UnreachableError
		if errors.As(err, &uErr) {
			exitCode = uErr.ExitCode
		}
		emitStdioLog(ctx, logger, t.AccountID, t.BotID, t.RunID, "unreachable", t.ServerName, registry.RunsOnComputer, true, 1, exitCode)
		return nil, err
	}

	var initResp struct {
		ProtocolVersion string     `json:"protocolVersion"`
		ServerInfo      ServerInfo `json:"serverInfo"`
	}
	if err := json.Unmarshal(raw, &initResp); err != nil {
		sessionCancel()
		uErr := &UnreachableError{
			Server:     t.ServerName,
			Placement:  registry.RunsOnComputer,
			Reason:     "invalid initialize response",
			LastStderr: s.LastStderr(),
			Attempts:   1,
			Cause:      err,
		}
		span.RecordError(uErr)
		span.SetStatus(codes.Error, "unreachable")
		emitStdioLog(ctx, logger, t.AccountID, t.BotID, t.RunID, "unreachable", t.ServerName, registry.RunsOnComputer, true, 1, nil)
		return nil, uErr
	}
	protoVer := strings.TrimSpace(initResp.ProtocolVersion)
	if protoVer == "" {
		protoVer = DefaultProtocolVersion
	}

	s.mu.Lock()
	s.protocolVersion = protoVer
	s.serverInfo = initResp.ServerInfo
	s.mu.Unlock()

	emitStdioLog(ctx, logger, t.AccountID, t.BotID, t.RunID, "connected", t.ServerName, registry.RunsOnComputer, true, 1, nil)
	return s, nil
}

// BoxSession implements ports.MCPSession for a runs_on: computer stdio MCP
// server bridged through ports.Box.Exec. All methods are safe for concurrent use.
type BoxSession struct {
	serverName    string
	accountID     string
	botID         string
	runID         string
	box           ports.Box
	argv          []string
	cwd           string
	env           map[string]string
	initTimeout   time.Duration
	callTimeout   time.Duration
	clientName    string
	clientVersion string
	scrubber      *secretScrubber
	logger        *slog.Logger
	tracer        trace.Tracer
	onExec        func(attempt int)

	execCount     atomic.Int64
	sessionCtx    context.Context
	sessionCancel context.CancelFunc
	closeOnce     sync.Once

	mu              sync.Mutex
	closed          bool
	protocolVersion string
	serverInfo      ServerInfo
	lastStderr      string
}

var _ ports.MCPSession = (*BoxSession)(nil)

// LogValue implements slog.LogValuer without exposing secrets.
func (s *BoxSession) LogValue() slog.Value {
	if s == nil {
		return slog.StringValue("<nil>")
	}
	s.mu.Lock()
	proto := s.protocolVersion
	closed := s.closed
	s.mu.Unlock()
	return slog.GroupValue(
		slog.String("server", s.serverName),
		slog.String("placement", string(registry.RunsOnComputer)),
		slog.String("protocol_version", proto),
		slog.Int64("exec_count", s.execCount.Load()),
		slog.Bool("closed", closed),
	)
}

// ProtocolVersion returns the negotiated MCP protocol version.
func (s *BoxSession) ProtocolVersion() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.protocolVersion
}

// ServerInfo returns the peer serverInfo reported during initialize.
func (s *BoxSession) ServerInfo() ServerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.serverInfo
}

// LastStderr returns the most recent scrubbed stderr line captured from Box.Exec.
func (s *BoxSession) LastStderr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastStderr
}

// ExecCount returns the number of Box.Exec invocations performed by this session.
func (s *BoxSession) ExecCount() int64 {
	return s.execCount.Load()
}

// Ping sends an MCP JSON-RPC "ping" request through ports.Box.Exec.
func (s *BoxSession) Ping(ctx context.Context) error {
	_, err := s.rpc(ctx, "ping", map[string]any{})
	return err
}

// Tools returns all tools advertised by the in-computer MCP server.
func (s *BoxSession) Tools(ctx context.Context) ([]ports.MCPTool, error) {
	var all []ports.MCPTool
	cursor := ""
	seenCursors := make(map[string]struct{})
	for page := 0; page < maxPaginationPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := s.rpc(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Tools      []ports.MCPTool `json:"tools"`
			NextCursor string          `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, fmt.Errorf("mcp stdio: decode tools/list response: %w", err)
		}
		all = append(all, resp.Tools...)
		next := strings.TrimSpace(resp.NextCursor)
		if next == "" {
			break
		}
		if _, dup := seenCursors[next]; dup {
			break
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}
	return all, nil
}

// Call invokes a tool on the in-computer MCP server through ports.Box.Exec.
func (s *BoxSession) Call(ctx context.Context, name string, args map[string]any) (*ports.MCPToolResult, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: tool name is required", ports.ErrInvalidInput)
	}
	if args == nil {
		args = map[string]any{}
	}
	raw, err := s.rpc(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		return nil, mapToolCallError(err, name)
	}
	var res ports.MCPToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("mcp stdio: decode tools/call response: %w", err)
	}
	return &res, nil
}

// Resources returns all resources exposed by the in-computer MCP server.
func (s *BoxSession) Resources(ctx context.Context) ([]ports.MCPResource, error) {
	var all []ports.MCPResource
	cursor := ""
	seenCursors := make(map[string]struct{})
	for page := 0; page < maxPaginationPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := s.rpc(ctx, "resources/list", params)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Resources  []ports.MCPResource `json:"resources"`
			NextCursor string              `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, fmt.Errorf("mcp stdio: decode resources/list response: %w", err)
		}
		all = append(all, resp.Resources...)
		next := strings.TrimSpace(resp.NextCursor)
		if next == "" {
			break
		}
		if _, dup := seenCursors[next]; dup {
			break
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}
	return all, nil
}

// ReadResource reads the resource identified by uri from the in-computer MCP server.
func (s *BoxSession) ReadResource(ctx context.Context, uri string) ([]ports.MCPResourceContents, error) {
	if strings.TrimSpace(uri) == "" {
		return nil, fmt.Errorf("%w: resource uri is required", ports.ErrInvalidInput)
	}
	raw, err := s.rpc(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		return nil, mapReadResourceError(err, uri)
	}
	var resp struct {
		Contents []ports.MCPResourceContents `json:"contents"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("mcp stdio: decode resources/read response: %w", err)
	}
	return resp.Contents, nil
}

// Prompts returns all prompt templates advertised by the in-computer MCP server.
func (s *BoxSession) Prompts(ctx context.Context) ([]ports.MCPPrompt, error) {
	var all []ports.MCPPrompt
	cursor := ""
	seenCursors := make(map[string]struct{})
	for page := 0; page < maxPaginationPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := s.rpc(ctx, "prompts/list", params)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Prompts    []ports.MCPPrompt `json:"prompts"`
			NextCursor string            `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, fmt.Errorf("mcp stdio: decode prompts/list response: %w", err)
		}
		all = append(all, resp.Prompts...)
		next := strings.TrimSpace(resp.NextCursor)
		if next == "" {
			break
		}
		if _, dup := seenCursors[next]; dup {
			break
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}
	return all, nil
}

// Close marks the session closed and cancels any active Box.Exec calls.
// Close is idempotent.
func (s *BoxSession) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.sessionCancel()
		emitStdioLog(context.Background(), s.logger, s.accountID, s.botID, s.runID, "closed", s.serverName, registry.RunsOnComputer, true, int(s.execCount.Load()), nil)
	})
	return nil
}

func (s *BoxSession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *BoxSession) initializeFrames() ([]byte, error) {
	initReq := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "initialize",
		Params: map[string]any{
			"protocolVersion": DefaultProtocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo": map[string]any{
				"name":    s.clientName,
				"version": s.clientVersion,
			},
		},
	}
	notif := jsonRPCNotification{
		JSONRPC: "2.0",
		Method:  "notifications/initialized",
	}
	var buf bytes.Buffer
	rawInit, err := json.Marshal(initReq)
	if err != nil {
		return nil, err
	}
	buf.Write(rawInit)
	buf.WriteByte('\n')

	rawNotif, err := json.Marshal(notif)
	if err != nil {
		return nil, err
	}
	buf.Write(rawNotif)
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

func (s *BoxSession) execInitialize(ctx context.Context) (json.RawMessage, error) {
	stdin, err := s.initializeFrames()
	if err != nil {
		return nil, err
	}
	return s.bridgeExec(ctx, stdin, 1, s.initTimeout)
}

func (s *BoxSession) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.isClosed() {
		return nil, ports.ErrMCPSessionClosed
	}

	stdin, err := s.initializeFrames()
	if err != nil {
		return nil, err
	}
	reqBytes, err := json.Marshal(jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      2,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return nil, err
	}
	stdin = append(stdin, reqBytes...)
	stdin = append(stdin, '\n')

	return s.bridgeExec(ctx, stdin, 2, s.callTimeout)
}

func (s *BoxSession) bridgeExec(ctx context.Context, stdin []byte, targetID int64, defaultTimeout time.Duration) (json.RawMessage, error) {
	if s.isClosed() {
		return nil, ports.ErrMCPSessionClosed
	}

	attempt := int(s.execCount.Add(1))
	if s.onExec != nil {
		s.onExec(attempt)
	}

	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Tie execCtx to session Close() as well as caller ctx.
	stopSessionWatch := make(chan struct{})
	go func() {
		select {
		case <-s.sessionCtx.Done():
			cancel()
		case <-stopSessionWatch:
		}
	}()
	defer close(stopSessionWatch)

	var timeout time.Duration
	if deadline, ok := execCtx.Deadline(); ok {
		timeout = time.Until(deadline)
		if timeout <= 0 {
			return nil, context.DeadlineExceeded
		}
	} else if defaultTimeout > 0 {
		timeout = defaultTimeout
		var tCancel context.CancelFunc
		execCtx, tCancel = context.WithTimeout(execCtx, defaultTimeout)
		defer tCancel()
	}

	timeoutMs := 0
	if timeout > 0 {
		ms := int(timeout.Milliseconds())
		if ms < 1 {
			ms = 1
		}
		timeoutMs = ms
	}

	req := ports.ExecRequest{
		Argv:      slices.Clone(s.argv),
		Cwd:       s.cwd,
		Env:       cloneEnvMap(s.env),
		TimeoutMs: timeoutMs,
		Stdin:     stdin,
	}

	chunks := make(chan ports.ExecChunk, 64)
	type execOutcome struct {
		res *ports.ExecResult
		err error
	}
	execDone := make(chan execOutcome, 1)
	go func() {
		res, err := s.box.Exec(execCtx, req, chunks)
		execDone <- execOutcome{res: res, err: err}
	}()

	stderr := newStderrTracker(s.scrubber)
	acc := newLineAccumulator(MaxLineBytes)

	var (
		matched     bool
		matchedRaw  json.RawMessage
		matchedErr  error
		lineTooLong bool
	)

	handleLine := func(raw []byte) {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || matched {
			return
		}
		inspect := func(msg jsonRPCMessage) {
			if matched || msg.Method != "" {
				return
			}
			id, ok := parseNumericID(msg.ID)
			if !ok || id != targetID {
				return
			}
			matched = true
			if msg.Error != nil {
				matchedErr = &rpcError{
					Code:    msg.Error.Code,
					Message: s.scrubber.Scrub(msg.Error.Message),
				}
				return
			}
			res := msg.Result
			if len(bytes.TrimSpace(res)) == 0 {
				res = json.RawMessage("{}")
			}
			matchedRaw = append(json.RawMessage(nil), res...)
		}

		if trimmed[0] == '[' {
			var batch []jsonRPCMessage
			if err := json.Unmarshal(trimmed, &batch); err != nil {
				return
			}
			for _, msg := range batch {
				inspect(msg)
			}
			return
		}
		var msg jsonRPCMessage
		if err := json.Unmarshal(trimmed, &msg); err != nil {
			return
		}
		inspect(msg)
	}

	for chunk := range chunks {
		switch chunk.Stream {
		case ports.ExecStreamStderr:
			_, _ = stderr.Write(chunk.Data)
		default:
			if acc.Write(chunk.Data, handleLine) {
				lineTooLong = true
			}
		}
	}
	if acc.Flush(handleLine) {
		lineTooLong = true
	}

	outcome := <-execDone
	lastStderr := stderr.LastLine()
	if lastStderr != "" {
		s.mu.Lock()
		s.lastStderr = lastStderr
		s.mu.Unlock()
	}

	if s.isClosed() {
		return nil, ports.ErrMCPSessionClosed
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if outcome.err != nil {
		return nil, &UnreachableError{
			Server:     s.serverName,
			Placement:  registry.RunsOnComputer,
			Reason:     s.scrubber.Scrub(fmt.Sprintf("box exec failed: %v", outcome.err)),
			LastStderr: lastStderr,
			Attempts:   attempt,
			Cause:      outcome.err,
		}
	}

	if outcome.res != nil && outcome.res.TimedOut {
		code := outcome.res.ExitCode
		return nil, &UnreachableError{
			Server:     s.serverName,
			Placement:  registry.RunsOnComputer,
			Reason:     "box exec timed out",
			LastStderr: lastStderr,
			ExitCode:   &code,
			Attempts:   attempt,
			Cause:      context.DeadlineExceeded,
		}
	}

	if matched {
		if matchedErr != nil {
			return nil, matchedErr
		}
		if outcome.res == nil || outcome.res.ExitCode == 0 {
			return matchedRaw, nil
		}
	}

	if lineTooLong {
		return nil, &UnreachableError{
			Server:     s.serverName,
			Placement:  registry.RunsOnComputer,
			Reason:     fmt.Sprintf("response frame exceeds %d bytes", MaxLineBytes),
			LastStderr: lastStderr,
			Attempts:   attempt,
		}
	}

	var exitCode *int
	reason := "command exited before responding"
	if outcome.res != nil {
		c := outcome.res.ExitCode
		exitCode = &c
		if c != 0 {
			reason = "command exited with non-zero status"
		}
	}
	return nil, &UnreachableError{
		Server:     s.serverName,
		Placement:  registry.RunsOnComputer,
		Reason:     reason,
		LastStderr: lastStderr,
		ExitCode:   exitCode,
		Attempts:   attempt,
	}
}

type lineAccumulator struct {
	maxBytes int
	buf      []byte
	tooLong  bool
}

func newLineAccumulator(maxBytes int) *lineAccumulator {
	return &lineAccumulator{maxBytes: maxBytes}
}

func (a *lineAccumulator) Write(data []byte, onLine func([]byte)) (sawTooLong bool) {
	for _, b := range data {
		if b == '\n' {
			if a.tooLong {
				sawTooLong = true
				a.tooLong = false
				a.buf = a.buf[:0]
				continue
			}
			line := a.buf
			a.buf = a.buf[:0]
			onLine(line)
			continue
		}
		if b == '\r' || a.tooLong {
			continue
		}
		if len(a.buf) >= a.maxBytes {
			a.tooLong = true
			a.buf = a.buf[:0]
			sawTooLong = true
			continue
		}
		a.buf = append(a.buf, b)
	}
	return sawTooLong
}

func (a *lineAccumulator) Flush(onLine func([]byte)) (sawTooLong bool) {
	if a.tooLong {
		a.tooLong = false
		a.buf = a.buf[:0]
		return true
	}
	if len(a.buf) > 0 {
		line := a.buf
		a.buf = a.buf[:0]
		onLine(line)
	}
	return false
}

func cloneEnvMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

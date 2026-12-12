package playwright

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// EnvPlaywrightMCPCmd overrides the default stdio launch command for @playwright/mcp.
	EnvPlaywrightMCPCmd = "BROWSER_PLAYWRIGHT_MCP_CMD"

	defaultPlaywrightMCPCmd = "npx --no-install @playwright/mcp"
	maxStdioLineBytes       = 16 << 20
	maxStdioStderrBytes     = 16 << 10
	stdioGracefulCloseWait  = 1500 * time.Millisecond
)

// StdioCommandFunc constructs the *exec.Cmd used to launch a Playwright MCP
// subprocess over stdio. Tests may inject a deterministic helper command.
type StdioCommandFunc func(ctx context.Context, mode, profileDir string, args []string) (*exec.Cmd, error)

// StdioMCPConfig configures a stdio Playwright MCP subprocess session.
type StdioMCPConfig struct {
	Command        string
	ExtraArgs      []string
	Mode           string // "stateless" | "persistent"
	ProfileID      string
	ProfileDir     string
	Headless       bool
	CommandFactory StdioCommandFunc
	Env            []string
}

// StdioMCPSession implements ports.MCPSession over newline-delimited JSON-RPC 2.0
// stdin/stdout pipes to a @playwright/mcp child process with clean process-group reaping.
type StdioMCPSession struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *cappedBuffer

	writeMu sync.Mutex
	nextID  atomic.Int64

	mu      sync.Mutex
	pending map[int64]chan rpcResponse
	closed  bool

	exited     atomic.Bool
	exitedCh   chan struct{}
	readerDone chan struct{}
	closeOnce  sync.Once
}

var _ ports.MCPSession = (*StdioMCPSession)(nil)

// ResolvePlaywrightCommand parses override (or BROWSER_PLAYWRIGHT_MCP_CMD, else
// "npx --no-install @playwright/mcp") into an executable path and argument vector
// without invoking a shell.
func ResolvePlaywrightCommand(override string) (bin string, baseArgs []string, err error) {
	raw := strings.TrimSpace(override)
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv(EnvPlaywrightMCPCmd))
	}
	if raw == "" {
		raw = defaultPlaywrightMCPCmd
	}
	parts, err := splitCommandLine(raw)
	if err != nil {
		return "", nil, fmt.Errorf("%w: parse %s: %v", ports.ErrInvalidInput, EnvPlaywrightMCPCmd, err)
	}
	if len(parts) == 0 {
		return "", nil, fmt.Errorf("%w: empty playwright mcp command", ports.ErrInvalidInput)
	}
	resolvedBin, lookErr := exec.LookPath(parts[0])
	if lookErr != nil {
		return "", nil, fmt.Errorf("%w: playwright mcp binary %q not found", ports.ErrBackendUnavailable, parts[0])
	}
	return resolvedBin, parts[1:], nil
}

// BuildStdioArgs constructs deterministic CLI flags for @playwright/mcp.
func BuildStdioArgs(baseArgs []string, mode, profileDir string, headless bool, extraArgs []string) []string {
	args := make([]string, 0, len(baseArgs)+len(extraArgs)+4)
	args = append(args, baseArgs...)
	if headless {
		args = append(args, "--headless")
	}
	if strings.EqualFold(mode, "persistent") && strings.TrimSpace(profileDir) != "" {
		args = append(args, "--user-data-dir="+profileDir)
	} else {
		args = append(args, "--isolated")
	}
	if len(extraArgs) > 0 {
		args = append(args, extraArgs...)
	}
	return args
}

// DialStdio launches a @playwright/mcp subprocess and completes the MCP
// initialize + notifications/initialized handshake over stdio.
func DialStdio(ctx context.Context, cfg StdioMCPConfig) (*StdioMCPSession, DialMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, DialMeta{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = "stateless"
	}

	var (
		cmd *exec.Cmd
		err error
	)
	if cfg.CommandFactory != nil {
		args := BuildStdioArgs(nil, mode, cfg.ProfileDir, cfg.Headless, cfg.ExtraArgs)
		cmd, err = cfg.CommandFactory(ctx, mode, cfg.ProfileDir, args)
		if err != nil {
			return nil, DialMeta{}, fmt.Errorf("%w: build stdio command: %v", ports.ErrBackendUnavailable, err)
		}
		if cmd == nil {
			return nil, DialMeta{}, fmt.Errorf("%w: stdio command factory returned nil", ports.ErrBackendUnavailable)
		}
	} else {
		bin, baseArgs, resErr := ResolvePlaywrightCommand(cfg.Command)
		if resErr != nil {
			return nil, DialMeta{}, resErr
		}
		args := BuildStdioArgs(baseArgs, mode, cfg.ProfileDir, cfg.Headless, cfg.ExtraArgs)
		cmd = exec.Command(bin, args...)
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, DialMeta{}, fmt.Errorf("%w: stdin pipe: %v", ports.ErrBackendUnavailable, err)
	}
	// Use an explicit os.Pipe for stdout rather than cmd.StdoutPipe so cmd.Wait
	// in waitLoop never races with readLoop by closing the read end early.
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, DialMeta{}, fmt.Errorf("%w: stdout pipe: %v", ports.ErrBackendUnavailable, err)
	}
	cmd.Stdout = stdoutW
	stderrBuf := newCappedBuffer(maxStdioStderrBytes)
	cmd.Stderr = stderrBuf
	if len(cfg.Env) > 0 {
		if len(cmd.Env) == 0 {
			cmd.Env = append(os.Environ(), cfg.Env...)
		} else {
			cmd.Env = append(cmd.Env, cfg.Env...)
		}
	}
	setProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, DialMeta{}, fmt.Errorf("%w: start playwright mcp subprocess: %s", ports.ErrBackendUnavailable, telemetry.ScrubString(err.Error(), false))
	}
	// Close parent's write end so readLoop observes EOF as soon as the child exits.
	_ = stdoutW.Close()

	sess := &StdioMCPSession{
		cmd:        cmd,
		stdin:      stdin,
		stdout:     stdoutR,
		stderr:     stderrBuf,
		pending:    make(map[int64]chan rpcResponse),
		exitedCh:   make(chan struct{}),
		readerDone: make(chan struct{}),
	}
	go sess.readLoop()
	go sess.waitLoop()

	initParams := map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"mode":            mode,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "hugo-playwright-adapter",
			"version": "1.0.0",
		},
	}
	if strings.TrimSpace(cfg.ProfileID) != "" {
		initParams["profile_id"] = strings.TrimSpace(cfg.ProfileID)
	}

	rawResult, err := sess.callRPC(ctx, "initialize", initParams)
	if err != nil {
		stderrTail := telemetry.ScrubString(sess.stderr.String(), false)
		_ = sess.Close()
		if stderrTail != "" {
			return nil, DialMeta{}, fmt.Errorf("%w: stdio initialize failed: %v (stderr: %s)", ports.ErrBackendUnavailable, err, stderrTail)
		}
		return nil, DialMeta{}, fmt.Errorf("%w: stdio initialize failed: %v", ports.ErrBackendUnavailable, err)
	}

	_ = sess.notifyRPC("notifications/initialized", nil)
	meta := extractInitDialMeta(rawResult, "", cfg.ProfileID)
	return sess, meta, nil
}

// Tools implements ports.MCPSession.
func (s *StdioMCPSession) Tools(ctx context.Context) ([]ports.MCPTool, error) {
	raw, err := s.callRPC(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	return decodeMCPTools(raw)
}

// Call implements ports.MCPSession.
func (s *StdioMCPSession) Call(ctx context.Context, name string, args map[string]any) (*ports.MCPToolResult, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: tool name is required", ports.ErrInvalidInput)
	}
	if args == nil {
		args = map[string]any{}
	}
	raw, err := s.callRPC(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		return nil, err
	}
	return decodeMCPToolResult(raw)
}

// Resources implements ports.MCPSession.
func (s *StdioMCPSession) Resources(ctx context.Context) ([]ports.MCPResource, error) {
	raw, err := s.callRPC(ctx, "resources/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		Resources []ports.MCPResource `json:"resources"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("playwright mcp: decode resources/list: %w", err)
	}
	return payload.Resources, nil
}

// ReadResource implements ports.MCPSession.
func (s *StdioMCPSession) ReadResource(ctx context.Context, uri string) ([]ports.MCPResourceContents, error) {
	raw, err := s.callRPC(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		return nil, err
	}
	var payload struct {
		Contents []ports.MCPResourceContents `json:"contents"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("playwright mcp: decode resources/read: %w", err)
	}
	return payload.Contents, nil
}

// Prompts implements ports.MCPSession.
func (s *StdioMCPSession) Prompts(ctx context.Context) ([]ports.MCPPrompt, error) {
	raw, err := s.callRPC(ctx, "prompts/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		Prompts []ports.MCPPrompt `json:"prompts"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("playwright mcp: decode prompts/list: %w", err)
	}
	return payload.Prompts, nil
}

// PID returns the OS process ID of the launched subprocess, if running.
func (s *StdioMCPSession) PID() int {
	if s.cmd != nil && s.cmd.Process != nil {
		return s.cmd.Process.Pid
	}
	return 0
}

// Close terminates and reaps the subprocess process group cleanly and is idempotent.
func (s *StdioMCPSession) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()

		s.writeMu.Lock()
		_ = s.stdin.Close()
		s.writeMu.Unlock()

		timer := time.NewTimer(stdioGracefulCloseWait)
		select {
		case <-s.exitedCh:
			timer.Stop()
		case <-timer.C:
			killProcessGroup(s.cmd)
			<-s.exitedCh
		}
		_ = s.stdout.Close()
		<-s.readerDone
	})
	return nil
}

func (s *StdioMCPSession) callRPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := s.nextID.Add(1)
	ch := make(chan rpcResponse, 1)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ports.ErrMCPSessionClosed
	}
	if s.exited.Load() {
		s.mu.Unlock()
		return nil, ports.ErrBackendUnavailable
	}
	s.pending[id] = ch
	s.mu.Unlock()

	if err := s.writeFrame(rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}); err != nil {
		s.deletePending(id)
		return nil, fmt.Errorf("%w: stdio write failed", ports.ErrBackendUnavailable)
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			if s.isClosed() {
				return nil, ports.ErrMCPSessionClosed
			}
			return nil, ports.ErrBackendUnavailable
		}
		if resp.Error != nil {
			return nil, mapRPCError(resp.Error)
		}
		return resp.Result, nil
	case <-s.exitedCh:
		s.deletePending(id)
		if s.isClosed() {
			return nil, ports.ErrMCPSessionClosed
		}
		return nil, ports.ErrBackendUnavailable
	case <-ctx.Done():
		s.deletePending(id)
		return nil, ctx.Err()
	}
}

func (s *StdioMCPSession) notifyRPC(method string, params any) error {
	return s.writeFrame(rpcRequest{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
}

func (s *StdioMCPSession) writeFrame(req rpcRequest) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.exited.Load() || s.isClosed() {
		return ports.ErrMCPSessionClosed
	}
	_, err = s.stdin.Write(raw)
	return err
}

func (s *StdioMCPSession) deletePending(id int64) {
	s.mu.Lock()
	delete(s.pending, id)
	s.mu.Unlock()
}

func (s *StdioMCPSession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *StdioMCPSession) readLoop() {
	defer close(s.readerDone)
	br := bufio.NewReaderSize(s.stdout, 64*1024)
	for {
		line, err := readBoundedLine(br, maxStdioLineBytes)
		if err != nil {
			return
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var resp rpcResponse
		if json.Unmarshal(trimmed, &resp) != nil {
			continue
		}
		if len(resp.ID) == 0 {
			continue
		}
		var id int64
		if json.Unmarshal(resp.ID, &id) != nil {
			continue
		}
		s.mu.Lock()
		ch, ok := s.pending[id]
		if ok {
			delete(s.pending, id)
		}
		s.mu.Unlock()
		if ok {
			ch <- resp
		}
	}
}

func (s *StdioMCPSession) waitLoop() {
	_ = s.cmd.Wait()
	s.exited.Store(true)
	close(s.exitedCh)

	s.mu.Lock()
	for id, ch := range s.pending {
		close(ch)
		delete(s.pending, id)
	}
	s.mu.Unlock()
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(buf)+len(frag) > maxBytes {
				return nil, fmt.Errorf("stdio frame exceeds %d bytes", maxBytes)
			}
			buf = append(buf, frag...)
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(buf)+len(frag) > 0 {
				buf = append(buf, frag...)
				return buf, nil
			}
			return nil, err
		}
		if len(buf)+len(frag) > maxBytes {
			return nil, fmt.Errorf("stdio frame exceeds %d bytes", maxBytes)
		}
		if len(buf) == 0 {
			return append([]byte(nil), frag...), nil
		}
		buf = append(buf, frag...)
		return buf, nil
	}
}

func splitCommandLine(raw string) ([]string, error) {
	var (
		args    []string
		cur     strings.Builder
		inToken bool
		quote   rune
		escaped bool
	)
	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			inToken = true
			continue
		}
		if quote != 0 {
			if r == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
				continue
			}
			cur.WriteRune(r)
			inToken = true
			continue
		}
		switch r {
		case '\\':
			escaped = true
			inToken = true
		case '\'', '"':
			quote = r
			inToken = true
		case ' ', '\t', '\n', '\r':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if escaped || quote != 0 {
		return nil, errors.New("unterminated quote or escape in command")
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

type cappedBuffer struct {
	mu  sync.Mutex
	max int
	buf bytes.Buffer
}

func newCappedBuffer(max int) *cappedBuffer {
	return &cappedBuffer{max: max}
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rem := c.max - c.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = c.buf.Write(p[:rem])
		} else {
			_, _ = c.buf.Write(p)
		}
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.buf.String())
}

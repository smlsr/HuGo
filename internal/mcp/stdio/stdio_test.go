// Tests for MCP-STDIO.
package stdio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	computerfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	"github.com/hugo-ai/hugo/pkg/ports/mcp/conformance"
	mcpfake "github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
)

const (
	fixtureModeEnv      = "HUGO_MCP_STDIO_FIXTURE_MODE"
	fixtureCounterEnv   = "HUGO_MCP_STDIO_FIXTURE_COUNTER_FILE"
	fixturePaginateEnv  = "HUGO_MCP_STDIO_FIXTURE_PAGINATE"
	fixtureStderrSecret = "HUGO_MCP_STDIO_FIXTURE_SECRET"
)

// TestHelperMCPStdioServer is invoked as a subprocess by unit tests in this
// package to act as a hermetic MCP JSON-RPC 2.0 stdio server without external
// binaries or network access.
func TestHelperMCPStdioServer(t *testing.T) {
	mode := os.Getenv(fixtureModeEnv)
	if mode == "" {
		return
	}
	exitCode := runFixtureStdioServer(mode)
	os.Exit(exitCode)
}

func runFixtureStdioServer(mode string) int {
	switch mode {
	case "exit-immediate":
		secret := os.Getenv(fixtureStderrSecret)
		fmt.Fprintln(os.Stderr, "boot: loading stdio fixture")
		if secret != "" {
			fmt.Fprintf(os.Stderr, "fatal: handshake failed with secret %s\n", secret)
		} else {
			fmt.Fprintln(os.Stderr, "fatal: immediate startup crash")
		}
		return 42

	case "hang-init":
		// Block until stdin closes so InitTimeout and Close teardown are exercised.
		_, _ = io.Copy(io.Discard, os.Stdin)
		return 0

	case "fixture", "env-check", "crash-after-init", "crash-always-after-init":
		return serveJSONRPCFixture(mode)

	default:
		fmt.Fprintf(os.Stderr, "unknown fixture mode: %s\n", mode)
		return 2
	}
}

func incrementCounterFile(path string) int {
	if path == "" {
		return 1
	}
	raw, _ := os.ReadFile(path)
	n, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	n++
	_ = os.WriteFile(path, []byte(strconv.Itoa(n)), 0o600)
	return n
}

func serveJSONRPCFixture(mode string) int {
	runNumber := incrementCounterFile(os.Getenv(fixtureCounterEnv))
	paginate := os.Getenv(fixturePaginateEnv) == "1"

	fakeSess := mcpfake.New()
	defer func() { _ = fakeSess.Close() }()

	fmt.Fprintln(os.Stderr, "fixture stdio server ready")

	reader := bufio.NewReaderSize(os.Stdin, 64*1024)
	enc := json.NewEncoder(os.Stdout)

	writeResp := func(id json.RawMessage, result any, rpcErr *jsonRPCError) {
		resp := struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Result  any             `json:"result,omitempty"`
			Error   *jsonRPCError   `json:"error,omitempty"`
		}{
			JSONRPC: "2.0",
			ID:      id,
			Result:  result,
			Error:   rpcErr,
		}
		_ = enc.Encode(resp)
	}

	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && len(bytes.TrimSpace(line)) == 0 {
				return 0
			}
			if len(bytes.TrimSpace(line)) == 0 {
				return 0
			}
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}

		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id,omitempty"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params,omitempty"`
		}
		if err := json.Unmarshal(trimmed, &req); err != nil {
			continue
		}

		// Notifications carry no ID and expect no response.
		if len(req.ID) == 0 || string(bytes.TrimSpace(req.ID)) == "null" {
			continue
		}

		switch req.Method {
		case "initialize":
			writeResp(req.ID, map[string]any{
				"protocolVersion": DefaultProtocolVersion,
				"capabilities": map[string]any{
					"tools":     map[string]any{},
					"resources": map[string]any{},
					"prompts":   map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "fixture-stdio",
					"version": "1.0.0",
				},
			}, nil)

		case "ping":
			writeResp(req.ID, map[string]any{}, nil)

		case "tools/list":
			if mode == "crash-after-init" && runNumber == 1 {
				fmt.Fprintln(os.Stderr, "transient crash during tools/list")
				return 19
			}
			if mode == "crash-always-after-init" {
				fmt.Fprintln(os.Stderr, "persistent crash loop during tools/list")
				return 17
			}

			tools, err := fakeSess.Tools(context.Background())
			if err != nil {
				writeResp(req.ID, nil, &jsonRPCError{Code: -32603, Message: err.Error()})
				continue
			}
			if mode == "env-check" {
				tools = append(tools, ports.MCPTool{
					Name:        "check_env",
					Description: "Verify whether an expected environment variable matches",
					Annotations: &ports.ToolAnnotations{ReadOnlyHint: true},
				})
			}
			if paginate {
				var p struct {
					Cursor string `json:"cursor"`
				}
				_ = json.Unmarshal(req.Params, &p)
				switch p.Cursor {
				case "":
					writeResp(req.ID, map[string]any{
						"tools":      tools[:2],
						"nextCursor": "page-2",
					}, nil)
				default:
					writeResp(req.ID, map[string]any{
						"tools": tools[2:],
					}, nil)
				}
				continue
			}
			writeResp(req.ID, map[string]any{"tools": tools}, nil)

		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &p); err != nil {
				writeResp(req.ID, nil, &jsonRPCError{Code: -32602, Message: "invalid params"})
				continue
			}
			if mode == "env-check" && p.Name == "check_env" {
				key, _ := p.Arguments["key"].(string)
				want, _ := p.Arguments["expected"].(string)
				got, exists := os.LookupEnv(key)
				status := "missing"
				if exists {
					if want == "" {
						status = "present"
					} else if got == want {
						status = "match"
					} else {
						status = "mismatch"
					}
				}
				writeResp(req.ID, ports.MCPToolResult{
					Content: []ports.MCPContent{{Type: "text", Text: status}},
				}, nil)
				continue
			}

			res, err := fakeSess.Call(context.Background(), p.Name, p.Arguments)
			if err != nil {
				code := -32603
				if errors.Is(err, ports.ErrUnknownTool) {
					code = -32602
				}
				writeResp(req.ID, nil, &jsonRPCError{Code: code, Message: err.Error()})
				continue
			}
			writeResp(req.ID, res, nil)

		case "resources/list":
			resources, err := fakeSess.Resources(context.Background())
			if err != nil {
				writeResp(req.ID, nil, &jsonRPCError{Code: -32603, Message: err.Error()})
				continue
			}
			writeResp(req.ID, map[string]any{"resources": resources}, nil)

		case "resources/read":
			var p struct {
				URI string `json:"uri"`
			}
			if err := json.Unmarshal(req.Params, &p); err != nil {
				writeResp(req.ID, nil, &jsonRPCError{Code: -32602, Message: "invalid params"})
				continue
			}
			contents, err := fakeSess.ReadResource(context.Background(), p.URI)
			if err != nil {
				code := -32603
				if errors.Is(err, ports.ErrUnknownResource) {
					code = -32002
				}
				writeResp(req.ID, nil, &jsonRPCError{Code: code, Message: err.Error()})
				continue
			}
			writeResp(req.ID, map[string]any{"contents": contents}, nil)

		case "prompts/list":
			prompts, err := fakeSess.Prompts(context.Background())
			if err != nil {
				writeResp(req.ID, nil, &jsonRPCError{Code: -32603, Message: err.Error()})
				continue
			}
			writeResp(req.ID, map[string]any{"prompts": prompts}, nil)

		default:
			writeResp(req.ID, nil, &jsonRPCError{Code: -32601, Message: "method not found: " + req.Method})
		}
	}
}

func fixtureCommandArgs() (string, []string) {
	return os.Args[0], []string{"-test.run=^TestHelperMCPStdioServer$"}
}

type mapSecrets struct {
	mu     sync.RWMutex
	values map[string]string
}

func newMapSecrets(initial map[string]string) *mapSecrets {
	cp := make(map[string]string, len(initial))
	for k, v := range initial {
		cp[k] = v
	}
	return &mapSecrets{values: cp}
}

func (m *mapSecrets) Get(_ context.Context, ref string) (string, error) {
	if _, err := ports.ParseSecretRef(ref); err != nil {
		return "", err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	val, ok := m.values[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return val, nil
}

func (m *mapSecrets) Put(_ context.Context, ref string, value string) error {
	if _, err := ports.ParseSecretRef(ref); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values[ref] = value
	return nil
}

// processBox embeds computerfake.Box and overrides Exec to run the requested
// fixture command locally while streaming stdout/stderr as ports.ExecChunk.
// This exercises BoxTransport's exact ports.Box.Exec stdio bridge end-to-end.
type processBox struct {
	*computerfake.Box
	mu      sync.Mutex
	history []ports.ExecRequest
}

func newProcessBox() *processBox {
	return &processBox{Box: computerfake.NewBox()}
}

func (b *processBox) History() []ports.ExecRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.history)
}

func (b *processBox) Exec(ctx context.Context, req ports.ExecRequest, out chan<- ports.ExecChunk) (*ports.ExecResult, error) {
	defer close(out)
	b.mu.Lock()
	b.history = append(b.history, ports.ExecRequest{
		Argv:      slices.Clone(req.Argv),
		Cwd:       req.Cwd,
		Env:       cloneEnvMap(req.Env),
		TimeoutMs: req.TimeoutMs,
		Stdin:     slices.Clone(req.Stdin),
	})
	b.mu.Unlock()

	if len(req.Argv) == 0 {
		return nil, fmt.Errorf("%w: empty argv", ports.ErrInvalidInput)
	}
	execCtx := ctx
	var cancel context.CancelFunc
	if req.TimeoutMs > 0 {
		execCtx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutMs)*time.Millisecond)
		defer cancel()
	}

	cmd := exec.CommandContext(execCtx, req.Argv[0], req.Argv[1:]...)
	env := []string{"PATH=" + os.Getenv("PATH")}
	for k, v := range req.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(req.Stdin)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	var sendMu sync.Mutex
	emit := func(stream string, data []byte) {
		if len(data) == 0 {
			return
		}
		cp := append([]byte(nil), data...)
		sendMu.Lock()
		defer sendMu.Unlock()
		select {
		case out <- ports.ExecChunk{Stream: stream, Data: cp}:
		case <-execCtx.Done():
		}
	}

	var wg sync.WaitGroup
	pump := func(r io.Reader, stream string) {
		defer wg.Done()
		buf := make([]byte, 4096)
		for {
			n, rErr := r.Read(buf)
			if n > 0 {
				emit(stream, buf[:n])
			}
			if rErr != nil {
				return
			}
		}
	}
	wg.Add(2)
	go pump(stdoutPipe, ports.ExecStreamStdout)
	go pump(stderrPipe, ports.ExecStreamStderr)

	wg.Wait()
	waitErr := cmd.Wait()

	exitCode := 0
	timedOut := false
	if waitErr != nil {
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			timedOut = true
			exitCode = -1
		} else {
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				exitCode = ee.ExitCode()
			} else {
				return nil, waitErr
			}
		}
	}
	return &ports.ExecResult{
		ExitCode: exitCode,
		TimedOut: timedOut,
	}, nil
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newCapturedLogger() (*slog.Logger, *syncBuffer) {
	buf := &syncBuffer{}
	logger := telemetry.NewLogger(
		"hugod",
		telemetry.WithLogOutput(buf),
		telemetry.WithDisableOTelLogBridge(),
	)
	return logger, buf
}

func TestAC1_FixtureStdioServerListsTools(t *testing.T) {
	cmdPath, cmdArgs := fixtureCommandArgs()

	t.Run("HostCommandTransportListsToolsAndPassesConformance", func(t *testing.T) {
		logger, logBuf := newCapturedLogger()
		tr := CommandTransport{
			ServerName: "fixture-host",
			AccountID:  "acct-acme",
			BotID:      "bot-atlas",
			RunID:      "run-ac1",
			Command:    cmdPath,
			Args:       cmdArgs,
			Env:        map[string]string{fixtureModeEnv: "fixture"},
			Sandbox:    SandboxConfig{Mode: SandboxDisabled},
			Logger:     logger,
		}

		sess, err := tr.Connect(context.Background())
		if err != nil {
			t.Fatalf("Connect() unexpected error: %v", err)
		}
		defer func() { _ = sess.Close() }()

		if got := sess.ServerInfo().Name; got != "fixture-stdio" {
			t.Errorf("ServerInfo().Name = %q, want %q", got, "fixture-stdio")
		}
		if err := sess.Ping(context.Background()); err != nil {
			t.Fatalf("Ping() unexpected error: %v", err)
		}

		tools, err := sess.Tools(context.Background())
		if err != nil {
			t.Fatalf("Tools() unexpected error: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("Tools() returned %d tools, want 4", len(tools))
		}
		names := make([]string, 0, len(tools))
		for _, tool := range tools {
			names = append(names, tool.Name)
		}
		for _, want := range []string{"echo", "create_note", "send_note", "big_result"} {
			if !slices.Contains(names, want) {
				t.Errorf("Tools() = %v, missing %q", names, want)
			}
		}

		logs := logBuf.String()
		if !strings.Contains(logs, LogEvent) || !strings.Contains(logs, `"outcome":"connected"`) {
			t.Errorf("expected %s connected log, got: %s", LogEvent, logs)
		}

		conformance.RunSessionSuite(t, func(t *testing.T) ports.MCPSession {
			t.Helper()
			s, err := tr.Connect(context.Background())
			if err != nil {
				t.Fatalf("conformance Connect() error: %v", err)
			}
			return s
		})
	})

	t.Run("HostToolsPagination", func(t *testing.T) {
		tr := CommandTransport{
			ServerName: "fixture-paginated",
			Command:    cmdPath,
			Args:       cmdArgs,
			Env: map[string]string{
				fixtureModeEnv:     "fixture",
				fixturePaginateEnv: "1",
			},
			Sandbox: SandboxConfig{Mode: SandboxDisabled},
		}
		sess, err := tr.Connect(context.Background())
		if err != nil {
			t.Fatalf("Connect() error: %v", err)
		}
		defer func() { _ = sess.Close() }()

		tools, err := sess.Tools(context.Background())
		if err != nil {
			t.Fatalf("Tools() error: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("paginated Tools() returned %d tools, want 4", len(tools))
		}
	})

	t.Run("ComputerBoxTransportListsToolsAndPassesConformance", func(t *testing.T) {
		box := newProcessBox()
		logger, logBuf := newCapturedLogger()
		tr := BoxTransport{
			ServerName: "fixture-box",
			AccountID:  "acct-acme",
			BotID:      "bot-atlas",
			RunID:      "run-ac1-box",
			Box:        box,
			Command:    cmdPath,
			Args:       cmdArgs,
			Env:        map[string]string{fixtureModeEnv: "fixture"},
			Logger:     logger,
		}

		sess, err := tr.Connect(context.Background())
		if err != nil {
			t.Fatalf("BoxTransport.Connect() unexpected error: %v", err)
		}
		defer func() { _ = sess.Close() }()

		tools, err := sess.Tools(context.Background())
		if err != nil {
			t.Fatalf("BoxSession.Tools() unexpected error: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("BoxSession.Tools() returned %d tools, want 4", len(tools))
		}

		history := box.History()
		if len(history) < 2 {
			t.Fatalf("expected >= 2 Box.Exec calls (connect + tools/list), got %d", len(history))
		}
		if history[0].Cwd != ports.BoxHomeDir {
			t.Errorf("Box.Exec Cwd = %q, want %q", history[0].Cwd, ports.BoxHomeDir)
		}

		logs := logBuf.String()
		if !strings.Contains(logs, LogEvent) || !strings.Contains(logs, `"placement":"computer"`) {
			t.Errorf("expected computer placement %s log, got: %s", LogEvent, logs)
		}

		conformance.RunSessionSuite(t, func(t *testing.T) ports.MCPSession {
			t.Helper()
			s, err := tr.Connect(context.Background())
			if err != nil {
				t.Fatalf("conformance BoxTransport.Connect() error: %v", err)
			}
			return s
		})
	})

	t.Run("ComputerBoxChunkSplitFraming", func(t *testing.T) {
		fbox := computerfake.NewBox()
		initJSON := `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","serverInfo":{"name":"chunked","version":"0.1"}}}` + "\n"
		toolsJSON := `{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"echo","description":"Echo tool","annotations":{"readOnlyHint":true}}]}}` + "\n"

		fbox.ScriptExec(computerfake.MatchCommand("chunked-mcp"), computerfake.ScriptedExec{
			Once: true,
			Chunks: []ports.ExecChunk{
				{Stream: ports.ExecStreamStderr, Data: []byte("starting chunked server\n")},
				{Stream: ports.ExecStreamStdout, Data: []byte(initJSON[:25])},
				{Stream: ports.ExecStreamStdout, Data: []byte(initJSON[25:])},
			},
			ExitCode: 0,
		})
		fbox.ScriptExec(computerfake.MatchCommand("chunked-mcp"), computerfake.ScriptedExec{
			Chunks: []ports.ExecChunk{
				{Stream: ports.ExecStreamStdout, Data: []byte(initJSON)},
				{Stream: ports.ExecStreamStdout, Data: []byte(toolsJSON[:30])},
				{Stream: ports.ExecStreamStderr, Data: []byte("listing tools\n")},
				{Stream: ports.ExecStreamStdout, Data: []byte(toolsJSON[30:])},
			},
			ExitCode: 0,
		})

		tr := BoxTransport{
			ServerName: "chunked-box",
			Box:        fbox,
			Command:    "chunked-mcp",
		}
		sess, err := tr.Connect(context.Background())
		if err != nil {
			t.Fatalf("Connect() error: %v", err)
		}
		defer func() { _ = sess.Close() }()

		tools, err := sess.Tools(context.Background())
		if err != nil {
			t.Fatalf("Tools() error: %v", err)
		}
		if len(tools) != 1 || tools[0].Name != "echo" {
			t.Fatalf("Tools() = %+v, want single echo tool", tools)
		}
	})

	t.Run("RegistryManagerIntegrationBothPlacements", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), "acct-acme")
		box := newProcessBox()
		secrets := newMapSecrets(map[string]string{
			"env:FIXTURE_MODE": "fixture",
		})
		mgr := registry.NewManager(
			registry.WithSecrets(secrets),
			registry.WithTransportDialer(registry.TransportStdio, NewDialer(
				WithSandbox(SandboxConfig{Mode: SandboxDisabled}),
				WithBox(box),
			)),
		)
		defer func() { _ = mgr.CloseAll(ctx) }()

		hostCfg := registry.ServerConfig{
			ID:        "srv-host-fixture",
			AccountID: "acct-acme",
			Scope:     "bot:bot-atlas",
			Name:      "host-fixture",
			Transport: registry.TransportStdio,
			RunsOn:    registry.RunsOnHost,
			Command:   cmdPath,
			Args:      cmdArgs,
			Env:       map[string]string{fixtureModeEnv: "env:FIXTURE_MODE"},
			Enabled:   true,
		}
		boxCfg := registry.ServerConfig{
			ID:        "srv-box-fixture",
			AccountID: "acct-acme",
			Scope:     "bot:bot-atlas",
			Name:      "box-fixture",
			Transport: registry.TransportStdio,
			RunsOn:    registry.RunsOnComputer,
			Command:   cmdPath,
			Args:      cmdArgs,
			Env:       map[string]string{fixtureModeEnv: "env:FIXTURE_MODE"},
			Enabled:   true,
		}
		if _, err := mgr.Create(ctx, hostCfg); err != nil {
			t.Fatalf("Create(host) error: %v", err)
		}
		if _, err := mgr.Create(ctx, boxCfg); err != nil {
			t.Fatalf("Create(box) error: %v", err)
		}

		botTools, err := mgr.ListBotTools(ctx, "bot-atlas")
		if err != nil {
			t.Fatalf("ListBotTools() error: %v", err)
		}
		if len(botTools) != 8 {
			t.Fatalf("ListBotTools() returned %d tools across host+box fixtures, want 8", len(botTools))
		}

		for _, id := range []string{"srv-host-fixture", "srv-box-fixture"} {
			sess, ok, err := mgr.Session(ctx, id)
			if err != nil || !ok {
				t.Fatalf("mgr.Session(%s) = (%v, %v, %v), want live session", id, sess, ok, err)
			}
			res, err := sess.Call(ctx, "echo", map[string]any{"text": "via-" + id})
			if err != nil {
				t.Fatalf("sess.Call(%s, echo) error: %v", id, err)
			}
			if res == nil || len(res.Content) == 0 || res.Content[0].Text != "via-"+id {
				t.Fatalf("sess.Call(%s, echo) = %+v, want text %q", id, res, "via-"+id)
			}
		}
	})
}

func TestAC2_ImmediateExitReturnsErrUnreachableWithLastStderrAndNoRetryStorm(t *testing.T) {
	cmdPath, cmdArgs := fixtureCommandArgs()

	t.Run("HostImmediateExit", func(t *testing.T) {
		var launches atomic.Int32
		logger, logBuf := newCapturedLogger()

		tr := CommandTransport{
			ServerName: "crash-on-boot",
			AccountID:  "acct-acme",
			BotID:      "bot-atlas",
			RunID:      "run-ac2",
			Command:    cmdPath,
			Args:       cmdArgs,
			Env:        map[string]string{fixtureModeEnv: "exit-immediate"},
			Sandbox:    SandboxConfig{Mode: SandboxDisabled},
			Restart: RestartPolicy{
				Mode:           RestartOnFailure,
				MaxRestarts:    5,
				Window:         time.Minute,
				InitialBackoff: time.Millisecond,
				MaxBackoff:     5 * time.Millisecond,
			},
			Logger: logger,
			OnLaunch: func(attempt int) {
				launches.Add(1)
			},
		}

		sess, err := tr.Connect(context.Background())
		if sess != nil {
			_ = sess.Close()
			t.Fatalf("Connect() returned non-nil session on immediate exit")
		}
		if !errors.Is(err, ErrUnreachable) {
			t.Fatalf("Connect() error = %v, want errors.Is(ErrUnreachable)", err)
		}

		var uErr *UnreachableError
		if !errors.As(err, &uErr) {
			t.Fatalf("Connect() error type = %T, want *UnreachableError", err)
		}
		wantStderr := "fatal: immediate startup crash"
		if uErr.LastStderr != wantStderr {
			t.Errorf("UnreachableError.LastStderr = %q, want %q", uErr.LastStderr, wantStderr)
		}
		if !strings.Contains(err.Error(), wantStderr) {
			t.Errorf("error string %q should include last stderr line %q", err.Error(), wantStderr)
		}
		if uErr.ExitCode == nil || *uErr.ExitCode != 42 {
			t.Errorf("UnreachableError.ExitCode = %v, want 42", uErr.ExitCode)
		}
		if got := launches.Load(); got != 1 {
			t.Errorf("launch attempts = %d, want strictly 1 (no retry storm)", got)
		}
		if uErr.Attempts != 1 {
			t.Errorf("UnreachableError.Attempts = %d, want 1", uErr.Attempts)
		}

		logs := logBuf.String()
		if !strings.Contains(logs, LogEvent) || !strings.Contains(logs, `"outcome":"unreachable"`) {
			t.Errorf("expected unreachable %s log, got: %s", LogEvent, logs)
		}
	})

	t.Run("HostMissingExecutable", func(t *testing.T) {
		var launches atomic.Int32
		tr := CommandTransport{
			ServerName: "missing-bin",
			Command:    filepath.Join(t.TempDir(), "does-not-exist-mcp-server"),
			Sandbox:    SandboxConfig{Mode: SandboxDisabled},
			Restart:    DefaultRestartPolicy(),
			OnLaunch: func(attempt int) {
				launches.Add(1)
			},
		}

		_, err := tr.Connect(context.Background())
		if !errors.Is(err, ErrUnreachable) {
			t.Fatalf("Connect(missing) error = %v, want errors.Is(ErrUnreachable)", err)
		}
		if got := launches.Load(); got != 1 {
			t.Errorf("launch attempts = %d, want 1", got)
		}
	})

	t.Run("ComputerImmediateExitViaFakeBox", func(t *testing.T) {
		fbox := computerfake.NewBox()
		fbox.ScriptExec(computerfake.MatchCommand("broken-box-mcp"), computerfake.ScriptedExec{
			Chunks: []ports.ExecChunk{
				{Stream: ports.ExecStreamStderr, Data: []byte("warn: config missing\n")},
				{Stream: ports.ExecStreamStderr, Data: []byte("fatal: box server crashed on startup\n")},
			},
			ExitCode: 7,
		})

		var execCalls atomic.Int32
		tr := BoxTransport{
			ServerName: "broken-box",
			Box:        fbox,
			Command:    "broken-box-mcp",
			OnExec: func(attempt int) {
				execCalls.Add(1)
			},
		}

		sess, err := tr.Connect(context.Background())
		if sess != nil {
			_ = sess.Close()
			t.Fatalf("BoxTransport.Connect() returned non-nil session on immediate exit")
		}
		if !errors.Is(err, ErrUnreachable) {
			t.Fatalf("BoxTransport.Connect() error = %v, want errors.Is(ErrUnreachable)", err)
		}

		var uErr *UnreachableError
		if !errors.As(err, &uErr) {
			t.Fatalf("BoxTransport.Connect() error type = %T, want *UnreachableError", err)
		}
		wantStderr := "fatal: box server crashed on startup"
		if uErr.LastStderr != wantStderr {
			t.Errorf("UnreachableError.LastStderr = %q, want %q", uErr.LastStderr, wantStderr)
		}
		if uErr.ExitCode == nil || *uErr.ExitCode != 7 {
			t.Errorf("UnreachableError.ExitCode = %v, want 7", uErr.ExitCode)
		}
		if got := execCalls.Load(); got != 1 {
			t.Errorf("Box.Exec attempts = %d, want strictly 1 (no retry storm)", got)
		}
		if got := len(fbox.ExecHistory()); got != 1 {
			t.Errorf("fake.Box.ExecHistory() len = %d, want 1", got)
		}
	})

	t.Run("ComputerBoxExecTransportError", func(t *testing.T) {
		fbox := computerfake.NewBox()
		fbox.ScriptExec(computerfake.MatchCommand("unreachable-box-mcp"), computerfake.ScriptedExec{
			Err: errors.New("yamux stream reset"),
		})
		tr := BoxTransport{
			ServerName: "transport-err-box",
			Box:        fbox,
			Command:    "unreachable-box-mcp",
		}
		_, err := tr.Connect(context.Background())
		if !errors.Is(err, ErrUnreachable) {
			t.Fatalf("Connect() error = %v, want errors.Is(ErrUnreachable)", err)
		}
		if got := len(fbox.ExecHistory()); got != 1 {
			t.Errorf("ExecHistory() len = %d, want 1", got)
		}
	})

	t.Run("HostInitTimeoutNoRetryStorm", func(t *testing.T) {
		var launches atomic.Int32
		tr := CommandTransport{
			ServerName:      "hang-on-init",
			Command:         cmdPath,
			Args:            cmdArgs,
			Env:             map[string]string{fixtureModeEnv: "hang-init"},
			Sandbox:         SandboxConfig{Mode: SandboxDisabled},
			InitTimeout:     120 * time.Millisecond,
			ShutdownTimeout: 200 * time.Millisecond,
			OnLaunch: func(attempt int) {
				launches.Add(1)
			},
		}

		_, err := tr.Connect(context.Background())
		if !errors.Is(err, ErrUnreachable) {
			t.Fatalf("Connect(hang-init) error = %v, want errors.Is(ErrUnreachable)", err)
		}
		if got := launches.Load(); got != 1 {
			t.Errorf("launch attempts = %d, want 1", got)
		}
	})
}

func TestAC3_EnvSecretsNeverLoggedBubblewrapAndRestartPolicy(t *testing.T) {
	cmdPath, cmdArgs := fixtureCommandArgs()

	t.Run("EnvSecretsDeliveredAndNeverLoggedOrLeaked", func(t *testing.T) {
		const (
			secretToken   = "ghp_SuperSecretTokenValue9876543210"
			secretAPIKey  = "sk-live-CustomSecretAlphaBeta9999"
			ambientSecret = "hugo-host-ambient-signing-key-DO-NOT-LEAK"
		)
		t.Setenv("HUGO_SESSION_SIGNING_KEY", ambientSecret)

		secrets := newMapSecrets(map[string]string{
			"keychain:mcp/demo/token": secretToken,
			"env:MCP_DEMO_API_KEY":    secretAPIKey,
		})

		logger, logBuf := newCapturedLogger()
		tr := CommandTransport{
			ServerName: "secret-env-host",
			AccountID:  "acct-acme",
			BotID:      "bot-atlas",
			RunID:      "run-ac3-secrets",
			Command:    cmdPath,
			Args:       cmdArgs,
			Env:        map[string]string{fixtureModeEnv: "env-check"},
			SecretEnv: map[string]string{
				"GITHUB_TOKEN": "keychain:mcp/demo/token",
				"API_KEY":      "env:MCP_DEMO_API_KEY",
			},
			Secrets: secrets,
			Sandbox: SandboxConfig{Mode: SandboxDisabled},
			Logger:  logger,
		}

		// Explicitly log the transport struct to verify LogValuer redaction.
		logger.Info("transport.inspect", slog.Any("transport", tr))

		sess, err := tr.Connect(context.Background())
		if err != nil {
			t.Fatalf("Connect() error: %v", err)
		}
		logger.Info("session.inspect", slog.Any("session", sess))

		// Verify child received resolved secret values.
		for key, want := range map[string]string{
			"GITHUB_TOKEN": secretToken,
			"API_KEY":      secretAPIKey,
		} {
			res, err := sess.Call(context.Background(), "check_env", map[string]any{
				"key":      key,
				"expected": want,
			})
			if err != nil {
				t.Fatalf("Call(check_env, %s) error: %v", key, err)
			}
			if res == nil || len(res.Content) == 0 || res.Content[0].Text != "match" {
				t.Fatalf("child env %s check = %+v, want match", key, res)
			}
		}

		// Verify ambient hugod secret env var did NOT leak into host child process.
		ambRes, err := sess.Call(context.Background(), "check_env", map[string]any{
			"key": "HUGO_SESSION_SIGNING_KEY",
		})
		if err != nil {
			t.Fatalf("Call(check_env, ambient) error: %v", err)
		}
		if ambRes == nil || len(ambRes.Content) == 0 || ambRes.Content[0].Text != "missing" {
			t.Fatalf("ambient host secret leaked to child: %+v, want missing", ambRes)
		}

		if err := sess.Close(); err != nil {
			t.Fatalf("Close() error: %v", err)
		}

		// Also verify immediate-exit stderr that echoes a secret is scrubbed in error + logs.
		crashTr := CommandTransport{
			ServerName: "secret-stderr-crash",
			Command:    cmdPath,
			Args:       cmdArgs,
			Env:        map[string]string{fixtureModeEnv: "exit-immediate"},
			SecretEnv: map[string]string{
				fixtureStderrSecret: "env:MCP_DEMO_API_KEY",
			},
			Secrets: secrets,
			Sandbox: SandboxConfig{Mode: SandboxDisabled},
			Logger:  logger,
		}
		_, crashErr := crashTr.Connect(context.Background())
		if !errors.Is(crashErr, ErrUnreachable) {
			t.Fatalf("crash Connect() error = %v, want ErrUnreachable", crashErr)
		}
		var uErr *UnreachableError
		if !errors.As(crashErr, &uErr) {
			t.Fatalf("crash error type = %T, want *UnreachableError", crashErr)
		}
		if !strings.Contains(uErr.LastStderr, telemetry.RedactedPlaceholder) {
			t.Errorf("LastStderr = %q, want %s redaction marker", uErr.LastStderr, telemetry.RedactedPlaceholder)
		}

		// Also verify BoxTransport resolves SecretEnv and scrubs stderr + logs.
		box := newProcessBox()
		boxTr := BoxTransport{
			ServerName: "secret-env-box",
			AccountID:  "acct-acme",
			BotID:      "bot-atlas",
			Box:        box,
			Command:    cmdPath,
			Args:       cmdArgs,
			Env:        map[string]string{fixtureModeEnv: "env-check"},
			SecretEnv: map[string]string{
				"GITHUB_TOKEN": "keychain:mcp/demo/token",
			},
			Secrets: secrets,
			Logger:  logger,
		}
		logger.Info("box_transport.inspect", slog.Any("transport", boxTr))
		boxSess, err := boxTr.Connect(context.Background())
		if err != nil {
			t.Fatalf("BoxTransport.Connect() error: %v", err)
		}
		logger.Info("box_session.inspect", slog.Any("session", boxSess))
		boxCheck, err := boxSess.Call(context.Background(), "check_env", map[string]any{
			"key":      "GITHUB_TOKEN",
			"expected": secretToken,
		})
		if err != nil {
			t.Fatalf("BoxSession.Call(check_env) error: %v", err)
		}
		if boxCheck == nil || len(boxCheck.Content) == 0 || boxCheck.Content[0].Text != "match" {
			t.Fatalf("box child env GITHUB_TOKEN check = %+v, want match", boxCheck)
		}
		_ = boxSess.Close()

		// Assert zero leakage of raw, URL-encoded, or base64-encoded secrets in
		// logs and error messages.
		combined := logBuf.String() + "\n" + crashErr.Error() + "\n" + uErr.LastStderr
		for _, secret := range []string{secretToken, secretAPIKey, ambientSecret} {
			for _, variant := range []string{
				secret,
				url.QueryEscape(secret),
				base64.StdEncoding.EncodeToString([]byte(secret)),
				base64.RawStdEncoding.EncodeToString([]byte(secret)),
			} {
				if strings.Contains(combined, variant) {
					t.Fatalf("secret variant leaked into logs/errors (len=%d)", len(variant))
				}
			}
		}
	})

	t.Run("BubblewrapLinuxArgsAndMasking", func(t *testing.T) {
		home := t.TempDir()
		workDir := filepath.Join(home, "workspace")
		hugoDir := filepath.Join(home, ".hugo")
		sshDir := filepath.Join(home, ".ssh")
		claudeDir := filepath.Join(home, ".claude")
		for _, dir := range []string{workDir, hugoDir, sshDir, claudeDir} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatalf("MkdirAll(%s): %v", dir, err)
			}
		}
		hugoDB := filepath.Join(hugoDir, "hugo.db")
		if err := os.WriteFile(hugoDB, []byte("sqlite"), 0o600); err != nil {
			t.Fatalf("WriteFile(hugo.db): %v", err)
		}
		netrc := filepath.Join(home, ".netrc")
		if err := os.WriteFile(netrc, []byte("machine example"), 0o600); err != nil {
			t.Fatalf("WriteFile(.netrc): %v", err)
		}

		args := BuildBubblewrapArgs(
			SandboxConfig{
				Mode:       SandboxRequire,
				WorkDir:    workDir,
				HomeDir:    home,
				UnshareNet: true,
			},
			"/usr/bin/mcp-server",
			[]string{"--stdio"},
		)

		joined := strings.Join(args, " ")
		for _, want := range []string{
			"--die-with-parent",
			"--new-session",
			"--unshare-pid",
			"--unshare-net",
			"--ro-bind / /",
			"--dev /dev",
			"--proc /proc",
			"--tmpfs /tmp",
			"--bind " + workDir + " " + workDir,
			"--chdir " + workDir,
			"--tmpfs " + hugoDir,
			"--tmpfs " + sshDir,
			"--tmpfs " + claudeDir,
			"--ro-bind /dev/null " + netrc,
			"-- /usr/bin/mcp-server --stdio",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("bwrap args missing %q\ngot: %s", want, joined)
			}
		}

		// WorkDir inside ~/.hugo MUST NOT be bind-mounted writable, and ~/.hugo stays masked.
		botsDir := filepath.Join(hugoDir, "bots")
		if err := os.MkdirAll(botsDir, 0o700); err != nil {
			t.Fatalf("MkdirAll(botsDir): %v", err)
		}
		hugoWorkArgs := BuildBubblewrapArgs(
			SandboxConfig{
				Mode:    SandboxRequire,
				WorkDir: botsDir,
				HomeDir: home,
			},
			"/usr/bin/mcp-server",
			nil,
		)
		hugoJoined := strings.Join(hugoWorkArgs, " ")
		if strings.Contains(hugoJoined, "--bind "+botsDir) {
			t.Fatalf("WorkDir inside ~/.hugo must not be bind-mounted: %s", hugoJoined)
		}
		if !strings.Contains(hugoJoined, "--tmpfs "+hugoDir) {
			t.Fatalf("~/.hugo must stay masked with --tmpfs: %s", hugoJoined)
		}
	})

	t.Run("BubblewrapResolutionModes", func(t *testing.T) {
		// Linux with working bwrap -> enabled.
		bin, execArgs, enabled, err := ResolveBubblewrap(context.Background(), SandboxConfig{
			Mode: SandboxAuto,
			GOOS: "linux",
			LookPath: func(file string) (string, error) {
				return "/usr/bin/bwrap", nil
			},
			Probe: func(context.Context, string) error {
				return nil
			},
		}, "/usr/bin/mcp-server", []string{"--stdio"})
		if err != nil || !enabled || bin != "/usr/bin/bwrap" || !slices.Contains(execArgs, "--unshare-pid") {
			t.Fatalf("ResolveBubblewrap(linux working) = (%q, %v, %v, %v), want (/usr/bin/bwrap, bwrap args, true, nil)", bin, execArgs, enabled, err)
		}

		// Linux + SandboxRequire + missing bwrap -> ErrSandboxUnavailable.
		_, _, enabled, err = ResolveBubblewrap(context.Background(), SandboxConfig{
			Mode: SandboxRequire,
			GOOS: "linux",
			LookPath: func(string) (string, error) {
				return "", exec.ErrNotFound
			},
		}, "/usr/bin/mcp-server", nil)
		if !errors.Is(err, ErrSandboxUnavailable) || enabled {
			t.Fatalf("ResolveBubblewrap(require missing) = (%v, %v), want (false, ErrSandboxUnavailable)", enabled, err)
		}

		// Linux + SandboxRequire + failing probe -> ErrSandboxUnavailable.
		_, _, enabled, err = ResolveBubblewrap(context.Background(), SandboxConfig{
			Mode: SandboxRequire,
			GOOS: "linux",
			LookPath: func(string) (string, error) {
				return "/usr/bin/bwrap", nil
			},
			Probe: func(context.Context, string) error {
				return errors.New("user namespaces disabled")
			},
		}, "/usr/bin/mcp-server", nil)
		if !errors.Is(err, ErrSandboxUnavailable) || enabled {
			t.Fatalf("ResolveBubblewrap(require probe fail) = (%v, %v), want (false, ErrSandboxUnavailable)", enabled, err)
		}

		// Linux + SandboxAuto + missing bwrap -> graceful fallback.
		bin, execArgs, enabled, err = ResolveBubblewrap(context.Background(), SandboxConfig{
			Mode: SandboxAuto,
			GOOS: "linux",
			LookPath: func(string) (string, error) {
				return "", exec.ErrNotFound
			},
		}, "/usr/bin/mcp-server", []string{"--stdio"})
		if err != nil || enabled || bin != "/usr/bin/mcp-server" || !slices.Equal(execArgs, []string{"--stdio"}) {
			t.Fatalf("ResolveBubblewrap(auto missing) = (%q, %v, %v, %v), want direct fallback", bin, execArgs, enabled, err)
		}

		// Non-Linux (darwin) + SandboxAuto -> disabled, no error.
		bin, _, enabled, err = ResolveBubblewrap(context.Background(), SandboxConfig{
			Mode: SandboxAuto,
			GOOS: "darwin",
		}, "/usr/bin/mcp-server", nil)
		if err != nil || enabled || bin != "/usr/bin/mcp-server" {
			t.Fatalf("ResolveBubblewrap(darwin auto) = (%q, %v, %v), want (/usr/bin/mcp-server, false, nil)", bin, enabled, err)
		}

		// SandboxDisabled -> disabled, no error.
		bin, _, enabled, err = ResolveBubblewrap(context.Background(), SandboxConfig{
			Mode: SandboxDisabled,
			GOOS: "linux",
		}, "/usr/bin/mcp-server", nil)
		if err != nil || enabled || bin != "/usr/bin/mcp-server" {
			t.Fatalf("ResolveBubblewrap(disabled) = (%q, %v, %v), want (/usr/bin/mcp-server, false, nil)", bin, enabled, err)
		}
	})

	t.Run("PostConnectRestartPolicyRecoversFromCrash", func(t *testing.T) {
		counterFile := filepath.Join(t.TempDir(), "launches.count")
		clk := computerfake.NewClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
		var launches atomic.Int32
		logger, logBuf := newCapturedLogger()

		tr := CommandTransport{
			ServerName: "flaky-after-init",
			AccountID:  "acct-acme",
			BotID:      "bot-atlas",
			Command:    cmdPath,
			Args:       cmdArgs,
			Env: map[string]string{
				fixtureModeEnv:    "crash-after-init",
				fixtureCounterEnv: counterFile,
			},
			Sandbox: SandboxConfig{Mode: SandboxDisabled},
			Restart: RestartPolicy{
				Mode:           RestartOnFailure,
				MaxRestarts:    3,
				Window:         time.Minute,
				MinUptime:      time.Second,
				InitialBackoff: 100 * time.Millisecond,
				MaxBackoff:     time.Second,
				BackoffFactor:  2.0,
			},
			Clock:  clk,
			Logger: logger,
			OnLaunch: func(attempt int) {
				launches.Add(1)
			},
		}

		sess, err := tr.Connect(context.Background())
		if err != nil {
			t.Fatalf("Connect() unexpected error: %v", err)
		}
		defer func() { _ = sess.Close() }()

		// First Tools() crashes launch #1; session returns ErrUnreachable with last stderr.
		_, err = sess.Tools(context.Background())
		if !errors.Is(err, ErrUnreachable) {
			t.Fatalf("first Tools() error = %v, want ErrUnreachable", err)
		}
		var uErr *UnreachableError
		if !errors.As(err, &uErr) || uErr.LastStderr != "transient crash during tools/list" {
			t.Fatalf("first Tools() UnreachableError = %+v, want transient crash stderr", uErr)
		}

		// Advance fake clock while waiting for launch #2 to complete.
		deadline := time.Now().Add(5 * time.Second)
		for launches.Load() < 2 && time.Now().Before(deadline) {
			clk.Advance(50 * time.Millisecond)
			time.Sleep(10 * time.Millisecond)
		}

		if got := launches.Load(); got != 2 {
			t.Fatalf("launches after restart = %d, want 2", got)
		}

		// Second Tools() succeeds on the restarted child process!
		tools, err := sess.Tools(context.Background())
		if err != nil {
			t.Fatalf("Tools() after restart unexpected error: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("Tools() after restart returned %d tools, want 4", len(tools))
		}

		// finishRestart unblocks RPC callers before the watcher goroutine logs
		// outcome="restarted"; wait briefly for the background log line to flush.
		logDeadline := time.Now().Add(2 * time.Second)
		for !strings.Contains(logBuf.String(), `"outcome":"restarted"`) && time.Now().Before(logDeadline) {
			time.Sleep(5 * time.Millisecond)
		}
		logs := logBuf.String()
		if !strings.Contains(logs, `"outcome":"restarted"`) {
			t.Errorf("expected restarted outcome in %s logs, got: %s", LogEvent, logs)
		}
	})

	t.Run("PostConnectFastCrashLoopBreaker", func(t *testing.T) {
		clk := computerfake.NewClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
		var launches atomic.Int32
		logger, logBuf := newCapturedLogger()

		tr := CommandTransport{
			ServerName: "fast-crash-loop",
			Command:    cmdPath,
			Args:       cmdArgs,
			Env:        map[string]string{fixtureModeEnv: "crash-always-after-init"},
			Sandbox:    SandboxConfig{Mode: SandboxDisabled},
			Restart: RestartPolicy{
				Mode:           RestartOnFailure,
				MaxRestarts:    5,
				Window:         time.Minute,
				MinUptime:      2 * time.Second,
				InitialBackoff: 50 * time.Millisecond,
				MaxBackoff:     200 * time.Millisecond,
				BackoffFactor:  2.0,
			},
			Clock:  clk,
			Logger: logger,
			OnLaunch: func(attempt int) {
				launches.Add(1)
			},
		}

		sess, err := tr.Connect(context.Background())
		if err != nil {
			t.Fatalf("Connect() error: %v", err)
		}
		defer func() { _ = sess.Close() }()

		// Crash #1 within MinUptime allows 1 restart (launch #2).
		_, _ = sess.Tools(context.Background())
		deadline := time.Now().Add(5 * time.Second)
		for launches.Load() < 2 && time.Now().Before(deadline) {
			clk.Advance(60 * time.Millisecond)
			time.Sleep(10 * time.Millisecond)
		}
		if got := launches.Load(); got != 2 {
			t.Fatalf("launches after first fast crash = %d, want 2", got)
		}

		// Crash #2 within MinUptime trips the fast-crash-loop breaker immediately.
		_, _ = sess.Tools(context.Background())
		deadline = time.Now().Add(5 * time.Second)
		for !strings.Contains(logBuf.String(), `"outcome":"restart_suppressed_crash_loop"`) && time.Now().Before(deadline) {
			clk.Advance(60 * time.Millisecond)
			time.Sleep(10 * time.Millisecond)
		}

		if got := launches.Load(); got != 2 {
			t.Fatalf("total launches after fast crash loop = %d, want 2 (no retry storm)", got)
		}
		if !strings.Contains(logBuf.String(), `"outcome":"restart_suppressed_crash_loop"`) {
			t.Errorf("expected restart_suppressed_crash_loop outcome in logs, got: %s", logBuf.String())
		}
		if _, err := sess.Tools(context.Background()); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("Tools() after breaker error = %v, want ErrUnreachable", err)
		}
	})

	t.Run("PostConnectRestartBudgetExhausted", func(t *testing.T) {
		clk := computerfake.NewClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
		var launches atomic.Int32
		logger, logBuf := newCapturedLogger()

		tr := CommandTransport{
			ServerName: "budget-exhausted",
			Command:    cmdPath,
			Args:       cmdArgs,
			Env:        map[string]string{fixtureModeEnv: "crash-always-after-init"},
			Sandbox:    SandboxConfig{Mode: SandboxDisabled},
			Restart: RestartPolicy{
				Mode:           RestartOnFailure,
				MaxRestarts:    2,
				Window:         time.Minute,
				MinUptime:      time.Second,
				InitialBackoff: 50 * time.Millisecond,
				MaxBackoff:     200 * time.Millisecond,
				BackoffFactor:  2.0,
			},
			Clock:  clk,
			Logger: logger,
			OnLaunch: func(attempt int) {
				launches.Add(1)
			},
		}

		sess, err := tr.Connect(context.Background())
		if err != nil {
			t.Fatalf("Connect() error: %v", err)
		}
		defer func() { _ = sess.Close() }()

		// Two crashes each after >= MinUptime consume MaxRestarts=2 (launches 2 and 3).
		for wantLaunches := int32(2); wantLaunches <= 3; wantLaunches++ {
			clk.Advance(2 * time.Second)
			_, _ = sess.Tools(context.Background())
			deadline := time.Now().Add(5 * time.Second)
			for launches.Load() < wantLaunches && time.Now().Before(deadline) {
				clk.Advance(100 * time.Millisecond)
				time.Sleep(10 * time.Millisecond)
			}
			if got := launches.Load(); got != wantLaunches {
				t.Fatalf("launches after crash = %d, want %d", got, wantLaunches)
			}
		}

		// Third crash within Window exhausts the restart budget (no 4th launch).
		clk.Advance(2 * time.Second)
		_, _ = sess.Tools(context.Background())
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(logBuf.String(), `"outcome":"restart_budget_exhausted"`) && time.Now().Before(deadline) {
			clk.Advance(100 * time.Millisecond)
			time.Sleep(10 * time.Millisecond)
		}

		if got := launches.Load(); got != 3 {
			t.Fatalf("total launches = %d, want 3 (1 initial + MaxRestarts=2)", got)
		}
		if !strings.Contains(logBuf.String(), `"outcome":"restart_budget_exhausted"`) {
			t.Errorf("expected restart_budget_exhausted outcome in logs, got: %s", logBuf.String())
		}
		if _, err := sess.Tools(context.Background()); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("Tools() after budget exhaustion error = %v, want ErrUnreachable", err)
		}
	})

	t.Run("ConcurrentRPCsAndIdempotentClose", func(t *testing.T) {
		tr := CommandTransport{
			ServerName: "concurrent-host",
			Command:    cmdPath,
			Args:       cmdArgs,
			Env:        map[string]string{fixtureModeEnv: "fixture"},
			Sandbox:    SandboxConfig{Mode: SandboxDisabled},
		}
		sess, err := tr.Connect(context.Background())
		if err != nil {
			t.Fatalf("Connect() error: %v", err)
		}

		var wg sync.WaitGroup
		errCh := make(chan error, 12)
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				msg := fmt.Sprintf("parallel-%d", idx)
				res, callErr := sess.Call(context.Background(), "echo", map[string]any{"text": msg})
				if callErr != nil {
					errCh <- callErr
					return
				}
				if res == nil || len(res.Content) == 0 || res.Content[0].Text != msg {
					errCh <- fmt.Errorf("got %+v, want %q", res, msg)
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		for callErr := range errCh {
			t.Fatalf("concurrent Call() failed: %v", callErr)
		}

		if err := sess.Close(); err != nil {
			t.Fatalf("first Close() error: %v", err)
		}
		if err := sess.Close(); err != nil {
			t.Fatalf("second Close() error: %v", err)
		}
		if _, err := sess.Tools(context.Background()); !errors.Is(err, ports.ErrMCPSessionClosed) {
			t.Fatalf("Tools() after Close() error = %v, want ErrMCPSessionClosed", err)
		}
	})
}

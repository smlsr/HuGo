package computerctl

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/coder/websocket"
	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TerminalWSMessage is the server-to-client WebSocket JSON envelope on
// GET /api/v1/computers/{computerId}/terminal.
type TerminalWSMessage struct {
	Type       string `json:"type"` // "started" | "output" | "resized" | "exit" | "pong" | "error"
	SessionID  string `json:"session_id,omitempty"`
	ComputerID string `json:"computer_id,omitempty"`
	Actor      string `json:"actor,omitempty"`
	Cols       uint16 `json:"cols,omitempty"`
	Rows       uint16 `json:"rows,omitempty"`
	Data       string `json:"data,omitempty"`
	Encoding   string `json:"encoding,omitempty"` // "utf8" | "base64"
	ExitCode   *int   `json:"exit_code,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
}

// terminalClientMessage is the client-to-server WebSocket JSON envelope on
// GET /api/v1/computers/{computerId}/terminal.
type terminalClientMessage struct {
	Type     string `json:"type"` // "input" | "resize" | "close" | "ping"
	Data     string `json:"data,omitempty"`
	Encoding string `json:"encoding,omitempty"` // "utf8" | "base64"
	Cols     uint16 `json:"cols,omitempty"`
	Rows     uint16 `json:"rows,omitempty"`
}

// OpenComputerTerminal handles GET /api/v1/computers/{computerId}/terminal.
//
// It authorizes Casbin (computer, control), verifies tenant isolation (404 on
// cross-tenant probes), resolves the companion computer over its own tunnel
// (independent of whether the local host is online), records a fail-closed
// hash-chained pty.session.start audit row attributed strictly to the
// authenticated principal, bridges bidirectional PTY input/output/resize frames
// over WebSocket without ever logging terminal I/O, and always records a
// hash-chained pty.session.end audit row on exit or disconnect.
func (h *Handler) OpenComputerTerminal(w http.ResponseWriter, r *http.Request, computerId string, params gen.OpenComputerTerminalParams) {
	ctx, span := h.startSpan(r.Context(), "computerctl.open_terminal", attribute.String("op", "openComputerTerminal"))
	defer span.End()
	r = r.WithContext(ctx)

	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}

	if !h.requireControlOrWrite403(w, r, principal, "openComputerTerminal") {
		return
	}

	comp, ok := h.lookupComputer(w, r, principal, computerId, "control")
	if !ok {
		return
	}

	if !isComputerControllableState(comp.State) {
		h.logOutcome(ctx, principal.AccountID, "", "", "computer_not_running")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, codeComputerNotRunning, ports.ErrComputerNotRunning)
		return
	}
	if h.terminals == nil {
		h.logOutcome(ctx, principal.AccountID, "", "", "terminal_provider_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, codeComputerNotRunning, ErrCompanionOffline)
		return
	}

	cols := uint16(defaultTerminalCols)
	if params.Cols != nil {
		if *params.Cols < 1 || *params.Cols > maxTerminalDim {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, fmt.Errorf("cols must be between 1 and %d", maxTerminalDim))
			return
		}
		cols = uint16(*params.Cols)
	}
	rows := uint16(defaultTerminalRows)
	if params.Rows != nil {
		if *params.Rows < 1 || *params.Rows > maxTerminalDim {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, fmt.Errorf("rows must be between 1 and %d", maxTerminalDim))
			return
		}
		rows = uint16(*params.Rows)
	}

	cwd := ports.BoxHomeDir
	if params.Cwd != nil && strings.TrimSpace(*params.Cwd) != "" {
		rel, err := cleanRelativeHomePath(*params.Cwd, true)
		if err != nil {
			h.writeBoxError(w, r, err)
			return
		}
		if rel == "." {
			cwd = ports.BoxHomeDir
		} else {
			cwd = path.Join(ports.BoxHomeDir, rel)
		}
	}

	botID := ""
	if params.BotId != nil {
		botID = strings.TrimSpace(*params.BotId)
	}

	actor := sanitizeActor(principal.Subject)
	tenantCtx := ports.WithAccount(ctx, principal.AccountID)

	// Open the companion PTY session over the companion's own tunnel before
	// upgrading to WebSocket so offline companions return clean 503 problem+json.
	sess, err := h.terminals.OpenTerminal(tenantCtx, TerminalOpenRequest{
		Computer: comp,
		BotID:    botID,
		Actor:    actor,
		Cwd:      cwd,
		Cols:     cols,
		Rows:     rows,
	})
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, botID, "", "terminal_open_failed")
		h.writeBoxError(w, r, err)
		return
	}

	sessionID := strings.TrimSpace(sess.ID())
	if sessionID == "" {
		sessionID = computers.NewULID()
	}

	// Fail-closed: persist hash-chained pty.session.start audit row BEFORE
	// accepting the WebSocket or transferring any terminal I/O.
	if _, auditErr := h.recordAudit(tenantCtx, AuditEvent{
		AccountID: principal.AccountID,
		Actor:     actor,
		BotID:     botID,
		Action:    "pty.session.start",
		Kind:      "exec",
		Target:    fmt.Sprintf("computer:%s/terminal:%s", comp.ID, sessionID),
		Outcome:   "allow",
	}); auditErr != nil {
		_ = sess.Close(context.WithoutCancel(tenantCtx))
		h.logOutcome(ctx, principal.AccountID, botID, "", "audit_failed")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("audit log unavailable"))
		return
	}

	wsConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		_ = sess.Close(context.WithoutCancel(tenantCtx))
		_, _ = h.recordAudit(tenantCtx, AuditEvent{
			AccountID: principal.AccountID,
			Actor:     actor,
			BotID:     botID,
			Action:    "pty.session.end",
			Kind:      "exec",
			Target:    fmt.Sprintf("computer:%s/terminal:%s", comp.ID, sessionID),
			Outcome:   "upgrade_failed",
		})
		return
	}
	wsConn.SetReadLimit(maxWSMessageBytes)

	sessCtx, cancelSess := context.WithCancel(tenantCtx)
	defer cancelSess()

	var (
		writeMu     sync.Mutex
		closeReason = "client_close"
		reasonMu    sync.Mutex
	)

	setReason := func(reason string) {
		reasonMu.Lock()
		if closeReason == "client_close" && reason != "" {
			closeReason = reason
		}
		reasonMu.Unlock()
	}
	getReason := func() string {
		reasonMu.Lock()
		defer reasonMu.Unlock()
		return closeReason
	}

	writeJSON := func(msg TerminalWSMessage) error {
		payload, mErr := json.Marshal(msg)
		if mErr != nil {
			return mErr
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		return wsConn.Write(sessCtx, websocket.MessageText, payload)
	}

	defer func() {
		cancelSess()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(tenantCtx), auditWriteTimeout)
		defer cleanupCancel()
		_ = sess.Close(cleanupCtx)
		outcome := getReason()
		_, _ = h.recordAudit(cleanupCtx, AuditEvent{
			AccountID: principal.AccountID,
			Actor:     actor,
			BotID:     botID,
			Action:    "pty.session.end",
			Kind:      "exec",
			Target:    fmt.Sprintf("computer:%s/terminal:%s", comp.ID, sessionID),
			Outcome:   outcome,
		})
		_ = wsConn.Close(websocket.StatusNormalClosure, "terminal session closed")
		h.logOutcome(ctx, principal.AccountID, botID, "", "terminal_closed")
	}()

	if err := writeJSON(TerminalWSMessage{
		Type:       "started",
		SessionID:  sessionID,
		ComputerID: comp.ID,
		Actor:      actor,
		Cols:       cols,
		Rows:       rows,
	}); err != nil {
		return
	}
	h.logOutcome(ctx, principal.AccountID, botID, "", "terminal_opened")

	// Stream PTY output -> WebSocket.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			chunk, rErr := sess.Read(sessCtx)
			if len(chunk) > 0 {
				var outMsg TerminalWSMessage
				outMsg.Type = "output"
				if utf8.Valid(chunk) {
					outMsg.Encoding = "utf8"
					outMsg.Data = string(chunk)
				} else {
					outMsg.Encoding = "base64"
					outMsg.Data = base64.StdEncoding.EncodeToString(chunk)
				}
				if wErr := writeJSON(outMsg); wErr != nil {
					cancelSess()
					return
				}
			}
			if rErr != nil {
				if errors.Is(rErr, io.EOF) {
					setReason("exited")
					var codePtr *int
					if code, ok := sess.ExitCode(); ok {
						c := code
						codePtr = &c
					}
					_ = writeJSON(TerminalWSMessage{
						Type:     "exit",
						ExitCode: codePtr,
						Reason:   "exited",
					})
				} else if sessCtx.Err() == nil {
					setReason("stream_error")
					_ = writeJSON(TerminalWSMessage{
						Type:    "error",
						Code:    httpx.CodeUnavailable,
						Message: "terminal stream interrupted",
					})
				}
				cancelSess()
				return
			}
		}
	}()

	// Read client frames -> PTY stdin / resize / close.
	for {
		msgType, data, err := wsConn.Read(sessCtx)
		if err != nil {
			break
		}
		if msgType == websocket.MessageBinary {
			if wErr := sess.Write(sessCtx, data); wErr != nil {
				_ = writeJSON(TerminalWSMessage{
					Type:    "error",
					Code:    httpx.CodeUnavailable,
					Message: "terminal write failed",
				})
				break
			}
			continue
		}
		if msgType != websocket.MessageText {
			continue
		}

		var env terminalClientMessage
		if err := json.Unmarshal(data, &env); err != nil {
			_ = writeJSON(TerminalWSMessage{
				Type:    "error",
				Code:    httpx.CodeInvalidRequest,
				Message: "malformed terminal message",
			})
			continue
		}

		switch strings.ToLower(strings.TrimSpace(env.Type)) {
		case "ping":
			_ = writeJSON(TerminalWSMessage{Type: "pong"})

		case "input":
			rawBytes, decErr := decodeTerminalInput(env.Data, env.Encoding)
			if decErr != nil {
				_ = writeJSON(TerminalWSMessage{
					Type:    "error",
					Code:    httpx.CodeInvalidRequest,
					Message: "invalid base64 terminal input",
				})
				continue
			}
			if len(rawBytes) == 0 {
				continue
			}
			if wErr := sess.Write(sessCtx, rawBytes); wErr != nil {
				_ = writeJSON(TerminalWSMessage{
					Type:    "error",
					Code:    httpx.CodeUnavailable,
					Message: "terminal write failed",
				})
				cancelSess()
			}

		case "resize":
			if env.Cols < 1 || env.Cols > maxTerminalDim || env.Rows < 1 || env.Rows > maxTerminalDim {
				_ = writeJSON(TerminalWSMessage{
					Type:    "error",
					Code:    httpx.CodeInvalidRequest,
					Message: "resize dimensions out of bounds",
				})
				continue
			}
			if rErr := sess.Resize(sessCtx, env.Cols, env.Rows); rErr != nil {
				_ = writeJSON(TerminalWSMessage{
					Type:    "error",
					Code:    httpx.CodeInvalidRequest,
					Message: "terminal resize failed",
				})
				continue
			}
			_ = writeJSON(TerminalWSMessage{
				Type: "resized",
				Cols: env.Cols,
				Rows: env.Rows,
			})

		case "close":
			setReason("client_close")
			cancelSess()

		default:
			_ = writeJSON(TerminalWSMessage{
				Type:    "error",
				Code:    httpx.CodeInvalidRequest,
				Message: "unsupported terminal message type",
			})
		}
	}

	cancelSess()
	wg.Wait()
}

func decodeTerminalInput(data, encoding string) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "utf8", "utf-8":
		return []byte(data), nil
	case "base64":
		return base64.StdEncoding.DecodeString(data)
	default:
		return nil, fmt.Errorf("%w: unsupported encoding %q", ports.ErrInvalidInput, encoding)
	}
}

// boxExecTerminalProvider bridges any ports.Box (via BoxResolver) into an
// interactive line-oriented TerminalSession when a dedicated PTY RPC provider
// is not explicitly configured. Commands written to stdin execute inside the
// companion box via ports.Box.Exec, returning stdout/stderr verbatim.
type boxExecTerminalProvider struct {
	boxes BoxResolver
	clock ports.Clock
}

func newBoxExecTerminalProvider(boxes BoxResolver, clock ports.Clock) *boxExecTerminalProvider {
	return &boxExecTerminalProvider{boxes: boxes, clock: clock}
}

func (p *boxExecTerminalProvider) OpenTerminal(ctx context.Context, req TerminalOpenRequest) (TerminalSession, error) {
	box, err := p.boxes.ResolveBox(ctx, req.Computer)
	if err != nil {
		return nil, err
	}
	return &boxExecTerminalSession{
		id:      computers.NewULID(),
		box:     box,
		cwd:     req.Cwd,
		cols:    req.Cols,
		rows:    req.Rows,
		outCh:   make(chan []byte, 32),
		doneCh:  make(chan struct{}),
		lastRet: 0,
	}, nil
}

type boxExecTerminalSession struct {
	id     string
	box    ports.Box
	cwd    string
	outCh  chan []byte
	doneCh chan struct{}

	mu      sync.Mutex
	cols    uint16
	rows    uint16
	buf     bytes.Buffer
	closed  bool
	hasExit bool
	lastRet int
}

func (s *boxExecTerminalSession) ID() string { return s.id }

func (s *boxExecTerminalSession) Read(ctx context.Context) ([]byte, error) {
	select {
	case chunk := <-s.outCh:
		return chunk, nil
	case <-s.doneCh:
		select {
		case chunk := <-s.outCh:
			return chunk, nil
		default:
		}
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *boxExecTerminalSession) Write(ctx context.Context, data []byte) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return io.ErrClosedPipe
	}
	s.buf.Write(data)
	var lines []string
	for {
		raw := s.buf.Bytes()
		idx := bytes.IndexAny(raw, "\r\n")
		if idx < 0 {
			break
		}
		line := strings.TrimSpace(string(raw[:idx]))
		advance := idx + 1
		if raw[idx] == '\r' && advance < len(raw) && raw[advance] == '\n' {
			advance++
		}
		s.buf.Next(advance)
		if line != "" {
			lines = append(lines, line)
		}
	}
	cwd := s.cwd
	s.mu.Unlock()

	for _, line := range lines {
		if line == "exit" || strings.HasPrefix(line, "exit ") {
			s.finish(0)
			return nil
		}
		argv := strings.Fields(line)
		stdout, stderr, res, err := execBuffered(ctx, s.box, ports.ExecRequest{
			Argv: argv,
			Cwd:  cwd,
		})
		if err != nil {
			s.emit([]byte(fmt.Sprintf("error: %s\n", err.Error())))
			continue
		}
		if len(stdout) > 0 {
			s.emit(stdout)
		}
		if len(stderr) > 0 {
			s.emit(stderr)
		}
		if res != nil {
			s.mu.Lock()
			s.lastRet = res.ExitCode
			s.mu.Unlock()
		}
	}
	return nil
}

func (s *boxExecTerminalSession) emit(chunk []byte) {
	cp := append([]byte(nil), chunk...)
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}
	select {
	case s.outCh <- cp:
	case <-s.doneCh:
	}
}

func (s *boxExecTerminalSession) Resize(_ context.Context, cols, rows uint16) error {
	s.mu.Lock()
	s.cols = cols
	s.rows = rows
	s.mu.Unlock()
	return nil
}

func (s *boxExecTerminalSession) finish(code int) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.hasExit = true
	s.lastRet = code
	close(s.doneCh)
	s.mu.Unlock()
}

func (s *boxExecTerminalSession) Close(_ context.Context) error {
	s.finish(0)
	return nil
}

func (s *boxExecTerminalSession) ExitCode() (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastRet, s.hasExit
}

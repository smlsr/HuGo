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
// It authorizes Casbin (computer, control), requires an authenticated
// interactive human principal, enforces strict WebSocket Origin validation,
// validates optional bot_id format and tenant ownership, enforces F2
// Policy.Decide, resolves the companion computer over its own tunnel
// (independent of whether the local host is online), persists a fail-closed
// hash-chained pty.session.start audit row correlated by the exact sessionID
// BEFORE accepting WebSocket traffic, bridges bidirectional PTY I/O with live
// Casbin re-checks and secret scrubbing on output, never logs terminal I/O, and
// always records a matching pty.session.end audit row on exit or disconnect.
func (h *Handler) OpenComputerTerminal(w http.ResponseWriter, r *http.Request, computerId string, params gen.OpenComputerTerminalParams) {
	ctx, span := h.startSpan(r.Context(), "computerctl.open_terminal", attribute.String("op", "openComputerTerminal"))
	defer span.End()
	r = r.WithContext(ctx)

	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}

	if !h.validateWSOrigin(w, r) {
		return
	}

	if !h.requireControlOrWrite403(w, r, principal, "openComputerTerminal") {
		return
	}

	// Enforce interactive human-only principal policy for terminal PTY access.
	humanActor, humanErr := validateHumanTakeoverPrincipal(principal)
	if humanErr != nil {
		h.recordAuthzRefusal(ctx, principal, "control", "openComputerTerminal", http.StatusForbidden, "non_human_terminal_denied")
		h.logOutcome(ctx, principal.AccountID, "", "", "terminal_non_human_forbidden")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, ErrHumanSessionRequired)
		return
	}

	comp, ok := h.lookupComputer(w, r, principal, computerId, "control")
	if !ok {
		return
	}

	rawBotID := ""
	if params.BotId != nil {
		rawBotID = *params.BotId
	}
	botID, ok := h.validateOptionalBotID(w, r, principal, rawBotID, "control")
	if !ok {
		return
	}

	if !isComputerControllableState(comp.State) {
		h.logOutcome(ctx, principal.AccountID, botID, "", "computer_not_running")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, codeComputerNotRunning, ports.ErrComputerNotRunning)
		return
	}
	if h.terminals == nil {
		h.logOutcome(ctx, principal.AccountID, botID, "", "terminal_provider_unavailable")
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

	actor := humanActor
	tenantCtx := ports.WithAccount(ctx, principal.AccountID)

	// Enforce F2 Policy.Decide and fail-closed audit availability BEFORE opening PTY.
	if !h.requirePolicyOrWriteError(w, r, principal, botID, "computer.terminal.open", ports.ActionKindExec, fmt.Sprintf("computer:%s/terminal", comp.ID), map[string]string{
		"computer_id": comp.ID,
		"cwd":         cwd,
	}) {
		return
	}
	if h.audit == nil {
		h.logOutcome(ctx, principal.AccountID, botID, "", "audit_failed")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, ErrAuditUnavailable)
		return
	}

	// Open the companion PTY session over the companion's own tunnel before
	// auditing start and upgrading to WebSocket so offline companions return
	// clean 503 problem+json and pty.session.start / started / pty.session.end
	// all correlate on the exact same sessionID.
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
	// upgrading to WebSocket or accepting client input. Close sess if audit fails.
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
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, ErrAuditUnavailable)
		return
	}

	wsConn, err := websocket.Accept(w, r, h.wsAcceptOptions())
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
		closeOnce   sync.Once
		wg          sync.WaitGroup
	)

	closeSession := func() {
		closeOnce.Do(func() {
			closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(tenantCtx), auditWriteTimeout)
			defer cancelClose()
			_ = sess.Close(closeCtx)
		})
	}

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
		writeCtx, cancelWrite := context.WithTimeout(sessCtx, wsWriteTimeout)
		defer cancelWrite()
		return wsConn.Write(writeCtx, websocket.MessageText, payload)
	}

	handleTerminalWriteError := func(wErr error) (shouldStop bool) {
		code := httpx.CodeUnavailable
		msg := "terminal write failed"
		switch {
		case errors.Is(wErr, ports.ErrInvalidInput):
			code = httpx.CodeInvalidRequest
			msg = "terminal input buffer limit exceeded"
		case errors.Is(wErr, ErrPolicyDenied):
			code = httpx.CodeForbidden
			msg = ErrPolicyDenied.Error()
		default:
			shouldStop = true
		}
		_ = writeJSON(TerminalWSMessage{
			Type:    "error",
			Code:    code,
			Message: msg,
		})
		if shouldStop {
			cancelSess()
		}
		return shouldStop
	}

	defer func() {
		// Always cancel context and close PTY session BEFORE wg.Wait() so a
		// blocked sess.Read unblocks promptly, goroutines never leak, and
		// pty.session.end audit is guaranteed to run.
		cancelSess()
		closeSession()
		wg.Wait()

		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(tenantCtx), auditWriteTimeout)
		defer cleanupCancel()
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

	// Stream PTY output -> WebSocket with secret redaction.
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
					outMsg.Data = scrubSecretText(string(chunk))
				} else {
					outMsg.Encoding = "base64"
					outMsg.Data = base64.StdEncoding.EncodeToString([]byte(scrubSecretText(string(chunk))))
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

	enforceLiveTerminalAccess := func(op string) bool {
		allowedNow, enfErr := h.enforceControl(sessCtx, principal)
		if enfErr == nil && allowedNow {
			if _, humErr := validateHumanTakeoverPrincipal(principal); humErr == nil {
				return true
			}
		}
		reason := "policy_revoked"
		if enfErr != nil {
			reason = "authz_error"
		}
		h.recordAuthzRefusal(sessCtx, principal, "control", op, http.StatusForbidden, reason)
		h.logOutcome(sessCtx, principal.AccountID, botID, "", "terminal_policy_revoked")
		_ = writeJSON(TerminalWSMessage{
			Type:    "error",
			Code:    httpx.CodeForbidden,
			Message: "computer control permission revoked",
		})
		setReason("policy_revoked")
		cancelSess()
		return false
	}

	// Read client frames -> PTY stdin / resize / close.
readLoop:
	for {
		msgType, data, err := wsConn.Read(sessCtx)
		if err != nil {
			break readLoop
		}
		if msgType == websocket.MessageBinary {
			if !enforceLiveTerminalAccess("openComputerTerminal.input") {
				break readLoop
			}
			if len(data) == 0 {
				continue
			}
			if wErr := sess.Write(sessCtx, data); wErr != nil {
				if handleTerminalWriteError(wErr) {
					break readLoop
				}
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
			if !enforceLiveTerminalAccess("openComputerTerminal.input") {
				break readLoop
			}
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
				if handleTerminalWriteError(wErr) {
					break readLoop
				}
			}

		case "resize":
			if !enforceLiveTerminalAccess("openComputerTerminal.resize") {
				break readLoop
			}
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
			break readLoop

		default:
			_ = writeJSON(TerminalWSMessage{
				Type:    "error",
				Code:    httpx.CodeInvalidRequest,
				Message: "unsupported terminal message type",
			})
		}
	}

	cancelSess()
	closeSession()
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
// is not explicitly configured. Commands written to stdin pass F2 Policy.Decide
// (when configured), execute inside the companion box via ports.Box.Exec, and
// return secret-scrubbed stdout/stderr.
type boxExecTerminalProvider struct {
	boxes  BoxResolver
	policy ports.Policy
	clock  ports.Clock
}

func newBoxExecTerminalProvider(boxes BoxResolver, policy ports.Policy, clock ports.Clock) *boxExecTerminalProvider {
	return &boxExecTerminalProvider{boxes: boxes, policy: policy, clock: clock}
}

func (p *boxExecTerminalProvider) OpenTerminal(ctx context.Context, req TerminalOpenRequest) (TerminalSession, error) {
	box, err := p.boxes.ResolveBox(ctx, req.Computer)
	if err != nil {
		return nil, err
	}
	return &boxExecTerminalSession{
		id:         computers.NewULID(),
		box:        box,
		policy:     p.policy,
		accountID:  req.Computer.AccountID,
		computerID: req.Computer.ID,
		botID:      req.BotID,
		cwd:        req.Cwd,
		cols:       req.Cols,
		rows:       req.Rows,
		outCh:      make(chan []byte, 32),
		doneCh:     make(chan struct{}),
		lastRet:    0,
	}, nil
}

type boxExecTerminalSession struct {
	id         string
	box        ports.Box
	policy     ports.Policy
	accountID  string
	computerID string
	botID      string
	cwd        string
	outCh      chan []byte
	doneCh     chan struct{}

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
	if s.buf.Len()+len(data) > maxTerminalLineBufBytes {
		// Clear oversized partial line so subsequent valid commands are not wedged.
		s.buf.Reset()
		s.mu.Unlock()
		return fmt.Errorf("%w: terminal input buffer exceeded %d bytes", ports.ErrInvalidInput, maxTerminalLineBufBytes)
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
		if len(argv) == 0 {
			continue
		}
		if s.policy != nil {
			dec, pErr := s.policy.Decide(ports.WithAccount(ctx, s.accountID), ports.PolicyRequest{
				AccountID: s.accountID,
				BotID:     s.botID,
				Origin:    "person",
				Mode:      ports.PolicyModeFull,
				Call:      ports.ToolCall{Name: "computer.terminal.exec"},
				Kind:      ports.ActionKindExec,
				Target:    sanitizeAuditTarget(fmt.Sprintf("computer:%s/cmd:%s", s.computerID, argv[0])),
				Metadata: map[string]string{
					"computer_id": s.computerID,
					"command":     scrubSecretText(argv[0]),
				},
			})
			if pErr != nil {
				return fmt.Errorf("policy evaluation failed: %w", pErr)
			}
			if dec.Outcome != ports.PolicyOutcomeAllow {
				return ErrPolicyDenied
			}
		}

		stdout, stderr, res, err := execBuffered(ctx, s.box, ports.ExecRequest{
			Argv: argv,
			Cwd:  cwd,
		})
		if err != nil {
			s.emit(ctx, []byte(fmt.Sprintf("error: %s\n", scrubSecretText(err.Error()))))
			continue
		}
		if len(stdout) > 0 {
			s.emit(ctx, []byte(scrubSecretText(string(stdout))))
		}
		if len(stderr) > 0 {
			s.emit(ctx, []byte(scrubSecretText(string(stderr))))
		}
		if res != nil {
			s.mu.Lock()
			s.lastRet = res.ExitCode
			s.mu.Unlock()
		}
	}
	return nil
}

func (s *boxExecTerminalSession) emit(ctx context.Context, chunk []byte) {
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
	case <-ctx.Done():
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

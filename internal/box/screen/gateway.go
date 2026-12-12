package screen

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// HeaderScreenToken is an optional alternative header to Authorization: Bearer
	// for presenting a revocable screen capability token to the local gateway.
	HeaderScreenToken = "X-Hugo-Screen-Token"

	// HeaderScreenFence supplies the active fencing token when upgrading a control
	// session to the raw VNC WebSocket proxy (/screen/{session_id}/vnc).
	HeaderScreenFence = "X-Hugo-Screen-Fence"

	// WSCloseCodeForbidden signals capability refusal or revocation on the gateway.
	WSCloseCodeForbidden = websocket.StatusCode(4403)

	// WSCloseCodeLeaseLost signals that a control VNC session's lease was lost.
	WSCloseCodeLeaseLost = websocket.StatusCode(4409)

	maxGatewayInputBytes = 64 << 10
	maxRFBClientCutBytes = 64 << 10
)

// GatewayMessage is the JSON envelope streamed over GET /screen/{session_id}.
type GatewayMessage struct {
	Type     string             `json:"type"` // "frame" | "input_ack" | "error"
	Frame    *ports.ScreenFrame `json:"frame,omitempty"`
	Accepted bool               `json:"accepted,omitempty"`
	Fence    uint64             `json:"fence,omitempty"`
	Code     string             `json:"code,omitempty"`
	Message  string             `json:"message,omitempty"`
}

type gatewayClientEnvelope struct {
	Type  string              `json:"type,omitempty"`
	Input *ports.InputRequest `json:"input,omitempty"`
}

func (s *Service) ensureGatewayStarted() error {
	if s.disableGateway {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.ErrComputerNotRunning
	}
	if s.gatewayLn != nil {
		return nil
	}
	ln, err := net.Listen("tcp", s.gatewayAddrCfg)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.gatewayLn = ln
	s.gatewaySrv = srv
	s.gatewayAddr = ln.Addr().String()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		_ = srv.Serve(ln)
	}()
	return nil
}

// Handler returns the HTTP/WebSocket handler for the token-protected screen and
// loopback x11vnc gateway.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/screen/", s.routeGateway)
	return mux
}

func (s *Service) routeGateway(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/screen/")
	if rest == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, nil)
		return
	}
	parts := strings.Split(rest, "/")
	sessionID := parts[0]
	if sessionID == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, nil)
		return
	}

	switch len(parts) {
	case 1:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			httpx.ErrorContext(w, r.Context(), http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, nil)
			return
		}
		s.handleGatewayStreamWS(w, r, sessionID)
	case 2:
		switch parts[1] {
		case "input":
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", http.MethodPost)
				httpx.ErrorContext(w, r.Context(), http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, nil)
				return
			}
			s.handleGatewayInputHTTP(w, r, sessionID)
		case "vnc":
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				httpx.ErrorContext(w, r.Context(), http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, nil)
				return
			}
			s.handleGatewayVNCWS(w, r, sessionID)
		default:
			httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, nil)
		}
	default:
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, nil)
	}
}

func extractGatewayToken(r *http.Request) string {
	if tok, ok := boxproto.ExtractBearerToken(r.Header.Get("Authorization")); ok {
		return tok
	}
	return strings.TrimSpace(r.Header.Get(HeaderScreenToken))
}

func (s *Service) authenticateGateway(w http.ResponseWriter, r *http.Request, sessionID string) (*sessionRecord, bool) {
	token := extractGatewayToken(r)
	s.mu.RLock()
	rec, ok := s.sessions[sessionID]
	closed := s.closed
	s.mu.RUnlock()

	if closed || !ok || rec.isRevoked() || !rec.verifyToken(token) {
		s.logger.WarnContext(r.Context(), "box.box_screen",
			slog.String("outcome", "gateway_auth_failed"),
			slog.Int("status", http.StatusUnauthorized),
		)
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, nil)
		return nil, false
	}
	return rec, true
}

func (s *Service) handleGatewayInputHTTP(w http.ResponseWriter, r *http.Request, sessionID string) {
	rec, ok := s.authenticateGateway(w, r, sessionID)
	if !ok {
		return
	}
	if rec.session.Capability != ports.ScreenCapabilityControl {
		s.logger.WarnContext(r.Context(), "box.box_screen",
			slog.String("bot_id", rec.session.BotID),
			slog.String("outcome", "input_forbidden"),
		)
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, nil)
		return
	}

	var req ports.InputRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, maxGatewayInputBytes))
	if err := dec.Decode(&req); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, nil)
		return
	}
	if req.BotID == "" {
		req.BotID = rec.session.BotID
	} else if req.BotID != rec.session.BotID {
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, nil)
		return
	}
	req.SessionID = rec.session.SessionID

	res, err := s.Input(r.Context(), req)
	if err != nil {
		httpx.WriteProblem(w, httpx.MapError(err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Service) handleGatewayStreamWS(w http.ResponseWriter, r *http.Request, sessionID string) {
	rec, ok := s.authenticateGateway(w, r, sessionID)
	if !ok {
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(maxGatewayInputBytes)

	connCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var writeMu sync.Mutex
	writeJSON := func(msg GatewayMessage) error {
		payload, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		return ws.Write(connCtx, websocket.MessageText, payload)
	}

	// Terminate active WebSocket immediately if the session is revoked or the service closes.
	stopWatch := make(chan struct{})
	if !s.trackGoroutine() {
		_ = ws.Close(websocket.StatusGoingAway, "service shutting down")
		return
	}
	go func() {
		defer s.wg.Done()
		select {
		case <-rec.done:
			cancel()
			_ = ws.Close(WSCloseCodeForbidden, "capability revoked")
		case <-s.done:
			cancel()
			_ = ws.Close(websocket.StatusGoingAway, "service shutting down")
		case <-stopWatch:
		}
	}()
	defer close(stopWatch)

	// Pump frames asynchronously while reading client input messages concurrently.
	frameErrCh := make(chan error, 1)
	if !s.trackGoroutine() {
		_ = ws.Close(websocket.StatusGoingAway, "service shutting down")
		return
	}
	go func() {
		defer s.wg.Done()
		defer cancel()
		frameErrCh <- s.streamSessionFrames(connCtx, rec, func(frame ports.ScreenFrame) error {
			f := frame
			return writeJSON(GatewayMessage{Type: "frame", Frame: &f})
		})
	}()

	// Read loop for client-to-server input events.
	for {
		msgType, data, err := ws.Read(connCtx)
		if err != nil {
			cancel()
			break
		}
		if msgType != websocket.MessageText && msgType != websocket.MessageBinary {
			continue
		}
		inputReq, err := decodeGatewayInput(data)
		if err != nil {
			_ = writeJSON(GatewayMessage{
				Type:    "error",
				Code:    httpx.CodeValidationFailed,
				Message: "invalid input payload",
			})
			continue
		}

		if rec.session.Capability != ports.ScreenCapabilityControl {
			s.logger.WarnContext(connCtx, "box.box_screen",
				slog.String("bot_id", rec.session.BotID),
				slog.String("outcome", "input_forbidden"),
			)
			_ = writeJSON(GatewayMessage{
				Type:    "error",
				Code:    httpx.CodeForbidden,
				Message: "view capability cannot send input",
			})
			continue
		}

		if inputReq.BotID == "" {
			inputReq.BotID = rec.session.BotID
		} else if inputReq.BotID != rec.session.BotID {
			_ = writeJSON(GatewayMessage{
				Type:    "error",
				Code:    httpx.CodeForbidden,
				Message: "bot_id mismatch for session capability",
			})
			continue
		}
		inputReq.SessionID = rec.session.SessionID

		res, err := s.Input(connCtx, inputReq)
		if err != nil {
			prob := httpx.MapError(err)
			_ = writeJSON(GatewayMessage{
				Type:    "error",
				Code:    prob.Code,
				Message: prob.Detail,
			})
			continue
		}
		_ = writeJSON(GatewayMessage{
			Type:     "input_ack",
			Accepted: res.Accepted,
			Fence:    res.Fence,
		})
	}

	<-frameErrCh
	_ = ws.Close(websocket.StatusNormalClosure, "")
}

func decodeGatewayInput(data []byte) (ports.InputRequest, error) {
	var env gatewayClientEnvelope
	if err := json.Unmarshal(data, &env); err == nil && env.Input != nil {
		return *env.Input, nil
	}
	var req ports.InputRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return ports.InputRequest{}, err
	}
	if req.Kind == "" {
		return ports.InputRequest{}, errors.New("missing input kind")
	}
	return req, nil
}

// handleGatewayVNCWS proxies raw RFB (VNC) traffic to the bot's loopback x11vnc
// server behind capability token authentication. View capabilities filter and
// reject all client-to-server input messages (KeyEvent, PointerEvent, ClientCutText);
// control capabilities require and enforce a non-stale fenced control lease.
func (s *Service) handleGatewayVNCWS(w http.ResponseWriter, r *http.Request, sessionID string) {
	rec, ok := s.authenticateGateway(w, r, sessionID)
	if !ok {
		return
	}

	var controlFence uint64
	if rec.session.Capability == ports.ScreenCapabilityControl {
		fenceRaw := strings.TrimSpace(r.Header.Get(HeaderScreenFence))
		if fenceRaw != "" {
			parsed, err := strconv.ParseUint(fenceRaw, 10, 64)
			if err != nil {
				httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, nil)
				return
			}
			controlFence = parsed
		}
		if err := s.checkInputAuthorization(ports.InputRequest{
			BotID:     rec.session.BotID,
			SessionID: rec.session.SessionID,
			Fence:     controlFence,
		}); err != nil {
			httpx.WriteProblem(w, httpx.MapError(err))
			return
		}
	}

	s.mu.RLock()
	handle, hasDisp := s.displays[rec.session.BotID]
	s.mu.RUnlock()
	if !hasDisp || handle.VNCAddr == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, nil)
		return
	}

	dialer := &net.Dialer{Timeout: 3 * time.Second}
	vncConn, err := dialer.DialContext(r.Context(), "tcp", handle.VNCAddr)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, nil)
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		_ = vncConn.Close()
		return
	}

	connCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer vncConn.Close()

	stopWatch := make(chan struct{})
	if !s.trackGoroutine() {
		_ = ws.Close(websocket.StatusGoingAway, "service shutting down")
		return
	}
	go func() {
		defer s.wg.Done()
		select {
		case <-rec.done:
			cancel()
			_ = vncConn.Close()
			_ = ws.Close(WSCloseCodeForbidden, "capability revoked")
		case <-s.done:
			cancel()
			_ = vncConn.Close()
			_ = ws.Close(websocket.StatusGoingAway, "service shutting down")
		case <-stopWatch:
		}
	}()
	defer close(stopWatch)

	wsNet := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
	defer wsNet.Close()

	// Server -> Client: forward RFB framebuffer updates from loopback x11vnc.
	srvDone := make(chan struct{})
	if !s.trackGoroutine() {
		_ = ws.Close(websocket.StatusGoingAway, "service shutting down")
		return
	}
	go func() {
		defer s.wg.Done()
		defer close(srvDone)
		_, _ = io.Copy(wsNet, vncConn)
		cancel()
	}()

	// Client -> Server: enforce view-only filtering or control lease fencing on RFB messages.
	if err := s.relayRFBClientToServer(connCtx, wsNet, vncConn, rec, controlFence); err != nil {
		switch {
		case errors.Is(err, ports.ErrBoxForbidden):
			_ = ws.Close(WSCloseCodeForbidden, "view capability cannot send input")
		case errors.Is(err, ports.ErrBoxLeaseLost):
			_ = ws.Close(WSCloseCodeLeaseLost, httpx.CodeLeaseLost)
		}
	}

	cancel()
	_ = vncConn.Close()
	<-srvDone
}

// relayRFBClientToServer proxies RFC 6143 client->server traffic one handshake
// step at a time (12-byte ProtocolVersion, 1-byte SecurityType, 1-byte ClientInit)
// so turn-by-turn RFB negotiation never deadlocks, then enforces capability and
// fenced-lease checks on every input message (types 4, 5, 6).
func (s *Service) relayRFBClientToServer(ctx context.Context, client io.Reader, vnc io.Writer, rec *sessionRecord, controlFence uint64) error {
	br := bufio.NewReader(client)

	// Step 1: 12-byte ProtocolVersion ("RFB 003.008\n").
	var ver [12]byte
	if _, err := io.ReadFull(br, ver[:]); err != nil {
		return err
	}
	if _, err := vnc.Write(ver[:]); err != nil {
		return err
	}

	// Step 2: 1-byte SecurityType selection.
	secType, err := br.ReadByte()
	if err != nil {
		return err
	}
	if _, err := vnc.Write([]byte{secType}); err != nil {
		return err
	}

	// Step 3: 1-byte ClientInit (shared flag).
	clientInit, err := br.ReadByte()
	if err != nil {
		return err
	}
	if _, err := vnc.Write([]byte{clientInit}); err != nil {
		return err
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msgType, err := br.ReadByte()
		if err != nil {
			return err
		}

		switch msgType {
		case 0: // SetPixelFormat: 1 + 19 = 20 bytes
			var buf [20]byte
			buf[0] = msgType
			if _, err := io.ReadFull(br, buf[1:]); err != nil {
				return err
			}
			if _, err := vnc.Write(buf[:]); err != nil {
				return err
			}

		case 2: // SetEncodings: 1 + 1(pad) + 2(count) + 4*count
			var hdr [4]byte
			hdr[0] = msgType
			if _, err := io.ReadFull(br, hdr[1:]); err != nil {
				return err
			}
			cnt := int(binary.BigEndian.Uint16(hdr[2:4]))
			if cnt > 1024 {
				return ports.ErrInvalidInput
			}
			body := make([]byte, cnt*4)
			if _, err := io.ReadFull(br, body); err != nil {
				return err
			}
			if _, err := vnc.Write(hdr[:]); err != nil {
				return err
			}
			if len(body) > 0 {
				if _, err := vnc.Write(body); err != nil {
					return err
				}
			}

		case 3: // FramebufferUpdateRequest: 1 + 9 = 10 bytes
			var buf [10]byte
			buf[0] = msgType
			if _, err := io.ReadFull(br, buf[1:]); err != nil {
				return err
			}
			if _, err := vnc.Write(buf[:]); err != nil {
				return err
			}

		case 4: // KeyEvent: 1 + 7 = 8 bytes
			var buf [8]byte
			buf[0] = msgType
			if _, err := io.ReadFull(br, buf[1:]); err != nil {
				return err
			}
			if err := s.authorizeVNCInput(rec, controlFence); err != nil {
				return err
			}
			if _, err := vnc.Write(buf[:]); err != nil {
				return err
			}

		case 5: // PointerEvent: 1 + 5 = 6 bytes
			var buf [6]byte
			buf[0] = msgType
			if _, err := io.ReadFull(br, buf[1:]); err != nil {
				return err
			}
			if err := s.authorizeVNCInput(rec, controlFence); err != nil {
				return err
			}
			if _, err := vnc.Write(buf[:]); err != nil {
				return err
			}

		case 6: // ClientCutText: 1 + 3(pad) + 4(len) + len
			var hdr [8]byte
			hdr[0] = msgType
			if _, err := io.ReadFull(br, hdr[1:]); err != nil {
				return err
			}
			cutLen := binary.BigEndian.Uint32(hdr[4:8])
			if cutLen > maxRFBClientCutBytes {
				return ports.ErrInvalidInput
			}
			body := make([]byte, cutLen)
			if _, err := io.ReadFull(br, body); err != nil {
				return err
			}
			if err := s.authorizeVNCInput(rec, controlFence); err != nil {
				return err
			}
			if _, err := vnc.Write(hdr[:]); err != nil {
				return err
			}
			if len(body) > 0 {
				if _, err := vnc.Write(body); err != nil {
					return err
				}
			}

		default:
			// Fail closed on unknown client-to-server RFB extensions.
			return ports.ErrBoxForbidden
		}
	}
}

func (s *Service) authorizeVNCInput(rec *sessionRecord, controlFence uint64) error {
	if rec.session.Capability != ports.ScreenCapabilityControl {
		s.logger.Warn("box.box_screen",
			slog.String("bot_id", rec.session.BotID),
			slog.String("outcome", "input_forbidden"),
		)
		return ports.ErrBoxForbidden
	}
	return s.checkInputAuthorization(ports.InputRequest{
		BotID:     rec.session.BotID,
		SessionID: rec.session.SessionID,
		Fence:     controlFence,
	})
}

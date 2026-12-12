package boxproto

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const serviceNameBoxd = "hugo-boxd"

// StreamSender lets a streaming RPC handler emit JSON-RPC 2.0 notification
// frames prior to returning its terminal response payload.
type StreamSender interface {
	SendNotification(method string, params any) error
}

// UnaryHandler handles a single JSON-RPC 2.0 call and returns its result payload.
type UnaryHandler func(ctx context.Context, params json.RawMessage) (any, error)

// StreamHandler handles a streaming JSON-RPC 2.0 call that may emit zero or more
// notifications via send before returning its terminal result payload.
type StreamHandler func(ctx context.Context, params json.RawMessage, send StreamSender) (any, error)

// ChromeHealthFunc supplies optional Chromium liveness details for health.get
// (wired by BOX-CHROME via cmd/hugo-boxd/wire.go).
type ChromeHealthFunc func(ctx context.Context) (alive bool, byBot map[string]bool)

// ServerConfig configures a hugo-boxd transport Server.
type ServerConfig struct {
	// Token is the required per-computer bearer secret (HUGO_BOX_TOKEN).
	Token string

	// KeyFile is the optional path where the Ed25519 identity private key is
	// persisted in PKCS#8 PEM format (0600). When empty and PrivateKey is nil,
	// an ephemeral in-memory key is generated.
	KeyFile string

	// PrivateKey optionally supplies a pre-loaded Ed25519 private key (takes
	// precedence over KeyFile).
	PrivateKey ed25519.PrivateKey

	// HomeDir is the directory probed for disk usage in health.get (defaults to ports.BoxHomeDir).
	HomeDir string

	// HandshakeTimeout bounds the post-upgrade Ed25519 challenge-response exchange.
	HandshakeTimeout time.Duration

	// KeepAliveInterval configures yamux keepalive pings (defaults to 20s).
	KeepAliveInterval time.Duration

	// MaxConcurrentStreams caps concurrent JSON-RPC streams per session (defaults to 256).
	MaxConcurrentStreams int

	// MaxFrameBytes caps a single JSON-RPC frame size (defaults to DefaultMaxFrameBytes).
	MaxFrameBytes int

	// Clock overrides time.Now (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger overrides the structured HUGO logger.
	Logger *slog.Logger
}

// Server serves /healthz and /box (WebSocket + Ed25519 challenge-response + yamux + JSON-RPC 2.0)
// for hugo-boxd.
type Server struct {
	token            string
	pubKey           ed25519.PublicKey
	privKey          ed25519.PrivateKey
	pubKeyB64        string
	homeDir          string
	handshakeTimeout time.Duration
	keepAlive        time.Duration
	maxStreams       int
	maxFrameBytes    int
	clock            ports.Clock
	startedAt        time.Time
	logger           *slog.Logger

	mu             sync.RWMutex
	unaryHandlers  map[string]UnaryHandler
	streamHandlers map[string]StreamHandler
	chromeHealth   ChromeHealthFunc

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// LoadOrGenerateIdentity loads an Ed25519 key pair from keyPath, or generates
// and atomically persists a new key pair (0600) on first start.
func LoadOrGenerateIdentity(keyPath string) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	keyPath = strings.TrimSpace(keyPath)
	if keyPath == "" {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, nil, fmt.Errorf("boxproto: generate ed25519 key: %w", err)
		}
		return pub, priv, nil
	}

	if pub, priv, err := readIdentityFile(keyPath); err == nil {
		return pub, priv, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}

	dir := filepath.Dir(keyPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, fmt.Errorf("boxproto: create key dir: %w", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("boxproto: generate ed25519 key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, nil, fmt.Errorf("boxproto: marshal ed25519 key: %w", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: der,
	})

	tmp, err := os.CreateTemp(dir, ".box-identity-*.tmp")
	if err != nil {
		return nil, nil, fmt.Errorf("boxproto: create temp key file: %w", err)
	}
	tmpName := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return nil, nil, fmt.Errorf("boxproto: chmod temp key file: %w", err)
	}
	if _, err := tmp.Write(pemBytes); err != nil {
		_ = tmp.Close()
		return nil, nil, fmt.Errorf("boxproto: write temp key file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, nil, fmt.Errorf("boxproto: sync temp key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, nil, fmt.Errorf("boxproto: close temp key file: %w", err)
	}

	// Atomically claim keyPath without overwriting an existing identity created concurrently.
	if err := os.Link(tmpName, keyPath); err != nil {
		if errors.Is(err, os.ErrExist) {
			return readIdentityFile(keyPath)
		}
		// Filesystems without hardlink support fall back to rename if still absent.
		if _, statErr := os.Stat(keyPath); statErr == nil {
			return readIdentityFile(keyPath)
		}
		if renErr := os.Rename(tmpName, keyPath); renErr != nil {
			return nil, nil, fmt.Errorf("boxproto: persist identity key: %w", renErr)
		}
		cleanupTmp = false
	}

	return pub, priv, nil
}

func readIdentityFile(keyPath string) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, nil, fmt.Errorf("boxproto: identity key file is not valid PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("boxproto: parse identity private key: %w", err)
	}
	priv, ok := parsed.(ed25519.PrivateKey)
	if !ok || len(priv) != ed25519.PrivateKeySize {
		return nil, nil, fmt.Errorf("boxproto: identity key is not Ed25519")
	}
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return nil, nil, fmt.Errorf("boxproto: derive Ed25519 public key failed")
	}
	return pub, priv, nil
}

// NewServer constructs a hugo-boxd transport Server.
func NewServer(cfg ServerConfig) (*Server, error) {
	token := strings.TrimSpace(cfg.Token)
	if token == "" {
		return nil, fmt.Errorf("hugo-boxd: HUGO_BOX_TOKEN required")
	}

	var pub ed25519.PublicKey
	var priv ed25519.PrivateKey
	if len(cfg.PrivateKey) > 0 {
		if len(cfg.PrivateKey) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("boxproto: invalid private key size %d", len(cfg.PrivateKey))
		}
		priv = append(ed25519.PrivateKey(nil), cfg.PrivateKey...)
		pub = priv.Public().(ed25519.PublicKey)
	} else {
		var err error
		pub, priv, err = LoadOrGenerateIdentity(cfg.KeyFile)
		if err != nil {
			return nil, err
		}
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	homeDir := strings.TrimSpace(cfg.HomeDir)
	if homeDir == "" {
		homeDir = ports.BoxHomeDir
	}
	hsTimeout := cfg.HandshakeTimeout
	if hsTimeout <= 0 {
		hsTimeout = DefaultHandshakeTimeout
	}
	keepAlive := cfg.KeepAliveInterval
	if keepAlive <= 0 {
		keepAlive = DefaultKeepAliveInterval
	}
	maxStreams := cfg.MaxConcurrentStreams
	if maxStreams <= 0 {
		maxStreams = DefaultMaxConcurrentStreams
	}
	maxFrame := cfg.MaxFrameBytes
	if maxFrame <= 0 {
		maxFrame = DefaultMaxFrameBytes
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			serviceNameBoxd,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		token:            token,
		pubKey:           pub,
		privKey:          priv,
		pubKeyB64:        EncodePublicKey(pub),
		homeDir:          homeDir,
		handshakeTimeout: hsTimeout,
		keepAlive:        keepAlive,
		maxStreams:       maxStreams,
		maxFrameBytes:    maxFrame,
		clock:            clk,
		startedAt:        clk.Now().UTC(),
		logger:           logger,
		unaryHandlers:    make(map[string]UnaryHandler),
		streamHandlers:   make(map[string]StreamHandler),
		ctx:              ctx,
		cancel:           cancel,
	}

	s.RegisterUnary(ports.BoxMethodHealthGet, s.handleHealthGet)
	return s, nil
}

// PublicKey returns the server's base64-encoded Ed25519 identity public key.
func (s *Server) PublicKey() string {
	return s.pubKeyB64
}

// RegisterUnary registers a unary JSON-RPC 2.0 method handler on the server.
func (s *Server) RegisterUnary(method string, fn UnaryHandler) {
	if strings.TrimSpace(method) == "" || fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.streamHandlers, method)
	s.unaryHandlers[method] = fn
}

// RegisterStream registers a streaming JSON-RPC 2.0 method handler on the server.
func (s *Server) RegisterStream(method string, fn StreamHandler) {
	if strings.TrimSpace(method) == "" || fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.unaryHandlers, method)
	s.streamHandlers[method] = fn
}

// SetChromeHealthProvider sets the Chromium liveness hook reported by health.get.
func (s *Server) SetChromeHealthProvider(fn ChromeHealthFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chromeHealth = fn
}

// Close terminates all active /box yamux sessions and waits for handlers to exit.
func (s *Server) Close() error {
	s.cancel()
	s.wg.Wait()
	return nil
}

// Handler returns an http.Handler serving /healthz and /box.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/healthz", buildinfo.Handler(serviceNameBoxd))
	mux.HandleFunc("/box", s.ServeBoxWS)
	return mux
}

// ServeBoxWS authenticates the bearer HUGO_BOX_TOKEN, upgrades /box to WebSocket,
// runs the Ed25519 challenge-response handshake, and serves JSON-RPC 2.0 streams
// over yamux until the session ends.
func (s *Server) ServeBoxWS(w http.ResponseWriter, r *http.Request) {
	reqCtx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))

	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		httpx.ErrorContext(w, reqCtx, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, nil)
		return
	}

	if !VerifyBearerToken(r.Header.Get("Authorization"), s.token) {
		s.logger.WarnContext(reqCtx, "box.box_transport",
			slog.String("outcome", "auth_failed"),
			slog.Int("status", http.StatusUnauthorized),
		)
		httpx.ErrorContext(w, reqCtx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, nil)
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{Subprotocol},
		InsecureSkipVerify: true,
	})
	if err != nil {
		s.logger.WarnContext(reqCtx, "box.box_transport",
			slog.String("outcome", "upgrade_failed"),
			slog.String("error", err.Error()),
		)
		return
	}
	if ws.Subprotocol() != Subprotocol {
		_ = ws.Close(websocket.StatusPolicyViolation, "missing hugo.box.v1 subprotocol")
		return
	}

	sessionCtx, sessionCancel := context.WithCancel(s.ctx)
	s.wg.Add(1)
	defer func() {
		sessionCancel()
		s.wg.Done()
	}()

	if err := s.serverHandshake(sessionCtx, ws); err != nil {
		s.logger.WarnContext(reqCtx, "box.box_transport",
			slog.String("outcome", "handshake_failed"),
			slog.String("error", err.Error()),
		)
		_ = ws.Close(websocket.StatusPolicyViolation, "handshake failed")
		return
	}

	s.logger.InfoContext(reqCtx, "box.box_transport",
		slog.String("outcome", "session_established"),
		slog.String("key_fp", KeyFingerprint(s.pubKeyB64)),
	)

	conn := websocket.NetConn(sessionCtx, ws, websocket.MessageBinary)
	defer conn.Close()

	sess, err := yamux.Server(conn, YamuxConfig(s.keepAlive))
	if err != nil {
		s.logger.WarnContext(reqCtx, "box.box_transport",
			slog.String("outcome", "yamux_failed"),
			slog.String("error", err.Error()),
		)
		return
	}
	defer sess.Close()

	sem := make(chan struct{}, s.maxStreams)
	var streamWG sync.WaitGroup

	for {
		stream, err := sess.AcceptStream()
		if err != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-sessionCtx.Done():
			_ = stream.Close()
			goto done
		}
		streamWG.Add(1)
		go func(st *yamux.Stream) {
			defer func() {
				<-sem
				streamWG.Done()
			}()
			s.serveStream(sessionCtx, st)
		}(stream)
	}

done:
	_ = sess.Close()
	streamWG.Wait()
}

func (s *Server) serverHandshake(ctx context.Context, ws *websocket.Conn) error {
	hsCtx, cancel := context.WithTimeout(ctx, s.handshakeTimeout)
	defer cancel()

	ws.SetReadLimit(maxHandshakeBytes)
	msgType, data, err := ws.Read(hsCtx)
	if err != nil {
		return fmt.Errorf("read hello: %w", err)
	}
	if msgType != websocket.MessageBinary {
		return fmt.Errorf("unexpected handshake message type %v", msgType)
	}

	var hello HandshakeHello
	if err := json.Unmarshal(data, &hello); err != nil {
		return fmt.Errorf("decode hello: %w", err)
	}
	if hello.Protocol != ProtocolVersion {
		return fmt.Errorf("unsupported protocol %q", hello.Protocol)
	}
	nonce, err := base64.StdEncoding.DecodeString(strings.TrimSpace(hello.Nonce))
	if err != nil || len(nonce) != HandshakeNonceBytes {
		return fmt.Errorf("invalid handshake nonce")
	}

	version := buildinfo.FullVersion()
	sig, err := SignHandshake(s.privKey, nonce, version)
	if err != nil {
		return err
	}

	auth := HandshakeAuth{
		Protocol:  ProtocolVersion,
		PublicKey: s.pubKeyB64,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   version,
		Commit:    buildinfo.ShortHash(),
	}
	payload, err := json.Marshal(auth)
	if err != nil {
		return fmt.Errorf("encode auth: %w", err)
	}
	if err := ws.Write(hsCtx, websocket.MessageBinary, payload); err != nil {
		return fmt.Errorf("write auth: %w", err)
	}
	return nil
}

func (s *Server) serveStream(sessionCtx context.Context, st *yamux.Stream) {
	defer func() {
		_ = st.Close()
	}()

	raw, err := readFrame(st, s.maxFrameBytes)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			_ = writeFrame(st, ports.BoxRPCResponse{
				JSONRPC: ports.BoxRPCVersion,
				ID:      ports.NullBoxRPCID(),
				Error:   &ports.BoxRPCError{Code: RPCErrorParse, Message: "parse error"},
			}, s.maxFrameBytes)
		}
		return
	}

	var req ports.BoxRPCRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		_ = writeFrame(st, ports.BoxRPCResponse{
			JSONRPC: ports.BoxRPCVersion,
			ID:      ports.NullBoxRPCID(),
			Error:   &ports.BoxRPCError{Code: RPCErrorParse, Message: "invalid json-rpc request"},
		}, s.maxFrameBytes)
		return
	}

	if req.JSONRPC != ports.BoxRPCVersion || strings.TrimSpace(req.Method) == "" {
		if !req.IsNotification() {
			_ = writeFrame(st, ports.BoxRPCResponse{
				JSONRPC: ports.BoxRPCVersion,
				ID:      req.ID,
				Error:   &ports.BoxRPCError{Code: RPCErrorInvalidRequest, Message: "invalid json-rpc 2.0 request"},
			}, s.maxFrameBytes)
		}
		return
	}

	// Cancel handler context if the peer closes/cancels the yamux stream, and wait
	// for the watcher goroutine to exit after closing the stream on return.
	callCtx, cancelCall := context.WithCancel(sessionCtx)
	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		var probe [1]byte
		_, _ = st.Read(probe[:])
		cancelCall()
	}()
	defer func() {
		cancelCall()
		_ = st.Close()
		<-probeDone
	}()

	s.mu.RLock()
	unaryFn := s.unaryHandlers[req.Method]
	streamFn := s.streamHandlers[req.Method]
	s.mu.RUnlock()

	var (
		res    any
		rpcErr *ports.BoxRPCError
	)

	switch {
	case unaryFn != nil:
		var callErr error
		res, callErr = unaryFn(callCtx, req.Params)
		if callErr != nil {
			rpcErr = ErrorToRPC(callErr)
		}
	case streamFn != nil:
		sender := &yamuxStreamSender{
			w:        st,
			maxBytes: s.maxFrameBytes,
		}
		var callErr error
		res, callErr = streamFn(callCtx, req.Params, sender)
		if callErr != nil {
			rpcErr = ErrorToRPC(callErr)
		}
	default:
		rpcErr = &ports.BoxRPCError{
			Code:    RPCErrorMethodNotFound,
			Message: fmt.Sprintf("method not found: %s", req.Method),
		}
	}

	if req.IsNotification() {
		return
	}

	resp := ports.BoxRPCResponse{
		JSONRPC: ports.BoxRPCVersion,
		ID:      req.ID,
		Error:   rpcErr,
	}
	if rpcErr == nil {
		if res == nil {
			resp.Result = json.RawMessage("null")
		} else {
			encoded, mErr := json.Marshal(res)
			if mErr != nil {
				resp.Error = &ports.BoxRPCError{Code: RPCErrorInternal, Message: "failed to encode result"}
			} else {
				resp.Result = encoded
			}
		}
	}
	_ = writeFrame(st, resp, s.maxFrameBytes)
}

type yamuxStreamSender struct {
	mu       sync.Mutex
	w        io.Writer
	maxBytes int
}

func (y *yamuxStreamSender) SendNotification(method string, params any) error {
	rawParams, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("boxproto: marshal stream notification: %w", err)
	}
	notif := ports.BoxRPCRequest{
		JSONRPC: ports.BoxRPCVersion,
		Method:  method,
		Params:  rawParams,
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	return writeFrame(y.w, notif, y.maxBytes)
}

func (s *Server) handleHealthGet(ctx context.Context, _ json.RawMessage) (any, error) {
	now := s.clock.Now().UTC()
	uptime := int64(now.Sub(s.startedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}
	diskTotal, diskFree := diskUsage(s.homeDir)
	memTotal, memUsed := memUsage()

	var chromeAlive bool
	var chromeByBot map[string]bool
	s.mu.RLock()
	chromeFn := s.chromeHealth
	s.mu.RUnlock()
	if chromeFn != nil {
		chromeAlive, chromeByBot = chromeFn(ctx)
	}

	return &ports.BoxHealth{
		Version:        buildinfo.FullVersion(),
		Commit:         buildinfo.ShortHash(),
		PublicKey:      s.pubKeyB64,
		UptimeSeconds:  uptime,
		DiskTotalBytes: diskTotal,
		DiskFreeBytes:  diskFree,
		MemTotalBytes:  memTotal,
		MemUsedBytes:   memUsed,
		ChromeAlive:    chromeAlive,
		ChromeByBot:    chromeByBot,
		CheckedAt:      now,
	}, nil
}

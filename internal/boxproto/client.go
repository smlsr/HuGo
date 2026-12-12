package boxproto

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Compile-time interface assertions.
var (
	_ ports.Box        = (*Client)(nil)
	_ ports.BoxFiles   = (*filesClient)(nil)
	_ ports.BoxBrowser = (*browserClient)(nil)
	_ ports.BoxScreen  = (*screenClient)(nil)
)

// PinStore persists per-computer Ed25519 identity public keys pinned on first
// successful /box connection.
type PinStore interface {
	GetPin(ctx context.Context, computerID string) (pubKey string, found bool, err error)
	SetPin(ctx context.Context, computerID, pubKey string) error
}

// MemoryPinStore is a concurrency-safe in-memory PinStore.
type MemoryPinStore struct {
	mu   sync.RWMutex
	pins map[string]string
}

// NewMemoryPinStore creates an empty MemoryPinStore.
func NewMemoryPinStore() *MemoryPinStore {
	return &MemoryPinStore{pins: make(map[string]string)}
}

// GetPin returns the pinned public key for computerID, if present.
func (s *MemoryPinStore) GetPin(_ context.Context, computerID string) (string, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.pins[computerID]
	return k, ok, nil
}

// SetPin stores the pinned public key for computerID.
func (s *MemoryPinStore) SetPin(_ context.Context, computerID, pubKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pins[computerID] = pubKey
	return nil
}

// FilePinStore persists per-computer Ed25519 public key pins in a 0600 JSON file.
type FilePinStore struct {
	mu   sync.Mutex
	path string
}

// NewFilePinStore creates a file-backed PinStore at path.
func NewFilePinStore(path string) *FilePinStore {
	return &FilePinStore{path: path}
}

// GetPin loads the pinned key for computerID from disk.
func (s *FilePinStore) GetPin(_ context.Context, computerID string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pins, err := s.readAllLocked()
	if err != nil {
		return "", false, err
	}
	k, ok := pins[computerID]
	return k, ok, nil
}

// SetPin atomically persists the pinned key for computerID with 0600 permissions.
func (s *FilePinStore) SetPin(_ context.Context, computerID, pubKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	pins, err := s.readAllLocked()
	if err != nil {
		return err
	}
	pins[computerID] = pubKey
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("boxproto: create pin dir: %w", err)
	}
	raw, err := json.MarshalIndent(pins, "", "  ")
	if err != nil {
		return fmt.Errorf("boxproto: marshal pins: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".box-pins-*.tmp")
	if err != nil {
		return fmt.Errorf("boxproto: create temp pin file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (s *FilePinStore) readAllLocked() (map[string]string, error) {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return make(map[string]string), nil
		}
		return nil, fmt.Errorf("boxproto: read pin file: %w", err)
	}
	pins := make(map[string]string)
	if len(strings.TrimSpace(string(raw))) == 0 {
		return pins, nil
	}
	if err := json.Unmarshal(raw, &pins); err != nil {
		return nil, fmt.Errorf("boxproto: parse pin file: %w", err)
	}
	return pins, nil
}

// KeyChangedEvent carries non-secret diagnostic details emitted when a box
// presents a different Ed25519 identity key on reconnect.
type KeyChangedEvent struct {
	ComputerID           string    `json:"computer_id"`
	ExpectedKey          string    `json:"expected_key"`
	PresentedKey         string    `json:"presented_key"`
	ExpectedFingerprint  string    `json:"expected_fingerprint"`
	PresentedFingerprint string    `json:"presented_fingerprint"`
	At                   time.Time `json:"at"`
	ViaRelay             bool      `json:"via_relay"`
}

// ClientConfig configures a hugod -> hugo-boxd transport Client.
type ClientConfig struct {
	// ComputerID identifies the companion computer (defaults to "local").
	ComputerID string

	// Endpoint provides the direct box WebSocket URL and any provider-specific
	// routing headers (such as fly-force-instance-id).
	Endpoint ports.Endpoint

	// Token is the per-computer bearer secret (HUGO_BOX_TOKEN). Never logged.
	Token string

	// ExpectedPublicKey optionally supplies a pre-pinned Ed25519 public key
	// (base64) used when PinStore has no existing entry for ComputerID.
	ExpectedPublicKey string

	// Relay optionally configures cloud tunnel hub fallback when no direct
	// route exists.
	Relay *RelayConfig

	// PinStore persists the Ed25519 public key pinned on first connect.
	// Defaults to a fresh MemoryPinStore if nil.
	PinStore PinStore

	// OnKeyChanged is invoked whenever a reconnect presents a mismatched key.
	OnKeyChanged func(ctx context.Context, ev KeyChangedEvent)

	// Bus optionally publishes a canonical gen.ComputerStateEvent ("computer.state")
	// with State="error" and Reason="box_key_changed" when key pinning fails.
	Bus ports.Bus

	// EventTopic overrides the Bus publish topic (defaults to "computer.state").
	EventTopic string

	// AccountID and DeviceID populate the EventEnvelope when publishing to Bus.
	AccountID string
	DeviceID  string

	// HTTPClient optionally overrides the HTTP client used for direct dialing.
	HTTPClient *http.Client

	// DirectTimeout bounds direct WebSocket dial+handshake before relay fallback.
	DirectTimeout time.Duration

	// HandshakeTimeout bounds the post-upgrade Ed25519 challenge-response exchange.
	HandshakeTimeout time.Duration

	// KeepAliveInterval configures yamux keepalive pings (defaults to 20s).
	KeepAliveInterval time.Duration

	// MaxFrameBytes bounds a single JSON-RPC frame size.
	MaxFrameBytes int

	// Clock overrides time.Now.
	Clock ports.Clock

	// Logger overrides the structured HUGO logger.
	Logger *slog.Logger
}

// Client is a multiplexed WebSocket + yamux + JSON-RPC 2.0 client implementing ports.Box.
type Client struct {
	computerID    string
	pinnedKey     string
	peerVersion   string
	peerCommit    string
	viaRelay      bool
	maxFrameBytes int

	ws            *websocket.Conn
	session       *yamux.Session
	sessionCtx    context.Context
	sessionCancel context.CancelFunc

	nextID    atomic.Int64
	closeOnce sync.Once
	logger    *slog.Logger
}

// Dial connects to hugo-boxd (direct first, falling back to the cloud tunnel hub
// relay when configured and direct is unreachable), verifies the bearer token and
// Ed25519 challenge-response, enforces key pinning, and starts a yamux session.
func Dial(ctx context.Context, cfg ClientConfig) (*Client, error) {
	token := strings.TrimSpace(cfg.Token)
	if token == "" {
		return nil, fmt.Errorf("boxproto: bearer token required")
	}
	computerID := strings.TrimSpace(cfg.ComputerID)
	if computerID == "" {
		computerID = "local"
	}

	directURL := strings.TrimSpace(cfg.Endpoint.URL)
	hasRelay := cfg.Relay != nil && strings.TrimSpace(cfg.Relay.HubURL) != ""
	if directURL == "" && !hasRelay {
		return nil, fmt.Errorf("boxproto: either direct endpoint URL or relay hub URL required")
	}

	pinStore := cfg.PinStore
	if pinStore == nil {
		pinStore = NewMemoryPinStore()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	directTimeout := cfg.DirectTimeout
	if directTimeout <= 0 {
		directTimeout = DefaultDirectTimeout
	}
	hsTimeout := cfg.HandshakeTimeout
	if hsTimeout <= 0 {
		hsTimeout = DefaultHandshakeTimeout
	}
	keepAlive := cfg.KeepAliveInterval
	if keepAlive <= 0 {
		keepAlive = DefaultKeepAliveInterval
	}
	maxFrame := cfg.MaxFrameBytes
	if maxFrame <= 0 {
		maxFrame = DefaultMaxFrameBytes
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugod",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	dialCfg := dialParams{
		computerID:       computerID,
		token:            token,
		expectedKeyHint:  strings.TrimSpace(cfg.ExpectedPublicKey),
		pinStore:         pinStore,
		onKeyChanged:     cfg.OnKeyChanged,
		bus:              cfg.Bus,
		eventTopic:       cfg.EventTopic,
		accountID:        cfg.AccountID,
		deviceID:         cfg.DeviceID,
		handshakeTimeout: hsTimeout,
		keepAlive:        keepAlive,
		maxFrameBytes:    maxFrame,
		clock:            clk,
		logger:           logger,
	}

	var directErr error
	if directURL != "" {
		wsURL, err := NormalizeBoxWSURL(directURL)
		if err != nil {
			directErr = err
		} else {
			directHeaders := make(http.Header)
			for k, v := range cfg.Endpoint.Headers {
				if strings.EqualFold(strings.TrimSpace(k), "Authorization") {
					continue
				}
				directHeaders.Set(k, v)
			}
			dCtx, cancel := context.WithTimeout(ctx, directTimeout)
			client, err := dialOnce(dCtx, dialCfg, wsURL, directHeaders, cfg.HTTPClient, false)
			cancel()
			if err == nil {
				return client, nil
			}
			directErr = err
		}

		if !hasRelay || ctx.Err() != nil || !shouldFallbackToRelay(directErr) {
			return nil, directErr
		}
		logger.WarnContext(ctx, "box.box_transport",
			slog.String("outcome", "relay_fallback"),
			slog.String("computer_id", computerID),
		)
	}

	relayCfg := *cfg.Relay
	if strings.TrimSpace(relayCfg.ComputerID) == "" {
		relayCfg.ComputerID = computerID
	}
	relayURL, err := BuildRelayURL(relayCfg)
	if err != nil {
		if directErr != nil {
			return nil, fmt.Errorf("direct failed (%v); relay config invalid: %w", directErr, err)
		}
		return nil, err
	}

	relayTimeout := relayCfg.Timeout
	if relayTimeout <= 0 {
		relayTimeout = DefaultRelayTimeout
	}
	relayHeaders := make(http.Header)
	if rt := strings.TrimSpace(relayCfg.RelayToken); rt != "" {
		relayHeaders.Set(HeaderRelayToken, rt)
	}
	relayHeaders.Set(HeaderComputerID, relayCfg.ComputerID)

	rCtx, cancel := context.WithTimeout(ctx, relayTimeout)
	defer cancel()

	relayHTTP := relayCfg.HTTPClient
	if relayHTTP == nil {
		relayHTTP = cfg.HTTPClient
	}
	client, relayErr := dialOnce(rCtx, dialCfg, relayURL, relayHeaders, relayHTTP, true)
	if relayErr != nil {
		return nil, relayErr
	}
	return client, nil
}

type dialParams struct {
	computerID       string
	token            string
	expectedKeyHint  string
	pinStore         PinStore
	onKeyChanged     func(ctx context.Context, ev KeyChangedEvent)
	bus              ports.Bus
	eventTopic       string
	accountID        string
	deviceID         string
	handshakeTimeout time.Duration
	keepAlive        time.Duration
	maxFrameBytes    int
	clock            ports.Clock
	logger           *slog.Logger
}

func dialOnce(
	ctx context.Context,
	p dialParams,
	wsURL string,
	extraHeaders http.Header,
	httpClient *http.Client,
	viaRelay bool,
) (*Client, error) {
	hdrs := make(http.Header)
	for k, vals := range extraHeaders {
		for _, v := range vals {
			hdrs.Add(k, v)
		}
	}
	hdrs.Set("Authorization", "Bearer "+p.token)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(hdrs))

	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient:   httpClient,
		HTTPHeader:   hdrs,
		Subprotocols: []string{Subprotocol},
	})
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return nil, &AuthError{StatusCode: resp.StatusCode, ViaRelay: viaRelay}
		}
		return nil, fmt.Errorf("boxproto: dial %s: %w", routeLabel(viaRelay), err)
	}

	if ws.Subprotocol() != Subprotocol {
		_ = ws.Close(websocket.StatusPolicyViolation, "subprotocol mismatch")
		return nil, fmt.Errorf("boxproto: server did not negotiate subprotocol %q", Subprotocol)
	}

	auth, err := clientHandshake(ctx, ws, p.handshakeTimeout)
	if err != nil {
		_ = ws.Close(websocket.StatusPolicyViolation, "handshake failed")
		return nil, err
	}

	if err := verifyAndPinKey(ctx, p, auth.PublicKey, viaRelay); err != nil {
		_ = ws.Close(CloseCodeKeyChanged, httpx.CodeBoxKeyChanged)
		return nil, err
	}

	sessionCtx, sessionCancel := context.WithCancel(context.Background())
	conn := websocket.NetConn(sessionCtx, ws, websocket.MessageBinary)
	sess, err := yamux.Client(conn, YamuxConfig(p.keepAlive))
	if err != nil {
		sessionCancel()
		_ = conn.Close()
		return nil, fmt.Errorf("boxproto: start yamux client: %w", err)
	}

	p.logger.InfoContext(ctx, "box.box_transport",
		slog.String("outcome", "connected"),
		slog.String("computer_id", p.computerID),
		slog.Bool("via_relay", viaRelay),
		slog.String("key_fp", KeyFingerprint(auth.PublicKey)),
	)

	return &Client{
		computerID:    p.computerID,
		pinnedKey:     auth.PublicKey,
		peerVersion:   auth.Version,
		peerCommit:    auth.Commit,
		viaRelay:      viaRelay,
		maxFrameBytes: p.maxFrameBytes,
		ws:            ws,
		session:       sess,
		sessionCtx:    sessionCtx,
		sessionCancel: sessionCancel,
		logger:        p.logger,
	}, nil
}

func routeLabel(viaRelay bool) string {
	if viaRelay {
		return "relay"
	}
	return "direct"
}

func clientHandshake(ctx context.Context, ws *websocket.Conn, timeout time.Duration) (*HandshakeAuth, error) {
	hsCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	nonce, err := GenerateNonce()
	if err != nil {
		return nil, err
	}

	helloBytes, err := json.Marshal(HandshakeHello{
		Protocol: ProtocolVersion,
		Nonce:    base64.StdEncoding.EncodeToString(nonce),
	})
	if err != nil {
		return nil, fmt.Errorf("boxproto: marshal hello: %w", err)
	}

	if err := ws.Write(hsCtx, websocket.MessageBinary, helloBytes); err != nil {
		return nil, fmt.Errorf("boxproto: write hello: %w", err)
	}

	ws.SetReadLimit(maxHandshakeBytes)
	msgType, data, err := ws.Read(hsCtx)
	if err != nil {
		return nil, fmt.Errorf("boxproto: read auth: %w", err)
	}
	if msgType != websocket.MessageBinary {
		return nil, fmt.Errorf("boxproto: unexpected handshake message type %v", msgType)
	}

	var auth HandshakeAuth
	if err := json.Unmarshal(data, &auth); err != nil {
		return nil, fmt.Errorf("boxproto: decode auth: %w", err)
	}
	if auth.Protocol != ProtocolVersion {
		return nil, fmt.Errorf("boxproto: unsupported peer protocol %q", auth.Protocol)
	}

	pub, err := DecodePublicKey(auth.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ports.ErrBadSignature, err)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(auth.Signature))
	if err != nil {
		return nil, fmt.Errorf("%w: decode signature: %v", ports.ErrBadSignature, err)
	}
	if err := VerifyHandshake(pub, nonce, auth.Version, sig); err != nil {
		return nil, err
	}

	// Normalize canonical base64 encoding.
	auth.PublicKey = EncodePublicKey(pub)
	return &auth, nil
}

func verifyAndPinKey(ctx context.Context, p dialParams, presentedB64 string, viaRelay bool) error {
	presentedPub, err := DecodePublicKey(presentedB64)
	if err != nil {
		return fmt.Errorf("%w: %v", ports.ErrBadSignature, err)
	}

	expectedB64, found, err := p.pinStore.GetPin(ctx, p.computerID)
	if err != nil {
		return fmt.Errorf("boxproto: read pinned key: %w", err)
	}
	if !found && p.expectedKeyHint != "" {
		expectedB64 = p.expectedKeyHint
		found = true
	}

	if !found {
		if err := p.pinStore.SetPin(ctx, p.computerID, presentedB64); err != nil {
			return fmt.Errorf("boxproto: store pinned key: %w", err)
		}
		return nil
	}

	expectedPub, decErr := DecodePublicKey(expectedB64)
	if decErr == nil && subtle.ConstantTimeCompare(expectedPub, presentedPub) == 1 {
		return nil
	}

	ev := KeyChangedEvent{
		ComputerID:           p.computerID,
		ExpectedKey:          expectedB64,
		PresentedKey:         presentedB64,
		ExpectedFingerprint:  KeyFingerprint(expectedB64),
		PresentedFingerprint: KeyFingerprint(presentedB64),
		At:                   p.clock.Now().UTC(),
		ViaRelay:             viaRelay,
	}

	p.logger.ErrorContext(ctx, "box.box_transport",
		slog.String("outcome", httpx.CodeBoxKeyChanged),
		slog.String("computer_id", p.computerID),
		slog.String("expected_key_fp", ev.ExpectedFingerprint),
		slog.String("presented_key_fp", ev.PresentedFingerprint),
		slog.Bool("via_relay", viaRelay),
	)

	if p.onKeyChanged != nil {
		p.onKeyChanged(ctx, ev)
	}

	if p.bus != nil {
		topic := strings.TrimSpace(p.eventTopic)
		if topic == "" {
			topic = string(gen.EventTypeComputerState)
		}
		payload, encErr := gen.EncodeEventEnvelope(
			gen.EventEnvelope{
				Type:      string(gen.EventTypeComputerState),
				AccountID: p.accountID,
				DeviceID:  p.deviceID,
				At:        ev.At,
			},
			&gen.ComputerStateEvent{
				ComputerID: p.computerID,
				State:      "error",
				Reason:     httpx.CodeBoxKeyChanged,
			},
		)
		if encErr == nil {
			_ = p.bus.Publish(ctx, topic, payload)
		}
	}

	return &KeyChangedError{
		ComputerID:           ev.ComputerID,
		ExpectedKey:          ev.ExpectedKey,
		PresentedKey:         ev.PresentedKey,
		ExpectedFingerprint:  ev.ExpectedFingerprint,
		PresentedFingerprint: ev.PresentedFingerprint,
	}
}

// PinnedPublicKey returns the verified, pinned base64-encoded Ed25519 public key
// of the remote hugo-boxd instance.
func (c *Client) PinnedPublicKey() string {
	return c.pinnedKey
}

// PeerVersion returns the 5-part version advertised by hugo-boxd during handshake.
func (c *Client) PeerVersion() string {
	return c.peerVersion
}

// PeerCommit returns the short commit SHA advertised by hugo-boxd during handshake.
func (c *Client) PeerCommit() string {
	return c.peerCommit
}

// ViaRelay reports whether this session connected via the cloud tunnel hub relay.
func (c *Client) ViaRelay() bool {
	return c.viaRelay
}

// Close shuts down the yamux session and underlying WebSocket connection.
func (c *Client) Close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		c.sessionCancel()
		if c.session != nil {
			closeErr = c.session.Close()
		}
		if c.ws != nil {
			_ = c.ws.Close(websocket.StatusNormalClosure, "client closing")
		}
	})
	return closeErr
}

// Call executes a unary JSON-RPC 2.0 request on a dedicated yamux stream.
func (c *Client) Call(ctx context.Context, method string, params any, result any) error {
	return c.callStream(ctx, method, params, result, nil)
}

func (c *Client) callStream(
	ctx context.Context,
	method string,
	params any,
	result any,
	onNotification func(method string, params json.RawMessage) error,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	stream, err := c.session.OpenStream()
	if err != nil {
		return fmt.Errorf("boxproto: open stream for %s: %w", method, err)
	}

	done := make(chan struct{})
	cancelDone := make(chan struct{})
	go func() {
		defer close(cancelDone)
		select {
		case <-ctx.Done():
			_ = stream.Close()
		case <-done:
		}
	}()
	defer func() {
		close(done)
		_ = stream.Close()
		<-cancelDone
	}()

	var rawParams json.RawMessage
	if params != nil {
		encoded, mErr := json.Marshal(params)
		if mErr != nil {
			return fmt.Errorf("boxproto: marshal params for %s: %w", method, mErr)
		}
		rawParams = encoded
	}

	reqID := ports.NewBoxRPCNumberID(c.nextID.Add(1))
	req := ports.BoxRPCRequest{
		JSONRPC: ports.BoxRPCVersion,
		ID:      reqID,
		Method:  method,
		Params:  rawParams,
	}
	if err := writeFrame(stream, req, c.maxFrameBytes); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("boxproto: send request %s: %w", method, err)
	}

	for {
		raw, err := readFrame(stream, c.maxFrameBytes)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("boxproto: read response %s: %w", method, err)
		}

		// Distinguish JSON-RPC notifications (streaming chunks/frames/events) from
		// the terminal BoxRPCResponse.
		var envelope struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return fmt.Errorf("boxproto: decode frame for %s: %w", method, err)
		}
		if envelope.Method != "" && len(envelope.ID) == 0 {
			if onNotification != nil {
				var notif ports.BoxRPCRequest
				if err := json.Unmarshal(raw, &notif); err != nil {
					return fmt.Errorf("boxproto: decode notification for %s: %w", method, err)
				}
				if err := onNotification(notif.Method, notif.Params); err != nil {
					return err
				}
			}
			continue
		}

		var resp ports.BoxRPCResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			return fmt.Errorf("boxproto: decode response for %s: %w", method, err)
		}
		if !resp.ID.Equal(reqID) && !resp.ID.IsNull() {
			return fmt.Errorf("boxproto: response id mismatch for %s", method)
		}
		if resp.Error != nil {
			return RPCToError(resp.Error)
		}
		if result != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
			if err := json.Unmarshal(resp.Result, result); err != nil {
				return fmt.Errorf("boxproto: decode result for %s: %w", method, err)
			}
		}
		return nil
	}
}

// Health calls health.get over the authenticated /box yamux session.
func (c *Client) Health(ctx context.Context) (*ports.BoxHealth, error) {
	var res ports.BoxHealth
	if err := c.Call(ctx, ports.BoxMethodHealthGet, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Exec executes a command via exec.run, streaming ExecChunk notifications to out
// when non-nil and always closing out before returning.
func (c *Client) Exec(ctx context.Context, req ports.ExecRequest, out chan<- ports.ExecChunk) (*ports.ExecResult, error) {
	if out != nil {
		defer close(out)
	}
	var res ports.ExecResult
	err := c.callStream(ctx, ports.BoxMethodExec, req, &res, func(method string, params json.RawMessage) error {
		if out == nil || method != streamNotifyExecChunk {
			return nil
		}
		var chunk ports.ExecChunk
		if err := json.Unmarshal(params, &chunk); err != nil {
			return fmt.Errorf("boxproto: decode exec chunk: %w", err)
		}
		select {
		case out <- chunk:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// Input dispatches a fenced pointer or keyboard event via input.dispatch.
func (c *Client) Input(ctx context.Context, req ports.InputRequest) (*ports.InputResult, error) {
	var res ports.InputResult
	if err := c.Call(ctx, ports.BoxMethodInputDispatch, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Files returns the ports.BoxFiles client bound to this session.
func (c *Client) Files() ports.BoxFiles { return &filesClient{c: c} }

// Browser returns the ports.BoxBrowser client bound to this session.
func (c *Client) Browser() ports.BoxBrowser { return &browserClient{c: c} }

// Screen returns the ports.BoxScreen client bound to this session.
func (c *Client) Screen() ports.BoxScreen { return &screenClient{c: c} }

type filesClient struct{ c *Client }

func (f *filesClient) Read(ctx context.Context, req ports.FileReadRequest) (*ports.FileReadResult, error) {
	var res ports.FileReadResult
	if err := f.c.Call(ctx, ports.BoxMethodFilesRead, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (f *filesClient) Write(ctx context.Context, req ports.FileWriteRequest) (*ports.FileWriteResult, error) {
	var res ports.FileWriteResult
	if err := f.c.Call(ctx, ports.BoxMethodFilesWrite, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (f *filesClient) List(ctx context.Context, req ports.FileListRequest) (*ports.FileListResult, error) {
	var res ports.FileListResult
	if err := f.c.Call(ctx, ports.BoxMethodFilesList, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (f *filesClient) Stat(ctx context.Context, req ports.FileStatRequest) (*ports.FileStatResult, error) {
	var res ports.FileStatResult
	if err := f.c.Call(ctx, ports.BoxMethodFilesStat, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (f *filesClient) Delete(ctx context.Context, req ports.FileDeleteRequest) (*ports.FileDeleteResult, error) {
	var res ports.FileDeleteResult
	if err := f.c.Call(ctx, ports.BoxMethodFilesDelete, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (f *filesClient) Watch(ctx context.Context, req ports.FileWatchRequest, out chan<- ports.FileWatchEvent) error {
	if out != nil {
		defer close(out)
	}
	return f.c.callStream(ctx, ports.BoxMethodFilesWatch, req, nil, func(method string, params json.RawMessage) error {
		if out == nil || method != streamNotifyFileWatch {
			return nil
		}
		var ev ports.FileWatchEvent
		if err := json.Unmarshal(params, &ev); err != nil {
			return fmt.Errorf("boxproto: decode file watch event: %w", err)
		}
		select {
		case out <- ev:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

type browserClient struct{ c *Client }

func (b *browserClient) Ensure(ctx context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
	var res ports.BrowserSessionInfo
	if err := b.c.Call(ctx, ports.BoxMethodBrowserEnsure, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b *browserClient) Restart(ctx context.Context, req ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	var res ports.BrowserRestartResult
	if err := b.c.Call(ctx, ports.BoxMethodBrowserRestart, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b *browserClient) Status(ctx context.Context, req ports.BrowserStatusRequest) (*ports.BrowserSessionInfo, error) {
	var res ports.BrowserSessionInfo
	if err := b.c.Call(ctx, ports.BoxMethodBrowserStatus, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

type screenClient struct{ c *Client }

func (s *screenClient) Open(ctx context.Context, req ports.ScreenOpenRequest) (*ports.ScreenSession, error) {
	var res ports.ScreenSession
	if err := s.c.Call(ctx, ports.BoxMethodScreenOpen, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

type screenFramesParams struct {
	SessionID string `json:"session_id"`
}

func (s *screenClient) Frames(ctx context.Context, sessionID string, out chan<- ports.ScreenFrame) error {
	if out != nil {
		defer close(out)
	}
	return s.c.callStream(ctx, ports.BoxMethodScreenFrames, screenFramesParams{SessionID: sessionID}, nil, func(method string, params json.RawMessage) error {
		if out == nil || method != streamNotifyScreenFrames {
			return nil
		}
		var frame ports.ScreenFrame
		if err := json.Unmarshal(params, &frame); err != nil {
			return fmt.Errorf("boxproto: decode screen frame: %w", err)
		}
		select {
		case out <- frame:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

func (s *screenClient) AcquireLease(ctx context.Context, req ports.ScreenLeaseRequest) (*ports.ScreenLease, error) {
	var res ports.ScreenLease
	if err := s.c.Call(ctx, ports.BoxMethodScreenAcquireLease, req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (s *screenClient) ReleaseLease(ctx context.Context, req ports.ScreenReleaseLeaseRequest) error {
	return s.c.Call(ctx, ports.BoxMethodScreenReleaseLease, req, nil)
}

func (s *screenClient) Revoke(ctx context.Context, req ports.ScreenRevokeRequest) error {
	return s.c.Call(ctx, ports.BoxMethodScreenRevoke, req, nil)
}

// ComputerHealthOptions configures CheckComputerHealth (used by `hugo computers health`).
type ComputerHealthOptions struct {
	Target     string
	URL        string
	Token      string
	Relay      *RelayConfig
	PinStore   PinStore
	HTTPClient *http.Client
	Timeout    time.Duration
}

// ComputerHealthReport summarizes a companion computer health probe.
type ComputerHealthReport struct {
	Target        string `json:"target"`
	Status        string `json:"status"`
	Version       string `json:"version"`
	Commit        string `json:"commit,omitempty"`
	PublicKey     string `json:"public_key,omitempty"`
	ViaRelay      bool   `json:"via_relay"`
	Authenticated bool   `json:"authenticated"`
	UptimeSeconds int64  `json:"uptime_seconds,omitempty"`
}

// CheckComputerHealth probes a companion computer's hugo-boxd daemon. When Token
// is supplied it connects over /box (bearer auth + Ed25519 key pinning + yamux +
// health.get RPC); otherwise it probes /healthz and verifies X-Hugo-Version.
func CheckComputerHealth(ctx context.Context, opts ComputerHealthOptions) (*ComputerHealthReport, error) {
	target := strings.TrimSpace(opts.Target)
	if target == "" {
		target = "local"
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultDirectTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if strings.TrimSpace(opts.Token) != "" {
		client, err := Dial(probeCtx, ClientConfig{
			ComputerID:    target,
			Endpoint:      ports.Endpoint{URL: opts.URL},
			Token:         opts.Token,
			Relay:         opts.Relay,
			PinStore:      opts.PinStore,
			HTTPClient:    opts.HTTPClient,
			DirectTimeout: timeout,
		})
		if err != nil {
			return nil, err
		}
		defer client.Close()

		health, err := client.Health(probeCtx)
		if err != nil {
			return nil, err
		}
		return &ComputerHealthReport{
			Target:        target,
			Status:        "UP",
			Version:       health.Version,
			Commit:        health.Commit,
			PublicKey:     health.PublicKey,
			ViaRelay:      client.ViaRelay(),
			Authenticated: true,
			UptimeSeconds: health.UptimeSeconds,
		}, nil
	}

	httpBase, err := NormalizeBoxHTTPURL(opts.URL)
	if err != nil {
		return nil, err
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: timeout}
	}
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, httpBase+"/healthz", nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("boxproto: healthz returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Status  string `json:"status"`
		Version string `json:"version"`
		Commit  string `json:"commit"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("boxproto: decode healthz response: %w", err)
	}
	version := strings.TrimSpace(resp.Header.Get(buildinfo.HeaderVersion))
	if version == "" {
		version = payload.Version
	}
	commit := strings.TrimSpace(resp.Header.Get(buildinfo.HeaderCommit))
	if commit == "" {
		commit = payload.Commit
	}
	if version == "" {
		return nil, fmt.Errorf("boxproto: healthz missing version")
	}
	return &ComputerHealthReport{
		Target:        target,
		Status:        "UP",
		Version:       version,
		Commit:        commit,
		Authenticated: false,
	}, nil
}

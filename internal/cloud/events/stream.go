package events

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured slog event name for API-EVENTS.
	LogEvent = "api.api_events"

	// RepoNameHandler is the app.App.Repos registration key for Handler.
	RepoNameHandler = "events.handler"

	// Subprotocol is the optional WebSocket subprotocol negotiated on
	// GET /api/v1/events when requested by the client.
	Subprotocol = "hugo.events.v1"

	// SlowConsumerCloseCode is the WebSocket close code sent when a slow
	// consumer is evicted with a resumable cursor.
	SlowConsumerCloseCode = websocket.StatusCode(4429)

	// DefaultSendQueueSize bounds queued outbound WebSocket frames per client.
	DefaultSendQueueSize = 256

	// DefaultMaxFrameBytes bounds a single client-to-server control frame.
	DefaultMaxFrameBytes = 64 << 10 // 64 KiB

	// DefaultWriteTimeout bounds individual WebSocket writes.
	DefaultWriteTimeout = 10 * time.Second

	// DefaultCloseGrace bounds graceful WebSocket close handshakes.
	DefaultCloseGrace = 1 * time.Second

	// DefaultPingInterval sets server-initiated WebSocket ping cadence.
	DefaultPingInterval = 30 * time.Second

	// DefaultMaxSubscriptionsPerConn caps simultaneous active scopes per socket.
	DefaultMaxSubscriptionsPerConn = 64

	// DefaultMaxReplayScanPages caps paginated device_events replay scans.
	DefaultMaxReplayScanPages = 500

	// WebSocket error frame codes aligned with api/openapi/hugo.v1.yaml and
	// apps/hugo_app/lib/realtime/event_stream.dart.
	ErrCodeNotFound       = "not_found"
	ErrCodeForbidden      = "forbidden"
	ErrCodeInvalidRequest = "invalid_request"
	ErrCodeSlowConsumer   = "slow_consumer"
	ErrCodeInternal       = "internal_error"

	authzObjEvent        = "event"
	authzObjBot          = "bot"
	authzObjConversation = "conversation"
	authzActRead         = "read"

	ephemeralDedupCap = 512
)

var (
	// ErrReplayTruncated is returned when a device_events replay scan reaches
	// MaxReplayScanPages while additional matching rows remain unread, causing
	// subscribe to fail closed instead of silently emitting `subscribed`.
	ErrReplayTruncated = errors.New("events: replay exceeded scan limit")

	errHandlerClosed = errors.New("events: handler closed")
)

// DeviceEventReplayStore is an optional optimized replay interface that pushes
// tenant + `since` (scalar or per-device) filtering down into storage rather
// than scanning the tenant's full `device_events` history from sequence 1.
//
// Implementations return up to `limit` matching rows strictly after `since`,
// plus `hasMore == true` if additional matching rows remain beyond `limit`.
type DeviceEventReplayStore interface {
	ReplayDeviceEvents(ctx context.Context, since SinceCursor, limit int) ([]devices.DeviceEvent, bool, error)
}

// BotTenantLookup optionally resolves the owning tenant account_id of a bot ID
// when Bots repository is not configured directly.
type BotTenantLookup func(ctx context.Context, botID string) (accountID string, exists bool, err error)

// SinceCursor identifies the replay starting position supplied on a subscribe
// frame or connect query parameter.
//
// When PerDevice is non-empty (from `"<device_id>:<seq>"`,
// `"<devA>:<seqA>,<devB>:<seqB>"`, or `"*:<floor>,<devA>:<seqA>,<devB>:<seqB>"`),
// each listed device replays strictly after its recorded sequence while
// unlisted devices replay strictly after FallbackSeq (0 unless an explicit
// `"*:<floor>"` entry was supplied). When PerDevice and DeviceID are empty,
// replay delivers every matching event with Seq > Seq.
type SinceCursor struct {
	DeviceID    string
	Seq         int64
	PerDevice   map[string]int64
	HasFallback bool
	FallbackSeq int64
}

func parseWildcardToken(token string) (int64, bool, error) {
	if !strings.HasPrefix(token, "*:") {
		return 0, false, nil
	}
	seqPart := strings.TrimSpace(token[2:])
	if seqPart == "" {
		return 0, true, fmt.Errorf("%w: wildcard since cursor requires non-negative integer", ports.ErrInvalidInput)
	}
	seq, err := strconv.ParseInt(seqPart, 10, 64)
	if err != nil || seq < 0 {
		return 0, true, fmt.Errorf("%w: wildcard since cursor must be a non-negative integer", ports.ErrInvalidInput)
	}
	return seq, true, nil
}

// ParseSinceString parses a string cursor (`""`, `"0"`, `"42"`,
// `"<device_id>:<seq>"`, `"<devA>:<seqA>,<devB>:<seqB>"`, or
// `"*:<floor>,<devA>:<seqA>,<devB>:<seqB>"`).
// Negative or malformed cursors return ports.ErrInvalidInput.
func ParseSinceString(raw string) (SinceCursor, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return SinceCursor{}, nil
	}
	if strings.ContainsRune(s, ',') {
		parts := strings.Split(s, ",")
		perDev := make(map[string]int64, len(parts))
		var (
			singleDev   string
			singleSeq   int64
			hasFallback bool
			fallbackSeq int64
		)
		for _, part := range parts {
			token := strings.TrimSpace(part)
			if token == "" {
				return SinceCursor{}, fmt.Errorf("%w: composite since cursor contains empty entry", ports.ErrInvalidInput)
			}
			if fb, isWildcard, werr := parseWildcardToken(token); isWildcard {
				if werr != nil {
					return SinceCursor{}, werr
				}
				if hasFallback {
					return SinceCursor{}, fmt.Errorf("%w: duplicate wildcard floor in composite since cursor", ports.ErrInvalidInput)
				}
				hasFallback = true
				fallbackSeq = fb
				continue
			}
			devID, seq, ok := devices.ParseSeqID(token)
			if !ok {
				return SinceCursor{}, fmt.Errorf("%w: composite since cursor entries must be <device_id>:<seq> or *:<floor>", ports.ErrInvalidInput)
			}
			if _, dup := perDev[devID]; dup {
				return SinceCursor{}, fmt.Errorf("%w: duplicate device_id %q in composite since cursor", ports.ErrInvalidInput, devID)
			}
			perDev[devID] = seq
			singleDev = devID
			singleSeq = seq
		}
		if len(perDev) == 0 {
			if hasFallback {
				return SinceCursor{Seq: fallbackSeq, HasFallback: true, FallbackSeq: fallbackSeq}, nil
			}
			return SinceCursor{}, fmt.Errorf("%w: empty composite since cursor", ports.ErrInvalidInput)
		}
		if len(perDev) == 1 {
			return SinceCursor{
				DeviceID:    singleDev,
				Seq:         singleSeq,
				PerDevice:   perDev,
				HasFallback: hasFallback,
				FallbackSeq: fallbackSeq,
			}, nil
		}
		return SinceCursor{
			PerDevice:   perDev,
			HasFallback: hasFallback,
			FallbackSeq: fallbackSeq,
		}, nil
	}
	if fb, isWildcard, werr := parseWildcardToken(s); isWildcard {
		if werr != nil {
			return SinceCursor{}, werr
		}
		return SinceCursor{Seq: fb, HasFallback: true, FallbackSeq: fb}, nil
	}
	if devID, seq, ok := devices.ParseSeqID(s); ok {
		return SinceCursor{
			DeviceID:  devID,
			Seq:       seq,
			PerDevice: map[string]int64{devID: seq},
		}, nil
	}
	seq, err := strconv.ParseInt(s, 10, 64)
	if err != nil || seq < 0 {
		return SinceCursor{}, fmt.Errorf("%w: since must be a non-negative integer or <device_id>:<seq> cursor", ports.ErrInvalidInput)
	}
	return SinceCursor{Seq: seq}, nil
}

// ParseSinceRaw parses a JSON `since` field accepting null/omitted, integer >= 0,
// or string cursor (`"N"`, `"<device_id>:<N>"`, `"<devA>:<N>,<devB>:<M>"`, or
// `"*:<floor>,<devA>:<N>,<devB>:<M>"`).
func ParseSinceRaw(raw json.RawMessage) (SinceCursor, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return SinceCursor{}, nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return SinceCursor{}, fmt.Errorf("%w: invalid since string", ports.ErrInvalidInput)
		}
		return ParseSinceString(s)
	}
	var num json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&num); err != nil {
		return SinceCursor{}, fmt.Errorf("%w: since must be a non-negative integer or cursor string", ports.ErrInvalidInput)
	}
	seq, err := strconv.ParseInt(num.String(), 10, 64)
	if err != nil || seq < 0 {
		return SinceCursor{}, fmt.Errorf("%w: since must be a non-negative integer", ports.ErrInvalidInput)
	}
	return SinceCursor{Seq: seq}, nil
}

func (c SinceCursor) deviceMap() map[string]int64 {
	if len(c.PerDevice) > 0 {
		return c.PerDevice
	}
	if c.DeviceID != "" {
		return map[string]int64{c.DeviceID: c.Seq}
	}
	return nil
}

func (c SinceCursor) fallbackSeq() int64 {
	if len(c.PerDevice) > 0 || c.DeviceID != "" {
		if c.HasFallback {
			return c.FallbackSeq
		}
		return 0
	}
	return c.Seq
}

func (c SinceCursor) maxSeq() int64 {
	m := c.fallbackSeq()
	if perDev := c.deviceMap(); len(perDev) > 0 {
		for _, seq := range perDev {
			if seq > m {
				m = seq
			}
		}
		return m
	}
	if c.Seq > m {
		return c.Seq
	}
	return m
}

func (c SinceCursor) allows(deviceID string, seq int64) bool {
	if seq <= 0 {
		return true
	}
	if perDev := c.deviceMap(); len(perDev) > 0 {
		if cur, ok := perDev[deviceID]; ok {
			return seq > cur
		}
		return seq > c.fallbackSeq()
	}
	return seq > c.Seq
}

func formatCompositeCursor(scalarFloor int64, perDevice map[string]int64) string {
	devs := make([]string, 0, len(perDevice))
	for dev := range perDevice {
		devs = append(devs, dev)
	}
	sort.Strings(devs)
	parts := make([]string, 0, len(devs)+1)
	if scalarFloor > 0 {
		parts = append(parts, fmt.Sprintf("*:%d", scalarFloor))
	}
	for _, dev := range devs {
		parts = append(parts, fmt.Sprintf("%s:%d", dev, perDevice[dev]))
	}
	return strings.Join(parts, ",")
}

// CursorValue serializes as a JSON integer (`int64`) for single-device/scalar
// cursors and as a JSON string (`"<device_id>:<seq>"` or
// `"<devA>:<seqA>,<devB>:<seqB>"`) for composite per-device cursors. Both forms
// round-trip through ParseSinceRaw.
type CursorValue struct {
	Scalar    int64
	Composite string
}

// MarshalJSON encodes Composite as a JSON string or Scalar as a JSON integer.
func (c CursorValue) MarshalJSON() ([]byte, error) {
	if c.Composite != "" {
		return json.Marshal(c.Composite)
	}
	return strconv.AppendInt(nil, c.Scalar, 10), nil
}

// UnmarshalJSON decodes either a JSON integer or a JSON composite cursor string.
func (c *CursorValue) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*c = CursorValue{}
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*c = CursorValue{Composite: s}
		return nil
	}
	var n int64
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return err
	}
	*c = CursorValue{Scalar: n}
	return nil
}

// String formats the cursor for WebSocket close reasons and logs.
func (c CursorValue) String() string {
	if c.Composite != "" {
		return c.Composite
	}
	return strconv.FormatInt(c.Scalar, 10)
}

// StreamKey returns the canonical subscription key matching the Flutter and
// Web clients (`conversation:<id>`, `bot:<id>`, `account:<id>`, or `all`).
func StreamKey(accountID, botID, conversationID string) string {
	if conv := strings.TrimSpace(conversationID); conv != "" {
		return "conversation:" + conv
	}
	if bot := strings.TrimSpace(botID); bot != "" {
		return "bot:" + bot
	}
	if acct := strings.TrimSpace(accountID); acct != "" {
		return "account:" + acct
	}
	return "all"
}

// ControlFrame represents a client-to-server JSON frame on GET /api/v1/events.
type ControlFrame struct {
	Type           string          `json:"type"`
	AccountID      string          `json:"account_id,omitempty"`
	BotID          string          `json:"bot_id,omitempty"`
	ConversationID string          `json:"conversation_id,omitempty"`
	Since          json.RawMessage `json:"since,omitempty"`
}

// SubscribedFrame acknowledges an accepted subscription once replay catches up
// to live bus delivery.
type SubscribedFrame struct {
	Type           string `json:"type"`
	StreamKey      string `json:"stream_key"`
	BotID          string `json:"bot_id,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	Since          int64  `json:"since"`
	Cursor         int64  `json:"cursor"`
	Replayed       int    `json:"replayed"`
}

// UnsubscribedFrame acknowledges cancellation of an active subscription.
type UnsubscribedFrame struct {
	Type           string `json:"type"`
	StreamKey      string `json:"stream_key"`
	BotID          string `json:"bot_id,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
}

// ErrorFrame is sent for non-fatal subscription refusals (keeping the socket
// open) and as the terminal frame prior to slow-consumer eviction (code 4429).
type ErrorFrame struct {
	Type      string       `json:"type"`
	Code      string       `json:"code"`
	Message   string       `json:"message"`
	StreamKey string       `json:"stream_key,omitempty"`
	Cursor    *CursorValue `json:"cursor,omitempty"`
}

// PongFrame answers a client `{"type":"ping"}` frame.
type PongFrame struct {
	Type string `json:"type"`
}

// Config configures the cloud event stream Handler.
type Config struct {
	DeviceEvents            ports.DeviceEventRepo[devices.DeviceEvent]
	ReplayStore             DeviceEventReplayStore
	DB                      *gorm.DB
	Bots                    ports.BotRepo[bots.Bot]
	Conversations           ports.ConversationRepo[bots.Conversation]
	BotTenantLookup         BotTenantLookup
	Bus                     ports.Bus
	BusLookup               func() ports.Bus
	Presence                *PresenceHub
	Enforcer                *enforcer.Enforcer
	SkipHandlerEnforce      bool
	AccountLookup           enforcer.AccountLookup
	Auditor                 enforcer.AuditRecorder
	Clock                   ports.Clock
	Logger                  *slog.Logger
	TracerProvider          trace.TracerProvider
	ConnectionsGauge        telemetry.Int64Gauge
	SessionsActive          telemetry.Int64UpDownCounter
	SessionsDuration        telemetry.Float64Histogram
	RuntimeErrors           telemetry.Int64Counter
	ReplicaID               string
	SendQueueSize           int
	MaxFrameBytes           int64
	WriteTimeout            time.Duration
	CloseGrace              time.Duration
	PingInterval            time.Duration
	MaxSubscriptionsPerConn int
	MaxReplayScanPages      int
}

// EventsServer is the subset of gen.ServerInterface implemented by Handler.
type EventsServer interface {
	OpenEventStream(w http.ResponseWriter, r *http.Request, params gen.OpenEventStreamParams)
}

// Handler serves `GET /api/v1/events` (`openEventStream`), managing
// authenticated WebSocket connections, per-subscription Casbin + tenant checks,
// gapless deduped replay from `device_events`, live `ports.Bus` fan-out
// (including `bot.presence` and `computer.state`), and slow-consumer eviction.
type Handler struct {
	deviceEvents       ports.DeviceEventRepo[devices.DeviceEvent]
	replayStore        DeviceEventReplayStore
	db                 *gorm.DB
	bots               ports.BotRepo[bots.Bot]
	conversations      ports.ConversationRepo[bots.Conversation]
	botTenantLookup    BotTenantLookup
	bus                ports.Bus
	busLookup          func() ports.Bus
	presence           *PresenceHub
	ownsPresence       bool
	enforcer           *enforcer.Enforcer
	skipHandlerEnforce bool
	accountLookup      enforcer.AccountLookup
	auditor            enforcer.AuditRecorder
	clock              ports.Clock
	logger             *slog.Logger
	tracer             trace.Tracer
	connectionsGauge   telemetry.Int64Gauge
	sessionsActive     telemetry.Int64UpDownCounter
	sessionsDuration   telemetry.Float64Histogram
	runtimeErrors      telemetry.Int64Counter
	replica            string

	sendQueueSize           int
	maxFrameBytes           int64
	writeTimeout            time.Duration
	closeGrace              time.Duration
	pingInterval            time.Duration
	maxSubscriptionsPerConn int
	maxReplayScanPages      int

	mu          sync.Mutex
	closed      bool
	nextConnID  atomic.Uint64
	conns       map[uint64]*clientConn
	accountHubs map[string]*accountBusHub
	activeConns atomic.Int64
}

// New constructs an event stream Handler from cfg.
func New(cfg Config) *Handler {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	sendQueue := cfg.SendQueueSize
	if sendQueue <= 0 {
		sendQueue = DefaultSendQueueSize
	}
	maxFrame := cfg.MaxFrameBytes
	if maxFrame <= 0 {
		maxFrame = DefaultMaxFrameBytes
	}
	writeTimeout := cfg.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = DefaultWriteTimeout
	}
	closeGrace := cfg.CloseGrace
	if closeGrace <= 0 {
		closeGrace = DefaultCloseGrace
	}
	pingInterval := cfg.PingInterval
	if pingInterval == 0 {
		pingInterval = DefaultPingInterval
	}
	maxSubs := cfg.MaxSubscriptionsPerConn
	if maxSubs <= 0 {
		maxSubs = DefaultMaxSubscriptionsPerConn
	}
	maxPages := cfg.MaxReplayScanPages
	if maxPages <= 0 {
		maxPages = DefaultMaxReplayScanPages
	}
	replica := strings.TrimSpace(cfg.ReplicaID)
	if replica == "" {
		if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
			replica = strings.TrimSpace(host)
		} else {
			replica = "hugo-cloud-api"
		}
	}

	var tracer trace.Tracer
	if cfg.TracerProvider != nil {
		tracer = cfg.TracerProvider.Tracer(telemetry.InstrumentationName)
	}

	presence := cfg.Presence
	ownsPresence := false
	if presence == nil {
		presence = NewPresenceHub(PresenceConfig{
			Bus:       cfg.Bus,
			BusLookup: cfg.BusLookup,
			Clock:     clk,
			Logger:    logger,
		})
		ownsPresence = true
	}

	replayStore := cfg.ReplayStore
	if replayStore == nil && cfg.DeviceEvents != nil {
		if rs, ok := cfg.DeviceEvents.(DeviceEventReplayStore); ok {
			replayStore = rs
		}
	}

	return &Handler{
		deviceEvents:            cfg.DeviceEvents,
		replayStore:             replayStore,
		db:                      cfg.DB,
		bots:                    cfg.Bots,
		conversations:           cfg.Conversations,
		botTenantLookup:         cfg.BotTenantLookup,
		bus:                     cfg.Bus,
		busLookup:               cfg.BusLookup,
		presence:                presence,
		ownsPresence:            ownsPresence,
		enforcer:                cfg.Enforcer,
		skipHandlerEnforce:      cfg.SkipHandlerEnforce,
		accountLookup:           cfg.AccountLookup,
		auditor:                 cfg.Auditor,
		clock:                   clk,
		logger:                  logger,
		tracer:                  tracer,
		connectionsGauge:        cfg.ConnectionsGauge,
		sessionsActive:          cfg.SessionsActive,
		sessionsDuration:        cfg.SessionsDuration,
		runtimeErrors:           cfg.RuntimeErrors,
		replica:                 replica,
		sendQueueSize:           sendQueue,
		maxFrameBytes:           maxFrame,
		writeTimeout:            writeTimeout,
		closeGrace:              closeGrace,
		pingInterval:            pingInterval,
		maxSubscriptionsPerConn: maxSubs,
		maxReplayScanPages:      maxPages,
		conns:                   make(map[uint64]*clientConn),
		accountHubs:             make(map[string]*accountBusHub),
	}
}

// Presence returns the handler's PresenceHub for `bot.presence` and
// `computer.state` fan-out.
func (h *Handler) Presence() *PresenceHub {
	if h == nil {
		return nil
	}
	return h.presence
}

// ActiveConnections returns the current number of open event stream WebSockets.
func (h *Handler) ActiveConnections() int64 {
	if h == nil {
		return 0
	}
	return h.activeConns.Load()
}

func (h *Handler) resolveBus() ports.Bus {
	if h.bus != nil {
		return h.bus
	}
	if h.busLookup != nil {
		return h.busLookup()
	}
	return nil
}

// Close refuses new event stream upgrades, gracefully disconnects every active
// client, and releases all ports.Bus subscriptions. Safe to call repeatedly.
func (h *Handler) Close() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	conns := make([]*clientConn, 0, len(h.conns))
	for _, c := range h.conns {
		conns = append(conns, c)
	}
	hubs := make([]*accountBusHub, 0, len(h.accountHubs))
	for _, hub := range h.accountHubs {
		hubs = append(hubs, hub)
	}
	h.accountHubs = make(map[string]*accountBusHub)
	h.mu.Unlock()

	for _, c := range conns {
		c.closeGoingAway("server_shutdown")
	}
	for _, hub := range hubs {
		hub.stop()
	}
	if h.ownsPresence && h.presence != nil {
		_ = h.presence.Close()
	}
	h.recordConnectionsGauge(context.Background())
	return nil
}

// OpenEventStream implements `GET /api/v1/events` (OpenAPI `openEventStream`).
func (h *Handler) OpenEventStream(w http.ResponseWriter, r *http.Request, params gen.OpenEventStreamParams) {
	ctx := r.Context()
	if h.tracer != nil {
		var span trace.Span
		ctx, span = h.tracer.Start(ctx, "events.open_stream")
		defer span.End()
	}

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		httpx.ErrorContext(w, ctx, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, errors.New("only GET is allowed"))
		return
	}

	principal, acctID, ok := h.authorizeHandshake(w, r, ctx)
	if !ok {
		return
	}
	acctCtx := ports.WithAccount(ctx, acctID)

	// Validate optional initial subscription query parameters before upgrade so
	// cross-tenant bot_id/conversation_id returns HTTP 404 + audit refusal and
	// invalid cursors return HTTP 422.
	initBotID := trimOptPtr(params.BotId)
	initConvID := trimOptPtr(params.ConversationId)
	initSinceRaw := trimOptPtr(params.Since)
	initCursor, err := ParseSinceString(initSinceRaw)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, acctID, initBotID, "", "invalid_since")
		httpx.FromError(w, r, &httpx.FieldError{Field: "/query/since", Message: "since must be a non-negative integer or <device_id>:<seq> cursor"})
		return
	}

	var initComputerID string
	if initBotID != "" || initConvID != "" {
		compID, status, code, msg := h.authorizeSubscriptionScope(acctCtx, principal, acctID, initBotID, initConvID)
		if status != 0 {
			h.writeHandshakeRefusal(w, r, ctx, principal, acctID, initBotID, initConvID, status, code, msg)
			return
		}
		initComputerID = compID
	}

	// Plain HTTP probes without WebSocket upgrade headers receive 400 Problem
	// JSON after authn, Casbin, and cross-tenant checks.
	if !isWebSocketUpgradeRequest(r) {
		h.logEvent(ctx, slog.LevelInfo, acctID, initBotID, "", "upgrade_required")
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("WebSocket upgrade headers required for /api/v1/events"))
		return
	}

	if h.isClosed() {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("event stream service is shutting down"))
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{Subprotocol},
		InsecureSkipVerify: true,
	})
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, acctID, initBotID, "", "upgrade_failed")
		return
	}
	ws.SetReadLimit(h.maxFrameBytes)

	connCtx, cancelConn := context.WithCancel(context.Background())
	conn := &clientConn{
		id:           h.nextConnID.Add(1),
		h:            h,
		ws:           ws,
		principal:    principal,
		accountID:    acctID,
		endpointKind: classifyEventEndpointKind(r),
		connectedAt:  h.clock.Now().UTC(),
		ctx:          connCtx,
		cancel:       cancelConn,
		sendCh:       make(chan outboundFrame, h.sendQueueSize),
		evictCh:      make(chan struct{}),
		subs:         make(map[string]*streamSub),
	}

	if err := h.registerConn(conn); err != nil {
		cancelConn()
		if errors.Is(err, errHandlerClosed) {
			_ = ws.Close(websocket.StatusGoingAway, "server_shutdown")
		} else {
			_ = ws.Close(websocket.StatusInternalError, "event_bus_unavailable")
		}
		return
	}
	defer func() {
		h.unregisterConn(conn)
		cancelConn()
	}()

	h.logEvent(ctx, slog.LevelInfo, acctID, initBotID, "", "connected")

	// Start writer loop before activating any initial subscription so replay
	// frames drain concurrently with WebSocket writes.
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		conn.writeLoop()
	}()

	// Cancel connection promptly if the underlying HTTP request context cancels.
	stopReqWatch := make(chan struct{})
	go func() {
		select {
		case <-r.Context().Done():
			conn.closeGoingAway("request_canceled")
		case <-conn.ctx.Done():
		case <-stopReqWatch:
		}
	}()
	defer close(stopReqWatch)

	if initBotID != "" || initConvID != "" {
		conn.activateSubscription(StreamKey("", initBotID, initConvID), initBotID, initConvID, initComputerID, initCursor)
	}

	conn.readLoop()
	cancelConn()
	<-writeDone
	h.logEvent(context.WithoutCancel(ctx), slog.LevelInfo, acctID, initBotID, "", "disconnected")
}

func (h *Handler) authorizeHandshake(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
) (enforcer.Principal, string, bool) {
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	acctID := ""
	if hasPrincipal {
		acctID = strings.TrimSpace(principal.AccountID)
	}
	if acctID == "" {
		if acct, ok := ports.AccountFromContext(ctx); ok {
			acctID = strings.TrimSpace(acct)
			if hasPrincipal {
				principal.AccountID = acctID
			}
		}
	}
	if acctID == "" || (!hasPrincipal && h.enforcer != nil) {
		h.logEvent(ctx, slog.LevelWarn, "", "", "", "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return enforcer.Principal{}, "", false
	}

	// Cross-tenant isolation check when Handler is called directly without
	// enforcer.Middleware in front (or via X-Hugo-Account / account_id query).
	if targetAcct, hasTarget := targetAccountFromRequest(r); hasTarget && !h.sameTenant(ctx, principal, acctID, targetAcct) {
		platformAllowed := false
		if h.enforcer != nil && hasPrincipal {
			allowed, err := h.enforcer.Enforce(ctx, principal.Subject, enforcer.PlatformDomain, authzObjEvent, authzActRead)
			if err != nil {
				h.logEvent(ctx, slog.LevelError, acctID, "", "", "authz_error")
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
				return enforcer.Principal{}, "", false
			}
			platformAllowed = allowed
		}
		if !platformAllowed {
			h.logEvent(ctx, slog.LevelInfo, acctID, "", "", "cross_tenant_not_found")
			enforcer.RejectCrossTenant(w, r, principal, authzObjEvent, authzActRead, h.auditor, h.enforcer, h.logger)
			return enforcer.Principal{}, "", false
		}
	}

	if h.enforcer != nil && !h.skipHandlerEnforce {
		allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), authzObjEvent, authzActRead)
		if err != nil {
			h.logEvent(ctx, slog.LevelError, acctID, "", "", "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return enforcer.Principal{}, "", false
		}
		if !allowed {
			h.recordRefusalAudit(ctx, principal, acctID, authzObjEvent, authzActRead, "openEventStream", "forbidden", http.StatusForbidden)
			h.logEvent(ctx, slog.LevelInfo, acctID, "", "", "forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return enforcer.Principal{}, "", false
		}
	}

	return principal, acctID, true
}

func (h *Handler) writeHandshakeRefusal(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	principal enforcer.Principal,
	acctID string,
	botID string,
	convID string,
	status int,
	code string,
	msg string,
) {
	obj := authzObjEvent
	if convID != "" {
		obj = authzObjConversation
	} else if botID != "" {
		obj = authzObjBot
	}
	if status == http.StatusNotFound {
		h.logEvent(ctx, slog.LevelInfo, acctID, "", "", "cross_tenant_not_found")
		enforcer.RejectCrossTenant(w, r, principal, obj, authzActRead, h.auditor, h.enforcer, h.logger)
		return
	}
	if status == http.StatusForbidden {
		h.recordRefusalAudit(ctx, principal, acctID, obj, authzActRead, "openEventStream", "forbidden", http.StatusForbidden)
		h.logEvent(ctx, slog.LevelInfo, acctID, "", "", "forbidden")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return
	}
	httpx.ErrorContext(w, ctx, status, code, errors.New(msg))
}

// authorizeSubscriptionScope validates Casbin permissions and tenant ownership
// for a single subscription scope (bot_id and/or conversation_id).
// Returns (computerID, httpStatus, errorCode, message); httpStatus == 0 means allowed.
func (h *Handler) authorizeSubscriptionScope(
	acctCtx context.Context,
	principal enforcer.Principal,
	acctID string,
	botID string,
	convID string,
) (string, int, string, string) {
	// Per-subscription Casbin evaluation (no role checks in code).
	if h.enforcer != nil && strings.TrimSpace(principal.Subject) != "" {
		dom := enforcer.DomainForAccount(acctID)
		checks := []string{authzObjEvent}
		if botID != "" {
			checks = append(checks, authzObjBot)
		}
		if convID != "" {
			checks = append(checks, authzObjConversation)
		}
		for _, obj := range checks {
			allowed, err := h.enforcer.Enforce(acctCtx, principal.Subject, dom, obj, authzActRead)
			if err != nil {
				return "", http.StatusInternalServerError, ErrCodeInternal, "authorization error"
			}
			if !allowed {
				return "", http.StatusForbidden, ErrCodeForbidden, "forbidden"
			}
		}
	}

	var (
		computerID  string
		resolvedBot = botID
	)

	if botID != "" {
		if h.bots != nil {
			bot, err := h.bots.Get(acctCtx, botID)
			if err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					return "", http.StatusNotFound, ErrCodeNotFound, "resource not found"
				}
				return "", http.StatusInternalServerError, ErrCodeInternal, "failed to verify bot subscription"
			}
			if bot.ComputerID != nil {
				computerID = strings.TrimSpace(*bot.ComputerID)
			}
		} else if h.botTenantLookup != nil {
			ownerAcct, exists, err := h.botTenantLookup(acctCtx, botID)
			if err != nil {
				return "", http.StatusInternalServerError, ErrCodeInternal, "failed to verify bot subscription"
			}
			if !exists || strings.TrimSpace(ownerAcct) != acctID {
				return "", http.StatusNotFound, ErrCodeNotFound, "resource not found"
			}
		}
	}

	if convID != "" {
		if h.conversations != nil {
			conv, err := h.conversations.Get(acctCtx, convID)
			if err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					return "", http.StatusNotFound, ErrCodeNotFound, "resource not found"
				}
				return "", http.StatusInternalServerError, ErrCodeInternal, "failed to verify conversation subscription"
			}
			if botID != "" && conv.BotID != nil && strings.TrimSpace(*conv.BotID) != "" && strings.TrimSpace(*conv.BotID) != botID {
				return "", http.StatusNotFound, ErrCodeNotFound, "resource not found"
			}
			if resolvedBot == "" && conv.BotID != nil {
				resolvedBot = strings.TrimSpace(*conv.BotID)
			}
		}
	}

	if computerID == "" && resolvedBot != "" && h.bots != nil {
		if bot, err := h.bots.Get(acctCtx, resolvedBot); err == nil && bot.ComputerID != nil {
			computerID = strings.TrimSpace(*bot.ComputerID)
		}
	}

	return computerID, 0, "", ""
}

func (h *Handler) recordRefusalAudit(
	ctx context.Context,
	principal enforcer.Principal,
	acctID string,
	obj string,
	act string,
	op string,
	reason string,
	status int,
) {
	if h.auditor == nil || acctID == "" {
		return
	}
	actor := strings.TrimSpace(principal.Subject)
	if actor == "" || strings.Contains(actor, "@") {
		actor = "user:redacted"
	}
	// Target carries ONLY the generic object class (never a tenant or bot name).
	target := strings.TrimSpace(obj)
	if target == "" {
		target = authzObjEvent
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: acctID,
		Actor:     actor,
		Obj:       target,
		Act:       act,
		Operation: op,
		Target:    target,
		Outcome:   "deny",
		Reason:    reason,
		Status:    status,
	})
}

func (h *Handler) sameTenant(ctx context.Context, principal enforcer.Principal, acctID, targetRaw string) bool {
	target := strings.TrimSpace(targetRaw)
	if target == "" {
		return true
	}
	if strings.HasPrefix(target, enforcer.AccountDomainPrefix) {
		target = strings.TrimSpace(strings.TrimPrefix(target, enforcer.AccountDomainPrefix))
	}
	if acctID != "" && strings.EqualFold(target, acctID) {
		return true
	}
	if principal.AccountSlug != "" && strings.EqualFold(target, principal.AccountSlug) {
		return true
	}
	if h.accountLookup != nil {
		if resolvedID, resolvedSlug, ok := h.accountLookup.ResolveAccountID(ctx, target); ok {
			if acctID != "" && strings.EqualFold(resolvedID, acctID) {
				return true
			}
			if principal.AccountSlug != "" && resolvedSlug != "" && strings.EqualFold(resolvedSlug, principal.AccountSlug) {
				return true
			}
		}
	}
	return false
}

func (h *Handler) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

func (h *Handler) registerConn(conn *clientConn) error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return errHandlerClosed
	}
	h.conns[conn.id] = conn
	hub := h.accountHubs[conn.accountID]
	if hub == nil {
		hub = newAccountBusHub(h, conn.accountID)
		h.accountHubs[conn.accountID] = hub
	}
	hub.addConn(conn)
	h.mu.Unlock()

	// Every caller waits until the account bus subscription is established
	// before returning and starting replay, eliminating the startup race window
	// and recovering cleanly on transient bus subscribe failures.
	if err := hub.ensureStarted(); err != nil {
		h.logEvent(context.Background(), slog.LevelWarn, conn.accountID, "", "", "bus_subscribe_error")
		h.detachFailedConn(conn, hub)
		return err
	}

	if h.isClosed() {
		h.detachFailedConn(conn, hub)
		hub.stop()
		return errHandlerClosed
	}

	h.activeConns.Add(1)
	h.recordConnectionsGauge(context.Background())
	epKind := conn.endpointKind
	if epKind == "" {
		epKind = "web"
	}
	h.sessionsActive.Add(context.Background(), 1, attribute.String("endpoint_kind", epKind))
	return nil
}

func (h *Handler) detachFailedConn(conn *clientConn, hub *accountBusHub) {
	var hubToStop *accountBusHub

	h.mu.Lock()
	delete(h.conns, conn.id)
	if cur := h.accountHubs[conn.accountID]; cur == hub {
		if hub.removeConn(conn.id) == 0 {
			delete(h.accountHubs, conn.accountID)
			hubToStop = hub
		}
	} else {
		hub.removeConn(conn.id)
	}
	h.mu.Unlock()

	if hubToStop != nil {
		hubToStop.stop()
	}
}

func (h *Handler) unregisterConn(conn *clientConn) {
	var hubToStop *accountBusHub

	h.mu.Lock()
	if _, existed := h.conns[conn.id]; !existed {
		h.mu.Unlock()
		return
	}
	delete(h.conns, conn.id)
	if hub := h.accountHubs[conn.accountID]; hub != nil {
		if hub.removeConn(conn.id) == 0 {
			delete(h.accountHubs, conn.accountID)
			hubToStop = hub
		}
	}
	h.mu.Unlock()

	if hubToStop != nil {
		hubToStop.stop()
	}

	h.activeConns.Add(-1)
	h.recordConnectionsGauge(context.Background())
	epKind := conn.endpointKind
	if epKind == "" {
		epKind = "web"
	}
	h.sessionsActive.Add(context.Background(), -1, attribute.String("endpoint_kind", epKind))
	outcome := "normal"
	if conn.evicted.Load() {
		outcome = "evicted"
	}
	durSec := 0.0
	if !conn.connectedAt.IsZero() {
		durSec = h.clock.Now().UTC().Sub(conn.connectedAt).Seconds()
		if durSec < 0 {
			durSec = 0
		}
	}
	h.sessionsDuration.Record(context.Background(), durSec,
		attribute.String("endpoint_kind", epKind),
		attribute.String("outcome", outcome),
	)
}

func classifyEventEndpointKind(r *http.Request) string {
	if r == nil {
		return "web"
	}
	plat := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Hugo-Platform")))
	switch plat {
	case "ios", "android", "mobile":
		return "mobile"
	case "macos", "windows", "linux", "desktop":
		return "desktop"
	case "companion":
		return "companion"
	case "hugod":
		return "hugod"
	}
	return "web"
}

func (h *Handler) recordConnectionsGauge(ctx context.Context) {
	// Cardinality rule (OBSERVABILITY.md): ONLY low-cardinality replica
	// attribute; never account_id, user_id, bot_id, or any entity ID.
	h.connectionsGauge.Record(ctx, h.activeConns.Load(), attribute.String("replica", h.replica))
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	if h.tracer != nil && level >= slog.LevelError {
		if span := trace.SpanFromContext(ctx); span != nil {
			span.SetStatus(codes.Error, outcome)
		}
	}
	h.logger.LogAttrs(ctx, level, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

// --- Per-Account Bus Fan-Out Hub ---

type accountBusHub struct {
	h         *Handler
	accountID string

	mu    sync.RWMutex
	conns map[uint64]*clientConn

	lifeMu         sync.Mutex
	started        bool
	stopped        bool
	cancel         context.CancelFunc
	eventsSub      ports.Subscription
	presenceCancel func()
	wg             sync.WaitGroup
}

func newAccountBusHub(h *Handler, accountID string) *accountBusHub {
	return &accountBusHub{
		h:         h,
		accountID: accountID,
		conns:     make(map[uint64]*clientConn),
	}
}

func (a *accountBusHub) addConn(c *clientConn) {
	a.mu.Lock()
	a.conns[c.id] = c
	a.mu.Unlock()
}

func (a *accountBusHub) removeConn(id uint64) int {
	a.mu.Lock()
	delete(a.conns, id)
	remaining := len(a.conns)
	a.mu.Unlock()
	return remaining
}

func (a *accountBusHub) snapshotConns() []*clientConn {
	a.mu.RLock()
	out := make([]*clientConn, 0, len(a.conns))
	for _, c := range a.conns {
		out = append(out, c)
	}
	a.mu.RUnlock()
	return out
}

func (a *accountBusHub) ensureStarted() error {
	a.lifeMu.Lock()
	defer a.lifeMu.Unlock()
	if a.stopped {
		return errors.New("events: account hub stopped")
	}
	if a.started {
		return nil
	}

	runCtx, cancel := context.WithCancel(context.Background())

	var pCancel func()
	if a.h.presence != nil {
		pc, err := a.h.presence.SubscribeAccount(a.accountID, a.onPresenceDelivery)
		if err != nil {
			cancel()
			return err
		}
		pCancel = pc
	}

	var sub ports.Subscription
	if bus := a.h.resolveBus(); bus != nil {
		topic := ingest.AccountEventsTopic(a.accountID)
		s, err := bus.Subscribe(runCtx, topic)
		if err != nil {
			if pCancel != nil {
				pCancel()
			}
			cancel()
			return fmt.Errorf("events: subscribe %s: %w", topic, err)
		}
		sub = s
	}

	a.cancel = cancel
	a.presenceCancel = pCancel
	a.eventsSub = sub
	a.started = true
	if sub != nil {
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			a.readAccountEvents(runCtx, sub)
		}()
	}

	return nil
}

func (a *accountBusHub) stop() {
	a.lifeMu.Lock()
	if a.stopped {
		a.lifeMu.Unlock()
		return
	}
	a.stopped = true
	cancel := a.cancel
	sub := a.eventsSub
	pCancel := a.presenceCancel
	a.cancel = nil
	a.eventsSub = nil
	a.presenceCancel = nil
	a.lifeMu.Unlock()

	if pCancel != nil {
		pCancel()
	}
	if cancel != nil {
		cancel()
	}
	if sub != nil {
		_ = sub.Unsubscribe()
	}
	a.wg.Wait()
}

func (a *accountBusHub) readAccountEvents(ctx context.Context, sub ports.Subscription) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-sub.Messages():
			if !ok {
				return
			}
			a.onAccountBusPayload(msg.Payload)
		}
	}
}

func (a *accountBusHub) onAccountBusPayload(payload []byte) {
	ev, ok := decodeLiveEnvelope(payload, a.accountID, a.h.clock.Now().UTC())
	if !ok {
		return
	}
	for _, conn := range a.snapshotConns() {
		conn.deliverLive(ev)
	}
}

func (a *accountBusHub) onPresenceDelivery(d PresenceDelivery) {
	if d.AccountID != a.accountID {
		return
	}
	ev := liveEvent{
		envelope:   d.Envelope,
		rawJSON:    d.RawJSON,
		computerID: d.ComputerID,
		ephemeral:  true,
	}
	for _, conn := range a.snapshotConns() {
		conn.deliverLive(ev)
	}
}

// --- Client WebSocket Connection ---

type durableCursorUpdate struct {
	sub      *streamSub
	deviceID string
	seq      int64
}

// ephemeralWriteState tracks the WebSocket flush lifecycle of an accepted
// PresenceHub delivery so that if the matching authoritative durable copy
// subsequently arrives on `events.<account_id>`, durable cursor advancement
// attaches to the already-queued (or already-flushed) PresenceHub frame
// without writing a duplicate WebSocket frame or advancing writtenPerDevice
// before the frame actually flushes to the socket.
type ephemeralWriteState struct {
	mu      sync.Mutex // leaf lock: never acquires any other mutex while held
	flushed bool
	failed  bool
	updates []durableCursorUpdate
}

func (st *ephemeralWriteState) attachDurableUpdate(sub *streamSub, deviceID string, seq int64) {
	if st == nil || sub == nil || seq <= 0 {
		return
	}
	st.mu.Lock()
	if st.failed {
		st.mu.Unlock()
		return
	}
	if st.flushed {
		st.mu.Unlock()
		sub.advanceWritten(deviceID, seq)
		return
	}
	st.updates = append(st.updates, durableCursorUpdate{
		sub:      sub,
		deviceID: deviceID,
		seq:      seq,
	})
	st.mu.Unlock()
}

func (st *ephemeralWriteState) markFlushed() []durableCursorUpdate {
	if st == nil {
		return nil
	}
	st.mu.Lock()
	if st.failed || st.flushed {
		st.mu.Unlock()
		return nil
	}
	st.flushed = true
	updates := st.updates
	st.updates = nil
	st.mu.Unlock()
	return updates
}

func (st *ephemeralWriteState) markFailed() {
	if st == nil {
		return
	}
	st.mu.Lock()
	st.failed = true
	st.updates = nil
	st.mu.Unlock()
}

type outboundFrame struct {
	payload         []byte
	durableDeviceID string               // source device_id (only set when durableSeq > 0)
	durableSeq      int64                // > 0 only for persisted/sequenced durable device events advancing resumable cursor
	durableSubs     []*streamSub         // subscriptions whose written cursor advances once this frame is written
	ephemeralState  *ephemeralWriteState // non-nil for PresenceHub deliveries so late durable echoes can attach cursor updates
}

type seqKey struct {
	deviceID string
	seq      int64
}

type liveEvent struct {
	envelope   gen.EventEnvelope
	rawJSON    []byte
	computerID string
	ephemeral  bool
}

type subCursorSnapshot struct {
	hasComposite bool
	scalarFloor  int64
	perDevice    map[string]int64
}

func (st subCursorSnapshot) effective(deviceID string) int64 {
	if seq, ok := st.perDevice[deviceID]; ok {
		return seq
	}
	return st.scalarFloor
}

type streamSub struct {
	streamKey      string
	botID          string
	conversationID string
	computerID     string
	since          SinceCursor

	mu            sync.Mutex
	replaying     bool
	cancelled     bool
	liveBuffer    []liveEvent
	seenSeq       map[seqKey]struct{}
	ephemeralRing [][32]byte
	ephemeralSeen map[[32]byte]*ephemeralWriteState
	cursor        int64

	// Per-subscription durable written cursor state (leaf lock: never acquires
	// any other mutex while held).
	cursorMu         sync.Mutex
	hasComposite     bool
	scalarFloor      int64
	writtenPerDevice map[string]int64
}

func newStreamSub(streamKey, botID, convID, computerID string, since SinceCursor) *streamSub {
	perDev := since.deviceMap()
	written := make(map[string]int64, len(perDev))
	for dev, seq := range perDev {
		written[dev] = seq
	}
	hasComposite := len(perDev) > 0
	return &streamSub{
		streamKey:        streamKey,
		botID:            botID,
		conversationID:   convID,
		computerID:       computerID,
		since:            since,
		replaying:        true,
		seenSeq:          make(map[seqKey]struct{}),
		ephemeralSeen:    make(map[[32]byte]*ephemeralWriteState),
		cursor:           since.maxSeq(),
		hasComposite:     hasComposite,
		scalarFloor:      since.fallbackSeq(),
		writtenPerDevice: written,
	}
}

func (s *streamSub) noteDevice(deviceID string) {
	if deviceID == "" {
		return
	}
	s.cursorMu.Lock()
	if _, ok := s.writtenPerDevice[deviceID]; !ok {
		s.writtenPerDevice[deviceID] = s.scalarFloor
	}
	s.cursorMu.Unlock()
}

func (s *streamSub) advanceWritten(deviceID string, seq int64) {
	if seq <= 0 {
		return
	}
	s.cursorMu.Lock()
	defer s.cursorMu.Unlock()
	if deviceID == "" {
		if seq > s.scalarFloor {
			s.scalarFloor = seq
		}
		return
	}
	cur, ok := s.writtenPerDevice[deviceID]
	if !ok {
		cur = s.scalarFloor
	}
	if seq > cur {
		s.writtenPerDevice[deviceID] = seq
	}
}

func (s *streamSub) snapshotCursor() subCursorSnapshot {
	s.cursorMu.Lock()
	defer s.cursorMu.Unlock()
	cp := make(map[string]int64, len(s.writtenPerDevice))
	for dev, seq := range s.writtenPerDevice {
		cp[dev] = seq
	}
	return subCursorSnapshot{
		hasComposite: s.hasComposite,
		scalarFloor:  s.scalarFloor,
		perDevice:    cp,
	}
}

func (s *streamSub) matches(env gen.EventEnvelope, computerID string) bool {
	if s.conversationID != "" {
		convID := env.ConversationID
		if convID == "" && env.Type == string(gen.EventTypeMessageCreated) {
			convID = extractJSONField(env.Data, "conversation_id")
		}
		if convID != s.conversationID {
			return false
		}
		if s.botID != "" && env.BotID != "" && env.BotID != s.botID {
			return false
		}
		return true
	}
	if s.botID != "" {
		if env.BotID == s.botID {
			return true
		}
		if env.Type == string(gen.EventTypeBotPresence) && extractJSONField(env.Data, "bot_id") == s.botID {
			return true
		}
		if s.computerID != "" && computerID != "" && computerID == s.computerID {
			return true
		}
		return false
	}
	// Account-wide subscription matches all events for the caller's tenant.
	return true
}

func (s *streamSub) recordEphemeralLocked(sig [32]byte, state *ephemeralWriteState) (*ephemeralWriteState, bool) {
	if existing, dup := s.ephemeralSeen[sig]; dup {
		return existing, false
	}
	if len(s.ephemeralRing) >= ephemeralDedupCap {
		oldest := s.ephemeralRing[0]
		delete(s.ephemeralSeen, oldest)
		s.ephemeralRing = s.ephemeralRing[1:]
	}
	s.ephemeralRing = append(s.ephemeralRing, sig)
	s.ephemeralSeen[sig] = state
	return state, true
}

type liveAcceptResult struct {
	sendFrame       bool
	durableSeq      int64
	cursorOnlyState *ephemeralWriteState
}

func (s *streamSub) acceptLiveLocked(ev liveEvent, ephState *ephemeralWriteState) liveAcceptResult {
	sig := eventSignature(ev.envelope)

	if ev.ephemeral {
		// Ephemeral PresenceHub deliveries (`bot.presence`, `computer.state`)
		// include producers like tunnelhub.Hub and lifecycle.Manager that stamp
		// process-local in-memory eventSeq counters alongside DeviceID without
		// persisting to device_events. Keep them strictly isolated from durable
		// device_events cursors: never gate on `since`, never insert into
		// `seenSeq`, and never advance `writtenPerDevice`. Deduplicate strictly
		// by full envelope content signature so duplicate ephemeral deliveries
		// or dual-topic echoes of a committed envelope are still suppressed
		// without colliding with durable (device_id, seq) events.
		if _, inserted := s.recordEphemeralLocked(sig, ephState); !inserted {
			return liveAcceptResult{}
		}
		return liveAcceptResult{sendFrame: true}
	}

	if ev.envelope.Seq > 0 {
		if !s.since.allows(ev.envelope.DeviceID, ev.envelope.Seq) {
			return liveAcceptResult{}
		}
		key := seqKey{deviceID: ev.envelope.DeviceID, seq: ev.envelope.Seq}
		if _, dup := s.seenSeq[key]; dup {
			return liveAcceptResult{}
		}
		s.seenSeq[key] = struct{}{}
		if ev.envelope.Seq > s.cursor {
			s.cursor = ev.envelope.Seq
		}
		prevState, inserted := s.recordEphemeralLocked(sig, nil)
		if !inserted {
			// The identical payload was already accepted via PresenceHub on
			// this subscription. Suppress the duplicate WebSocket frame, but
			// return the prior PresenceHub delivery's write state so durable
			// cursor tracking (noteDevice + flush-ordered advanceWritten) still
			// runs without skipping this device on slow_consumer eviction.
			if prevState != nil {
				return liveAcceptResult{
					durableSeq:      ev.envelope.Seq,
					cursorOnlyState: prevState,
				}
			}
			return liveAcceptResult{}
		}
		return liveAcceptResult{sendFrame: true, durableSeq: ev.envelope.Seq}
	}

	// Durable-topic cloud-generated unsequenced event (e.g. run.interrupted, seq == 0).
	if _, inserted := s.recordEphemeralLocked(sig, nil); !inserted {
		return liveAcceptResult{}
	}
	return liveAcceptResult{sendFrame: true}
}

type clientConn struct {
	id           uint64
	h            *Handler
	ws           *websocket.Conn
	principal    enforcer.Principal
	accountID    string
	endpointKind string
	connectedAt  time.Time

	ctx    context.Context
	cancel context.CancelFunc

	sendCh    chan outboundFrame
	evictOnce sync.Once
	evictCh   chan struct{}
	evicted   atomic.Bool

	subsMu sync.RWMutex
	subs   map[string]*streamSub
}

func (c *clientConn) enqueue(frame outboundFrame) bool {
	if c.evicted.Load() || c.ctx.Err() != nil {
		frame.ephemeralState.markFailed()
		return false
	}
	if frame.durableSeq > 0 && frame.durableDeviceID != "" {
		for _, sub := range frame.durableSubs {
			sub.noteDevice(frame.durableDeviceID)
		}
	}
	select {
	case c.sendCh <- frame:
		return true
	default:
		frame.ephemeralState.markFailed()
		c.triggerSlowConsumer()
		return false
	}
}

func (c *clientConn) enqueueBlocking(frame outboundFrame) bool {
	if c.evicted.Load() || c.ctx.Err() != nil {
		frame.ephemeralState.markFailed()
		return false
	}
	if frame.durableSeq > 0 && frame.durableDeviceID != "" {
		for _, sub := range frame.durableSubs {
			sub.noteDevice(frame.durableDeviceID)
		}
	}
	select {
	case c.sendCh <- frame:
		return true
	default:
	}

	timer := time.NewTimer(c.h.writeTimeout)
	defer timer.Stop()

	select {
	case c.sendCh <- frame:
		return true
	case <-c.evictCh:
		frame.ephemeralState.markFailed()
		return false
	case <-c.ctx.Done():
		frame.ephemeralState.markFailed()
		return false
	case <-timer.C:
		frame.ephemeralState.markFailed()
		c.triggerSlowConsumer()
		return false
	}
}

func (c *clientConn) enqueueJSON(v any) bool {
	raw, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return c.enqueue(outboundFrame{payload: raw})
}

func (c *clientConn) enqueueJSONBlocking(v any) bool {
	raw, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return c.enqueueBlocking(outboundFrame{payload: raw})
}

func (c *clientConn) triggerSlowConsumer() {
	c.evictOnce.Do(func() {
		c.evicted.Store(true)
		close(c.evictCh)
		c.h.logEvent(context.Background(), slog.LevelWarn, c.accountID, "", "", "slow_consumer_evicted")
	})
}

func (c *clientConn) closeGoingAway(reason string) {
	c.cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = c.ws.Close(websocket.StatusGoingAway, reason)
	}()
	select {
	case <-done:
	case <-time.After(c.h.closeGrace):
		_ = c.ws.CloseNow()
		<-done
	}
}

func (c *clientConn) snapshotResumeCursor() CursorValue {
	c.subsMu.RLock()
	subs := make([]*streamSub, 0, len(c.subs))
	for _, sub := range c.subs {
		subs = append(subs, sub)
	}
	c.subsMu.RUnlock()

	if len(subs) == 0 {
		return CursorValue{Scalar: 0}
	}

	snaps := make([]subCursorSnapshot, len(subs))
	allDevs := make(map[string]struct{})
	anyComposite := false
	minFloor := int64(0)
	for i, sub := range subs {
		st := sub.snapshotCursor()
		snaps[i] = st
		if st.hasComposite {
			anyComposite = true
		}
		if i == 0 || st.scalarFloor < minFloor {
			minFloor = st.scalarFloor
		}
		for dev := range st.perDevice {
			allDevs[dev] = struct{}{}
		}
	}

	if len(allDevs) == 0 {
		return CursorValue{Scalar: minFloor}
	}

	aggPerDevice := make(map[string]int64, len(allDevs))
	allEqualFloor := true
	for dev := range allDevs {
		minDev := snaps[0].effective(dev)
		for _, st := range snaps[1:] {
			if v := st.effective(dev); v < minDev {
				minDev = v
			}
		}
		aggPerDevice[dev] = minDev
		if minDev != minFloor {
			allEqualFloor = false
		}
	}

	if !anyComposite && allEqualFloor {
		return CursorValue{Scalar: minFloor}
	}

	if len(aggPerDevice) == 1 && !anyComposite && len(subs) == 1 {
		for _, seq := range aggPerDevice {
			if seq < minFloor {
				seq = minFloor
			}
			return CursorValue{Scalar: seq}
		}
	}

	return CursorValue{Composite: formatCompositeCursor(minFloor, aggPerDevice)}
}

func (c *clientConn) writeLoop() {
	var pingCh <-chan time.Time
	var pingTicker *time.Ticker
	if c.h.pingInterval > 0 {
		pingTicker = time.NewTicker(c.h.pingInterval)
		defer pingTicker.Stop()
		pingCh = pingTicker.C
	}

	for {
		// Prioritize slow-consumer eviction before draining any additional
		// regular frames so the reported cursor matches the exact last durable
		// sequence written to the socket.
		select {
		case <-c.evictCh:
			c.finishSlowConsumerEviction()
			return
		default:
		}

		select {
		case <-c.evictCh:
			c.finishSlowConsumerEviction()
			return
		case <-c.ctx.Done():
			return
		case frame := <-c.sendCh:
			if c.evicted.Load() {
				frame.ephemeralState.markFailed()
				c.finishSlowConsumerEviction()
				return
			}
			wctx, cancel := context.WithTimeout(c.ctx, c.h.writeTimeout)
			err := c.ws.Write(wctx, websocket.MessageText, frame.payload)
			cancel()
			if err != nil {
				frame.ephemeralState.markFailed()
				if errors.Is(err, context.DeadlineExceeded) {
					c.triggerSlowConsumer()
					c.finishSlowConsumerEviction()
					return
				}
				c.cancel()
				return
			}
			if frame.durableSeq > 0 {
				for _, sub := range frame.durableSubs {
					sub.advanceWritten(frame.durableDeviceID, frame.durableSeq)
				}
			}
			if frame.ephemeralState != nil {
				for _, u := range frame.ephemeralState.markFlushed() {
					u.sub.advanceWritten(u.deviceID, u.seq)
				}
			}
		case <-pingCh:
			pctx, cancel := context.WithTimeout(c.ctx, c.h.writeTimeout)
			err := c.ws.Ping(pctx)
			cancel()
			if err != nil {
				c.cancel()
				return
			}
		}
	}
}

func (c *clientConn) finishSlowConsumerEviction() {
	cursor := c.snapshotResumeCursor()
	errFrame := ErrorFrame{
		Type:    "error",
		Code:    ErrCodeSlowConsumer,
		Message: "client too slow; reconnect with cursor",
		Cursor:  &cursor,
	}
	if raw, err := json.Marshal(errFrame); err == nil {
		wctx, cancel := context.WithTimeout(context.Background(), c.h.closeGrace)
		_ = c.ws.Write(wctx, websocket.MessageText, raw)
		cancel()
	}

	reason := fmt.Sprintf("slow_consumer:cursor=%s", cursor.String())
	if len(reason) > 120 {
		reason = reason[:120]
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = c.ws.Close(SlowConsumerCloseCode, reason)
	}()
	select {
	case <-done:
	case <-time.After(c.h.closeGrace):
		_ = c.ws.CloseNow()
		<-done
	}
	c.cancel()
}

func (c *clientConn) readLoop() {
	for {
		_, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		if c.evicted.Load() {
			return
		}
		c.handleControlFrame(data)
	}
}

func (c *clientConn) handleControlFrame(raw []byte) {
	var frame ControlFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		c.enqueueJSON(ErrorFrame{
			Type:    "error",
			Code:    ErrCodeInvalidRequest,
			Message: "malformed JSON control frame",
		})
		return
	}

	switch strings.ToLower(strings.TrimSpace(frame.Type)) {
	case "subscribe":
		c.handleSubscribe(frame)
	case "unsubscribe":
		c.handleUnsubscribe(frame)
	case "ping":
		c.enqueueJSON(PongFrame{Type: "pong"})
	case "pong":
		// Keepalive acknowledgement; no reply needed.
	default:
		c.enqueueJSON(ErrorFrame{
			Type:    "error",
			Code:    ErrCodeInvalidRequest,
			Message: "unsupported frame type",
		})
	}
}

func (c *clientConn) handleSubscribe(frame ControlFrame) {
	reqAcct := strings.TrimSpace(frame.AccountID)
	botID := strings.TrimSpace(frame.BotID)
	convID := strings.TrimSpace(frame.ConversationID)
	streamKey := StreamKey(reqAcct, botID, convID)

	since, err := ParseSinceRaw(frame.Since)
	if err != nil {
		c.enqueueJSON(ErrorFrame{
			Type:      "error",
			Code:      ErrCodeInvalidRequest,
			Message:   "since must be a non-negative integer or <device_id>:<seq> cursor",
			StreamKey: streamKey,
		})
		return
	}

	// Explicit cross-tenant account_id in subscribe frame -> not_found error
	// frame keeping the socket open, plus refusal audit omitting target name.
	if reqAcct != "" && !c.h.sameTenant(c.ctx, c.principal, c.accountID, reqAcct) {
		c.h.recordRefusalAudit(c.ctx, c.principal, c.accountID, authzObjEvent, authzActRead, "openEventStream.subscribe", "cross_tenant", http.StatusNotFound)
		c.h.logEvent(c.ctx, slog.LevelWarn, c.accountID, "", "", "subscribe_cross_tenant_not_found")
		c.enqueueJSON(ErrorFrame{
			Type:      "error",
			Code:      ErrCodeNotFound,
			Message:   "resource not found",
			StreamKey: streamKey,
		})
		return
	}

	acctCtx := ports.WithAccount(c.ctx, c.accountID)
	computerID, status, code, msg := c.h.authorizeSubscriptionScope(acctCtx, c.principal, c.accountID, botID, convID)
	if status != 0 {
		obj := authzObjEvent
		if convID != "" {
			obj = authzObjConversation
		} else if botID != "" {
			obj = authzObjBot
		}
		reason := "forbidden"
		if status == http.StatusNotFound {
			reason = "cross_tenant"
		}
		c.h.recordRefusalAudit(c.ctx, c.principal, c.accountID, obj, authzActRead, "openEventStream.subscribe", reason, status)
		c.h.logEvent(c.ctx, slog.LevelWarn, c.accountID, "", "", "subscribe_"+code)
		c.enqueueJSON(ErrorFrame{
			Type:      "error",
			Code:      code,
			Message:   msg,
			StreamKey: streamKey,
		})
		return
	}

	c.subsMu.RLock()
	_, replacing := c.subs[streamKey]
	count := len(c.subs)
	c.subsMu.RUnlock()
	if !replacing && count >= c.h.maxSubscriptionsPerConn {
		c.enqueueJSON(ErrorFrame{
			Type:      "error",
			Code:      ErrCodeInvalidRequest,
			Message:   "maximum subscriptions per connection reached",
			StreamKey: streamKey,
		})
		return
	}

	c.activateSubscription(streamKey, botID, convID, computerID, since)
}

func (c *clientConn) activateSubscription(streamKey, botID, convID, computerID string, since SinceCursor) {
	sub := newStreamSub(streamKey, botID, convID, computerID, since)

	// Register the subscription in `replaying` mode BEFORE querying
	// device_events so every live bus event published during replay is captured
	// into sub.liveBuffer and delivered gaplessly without duplicates.
	c.subsMu.Lock()
	if prev := c.subs[streamKey]; prev != nil {
		prev.mu.Lock()
		prev.cancelled = true
		prev.liveBuffer = nil
		prev.mu.Unlock()
	}
	c.subs[streamKey] = sub
	c.subsMu.Unlock()

	acctCtx := ports.WithAccount(c.ctx, c.accountID)
	replayed, err := c.h.collectReplayEvents(acctCtx, c.accountID, sub)
	if err != nil {
		if !c.evicted.Load() {
			c.removeSubIfMatch(streamKey, sub)
		}
		outcome := "replay_error"
		msg := "failed to replay events"
		if errors.Is(err, ErrReplayTruncated) {
			outcome = "replay_truncated"
			msg = "replay exceeded maximum scan window"
		}
		c.h.logEvent(c.ctx, slog.LevelError, c.accountID, botID, "", outcome)
		c.enqueueJSON(ErrorFrame{
			Type:      "error",
			Code:      ErrCodeInternal,
			Message:   msg,
			StreamKey: streamKey,
		})
		return
	}

	// Phase A (outside sub.mu): stream replayed rows with backpressure so large
	// histories never falsely evict healthy clients while live events continue
	// buffering without blocking the shared bus fan-out.
	replaySeen := make(map[seqKey]struct{}, len(replayed))
	replaySigs := make([][32]byte, 0, len(replayed))
	replayCursor := since.maxSeq()
	replayedCount := 0
	for _, ev := range replayed {
		if ev.envelope.Seq > 0 {
			key := seqKey{deviceID: ev.envelope.DeviceID, seq: ev.envelope.Seq}
			if _, dup := replaySeen[key]; dup {
				continue
			}
			replaySeen[key] = struct{}{}
			replaySigs = append(replaySigs, eventSignature(ev.envelope))
			if ev.envelope.Seq > replayCursor {
				replayCursor = ev.envelope.Seq
			}
		}
		frame := outboundFrame{payload: ev.rawJSON}
		if ev.envelope.Seq > 0 {
			frame.durableDeviceID = ev.envelope.DeviceID
			frame.durableSeq = ev.envelope.Seq
			frame.durableSubs = []*streamSub{sub}
		}
		if !c.enqueueBlocking(frame) {
			if !c.evicted.Load() {
				c.removeSubIfMatch(streamKey, sub)
			}
			sub.mu.Lock()
			sub.replaying = false
			sub.cancelled = true
			sub.liveBuffer = nil
			sub.mu.Unlock()
			return
		}
		replayedCount++
	}

	// Phase B: merge replay dedup state, drain any overlapping buffered live
	// events via backpressured writes (never holding sub.mu across channel
	// sends so shared bus fan-out never stalls), send the `subscribed` catch-up
	// frame, drain any tail live events arriving during the ack write, and flip
	// the subscription to live mode.
	sub.mu.Lock()
	if sub.cancelled {
		sub.mu.Unlock()
		return
	}
	for k := range replaySeen {
		sub.seenSeq[k] = struct{}{}
	}
	for _, sig := range replaySigs {
		sub.recordEphemeralLocked(sig, nil)
	}
	if replayCursor > sub.cursor {
		sub.cursor = replayCursor
	}

	type pendingCursorAttach struct {
		state    *ephemeralWriteState
		deviceID string
		seq      int64
	}

	drainBuffered := func() bool {
		for len(sub.liveBuffer) > 0 {
			rawBatch := sub.liveBuffer
			sub.liveBuffer = nil
			frames := make([]outboundFrame, 0, len(rawBatch))
			var cursorAttaches []pendingCursorAttach
			for _, live := range rawBatch {
				var ephState *ephemeralWriteState
				if live.ephemeral {
					ephState = &ephemeralWriteState{}
				}
				res := sub.acceptLiveLocked(live, ephState)
				if res.sendFrame {
					frame := outboundFrame{payload: live.rawJSON}
					if res.durableSeq > 0 {
						frame.durableDeviceID = live.envelope.DeviceID
						frame.durableSeq = res.durableSeq
						frame.durableSubs = []*streamSub{sub}
					} else if live.ephemeral {
						frame.ephemeralState = ephState
					}
					frames = append(frames, frame)
				} else if res.cursorOnlyState != nil {
					cursorAttaches = append(cursorAttaches, pendingCursorAttach{
						state:    res.cursorOnlyState,
						deviceID: live.envelope.DeviceID,
						seq:      res.durableSeq,
					})
				}
			}
			sub.mu.Unlock()
			for _, att := range cursorAttaches {
				sub.noteDevice(att.deviceID)
				att.state.attachDurableUpdate(sub, att.deviceID, att.seq)
			}
			for i, frame := range frames {
				if !c.enqueueBlocking(frame) {
					for _, rem := range frames[i+1:] {
						rem.ephemeralState.markFailed()
					}
					sub.mu.Lock()
					sub.replaying = false
					sub.cancelled = true
					sub.liveBuffer = nil
					sub.mu.Unlock()
					if !c.evicted.Load() {
						c.removeSubIfMatch(streamKey, sub)
					}
					return false
				}
			}
			sub.mu.Lock()
			if sub.cancelled {
				sub.mu.Unlock()
				return false
			}
		}
		return true
	}

	if !drainBuffered() {
		return
	}

	ack := SubscribedFrame{
		Type:           "subscribed",
		StreamKey:      streamKey,
		BotID:          botID,
		ConversationID: convID,
		Since:          since.Seq,
		Cursor:         sub.cursor,
		Replayed:       replayedCount,
	}
	sub.mu.Unlock()

	if !c.enqueueJSONBlocking(ack) {
		sub.mu.Lock()
		sub.replaying = false
		sub.cancelled = true
		sub.liveBuffer = nil
		sub.mu.Unlock()
		if !c.evicted.Load() {
			c.removeSubIfMatch(streamKey, sub)
		}
		return
	}

	sub.mu.Lock()
	if sub.cancelled {
		sub.mu.Unlock()
		return
	}
	if !drainBuffered() {
		return
	}
	sub.replaying = false
	sub.mu.Unlock()

	c.h.logEvent(c.ctx, slog.LevelInfo, c.accountID, botID, "", "subscribed")
}

func (c *clientConn) handleUnsubscribe(frame ControlFrame) {
	reqAcct := strings.TrimSpace(frame.AccountID)
	botID := strings.TrimSpace(frame.BotID)
	convID := strings.TrimSpace(frame.ConversationID)
	streamKey := StreamKey(reqAcct, botID, convID)

	c.subsMu.Lock()
	sub := c.subs[streamKey]
	if sub == nil && reqAcct != "" {
		// Fall back to canonical key without account prefix when account matches caller.
		altKey := StreamKey("", botID, convID)
		sub = c.subs[altKey]
		if sub != nil {
			streamKey = altKey
		}
	}
	if sub != nil {
		delete(c.subs, streamKey)
	}
	c.subsMu.Unlock()

	if sub != nil {
		sub.mu.Lock()
		sub.cancelled = true
		sub.liveBuffer = nil
		sub.mu.Unlock()
	}

	c.enqueueJSON(UnsubscribedFrame{
		Type:           "unsubscribed",
		StreamKey:      streamKey,
		BotID:          botID,
		ConversationID: convID,
	})
}

func (c *clientConn) removeSubIfMatch(streamKey string, target *streamSub) {
	c.subsMu.Lock()
	if c.subs[streamKey] == target {
		delete(c.subs, streamKey)
	}
	c.subsMu.Unlock()
}

func (c *clientConn) deliverLive(ev liveEvent) {
	if c.evicted.Load() || c.ctx.Err() != nil {
		return
	}
	if ev.envelope.AccountID != c.accountID {
		return
	}

	c.subsMu.RLock()
	if len(c.subs) == 0 {
		c.subsMu.RUnlock()
		return
	}
	subs := make([]*streamSub, 0, len(c.subs))
	for _, sub := range c.subs {
		subs = append(subs, sub)
	}
	c.subsMu.RUnlock()

	type pendingLiveAttach struct {
		sub   *streamSub
		state *ephemeralWriteState
		seq   int64
	}

	var (
		shouldSend      bool
		durableSeq      int64
		durableSubs     []*streamSub
		cursorAttaches  []pendingLiveAttach
		ephState        *ephemeralWriteState
		liveBufOverflow bool
	)
	if ev.ephemeral {
		ephState = &ephemeralWriteState{}
	}
	for _, sub := range subs {
		if !sub.matches(ev.envelope, ev.computerID) {
			continue
		}
		sub.mu.Lock()
		if sub.cancelled {
			sub.mu.Unlock()
			continue
		}
		if sub.replaying {
			maxBuf := max(c.h.sendQueueSize*4, 1024)
			if len(sub.liveBuffer) >= maxBuf {
				liveBufOverflow = true
				sub.mu.Unlock()
				continue
			}
			sub.liveBuffer = append(sub.liveBuffer, ev)
			sub.mu.Unlock()
			continue
		}
		res := sub.acceptLiveLocked(ev, ephState)
		sub.mu.Unlock()
		if res.sendFrame {
			shouldSend = true
			if res.durableSeq > 0 {
				if res.durableSeq > durableSeq {
					durableSeq = res.durableSeq
				}
				durableSubs = append(durableSubs, sub)
			}
		} else if res.cursorOnlyState != nil {
			cursorAttaches = append(cursorAttaches, pendingLiveAttach{
				sub:   sub,
				state: res.cursorOnlyState,
				seq:   res.durableSeq,
			})
		}
	}

	for _, att := range cursorAttaches {
		att.sub.noteDevice(ev.envelope.DeviceID)
		att.state.attachDurableUpdate(att.sub, ev.envelope.DeviceID, att.seq)
	}

	if liveBufOverflow {
		ephState.markFailed()
		if durableSeq > 0 && ev.envelope.DeviceID != "" {
			for _, sub := range durableSubs {
				sub.noteDevice(ev.envelope.DeviceID)
			}
		}
		c.triggerSlowConsumer()
		return
	}

	if shouldSend {
		frame := outboundFrame{payload: ev.rawJSON}
		if durableSeq > 0 {
			frame.durableDeviceID = ev.envelope.DeviceID
			frame.durableSeq = durableSeq
			frame.durableSubs = durableSubs
		} else if ev.ephemeral {
			frame.ephemeralState = ephState
		}
		c.enqueue(frame)
	}
}

// --- Replay Querying ---

func (h *Handler) collectReplayEvents(ctx context.Context, acctID string, sub *streamSub) ([]liveEvent, error) {
	if h.replayStore != nil {
		return h.collectReplayEventsFromStore(ctx, acctID, sub)
	}
	if h.db != nil {
		return h.collectReplayEventsSQL(ctx, acctID, sub)
	}
	if h.deviceEvents == nil {
		return nil, nil
	}
	return h.collectReplayEventsFallback(ctx, acctID, sub)
}

func (h *Handler) collectReplayEventsFromStore(ctx context.Context, acctID string, sub *streamSub) ([]liveEvent, error) {
	maxRows := h.maxReplayScanPages * ports.MaxPageLimit
	rows, hasMore, err := h.replayStore.ReplayDeviceEvents(ctx, sub.since, maxRows)
	if err != nil {
		return nil, err
	}
	if hasMore {
		return nil, fmt.Errorf("%w: replay store exceeded %d rows", ErrReplayTruncated, maxRows)
	}
	return filterAndSortReplayRows(rows, acctID, sub), nil
}

func (h *Handler) collectReplayEventsSQL(ctx context.Context, acctID string, sub *streamSub) ([]liveEvent, error) {
	var (
		matched   []liveEvent
		seen      = make(map[seqKey]struct{})
		hasCursor bool
		lastDev   string
		lastSeq   int64
	)

	sinceCond, sinceArgs := buildSinceSQL(sub.since)

	for pageNum := 0; pageNum < h.maxReplayScanPages; pageNum++ {
		q := h.db.WithContext(ctx).
			Table("device_events").
			Where("account_id = ? AND type <> ?", acctID, devices.CloudRunClaimEventType)
		if sinceCond != "" {
			q = q.Where(sinceCond, sinceArgs...)
		}
		if hasCursor {
			q = q.Where("(device_id > ?) OR (device_id = ? AND seq > ?)", lastDev, lastDev, lastSeq)
		}

		var rows []devices.DeviceEvent
		if err := q.Order("device_id ASC, seq ASC").Limit(ports.MaxPageLimit + 1).Find(&rows).Error; err != nil {
			return nil, fmt.Errorf("events: replay SQL query: %w", err)
		}

		hasMore := len(rows) > ports.MaxPageLimit
		if hasMore {
			rows = rows[:ports.MaxPageLimit]
		}

		for _, row := range rows {
			ev, ok := decodeDeviceEventRow(row, acctID)
			if !ok {
				continue
			}
			if !sub.since.allows(ev.envelope.DeviceID, ev.envelope.Seq) {
				continue
			}
			if !sub.matches(ev.envelope, ev.computerID) {
				continue
			}
			key := seqKey{deviceID: ev.envelope.DeviceID, seq: ev.envelope.Seq}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			matched = append(matched, ev)
		}

		if !hasMore {
			sortReplayEvents(matched)
			return matched, nil
		}

		last := rows[len(rows)-1]
		lastDev = strings.TrimSpace(last.DeviceID)
		lastSeq = last.Seq
		hasCursor = true
	}

	return nil, fmt.Errorf("%w: SQL replay exceeded %d pages", ErrReplayTruncated, h.maxReplayScanPages)
}

func buildSinceSQL(since SinceCursor) (string, []any) {
	perDev := since.deviceMap()
	if len(perDev) == 0 {
		return "seq > ?", []any{since.Seq}
	}

	devs := make([]string, 0, len(perDev))
	for dev := range perDev {
		devs = append(devs, dev)
	}
	sort.Strings(devs)

	clauses := make([]string, 0, len(devs)+1)
	args := make([]any, 0, len(devs)*3+1)
	for _, dev := range devs {
		clauses = append(clauses, "(device_id = ? AND seq > ?)")
		args = append(args, dev, perDev[dev])
	}

	placeholders := make([]string, len(devs))
	for i, dev := range devs {
		placeholders[i] = "?"
		args = append(args, dev)
	}
	clauses = append(clauses, fmt.Sprintf("(device_id NOT IN (%s) AND seq > ?)", strings.Join(placeholders, ",")))
	args = append(args, since.fallbackSeq())

	return "(" + strings.Join(clauses, " OR ") + ")", args
}

func (h *Handler) collectReplayEventsFallback(ctx context.Context, acctID string, sub *streamSub) ([]liveEvent, error) {
	var (
		pageCursor string
		matched    []liveEvent
		seen       = make(map[seqKey]struct{})
	)

	for pageNum := 0; pageNum < h.maxReplayScanPages; pageNum++ {
		page, err := h.deviceEvents.List(ctx, ports.ListOpts{
			Cursor: pageCursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range page.Items {
			ev, ok := decodeDeviceEventRow(row, acctID)
			if !ok {
				continue
			}
			if !sub.since.allows(ev.envelope.DeviceID, ev.envelope.Seq) {
				continue
			}
			if !sub.matches(ev.envelope, ev.computerID) {
				continue
			}
			key := seqKey{deviceID: ev.envelope.DeviceID, seq: ev.envelope.Seq}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			matched = append(matched, ev)
		}
		if page.NextCursor == "" {
			sortReplayEvents(matched)
			return matched, nil
		}
		pageCursor = page.NextCursor
	}

	return nil, fmt.Errorf("%w: fallback replay exceeded %d pages", ErrReplayTruncated, h.maxReplayScanPages)
}

func filterAndSortReplayRows(rows []devices.DeviceEvent, acctID string, sub *streamSub) []liveEvent {
	matched := make([]liveEvent, 0, len(rows))
	seen := make(map[seqKey]struct{}, len(rows))
	for _, row := range rows {
		ev, ok := decodeDeviceEventRow(row, acctID)
		if !ok {
			continue
		}
		if !sub.since.allows(ev.envelope.DeviceID, ev.envelope.Seq) {
			continue
		}
		if !sub.matches(ev.envelope, ev.computerID) {
			continue
		}
		key := seqKey{deviceID: ev.envelope.DeviceID, seq: ev.envelope.Seq}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		matched = append(matched, ev)
	}
	sortReplayEvents(matched)
	return matched
}

func sortReplayEvents(matched []liveEvent) {
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].envelope.Seq != matched[j].envelope.Seq {
			return matched[i].envelope.Seq < matched[j].envelope.Seq
		}
		if !matched[i].envelope.At.Equal(matched[j].envelope.At) {
			return matched[i].envelope.At.Before(matched[j].envelope.At)
		}
		return matched[i].envelope.DeviceID < matched[j].envelope.DeviceID
	})
}

// --- Envelope Decoding Helpers ---

func decodeDeviceEventRow(row devices.DeviceEvent, expectedAcct string) (liveEvent, bool) {
	if strings.TrimSpace(row.Type) == devices.CloudRunClaimEventType {
		return liveEvent{}, false
	}
	acct := strings.TrimSpace(row.AccountID)
	if acct == "" {
		acct = expectedAcct
	}
	if acct != expectedAcct {
		return liveEvent{}, false
	}

	var env gen.EventEnvelope
	if len(row.Payload) > 0 {
		if err := json.Unmarshal(row.Payload, &env); err != nil {
			// Fallback: treat row.Payload as raw data payload.
			env = gen.EventEnvelope{
				Data: json.RawMessage(row.Payload),
			}
		}
	}

	if strings.TrimSpace(env.Type) == "" {
		env.Type = strings.TrimSpace(row.Type)
	}
	if strings.TrimSpace(env.AccountID) == "" {
		env.AccountID = acct
	}
	if strings.TrimSpace(env.AccountID) != expectedAcct {
		return liveEvent{}, false
	}
	if strings.TrimSpace(env.DeviceID) == "" {
		env.DeviceID = strings.TrimSpace(row.DeviceID)
	}
	if env.Seq == 0 {
		env.Seq = row.Seq
	}
	if env.Fence == 0 {
		env.Fence = row.Fence
	}
	if env.At.IsZero() {
		env.At = row.ReceivedAt.UTC()
	} else {
		env.At = env.At.UTC()
	}
	if len(env.Data) == 0 {
		env.Data = json.RawMessage(`{}`)
	}

	env.Type = strings.TrimSpace(env.Type)
	if env.Type == devices.CloudRunClaimEventType {
		return liveEvent{}, false
	}
	env.DeviceID = strings.TrimSpace(env.DeviceID)
	env.BotID = strings.TrimSpace(env.BotID)
	env.ConversationID = strings.TrimSpace(env.ConversationID)
	env.RunID = strings.TrimSpace(env.RunID)

	compID := ""
	if env.Type == TopicComputerState || env.Type == string(gen.EventTypeComputerBrowserRestarted) {
		compID = extractJSONField(env.Data, "computer_id")
	}
	if env.Type == TopicBotPresence && env.BotID == "" {
		env.BotID = extractJSONField(env.Data, "bot_id")
	}
	if env.Type == string(gen.EventTypeMessageCreated) && env.ConversationID == "" {
		env.ConversationID = extractJSONField(env.Data, "conversation_id")
	}

	raw, err := json.Marshal(env)
	if err != nil {
		return liveEvent{}, false
	}
	return liveEvent{
		envelope:   env,
		rawJSON:    raw,
		computerID: compID,
		ephemeral:  false,
	}, true
}

func decodeLiveEnvelope(payload []byte, expectedAcct string, fallbackAt time.Time) (liveEvent, bool) {
	if len(payload) == 0 {
		return liveEvent{}, false
	}
	var env gen.EventEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return liveEvent{}, false
	}
	env.AccountID = strings.TrimSpace(env.AccountID)
	if env.AccountID == "" || env.AccountID != expectedAcct {
		return liveEvent{}, false
	}
	env.Type = strings.TrimSpace(env.Type)
	if env.Type == "" || env.Type == devices.CloudRunClaimEventType {
		return liveEvent{}, false
	}
	env.DeviceID = strings.TrimSpace(env.DeviceID)
	env.BotID = strings.TrimSpace(env.BotID)
	env.ConversationID = strings.TrimSpace(env.ConversationID)
	env.RunID = strings.TrimSpace(env.RunID)
	if env.At.IsZero() {
		env.At = fallbackAt.UTC().Truncate(time.Microsecond)
	} else {
		env.At = env.At.UTC()
	}
	if len(env.Data) == 0 {
		env.Data = json.RawMessage(`{}`)
	}

	compID := ""
	if env.Type == TopicComputerState || env.Type == string(gen.EventTypeComputerBrowserRestarted) {
		compID = extractJSONField(env.Data, "computer_id")
	}
	if env.Type == TopicBotPresence && env.BotID == "" {
		env.BotID = extractJSONField(env.Data, "bot_id")
	}
	if env.Type == string(gen.EventTypeMessageCreated) && env.ConversationID == "" {
		env.ConversationID = extractJSONField(env.Data, "conversation_id")
	}

	raw, err := json.Marshal(env)
	if err != nil {
		return liveEvent{}, false
	}
	return liveEvent{
		envelope:   env,
		rawJSON:    raw,
		computerID: compID,
		ephemeral:  false,
	}, true
}

func extractJSONField(raw json.RawMessage, field string) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	if v, ok := m[field].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func eventSignature(env gen.EventEnvelope) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(env.Type))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(env.AccountID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(env.DeviceID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.FormatInt(env.Seq, 10)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(env.BotID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(env.ConversationID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(env.RunID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(env.At.UTC().Format(time.RFC3339Nano)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(env.Data)
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func targetAccountFromRequest(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	if hdr := strings.TrimSpace(r.Header.Get(enforcer.HeaderTargetAccount)); hdr != "" {
		return hdr, true
	}
	if r.URL != nil {
		q := r.URL.Query()
		if v := strings.TrimSpace(q.Get("account_id")); v != "" {
			return v, true
		}
		if v := strings.TrimSpace(q.Get("account")); v != "" {
			return v, true
		}
	}
	return "", false
}

func trimOptPtr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func isWebSocketUpgradeRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	upgrade := false
	for _, v := range r.Header.Values("Upgrade") {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "websocket") {
				upgrade = true
				break
			}
		}
	}
	if !upgrade {
		return false
	}
	connUpgrade := false
	for _, v := range r.Header.Values("Connection") {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "upgrade") {
				connUpgrade = true
				break
			}
		}
	}
	return connUpgrade
}

// --- OpenAPI Server Composition & hugo-cloud Composition Root Wiring ---

type eventsServer struct {
	gen.ServerInterface
	handler EventsServer

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so OpenEventStream is served by h while
// every other OpenAPI operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h EventsServer) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if h == nil {
		return base
	}
	s := newEventsServer(base, h, nil)
	s.resolve()
	return s
}

func newEventsServer(base gen.ServerInterface, h EventsServer, a *app.App) *eventsServer {
	if prev, ok := base.(*eventsServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &eventsServer{handler: h, base: base, app: a}
}

func (s *eventsServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *eventsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *eventsServer) OpenEventStream(w http.ResponseWriter, r *http.Request, params gen.OpenEventStreamParams) {
	s.handler.OpenEventStream(w, r, params)
}

// WireApp wires the cloud event stream handler (`openEventStream`) and
// PresenceHub into hugo-cloud's API App from `cmd/hugo-cloud/wire.go`.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI {
		return
	}

	var (
		connectionsGauge telemetry.Int64Gauge
		sessionsActive   telemetry.Int64UpDownCounter
		sessionsDuration telemetry.Float64Histogram
		runtimeErrors    telemetry.Int64Counter
		tracerProvider   trace.TracerProvider
	)
	if a.Telemetry != nil {
		if a.Telemetry.Instruments != nil {
			connectionsGauge = a.Telemetry.Instruments.EventsConnections
			sessionsActive = a.Telemetry.Instruments.SessionsActive
			sessionsDuration = a.Telemetry.Instruments.SessionsDuration
			runtimeErrors = a.Telemetry.Instruments.RuntimeErrors
		}
		tracerProvider = a.Telemetry.TracerProvider
	}

	replica := ""
	if a.Secrets != nil {
		if v, err := a.Secrets.Get(context.Background(), string(ports.SecretSchemeEnv)+":HOSTNAME"); err == nil {
			replica = strings.TrimSpace(v)
		}
	}
	if replica == "" {
		replica = a.Config.ServiceName
	}

	cfg := Config{
		BusLookup: func() ports.Bus {
			if a.Bus != nil {
				return a.Bus
			}
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("bus"); ok {
					if b, ok := raw.(ports.Bus); ok && b != nil {
						return b
					}
				}
			}
			return nil
		},
		Clock:            a.Clock,
		Logger:           a.Logger,
		TracerProvider:   tracerProvider,
		ConnectionsGauge: connectionsGauge,
		SessionsActive:   sessionsActive,
		SessionsDuration: sessionsDuration,
		RuntimeErrors:    runtimeErrors,
		ReplicaID:        replica,
	}

	if enf, ok := a.Enforcer.(*enforcer.Enforcer); ok && enf != nil {
		cfg.Enforcer = enf
		cfg.SkipHandlerEnforce = true
	}

	if a.Repos != nil {
		if cfg.Enforcer == nil {
			if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
				if enf, ok := raw.(*enforcer.Enforcer); ok && enf != nil {
					cfg.Enforcer = enf
					cfg.SkipHandlerEnforce = true
				}
			}
		}
		if raw, ok := a.Repos.Lookup("devices.events"); ok {
			if repo, ok := raw.(ports.DeviceEventRepo[devices.DeviceEvent]); ok {
				cfg.DeviceEvents = repo
			}
		}
		if raw, ok := a.Repos.Lookup("bots.store"); ok {
			if bStore, ok := raw.(*bots.Store); ok && bStore != nil {
				cfg.Bots = bStore.Bots()
				cfg.Conversations = bStore.Conversations()
			}
		}
		if raw, ok := a.Repos.Lookup("audit.chain"); ok {
			if chain, ok := raw.(*approvals.AuditChain); ok && chain != nil {
				cfg.Auditor = enforcer.NewAuditChainAdapter(chain)
			}
		}

		// Reuse core.store's lazy *gorm.DB pool when individual repos were not
		// yet registered (zero eager DB I/O at startup).
		if rawCore, ok := a.Repos.Lookup("core.store"); ok {
			if coreSt, ok := rawCore.(*corestore.Store); ok && coreSt != nil && coreSt.DB() != nil {
				db := coreSt.DB()
				cfg.AccountLookup = enforcer.NewCoreAccountLookup(coreSt.Accounts())

				_, isRealDeviceRepo := cfg.DeviceEvents.(*devices.DeviceEventRepo)
				if cfg.DeviceEvents == nil || isRealDeviceRepo {
					cfg.DB = db
				}

				if cfg.DeviceEvents == nil {
					dDialect := devices.DialectPostgres
					if coreSt.Dialect() == corestore.DialectSQLite {
						dDialect = devices.DialectSQLite
					}
					if dStore, err := devices.NewStore(db, dDialect, devices.WithClock(a.Clock), devices.WithLogger(a.Logger)); err == nil {
						cfg.DeviceEvents = dStore.DeviceEvents
						a.Repos.Register("devices.store", dStore)
						a.Repos.Register("devices.events", dStore.DeviceEvents)
					}
				}

				if cfg.Bots == nil || cfg.Conversations == nil {
					bDialect := bots.DialectPostgres
					if coreSt.Dialect() == corestore.DialectSQLite {
						bDialect = bots.DialectSQLite
					}
					if bStore, err := bots.New(db, bDialect, bots.WithClock(a.Clock), bots.WithLogger(a.Logger)); err == nil {
						if cfg.Bots == nil {
							cfg.Bots = bStore.Bots()
						}
						if cfg.Conversations == nil {
							cfg.Conversations = bStore.Conversations()
						}
						a.Repos.Register("bots.store", bStore)
					}
				}

				if cfg.Auditor == nil {
					if appStore, err := approvals.OpenGORM(db, approvals.WithClock(a.Clock), approvals.WithLogger(a.Logger)); err == nil {
						cfg.Auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
					}
				}
			}
		}
	}

	h := New(cfg)
	srv := newEventsServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv

	if a.Repos != nil {
		a.Repos.Register(RepoNameHandler, h)
		a.Repos.Register(RepoNamePresence, h.Presence())
	}
	a.AddCloser(func(context.Context) error {
		return h.Close()
	})
}

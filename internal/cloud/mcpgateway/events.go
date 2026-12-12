package mcpgateway

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	gen "github.com/hugo-ai/hugo/api/gen"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// EventTopicRoutineFired is the registered AsyncAPI topic published as a
	// canonical gen.EventEnvelope whenever an SSE event claims and fires an
	// enabled tenant `app_event` routine trigger.
	EventTopicRoutineFired = string(gen.EventTypeRoutineFired)

	// MaxSSEEventBytes caps any single SSE event frame read from a gateway server.
	MaxSSEEventBytes = 1 << 20 // 1 MiB

	defaultSSEReconnectMin = 250 * time.Millisecond
	defaultSSEReconnectMax = 30 * time.Second
)

// SSEFrame represents one parsed Server-Sent Event frame from a gateway server.
type SSEFrame struct {
	ID    string
	Event string
	Data  string
}

// AppEvent is the sanitized, untrusted event emitted from a gateway MCP
// server's SSE stream and converted into `app_event` routine triggers.
type AppEvent struct {
	ID         string          `json:"id"`
	AccountID  string          `json:"account_id"`
	ServerID   string          `json:"server_id"`
	ServerName string          `json:"server_name"`
	EventType  string          `json:"event_type"`
	ReceivedAt time.Time       `json:"received_at"`
	Payload    json.RawMessage `json:"payload"`
	Untrusted  bool            `json:"untrusted"`
}

// AppEventSpec is the JSON schema stored inside `routine_triggers.spec` for
// `kind == "app_event"` triggers (docs/spec/DESIGN.md §14, DOMAIN-FLOWS.md F8).
type AppEventSpec struct {
	ServerID   string `json:"server_id,omitempty"`
	ServerName string `json:"server_name,omitempty"`
	EventType  string `json:"event_type,omitempty"`
}

// Matches reports whether spec matches a gateway server event.
func (s AppEventSpec) Matches(ev AppEvent) bool {
	if sid := strings.TrimSpace(s.ServerID); sid != "" && sid != ev.ServerID {
		return false
	}
	if sname := strings.TrimSpace(s.ServerName); sname != "" && !strings.EqualFold(sname, ev.ServerName) {
		return false
	}
	pattern := strings.TrimSpace(s.EventType)
	if pattern == "" || pattern == "*" {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(ev.EventType, strings.TrimSuffix(pattern, "*"))
	}
	return ev.EventType == pattern
}

// RoutineSource lists enabled routines carrying `app_event` triggers for the
// tenant account bound to ctx (`ports.RequireAccount(ctx)`).
type RoutineSource interface {
	ListEnabledAppEventRoutines(ctx context.Context) ([]fire.Routine, error)
}

// RoutineSourceFunc adapts a function into a RoutineSource.
type RoutineSourceFunc func(ctx context.Context) ([]fire.Routine, error)

// ListEnabledAppEventRoutines calls f(ctx).
func (f RoutineSourceFunc) ListEnabledAppEventRoutines(ctx context.Context) ([]fire.Routine, error) {
	return f(ctx)
}

// DispatchReport summarizes how many `app_event` routine triggers matched and
// fired for one ingested SSE event.
type DispatchReport struct {
	Event     AppEvent
	Matched   int
	Fired     int
	Duplicate int
	FireIDs   []string
}

// EventBridgeConfig configures an EventBridge.
type EventBridgeConfig struct {
	Vault           *TokenVault
	EndpointPolicy  EndpointPolicy
	HTTPClient      *http.Client
	Routines        RoutineSource
	RoutineResolver func() RoutineSource
	Firer           *fire.Firer
	FirerResolver   func() *fire.Firer
	Bus             ports.Bus
	Clock           ports.Clock
	Logger          *slog.Logger
	Tracer          trace.Tracer
	Scrubber        *SecretScrubber
	RoutineFires    telemetry.Int64Counter
	ReconnectMin    time.Duration
	ReconnectMax    time.Duration
}

// EventBridge subscribes to Server-Sent Events from connected gateway MCP
// servers and turns them into tenant-isolated, at-most-once `app_event`
// routine triggers.
type EventBridge struct {
	vault           *TokenVault
	endpointPolicy  EndpointPolicy
	httpClient      *http.Client
	routines        RoutineSource
	routineResolver func() RoutineSource
	firer           *fire.Firer
	firerResolver   func() *fire.Firer
	bus             ports.Bus
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
	scrubber        *SecretScrubber
	routineFires    telemetry.Int64Counter
	reconnectMin    time.Duration
	reconnectMax    time.Duration

	mu       sync.Mutex
	watchers map[string]context.CancelFunc
	wg       sync.WaitGroup
	eventSeq atomic.Int64
}

// NewEventBridge constructs an EventBridge.
func NewEventBridge(cfg EventBridgeConfig) *EventBridge {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	tr := cfg.Tracer
	if tr == nil {
		tr = otel.Tracer("github.com/hugo-ai/hugo/internal/cloud/mcpgateway")
	}
	scrubber := cfg.Scrubber
	if scrubber == nil {
		scrubber = NewSecretScrubber()
	}
	rMin := cfg.ReconnectMin
	if rMin <= 0 {
		rMin = defaultSSEReconnectMin
	}
	rMax := cfg.ReconnectMax
	if rMax <= 0 {
		rMax = defaultSSEReconnectMax
	}
	return &EventBridge{
		vault:           cfg.Vault,
		endpointPolicy:  cfg.EndpointPolicy,
		httpClient:      cfg.HTTPClient,
		routines:        cfg.Routines,
		routineResolver: cfg.RoutineResolver,
		firer:           cfg.Firer,
		firerResolver:   cfg.FirerResolver,
		bus:             cfg.Bus,
		clock:           clk,
		logger:          cfg.Logger,
		tracer:          tr,
		scrubber:        scrubber,
		routineFires:    cfg.RoutineFires,
		reconnectMin:    rMin,
		reconnectMax:    rMax,
		watchers:        make(map[string]context.CancelFunc),
	}
}

// SetRoutines updates the RoutineSource used to match tenant `app_event` triggers.
func (b *EventBridge) SetRoutines(src RoutineSource) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.routines = src
	b.mu.Unlock()
}

// SetFirer updates the routine Firer used to claim and dispatch matched triggers.
func (b *EventBridge) SetFirer(f *fire.Firer) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.firer = f
	b.mu.Unlock()
}

func (b *EventBridge) resolveRoutines() RoutineSource {
	b.mu.Lock()
	src := b.routines
	resolver := b.routineResolver
	b.mu.Unlock()
	if src != nil {
		return src
	}
	if resolver != nil {
		return resolver()
	}
	return nil
}

func (b *EventBridge) resolveFirer() *fire.Firer {
	b.mu.Lock()
	f := b.firer
	resolver := b.firerResolver
	b.mu.Unlock()
	if f != nil {
		return f
	}
	if resolver != nil {
		return resolver()
	}
	return nil
}

// ParseSSEStream reads bounded Server-Sent Event frames from r and invokes
// onFrame for each non-empty event until EOF, context cancellation, or error.
func ParseSSEStream(ctx context.Context, r io.Reader, onFrame func(SSEFrame) error) error {
	if r == nil || onFrame == nil {
		return fmt.Errorf("%w: reader and callback are required", ports.ErrInvalidInput)
	}
	br := bufio.NewReaderSize(r, 16<<10)
	var (
		curID    string
		curEvent string
		dataBuf  strings.Builder
		hasData  bool
	)

	flush := func() error {
		if !hasData && curEvent == "" {
			curID = ""
			return nil
		}
		frame := SSEFrame{
			ID:    curID,
			Event: curEvent,
			Data:  strings.TrimSuffix(dataBuf.String(), "\n"),
		}
		curID = ""
		curEvent = ""
		dataBuf.Reset()
		hasData = false
		return onFrame(frame)
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := readBoundedLine(br, MaxSSEEventBytes)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if flushErr := flush(); flushErr != nil {
				return flushErr
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			// SSE keep-alive comment.
			if errors.Is(err, io.EOF) {
				return flush()
			}
			continue
		}

		field, value, hasColon := strings.Cut(line, ":")
		if !hasColon {
			field = line
			value = ""
		} else if strings.HasPrefix(value, " ") {
			value = value[1:]
		}
		switch field {
		case "event":
			curEvent = strings.TrimSpace(value)
		case "id":
			if !strings.ContainsRune(value, 0) {
				curID = strings.TrimSpace(value)
			}
		case "data":
			if dataBuf.Len()+len(value)+1 > MaxSSEEventBytes {
				return errors.New("mcpgateway: sse event exceeds maximum size")
			}
			dataBuf.WriteString(value)
			dataBuf.WriteByte('\n')
			hasData = true
		}

		if errors.Is(err, io.EOF) {
			return flush()
		}
	}
}

func readBoundedLine(br *bufio.Reader, maxBytes int) (string, error) {
	var buf strings.Builder
	for {
		chunk, isPrefix, err := br.ReadLine()
		if len(chunk) > 0 {
			if buf.Len()+len(chunk) > maxBytes {
				return "", errors.New("mcpgateway: sse line exceeds maximum size")
			}
			buf.Write(chunk)
		}
		if err != nil {
			return buf.String(), err
		}
		if !isPrefix {
			return buf.String(), nil
		}
	}
}

// ProcessSSEFrame converts one SSE frame from a gateway server into a
// secret-scrubbed, untrusted AppEvent and dispatches matching `app_event`
// routine triggers for that server's account.
func (b *EventBridge) ProcessSSEFrame(ctx context.Context, server registry.ServerConfig, frame SSEFrame) (DispatchReport, error) {
	accountID := strings.TrimSpace(server.AccountID)
	if accountID == "" {
		var err error
		accountID, err = ports.RequireAccount(ctx)
		if err != nil {
			return DispatchReport{}, err
		}
	}
	if server.RunsOn != "" && server.RunsOn != registry.RunsOnGateway {
		return DispatchReport{}, fmt.Errorf("%w: sse bridge only accepts gateway servers", ports.ErrInvalidInput)
	}

	ev := b.frameToAppEvent(accountID, server, frame)
	return b.DispatchEvent(ports.WithAccount(ctx, accountID), ev)
}

func (b *EventBridge) frameToAppEvent(accountID string, server registry.ServerConfig, frame SSEFrame) AppEvent {
	now := b.clock.Now().UTC()
	scrubbedData := b.scrubber.Scrub(strings.TrimSpace(frame.Data))

	eventType := strings.TrimSpace(frame.Event)
	eventID := strings.TrimSpace(frame.ID)
	var payload json.RawMessage

	if scrubbedData != "" && json.Valid([]byte(scrubbedData)) {
		var obj map[string]any
		if err := json.Unmarshal([]byte(scrubbedData), &obj); err == nil {
			cleanObj, _ := b.scrubber.ScrubAny(obj).(map[string]any)
			if eventType == "" || eventType == "message" {
				if m, ok := cleanObj["method"].(string); ok && strings.TrimSpace(m) != "" {
					eventType = strings.TrimSpace(m)
				} else if et, ok := cleanObj["event"].(string); ok && strings.TrimSpace(et) != "" {
					eventType = strings.TrimSpace(et)
				} else if tp, ok := cleanObj["type"].(string); ok && strings.TrimSpace(tp) != "" {
					eventType = strings.TrimSpace(tp)
				}
			}
			if eventID == "" {
				if idStr, ok := cleanObj["id"].(string); ok && strings.TrimSpace(idStr) != "" {
					eventID = strings.TrimSpace(idStr)
				}
			}
			if params, ok := cleanObj["params"]; ok {
				if raw, err := json.Marshal(params); err == nil {
					payload = raw
				}
			}
			if len(payload) == 0 {
				if raw, err := json.Marshal(cleanObj); err == nil {
					payload = raw
				}
			}
		}
	}
	if len(payload) == 0 {
		raw, _ := json.Marshal(map[string]any{"text": scrubbedData})
		payload = raw
	}
	if eventType == "" {
		eventType = "message"
	}
	if eventID == "" {
		sum := sha256.Sum256([]byte(server.ID + "|" + eventType + "|" + string(payload)))
		eventID = hex.EncodeToString(sum[:])[:32]
	}

	return AppEvent{
		ID:         eventID,
		AccountID:  accountID,
		ServerID:   server.ID,
		ServerName: server.Name,
		EventType:  eventType,
		ReceivedAt: now,
		Payload:    payload,
		Untrusted:  true,
	}
}

// DispatchEvent matches ev against enabled `app_event` routine triggers
// strictly within ev.AccountID, fires each match at-most-once via fire.Firer,
// and publishes a canonical registered AsyncAPI `routine.fired` EventEnvelope
// onto ports.Bus for each claimed fire (never broadcasting raw untrusted SSE
// payloads or unregistered topics).
func (b *EventBridge) DispatchEvent(ctx context.Context, ev AppEvent) (DispatchReport, error) {
	ctx, span := b.tracer.Start(ctx, "mcpgateway.event_dispatch",
		trace.WithAttributes(attribute.String("trigger_kind", string(fire.TriggerAppEvent))),
	)
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return DispatchReport{}, err
	}
	if ev.AccountID != "" && ev.AccountID != accountID {
		return DispatchReport{}, ports.ErrNotFound
	}
	ev.AccountID = accountID
	ev.Untrusted = true // Policy & safety F2: MCP server events are always untrusted.
	if ev.ReceivedAt.IsZero() {
		ev.ReceivedAt = b.clock.Now().UTC()
	}

	report := DispatchReport{Event: ev}

	routineSource := b.resolveRoutines()
	firer := b.resolveFirer()
	if routineSource == nil || firer == nil {
		span.SetStatus(codes.Ok, "no_routine_dispatcher")
		return report, nil
	}

	routines, err := routineSource.ListEnabledAppEventRoutines(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_routines_failed")
		return report, err
	}

	for _, rt := range routines {
		if !rt.Enabled {
			continue
		}
		if rt.AccountID != "" && rt.AccountID != accountID {
			// Defense-in-depth tenant isolation: never fire another tenant's routine.
			continue
		}
		for _, trig := range rt.Triggers {
			if trig.Kind != fire.TriggerAppEvent {
				continue
			}
			var spec AppEventSpec
			if len(trig.Spec) > 0 {
				if err := json.Unmarshal(trig.Spec, &spec); err != nil {
					continue
				}
			}
			if !spec.Matches(ev) {
				continue
			}
			report.Matched++
			res, fireErr := firer.Fire(ctx, fire.Request{
				Routine:       rt,
				Trigger:       trig,
				ScheduledAt:   ev.ReceivedAt,
				EventID:       ev.ID,
				InitialStatus: fire.StatusDispatched,
			})
			if fireErr != nil {
				b.recordRoutineFire(ctx, "error")
				b.logEvent(ctx, slog.LevelWarn, accountID, rt.BotID, "", "app_event_fire_failed",
					slog.String("server_name", ev.ServerName),
					slog.String("event_type", ev.EventType),
				)
				continue
			}
			if res.Claimed {
				report.Fired++
				report.FireIDs = append(report.FireIDs, res.FireID)
				b.recordRoutineFire(ctx, "ok")
				b.publishRoutineFired(ctx, accountID, rt, trig, res, ev.ReceivedAt)
			} else {
				report.Duplicate++
				b.recordRoutineFire(ctx, "duplicate")
			}
		}
	}

	b.logEvent(ctx, slog.LevelInfo, accountID, "", "", "app_event_dispatched",
		slog.String("server_name", ev.ServerName),
		slog.String("event_type", ev.EventType),
		slog.Int("matched", report.Matched),
		slog.Int("fired", report.Fired),
		slog.Int("duplicate", report.Duplicate),
	)
	span.SetStatus(codes.Ok, "dispatched")
	return report, nil
}

func (b *EventBridge) publishRoutineFired(
	ctx context.Context,
	accountID string,
	rt fire.Routine,
	trig fire.Trigger,
	res fire.Result,
	at time.Time,
) {
	if b.bus == nil {
		return
	}
	status := string(res.Run.Status)
	if status == "" {
		status = string(fire.StatusDispatched)
	}
	env := gen.EventEnvelope{
		Type:      EventTopicRoutineFired,
		AccountID: accountID,
		DeviceID:  "hugo-cloud",
		Seq:       b.eventSeq.Add(1),
		Fence:     0,
		At:        at.UTC(),
		BotID:     rt.BotID,
	}
	firedEv := gen.RoutineFiredEvent{
		FireID:      res.FireID,
		RoutineID:   rt.ID,
		Status:      status,
		ScheduledAt: at.UTC().Format(time.RFC3339),
		TriggerID:   trig.ID,
	}
	if payload, err := gen.EncodeEventEnvelope(env, firedEv); err == nil {
		_ = b.bus.Publish(ctx, EventTopicRoutineFired, payload)
	}
}

// WatchServerOnce opens a single SSE stream (`GET <server.URL>` with
// `Accept: text/event-stream`), validates SSRF policy, injects OAuth Bearer
// credentials (with single-flight 401 refresh retry), and processes every frame
// until the stream ends or ctx is canceled.
func (b *EventBridge) WatchServerOnce(ctx context.Context, server registry.ServerConfig, lastEventID string) (string, error) {
	accountID := strings.TrimSpace(server.AccountID)
	if accountID == "" {
		var err error
		accountID, err = ports.RequireAccount(ctx)
		if err != nil {
			return lastEventID, err
		}
		server.AccountID = accountID
	}
	if server.RunsOn != "" && server.RunsOn != registry.RunsOnGateway {
		return lastEventID, fmt.Errorf("%w: sse watch requires runs_on=gateway", ports.ErrInvalidInput)
	}
	_, allowPrivate, err := b.endpointPolicy.ValidateURL(accountID, server.URL, false)
	if err != nil {
		return lastEventID, err
	}

	acctCtx := ports.WithAccount(ctx, accountID)
	var accessToken string
	if b.vault != nil {
		tok, err := b.vault.EnsureValidToken(acctCtx, mcpoauth.TokenRequest{
			AccountID:  accountID,
			ServerID:   server.ID,
			ServerName: server.Name,
			Placement:  registry.RunsOnGateway,
		})
		if err == nil && tok != nil {
			accessToken = tok.AccessToken
		} else if err != nil && !errors.Is(err, ErrTokenNotFound) {
			return lastEventID, err
		}
	}

	client := b.httpClient
	if client == nil {
		// Streaming SSE client must not set a short overall Request Timeout;
		// cancellation is driven by ctx.
		safe := b.endpointPolicy.HTTPClient(30*time.Second, allowPrivate)
		safe.Timeout = 0
		client = safe
	}

	doOpen := func(bearer string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Cache-Control", "no-cache")
		if lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		return client.Do(req)
	}

	resp, err := doOpen(accessToken)
	if err != nil {
		return lastEventID, fmt.Errorf("mcpgateway: open sse stream failed: %s", b.scrubber.Scrub(err.Error()))
	}
	if resp.StatusCode == http.StatusUnauthorized && b.vault != nil && accessToken != "" {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		refreshed, rErr := b.vault.ForceRefresh(acctCtx, mcpoauth.TokenRequest{
			AccountID:  accountID,
			ServerID:   server.ID,
			ServerName: server.Name,
			Placement:  registry.RunsOnGateway,
		}, accessToken)
		if rErr != nil {
			return lastEventID, rErr
		}
		resp, err = doOpen(refreshed.AccessToken)
		if err != nil {
			return lastEventID, fmt.Errorf("mcpgateway: reopen sse stream failed: %s", b.scrubber.Scrub(err.Error()))
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return lastEventID, fmt.Errorf("mcpgateway: sse stream returned status %d", resp.StatusCode)
	}

	curLastID := lastEventID
	parseErr := ParseSSEStream(ctx, resp.Body, func(frame SSEFrame) error {
		if frame.ID != "" {
			curLastID = frame.ID
		}
		_, procErr := b.ProcessSSEFrame(acctCtx, server, frame)
		return procErr
	})
	return curLastID, parseErr
}

// StartWatcher launches a background SSE watcher for server with exponential
// backoff reconnects until StopWatcher or Close is called.
func (b *EventBridge) StartWatcher(parent context.Context, server registry.ServerConfig) error {
	if strings.TrimSpace(server.AccountID) == "" || strings.TrimSpace(server.ID) == "" {
		return fmt.Errorf("%w: account_id and server id are required", ports.ErrInvalidInput)
	}
	if server.RunsOn != "" && server.RunsOn != registry.RunsOnGateway {
		return fmt.Errorf("%w: watcher requires runs_on=gateway", ports.ErrInvalidInput)
	}
	if _, _, err := b.endpointPolicy.ValidateURL(server.AccountID, server.URL, false); err != nil {
		return err
	}

	key := server.AccountID + "|" + server.ID
	b.mu.Lock()
	if prevCancel, exists := b.watchers[key]; exists {
		prevCancel()
	}
	wCtx, cancel := context.WithCancel(parent)
	b.watchers[key] = cancel
	b.wg.Add(1)
	b.mu.Unlock()

	go func() {
		defer b.wg.Done()
		backoff := b.reconnectMin
		var lastID string
		for {
			if wCtx.Err() != nil {
				return
			}
			nextID, err := b.WatchServerOnce(wCtx, server, lastID)
			lastID = nextID
			if wCtx.Err() != nil {
				return
			}
			if err == nil {
				backoff = b.reconnectMin
			}
			timer := time.NewTimer(backoff)
			select {
			case <-wCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff = min(backoff*2, b.reconnectMax)
		}
	}()
	return nil
}

// StopWatcher cancels the background SSE watcher for (accountID, serverID).
func (b *EventBridge) StopWatcher(accountID, serverID string) {
	key := strings.TrimSpace(accountID) + "|" + strings.TrimSpace(serverID)
	b.mu.Lock()
	if cancel, ok := b.watchers[key]; ok {
		cancel()
		delete(b.watchers, key)
	}
	b.mu.Unlock()
}

// Close cancels all active SSE watchers and waits for them to exit.
func (b *EventBridge) Close(ctx context.Context) error {
	b.mu.Lock()
	for key, cancel := range b.watchers {
		cancel()
		delete(b.watchers, key)
	}
	b.mu.Unlock()

	done := make(chan struct{})
	go func() {
		b.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *EventBridge) recordRoutineFire(ctx context.Context, result string) {
	if b == nil {
		return
	}
	b.routineFires.Add(ctx, 1,
		attribute.String("result", result),
		attribute.String("trigger_kind", string(fire.TriggerAppEvent)),
	)
}

func (b *EventBridge) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string, extra ...slog.Attr) {
	if b == nil || b.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
	attrs = append(attrs, extra...)
	b.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

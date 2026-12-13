package offline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/sync/commands"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// EventTypeMessageDelivered is the bus topic and event type published when
	// a queued offline message drains and executes on a reconnected bot.
	EventTypeMessageDelivered = "message.delivered"

	// DefaultPushTitle is the non-secret title sent on late-delivery pushes.
	DefaultPushTitle = "Queued message delivered"

	// DefaultPushBody is the non-secret body sent on late-delivery pushes.
	DefaultPushBody = "Your bot reconnected and ran your queued message."

	// RepoNameWorkClaimer is an optional App.Repos registry key holding a
	// WorkClaimer for cross-replica exactly-once drain notification claims.
	RepoNameWorkClaimer = "offline.work_claimer"

	// RepoNameRedisBackend is an optional App.Repos registry key holding a
	// stage.RedisBackend for atomic Redis SET NX PX drain notification claims.
	RepoNameRedisBackend = "offline.redis"

	// ClaimWorkLuaScript atomically claims a cross-replica drain notification
	// key via Redis SET NX PX. Returns 1 when claimed by this replica and 0
	// when another replica already holds the claim.
	ClaimWorkLuaScript = `
if redis.call('SET', KEYS[1], ARGV[1], 'NX', 'PX', ARGV[2]) then
	return 1
end
return 0
`

	defaultBusReconnectBackoff = 250 * time.Millisecond
	defaultDedupTTL            = 24 * time.Hour
	maxTrackedCommands         = 8192
)

// MessageDeliveredEvent is the secret-free event published on ports.Bus under
// EventTypeMessageDelivered ("message.delivered") when a queued message drains
// on reconnect. Message bodies, tokens, secrets, and emails are never included.
type MessageDeliveredEvent struct {
	Type           string    `json:"type"`
	AccountID      string    `json:"account_id"`
	DeviceID       string    `json:"device_id"`
	BotID          string    `json:"bot_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	ChannelID      string    `json:"channel_id,omitempty"`
	RunID          string    `json:"run_id,omitempty"`
	MessageID      string    `json:"message_id,omitempty"`
	UserID         string    `json:"user_id,omitempty"`
	CSeq           int64     `json:"cseq"`
	QueuedAt       time.Time `json:"queued_at,omitempty"`
	DeliveredAt    time.Time `json:"delivered_at"`
	LateDelivery   bool      `json:"late_delivery"`
}

// PushTarget identifies one registered push endpoint for a late-delivery push.
type PushTarget struct {
	TokenID  string
	UserID   string
	Platform ports.PushPlatform
	Token    string
}

// PushTargetResolver resolves destination push tokens for a delivered message.
type PushTargetResolver func(ctx context.Context, ev MessageDeliveredEvent) ([]PushTarget, error)

// CommandLookup fetches a stored command by (deviceID, cseq) within the
// caller's tenant context (satisfied by (*commands.Queue).Get).
type CommandLookup func(ctx context.Context, deviceID string, cseq int64) (ports.Command, error)

// WorkClaimer atomically claims a unique notification key across replicas so
// each drained command notifies at most once.
type WorkClaimer func(ctx context.Context, key string) (bool, error)

// WorkReleaser releases a previously claimed notification key when downstream
// publish fails before delivery completes so another attempt can retry.
type WorkReleaser func(ctx context.Context, key string)

// NewRedisWorkClaimer constructs an atomic cross-replica WorkClaimer and
// matching WorkReleaser backed by Redis SET NX PX (via ClaimWorkLuaScript).
func NewRedisWorkClaimer(backend stage.RedisBackend, ttl time.Duration) (WorkClaimer, WorkReleaser) {
	if backend == nil {
		return nil, nil
	}
	if ttl <= 0 {
		ttl = defaultDedupTTL
	}
	ttlMS := strconv.FormatInt(ttl.Milliseconds(), 10)
	claim := func(ctx context.Context, key string) (bool, error) {
		key = strings.TrimSpace(key)
		if key == "" {
			return false, fmt.Errorf("%w: claim key is required", ports.ErrInvalidInput)
		}
		res, err := backend.Eval(ctx, ClaimWorkLuaScript, []string{key}, "1", ttlMS)
		if err != nil {
			return false, err
		}
		return parseRedisClaimResult(res)
	}
	release := func(ctx context.Context, key string) {
		key = strings.TrimSpace(key)
		if key == "" {
			return
		}
		_, _ = backend.Del(ctx, key)
	}
	return claim, release
}

func parseRedisClaimResult(res any) (bool, error) {
	switch v := res.(type) {
	case int64:
		return v == 1, nil
	case int:
		return v == 1, nil
	case bool:
		return v, nil
	case string:
		trimmed := strings.TrimSpace(v)
		return trimmed == "1" || strings.EqualFold(trimmed, "OK"), nil
	case []byte:
		trimmed := strings.TrimSpace(string(v))
		return trimmed == "1" || strings.EqualFold(trimmed, "OK"), nil
	case nil:
		return false, nil
	default:
		return false, fmt.Errorf("offline: unexpected redis claim result type %T", res)
	}
}

type idempotencyPutIfAbsent interface {
	PutIfAbsent(ctx context.Context, item httpx.IdempotencyRecord) (bool, error)
}

var (
	idemClaimMuRegistry sync.Map
	idemClaimFallbackMu sync.Mutex
)

func lockIdemRepo(repo any) func() {
	if repo == nil {
		return func() {}
	}
	var mu *sync.Mutex
	func() {
		defer func() {
			if recover() != nil {
				mu = &idemClaimFallbackMu
			}
		}()
		if existing, ok := idemClaimMuRegistry.Load(repo); ok {
			mu = existing.(*sync.Mutex)
			return
		}
		created := &sync.Mutex{}
		actual, _ := idemClaimMuRegistry.LoadOrStore(repo, created)
		mu = actual.(*sync.Mutex)
	}()
	if mu == nil {
		mu = &idemClaimFallbackMu
	}
	mu.Lock()
	return mu.Unlock
}

// NewIdempotencyWorkClaimer constructs a durable tenant-scoped WorkClaimer and
// WorkReleaser backed by a ports.Repo[httpx.IdempotencyRecord] (e.g.
// App.Repos.Idempotency). It prefers atomic PutIfAbsent / VersionedRepo
// PutIfVersion(..., 0) when available and synchronizes Get+Put on shared
// repositories with TTL expiry enforcement.
func NewIdempotencyWorkClaimer(
	repo ports.Repo[httpx.IdempotencyRecord],
	clock ports.Clock,
	ttl time.Duration,
) (WorkClaimer, WorkReleaser) {
	if repo == nil {
		return nil, nil
	}
	if clock == nil {
		clock = ports.RealClock{}
	}
	if ttl <= 0 {
		ttl = defaultDedupTTL
	}
	claim := func(ctx context.Context, key string) (bool, error) {
		key = strings.TrimSpace(key)
		if key == "" {
			return false, fmt.Errorf("%w: claim key is required", ports.ErrInvalidInput)
		}
		accountID, err := ports.RequireAccount(ctx)
		if err != nil {
			return false, err
		}
		now := clock.Now().UTC()
		rec := httpx.IdempotencyRecord{
			ID:         key,
			AccountID:  accountID,
			Key:        key,
			Method:     "ACK",
			Path:       "offline:ack",
			StatusCode: 200,
			CreatedAt:  now,
			ExpiresAt:  now.Add(ttl),
		}

		if pia, ok := repo.(idempotencyPutIfAbsent); ok {
			created, err := pia.PutIfAbsent(ctx, rec)
			if err != nil {
				return false, err
			}
			if created {
				return true, nil
			}
			existing, getErr := repo.Get(ctx, key)
			if getErr == nil && !existing.ExpiresAt.IsZero() && !existing.ExpiresAt.After(now) {
				_ = repo.Delete(ctx, key)
				return pia.PutIfAbsent(ctx, rec)
			}
			return false, nil
		}

		if vrepo, ok := repo.(ports.VersionedRepo[httpx.IdempotencyRecord]); ok {
			err := vrepo.PutIfVersion(ctx, rec, 0)
			if err == nil {
				return true, nil
			}
			if errors.Is(err, ports.ErrConflict) {
				existing, getErr := repo.Get(ctx, key)
				if getErr == nil && !existing.ExpiresAt.IsZero() && !existing.ExpiresAt.After(now) {
					_ = repo.Delete(ctx, key)
					retryErr := vrepo.PutIfVersion(ctx, rec, 0)
					if retryErr == nil {
						return true, nil
					}
					if errors.Is(retryErr, ports.ErrConflict) {
						return false, nil
					}
					return false, retryErr
				}
				return false, nil
			}
			if !errors.Is(err, ports.ErrInvalidInput) {
				return false, err
			}
			// Unversioned repo (e.g. MemoryRepo without WithVersion) returns
			// ErrInvalidInput from PutIfVersion: fall through to synchronized
			// Get+Put deduplication below.
		}

		unlock := lockIdemRepo(repo)
		defer unlock()
		existing, getErr := repo.Get(ctx, key)
		if getErr == nil {
			if existing.ExpiresAt.IsZero() || existing.ExpiresAt.After(now) {
				return false, nil
			}
		} else if !errors.Is(getErr, ports.ErrNotFound) {
			return false, getErr
		}
		if putErr := repo.Put(ctx, rec); putErr != nil {
			if errors.Is(putErr, ports.ErrConflict) {
				return false, nil
			}
			return false, putErr
		}
		return true, nil
	}
	release := func(ctx context.Context, key string) {
		key = strings.TrimSpace(key)
		if key == "" {
			return
		}
		_ = repo.Delete(ctx, key)
	}
	return claim, release
}

// NotifierConfig configures a late-delivery Notifier.
type NotifierConfig struct {
	// Bus publishes EventTypeMessageDelivered ("message.delivered") events and
	// optionally subscribes to commands.BusTopicCommandResult when Run executes.
	Bus ports.Bus

	// BusLookup dynamically resolves ports.Bus at call time (for WireApp order
	// independence).
	BusLookup func() ports.Bus

	// Push sends mobile/web push notifications via pkg/ports.Push.
	Push ports.Push

	// PushLookup optionally resolves ports.Push dynamically at call time so
	// WireApp is resilient to registration order.
	PushLookup func() ports.Push

	// PushTokens resolves registered push tokens for the tenant/user and prunes
	// tokens when Push.Send returns ports.ErrPushTokenUnregistered.
	PushTokens ports.PushTokenRepo[corestore.PushToken]

	// PushTokensLookup optionally resolves PushTokens dynamically at call time.
	PushTokensLookup func() ports.PushTokenRepo[corestore.PushToken]

	// TargetResolver optionally overrides PushTokens lookup.
	TargetResolver PushTargetResolver

	// CommandLookup fetches persisted command metadata when Run consumes a
	// commands.CommandResultEvent off ports.Bus.
	CommandLookup CommandLookup

	// NotifyCommandTypes overrides the command types that trigger
	// message.delivered + push on drain (defaults to message.send and
	// channel.message.send).
	NotifyCommandTypes []string

	// ClaimWork optionally enforces cross-replica exactly-once delivery claims.
	ClaimWork WorkClaimer

	// ClaimWorkLookup optionally resolves a cross-replica WorkClaimer at call
	// time so WireApp is resilient to repository registration order.
	ClaimWorkLookup func() WorkClaimer

	// ReleaseWork optionally releases a remote ClaimWork key if bus publish
	// fails before delivery completes.
	ReleaseWork WorkReleaser

	// ReleaseWorkLookup optionally resolves ReleaseWork dynamically at call time.
	ReleaseWorkLookup func() WorkReleaser

	// OnDelivered is an optional in-process observer called after
	// EventTypeMessageDelivered is published.
	OnDelivered func(ctx context.Context, ev MessageDeliveredEvent)

	// BusReconnectBackoff sets initial retry backoff in Run when Bus is nil or
	// disconnects transiently.
	BusReconnectBackoff time.Duration

	// Clock supplies UTC timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger emits structured api.api_offline logs (never secrets, tokens, or
	// message content).
	Logger *slog.Logger

	// TracerProvider optionally enables offline.notify.* spans.
	TracerProvider trace.TracerProvider
}

type commandKey struct {
	accountID string
	deviceID  string
	cseq      int64
}

type trackedQueueMeta struct {
	botID          string
	conversationID string
	channelID      string
	userID         string
	actor          string
	operationID    string
	queuedAt       time.Time
}

// Notifier observes drained commands (via OnAck callback or ports.Bus
// sync.command.result subscription), publishes EventTypeMessageDelivered
// ("message.delivered") on ports.Bus, and delivers a late-delivery push via
// ports.Push while pruning unregistered tokens.
type Notifier struct {
	bus                 ports.Bus
	busLookup           func() ports.Bus
	push                ports.Push
	pushLookup          func() ports.Push
	pushTokens          ports.PushTokenRepo[corestore.PushToken]
	pushTokensLookup    func() ports.PushTokenRepo[corestore.PushToken]
	targetResolver      PushTargetResolver
	commandLookup       CommandLookup
	notifyTypes         map[string]struct{}
	claimWork           WorkClaimer
	claimWorkLookup     func() WorkClaimer
	releaseWork         WorkReleaser
	releaseWorkLookup   func() WorkReleaser
	onDelivered         func(ctx context.Context, ev MessageDeliveredEvent)
	busReconnectBackoff time.Duration
	clock               ports.Clock
	logger              *slog.Logger
	tracer              trace.Tracer

	mu       sync.Mutex
	tracked  map[commandKey]trackedQueueMeta
	notified map[commandKey]time.Time
}

// NewNotifier constructs a late-delivery Notifier from cfg.
func NewNotifier(cfg NotifierConfig) (*Notifier, error) {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	tp := cfg.TracerProvider
	if tp == nil {
		tp = tracenoop.NewTracerProvider()
	}
	backoff := cfg.BusReconnectBackoff
	if backoff <= 0 {
		backoff = defaultBusReconnectBackoff
	}

	types := make(map[string]struct{})
	if len(cfg.NotifyCommandTypes) == 0 {
		types[CommandSendMessage] = struct{}{}
		types[CommandSendChannelMessage] = struct{}{}
	} else {
		for _, t := range cfg.NotifyCommandTypes {
			if trimmed := strings.TrimSpace(t); trimmed != "" {
				types[trimmed] = struct{}{}
			}
		}
	}

	return &Notifier{
		bus:                 cfg.Bus,
		busLookup:           cfg.BusLookup,
		push:                cfg.Push,
		pushLookup:          cfg.PushLookup,
		pushTokens:          cfg.PushTokens,
		pushTokensLookup:    cfg.PushTokensLookup,
		targetResolver:      cfg.TargetResolver,
		commandLookup:       cfg.CommandLookup,
		notifyTypes:         types,
		claimWork:           cfg.ClaimWork,
		claimWorkLookup:     cfg.ClaimWorkLookup,
		releaseWork:         cfg.ReleaseWork,
		releaseWorkLookup:   cfg.ReleaseWorkLookup,
		onDelivered:         cfg.OnDelivered,
		busReconnectBackoff: backoff,
		clock:               clk,
		logger:              logger,
		tracer:              tp.Tracer("hugo/internal/cloud/offline/notify"),
		tracked:             make(map[commandKey]trackedQueueMeta),
		notified:            make(map[commandKey]time.Time),
	}, nil
}

func (n *Notifier) activeBus() ports.Bus {
	if n == nil {
		return nil
	}
	if n.busLookup != nil {
		if b := n.busLookup(); b != nil {
			return b
		}
	}
	return n.bus
}

func (n *Notifier) activePush() ports.Push {
	if n == nil {
		return nil
	}
	if n.pushLookup != nil {
		if p := n.pushLookup(); p != nil {
			return p
		}
	}
	return n.push
}

func (n *Notifier) activePushTokens() ports.PushTokenRepo[corestore.PushToken] {
	if n == nil {
		return nil
	}
	if n.pushTokensLookup != nil {
		if pt := n.pushTokensLookup(); pt != nil {
			return pt
		}
	}
	return n.pushTokens
}

// TrackQueued caches non-secret routing metadata for an enqueued command so
// late delivery correlation remains available even when a command result event
// arrives without full payload context.
func (n *Notifier) TrackQueued(accountID, deviceID string, cseq int64, payload QueuedCommandPayload) {
	if n == nil || strings.TrimSpace(accountID) == "" || strings.TrimSpace(deviceID) == "" || cseq <= 0 {
		return
	}
	key := commandKey{
		accountID: strings.TrimSpace(accountID),
		deviceID:  strings.TrimSpace(deviceID),
		cseq:      cseq,
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.tracked) >= maxTrackedCommands {
		var oldestKey commandKey
		var oldestAt time.Time
		for k, v := range n.tracked {
			if oldestKey.deviceID == "" || v.queuedAt.Before(oldestAt) {
				oldestKey = k
				oldestAt = v.queuedAt
			}
		}
		if oldestKey.deviceID != "" {
			delete(n.tracked, oldestKey)
		}
	}
	n.tracked[key] = trackedQueueMeta{
		botID:          payload.BotID,
		conversationID: payload.ConversationID,
		channelID:      payload.ChannelID,
		userID:         payload.UserID,
		actor:          payload.Actor,
		operationID:    payload.OperationID,
		queuedAt:       payload.QueuedAt.UTC(),
	}
}

// OnAck satisfies commands.QueueConfig.OnAck, emitting EventTypeMessageDelivered
// and sending late-delivery push notifications when a queued message command
// drains and is applied by the reconnected bot.
func (n *Notifier) OnAck(ctx context.Context, cmd ports.Command, ack commands.CommandAck) {
	if n == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// Detach from the bot stream's cancellation so a peer closing its stream
	// right after sending command.ack never aborts message.delivered or push.
	ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_ = n.HandleCommandAck(ackCtx, cmd, ack)
}

// HandleCommandAck processes one terminal command acknowledgment from
// commands.Queue. On an applied message command, it publishes
// EventTypeMessageDelivered on ports.Bus and sends late-delivery push
// notifications via ports.Push.
func (n *Notifier) HandleCommandAck(ctx context.Context, cmd ports.Command, ack commands.CommandAck) error {
	if n == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	accountID := firstNonEmpty(cmd.AccountID, ack.AccountID, tenantAccountFromCtx(ctx))
	deviceID := firstNonEmpty(cmd.DeviceID, ack.DeviceID)
	cseq := cmd.CSeq
	if cseq <= 0 {
		cseq = ack.CSeq
	}
	if accountID == "" {
		return ports.ErrMissingAccount
	}
	if deviceID == "" || cseq <= 0 {
		return fmt.Errorf("%w: device_id and positive cseq are required", ports.ErrInvalidInput)
	}
	acctCtx := ports.WithAccount(ctx, accountID)

	if _, shouldNotify := n.notifyTypes[strings.TrimSpace(cmd.Type)]; !shouldNotify {
		n.dropTracked(commandKey{accountID: accountID, deviceID: deviceID, cseq: cseq})
		return nil
	}

	// Rejected commands were NOT delivered: drop tracked metadata and never emit
	// message.delivered.
	status := ack.Status
	if status == "" {
		status = cmd.Status
	}
	if status != ports.CommandStatusApplied {
		meta := n.popTracked(commandKey{accountID: accountID, deviceID: deviceID, cseq: cseq})
		n.logNotify(acctCtx, slog.LevelInfo, accountID, meta.botID, "", "drain_rejected", deviceID, cseq)
		return nil
	}

	key := commandKey{accountID: accountID, deviceID: deviceID, cseq: cseq}
	claimed, err := n.claimNotification(acctCtx, key)
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}

	ev := n.buildDeliveredEvent(accountID, deviceID, cseq, cmd, ack)

	spanCtx, span := n.tracer.Start(acctCtx, "offline.notify.drain",
		trace.WithAttributes(
			attribute.String("account_id", accountID),
			attribute.String("device_id", deviceID),
			attribute.Int64("cseq", cseq),
		))
	if ev.BotID != "" {
		span.SetAttributes(attribute.String("bot_id", ev.BotID))
	}
	if ev.RunID != "" {
		span.SetAttributes(attribute.String("run_id", ev.RunID))
	}
	defer span.End()

	if err := n.publishDelivered(spanCtx, ev); err != nil {
		n.releaseClaim(acctCtx, key)
		span.RecordError(err)
		span.SetStatus(codes.Error, "bus_publish_failed")
		n.logNotify(spanCtx, slog.LevelWarn, accountID, ev.BotID, ev.RunID, "bus_error", deviceID, cseq)
		return err
	}

	if n.onDelivered != nil {
		n.onDelivered(spanCtx, ev)
	}

	n.logNotify(spanCtx, slog.LevelInfo, accountID, ev.BotID, ev.RunID, "delivered", deviceID, cseq)

	if err := n.sendPush(spanCtx, ev); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "push_failed")
		return err
	}
	return nil
}

// HandleResultEvent processes one commands.CommandResultEvent received from
// ports.Bus (commands.BusTopicCommandResult).
func (n *Notifier) HandleResultEvent(ctx context.Context, ev commands.CommandResultEvent) error {
	if n == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID := strings.TrimSpace(ev.AccountID)
	deviceID := strings.TrimSpace(ev.DeviceID)
	if accountID == "" || deviceID == "" || ev.CSeq <= 0 {
		return fmt.Errorf("%w: result event requires account_id, device_id, and positive cseq", ports.ErrInvalidInput)
	}
	acctCtx := ports.WithAccount(ctx, accountID)

	cmdType := strings.TrimSpace(ev.Type)
	if cmdType != "" {
		if _, shouldNotify := n.notifyTypes[cmdType]; !shouldNotify {
			n.dropTracked(commandKey{accountID: accountID, deviceID: deviceID, cseq: ev.CSeq})
			return nil
		}
	}

	cmd := ports.Command{
		AccountID: accountID,
		DeviceID:  deviceID,
		CSeq:      ev.CSeq,
		Type:      cmdType,
		Status:    ev.Status,
	}
	if n.commandLookup != nil {
		fetched, err := n.commandLookup(acctCtx, deviceID, ev.CSeq)
		if err != nil {
			n.logNotify(acctCtx, slog.LevelWarn, accountID, "", "", "command_lookup_error", deviceID, ev.CSeq)
			return fmt.Errorf("offline: lookup drained command (%s, %d): %w", deviceID, ev.CSeq, err)
		}
		cmd = fetched
		if cmd.AccountID == "" {
			cmd.AccountID = accountID
		}
		if cmd.DeviceID == "" {
			cmd.DeviceID = deviceID
		}
		if cmd.CSeq <= 0 {
			cmd.CSeq = ev.CSeq
		}
		if cmd.Type == "" {
			cmd.Type = cmdType
		}
	}

	return n.HandleCommandAck(acctCtx, cmd, commands.CommandAck{
		AccountID: accountID,
		DeviceID:  deviceID,
		CSeq:      ev.CSeq,
		Status:    ev.Status,
		Reason:    ev.Reason,
		Data:      ev.Data,
		AppliedAt: ev.AppliedAt,
	})
}

// Run subscribes to commands.BusTopicCommandResult on ports.Bus and processes
// drained command results until ctx is canceled. If ports.Bus is unavailable
// or closes transiently, Run backs off and resubscribes cleanly.
func (n *Notifier) Run(ctx context.Context) error {
	if n == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	backoff := n.busReconnectBackoff
	maxBackoff := 5 * time.Second
	if maxBackoff < backoff {
		maxBackoff = backoff
	}

	waitBackoff := func() bool {
		timer := time.NewTimer(backoff)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			return true
		}
	}

	for ctx.Err() == nil {
		bus := n.activeBus()
		if bus == nil {
			if !waitBackoff() {
				return ctx.Err()
			}
			continue
		}

		sub, err := bus.Subscribe(ctx, commands.BusTopicCommandResult)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			n.logNotify(ctx, slog.LevelWarn, "", "", "", "bus_subscribe_error", "", 0)
			if !waitBackoff() {
				return ctx.Err()
			}
			continue
		}

		backoff = n.busReconnectBackoff
		closed := false
		for !closed {
			select {
			case <-ctx.Done():
				_ = sub.Unsubscribe()
				return ctx.Err()
			case msg, ok := <-sub.Messages():
				if !ok {
					_ = sub.Unsubscribe()
					closed = true
					break
				}
				var resEv commands.CommandResultEvent
				if err := json.Unmarshal(msg.Payload, &resEv); err != nil {
					continue
				}
				_ = n.HandleResultEvent(ctx, resEv)
			}
		}

		if !waitBackoff() {
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (n *Notifier) buildDeliveredEvent(
	accountID, deviceID string,
	cseq int64,
	cmd ports.Command,
	ack commands.CommandAck,
) MessageDeliveredEvent {
	key := commandKey{accountID: accountID, deviceID: deviceID, cseq: cseq}
	tracked := n.popTracked(key)

	var payload QueuedCommandPayload
	if len(cmd.Payload) > 0 {
		_ = json.Unmarshal(cmd.Payload, &payload)
	}

	type ackResultData struct {
		RunID          string `json:"run_id"`
		MessageID      string `json:"message_id"`
		BotID          string `json:"bot_id"`
		ConversationID string `json:"conversation_id"`
		ChannelID      string `json:"channel_id"`
	}
	var ackData ackResultData
	if len(ack.Data) > 0 {
		_ = json.Unmarshal(ack.Data, &ackData)
	} else if len(cmd.Result) > 0 {
		var resPayload commands.CommandResultPayload
		if err := json.Unmarshal(cmd.Result, &resPayload); err == nil && len(resPayload.Data) > 0 {
			_ = json.Unmarshal(resPayload.Data, &ackData)
		}
	}

	actor := firstNonEmpty(payload.Actor, tracked.actor)
	userID := firstNonEmpty(payload.UserID, tracked.userID)
	if userID == "" && strings.HasPrefix(actor, "user:") {
		userID = strings.TrimPrefix(actor, "user:")
	}

	queuedAt := payload.QueuedAt.UTC()
	if queuedAt.IsZero() {
		queuedAt = tracked.queuedAt.UTC()
	}
	if queuedAt.IsZero() && !cmd.CreatedAt.IsZero() {
		queuedAt = cmd.CreatedAt.UTC()
	}

	deliveredAt := ack.AppliedAt.UTC()
	if deliveredAt.IsZero() {
		deliveredAt = n.clock.Now().UTC()
	}

	return MessageDeliveredEvent{
		Type:           EventTypeMessageDelivered,
		AccountID:      accountID,
		DeviceID:       deviceID,
		BotID:          firstNonEmpty(ackData.BotID, payload.BotID, tracked.botID),
		ConversationID: firstNonEmpty(ackData.ConversationID, payload.ConversationID, tracked.conversationID),
		ChannelID:      firstNonEmpty(ackData.ChannelID, payload.ChannelID, tracked.channelID),
		RunID:          firstNonEmpty(ackData.RunID, payload.RunID),
		MessageID:      strings.TrimSpace(ackData.MessageID),
		UserID:         userID,
		CSeq:           cseq,
		QueuedAt:       queuedAt,
		DeliveredAt:    deliveredAt,
		LateDelivery:   true,
	}
}

func (n *Notifier) publishDelivered(ctx context.Context, ev MessageDeliveredEvent) error {
	bus := n.activeBus()
	if bus == nil {
		return nil
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("offline: marshal message.delivered: %w", err)
	}
	return bus.Publish(ctx, EventTypeMessageDelivered, raw)
}

func (n *Notifier) sendPush(ctx context.Context, ev MessageDeliveredEvent) error {
	pushSender := n.activePush()
	if pushSender == nil {
		return nil
	}
	pushTokens := n.activePushTokens()

	targets, err := n.resolvePushTargets(ctx, ev)
	if err != nil {
		n.logNotify(ctx, slog.LevelWarn, ev.AccountID, ev.BotID, ev.RunID, "push_resolve_error", ev.DeviceID, ev.CSeq)
		return err
	}
	if len(targets) == 0 {
		n.logNotify(ctx, slog.LevelInfo, ev.AccountID, ev.BotID, ev.RunID, "no_push_tokens", ev.DeviceID, ev.CSeq)
		return nil
	}

	spanCtx, span := n.tracer.Start(ctx, "offline.notify.push",
		trace.WithAttributes(
			attribute.String("account_id", ev.AccountID),
			attribute.String("device_id", ev.DeviceID),
			attribute.Int("target_count", len(targets)),
		))
	defer span.End()

	data := map[string]string{
		"event":         EventTypeMessageDelivered,
		"device_id":     ev.DeviceID,
		"cseq":          strconv.FormatInt(ev.CSeq, 10),
		"late_delivery": "true",
	}
	if ev.BotID != "" {
		data["bot_id"] = ev.BotID
	}
	if ev.ConversationID != "" {
		data["conversation_id"] = ev.ConversationID
	}
	if ev.ChannelID != "" {
		data["channel_id"] = ev.ChannelID
	}
	if ev.RunID != "" {
		data["run_id"] = ev.RunID
	}
	if ev.MessageID != "" {
		data["message_id"] = ev.MessageID
	}

	collapseKey := fmt.Sprintf("%s:%s:%s", EventTypeMessageDelivered, ev.BotID, firstNonEmpty(ev.ConversationID, ev.ChannelID, ev.DeviceID))

	var sendErrs []error
	sentCount := 0
	for i, target := range targets {
		tokenID := strings.TrimSpace(target.TokenID)
		if tokenID == "" {
			tokenID = strconv.Itoa(i)
		}
		idemKey := fmt.Sprintf("offline:delivered:%s:%s:%d:%s", ev.AccountID, ev.DeviceID, ev.CSeq, tokenID)
		msg := ports.PushMessage{
			AccountID:      ev.AccountID,
			UserID:         firstNonEmpty(target.UserID, ev.UserID),
			DeviceID:       ev.DeviceID,
			Platform:       target.Platform,
			Token:          target.Token,
			Title:          DefaultPushTitle,
			Body:           DefaultPushBody,
			Category:       EventTypeMessageDelivered,
			CollapseKey:    collapseKey,
			IdempotencyKey: idemKey,
			Data:           cloneStringMap(data),
		}
		_, sendErr := pushSender.Send(spanCtx, msg)
		if sendErr == nil {
			sentCount++
			continue
		}
		if errors.Is(sendErr, ports.ErrPushTokenUnregistered) {
			if pushTokens != nil && strings.TrimSpace(target.TokenID) != "" {
				_ = pushTokens.Delete(spanCtx, strings.TrimSpace(target.TokenID))
			}
			n.logNotify(spanCtx, slog.LevelInfo, ev.AccountID, ev.BotID, ev.RunID, "push_token_pruned", ev.DeviceID, ev.CSeq)
			continue
		}
		sendErrs = append(sendErrs, sendErr)
	}

	if sentCount > 0 {
		n.logNotify(spanCtx, slog.LevelInfo, ev.AccountID, ev.BotID, ev.RunID, "push_sent", ev.DeviceID, ev.CSeq)
	}
	if len(sendErrs) > 0 {
		n.logNotify(spanCtx, slog.LevelWarn, ev.AccountID, ev.BotID, ev.RunID, "push_error", ev.DeviceID, ev.CSeq)
		return errors.Join(sendErrs...)
	}
	return nil
}

func (n *Notifier) resolvePushTargets(ctx context.Context, ev MessageDeliveredEvent) ([]PushTarget, error) {
	// Fail closed: user-scoped message notifications MUST never broadcast across
	// every user in ev.AccountID when the originating UserID is absent.
	targetUserID := strings.TrimSpace(ev.UserID)
	if targetUserID == "" {
		n.logNotify(ctx, slog.LevelInfo, ev.AccountID, ev.BotID, ev.RunID, "push_skipped_no_user", ev.DeviceID, ev.CSeq)
		return nil, nil
	}

	if n.targetResolver != nil {
		raw, err := n.targetResolver(ctx, ev)
		if err != nil {
			return nil, err
		}
		out := make([]PushTarget, 0, len(raw))
		for _, t := range raw {
			if strings.TrimSpace(t.Token) == "" {
				continue
			}
			if uid := strings.TrimSpace(t.UserID); uid != "" && uid != targetUserID {
				continue
			}
			out = append(out, t)
		}
		return out, nil
	}
	pushTokens := n.activePushTokens()
	if pushTokens == nil {
		return nil, nil
	}

	var (
		out    []PushTarget
		cursor string
	)
	for {
		page, err := pushTokens.List(ctx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Cursor: cursor,
		})
		if err != nil {
			return nil, err
		}
		for _, pt := range page.Items {
			// Strict tenant and user isolation: never broadcast to another account
			// or to a different user within the same account.
			if pt.AccountID != "" && pt.AccountID != ev.AccountID {
				continue
			}
			if strings.TrimSpace(pt.UserID) != targetUserID {
				continue
			}
			if strings.TrimSpace(pt.Token) == "" {
				continue
			}
			platform, ok := parsePushPlatform(pt.Platform)
			if !ok {
				continue
			}
			out = append(out, PushTarget{
				TokenID:  strings.TrimSpace(pt.ID),
				UserID:   strings.TrimSpace(pt.UserID),
				Platform: platform,
				Token:    pt.Token,
			})
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return out, nil
}

func (n *Notifier) activeClaimWork() WorkClaimer {
	if n == nil {
		return nil
	}
	if n.claimWorkLookup != nil {
		if fn := n.claimWorkLookup(); fn != nil {
			return fn
		}
	}
	return n.claimWork
}

func (n *Notifier) activeReleaseWork() WorkReleaser {
	if n == nil {
		return nil
	}
	if n.releaseWorkLookup != nil {
		if fn := n.releaseWorkLookup(); fn != nil {
			return fn
		}
	}
	return n.releaseWork
}

func ackClaimKey(key commandKey) string {
	return fmt.Sprintf("offline:ack:%s:%s:%d", key.accountID, key.deviceID, key.cseq)
}

func (n *Notifier) claimNotification(ctx context.Context, key commandKey) (bool, error) {
	now := n.clock.Now().UTC()
	if claimWork := n.activeClaimWork(); claimWork != nil {
		n.mu.Lock()
		if ts, exists := n.notified[key]; exists && now.Sub(ts) < defaultDedupTTL {
			n.mu.Unlock()
			return false, nil
		}
		n.mu.Unlock()

		claimKey := ackClaimKey(key)
		ok, err := claimWork(ctx, claimKey)
		if err != nil || !ok {
			return ok, err
		}
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	if ts, exists := n.notified[key]; exists && now.Sub(ts) < defaultDedupTTL {
		return false, nil
	}
	if len(n.notified) >= maxTrackedCommands {
		for k, ts := range n.notified {
			if now.Sub(ts) >= defaultDedupTTL {
				delete(n.notified, k)
			}
		}
		if len(n.notified) >= maxTrackedCommands {
			var oldestKey commandKey
			var oldestAt time.Time
			for k, ts := range n.notified {
				if oldestKey.deviceID == "" || ts.Before(oldestAt) {
					oldestKey = k
					oldestAt = ts
				}
			}
			if oldestKey.deviceID != "" {
				delete(n.notified, oldestKey)
			}
		}
	}
	n.notified[key] = now
	return true, nil
}

func (n *Notifier) releaseClaim(ctx context.Context, key commandKey) {
	n.mu.Lock()
	delete(n.notified, key)
	n.mu.Unlock()

	if releaseWork := n.activeReleaseWork(); releaseWork != nil {
		baseCtx := ctx
		if baseCtx == nil {
			baseCtx = ports.WithAccount(context.Background(), key.accountID)
		}
		relCtx, cancel := context.WithTimeout(context.WithoutCancel(baseCtx), 2*time.Second)
		defer cancel()
		releaseWork(relCtx, ackClaimKey(key))
	}
}

func (n *Notifier) popTracked(key commandKey) trackedQueueMeta {
	n.mu.Lock()
	defer n.mu.Unlock()
	meta := n.tracked[key]
	delete(n.tracked, key)
	return meta
}

func (n *Notifier) dropTracked(key commandKey) {
	n.mu.Lock()
	delete(n.tracked, key)
	n.mu.Unlock()
}

func (n *Notifier) logNotify(
	ctx context.Context,
	level slog.Level,
	accountID, botID, runID, outcome, deviceID string,
	cseq int64,
) {
	if n == nil || n.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	}
	if deviceID != "" {
		attrs = append(attrs, slog.String("device_id", deviceID))
	}
	if cseq > 0 {
		attrs = append(attrs, slog.Int64("cseq", cseq))
	}
	n.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

func parsePushPlatform(raw string) (ports.PushPlatform, bool) {
	switch ports.PushPlatform(strings.ToLower(strings.TrimSpace(raw))) {
	case ports.PushPlatformAPNs:
		return ports.PushPlatformAPNs, true
	case ports.PushPlatformFCM:
		return ports.PushPlatformFCM, true
	case ports.PushPlatformWeb:
		return ports.PushPlatformWeb, true
	default:
		return "", false
	}
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

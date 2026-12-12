// Package eventlog implements hugod's local SQLite event log, monotonic
// per-device sequencing, delta folding into finalized messages, per-bot lease
// fencing, sync-lag telemetry, and in-process cursor-replaying fan-out
// (docs/spec/EVENTS.md, docs/spec/DOMAIN-FLOWS.md F4/F5).
package eventlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultDeviceID is used when hugod initializes the local event log before
	// device linking has assigned a permanent cloud device ULID.
	DefaultDeviceID = "hugod-local"

	// DefaultBatchCount is the default maximum number of events returned per
	// outbox sync batch (docs/spec/DOMAIN-FLOWS.md F4).
	DefaultBatchCount = 500

	// DefaultBatchBytes is the default maximum serialized payload budget per
	// outbox sync batch (1 MiB, docs/spec/DOMAIN-FLOWS.md F4).
	DefaultBatchBytes = 1 << 20

	defaultLagTickInterval = 15 * time.Second
	wireFlushTimeout       = 2 * time.Second
	maxBusyRetries         = 12
)

var (
	// ErrStaleFence indicates an attempt to append an event or set a bot fence
	// with a fencing epoch lower than the bot's current active fence.
	ErrStaleFence = fmt.Errorf("%w: stale fence", ports.ErrConflict)

	// ErrClosed indicates an operation was attempted on a closed event log.
	ErrClosed = errors.New("eventlog: log is closed")

	// ErrSlowConsumer indicates a live subscriber fell behind MaxQueueSize and
	// was closed so it can reconnect and replay from its last received cursor.
	ErrSlowConsumer = errors.New("eventlog: subscriber queue overflow")
)

// SQLQuerier abstracts *sql.DB and *sql.Tx for transactional queries.
type SQLQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Config configures a local SQLite-backed bot event Log.
type Config struct {
	// DeviceID identifies the publishing device in emitted EventEnvelopes.
	// Defaults to DefaultDeviceID when empty.
	DeviceID string

	// DefaultFence is the fallback lease fence epoch used for bots with no
	// explicit row in bot_fences yet. Must be non-negative.
	DefaultFence int64

	// Clock supplies timestamps for event recording and sync lag calculation.
	// Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger receives structured run.run_events records (never message content
	// or secret material). Defaults to a HUGO JSON logger when nil.
	Logger *slog.Logger

	// Telemetry optionally supplies hugod's OTel providers so hugo.sync.lag_seconds
	// uses the service's stamped MeterProvider.
	Telemetry *telemetry.Providers

	// SyncLagGauge optionally overrides the hugo.sync.lag_seconds instrument.
	SyncLagGauge *telemetry.Float64Gauge

	// TxExtractor optionally resolves an enclosing *sql.Tx stored in ctx by an
	// external transaction manager.
	TxExtractor func(ctx context.Context) (*sql.Tx, bool)
}

// AppendRequest specifies an event to persist to the bot event log.
type AppendRequest struct {
	// Event is a concrete generated AsyncAPI payload from api/gen.
	Event gen.HugoEvent

	// BotID optionally scopes the event to a bot ULID (used for fence lookup
	// and fan-out filtering). Auto-populated from typed event payloads when empty.
	BotID string

	// ConversationID optionally scopes the event to a conversation ULID.
	// Auto-populated from typed event payloads when empty.
	ConversationID string

	// RunID optionally scopes the event to a run ULID (required for delta folding).
	// Auto-populated from typed event payloads when empty.
	RunID string

	// Fence optionally asserts an explicit lease fence epoch. When nil, Append
	// stamps the bot's current stored fence. When non-nil and lower than the
	// bot's current fence, Append fails with ErrStaleFence.
	Fence *int64

	// At optionally overrides the recorded UTC timestamp. Defaults to Clock.Now().
	At time.Time
}

// ListFilter configures cursor-based reads from the local event log.
type ListFilter struct {
	// BotID optionally restricts results to events matching this bot ULID.
	BotID string

	// ConversationID optionally restricts results to events matching this
	// conversation ULID.
	ConversationID string

	// SinceSeq returns events strictly after this sequence number (seq > SinceSeq).
	// Must be non-negative.
	SinceSeq int64

	// Limit caps the number of returned events (defaults to DefaultBatchCount).
	Limit int
}

type logTxKey struct{}
type externalTxKey struct{}

type logTxState struct {
	log        *Log
	tx         *sql.Tx
	pending    []committedEvent
	dirtyLag   bool
	savepoints int
}

type externalTxState struct {
	tx      *sql.Tx
	mu      sync.Mutex
	pending []externalPending
}

type externalPending struct {
	log *Log
	ev  committedEvent
}

type committedEvent struct {
	env gen.EventEnvelope
}

// Log owns the bot's local SQLite event log, monotonic sequence allocation,
// delta folding into finalized messages, per-bot lease fencing, outbox ack
// tracking, sync-lag telemetry, and in-process fan-out hub.
type Log struct {
	db           *sql.DB
	deviceID     string
	defaultFence int64
	clock        ports.Clock
	logger       *slog.Logger
	syncLag      telemetry.Float64Gauge
	txExtractor  func(context.Context) (*sql.Tx, bool)
	hub          *Hub

	writeMu sync.Mutex
	closed  atomic.Bool
}

var _ ports.Tx = (*Log)(nil)

// New creates a bot event Log over db and idempotently initializes its local
// SQLite schema (event_seq, events, bot_fences).
func New(ctx context.Context, db *sql.DB, cfg Config) (*Log, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: sqlite db must not be nil", ports.ErrInvalidInput)
	}
	if cfg.DefaultFence < 0 {
		return nil, fmt.Errorf("%w: default fence must be non-negative", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	deviceID := strings.TrimSpace(cfg.DeviceID)
	if deviceID == "" {
		deviceID = DefaultDeviceID
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	logger := cfg.Logger
	if logger == nil {
		if cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
			logger = cfg.Telemetry.Logger
		} else {
			logger = telemetry.NewLogger(app.ServiceName, telemetry.WithDisableOTelLogBridge())
		}
	}

	var syncLag telemetry.Float64Gauge
	switch {
	case cfg.SyncLagGauge != nil:
		syncLag = *cfg.SyncLagGauge
	case cfg.Telemetry != nil && cfg.Telemetry.Instruments != nil:
		syncLag = cfg.Telemetry.Instruments.SyncLagSeconds
	}

	l := &Log{
		db:           db,
		deviceID:     deviceID,
		defaultFence: cfg.DefaultFence,
		clock:        clk,
		logger:       logger,
		syncLag:      syncLag,
		txExtractor:  cfg.TxExtractor,
		hub:          NewHub(),
	}

	if err := l.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	return l, nil
}

// EnsureSchema idempotently creates the local SQLite outbox tables and indexes.
func (l *Log) EnsureSchema(ctx context.Context) error {
	if l == nil || l.db == nil {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS event_seq (
			id       INTEGER PRIMARY KEY CHECK (id = 1),
			next_seq INTEGER NOT NULL
		)`,
		`INSERT OR IGNORE INTO event_seq (id, next_seq) VALUES (1, 0)`,
		`CREATE TABLE IF NOT EXISTS events (
			seq             INTEGER PRIMARY KEY,
			account_id      TEXT NOT NULL,
			device_id       TEXT NOT NULL,
			fence           INTEGER NOT NULL,
			type            TEXT NOT NULL,
			at              TEXT NOT NULL,
			at_ns           INTEGER NOT NULL,
			bot_id          TEXT NOT NULL DEFAULT '',
			conversation_id TEXT NOT NULL DEFAULT '',
			run_id          TEXT NOT NULL DEFAULT '',
			data            TEXT NOT NULL,
			payload         TEXT NOT NULL,
			payload_bytes   INTEGER NOT NULL,
			folded          INTEGER NOT NULL DEFAULT 0,
			acked           INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_events_account_seq ON events (account_id, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_events_bot_seq ON events (account_id, bot_id, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_events_conv_seq ON events (account_id, conversation_id, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_events_run_delta ON events (account_id, run_id, type, folded, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_events_unacked ON events (account_id, acked, folded, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_events_unacked_global ON events (acked, folded, at_ns)`,
		`CREATE TABLE IF NOT EXISTS bot_fences (
			account_id TEXT NOT NULL,
			bot_id     TEXT NOT NULL,
			fence      INTEGER NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (account_id, bot_id)
		)`,
	}

	l.writeMu.Lock()
	defer l.writeMu.Unlock()

	for _, stmt := range stmts {
		if _, err := l.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("eventlog: ensure schema: %w", err)
		}
	}
	return nil
}

// Close stops active local subscriptions and rejects further appends or
// subscriptions. Close is idempotent and does not close the caller-owned *sql.DB.
func (l *Log) Close() error {
	if l == nil {
		return nil
	}
	if l.closed.Swap(true) {
		return nil
	}
	l.hub.Close()
	return nil
}

// WithTx binds a caller-managed *sql.Tx onto ctx so Append participates
// atomically in that transaction. The caller MUST invoke the returned flush
// function immediately after tx.Commit() succeeds so live subscribers and
// sync-lag telemetry observe committed events without emitting rolled-back ones.
func WithTx(ctx context.Context, tx *sql.Tx) (context.Context, func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	if tx == nil {
		return ctx, func() {}
	}
	state := &externalTxState{tx: tx}
	derived := context.WithValue(ctx, externalTxKey{}, state)
	flush := func() {
		state.mu.Lock()
		items := state.pending
		state.pending = nil
		state.mu.Unlock()
		if len(items) == 0 {
			return
		}
		sort.SliceStable(items, func(i, j int) bool {
			return items[i].ev.env.Seq < items[j].ev.env.Seq
		})
		seenLogs := make(map[*Log]struct{}, 1)
		for _, item := range items {
			if item.log == nil {
				continue
			}
			item.log.hub.Publish(item.ev.env)
			item.log.logEvent(ctx, item.ev.env, "appended")
			seenLogs[item.log] = struct{}{}
		}
		for lg := range seenLogs {
			_, _ = lg.RecordSyncLag(context.WithoutCancel(ctx))
		}
	}
	return derived, flush
}

// InTx executes fn inside an atomic SQLite transaction serialized by this Log.
// Nested InTx calls use SQLite SAVEPOINTs so an inner error or panic rolls back
// only the inner work and discards its uncommitted fan-out events. Live fan-out
// and sync-lag telemetry run only after the outermost Commit succeeds.
func (l *Log) InTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if fn == nil {
		return nil
	}
	if l == nil || l.closed.Load() {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// Nested InTx on the same Log: use a SAVEPOINT and truncate pending fan-out on failure.
	if existing, ok := ctx.Value(logTxKey{}).(*logTxState); ok && existing != nil && existing.log == l {
		existing.savepoints++
		spName := fmt.Sprintf("eventlog_sp_%d", existing.savepoints)
		pendingBefore := len(existing.pending)
		dirtyLagBefore := existing.dirtyLag
		if _, spErr := existing.tx.ExecContext(ctx, "SAVEPOINT "+spName); spErr != nil {
			return fmt.Errorf("eventlog: create savepoint: %w", spErr)
		}
		defer func() {
			if rec := recover(); rec != nil {
				existing.pending = existing.pending[:pendingBefore]
				existing.dirtyLag = dirtyLagBefore
				_, _ = existing.tx.ExecContext(context.Background(), "ROLLBACK TO SAVEPOINT "+spName)
				_, _ = existing.tx.ExecContext(context.Background(), "RELEASE SAVEPOINT "+spName)
				panic(rec)
			}
			if err != nil {
				existing.pending = existing.pending[:pendingBefore]
				existing.dirtyLag = dirtyLagBefore
				_, _ = existing.tx.ExecContext(context.Background(), "ROLLBACK TO SAVEPOINT "+spName)
				_, _ = existing.tx.ExecContext(context.Background(), "RELEASE SAVEPOINT "+spName)
				return
			}
			if _, relErr := existing.tx.ExecContext(ctx, "RELEASE SAVEPOINT "+spName); relErr != nil {
				err = fmt.Errorf("eventlog: release savepoint: %w", relErr)
			}
		}()
		err = fn(ctx)
		return err
	}

	l.writeMu.Lock()
	if l.closed.Load() {
		l.writeMu.Unlock()
		return ErrClosed
	}

	tx, beginErr := beginSQLiteTx(ctx, l.db)
	if beginErr != nil {
		l.writeMu.Unlock()
		return fmt.Errorf("eventlog: begin tx: %w", beginErr)
	}

	state := &logTxState{log: l, tx: tx}
	committed := false
	defer func() {
		if rec := recover(); rec != nil {
			if !committed {
				_ = tx.Rollback()
				l.writeMu.Unlock()
			}
			panic(rec)
		}
		if !committed {
			_ = tx.Rollback()
			l.writeMu.Unlock()
		}
	}()

	txCtx := context.WithValue(ctx, logTxKey{}, state)
	if err = fn(txCtx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("eventlog: commit tx: %w", err)
	}
	committed = true

	// Fan out while still holding writeMu so concurrent commits always reach
	// hub subscribers in strictly ascending seq order; hub.Publish is
	// non-blocking and never acquires writeMu.
	pending := state.pending
	for _, item := range pending {
		l.hub.Publish(item.env)
	}
	l.writeMu.Unlock()

	if len(pending) > 0 {
		for _, item := range pending {
			l.logEvent(ctx, item.env, "appended")
		}
	}
	if len(pending) > 0 || state.dirtyLag {
		_, _ = l.RecordSyncLag(context.WithoutCancel(ctx))
	}
	return nil
}

// Append persists req.Event in SQLite with the next monotonic per-device seq,
// folds un-folded run.delta rows into finalized assistant message.created
// events inside the same transaction, stamps the bot's current lease fence,
// fans out post-commit to local subscribers, and updates hugo.sync.lag_seconds.
func (l *Log) Append(ctx context.Context, req AppendRequest) (gen.EventEnvelope, error) {
	if l == nil || l.closed.Load() {
		return gen.EventEnvelope{}, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.EventEnvelope{}, err
	}
	if isNilEvent(req.Event) {
		return gen.EventEnvelope{}, fmt.Errorf("%w: event must not be nil", ports.ErrInvalidInput)
	}
	evType := req.Event.Type()
	if !gen.IsKnownEventType(evType) {
		return gen.EventEnvelope{}, fmt.Errorf("%w: %q", gen.ErrUnknownEvent, evType)
	}
	if req.Fence != nil && *req.Fence < 0 {
		return gen.EventEnvelope{}, fmt.Errorf("%w: fence must be non-negative", ports.ErrInvalidInput)
	}

	botID, convID, runID := resolveScopeIDs(req)
	at := req.At.UTC()
	if at.IsZero() {
		at = l.clock.Now().UTC()
	}

	// Case 1: Participating inside Log.InTx.
	if state, ok := ctx.Value(logTxKey{}).(*logTxState); ok && state != nil && state.log == l {
		env, err := l.appendLocked(ctx, state.tx, accountID, botID, convID, runID, req.Fence, at, req.Event)
		if err != nil {
			return gen.EventEnvelope{}, err
		}
		state.pending = append(state.pending, committedEvent{env: env})
		return env, nil
	}

	// Case 2: Participating inside caller-managed WithTx(ctx, tx).
	if ext, ok := ctx.Value(externalTxKey{}).(*externalTxState); ok && ext != nil && ext.tx != nil {
		env, err := l.appendLocked(ctx, ext.tx, accountID, botID, convID, runID, req.Fence, at, req.Event)
		if err != nil {
			return gen.EventEnvelope{}, err
		}
		ext.mu.Lock()
		ext.pending = append(ext.pending, externalPending{log: l, ev: committedEvent{env: env}})
		ext.mu.Unlock()
		return env, nil
	}

	// Case 3: External transaction resolved via configured TxExtractor.
	if l.txExtractor != nil {
		if extTx, ok := l.txExtractor(ctx); ok && extTx != nil {
			return l.appendLocked(ctx, extTx, accountID, botID, convID, runID, req.Fence, at, req.Event)
		}
	}

	// Case 4: Standalone append wrapped in its own atomic InTx.
	var out gen.EventEnvelope
	err = l.InTx(ctx, func(txCtx context.Context) error {
		state := txCtx.Value(logTxKey{}).(*logTxState)
		env, appendErr := l.appendLocked(txCtx, state.tx, accountID, botID, convID, runID, req.Fence, at, req.Event)
		if appendErr != nil {
			return appendErr
		}
		state.pending = append(state.pending, committedEvent{env: env})
		out = env
		return nil
	})
	if err != nil {
		return gen.EventEnvelope{}, err
	}
	return out, nil
}

func (l *Log) appendLocked(
	ctx context.Context,
	q SQLQuerier,
	accountID, botID, convID, runID string,
	reqFence *int64,
	at time.Time,
	ev gen.HugoEvent,
) (gen.EventEnvelope, error) {
	currentFence, err := l.readFence(ctx, q, accountID, botID)
	if err != nil {
		return gen.EventEnvelope{}, err
	}
	fence := currentFence
	if reqFence != nil {
		if *reqFence < currentFence {
			return gen.EventEnvelope{}, fmt.Errorf("%w: got %d, current %d", ErrStaleFence, *reqFence, currentFence)
		}
		fence = *reqFence
	}

	effectiveEvent := ev
	if msgEv, isMsg := extractMessageCreated(ev); isMsg && runID != "" && (msgEv.Role == "" || msgEv.Role == string(ports.RoleAssistant)) {
		deltas, deltaSeqs, err := loadUnfoldedDeltas(ctx, q, accountID, runID)
		if err != nil {
			return gen.EventEnvelope{}, err
		}
		if len(deltaSeqs) > 0 {
			if msgEv.Role == "" {
				msgEv.Role = string(ports.RoleAssistant)
			}
			if len(msgEv.Blocks) == 0 {
				msgEv.Blocks = FoldDeltas(deltas)
			}
			if msgEv.ConversationID == "" && convID != "" {
				msgEv.ConversationID = convID
			}
			if msgEv.RunID == "" {
				msgEv.RunID = runID
			}
			if err := markDeltasFolded(ctx, q, accountID, runID); err != nil {
				return gen.EventEnvelope{}, err
			}
			effectiveEvent = msgEv
		}
	}

	var seq int64
	if err := q.QueryRowContext(ctx, `
		UPDATE event_seq
		SET next_seq = next_seq + 1
		WHERE id = 1
		RETURNING next_seq
	`).Scan(&seq); err != nil {
		return gen.EventEnvelope{}, fmt.Errorf("eventlog: allocate seq: %w", err)
	}

	env := gen.EventEnvelope{
		Type:           effectiveEvent.Type(),
		AccountID:      accountID,
		DeviceID:       l.deviceID,
		Seq:            seq,
		Fence:          fence,
		At:             at.UTC(),
		BotID:          botID,
		ConversationID: convID,
		RunID:          runID,
	}

	encoded, err := gen.EncodeEventEnvelope(env, effectiveEvent)
	if err != nil {
		return gen.EventEnvelope{}, fmt.Errorf("eventlog: encode envelope: %w", err)
	}
	dataJSON, err := json.Marshal(effectiveEvent)
	if err != nil {
		return gen.EventEnvelope{}, fmt.Errorf("eventlog: marshal event data: %w", err)
	}
	env.Data = dataJSON

	if _, err := q.ExecContext(ctx, `
		INSERT INTO events (
			seq, account_id, device_id, fence, type, at, at_ns,
			bot_id, conversation_id, run_id, data, payload, payload_bytes,
			folded, acked
		) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, 0, 0)
	`,
		env.Seq,
		env.AccountID,
		env.DeviceID,
		env.Fence,
		env.Type,
		env.At.UTC().Format(time.RFC3339Nano),
		env.At.UTC().UnixNano(),
		env.BotID,
		env.ConversationID,
		env.RunID,
		string(dataJSON),
		string(encoded),
		len(encoded),
	); err != nil {
		return gen.EventEnvelope{}, fmt.Errorf("eventlog: insert event: %w", err)
	}

	return env, nil
}

// SetFence records the active lease fence epoch for botID within the context's
// account. Fences are strictly monotonic per bot; attempting to regress below
// the stored fence fails with ErrStaleFence.
func (l *Log) SetFence(ctx context.Context, botID string, fence int64) error {
	if l == nil || l.closed.Load() {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if fence < 0 {
		return fmt.Errorf("%w: fence must be non-negative", ports.ErrInvalidInput)
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return fmt.Errorf("%w: bot_id must not be empty", ports.ErrInvalidInput)
	}

	execSet := func(q SQLQuerier) error {
		cur, err := l.readFence(ctx, q, accountID, botID)
		if err != nil {
			return err
		}
		if fence < cur {
			return fmt.Errorf("%w: cannot regress fence from %d to %d", ErrStaleFence, cur, fence)
		}
		now := l.clock.Now().UTC().Format(time.RFC3339Nano)
		if _, err := q.ExecContext(ctx, `
			INSERT INTO bot_fences (account_id, bot_id, fence, updated_at)
			VALUES (?1, ?2, ?3, ?4)
			ON CONFLICT(account_id, bot_id) DO UPDATE SET
				fence = excluded.fence,
				updated_at = excluded.updated_at
		`, accountID, botID, fence, now); err != nil {
			return fmt.Errorf("eventlog: set fence: %w", err)
		}
		return nil
	}

	if q, inTx := l.activeTxQuerier(ctx); inTx {
		return execSet(q)
	}
	return l.InTx(ctx, func(txCtx context.Context) error {
		state := txCtx.Value(logTxKey{}).(*logTxState)
		return execSet(state.tx)
	})
}

// CurrentFence returns the active lease fence epoch for botID within the
// context's account, or DefaultFence if none has been recorded yet.
func (l *Log) CurrentFence(ctx context.Context, botID string) (int64, error) {
	if l == nil || l.closed.Load() {
		return 0, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	q, _ := l.activeTxQuerier(ctx)
	return l.readFence(ctx, q, accountID, strings.TrimSpace(botID))
}

func (l *Log) readFence(ctx context.Context, q SQLQuerier, accountID, botID string) (int64, error) {
	var fence int64
	err := q.QueryRowContext(ctx, `
		SELECT fence
		FROM bot_fences
		WHERE account_id = ?1 AND bot_id = ?2
	`, accountID, botID).Scan(&fence)
	if errors.Is(err, sql.ErrNoRows) {
		return l.defaultFence, nil
	}
	if err != nil {
		return 0, fmt.Errorf("eventlog: read fence: %w", err)
	}
	return fence, nil
}

// Get fetches a single event by seq scoped to the context's account. Events
// owned by another account return ports.ErrNotFound.
func (l *Log) Get(ctx context.Context, seq int64) (gen.EventEnvelope, error) {
	if l == nil || l.closed.Load() {
		return gen.EventEnvelope{}, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.EventEnvelope{}, err
	}
	if seq <= 0 {
		return gen.EventEnvelope{}, ports.ErrNotFound
	}
	q, _ := l.activeTxQuerier(ctx)
	var payload string
	err = q.QueryRowContext(ctx, `
		SELECT payload
		FROM events
		WHERE account_id = ?1 AND seq = ?2
	`, accountID, seq).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return gen.EventEnvelope{}, ports.ErrNotFound
	}
	if err != nil {
		return gen.EventEnvelope{}, fmt.Errorf("eventlog: get seq %d: %w", seq, err)
	}
	var env gen.EventEnvelope
	if err := json.Unmarshal([]byte(payload), &env); err != nil {
		return gen.EventEnvelope{}, fmt.Errorf("eventlog: decode seq %d: %w", seq, err)
	}
	return env, nil
}

// ListAfter returns committed events matching f with seq > f.SinceSeq ordered
// by seq ascending, strictly scoped to the context's account.
func (l *Log) ListAfter(ctx context.Context, f ListFilter) ([]gen.EventEnvelope, error) {
	if l == nil || l.closed.Load() {
		return nil, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if f.SinceSeq < 0 {
		return nil, fmt.Errorf("%w: since_seq must be non-negative", ports.ErrInvalidInput)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = DefaultBatchCount
	}

	q, _ := l.activeTxQuerier(ctx)
	rows, err := q.QueryContext(ctx, `
		SELECT payload
		FROM events
		WHERE account_id = ?1
		  AND seq > ?2
		  AND (?3 = '' OR bot_id = ?3)
		  AND (?4 = '' OR conversation_id = ?4)
		ORDER BY seq ASC
		LIMIT ?5
	`, accountID, f.SinceSeq, strings.TrimSpace(f.BotID), strings.TrimSpace(f.ConversationID), limit)
	if err != nil {
		return nil, fmt.Errorf("eventlog: list after %d: %w", f.SinceSeq, err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]gen.EventEnvelope, 0)
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, fmt.Errorf("eventlog: scan event: %w", err)
		}
		var env gen.EventEnvelope
		if err := json.Unmarshal([]byte(payload), &env); err != nil {
			return nil, fmt.Errorf("eventlog: decode event: %w", err)
		}
		out = append(out, env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("eventlog: iterate events: %w", err)
	}
	return out, nil
}

// EventsAfter returns unacked, non-folded events with seq > afterSeq for outbox
// upload (SYNC-OUTBOX, DESIGN.md §6), bounded by maxCount (default 500) and
// maxBytes (default 1 MiB). At least one event is returned when available even
// if its serialized size exceeds maxBytes so upload never stalls.
func (l *Log) EventsAfter(ctx context.Context, afterSeq int64, maxCount int, maxBytes int) ([]gen.EventEnvelope, error) {
	if l == nil || l.closed.Load() {
		return nil, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if afterSeq < 0 {
		return nil, fmt.Errorf("%w: after_seq must be non-negative", ports.ErrInvalidInput)
	}
	if maxCount <= 0 {
		maxCount = DefaultBatchCount
	}
	if maxBytes <= 0 {
		maxBytes = DefaultBatchBytes
	}

	q, _ := l.activeTxQuerier(ctx)
	rows, err := q.QueryContext(ctx, `
		SELECT payload, payload_bytes
		FROM events
		WHERE account_id = ?1
		  AND seq > ?2
		  AND acked = 0
		  AND folded = 0
		ORDER BY seq ASC
		LIMIT ?3
	`, accountID, afterSeq, maxCount)
	if err != nil {
		return nil, fmt.Errorf("eventlog: events after %d: %w", afterSeq, err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]gen.EventEnvelope, 0)
	totalBytes := 0
	for rows.Next() {
		var (
			payload string
			size    int
		)
		if err := rows.Scan(&payload, &size); err != nil {
			return nil, fmt.Errorf("eventlog: scan outbox event: %w", err)
		}
		if len(out) > 0 && totalBytes+size > maxBytes {
			break
		}
		var env gen.EventEnvelope
		if err := json.Unmarshal([]byte(payload), &env); err != nil {
			return nil, fmt.Errorf("eventlog: decode outbox event: %w", err)
		}
		out = append(out, env)
		totalBytes += size
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("eventlog: iterate outbox events: %w", err)
	}
	return out, nil
}

// MarkAcked marks all events for the context's account with seq <= ackSeq as
// acknowledged by the cloud and updates hugo.sync.lag_seconds.
func (l *Log) MarkAcked(ctx context.Context, ackSeq int64) error {
	if l == nil || l.closed.Load() {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if ackSeq < 0 {
		return fmt.Errorf("%w: ack_seq must be non-negative", ports.ErrInvalidInput)
	}

	execAck := func(q SQLQuerier) error {
		if _, err := q.ExecContext(ctx, `
			UPDATE events
			SET acked = 1
			WHERE account_id = ?1 AND seq <= ?2 AND acked = 0
		`, accountID, ackSeq); err != nil {
			return fmt.Errorf("eventlog: mark acked up to %d: %w", ackSeq, err)
		}
		return nil
	}

	if state, ok := ctx.Value(logTxKey{}).(*logTxState); ok && state != nil && state.log == l {
		if err := execAck(state.tx); err != nil {
			return err
		}
		state.dirtyLag = true
		return nil
	}
	if q, inTx := l.activeTxQuerier(ctx); inTx {
		return execAck(q)
	}
	if err := l.InTx(ctx, func(txCtx context.Context) error {
		state := txCtx.Value(logTxKey{}).(*logTxState)
		if err := execAck(state.tx); err != nil {
			return err
		}
		state.dirtyLag = true
		return nil
	}); err != nil {
		return err
	}
	return nil
}

// AckedSeq returns the highest acknowledged event sequence for the context's
// account, or 0 if no events have been acknowledged yet.
func (l *Log) AckedSeq(ctx context.Context) (int64, error) {
	if l == nil || l.closed.Load() {
		return 0, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	q, _ := l.activeTxQuerier(ctx)
	var maxAcked sql.NullInt64
	if err := q.QueryRowContext(ctx, `
		SELECT MAX(seq)
		FROM events
		WHERE account_id = ?1 AND acked = 1
	`, accountID).Scan(&maxAcked); err != nil {
		return 0, fmt.Errorf("eventlog: query acked seq: %w", err)
	}
	if !maxAcked.Valid {
		return 0, nil
	}
	return maxAcked.Int64, nil
}

// RecordSyncLag computes the age in seconds of the oldest unacked, non-folded
// event in SQLite (0.0 when caught up) and records it on hugo.sync.lag_seconds
// with zero entity-ID attributes per docs/spec/OBSERVABILITY.md.
func (l *Log) RecordSyncLag(ctx context.Context) (float64, error) {
	if l == nil || l.closed.Load() {
		return 0, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	q, _ := l.activeTxQuerier(ctx)
	var oldestNS sql.NullInt64
	if err := q.QueryRowContext(ctx, `
		SELECT MIN(at_ns)
		FROM events
		WHERE acked = 0 AND folded = 0
	`).Scan(&oldestNS); err != nil {
		return 0, fmt.Errorf("eventlog: query sync lag: %w", err)
	}

	lagSeconds := 0.0
	if oldestNS.Valid {
		oldest := time.Unix(0, oldestNS.Int64).UTC()
		lagSeconds = l.clock.Now().UTC().Sub(oldest).Seconds()
		if lagSeconds < 0 {
			lagSeconds = 0
		}
	}

	// Catalog spec (docs/spec/OBSERVABILITY.md): hugo.sync.lag_seconds carries
	// no datapoint attributes (unit "s", gauge).
	l.syncLag.Record(ctx, lagSeconds)
	return lagSeconds, nil
}

// Subscribe creates an in-process subscription scoped to the context's account
// and filtered by f.BotID / f.ConversationID, replaying all committed events
// strictly after f.SinceSeq and seamlessly transitioning to live delivery with
// exact-once semantics.
func (l *Log) Subscribe(ctx context.Context, f Filter) (*Subscription, error) {
	if l == nil || l.closed.Load() {
		return nil, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if f.SinceSeq < 0 {
		return nil, fmt.Errorf("%w: since_seq must be non-negative", ports.ErrInvalidInput)
	}

	replayCtx := ports.WithAccount(ctx, accountID)
	replayFn := func(rctx context.Context, afterSeq int64, limit int) ([]gen.EventEnvelope, error) {
		return l.ListAfter(ports.WithAccount(rctx, accountID), ListFilter{
			BotID:          f.BotID,
			ConversationID: f.ConversationID,
			SinceSeq:       afterSeq,
			Limit:          limit,
		})
	}
	return l.hub.Subscribe(replayCtx, accountID, f, replayFn)
}

// FoldDeltas folds an ordered slice of incremental run.delta payloads into
// canonical finalized message blocks (text, thinking, tool_call). Raw
// arguments_delta strings are intentionally never copied into EventMessageBlock
// Text so tool arguments or secrets cannot leak into message blocks.
func FoldDeltas(deltas []gen.RunDeltaEvent) []gen.EventMessageBlock {
	if len(deltas) == 0 {
		return nil
	}

	type slotKey struct {
		hasIndex bool
		index    int32
		kind     string
	}
	type slotState struct {
		key        slotKey
		order      int
		blockKind  string
		text       strings.Builder
		toolCallID string
	}

	slots := make(map[slotKey]*slotState)
	var ordered []*slotState
	nilSeq := int32(0)
	var lastNilKey *slotKey

	getOrCreate := func(hasIndex bool, index int32, blockKind string) *slotState {
		var key slotKey
		if hasIndex {
			key = slotKey{hasIndex: true, index: index, kind: blockKind}
			lastNilKey = nil
		} else {
			if lastNilKey != nil && lastNilKey.kind == blockKind {
				key = *lastNilKey
			} else {
				nilSeq++
				key = slotKey{hasIndex: false, index: nilSeq, kind: blockKind}
				k := key
				lastNilKey = &k
			}
		}
		if st, ok := slots[key]; ok {
			return st
		}
		st := &slotState{
			key:       key,
			order:     len(ordered),
			blockKind: blockKind,
		}
		slots[key] = st
		ordered = append(ordered, st)
		return st
	}

	for _, d := range deltas {
		hasIndex := d.BlockIndex != nil
		var idx int32
		if hasIndex {
			idx = *d.BlockIndex
		}
		switch d.Kind {
		case string(ports.DeltaText):
			st := getOrCreate(hasIndex, idx, string(ports.BlockKindText))
			st.text.WriteString(d.Text)
		case string(ports.DeltaThinking):
			st := getOrCreate(hasIndex, idx, string(ports.BlockKindThinking))
			st.text.WriteString(d.Text)
		case string(ports.DeltaToolCallStart), string(ports.DeltaToolCallArgs), string(ports.DeltaToolCallEnd):
			// When BlockIndex is nil, coalesce consecutive fragments for the same tool call ID.
			if !hasIndex && d.ToolCallID != "" {
				var matched *slotState
				for i := len(ordered) - 1; i >= 0; i-- {
					if ordered[i].blockKind == string(ports.BlockKindToolCall) && ordered[i].toolCallID == d.ToolCallID {
						matched = ordered[i]
						break
					}
				}
				if matched != nil {
					continue
				}
			}
			st := getOrCreate(hasIndex, idx, string(ports.BlockKindToolCall))
			if st.toolCallID == "" && d.ToolCallID != "" {
				st.toolCallID = d.ToolCallID
			}
		case string(ports.DeltaUsage):
			// Token usage is accounted on run lifecycle events, not message blocks.
		}
	}

	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if a.key.hasIndex && b.key.hasIndex && a.key.index != b.key.index {
			return a.key.index < b.key.index
		}
		return a.order < b.order
	})

	blocks := make([]gen.EventMessageBlock, 0, len(ordered))
	for _, st := range ordered {
		switch st.blockKind {
		case string(ports.BlockKindText), string(ports.BlockKindThinking):
			if st.text.Len() == 0 {
				continue
			}
			blocks = append(blocks, gen.EventMessageBlock{
				Kind: st.blockKind,
				Text: st.text.String(),
			})
		case string(ports.BlockKindToolCall):
			if st.toolCallID == "" {
				continue
			}
			blocks = append(blocks, gen.EventMessageBlock{
				Kind: st.blockKind,
				Ref:  st.toolCallID,
			})
		}
	}
	return blocks
}

func (l *Log) activeTxQuerier(ctx context.Context) (SQLQuerier, bool) {
	if state, ok := ctx.Value(logTxKey{}).(*logTxState); ok && state != nil && state.log == l {
		return state.tx, true
	}
	if ext, ok := ctx.Value(externalTxKey{}).(*externalTxState); ok && ext != nil && ext.tx != nil {
		return ext.tx, true
	}
	if l.txExtractor != nil {
		if extTx, ok := l.txExtractor(ctx); ok && extTx != nil {
			return extTx, true
		}
	}
	return l.db, false
}

func (l *Log) logEvent(ctx context.Context, env gen.EventEnvelope, outcome string) {
	if l == nil || l.logger == nil {
		return
	}
	l.logger.InfoContext(
		ctx,
		"run.run_events",
		slog.String("account_id", env.AccountID),
		slog.String("bot_id", env.BotID),
		slog.String("run_id", env.RunID),
		slog.String("outcome", outcome),
		slog.Int64("seq", env.Seq),
		slog.Int64("fence", env.Fence),
		slog.String("event_type", env.Type),
	)
}

func beginSQLiteTx(ctx context.Context, db *sql.DB) (*sql.Tx, error) {
	var lastErr error
	for attempt := 0; attempt < maxBusyRetries; attempt++ {
		tx, err := db.BeginTx(ctx, nil)
		if err == nil {
			return tx, nil
		}
		lastErr = err
		if !isSQLiteBusy(err) || ctx.Err() != nil {
			return nil, err
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, lastErr
}

func isSQLiteBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") || strings.Contains(msg, "database is locked") || strings.Contains(msg, "database table is locked")
}

func loadUnfoldedDeltas(ctx context.Context, q SQLQuerier, accountID, runID string) ([]gen.RunDeltaEvent, []int64, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT seq, data
		FROM events
		WHERE account_id = ?1
		  AND run_id = ?2
		  AND type = ?3
		  AND folded = 0
		ORDER BY seq ASC
	`, accountID, runID, string(gen.EventTypeRunDelta))
	if err != nil {
		return nil, nil, fmt.Errorf("eventlog: load run deltas: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var (
		deltas []gen.RunDeltaEvent
		seqs   []int64
	)
	for rows.Next() {
		var (
			seq int64
			raw string
			ev  gen.RunDeltaEvent
		)
		if err := rows.Scan(&seq, &raw); err != nil {
			return nil, nil, fmt.Errorf("eventlog: scan run delta: %w", err)
		}
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			return nil, nil, fmt.Errorf("eventlog: decode run delta seq %d: %w", seq, err)
		}
		deltas = append(deltas, ev)
		seqs = append(seqs, seq)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("eventlog: iterate run deltas: %w", err)
	}
	return deltas, seqs, nil
}

func markDeltasFolded(ctx context.Context, q SQLQuerier, accountID, runID string) error {
	if _, err := q.ExecContext(ctx, `
		UPDATE events
		SET folded = 1
		WHERE account_id = ?1
		  AND run_id = ?2
		  AND type = ?3
		  AND folded = 0
	`, accountID, runID, string(gen.EventTypeRunDelta)); err != nil {
		return fmt.Errorf("eventlog: mark deltas folded: %w", err)
	}
	return nil
}

func isNilEvent(ev gen.HugoEvent) bool {
	if ev == nil {
		return true
	}
	v := reflect.ValueOf(ev)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

func extractMessageCreated(ev gen.HugoEvent) (gen.MessageCreatedEvent, bool) {
	switch m := ev.(type) {
	case gen.MessageCreatedEvent:
		cp := m
		if len(m.Blocks) > 0 {
			cp.Blocks = append([]gen.EventMessageBlock(nil), m.Blocks...)
		}
		return cp, true
	case *gen.MessageCreatedEvent:
		if m == nil {
			return gen.MessageCreatedEvent{}, false
		}
		cp := *m
		if len(m.Blocks) > 0 {
			cp.Blocks = append([]gen.EventMessageBlock(nil), m.Blocks...)
		}
		return cp, true
	default:
		return gen.MessageCreatedEvent{}, false
	}
}

func resolveScopeIDs(req AppendRequest) (botID, convID, runID string) {
	botID = strings.TrimSpace(req.BotID)
	convID = strings.TrimSpace(req.ConversationID)
	runID = strings.TrimSpace(req.RunID)

	switch ev := req.Event.(type) {
	case gen.MessageCreatedEvent:
		if convID == "" {
			convID = strings.TrimSpace(ev.ConversationID)
		}
		if runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case *gen.MessageCreatedEvent:
		if ev != nil {
			if convID == "" {
				convID = strings.TrimSpace(ev.ConversationID)
			}
			if runID == "" {
				runID = strings.TrimSpace(ev.RunID)
			}
		}
	case gen.RunDeltaEvent:
		if runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case *gen.RunDeltaEvent:
		if ev != nil && runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case gen.RunStartedEvent:
		if runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case *gen.RunStartedEvent:
		if ev != nil && runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case gen.RunFinishedEvent:
		if runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case *gen.RunFinishedEvent:
		if ev != nil && runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case gen.RunFailedEvent:
		if runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case *gen.RunFailedEvent:
		if ev != nil && runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case gen.RunCancelledEvent:
		if runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case *gen.RunCancelledEvent:
		if ev != nil && runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case gen.RunInterruptedEvent:
		if runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case *gen.RunInterruptedEvent:
		if ev != nil && runID == "" {
			runID = strings.TrimSpace(ev.RunID)
		}
	case gen.LeaseGrantedEvent:
		if botID == "" {
			botID = strings.TrimSpace(ev.BotID)
		}
	case *gen.LeaseGrantedEvent:
		if ev != nil && botID == "" {
			botID = strings.TrimSpace(ev.BotID)
		}
	case gen.BotActivateEvent:
		if botID == "" {
			botID = strings.TrimSpace(ev.BotID)
		}
	case *gen.BotActivateEvent:
		if ev != nil && botID == "" {
			botID = strings.TrimSpace(ev.BotID)
		}
	case gen.BotPresenceEvent:
		if botID == "" {
			botID = strings.TrimSpace(ev.BotID)
		}
	case *gen.BotPresenceEvent:
		if ev != nil && botID == "" {
			botID = strings.TrimSpace(ev.BotID)
		}
	}
	return botID, convID, runID
}

// --- hugod composition-root wiring (cmd/hugod/wire.go) ---

var (
	appRegistryMu sync.RWMutex
	appRegistry   = make(map[*app.App]*Log)
)

// FromApp returns the event Log wired onto a by Wire, or nil if none is bound.
func FromApp(a *app.App) *Log {
	if a == nil {
		return nil
	}
	appRegistryMu.RLock()
	defer appRegistryMu.RUnlock()
	return appRegistry[a]
}

// Wire initializes a local SQLite event Log onto hugod's App, records initial
// hugo.sync.lag_seconds telemetry, and registers clean shutdown hooks.
func Wire(a *app.App) error {
	if a == nil || a.Store == nil {
		return nil
	}
	ctx := context.Background()
	l, err := New(ctx, a.Store.DB(), Config{
		DeviceID:  DefaultDeviceID,
		Clock:     a.Clock,
		Logger:    a.Logger,
		Telemetry: a.Telemetry,
	})
	if err != nil {
		return fmt.Errorf("eventlog wire: %w", err)
	}

	appRegistryMu.Lock()
	appRegistry[a] = l
	appRegistryMu.Unlock()

	_, _ = l.RecordSyncLag(ctx)

	bgCtx, bgCancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if a.Telemetry != nil && a.Telemetry.MeterProvider != nil {
			flushCtx, cancel := context.WithTimeout(bgCtx, wireFlushTimeout)
			_ = a.Telemetry.MeterProvider.ForceFlush(flushCtx)
			cancel()
		}
		ticker := time.NewTicker(defaultLagTickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-bgCtx.Done():
				return
			case <-ticker.C:
				_, _ = l.RecordSyncLag(bgCtx)
			}
		}
	}()

	a.AddCloseHook(func(_ context.Context) error {
		bgCancel()
		wg.Wait()
		appRegistryMu.Lock()
		delete(appRegistry, a)
		appRegistryMu.Unlock()
		return l.Close()
	})
	return nil
}

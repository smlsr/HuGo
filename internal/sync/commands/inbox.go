package commands

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	maxConsecutiveSessionFailures = 5
	maxAckReasonBytes             = 4096
)

// InboxRecord captures the bot's local durable state for one command cseq so a
// restart mid-apply never double-applies an already committed command and
// cleanly resumes interrupted or unacknowledged work.
type InboxRecord struct {
	AccountID      string
	DeviceID       string
	CSeq           int64
	Type           string
	Status         ports.CommandStatus
	Reason         string
	Data           json.RawMessage
	ResultRecorded bool
	AppliedAt      time.Time
	UpdatedAt      time.Time
}

// InboxStore persists bot-side command execution progress across restarts.
type InboxStore interface {
	Get(ctx context.Context, accountID, deviceID string, cseq int64) (InboxRecord, bool, error)
	Put(ctx context.Context, rec InboxRecord) error
	HighestTerminalCSeq(ctx context.Context, accountID, deviceID string) (int64, error)
	SetBaselineCSeq(ctx context.Context, accountID, deviceID string, cseq int64) error
}

// StreamSession is the minimal tunnel session surface used by RunSessionLoop
// to reopen bot-initiated sync streams or close broken sessions so the tunnel
// client reconnects cleanly. *tunnelclient.Session satisfies this interface.
type StreamSession interface {
	OpenStream() (net.Conn, error)
	Close() error
}

// ResultRecorder records the secret-free CommandResultEvent emitted when a
// command reaches applied or rejected on the bot.
type ResultRecorder interface {
	RecordCommandResult(ctx context.Context, ev CommandResultEvent) error
}

// ResultRecorderFunc adapts a function to ResultRecorder.
type ResultRecorderFunc func(ctx context.Context, ev CommandResultEvent) error

// RecordCommandResult invokes f(ctx, ev).
func (f ResultRecorderFunc) RecordCommandResult(ctx context.Context, ev CommandResultEvent) error {
	return f(ctx, ev)
}

// BusResultRecorder publishes CommandResultEvent messages on a ports.Bus under
// BusTopicCommandResult.
type BusResultRecorder struct {
	bus ports.Bus
}

// NewBusResultRecorder constructs a ResultRecorder backed by ports.Bus.
func NewBusResultRecorder(bus ports.Bus) *BusResultRecorder {
	return &BusResultRecorder{bus: bus}
}

// RecordCommandResult publishes ev onto BusTopicCommandResult.
func (r *BusResultRecorder) RecordCommandResult(ctx context.Context, ev CommandResultEvent) error {
	if r == nil || r.bus == nil {
		return nil
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("sync/commands: marshal result event: %w", err)
	}
	return r.bus.Publish(ctx, BusTopicCommandResult, raw)
}

// MultiResultRecorder fans out RecordCommandResult calls to every non-nil
// recorder in order.
type MultiResultRecorder struct {
	recorders []ResultRecorder
}

// NewMultiResultRecorder returns a ResultRecorder that delegates to each
// provided non-nil recorder.
func NewMultiResultRecorder(recorders ...ResultRecorder) *MultiResultRecorder {
	out := make([]ResultRecorder, 0, len(recorders))
	for _, rec := range recorders {
		if rec != nil {
			out = append(out, rec)
		}
	}
	return &MultiResultRecorder{recorders: out}
}

// RecordCommandResult calls each underlying recorder in order.
func (m *MultiResultRecorder) RecordCommandResult(ctx context.Context, ev CommandResultEvent) error {
	for _, rec := range m.recorders {
		if err := rec.RecordCommandResult(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

type inboxKey struct {
	accountID string
	deviceID  string
	cseq      int64
}

// MemoryInboxStore is an in-memory InboxStore and ResultRecorder suitable for
// unit tests and ephemeral runs.
type MemoryInboxStore struct {
	mu        sync.RWMutex
	records   map[inboxKey]InboxRecord
	baselines map[deviceKey]int64
	events    []CommandResultEvent
}

// NewMemoryInboxStore constructs an empty MemoryInboxStore.
func NewMemoryInboxStore() *MemoryInboxStore {
	return &MemoryInboxStore{
		records:   make(map[inboxKey]InboxRecord),
		baselines: make(map[deviceKey]int64),
	}
}

func (m *MemoryInboxStore) Get(_ context.Context, accountID, deviceID string, cseq int64) (InboxRecord, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.records[inboxKey{accountID: accountID, deviceID: deviceID, cseq: cseq}]
	if !ok {
		return InboxRecord{}, false, nil
	}
	rec.Data = cloneRawMessage(rec.Data)
	return rec, true, nil
}

func (m *MemoryInboxStore) Put(_ context.Context, rec InboxRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec.Data = cloneRawMessage(rec.Data)
	m.records[inboxKey{accountID: rec.AccountID, deviceID: rec.DeviceID, cseq: rec.CSeq}] = rec
	return nil
}

func (m *MemoryInboxStore) HighestTerminalCSeq(_ context.Context, accountID, deviceID string) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	highest := m.baselines[deviceKey{accountID: accountID, deviceID: deviceID}]
	for k, rec := range m.records {
		if k.accountID == accountID && k.deviceID == deviceID && isTerminalStatus(rec.Status) && rec.CSeq > highest {
			highest = rec.CSeq
		}
	}
	return highest, nil
}

func (m *MemoryInboxStore) SetBaselineCSeq(_ context.Context, accountID, deviceID string, cseq int64) error {
	if cseq <= 0 {
		return nil
	}
	key := deviceKey{accountID: accountID, deviceID: deviceID}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cseq > m.baselines[key] {
		m.baselines[key] = cseq
	}
	return nil
}

// RecordCommandResult appends ev to the in-memory result event log (idempotent
// per (account_id, device_id, cseq)).
func (m *MemoryInboxStore) RecordCommandResult(_ context.Context, ev CommandResultEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.events {
		if existing.AccountID == ev.AccountID && existing.DeviceID == ev.DeviceID && existing.CSeq == ev.CSeq {
			return nil
		}
	}
	ev.Data = cloneRawMessage(ev.Data)
	m.events = append(m.events, ev)
	return nil
}

// ResultEvents returns a copy of all recorded CommandResultEvent items.
func (m *MemoryInboxStore) ResultEvents() []CommandResultEvent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]CommandResultEvent, len(m.events))
	for i, ev := range m.events {
		ev.Data = cloneRawMessage(ev.Data)
		out[i] = ev
	}
	return out
}

// SQLiteInboxStore persists bot-side inbox progress, cloud baseline watermarks,
// and command result events in hugod's local SQLite database using database/sql
// (no GORM dependency).
type SQLiteInboxStore struct {
	db      *sql.DB
	writeMu sync.Mutex
}

// NewSQLiteInboxStore creates a SQLiteInboxStore and idempotently initializes
// its local tables.
func NewSQLiteInboxStore(ctx context.Context, db *sql.DB) (*SQLiteInboxStore, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: sqlite db is required", ports.ErrInvalidInput)
	}
	s := &SQLiteInboxStore{db: db}
	if err := s.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// EnsureSchema idempotently creates the local command_inbox,
// command_inbox_watermarks, and command_result_events tables.
func (s *SQLiteInboxStore) EnsureSchema(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS command_inbox (
			account_id      TEXT NOT NULL,
			device_id       TEXT NOT NULL,
			cseq            INTEGER NOT NULL,
			type            TEXT NOT NULL,
			status          TEXT NOT NULL,
			reason          TEXT NOT NULL DEFAULT '',
			data            TEXT NOT NULL DEFAULT '',
			result_recorded INTEGER NOT NULL DEFAULT 0,
			applied_at      TEXT NOT NULL DEFAULT '',
			updated_at      TEXT NOT NULL,
			PRIMARY KEY (account_id, device_id, cseq)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_command_inbox_terminal
			ON command_inbox (account_id, device_id, status, cseq)`,
		`CREATE TABLE IF NOT EXISTS command_inbox_watermarks (
			account_id    TEXT NOT NULL,
			device_id     TEXT NOT NULL,
			baseline_cseq INTEGER NOT NULL DEFAULT 0,
			updated_at    TEXT NOT NULL,
			PRIMARY KEY (account_id, device_id)
		)`,
		`CREATE TABLE IF NOT EXISTS command_result_events (
			account_id TEXT NOT NULL,
			device_id  TEXT NOT NULL,
			cseq       INTEGER NOT NULL,
			type       TEXT NOT NULL,
			status     TEXT NOT NULL,
			reason     TEXT NOT NULL DEFAULT '',
			data       TEXT NOT NULL DEFAULT '',
			applied_at TEXT NOT NULL,
			PRIMARY KEY (account_id, device_id, cseq)
		)`,
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("sync/commands: ensure inbox schema: %w", err)
		}
	}
	return nil
}

func (s *SQLiteInboxStore) Get(ctx context.Context, accountID, deviceID string, cseq int64) (InboxRecord, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		rec            InboxRecord
		statusStr      string
		dataStr        string
		resultRecorded int
		appliedAtStr   string
		updatedAtStr   string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT account_id, device_id, cseq, type, status, reason, data, result_recorded, applied_at, updated_at
		FROM command_inbox
		WHERE account_id = ? AND device_id = ? AND cseq = ?
	`, accountID, deviceID, cseq).Scan(
		&rec.AccountID,
		&rec.DeviceID,
		&rec.CSeq,
		&rec.Type,
		&statusStr,
		&rec.Reason,
		&dataStr,
		&resultRecorded,
		&appliedAtStr,
		&updatedAtStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return InboxRecord{}, false, nil
	}
	if err != nil {
		return InboxRecord{}, false, fmt.Errorf("sync/commands: inbox get: %w", err)
	}
	rec.Status = ports.CommandStatus(statusStr)
	if dataStr != "" {
		rec.Data = json.RawMessage(dataStr)
	}
	rec.ResultRecorded = resultRecorded != 0
	if appliedAtStr != "" {
		if t, pErr := time.Parse(time.RFC3339Nano, appliedAtStr); pErr == nil {
			rec.AppliedAt = t.UTC()
		}
	}
	if updatedAtStr != "" {
		if t, pErr := time.Parse(time.RFC3339Nano, updatedAtStr); pErr == nil {
			rec.UpdatedAt = t.UTC()
		}
	}
	return rec, true, nil
}

func (s *SQLiteInboxStore) Put(ctx context.Context, rec InboxRecord) error {
	if ctx == nil {
		ctx = context.Background()
	}
	recorded := 0
	if rec.ResultRecorded {
		recorded = 1
	}
	appliedAt := ""
	if !rec.AppliedAt.IsZero() {
		appliedAt = rec.AppliedAt.UTC().Format(time.RFC3339Nano)
	}
	updatedAt := rec.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO command_inbox (
			account_id, device_id, cseq, type, status, reason, data, result_recorded, applied_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account_id, device_id, cseq) DO UPDATE SET
			type            = excluded.type,
			status          = excluded.status,
			reason          = excluded.reason,
			data            = excluded.data,
			result_recorded = excluded.result_recorded,
			applied_at      = excluded.applied_at,
			updated_at      = excluded.updated_at
	`,
		rec.AccountID,
		rec.DeviceID,
		rec.CSeq,
		rec.Type,
		string(rec.Status),
		rec.Reason,
		string(rec.Data),
		recorded,
		appliedAt,
		updatedAt.Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("sync/commands: inbox put: %w", err)
	}
	return nil
}

func (s *SQLiteInboxStore) HighestTerminalCSeq(ctx context.Context, accountID, deviceID string) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var highest int64
	err := s.db.QueryRowContext(ctx, `
		SELECT MAX(
			COALESCE((
				SELECT MAX(cseq)
				FROM command_inbox
				WHERE account_id = ? AND device_id = ? AND status IN (?, ?)
			), 0),
			COALESCE((
				SELECT baseline_cseq
				FROM command_inbox_watermarks
				WHERE account_id = ? AND device_id = ?
			), 0)
		)
	`,
		accountID, deviceID, string(ports.CommandStatusApplied), string(ports.CommandStatusRejected),
		accountID, deviceID,
	).Scan(&highest)
	if err != nil {
		return 0, fmt.Errorf("sync/commands: highest terminal cseq: %w", err)
	}
	return highest, nil
}

func (s *SQLiteInboxStore) SetBaselineCSeq(ctx context.Context, accountID, deviceID string, cseq int64) error {
	if cseq <= 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO command_inbox_watermarks (account_id, device_id, baseline_cseq, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(account_id, device_id) DO UPDATE SET
			baseline_cseq = MAX(command_inbox_watermarks.baseline_cseq, excluded.baseline_cseq),
			updated_at    = excluded.updated_at
	`, accountID, deviceID, cseq, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("sync/commands: set baseline cseq: %w", err)
	}
	return nil
}

// RecordCommandResult persists one secret-free CommandResultEvent idempotently
// into local SQLite storage.
func (s *SQLiteInboxStore) RecordCommandResult(ctx context.Context, ev CommandResultEvent) error {
	if ctx == nil {
		ctx = context.Background()
	}
	appliedAt := ev.AppliedAt.UTC()
	if appliedAt.IsZero() {
		appliedAt = time.Now().UTC()
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO command_result_events (
			account_id, device_id, cseq, type, status, reason, data, applied_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`,
		ev.AccountID,
		ev.DeviceID,
		ev.CSeq,
		ev.Type,
		string(ev.Status),
		ev.Reason,
		string(ev.Data),
		appliedAt.Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("sync/commands: record result event: %w", err)
	}
	return nil
}

// ListResultEvents returns all recorded CommandResultEvents for
// (accountID, deviceID) ordered by ascending cseq.
func (s *SQLiteInboxStore) ListResultEvents(ctx context.Context, accountID, deviceID string) ([]CommandResultEvent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT account_id, device_id, cseq, type, status, reason, data, applied_at
		FROM command_result_events
		WHERE account_id = ? AND device_id = ?
		ORDER BY cseq ASC
	`, accountID, deviceID)
	if err != nil {
		return nil, fmt.Errorf("sync/commands: list result events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []CommandResultEvent
	for rows.Next() {
		var (
			ev           CommandResultEvent
			statusStr    string
			dataStr      string
			appliedAtStr string
		)
		if err := rows.Scan(&ev.AccountID, &ev.DeviceID, &ev.CSeq, &ev.Type, &statusStr, &ev.Reason, &dataStr, &appliedAtStr); err != nil {
			return nil, fmt.Errorf("sync/commands: scan result event: %w", err)
		}
		ev.Status = ports.CommandStatus(statusStr)
		if dataStr != "" {
			ev.Data = json.RawMessage(dataStr)
		}
		if t, pErr := time.Parse(time.RFC3339Nano, appliedAtStr); pErr == nil {
			ev.AppliedAt = t.UTC()
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sync/commands: iterate result events: %w", err)
	}
	return out, nil
}

// InboxConfig configures the bot-side command Inbox.
type InboxConfig struct {
	Registry       *Registry
	Store          InboxStore
	Recorder       ResultRecorder
	Clock          ports.Clock
	Logger         *slog.Logger
	TracerProvider trace.TracerProvider
	MaxFrameBytes  int64
	// RetryBackoffMin and RetryBackoffMax control exponential backoff when an
	// applier returns a transient error on RunStream or when RunSessionLoop
	// reopens a sync stream after an early exit.
	RetryBackoffMin time.Duration
	RetryBackoffMax time.Duration
	// MaxTransientRetries bounds retries per delivered command on a single
	// stream before returning the error so the session loop reopens cleanly.
	// 0 defaults to 3 retries (4 total attempts per stream).
	MaxTransientRetries int
}

// Inbox is the bot-side command inbox. It applies commands strictly in
// ascending cseq order per device through registered appliers, persists local
// progress for restart-safe recovery, records a CommandResultEvent for every
// terminal outcome, and returns terminal CommandAck frames over the sync
// stream.
type Inbox struct {
	registry        *Registry
	store           InboxStore
	recorder        ResultRecorder
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
	maxFrameBytes   int64
	retryBackoffMin time.Duration
	retryBackoffMax time.Duration
	maxRetries      int

	deviceMuLock sync.Mutex
	deviceMus    map[deviceKey]*sync.Mutex
}

// NewInbox constructs a bot-side command Inbox.
func NewInbox(cfg InboxConfig) (*Inbox, error) {
	if cfg.Registry == nil {
		return nil, fmt.Errorf("%w: applier registry is required", ports.ErrInvalidInput)
	}
	store := cfg.Store
	if store == nil {
		store = NewMemoryInboxStore()
	}
	recorder := cfg.Recorder
	if recorder == nil {
		if storeRec, ok := store.(ResultRecorder); ok {
			recorder = storeRec
		}
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	tp := cfg.TracerProvider
	if tp == nil {
		tp = tracenoop.NewTracerProvider()
	}
	maxFrame := cfg.MaxFrameBytes
	if maxFrame <= 0 {
		maxFrame = DefaultMaxFrameBytes
	}
	backoffMin := cfg.RetryBackoffMin
	if backoffMin <= 0 {
		backoffMin = DefaultRetryBackoffMin
	}
	backoffMax := cfg.RetryBackoffMax
	if backoffMax <= 0 {
		backoffMax = DefaultRetryBackoffMax
	}
	if backoffMax < backoffMin {
		backoffMax = backoffMin
	}
	maxRetries := cfg.MaxTransientRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}

	return &Inbox{
		registry:        cfg.Registry,
		store:           store,
		recorder:        recorder,
		clock:           clk,
		logger:          logger,
		tracer:          tp.Tracer("hugo/internal/sync/commands/inbox"),
		maxFrameBytes:   maxFrame,
		retryBackoffMin: backoffMin,
		retryBackoffMax: backoffMax,
		maxRetries:      maxRetries,
		deviceMus:       make(map[deviceKey]*sync.Mutex),
	}, nil
}

// Registry returns the underlying applier registry.
func (in *Inbox) Registry() *Registry {
	if in == nil {
		return nil
	}
	return in.registry
}

// HighestTerminalCSeq returns the highest locally completed (applied,
// rejected, or cloud-confirmed baseline) cseq for (accountID, deviceID).
func (in *Inbox) HighestTerminalCSeq(ctx context.Context, accountID, deviceID string) (int64, error) {
	if in == nil || in.store == nil {
		return 0, fmt.Errorf("%w: inbox store is nil", ports.ErrInvalidInput)
	}
	return in.store.HighestTerminalCSeq(ctx, strings.TrimSpace(accountID), strings.TrimSpace(deviceID))
}

// AdvanceBaseline monotonically raises the local terminal watermark to
// cloud-confirmed baselineCSeq when a fresh/recreated hugod.db reconnects to a
// cloud queue whose earlier cseqs are already terminal.
func (in *Inbox) AdvanceBaseline(ctx context.Context, accountID, deviceID string, baselineCSeq int64) error {
	if in == nil || in.store == nil {
		return fmt.Errorf("%w: inbox store is nil", ports.ErrInvalidInput)
	}
	if baselineCSeq <= 0 {
		return nil
	}
	accountID = strings.TrimSpace(accountID)
	deviceID = strings.TrimSpace(deviceID)
	if accountID == "" {
		return ports.ErrMissingAccount
	}
	if deviceID == "" {
		return fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}

	devMu := in.lockForDevice(accountID, deviceID)
	devMu.Lock()
	defer devMu.Unlock()
	return in.store.SetBaselineCSeq(ctx, accountID, deviceID, baselineCSeq)
}

// Apply executes one command idempotently for its (account_id, device_id, cseq).
//
// Restart-safety contract:
//   - If (account_id, device_id, cseq) already reached a terminal state
//     (applied or rejected), the applier is NEVER invoked again; if the result
//     event was not yet recorded prior to a crash, recording is completed now
//     before returning the stored CommandAck.
//   - If the command was interrupted mid-apply (stored status == delivered), it
//     is safely re-applied on restart.
//   - A command whose cseq jumps past highest_terminal_cseq + 1 returns
//     ErrOutOfOrder so commands never execute out of order.
//   - An applier returning CommandResult{Rejected: true, Reason: ...} or an
//     unregistered command type produces a final rejected ack (never retried).
//   - An applier returning a non-nil error leaves the command non-terminal so
//     it can be retried.
//   - Oversized result payloads are bounded to MaxFrameBytes so an applier
//     result can never head-of-line wedge the sync stream.
func (in *Inbox) Apply(ctx context.Context, cmd ports.Command) (CommandAck, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	deviceID := strings.TrimSpace(cmd.DeviceID)
	cmdType := strings.TrimSpace(cmd.Type)
	if deviceID == "" || cmdType == "" || cmd.CSeq <= 0 {
		return CommandAck{}, fmt.Errorf("%w: device_id, type, and positive cseq are required", ports.ErrInvalidInput)
	}
	accountID := strings.TrimSpace(cmd.AccountID)
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok && ctxAcct != "" {
		if accountID == "" {
			accountID = ctxAcct
		} else if accountID != ctxAcct {
			return CommandAck{}, fmt.Errorf("%w: command account_id does not match context", ports.ErrInvalidInput)
		}
	}
	if accountID == "" {
		return CommandAck{}, ports.ErrMissingAccount
	}

	acctCtx := ports.WithAccount(ctx, accountID)
	acctCtx, span := in.tracer.Start(acctCtx, "sync.commands.apply",
		trace.WithAttributes(attribute.String("command.type", cmdType)))
	defer span.End()

	devMu := in.lockForDevice(accountID, deviceID)
	devMu.Lock()
	defer devMu.Unlock()

	existing, found, err := in.store.Get(acctCtx, accountID, deviceID, cmd.CSeq)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "inbox lookup failed")
		return CommandAck{}, err
	}
	if found && isTerminalStatus(existing.Status) {
		if !existing.ResultRecorded {
			if err := in.recordAndMark(acctCtx, &existing); err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, "result event record retry failed")
				return CommandAck{}, err
			}
		}
		logCommandEvent(acctCtx, in.logger, slog.LevelInfo, accountID, "", "", deviceID, existing.CSeq, existing.Type, "apply_replay_ack")
		return in.boundAckForWire(acctCtx, recordToAck(existing)), nil
	}

	highest, err := in.store.HighestTerminalCSeq(acctCtx, accountID, deviceID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "highest cseq lookup failed")
		return CommandAck{}, err
	}
	if cmd.CSeq != highest+1 {
		logCommandEvent(acctCtx, in.logger, slog.LevelWarn, accountID, "", "", deviceID, cmd.CSeq, cmdType, "apply_out_of_order")
		return CommandAck{}, fmt.Errorf("%w: expected cseq %d, got %d", ErrOutOfOrder, highest+1, cmd.CSeq)
	}

	now := in.clock.Now().UTC()
	inProgress := InboxRecord{
		AccountID: accountID,
		DeviceID:  deviceID,
		CSeq:      cmd.CSeq,
		Type:      cmdType,
		Status:    ports.CommandStatusDelivered,
		UpdatedAt: now,
	}
	if err := in.store.Put(acctCtx, inProgress); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "inbox mark in-progress failed")
		return CommandAck{}, err
	}

	normCmd := clonePortCommand(cmd)
	normCmd.AccountID = accountID
	normCmd.DeviceID = deviceID
	normCmd.Type = cmdType

	res, applyErr := in.registry.Apply(acctCtx, normCmd)

	var terminal InboxRecord
	terminal.AccountID = accountID
	terminal.DeviceID = deviceID
	terminal.CSeq = cmd.CSeq
	terminal.Type = cmdType
	terminal.AppliedAt = in.clock.Now().UTC()
	terminal.UpdatedAt = terminal.AppliedAt

	switch {
	case errors.Is(applyErr, ports.ErrUnknownCommand):
		terminal.Status = ports.CommandStatusRejected
		terminal.Reason = fmt.Sprintf("unknown command type: %s", cmdType)
	case applyErr != nil:
		// Transient error: leave command non-terminal so it retries on backoff
		// or reconnect.
		span.RecordError(applyErr)
		span.SetStatus(codes.Error, "applier transient error")
		logCommandEvent(acctCtx, in.logger, slog.LevelWarn, accountID, "", "", deviceID, cmd.CSeq, cmdType, "apply_transient_error")
		return CommandAck{}, applyErr
	case res.Rejected:
		terminal.Status = ports.CommandStatusRejected
		terminal.Reason = strings.TrimSpace(res.Reason)
		if terminal.Reason == "" {
			terminal.Reason = "rejected"
		}
		if len(res.Data) > 0 {
			if normData, dErr := normalizeOptionalJSON(res.Data); dErr == nil {
				terminal.Data = normData
			}
		}
	default:
		terminal.Status = ports.CommandStatusApplied
		if len(res.Data) > 0 {
			normData, dErr := normalizeOptionalJSON(res.Data)
			if dErr != nil {
				span.RecordError(dErr)
				span.SetStatus(codes.Error, "invalid applier result data")
				return CommandAck{}, dErr
			}
			terminal.Data = normData
		}
	}

	// Ensure the resulting ack frame always fits within MaxFrameBytes before
	// committing so oversized applier results can never wedge the sync stream.
	boundedAck := in.boundAckForWire(acctCtx, recordToAck(terminal))
	terminal.Reason = boundedAck.Reason
	terminal.Data = cloneRawMessage(boundedAck.Data)

	// Commit terminal state BEFORE recording external events so a crash after
	// apply never re-executes the applier.
	if err := in.store.Put(acctCtx, terminal); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "inbox persist terminal failed")
		return CommandAck{}, err
	}

	if err := in.recordAndMark(acctCtx, &terminal); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "result event record failed")
		return CommandAck{}, err
	}

	outcome := "applied"
	if terminal.Status == ports.CommandStatusRejected {
		outcome = "rejected"
	}
	logCommandEvent(acctCtx, in.logger, slog.LevelInfo, accountID, "", "", deviceID, terminal.CSeq, terminal.Type, outcome)
	return recordToAck(terminal), nil
}

func (in *Inbox) boundAckForWire(ctx context.Context, ack CommandAck) CommandAck {
	frame := StreamFrame{Type: FrameTypeAck, Ack: &ack}
	if _, err := marshalFrameBytes(frame, in.maxFrameBytes); err == nil {
		return ack
	}

	// Truncate oversized Reason first if needed, then replace oversized Data
	// with a bounded truncation notice so the ack always fits the wire cap.
	trimmed := ack
	if len(trimmed.Reason) > maxAckReasonBytes {
		trimmed.Reason = truncateUTF8(trimmed.Reason, maxAckReasonBytes-3) + "..."
	}
	trimmed.Data = json.RawMessage(`{"truncated":true,"error":"result exceeded max_frame_bytes"}`)
	if _, err := marshalFrameBytes(StreamFrame{Type: FrameTypeAck, Ack: &trimmed}, in.maxFrameBytes); err != nil {
		trimmed.Data = nil
		if trimmed.Status == ports.CommandStatusRejected {
			trimmed.Reason = "rejected (result truncated)"
		} else {
			trimmed.Reason = ""
		}
	}
	logCommandEvent(ctx, in.logger, slog.LevelWarn, ack.AccountID, "", "", ack.DeviceID, ack.CSeq, "", "result_truncated")
	return trimmed
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

// ApplyBatch sorts cmds by ascending cseq and applies each in order, stopping
// on the first transient error.
func (in *Inbox) ApplyBatch(ctx context.Context, cmds []ports.Command) ([]CommandAck, error) {
	if len(cmds) == 0 {
		return nil, nil
	}
	ordered := make([]ports.Command, len(cmds))
	for i, c := range cmds {
		ordered[i] = clonePortCommand(c)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].CSeq < ordered[j].CSeq })

	acks := make([]CommandAck, 0, len(ordered))
	for _, cmd := range ordered {
		ack, err := in.Apply(ctx, cmd)
		if err != nil {
			return acks, err
		}
		acks = append(acks, ack)
	}
	return acks, nil
}

// RunStream consumes commands from a connected cloud sync stream, applies them
// in cseq order, records result events, and writes CommandAck frames back to
// the cloud queue.
func (in *Inbox) RunStream(ctx context.Context, accountID, deviceID string, stream io.ReadWriter) error {
	if ctx == nil {
		ctx = context.Background()
	}
	accountID = strings.TrimSpace(accountID)
	deviceID = strings.TrimSpace(deviceID)
	if accountID == "" {
		return ports.ErrMissingAccount
	}
	if deviceID == "" || stream == nil {
		return fmt.Errorf("%w: device_id and stream are required", ports.ErrInvalidInput)
	}

	acctCtx := ports.WithAccount(ctx, accountID)

	closer, hasCloser := stream.(io.Closer)
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	if hasCloser {
		go func() {
			defer close(watchDone)
			select {
			case <-acctCtx.Done():
				_ = closer.Close()
			case <-stopWatch:
			}
		}()
	} else {
		close(watchDone)
	}
	defer func() {
		close(stopWatch)
		<-watchDone
	}()

	lastCSeq, err := in.HighestTerminalCSeq(acctCtx, accountID, deviceID)
	if err != nil {
		return err
	}
	hello := StreamFrame{
		Type:      FrameTypeHello,
		AccountID: accountID,
		DeviceID:  deviceID,
		LastCSeq:  lastCSeq,
	}
	if err := encodeFrame(stream, hello, in.maxFrameBytes); err != nil {
		return err
	}

	br := bufio.NewReader(stream)
	for {
		frame, err := decodeFrame(br, in.maxFrameBytes)
		if err != nil {
			if acctCtx.Err() != nil {
				return acctCtx.Err()
			}
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		switch frame.Type {
		case FrameTypeWelcome:
			if frame.LastCSeq > 0 {
				if err := in.AdvanceBaseline(acctCtx, accountID, deviceID, frame.LastCSeq); err != nil {
					return err
				}
			}
			continue
		case FrameTypeCommand:
			if frame.Command == nil {
				continue
			}
		default:
			continue
		}

		if strings.TrimSpace(frame.Command.DeviceID) != deviceID {
			logCommandEvent(acctCtx, in.logger, slog.LevelWarn, accountID, "", "", deviceID, frame.Command.CSeq, frame.Command.Type, "stream_device_mismatch")
			continue
		}
		if frame.Command.AccountID != "" && strings.TrimSpace(frame.Command.AccountID) != accountID {
			logCommandEvent(acctCtx, in.logger, slog.LevelWarn, accountID, "", "", deviceID, frame.Command.CSeq, frame.Command.Type, "stream_account_mismatch")
			continue
		}

		if frame.Command.BaselineCSeq > 0 {
			if err := in.AdvanceBaseline(acctCtx, accountID, deviceID, frame.Command.BaselineCSeq); err != nil {
				return err
			}
		}

		cmd := wireToCommand(frame.Command)
		cmd.AccountID = accountID
		cmd.DeviceID = deviceID

		ack, err := in.applyWithRetry(acctCtx, cmd)
		if err != nil {
			return err
		}

		ackFrame := StreamFrame{
			Type: FrameTypeAck,
			Ack:  &ack,
		}
		if err := encodeFrame(stream, ackFrame, in.maxFrameBytes); err != nil {
			return err
		}
	}
}

// RunSessionLoop owns the bot-side command sync stream lifecycle for one
// connected tunnel session. If OpenStream or RunStream exits early while ctx
// is still active, it backs off and reopens the sync stream. On fatal or
// repeated unrecoverable failures it closes sess so the tunnel client tears
// down the unhealthy session and reconnects cleanly instead of leaving a
// zombie online session with dead command delivery.
func (in *Inbox) RunSessionLoop(ctx context.Context, accountID, deviceID string, sess StreamSession) {
	if in == nil || sess == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	backoff := in.retryBackoffMin
	consecutiveFailures := 0

	waitBackoff := func() bool {
		timer := time.NewTimer(backoff)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			backoff *= 2
			if backoff > in.retryBackoffMax {
				backoff = in.retryBackoffMax
			}
			return true
		}
	}

	for ctx.Err() == nil {
		stream, openErr := sess.OpenStream()
		if openErr != nil {
			if ctx.Err() != nil {
				return
			}
			consecutiveFailures++
			logCommandEvent(ctx, in.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_open_error")
			if isFatalSessionError(openErr) || consecutiveFailures >= maxConsecutiveSessionFailures {
				logCommandEvent(ctx, in.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_session_close")
				_ = sess.Close()
				return
			}
			if !waitBackoff() {
				return
			}
			continue
		}

		startedAt := time.Now()
		runErr := in.RunStream(ctx, accountID, deviceID, stream)
		_ = stream.Close()

		if ctx.Err() != nil {
			return
		}

		if runErr != nil {
			logCommandEvent(ctx, in.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_run_error")
			if isFatalStreamError(runErr) {
				logCommandEvent(ctx, in.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_session_close")
				_ = sess.Close()
				return
			}
		}

		// Reset failure counter and backoff when the stream stayed healthy for
		// at least retryBackoffMax before dropping.
		if time.Since(startedAt) >= in.retryBackoffMax {
			consecutiveFailures = 0
			backoff = in.retryBackoffMin
		} else {
			consecutiveFailures++
			if consecutiveFailures >= maxConsecutiveSessionFailures {
				logCommandEvent(ctx, in.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_session_close")
				_ = sess.Close()
				return
			}
		}

		if !waitBackoff() {
			return
		}
	}
}

func isFatalSessionError(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, yamux.ErrSessionShutdown) || errors.Is(err, io.ErrClosedPipe)
}

func isFatalStreamError(err error) bool {
	return errors.Is(err, ports.ErrMissingAccount) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, ErrFrameTooLarge) ||
		errors.Is(err, ErrOutOfOrder)
}

func (in *Inbox) applyWithRetry(ctx context.Context, cmd ports.Command) (CommandAck, error) {
	backoff := in.retryBackoffMin
	var lastErr error
	for attempt := 0; attempt <= in.maxRetries; attempt++ {
		ack, err := in.Apply(ctx, cmd)
		if err == nil {
			return ack, nil
		}
		lastErr = err
		if errors.Is(err, ports.ErrInvalidInput) || errors.Is(err, ports.ErrMissingAccount) || errors.Is(err, ErrOutOfOrder) {
			return CommandAck{}, err
		}
		if attempt == in.maxRetries {
			break
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return CommandAck{}, ctx.Err()
		case <-timer.C:
		}
		backoff *= 2
		if backoff > in.retryBackoffMax {
			backoff = in.retryBackoffMax
		}
	}
	return CommandAck{}, lastErr
}

func (in *Inbox) recordAndMark(ctx context.Context, rec *InboxRecord) error {
	if in.recorder != nil {
		ev := CommandResultEvent{
			AccountID: rec.AccountID,
			DeviceID:  rec.DeviceID,
			CSeq:      rec.CSeq,
			Type:      rec.Type,
			Status:    rec.Status,
			Reason:    rec.Reason,
			Data:      cloneRawMessage(rec.Data),
			AppliedAt: rec.AppliedAt,
		}
		if err := in.recorder.RecordCommandResult(ctx, ev); err != nil {
			logCommandEvent(ctx, in.logger, slog.LevelWarn, rec.AccountID, "", "", rec.DeviceID, rec.CSeq, rec.Type, "result_record_error")
			return err
		}
	}
	rec.ResultRecorded = true
	rec.UpdatedAt = in.clock.Now().UTC()
	return in.store.Put(ctx, *rec)
}

func (in *Inbox) lockForDevice(accountID, deviceID string) *sync.Mutex {
	key := deviceKey{accountID: accountID, deviceID: deviceID}
	in.deviceMuLock.Lock()
	defer in.deviceMuLock.Unlock()
	mu, ok := in.deviceMus[key]
	if !ok {
		mu = &sync.Mutex{}
		in.deviceMus[key] = mu
	}
	return mu
}

func recordToAck(rec InboxRecord) CommandAck {
	return CommandAck{
		DeviceID:  rec.DeviceID,
		AccountID: rec.AccountID,
		CSeq:      rec.CSeq,
		Status:    rec.Status,
		Reason:    rec.Reason,
		Data:      cloneRawMessage(rec.Data),
		AppliedAt: rec.AppliedAt,
	}
}

type botAppBinding struct {
	registry *Registry
	inbox    *Inbox
}

var (
	botBindingsMu sync.RWMutex
	botBindings   = make(map[*botapp.App]*botAppBinding)
)

// InboxFromApp returns the *Inbox wired onto hugod's App, or nil if absent.
func InboxFromApp(a *botapp.App) *Inbox {
	if a == nil {
		return nil
	}
	botBindingsMu.RLock()
	defer botBindingsMu.RUnlock()
	if b := botBindings[a]; b != nil {
		return b.inbox
	}
	return nil
}

// RegistryFromApp returns the *Registry wired onto hugod's App, or nil if
// absent.
func RegistryFromApp(a *botapp.App) *Registry {
	if a == nil {
		return nil
	}
	botBindingsMu.RLock()
	defer botBindingsMu.RUnlock()
	if b := botBindings[a]; b != nil {
		return b.registry
	}
	return nil
}

// WireBot wires the bot-side command applier Registry and Inbox into hugod's
// composition root. When tunnelclient.Client is present on the app, it runs
// RunSessionLoop on every connected session so sync streams automatically
// reopen on transient exits and tear down broken sessions on fatal errors.
func WireBot(a *botapp.App) error {
	if a == nil {
		return nil
	}

	var reg *Registry
	if existing, ok := a.Appliers.(*Registry); ok && existing != nil {
		reg = existing
	} else {
		reg = NewRegistry()
		if a.Appliers == nil {
			a.Appliers = reg
		}
	}

	var store InboxStore
	var recorders []ResultRecorder
	if a.Store != nil && a.Store.DB() != nil {
		sqlStore, err := NewSQLiteInboxStore(context.Background(), a.Store.DB())
		if err != nil {
			return fmt.Errorf("sync/commands: wire bot sqlite inbox: %w", err)
		}
		store = sqlStore
		recorders = append(recorders, sqlStore)
	} else {
		memStore := NewMemoryInboxStore()
		store = memStore
		recorders = append(recorders, memStore)
	}
	if a.Bus != nil {
		recorders = append(recorders, NewBusResultRecorder(a.Bus))
	}

	var tp trace.TracerProvider
	if a.Telemetry != nil {
		tp = a.Telemetry.TracerProvider
	}

	inbox, err := NewInbox(InboxConfig{
		Registry:       reg,
		Store:          store,
		Recorder:       NewMultiResultRecorder(recorders...),
		Clock:          a.Clock,
		Logger:         a.Logger,
		TracerProvider: tp,
	})
	if err != nil {
		return fmt.Errorf("sync/commands: wire bot inbox: %w", err)
	}

	botBindingsMu.Lock()
	botBindings[a] = &botAppBinding{
		registry: reg,
		inbox:    inbox,
	}
	botBindingsMu.Unlock()

	a.AddCloseHook(func(context.Context) error {
		botBindingsMu.Lock()
		delete(botBindings, a)
		botBindingsMu.Unlock()
		return nil
	})

	if tc := tunnelclient.FromApp(a); tc != nil {
		tc.OnConnected(func(sessCtx context.Context, sess *tunnelclient.Session) {
			if sess == nil {
				return
			}
			info := sess.Info()
			inbox.RunSessionLoop(sessCtx, info.AccountID, info.DeviceID, sess)
		})
	}

	return nil
}

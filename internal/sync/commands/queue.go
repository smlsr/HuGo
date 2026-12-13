package commands

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// RepoNameQueue is the repository registry key used by WireCloud on
	// hugo-cloud's App.Repos.
	RepoNameQueue = "sync.commands.queue"

	// RepoNameSyncStreamHandler is the shared repository registry key holding
	// the active tunnelhub.SyncStreamHandler so multiple sync subsystems (such
	// as SYNC-COMMANDS and SYNC-INGEST) can chain/multiplex bot-opened yamux
	// streams without clobbering one another.
	RepoNameSyncStreamHandler = "tunnel.sync_stream_handler"

	repoNameSyncStreamOwner = "tunnel.sync_stream_handler.owner"

	// DefaultIdempotencyTTL is the default retention window for command-level
	// idempotency deduplication during Queue.Enqueue (aligned with
	// httpx.DefaultIdempotencyTTL = 24h).
	DefaultIdempotencyTTL = 24 * time.Hour
)

// CommandStore is the cloud-side durable storage contract used by Queue.
// Production wires DeviceCommandStore (wrapping internal/store/devices); tests
// may use either DeviceCommandStore or MemoryStore.
type CommandStore interface {
	Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error)
	GetByCSeq(ctx context.Context, deviceID string, cseq int64) (ports.Command, error)
	UpdateStatus(ctx context.Context, deviceID string, cseq int64, status ports.CommandStatus, result json.RawMessage) (ports.Command, error)
	ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error)
}

// DeviceCommandStore adapts *devices.CommandRepo to CommandStore. When
// constructed with a *gorm.DB via NewDeviceCommandStoreWithDB, idempotency
// deduplication executes a direct indexed SQL query instead of scanning
// historical commands from cseq=0.
type DeviceCommandStore struct {
	repo    *devices.CommandRepo
	db      *gorm.DB
	dialect devices.Dialect
}

// NewDeviceCommandStore wraps a DB-DEVICES CommandRepo.
func NewDeviceCommandStore(repo *devices.CommandRepo) *DeviceCommandStore {
	return &DeviceCommandStore{repo: repo}
}

// NewDeviceCommandStoreWithDB wraps a DB-DEVICES CommandRepo along with its
// underlying *gorm.DB and dialect so idempotency lookup uses a direct SQL query
// bounded by created_at > createdAfter and ORDER BY cseq DESC LIMIT 1.
func NewDeviceCommandStoreWithDB(repo *devices.CommandRepo, db *gorm.DB, dialect devices.Dialect) *DeviceCommandStore {
	return &DeviceCommandStore{
		repo:    repo,
		db:      db,
		dialect: dialect,
	}
}

func (s *DeviceCommandStore) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if s == nil || s.repo == nil {
		return ports.Command{}, fmt.Errorf("%w: device command repo is nil", ports.ErrInvalidInput)
	}
	cmd, err := s.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

func (s *DeviceCommandStore) GetByCSeq(ctx context.Context, deviceID string, cseq int64) (ports.Command, error) {
	if s == nil || s.repo == nil {
		return ports.Command{}, fmt.Errorf("%w: device command repo is nil", ports.ErrInvalidInput)
	}
	cmd, err := s.repo.GetByCSeq(ctx, deviceID, cseq)
	if err != nil {
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

func (s *DeviceCommandStore) UpdateStatus(ctx context.Context, deviceID string, cseq int64, status ports.CommandStatus, result json.RawMessage) (ports.Command, error) {
	if s == nil || s.repo == nil {
		return ports.Command{}, fmt.Errorf("%w: device command repo is nil", ports.ErrInvalidInput)
	}
	var resPtr *devices.JSONB
	if len(result) > 0 {
		jb := devices.JSONB(cloneRawMessage(result))
		resPtr = &jb
	}
	cmd, err := s.repo.UpdateStatus(ctx, deviceID, cseq, string(status), resPtr)
	if err != nil {
		if errors.Is(err, ports.ErrConflict) {
			return ports.Command{}, fmt.Errorf("%w: %v", ErrCommandFinal, err)
		}
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

func (s *DeviceCommandStore) ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("%w: device command repo is nil", ports.ErrInvalidInput)
	}
	rows, err := s.repo.ListUnacked(ctx, deviceID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]ports.Command, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.ToPortCommand())
	}
	return out, nil
}

type idempotentCommandStore interface {
	FindByIdempotencyKey(ctx context.Context, deviceID, cmdType, idemRecordID string, createdAfter time.Time) (ports.Command, bool, error)
}

type payloadIdempotencyMeta struct {
	IdempotencyRecordID string `json:"idempotency_record_id"`
	RequestHash         string `json:"request_hash"`
}

func extractPayloadIdempotency(payload json.RawMessage) (string, string) {
	if len(payload) == 0 {
		return "", ""
	}
	var meta payloadIdempotencyMeta
	if err := json.Unmarshal(payload, &meta); err != nil {
		return "", ""
	}
	return strings.TrimSpace(meta.IdempotencyRecordID), strings.TrimSpace(meta.RequestHash)
}

func (s *DeviceCommandStore) FindByIdempotencyKey(ctx context.Context, deviceID, cmdType, idemRecordID string, createdAfter time.Time) (ports.Command, bool, error) {
	if s == nil || s.repo == nil {
		return ports.Command{}, false, fmt.Errorf("%w: device command repo is nil", ports.ErrInvalidInput)
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, false, err
	}
	deviceID = strings.TrimSpace(deviceID)
	cmdType = strings.TrimSpace(cmdType)
	idemRecordID = strings.TrimSpace(idemRecordID)
	if deviceID == "" || cmdType == "" || idemRecordID == "" {
		return ports.Command{}, false, nil
	}

	if s.db != nil {
		q := s.db.WithContext(ctx).Model(&devices.Command{}).
			Where("account_id = ? AND device_id = ? AND type = ?", accountID, deviceID, cmdType)
		if !createdAfter.IsZero() {
			q = q.Where("created_at > ?", createdAfter.UTC())
		}
		if s.dialect == devices.DialectSQLite {
			q = q.Where("json_extract(payload, '$.idempotency_record_id') = ?", idemRecordID)
		} else {
			q = q.Where("payload->>'idempotency_record_id' = ?", idemRecordID)
		}
		var row devices.Command
		err := q.Order("cseq DESC").Limit(1).Take(&row).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.Command{}, false, nil
			}
			return ports.Command{}, false, err
		}
		cmd := row.ToPortCommand()
		if !createdAfter.IsZero() && !cmd.CreatedAt.After(createdAfter.UTC()) {
			return ports.Command{}, false, nil
		}
		return cmd, true, nil
	}

	var (
		latest ports.Command
		found  bool
		cursor string
	)
	for {
		page, listErr := s.repo.List(ctx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Cursor: cursor,
			Filter: map[string]string{
				"device_id": deviceID,
				"type":      cmdType,
			},
		})
		if listErr != nil {
			return ports.Command{}, false, listErr
		}
		for _, r := range page.Items {
			cmd := r.ToPortCommand()
			if !createdAfter.IsZero() && !cmd.CreatedAt.After(createdAfter.UTC()) {
				continue
			}
			if recID, _ := extractPayloadIdempotency(cmd.Payload); recID == idemRecordID {
				if !found || cmd.CSeq > latest.CSeq {
					latest = cmd
					found = true
				}
			}
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return latest, found, nil
}

type deviceKey struct {
	accountID string
	deviceID  string
}

type idemIndexKey struct {
	accountID    string
	deviceID     string
	cmdType      string
	idemRecordID string
}

// MemoryStore is a thread-safe, tenant-isolated in-memory CommandStore that
// enforces the same monotonic cseq allocation and terminal-status invariants as
// DeviceCommandStore.
type MemoryStore struct {
	mu        sync.RWMutex
	clock     ports.Clock
	seqs      map[deviceKey]int64
	cmds      map[deviceKey][]ports.Command
	idemIndex map[idemIndexKey]int64
}

// NewMemoryStore constructs an in-memory CommandStore.
func NewMemoryStore(clock ports.Clock) *MemoryStore {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemoryStore{
		clock:     clock,
		seqs:      make(map[deviceKey]int64),
		cmds:      make(map[deviceKey][]ports.Command),
		idemIndex: make(map[idemIndexKey]int64),
	}
}

func (m *MemoryStore) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	cmdType = strings.TrimSpace(cmdType)
	if deviceID == "" || cmdType == "" {
		return ports.Command{}, fmt.Errorf("%w: device_id and command type are required", ports.ErrInvalidInput)
	}
	normPayload, err := normalizeJSONPayload(payload)
	if err != nil {
		return ports.Command{}, err
	}

	key := deviceKey{accountID: accountID, deviceID: deviceID}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seqs[key]++
	cmd := ports.Command{
		DeviceID:  deviceID,
		CSeq:      m.seqs[key],
		AccountID: accountID,
		Type:      cmdType,
		Payload:   normPayload,
		Status:    ports.CommandStatusPending,
		CreatedAt: m.clock.Now().UTC(),
	}
	m.cmds[key] = append(m.cmds[key], clonePortCommand(cmd))
	if recID, _ := extractPayloadIdempotency(normPayload); recID != "" {
		m.idemIndex[idemIndexKey{
			accountID:    accountID,
			deviceID:     deviceID,
			cmdType:      cmdType,
			idemRecordID: recID,
		}] = cmd.CSeq
	}
	return clonePortCommand(cmd), nil
}

func (m *MemoryStore) GetByCSeq(ctx context.Context, deviceID string, cseq int64) (ports.Command, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" || cseq <= 0 {
		return ports.Command{}, fmt.Errorf("%w: device_id and positive cseq are required", ports.ErrInvalidInput)
	}
	key := deviceKey{accountID: accountID, deviceID: deviceID}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, cmd := range m.cmds[key] {
		if cmd.CSeq == cseq {
			return clonePortCommand(cmd), nil
		}
	}
	return ports.Command{}, ports.ErrNotFound
}

func (m *MemoryStore) UpdateStatus(ctx context.Context, deviceID string, cseq int64, status ports.CommandStatus, result json.RawMessage) (ports.Command, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" || cseq <= 0 {
		return ports.Command{}, fmt.Errorf("%w: device_id and positive cseq are required", ports.ErrInvalidInput)
	}
	switch status {
	case ports.CommandStatusPending, ports.CommandStatusDelivered, ports.CommandStatusApplied, ports.CommandStatusRejected:
	default:
		return ports.Command{}, fmt.Errorf("%w: invalid command status %q", ports.ErrInvalidInput, status)
	}

	key := deviceKey{accountID: accountID, deviceID: deviceID}
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.cmds[key]
	for i := range list {
		if list[i].CSeq != cseq {
			continue
		}
		cur := list[i].Status
		if isTerminalStatus(cur) {
			return ports.Command{}, ErrCommandFinal
		}
		if cur == ports.CommandStatusDelivered && status == ports.CommandStatusPending {
			return ports.Command{}, fmt.Errorf("%w: cannot transition delivered command back to pending", ports.ErrConflict)
		}
		list[i].Status = status
		if len(result) > 0 {
			list[i].Result = cloneRawMessage(result)
		}
		m.cmds[key] = list
		return clonePortCommand(list[i]), nil
	}
	return ports.Command{}, ports.ErrNotFound
}

func (m *MemoryStore) ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return nil, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	if limit <= 0 || limit > ports.MaxPageLimit {
		limit = DefaultDrainBatchSize
	}

	key := deviceKey{accountID: accountID, deviceID: deviceID}
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.cmds[key]
	out := make([]ports.Command, 0, len(list))
	for _, cmd := range list {
		if cmd.Status == ports.CommandStatusPending || cmd.Status == ports.CommandStatusDelivered {
			out = append(out, clonePortCommand(cmd))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CSeq < out[j].CSeq })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) FindByIdempotencyKey(ctx context.Context, deviceID, cmdType, idemRecordID string, createdAfter time.Time) (ports.Command, bool, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, false, err
	}
	deviceID = strings.TrimSpace(deviceID)
	cmdType = strings.TrimSpace(cmdType)
	idemRecordID = strings.TrimSpace(idemRecordID)
	if deviceID == "" || cmdType == "" || idemRecordID == "" {
		return ports.Command{}, false, nil
	}

	key := deviceKey{accountID: accountID, deviceID: deviceID}
	idxKey := idemIndexKey{
		accountID:    accountID,
		deviceID:     deviceID,
		cmdType:      cmdType,
		idemRecordID: idemRecordID,
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cseq, ok := m.idemIndex[idxKey]
	if !ok || cseq <= 0 {
		return ports.Command{}, false, nil
	}
	list := m.cmds[key]
	if int(cseq) <= len(list) && list[cseq-1].CSeq == cseq {
		cmd := list[cseq-1]
		if !createdAfter.IsZero() && !cmd.CreatedAt.After(createdAfter.UTC()) {
			return ports.Command{}, false, nil
		}
		return clonePortCommand(cmd), true, nil
	}
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].CSeq == cseq {
			if !createdAfter.IsZero() && !list[i].CreatedAt.After(createdAfter.UTC()) {
				return ports.Command{}, false, nil
			}
			return clonePortCommand(list[i]), true, nil
		}
	}
	return ports.Command{}, false, nil
}

func clonePortCommand(c ports.Command) ports.Command {
	c.Payload = cloneRawMessage(c.Payload)
	c.Result = cloneRawMessage(c.Result)
	return c
}

// QueueConfig configures a cloud-side command Queue.
type QueueConfig struct {
	Store CommandStore
	// StoreLookup optionally resolves the active CommandStore dynamically at
	// call time (used by WireCloud so late-registered lazy stores on RoleHub
	// are picked up without eager DB I/O).
	StoreLookup func() CommandStore
	Bus         ports.Bus
	// BusLookup optionally resolves the active ports.Bus dynamically at call
	// time so wiring order never snapshots a nil a.Bus.
	BusLookup           func() ports.Bus
	Clock               ports.Clock
	Logger              *slog.Logger
	TracerProvider      trace.TracerProvider
	DrainBatchSize      int
	MaxFrameBytes       int64
	HelloTimeout        time.Duration
	DrainPollInterval   time.Duration
	BusReconnectBackoff time.Duration
	// OnAck is an optional callback invoked after a command transitions to
	// applied or rejected. It is not called for idempotent duplicate acks.
	OnAck func(ctx context.Context, cmd ports.Command, ack CommandAck)
	// PublishResults, when true, publishes a secret-free CommandResultEvent on
	// BusTopicCommandResult whenever HandleAck records a terminal ack so
	// cloud subscribers on any replica (such as API-OFFLINE's Notifier) receive
	// drained command results.
	PublishResults bool
	// IdempotencyTTL bounds how long command payloads carrying
	// idempotency_record_id remain eligible for Enqueue deduplication
	// (created_at > now - IdempotencyTTL). Defaults to DefaultIdempotencyTTL (24h).
	IdempotencyTTL time.Duration
}

type activeDeviceStream struct {
	cancel context.CancelFunc
	notify chan struct{}
}

// Queue is the cloud-side command queue implementing ports.Commands. It assigns
// per-device monotonic cseq values, drains unacked commands over connected sync
// streams in ascending cseq order, and enforces that applied and rejected
// terminal states are final and never retried.
type Queue struct {
	store               CommandStore
	storeLookup         func() CommandStore
	bus                 ports.Bus
	busLookup           func() ports.Bus
	clock               ports.Clock
	logger              *slog.Logger
	tracer              trace.Tracer
	drainBatchSize      int
	maxFrameBytes       int64
	helloTimeout        time.Duration
	drainPollInterval   time.Duration
	busReconnectBackoff time.Duration
	publishResults      bool
	idempotencyTTL      time.Duration

	mu                  sync.Mutex
	onAcks              []func(ctx context.Context, cmd ports.Command, ack CommandAck)
	streams             map[deviceKey]*activeDeviceStream
	fallbackSyncHandler tunnelhub.SyncStreamHandler
	boundHubs           map[*tunnelhub.Hub]bool
	idemInFlight        map[string]chan struct{}
}

var _ ports.Commands = (*Queue)(nil)

// NewQueue constructs a cloud-side command Queue.
func NewQueue(cfg QueueConfig) (*Queue, error) {
	if cfg.Store == nil && cfg.StoreLookup == nil {
		return nil, fmt.Errorf("%w: queue store is required", ports.ErrInvalidInput)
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
	batchSize := cfg.DrainBatchSize
	if batchSize <= 0 || batchSize > ports.MaxPageLimit {
		batchSize = DefaultDrainBatchSize
	}
	maxFrame := cfg.MaxFrameBytes
	if maxFrame <= 0 {
		maxFrame = DefaultMaxFrameBytes
	}
	helloTimeout := cfg.HelloTimeout
	if helloTimeout <= 0 {
		helloTimeout = DefaultHelloTimeout
	}
	drainPoll := cfg.DrainPollInterval
	if drainPoll <= 0 {
		drainPoll = DefaultDrainPollInterval
	}
	busBackoff := cfg.BusReconnectBackoff
	if busBackoff <= 0 {
		busBackoff = DefaultBusReconnectBackoff
	}
	idemTTL := cfg.IdempotencyTTL
	if idemTTL <= 0 {
		idemTTL = DefaultIdempotencyTTL
	}

	var onAcks []func(ctx context.Context, cmd ports.Command, ack CommandAck)
	if cfg.OnAck != nil {
		onAcks = append(onAcks, cfg.OnAck)
	}

	return &Queue{
		store:               cfg.Store,
		storeLookup:         cfg.StoreLookup,
		bus:                 cfg.Bus,
		busLookup:           cfg.BusLookup,
		clock:               clk,
		logger:              logger,
		tracer:              tp.Tracer("hugo/internal/sync/commands/queue"),
		drainBatchSize:      batchSize,
		maxFrameBytes:       maxFrame,
		helloTimeout:        helloTimeout,
		drainPollInterval:   drainPoll,
		busReconnectBackoff: busBackoff,
		publishResults:      cfg.PublishResults,
		idempotencyTTL:      idemTTL,
		onAcks:              onAcks,
		streams:             make(map[deviceKey]*activeDeviceStream),
		boundHubs:           make(map[*tunnelhub.Hub]bool),
		idemInFlight:        make(map[string]chan struct{}),
	}, nil
}

// AddOnAck registers an additional terminal-ack observer invoked whenever
// HandleAck transitions a command to applied or rejected. Safe to call after
// NewQueue (for example from downstream wire.go modules such as API-OFFLINE).
func (q *Queue) AddOnAck(fn func(ctx context.Context, cmd ports.Command, ack CommandAck)) {
	if q == nil || fn == nil {
		return
	}
	q.mu.Lock()
	q.onAcks = append(q.onAcks, fn)
	q.mu.Unlock()
}

func (q *Queue) acquireIdemSlot(ctx context.Context, key string) (func(), error) {
	for {
		q.mu.Lock()
		waitCh, busy := q.idemInFlight[key]
		if !busy {
			ch := make(chan struct{})
			q.idemInFlight[key] = ch
			q.mu.Unlock()
			return func() {
				q.mu.Lock()
				delete(q.idemInFlight, key)
				close(ch)
				q.mu.Unlock()
			}, nil
		}
		q.mu.Unlock()

		select {
		case <-waitCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (q *Queue) activeStore() CommandStore {
	if q.storeLookup != nil {
		if st := q.storeLookup(); st != nil {
			return st
		}
	}
	return q.store
}

func (q *Queue) activeBus() ports.Bus {
	if q.busLookup != nil {
		if b := q.busLookup(); b != nil {
			return b
		}
	}
	return q.bus
}

// Enqueue persists a new pending command for deviceID with the next monotonic
// per-device cseq and wakes any active sync stream for that device. Commands
// whose encoded wire frame would exceed MaxFrameBytes are rejected before
// persistence so they can never head-of-line wedge a device stream.
func (q *Queue) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	cmdType = strings.TrimSpace(cmdType)
	if deviceID == "" || cmdType == "" {
		return ports.Command{}, fmt.Errorf("%w: device_id and command type are required", ports.ErrInvalidInput)
	}
	normPayload, err := normalizeJSONPayload(payload)
	if err != nil {
		return ports.Command{}, err
	}

	// Validate worst-case encoded wire frame size BEFORE allocating a cseq or
	// writing to durable storage so an oversized command can never wedge drain.
	probeFrame := StreamFrame{
		Type: FrameTypeCommand,
		Command: &CommandWire{
			DeviceID:     deviceID,
			CSeq:         math.MaxInt64,
			AccountID:    accountID,
			Type:         cmdType,
			Payload:      normPayload,
			CreatedAt:    q.clock.Now().UTC(),
			BaselineCSeq: math.MaxInt64,
		},
	}
	if _, err := marshalFrameBytes(probeFrame, q.maxFrameBytes); err != nil {
		logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, cmdType, "enqueue_frame_too_large")
		return ports.Command{}, err
	}

	st := q.activeStore()
	if st == nil {
		return ports.Command{}, fmt.Errorf("%w: queue store is nil", ports.ErrInvalidInput)
	}

	ctx, span := q.tracer.Start(ctx, "sync.commands.enqueue",
		trace.WithAttributes(attribute.String("command.type", cmdType)))
	defer span.End()

	if idemRecID, reqHash := extractPayloadIdempotency(normPayload); idemRecID != "" {
		slotKey := accountID + "\x00" + deviceID + "\x00" + cmdType + "\x00" + idemRecID
		release, waitErr := q.acquireIdemSlot(ctx, slotKey)
		if waitErr != nil {
			return ports.Command{}, waitErr
		}
		defer release()

		if idemStore, ok := st.(idempotentCommandStore); ok {
			createdAfter := q.clock.Now().UTC().Add(-q.idempotencyTTL)
			existing, found, findErr := idemStore.FindByIdempotencyKey(ctx, deviceID, cmdType, idemRecID, createdAfter)
			if findErr != nil {
				span.RecordError(findErr)
				span.SetStatus(codes.Error, "enqueue idempotency lookup failed")
				logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, cmdType, "enqueue_idem_lookup_error")
				return ports.Command{}, findErr
			}
			if found {
				_, existingHash := extractPayloadIdempotency(existing.Payload)
				if reqHash != "" && existingHash != "" && existingHash != reqHash {
					logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, existing.CSeq, cmdType, "enqueue_idem_conflict")
					return ports.Command{}, fmt.Errorf("%w: idempotency key already used with different request payload", ports.ErrConflict)
				}
				logCommandEvent(ctx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, existing.CSeq, existing.Type, "enqueue_idem_replay")
				return existing, nil
			}
		}
	}

	cmd, err := st.Enqueue(ctx, deviceID, cmdType, normPayload)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "enqueue failed")
		logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, cmdType, "enqueue_error")
		return ports.Command{}, err
	}

	q.notifyDevice(accountID, deviceID)
	q.publishEnqueuedHint(ctx, EnqueuedHint{
		AccountID: accountID,
		DeviceID:  deviceID,
		CSeq:      cmd.CSeq,
	})

	logCommandEvent(ctx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, cmd.CSeq, cmd.Type, "enqueued")
	return cmd, nil
}

// Get fetches a single command by (deviceID, cseq) within the caller's tenant.
func (q *Queue) Get(ctx context.Context, deviceID string, cseq int64) (ports.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	st := q.activeStore()
	if st == nil {
		return ports.Command{}, fmt.Errorf("%w: queue store is nil", ports.ErrInvalidInput)
	}
	return st.GetByCSeq(ctx, strings.TrimSpace(deviceID), cseq)
}

// ListUnacked returns all pending or delivered commands for deviceID ordered by
// ascending cseq. Applied and rejected commands are never returned.
func (q *Queue) ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	st := q.activeStore()
	if st == nil {
		return nil, fmt.Errorf("%w: queue store is nil", ports.ErrInvalidInput)
	}
	if limit <= 0 || limit > ports.MaxPageLimit {
		limit = q.drainBatchSize
	}
	return st.ListUnacked(ctx, strings.TrimSpace(deviceID), limit)
}

// HasActiveStream reports whether a sync stream is currently registered for
// (accountID, deviceID).
func (q *Queue) HasActiveStream(accountID, deviceID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	_, ok := q.streams[deviceKey{accountID: accountID, deviceID: deviceID}]
	return ok
}

// HandleAck processes one bot acknowledgment for (accountID, deviceID).
//
// Invariants enforced:
//   - Only terminal statuses (applied, rejected) are accepted.
//   - Rejected commands MUST carry a non-empty reason and are final.
//   - Duplicate acks with the same terminal status are idempotent no-ops.
//   - Conflicting acks against an already terminal command return ErrCommandFinal.
func (q *Queue) HandleAck(ctx context.Context, accountID, deviceID string, ack CommandAck) (ports.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	accountID = strings.TrimSpace(accountID)
	deviceID = strings.TrimSpace(deviceID)
	if accountID == "" {
		return ports.Command{}, ports.ErrMissingAccount
	}
	if deviceID == "" || ack.CSeq <= 0 {
		return ports.Command{}, fmt.Errorf("%w: device_id and positive cseq are required", ports.ErrInvalidInput)
	}
	if ack.DeviceID != "" && strings.TrimSpace(ack.DeviceID) != deviceID {
		return ports.Command{}, fmt.Errorf("%w: ack device_id mismatch", ports.ErrInvalidInput)
	}
	if ack.AccountID != "" && strings.TrimSpace(ack.AccountID) != accountID {
		return ports.Command{}, fmt.Errorf("%w: ack account_id mismatch", ports.ErrInvalidInput)
	}
	if !isTerminalStatus(ack.Status) {
		return ports.Command{}, fmt.Errorf("%w: ack status must be applied or rejected", ports.ErrInvalidInput)
	}
	reason := strings.TrimSpace(ack.Reason)
	if ack.Status == ports.CommandStatusRejected && reason == "" {
		return ports.Command{}, fmt.Errorf("%w: rejected command ack requires a reason", ports.ErrInvalidInput)
	}
	data, err := normalizeOptionalJSON(ack.Data)
	if err != nil {
		return ports.Command{}, err
	}

	st := q.activeStore()
	if st == nil {
		return ports.Command{}, fmt.Errorf("%w: queue store is nil", ports.ErrInvalidInput)
	}

	acctCtx := ports.WithAccount(ctx, accountID)
	acctCtx, span := q.tracer.Start(acctCtx, "sync.commands.ack",
		trace.WithAttributes(attribute.String("command.status", string(ack.Status))))
	defer span.End()

	existing, err := st.GetByCSeq(acctCtx, deviceID, ack.CSeq)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "ack lookup failed")
		return ports.Command{}, err
	}

	if isTerminalStatus(existing.Status) {
		if existing.Status == ack.Status {
			logCommandEvent(acctCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, existing.CSeq, existing.Type, "ack_duplicate")
			return existing, nil
		}
		logCommandEvent(acctCtx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, existing.CSeq, existing.Type, "ack_conflict_final")
		return ports.Command{}, ErrCommandFinal
	}

	appliedAt := ack.AppliedAt.UTC()
	if appliedAt.IsZero() {
		appliedAt = q.clock.Now().UTC()
	}
	resultDoc := CommandResultPayload{
		Status:    ack.Status,
		Reason:    reason,
		Data:      data,
		AppliedAt: appliedAt,
	}
	resultBytes, err := json.Marshal(resultDoc)
	if err != nil {
		return ports.Command{}, fmt.Errorf("sync/commands: marshal command result: %w", err)
	}

	updated, err := st.UpdateStatus(acctCtx, deviceID, ack.CSeq, ack.Status, resultBytes)
	if err != nil {
		if errors.Is(err, ports.ErrConflict) {
			// Handle concurrent duplicate ack cleanly while keeping conflicting
			// terminal transitions strictly rejected.
			reRead, getErr := st.GetByCSeq(acctCtx, deviceID, ack.CSeq)
			if getErr == nil && isTerminalStatus(reRead.Status) {
				if reRead.Status == ack.Status {
					logCommandEvent(acctCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, reRead.CSeq, reRead.Type, "ack_duplicate")
					return reRead, nil
				}
				return ports.Command{}, ErrCommandFinal
			}
			return ports.Command{}, ErrCommandFinal
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "ack persist failed")
		return ports.Command{}, err
	}

	outcome := "acked_applied"
	if ack.Status == ports.CommandStatusRejected {
		outcome = "acked_rejected"
	}
	logCommandEvent(acctCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, updated.CSeq, updated.Type, outcome)

	ackCopy := CommandAck{
		DeviceID:  deviceID,
		AccountID: accountID,
		CSeq:      ack.CSeq,
		Status:    ack.Status,
		Reason:    reason,
		Data:      data,
		AppliedAt: appliedAt,
	}

	q.mu.Lock()
	callbacks := make([]func(ctx context.Context, cmd ports.Command, ack CommandAck), len(q.onAcks))
	copy(callbacks, q.onAcks)
	q.mu.Unlock()

	for _, cb := range callbacks {
		if cb != nil {
			cb(acctCtx, updated, ackCopy)
		}
	}

	if q.publishResults {
		q.publishCommandResult(acctCtx, CommandResultEvent{
			AccountID: accountID,
			DeviceID:  deviceID,
			CSeq:      updated.CSeq,
			Type:      updated.Type,
			Status:    ack.Status,
			Reason:    reason,
			Data:      data,
			AppliedAt: appliedAt,
		})
	}

	// Trigger another drain pass in case more than DrainBatchSize commands were
	// queued and earlier items just became terminal.
	q.notifyDevice(accountID, deviceID)
	return updated, nil
}

// SetFallbackSyncStreamHandler registers a chained tunnelhub.SyncStreamHandler
// invoked for bot-opened sync streams whose first frame is not commands.hello
// (for example, SYNC-INGEST event streams). All already-peeked bytes are
// replayed losslessly to fn via a wrapped net.Conn.
func (q *Queue) SetFallbackSyncStreamHandler(fn tunnelhub.SyncStreamHandler) {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.fallbackSyncHandler = fn
	q.mu.Unlock()
}

func (q *Queue) getFallbackSyncStreamHandler() tunnelhub.SyncStreamHandler {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.fallbackSyncHandler
}

// prefixedConn replays peeked bytes before delegating subsequent Reads to the
// underlying net.Conn so a chained sync stream handler receives every byte.
type prefixedConn struct {
	net.Conn
	prefix *bytes.Reader
}

func (c *prefixedConn) Read(p []byte) (int, error) {
	if c.prefix != nil && c.prefix.Len() > 0 {
		return c.prefix.Read(p)
	}
	return c.Conn.Read(p)
}

// HandleSyncStream satisfies tunnelhub.SyncStreamHandler. It inspects the
// initial frame first: commands.hello streams are handled by Queue (which owns
// closing stream when done), while non-command streams are forwarded
// losslessly to any chained fallback SyncStreamHandler without disrupting an
// active command stream.
func (q *Queue) HandleSyncStream(ctx context.Context, sess *tunnelhub.Session, stream net.Conn) {
	if stream == nil {
		return
	}
	if sess == nil {
		_ = stream.Close()
		return
	}
	var fallback func(context.Context, net.Conn)
	if fb := q.getFallbackSyncStreamHandler(); fb != nil {
		fallback = func(fCtx context.Context, conn net.Conn) {
			fb(fCtx, sess, conn)
		}
	}
	q.HandleSyncConn(ctx, sess.AccountID(), sess.DeviceID(), stream, fallback)
}

// HandleSyncConn multiplexes one authenticated bot-opened net.Conn by peeking
// the first NDJSON line: commands.hello streams are served by Queue (closing
// stream on return), while non-command streams replay all peeked/buffered
// bytes losslessly to fallback (if non-nil) without touching q.streams.
func (q *Queue) HandleSyncConn(ctx context.Context, accountID, deviceID string, stream net.Conn, fallback func(context.Context, net.Conn)) {
	if stream == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	accountID = strings.TrimSpace(accountID)
	deviceID = strings.TrimSpace(deviceID)
	if accountID == "" || deviceID == "" {
		_ = stream.Close()
		return
	}

	br := bufio.NewReader(stream)
	firstLine, maybeJSON, err := q.sniffSyncStreamHeader(ctx, stream, br)
	if err != nil {
		logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_hello_rejected")
		_ = stream.Close()
		return
	}

	var frame StreamFrame
	isCommandHello := false
	if maybeJSON && json.Unmarshal(bytes.TrimSpace(firstLine), &frame) == nil && frame.Type == FrameTypeHello {
		isCommandHello = true
	}

	if !isCommandHello {
		if fallback != nil {
			buffered := make([]byte, br.Buffered())
			if len(buffered) > 0 {
				_, _ = io.ReadFull(br, buffered)
			}
			prefix := make([]byte, 0, len(firstLine)+len(buffered))
			prefix = append(prefix, firstLine...)
			prefix = append(prefix, buffered...)
			wrapped := &prefixedConn{Conn: stream, prefix: bytes.NewReader(prefix)}
			logCommandEvent(ctx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, 0, "", "stream_forwarded_fallback")
			fallback(ctx, wrapped)
			return
		}
		logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_hello_rejected")
		_ = stream.Close()
		return
	}

	defer func() { _ = stream.Close() }()
	if err := validateHelloFrame(frame, accountID, deviceID); err != nil {
		logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_hello_rejected")
		return
	}
	_ = q.serveValidatedStream(ctx, accountID, deviceID, stream, br, frame)
}

type readDeadlineSetter interface {
	SetReadDeadline(time.Time) error
}

// ServeStream serves one authenticated bot command stream until ctx cancels,
// the peer disconnects, an error tears down the stream, or a newer validated
// command stream supersedes it for the same device.
//
// ServeStream validates FrameTypeHello FIRST before claiming q.streams[key] or
// starting delivery so non-command streams, probes, or timed-out streams never
// disrupt an active healthy command stream.
func (q *Queue) ServeStream(ctx context.Context, accountID, deviceID string, stream io.ReadWriter) error {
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

	br := bufio.NewReader(stream)
	hello, err := q.readHello(ctx, accountID, deviceID, stream, br)
	if err != nil {
		logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_hello_rejected")
		return err
	}
	return q.serveValidatedStream(ctx, accountID, deviceID, stream, br, hello)
}

func (q *Queue) serveValidatedStream(
	ctx context.Context,
	accountID, deviceID string,
	stream io.ReadWriter,
	br *bufio.Reader,
	hello StreamFrame,
) error {
	streamCtx, cancel := context.WithCancel(ports.WithAccount(ctx, accountID))
	defer cancel()

	// Ensure blocked stream Reads unblock whenever streamCtx cancels.
	closer, hasCloser := stream.(io.Closer)
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	if hasCloser {
		go func() {
			defer close(watchDone)
			select {
			case <-streamCtx.Done():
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

	logCommandEvent(streamCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, hello.LastCSeq, "", "stream_hello")

	// Claim the active device slot only after hello succeeded.
	ds := &activeDeviceStream{
		cancel: cancel,
		notify: make(chan struct{}, 1),
	}
	key := deviceKey{accountID: accountID, deviceID: deviceID}

	q.mu.Lock()
	if prev, exists := q.streams[key]; exists && prev != nil {
		prev.cancel()
	}
	q.streams[key] = ds
	q.mu.Unlock()

	defer func() {
		q.mu.Lock()
		if cur, ok := q.streams[key]; ok && cur == ds {
			delete(q.streams, key)
		}
		q.mu.Unlock()
	}()

	logCommandEvent(streamCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, 0, "", "stream_connected")

	writerDone := make(chan error, 1)
	go func() {
		wErr := q.runStreamWriter(streamCtx, accountID, deviceID, stream, ds.notify)
		// Immediately tear down streamCtx + stream when writer exits so
		// runStreamReader unblocks, q.streams unregisters this dead stream,
		// and the bot session loop reopens a fresh command stream cleanly.
		cancel()
		if hasCloser {
			_ = closer.Close()
		}
		writerDone <- wErr
	}()

	readErr := q.runStreamReader(streamCtx, accountID, deviceID, br)
	cancel()
	if hasCloser {
		_ = closer.Close()
	}
	writeErr := <-writerDone

	logCommandEvent(streamCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, 0, "", "stream_closed")

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if writeErr != nil && !errors.Is(writeErr, context.Canceled) && !errors.Is(writeErr, io.EOF) && !errors.Is(writeErr, net.ErrClosed) {
		return writeErr
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, context.Canceled) && !errors.Is(readErr, net.ErrClosed) {
		return readErr
	}
	return nil
}

// sniffSyncStreamHeader reads just enough bytes from br under helloTimeout to
// classify a bot-opened sync stream. If the first non-whitespace byte is not
// '{', it returns immediately with maybeJSON=false so non-JSON / non-newline
// fallback protocols forward without blocking on '\n'. Otherwise it reads the
// first newline-delimited JSON frame bounded by maxFrameBytes.
func (q *Queue) sniffSyncStreamHeader(ctx context.Context, stream io.ReadWriter, br *bufio.Reader) ([]byte, bool, error) {
	ds, hasDeadline := stream.(readDeadlineSetter)
	if hasDeadline {
		_ = ds.SetReadDeadline(time.Now().Add(q.helloTimeout))
		defer func() { _ = ds.SetReadDeadline(time.Time{}) }()
	}
	// Watch ctx (and helloTimeout when stream has no SetReadDeadline) so Read
	// never hangs indefinitely.
	done := make(chan struct{})
	watchDone := make(chan struct{})
	if closer, ok := stream.(io.Closer); ok {
		go func() {
			defer close(watchDone)
			if hasDeadline {
				select {
				case <-ctx.Done():
					_ = closer.Close()
				case <-done:
				}
				return
			}
			timer := time.NewTimer(q.helloTimeout)
			defer timer.Stop()
			select {
			case <-timer.C:
				_ = closer.Close()
			case <-ctx.Done():
				_ = closer.Close()
			case <-done:
			}
		}()
	} else {
		close(watchDone)
	}
	defer func() {
		close(done)
		<-watchDone
	}()

	var buf bytes.Buffer
	for {
		b, err := br.ReadByte()
		if err != nil {
			return nil, false, err
		}
		if int64(buf.Len()+1) > q.maxFrameBytes {
			return nil, false, ErrFrameTooLarge
		}
		buf.WriteByte(b)
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		case '{':
			goto readJSONLine
		default:
			return buf.Bytes(), false, nil
		}
	}

readJSONLine:
	for {
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			if int64(buf.Len()+len(chunk)) > q.maxFrameBytes {
				return nil, false, ErrFrameTooLarge
			}
			buf.Write(chunk)
		}
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			break
		}
		return nil, false, err
	}
	if len(bytes.TrimSpace(buf.Bytes())) == 0 {
		return nil, false, fmt.Errorf("%w: empty frame", ports.ErrInvalidInput)
	}
	return buf.Bytes(), true, nil
}

func validateHelloFrame(frame StreamFrame, accountID, deviceID string) error {
	if frame.Type != FrameTypeHello {
		return fmt.Errorf("%w: expected %s first, got %q", ports.ErrInvalidInput, FrameTypeHello, frame.Type)
	}
	if frame.DeviceID != "" && strings.TrimSpace(frame.DeviceID) != deviceID {
		return fmt.Errorf("%w: hello device_id mismatch", ports.ErrInvalidInput)
	}
	if frame.AccountID != "" && strings.TrimSpace(frame.AccountID) != accountID {
		return fmt.Errorf("%w: hello account_id mismatch", ports.ErrInvalidInput)
	}
	return nil
}

func (q *Queue) readHello(ctx context.Context, accountID, deviceID string, stream io.ReadWriter, br *bufio.Reader) (StreamFrame, error) {
	raw, maybeJSON, err := q.sniffSyncStreamHeader(ctx, stream, br)
	if err != nil {
		return StreamFrame{}, err
	}
	if !maybeJSON {
		return StreamFrame{}, fmt.Errorf("%w: invalid frame json: expected object", ports.ErrInvalidInput)
	}
	var frame StreamFrame
	if err := json.Unmarshal(bytes.TrimSpace(raw), &frame); err != nil {
		return StreamFrame{}, fmt.Errorf("%w: invalid frame json: %v", ports.ErrInvalidInput, err)
	}
	if err := validateHelloFrame(frame, accountID, deviceID); err != nil {
		return StreamFrame{}, err
	}
	return frame, nil
}

func (q *Queue) runStreamWriter(
	ctx context.Context,
	accountID, deviceID string,
	w io.Writer,
	notify <-chan struct{},
) error {
	st := q.activeStore()
	if st == nil {
		return fmt.Errorf("%w: queue store is nil", ports.ErrInvalidInput)
	}

	// Send initial FrameTypeWelcome carrying the cloud's current terminal
	// baseline watermark (lowestUnacked.CSeq - 1) so a recreated local inbox
	// fast-forwards cleanly without skipping unacked commands.
	var initialBaseline int64
	if firstBatch, err := st.ListUnacked(ctx, deviceID, 1); err == nil && len(firstBatch) > 0 && firstBatch[0].CSeq > 1 {
		initialBaseline = firstBatch[0].CSeq - 1
	}
	welcome := StreamFrame{
		Type:      FrameTypeWelcome,
		AccountID: accountID,
		DeviceID:  deviceID,
		LastCSeq:  initialBaseline,
	}
	if err := encodeFrame(w, welcome, q.maxFrameBytes); err != nil {
		return err
	}

	// Track in-flight cseqs already written on this stream connection so the
	// fallback poll ticker never duplicates delivery while still discovering
	// commands whose outer DB transaction committed after the initial notify.
	sentInFlight := make(map[int64]struct{})

	drain := func() error {
		for ctx.Err() == nil {
			unacked, err := st.ListUnacked(ctx, deviceID, q.drainBatchSize)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "drain_list_error")
				return err
			}

			if len(unacked) == 0 {
				if len(sentInFlight) > 0 {
					clear(sentInFlight)
				}
				return nil
			}

			// Prune cseqs below the lowest remaining unacked command (already terminal).
			lowestUnacked := unacked[0].CSeq
			for seq := range sentInFlight {
				if seq < lowestUnacked {
					delete(sentInFlight, seq)
				}
			}

			// Authoritative terminal watermark: every command strictly below
			// lowestUnacked is guaranteed terminal in cloud storage.
			var baselineCSeq int64
			if lowestUnacked > 1 {
				baselineCSeq = lowestUnacked - 1
			}

			progressedInPass := 0
			for _, cmd := range unacked {
				if _, alreadySent := sentInFlight[cmd.CSeq]; alreadySent {
					continue
				}
				// Defensive guard: never deliver or retry terminal commands.
				if isTerminalStatus(cmd.Status) {
					continue
				}
				frame := StreamFrame{
					Type:    FrameTypeCommand,
					Command: commandToWire(cmd, baselineCSeq),
				}
				rawFrame, err := marshalFrameBytes(frame, q.maxFrameBytes)
				if err != nil {
					if errors.Is(err, ErrFrameTooLarge) {
						// Only auto-reject a pre-existing oversized DB row when
						// it is at the exact head of the unacked window (no
						// earlier cseq still in flight). If earlier commands
						// are still unacked, break cleanly without mutating DB
						// state and wait until they are acked first.
						if len(sentInFlight) > 0 || cmd.CSeq != baselineCSeq+1 {
							break
						}
						if _, ackErr := q.HandleAck(ctx, accountID, deviceID, CommandAck{
							DeviceID:  deviceID,
							AccountID: accountID,
							CSeq:      cmd.CSeq,
							Status:    ports.CommandStatusRejected,
							Reason:    "command frame exceeds max_frame_bytes",
						}); ackErr != nil {
							logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, cmd.CSeq, cmd.Type, "delivered_oversized_reject_error")
							return ackErr
						}
						baselineCSeq = cmd.CSeq
						progressedInPass++
						logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, cmd.CSeq, cmd.Type, "delivered_oversized_rejected")
						continue
					}
					logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, cmd.CSeq, cmd.Type, "drain_write_error")
					return err
				}
				if cmd.Status == ports.CommandStatusPending {
					updated, uErr := st.UpdateStatus(ctx, deviceID, cmd.CSeq, ports.CommandStatusDelivered, nil)
					if uErr != nil {
						if errors.Is(uErr, ports.ErrConflict) {
							// Finalized concurrently (e.g., already acked).
							continue
						}
						return uErr
					}
					cmd = updated
				}
				rawFrame = append(rawFrame, '\n')
				if _, err := w.Write(rawFrame); err != nil {
					logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, cmd.CSeq, cmd.Type, "drain_write_error")
					return err
				}
				sentInFlight[cmd.CSeq] = struct{}{}
				progressedInPass++
				logCommandEvent(ctx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, cmd.CSeq, cmd.Type, "delivered")
			}

			if len(unacked) < q.drainBatchSize || progressedInPass == 0 {
				return nil
			}
		}
		return ctx.Err()
	}

	if err := drain(); err != nil {
		return err
	}

	pollTicker := time.NewTicker(q.drainPollInterval)
	defer pollTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-notify:
			if err := drain(); err != nil {
				return err
			}
		case <-pollTicker.C:
			if err := drain(); err != nil {
				logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "drain_poll_error")
				return err
			}
		}
	}
}

func (q *Queue) runStreamReader(ctx context.Context, accountID, deviceID string, br *bufio.Reader) error {
	for {
		frame, err := decodeFrame(br, q.maxFrameBytes)
		if err != nil {
			return err
		}
		switch frame.Type {
		case FrameTypeHello:
			logCommandEvent(ctx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, frame.LastCSeq, "", "stream_hello")
		case FrameTypeAck:
			if frame.Ack == nil {
				logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "ack_missing_payload")
				continue
			}
			if _, ackErr := q.HandleAck(ctx, accountID, deviceID, *frame.Ack); ackErr != nil {
				logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, frame.Ack.CSeq, "", "ack_invalid")
			}
		default:
			logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_unknown_frame")
		}
	}
}

// Run subscribes to BusTopicCommandEnqueued so commands enqueued on API
// replicas immediately wake active device streams hosted on Hub replicas. If
// the bus is unavailable or a subscription closes transiently, Run backs off
// and automatically resubscribes until ctx is cancelled.
func (q *Queue) Run(ctx context.Context) error {
	if q == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	backoff := q.busReconnectBackoff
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
		bus := q.activeBus()
		if bus == nil {
			if !waitBackoff() {
				return ctx.Err()
			}
			continue
		}

		sub, err := bus.Subscribe(ctx, BusTopicCommandEnqueued)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			logCommandEvent(ctx, q.logger, slog.LevelWarn, "", "", "", "", 0, "", "bus_subscribe_error")
			if !waitBackoff() {
				return ctx.Err()
			}
			continue
		}

		backoff = q.busReconnectBackoff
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
					logCommandEvent(ctx, q.logger, slog.LevelWarn, "", "", "", "", 0, "", "bus_resubscribe")
					break
				}
				var hint EnqueuedHint
				if err := json.Unmarshal(msg.Payload, &hint); err != nil {
					continue
				}
				if hint.AccountID != "" && hint.DeviceID != "" {
					q.notifyDevice(hint.AccountID, hint.DeviceID)
				}
			}
		}

		if !waitBackoff() {
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (q *Queue) notifyDevice(accountID, deviceID string) {
	q.mu.Lock()
	ds := q.streams[deviceKey{accountID: accountID, deviceID: deviceID}]
	q.mu.Unlock()
	if ds == nil {
		return
	}
	select {
	case ds.notify <- struct{}{}:
	default:
	}
}

func (q *Queue) publishEnqueuedHint(ctx context.Context, hint EnqueuedHint) {
	bus := q.activeBus()
	if bus == nil {
		return
	}
	raw, err := json.Marshal(hint)
	if err != nil {
		return
	}
	if err := bus.Publish(ctx, BusTopicCommandEnqueued, raw); err != nil {
		logCommandEvent(ctx, q.logger, slog.LevelWarn, hint.AccountID, "", "", hint.DeviceID, hint.CSeq, "", "bus_notify_error")
	}
}

func (q *Queue) publishCommandResult(ctx context.Context, ev CommandResultEvent) {
	bus := q.activeBus()
	if bus == nil {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := bus.Publish(pubCtx, BusTopicCommandResult, raw); err != nil {
		logCommandEvent(pubCtx, q.logger, slog.LevelWarn, ev.AccountID, "", "", ev.DeviceID, ev.CSeq, ev.Type, "bus_result_error")
	}
}

// QueueFromApp returns the *Queue registered on a cloud App, or nil if absent.
func QueueFromApp(a *app.App) *Queue {
	if a == nil || a.Repos == nil {
		return nil
	}
	raw, ok := a.Repos.Lookup(RepoNameQueue)
	if !ok {
		return nil
	}
	q, _ := raw.(*Queue)
	return q
}

// WireHub binds the registered cloud command Queue onto tunnelhub.Hub's sync
// stream handler. If another sync handler was previously registered on a.Repos
// under RepoNameSyncStreamHandler, WireHub chains it as Queue's fallback
// handler so non-command streams multiplex cleanly without clobbering. WireHub
// is idempotent per *tunnelhub.Hub instance and is also invoked when RoleHub
// starts serving.
func WireHub(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	q := QueueFromApp(a)
	if q == nil {
		return
	}
	rawHub, ok := a.Repos.Lookup(tunnelhub.RepoNameHub)
	if !ok {
		return
	}
	hub, ok := rawHub.(*tunnelhub.Hub)
	if !ok || hub == nil {
		return
	}

	q.mu.Lock()
	if q.boundHubs[hub] {
		q.mu.Unlock()
		return
	}
	q.boundHubs[hub] = true
	q.mu.Unlock()

	if rawOwner, hasOwner := a.Repos.Lookup(repoNameSyncStreamOwner); !hasOwner || rawOwner != q {
		if rawPrev, hasPrev := a.Repos.Lookup(RepoNameSyncStreamHandler); hasPrev {
			if prev, ok := rawPrev.(tunnelhub.SyncStreamHandler); ok && prev != nil {
				q.SetFallbackSyncStreamHandler(prev)
			}
		}
		handler := tunnelhub.SyncStreamHandler(q.HandleSyncStream)
		a.Repos.Register(RepoNameSyncStreamHandler, handler)
		a.Repos.Register(repoNameSyncStreamOwner, q)
	}
	hub.SetSyncStreamHandler(q.HandleSyncStream)
}

// WireCloud wires the cloud command queue into hugo-cloud's composition root.
// It resolves durable DB-DEVICES stores and ports.Bus dynamically at runtime
// (zero eager DB I/O and immune to registration order), installs a.Commands
// before API handlers run, and binds HandleSyncStream + Run on RoleHub.
func WireCloud(a *app.App) {
	if a == nil {
		return
	}

	if existing := QueueFromApp(a); existing != nil {
		if a.Commands == nil {
			a.Commands = existing
		}
		if a.Config.Role == app.RoleHub {
			WireHub(a)
		}
		return
	}

	var (
		derivedMu       sync.Mutex
		derivedDevStore *devices.Store
		derivedCore     *corestore.Store
		derivedDB       *gorm.DB
		derivedCmdStore CommandStore
		fallbackMem     = NewMemoryStore(a.Clock)
	)
	resolveStore := func() CommandStore {
		if a.Repos != nil {
			var coreDB *gorm.DB
			if rawCore, ok := a.Repos.Lookup("core.store"); ok {
				if cs, ok := rawCore.(*corestore.Store); ok && cs != nil {
					coreDB = cs.DB()
				}
			}
			if rawDev, ok := a.Repos.Lookup("devices.store"); ok {
				if ds, ok := rawDev.(*devices.Store); ok && ds != nil && ds.Commands != nil {
					derivedMu.Lock()
					if derivedDevStore != ds || derivedCmdStore == nil || (derivedDB == nil && coreDB != nil) {
						derivedDevStore = ds
						derivedDB = coreDB
						derivedCmdStore = NewDeviceCommandStoreWithDB(ds.Commands, coreDB, ds.Dialect())
					}
					st := derivedCmdStore
					derivedMu.Unlock()
					return st
				}
			}
			if rawCore, ok := a.Repos.Lookup("core.store"); ok {
				if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
					derivedMu.Lock()
					if derivedCore == cs && derivedCmdStore != nil {
						st := derivedCmdStore
						derivedMu.Unlock()
						return st
					}
					dialect := devices.DialectPostgres
					if cs.Dialect() == corestore.DialectSQLite {
						dialect = devices.DialectSQLite
					}
					if ds, err := devices.NewStore(cs.DB(), dialect, devices.WithClock(a.Clock), devices.WithLogger(a.Logger)); err == nil && ds.Commands != nil {
						derivedCore = cs
						derivedDevStore = ds
						derivedDB = cs.DB()
						derivedCmdStore = NewDeviceCommandStoreWithDB(ds.Commands, cs.DB(), dialect)
						st := derivedCmdStore
						derivedMu.Unlock()
						return st
					}
					derivedMu.Unlock()
				}
			}
		}
		return fallbackMem
	}

	var tp trace.TracerProvider
	if a.Telemetry != nil {
		tp = a.Telemetry.TracerProvider
	}

	q, err := NewQueue(QueueConfig{
		StoreLookup:    resolveStore,
		BusLookup:      func() ports.Bus { return a.Bus },
		Clock:          a.Clock,
		Logger:         a.Logger,
		TracerProvider: tp,
		PublishResults: true,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error("sync/commands: wire cloud failed", slog.Any("error", err))
		}
		return
	}

	if a.Repos != nil {
		a.Repos.Register(RepoNameQueue, q)
	}
	if a.Commands == nil {
		a.Commands = q
	}

	if a.Config.Role == app.RoleHub {
		WireHub(a)
		a.AddRoleRunner(app.RoleHub, func(ctx context.Context) error {
			// Re-bind after all WireApp registrations complete so WireCloud can
			// safely run before tunnelhub.WireApp.
			WireHub(a)
			return q.Run(ctx)
		})
	}
}

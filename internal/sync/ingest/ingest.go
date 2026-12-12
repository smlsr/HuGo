// Package ingest implements SYNC-INGEST ("Cloud ingest: device events to tables
// with fencing") and the CR-012 cloud usage/compute metering overlay.
//
// Ingestor accepts batches of AsyncAPI event envelopes over a bot-opened yamux
// sync stream (registered with internal/tunnel/hub) or direct Go calls, verifies
// device ownership and bot lease fencing, inserts into device_events
// idempotently on (device_id, seq), projects accepted events into messages,
// runs, tool_calls, approvals, routine_runs, memory_files/memory_journal,
// audit_events, and computers in the same database transaction, meters BYOK/local
// usage.recorded events and Fly/E2B/Docker compute runtime windows via
// ports.UsageMeter, publishes accepted and run.interrupted events on ports.Bus,
// and acknowledges the highest contiguous sequence number.
package ingest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured slog event name for SYNC-INGEST
	// (docs/spec/OBSERVABILITY.md).
	LogEvent = "tun.sync_ingest"

	// RepoNameIngestor is the app.App.Repos registration key for the Ingestor.
	RepoNameIngestor = "sync.ingestor"

	// EnvComputeHeartbeatSec configures the Fly/E2B compute runtime metering
	// heartbeat window in seconds (docs/spec/CONFIG-KEYS.md, default 60).
	EnvComputeHeartbeatSec = "BILLING_COMPUTE_HEARTBEAT_SEC"

	// DefaultComputeHeartbeat is the default compute metering heartbeat window.
	DefaultComputeHeartbeat = 60 * time.Second

	// DefaultMaxBatchEvents bounds the number of events accepted in one batch.
	DefaultMaxBatchEvents = 500

	// DefaultMaxFrameBytes bounds a single newline-delimited sync stream frame.
	DefaultMaxFrameBytes = 4 << 20 // 4 MiB

	// DefaultStreamReadTimeout bounds idle waits between frames on a sync stream.
	DefaultStreamReadTimeout = 5 * time.Minute

	// FrameTypeEvents identifies a bot -> cloud event batch frame (DESIGN.md §6).
	FrameTypeEvents = "events"

	// FrameTypeAck identifies a cloud -> bot contiguous sequence ack frame.
	FrameTypeAck = "ack"

	// FrameTypeError identifies a cloud -> bot protocol/validation error frame.
	FrameTypeError = "error"

	// ReasonStaleFence is recorded when an event's fence is below the bot lease fence.
	ReasonStaleFence = "stale_fence"
)

// ErrDeviceRevoked is returned when a revoked device attempts to ingest events.
var ErrDeviceRevoked = errors.New("sync/ingest: device revoked")

// SyncFrame is the newline-delimited JSON frame sent by a bot over the yamux
// sync stream (docs/spec/DESIGN.md §6).
type SyncFrame struct {
	Type   string              `json:"type"`
	Events []gen.EventEnvelope `json:"events"`
}

// AckFrame is the newline-delimited JSON frame sent by cloud ingest after
// committing a batch (docs/spec/DESIGN.md §6).
type AckFrame struct {
	Type       string          `json:"type"`
	AckSeq     int64           `json:"ack_seq"`
	Accepted   int             `json:"accepted,omitempty"`
	Duplicates int             `json:"duplicates,omitempty"`
	Rejected   []RejectedEvent `json:"rejected,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// BatchRequest describes one batch of device events submitted for ingestion.
type BatchRequest struct {
	DeviceID string
	Events   []gen.EventEnvelope
}

// RejectedEvent records one event rejected during ingestion (for example due
// to a stale bot lease fence).
type RejectedEvent struct {
	Seq            int64  `json:"seq"`
	Type           string `json:"type"`
	BotID          string `json:"bot_id,omitempty"`
	RunID          string `json:"run_id,omitempty"`
	PresentedFence int64  `json:"presented_fence"`
	CurrentFence   int64  `json:"current_fence"`
	Reason         string `json:"reason"`
}

// BatchResult summarizes the committed outcome of IngestBatch.
type BatchResult struct {
	DeviceID          string          `json:"device_id"`
	AckSeq            int64           `json:"ack_seq"`
	Accepted          int             `json:"accepted"`
	Duplicates        int             `json:"duplicates"`
	Rejected          []RejectedEvent `json:"rejected,omitempty"`
	InterruptedRunIDs []string        `json:"interrupted_run_ids,omitempty"`
}

// Config configures an Ingestor instance.
type Config struct {
	// DB is the GORM handle backing device_events and projected tables
	// (PostgreSQL in hugo-cloud, pure-Go SQLite in tests). When nil, DBLookup
	// is consulted lazily on demand.
	DB *gorm.DB

	// DBLookup optionally resolves a *gorm.DB lazily (for example from a
	// RoleHub lazy core.store without eager DB I/O at startup).
	DBLookup func() *gorm.DB

	// Bus publishes accepted and run.interrupted events for the event stream.
	// When nil, BusLookup is consulted lazily.
	Bus ports.Bus

	// BusLookup optionally resolves a ports.Bus lazily.
	BusLookup func() ports.Bus

	// UsageMeter records CR-012 BYOK/local usage.recorded rows and Fly/E2B/Docker
	// compute runtime metering rows. When nil, UsageMeterLookup is consulted.
	UsageMeter ports.UsageMeter

	// UsageMeterLookup optionally resolves a ports.UsageMeter lazily.
	UsageMeterLookup func() ports.UsageMeter

	// Clock supplies UTC timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger emits structured tun.sync_ingest logs (never secrets/content).
	Logger *slog.Logger

	// TracerProvider optionally enables OpenTelemetry spans for sync batches.
	TracerProvider trace.TracerProvider

	// SyncEventsCounter records hugo.sync.events with low-cardinality attribute
	// type_class (zero entity IDs).
	SyncEventsCounter telemetry.Int64Counter

	// ComputeHeartbeat bounds each Fly/E2B compute metering window
	// (defaults to BILLING_COMPUTE_HEARTBEAT_SEC or 60s).
	ComputeHeartbeat time.Duration

	// MaxBatchEvents caps events per batch (defaults to DefaultMaxBatchEvents).
	MaxBatchEvents int

	// MaxFrameBytes caps one JSON frame on the sync stream (defaults to DefaultMaxFrameBytes).
	MaxFrameBytes int64

	// StreamReadTimeout bounds idle waits between frames on a sync stream
	// (defaults to DefaultStreamReadTimeout).
	StreamReadTimeout time.Duration
}

// Ingestor accepts synced device event batches, enforces bot lease fencing,
// writes device_events + projected read models atomically, records CR-012
// usage/compute metering, and publishes accepted events to ports.Bus.
type Ingestor struct {
	db                *gorm.DB
	dbLookup          func() *gorm.DB
	bus               ports.Bus
	busLookup         func() ports.Bus
	usageMeter        ports.UsageMeter
	usageMeterLookup  func() ports.UsageMeter
	clock             ports.Clock
	logger            *slog.Logger
	tracer            trace.Tracer
	syncEventsCounter telemetry.Int64Counter
	computeHeartbeat  time.Duration
	maxBatchEvents    int
	maxFrameBytes     int64
	streamReadTimeout time.Duration

	sqliteMu sync.Mutex

	ackMu      sync.RWMutex
	watermarks map[string]int64 // accountID + "\x00" + deviceID -> known contiguous ack seq
}

// New constructs a configured Ingestor.
func New(cfg Config) (*Ingestor, error) {
	if cfg.DB == nil && cfg.DBLookup == nil {
		return nil, fmt.Errorf("%w: sync ingest requires DB or DBLookup", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	heartbeat := cfg.ComputeHeartbeat
	if heartbeat <= 0 {
		hb, err := ComputeHeartbeatFromEnv()
		if err != nil {
			return nil, err
		}
		heartbeat = hb
	}
	maxEvents := cfg.MaxBatchEvents
	if maxEvents <= 0 {
		maxEvents = DefaultMaxBatchEvents
	}
	maxFrame := cfg.MaxFrameBytes
	if maxFrame <= 0 {
		maxFrame = DefaultMaxFrameBytes
	}
	readTimeout := cfg.StreamReadTimeout
	if readTimeout <= 0 {
		readTimeout = DefaultStreamReadTimeout
	}

	var tracer trace.Tracer
	if cfg.TracerProvider != nil {
		tracer = cfg.TracerProvider.Tracer("hugo/internal/sync/ingest")
	}

	return &Ingestor{
		db:                cfg.DB,
		dbLookup:          cfg.DBLookup,
		bus:               cfg.Bus,
		busLookup:         cfg.BusLookup,
		usageMeter:        cfg.UsageMeter,
		usageMeterLookup:  cfg.UsageMeterLookup,
		clock:             clk,
		logger:            logger,
		tracer:            tracer,
		syncEventsCounter: cfg.SyncEventsCounter,
		computeHeartbeat:  heartbeat,
		maxBatchEvents:    maxEvents,
		maxFrameBytes:     maxFrame,
		streamReadTimeout: readTimeout,
		watermarks:        make(map[string]int64),
	}, nil
}

// ComputeHeartbeatFromEnv parses BILLING_COMPUTE_HEARTBEAT_SEC (default 60s).
func ComputeHeartbeatFromEnv() (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(EnvComputeHeartbeatSec))
	if raw == "" {
		return DefaultComputeHeartbeat, nil
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs <= 0 {
		return 0, fmt.Errorf("%w: %s must be a positive integer", ports.ErrInvalidInput, EnvComputeHeartbeatSec)
	}
	return time.Duration(secs) * time.Second, nil
}

func (ing *Ingestor) resolveDB() (*gorm.DB, error) {
	if ing.db != nil {
		return ing.db, nil
	}
	if ing.dbLookup != nil {
		if db := ing.dbLookup(); db != nil {
			return db, nil
		}
	}
	return nil, errors.New("sync/ingest: database handle unavailable")
}

func (ing *Ingestor) resolveBus() ports.Bus {
	if ing.bus != nil {
		return ing.bus
	}
	if ing.busLookup != nil {
		return ing.busLookup()
	}
	return nil
}

func (ing *Ingestor) resolveUsageMeter() ports.UsageMeter {
	if ing.usageMeter != nil {
		return ing.usageMeter
	}
	if ing.usageMeterLookup != nil {
		return ing.usageMeterLookup()
	}
	return nil
}

// HandleSyncStream satisfies tunnelhub.SyncStreamHandler for bot-opened yamux
// sync streams on hugo-cloud hub replicas.
func (ing *Ingestor) HandleSyncStream(ctx context.Context, sess *tunnelhub.Session, stream net.Conn) {
	if stream == nil {
		return
	}
	if sess == nil {
		_ = stream.Close()
		return
	}
	_ = ing.ServeStream(ctx, sess.AccountID(), sess.DeviceID(), stream)
}

// ServeStream reads newline-delimited SyncFrame batches from stream for the
// authenticated (accountID, deviceID) session, commits each batch atomically,
// and writes a newline-delimited AckFrame response per batch until EOF or
// context cancellation. ServeStream always closes stream before returning.
func (ing *Ingestor) ServeStream(ctx context.Context, accountID, deviceID string, stream net.Conn) error {
	if stream == nil {
		return fmt.Errorf("%w: stream is nil", ports.ErrInvalidInput)
	}
	defer func() { _ = stream.Close() }()

	accountID = strings.TrimSpace(accountID)
	deviceID = strings.TrimSpace(deviceID)
	if accountID == "" || deviceID == "" {
		_ = writeAckFrame(stream, AckFrame{Type: FrameTypeError, Error: "missing authenticated account or device"})
		return ports.ErrMissingAccount
	}

	acctCtx := ports.WithAccount(ctx, accountID)

	// Abort blocked reads promptly if ctx is canceled.
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = stream.SetDeadline(time.Now())
		case <-done:
		}
	}()
	defer close(done)

	reader := bufio.NewReaderSize(stream, 64*1024)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if ing.streamReadTimeout > 0 {
			_ = stream.SetReadDeadline(time.Now().Add(ing.streamReadTimeout))
		}
		line, err := readBoundedLine(reader, ing.maxFrameBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			_ = writeAckFrame(stream, AckFrame{Type: FrameTypeError, Error: err.Error()})
			return err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		var frame SyncFrame
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			_ = writeAckFrame(stream, AckFrame{Type: FrameTypeError, Error: "invalid sync frame JSON"})
			return fmt.Errorf("%w: invalid sync frame JSON", ports.ErrInvalidInput)
		}
		if strings.TrimSpace(frame.Type) != FrameTypeEvents {
			_ = writeAckFrame(stream, AckFrame{Type: FrameTypeError, Error: "unsupported frame type"})
			return fmt.Errorf("%w: unsupported frame type %q", ports.ErrInvalidInput, frame.Type)
		}

		res, err := ing.IngestBatch(acctCtx, BatchRequest{
			DeviceID: deviceID,
			Events:   frame.Events,
		})
		if err != nil {
			_ = writeAckFrame(stream, AckFrame{Type: FrameTypeError, Error: err.Error()})
			return err
		}

		if err := writeAckFrame(stream, AckFrame{
			Type:       FrameTypeAck,
			AckSeq:     res.AckSeq,
			Accepted:   res.Accepted,
			Duplicates: res.Duplicates,
			Rejected:   res.Rejected,
		}); err != nil {
			return err
		}
	}
}

func readBoundedLine(r *bufio.Reader, maxBytes int64) (string, error) {
	var buf []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if len(chunk) > 0 {
			if int64(len(buf)+len(chunk)) > maxBytes {
				return "", fmt.Errorf("%w: sync frame exceeds %d bytes", ports.ErrInvalidInput, maxBytes)
			}
			buf = append(buf, chunk...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(buf) > 0 {
				return string(buf), nil
			}
			return "", err
		}
		if !isPrefix {
			return string(buf), nil
		}
	}
}

func writeAckFrame(w io.Writer, frame AckFrame) error {
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

type logRecord struct {
	botID   string
	runID   string
	outcome string
}

// IngestBatch atomically validates, fence-checks, idempotently stores, and
// projects a batch of device events for the account in ctx, returning the
// highest contiguous sequence number acknowledged for req.DeviceID.
func (ing *Ingestor) IngestBatch(ctx context.Context, req BatchRequest) (BatchResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return BatchResult{}, err
	}

	var span trace.Span
	if ing.tracer != nil {
		ctx, span = ing.tracer.Start(ctx, "sync.ingest.batch")
		defer span.End()
	}

	deviceID := strings.TrimSpace(req.DeviceID)
	if deviceID == "" {
		if len(req.Events) > 0 {
			deviceID = strings.TrimSpace(req.Events[0].DeviceID)
		}
	}
	if deviceID == "" || len(deviceID) > 26 {
		return BatchResult{}, fmt.Errorf("%w: device_id is required and must be <= 26 chars", ports.ErrInvalidInput)
	}
	if len(req.Events) > ing.maxBatchEvents {
		return BatchResult{}, fmt.Errorf("%w: batch size %d exceeds maximum %d", ports.ErrInvalidInput, len(req.Events), ing.maxBatchEvents)
	}

	db, err := ing.resolveDB()
	if err != nil {
		return BatchResult{}, err
	}

	// Validate and normalize envelopes before opening a DB transaction.
	normalized := make([]gen.EventEnvelope, 0, len(req.Events))
	for i, ev := range req.Events {
		norm, vErr := normalizeEnvelope(acct, deviceID, ev, ing.clock.Now().UTC())
		if vErr != nil {
			return BatchResult{}, fmt.Errorf("sync/ingest: event[%d]: %w", i, vErr)
		}
		normalized = append(normalized, norm)
	}

	// Process events in ascending sequence order so intra-batch dependencies
	// (e.g., run.started before tool.started before message.created) project
	// deterministically even if events arrive slightly out of order.
	sort.SliceStable(normalized, func(i, j int) bool {
		return normalized[i].Seq < normalized[j].Seq
	})

	isSQLite := isSQLiteDB(db)
	if isSQLite {
		ing.sqliteMu.Lock()
		defer ing.sqliteMu.Unlock()
	}

	watermarkKey := ackWatermarkKey(acct, deviceID)
	knownAck := ing.getWatermark(watermarkKey)
	now := ing.clock.Now().UTC().Truncate(time.Microsecond)

	var (
		res             = BatchResult{DeviceID: deviceID}
		toPublish       []gen.EventEnvelope
		pendingUsage    []pendingUsageRecord
		logs            []logRecord
		metricClasses   []string
		interruptedSeen = make(map[string]struct{})
		seenInBatch     = make(map[int64]struct{}, len(normalized))
	)

	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setPostgresAccountConfigTx(tx, acct); err != nil {
			return err
		}

		// Verify device exists and belongs to the authenticated account; fail
		// with ErrNotFound for another tenant's device and ErrPermissionDenied
		// if the device has been revoked.
		if err := verifyDeviceOwnershipTx(tx, acct, deviceID); err != nil {
			return err
		}

		for _, env := range normalized {
			if _, dup := seenInBatch[env.Seq]; dup {
				res.Duplicates++
				logs = append(logs, logRecord{botID: env.BotID, runID: env.RunID, outcome: "duplicate"})
				continue
			}
			seenInBatch[env.Seq] = struct{}{}

			// Check bot lease fencing before inserting into device_events so
			// stale-fence events never pollute the canonical log or read tables.
			fenceRes, fErr := checkFenceTx(tx, acct, env)
			if fErr != nil {
				return fErr
			}
			if fenceRes.Stale {
				interruptedEnv, intErr := markRunInterruptedTx(tx, acct, now, env, fenceRes)
				if intErr != nil {
					return intErr
				}
				if interruptedEnv != nil {
					toPublish = append(toPublish, *interruptedEnv)
					if fenceRes.RunID != "" {
						if _, ok := interruptedSeen[fenceRes.RunID]; !ok {
							interruptedSeen[fenceRes.RunID] = struct{}{}
							res.InterruptedRunIDs = append(res.InterruptedRunIDs, fenceRes.RunID)
						}
					}
				}
				res.Rejected = append(res.Rejected, RejectedEvent{
					Seq:            env.Seq,
					Type:           env.Type,
					BotID:          fenceRes.BotID,
					RunID:          fenceRes.RunID,
					PresentedFence: fenceRes.PresentedFence,
					CurrentFence:   fenceRes.CurrentFence,
					Reason:         ReasonStaleFence,
				})
				metricClasses = append(metricClasses, eventTypeClass(env.Type))
				logs = append(logs, logRecord{
					botID:   fenceRes.BotID,
					runID:   fenceRes.RunID,
					outcome: "rejected_stale_fence",
				})
				continue
			}

			inserted, insErr := insertDeviceEventIdempotentTx(tx, acct, env, now)
			if insErr != nil {
				return insErr
			}
			if !inserted {
				res.Duplicates++
				logs = append(logs, logRecord{botID: env.BotID, runID: env.RunID, outcome: "duplicate"})
				continue
			}

			if err := ing.projectEventTx(tx, acct, env, now, &pendingUsage); err != nil {
				return fmt.Errorf("project %s (seq %d): %w", env.Type, env.Seq, err)
			}

			res.Accepted++
			toPublish = append(toPublish, env)
			metricClasses = append(metricClasses, eventTypeClass(env.Type))
			logs = append(logs, logRecord{botID: env.BotID, runID: env.RunID, outcome: "accepted"})
		}

		ackSeq, ackErr := computeContiguousAckTx(tx, acct, deviceID, knownAck)
		if ackErr != nil {
			return ackErr
		}
		res.AckSeq = ackSeq
		return nil
	})
	if txErr != nil {
		if span != nil {
			span.RecordError(txErr)
			span.SetStatus(codes.Error, txErr.Error())
		}
		ing.logOutcome(ctx, acct, "", "", "error")
		return BatchResult{}, txErr
	}

	ing.setWatermark(watermarkKey, res.AckSeq)

	// Record CR-012 usage/compute metering outside the SQLite single-writer
	// transaction so ports.UsageMeter can run its own transaction cleanly
	// without deadlocking single-connection SQLite. All records carry
	// deterministic idempotency keys on (account_id, idempotency_key).
	if len(pendingUsage) > 0 {
		if err := ing.recordPendingUsage(ctx, db, acct, pendingUsage); err != nil {
			if span != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
			}
			ing.logOutcome(ctx, acct, "", "", "metering_error")
			return res, err
		}
	}

	// Publish accepted events and cloud-emitted run.interrupted events after
	// commit so event stream consumers never observe rolled-back state.
	if bus := ing.resolveBus(); bus != nil && len(toPublish) > 0 {
		if pubErr := publishEnvelopes(ctx, bus, toPublish); pubErr != nil {
			ing.logOutcome(ctx, acct, "", "", "publish_error")
		}
	}

	// Record OTel hugo.sync.events counter using ONLY the low-cardinality
	// type_class attribute (never account_id, device_id, bot_id, or run_id).
	for _, tc := range metricClasses {
		ing.syncEventsCounter.Add(ctx, 1, attribute.String("type_class", tc))
	}

	for _, lr := range logs {
		ing.logOutcome(ctx, acct, lr.botID, lr.runID, lr.outcome)
	}
	if len(logs) == 0 {
		ing.logOutcome(ctx, acct, "", "", "empty_batch")
	}

	if span != nil {
		span.SetAttributes(
			attribute.Int("sync.accepted", res.Accepted),
			attribute.Int("sync.duplicates", res.Duplicates),
			attribute.Int("sync.rejected", len(res.Rejected)),
		)
	}

	return res, nil
}

func normalizeEnvelope(acct, deviceID string, env gen.EventEnvelope, fallbackAt time.Time) (gen.EventEnvelope, error) {
	env.Type = strings.TrimSpace(env.Type)
	if env.Type == "" {
		return gen.EventEnvelope{}, fmt.Errorf("%w: event type is required", ports.ErrInvalidInput)
	}
	if !isKnownOrAllowedEventType(env.Type) {
		return gen.EventEnvelope{}, fmt.Errorf("%w: %q", gen.ErrUnknownEvent, env.Type)
	}
	evAcct := strings.TrimSpace(env.AccountID)
	if evAcct != "" && evAcct != acct {
		return gen.EventEnvelope{}, ports.ErrConflict
	}
	env.AccountID = acct

	evDev := strings.TrimSpace(env.DeviceID)
	if evDev != "" && evDev != deviceID {
		return gen.EventEnvelope{}, fmt.Errorf("%w: event device_id %q does not match batch device_id %q", ports.ErrInvalidInput, evDev, deviceID)
	}
	env.DeviceID = deviceID

	if env.Seq <= 0 {
		return gen.EventEnvelope{}, fmt.Errorf("%w: event seq must be >= 1", ports.ErrInvalidInput)
	}
	if env.Fence < 0 {
		return gen.EventEnvelope{}, fmt.Errorf("%w: event fence must be >= 0", ports.ErrInvalidInput)
	}
	env.BotID = strings.TrimSpace(env.BotID)
	env.ConversationID = strings.TrimSpace(env.ConversationID)
	env.RunID = strings.TrimSpace(env.RunID)

	if env.At.IsZero() {
		env.At = fallbackAt
	} else {
		env.At = env.At.UTC().Truncate(time.Microsecond)
	}
	if len(env.Data) == 0 {
		env.Data = json.RawMessage(`{}`)
	} else if !json.Valid(env.Data) {
		return gen.EventEnvelope{}, fmt.Errorf("%w: event data must be valid JSON", ports.ErrInvalidInput)
	}
	return env, nil
}

func isKnownOrAllowedEventType(t string) bool {
	if _, err := gen.DecodeEventData(t, json.RawMessage(`{}`)); !errors.Is(err, gen.ErrUnknownEvent) {
		return true
	}
	return false
}

func verifyDeviceOwnershipTx(tx *gorm.DB, acct, deviceID string) error {
	var row struct {
		AccountID string     `gorm:"column:account_id"`
		RevokedAt *time.Time `gorm:"column:revoked_at"`
	}
	err := tx.Table("devices").
		Select("account_id, revoked_at").
		Where("id = ?", deviceID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("sync/ingest: lookup device: %w", err)
	}
	if strings.TrimRight(row.AccountID, " ") != acct {
		return ports.ErrNotFound
	}
	if row.RevokedAt != nil {
		return fmt.Errorf("%w: device %s", ErrDeviceRevoked, deviceID)
	}
	return nil
}

func insertDeviceEventIdempotentTx(tx *gorm.DB, acct string, env gen.EventEnvelope, now time.Time) (bool, error) {
	payloadBytes, err := json.Marshal(env)
	if err != nil {
		return false, fmt.Errorf("marshal device_event envelope: %w", err)
	}

	row := devices.DeviceEvent{
		DeviceID:   env.DeviceID,
		Seq:        env.Seq,
		AccountID:  acct,
		Fence:      env.Fence,
		Type:       env.Type,
		Payload:    devices.JSONB(payloadBytes),
		ReceivedAt: now,
	}

	res := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "device_id"}, {Name: "seq"}},
		DoNothing: true,
	}).Create(&row)
	if res.Error != nil {
		return false, fmt.Errorf("insert device_event (%s, %d): %w", env.DeviceID, env.Seq, res.Error)
	}
	if res.RowsAffected == 0 {
		// Verify existing row belongs to this tenant (defensive isolation).
		var existingAcct string
		if chkErr := tx.Table("device_events").
			Select("account_id").
			Where("device_id = ? AND seq = ?", env.DeviceID, env.Seq).
			Take(&existingAcct).Error; chkErr == nil {
			if strings.TrimRight(existingAcct, " ") != acct {
				return false, ports.ErrConflict
			}
		}
		return false, nil
	}
	return true, nil
}

// computeContiguousAckTx advances ack monotonically from knownAck while
// consecutive seq numbers exist in device_events for (accountID, deviceID).
// Gaps halt advancement until the missing sequence number arrives.
func computeContiguousAckTx(tx *gorm.DB, acct, deviceID string, knownAck int64) (int64, error) {
	ack := knownAck
	const pageSize = 1000
	for {
		var seqs []int64
		err := tx.Table("device_events").
			Select("seq").
			Where("account_id = ? AND device_id = ? AND seq > ?", acct, deviceID, ack).
			Order("seq ASC").
			Limit(pageSize).
			Pluck("seq", &seqs).Error
		if err != nil {
			return 0, fmt.Errorf("compute contiguous ack: %w", err)
		}
		if len(seqs) == 0 {
			return ack, nil
		}
		advanced := false
		for _, seq := range seqs {
			if seq == ack+1 {
				ack = seq
				advanced = true
			} else if seq > ack+1 {
				return ack, nil
			}
		}
		if !advanced || len(seqs) < pageSize {
			return ack, nil
		}
	}
}

func (ing *Ingestor) getWatermark(key string) int64 {
	ing.ackMu.RLock()
	defer ing.ackMu.RUnlock()
	return ing.watermarks[key]
}

func (ing *Ingestor) setWatermark(key string, seq int64) {
	ing.ackMu.Lock()
	defer ing.ackMu.Unlock()
	if seq > ing.watermarks[key] {
		ing.watermarks[key] = seq
	}
}

func ackWatermarkKey(accountID, deviceID string) string {
	return accountID + "\x00" + deviceID
}

func isSQLiteDB(db *gorm.DB) bool {
	if db == nil || db.Dialector == nil {
		return false
	}
	name := strings.ToLower(db.Dialector.Name())
	return name == "sqlite" || name == "sqlite3"
}

func setPostgresAccountConfigTx(tx *gorm.DB, accountID string) error {
	if tx == nil || tx.Dialector == nil {
		return nil
	}
	if strings.ToLower(tx.Dialector.Name()) != "postgres" {
		return nil
	}
	return tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error
}

func eventTypeClass(eventType string) string {
	prefix, _, ok := strings.Cut(strings.TrimSpace(eventType), ".")
	if !ok {
		prefix = strings.TrimSpace(eventType)
	}
	switch prefix {
	case "message", "run", "tool", "approval", "question", "routine",
		"memory", "audit", "usage", "computer", "browser", "bot",
		"device", "lease", "config", "credential", "mcp", "plugin",
		"session", "signin", "skill", "teach", "fleet":
		return prefix
	default:
		return "other"
	}
}

func (ing *Ingestor) logOutcome(ctx context.Context, accountID, botID, runID, outcome string) {
	if ing.logger == nil {
		return
	}
	ing.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

// WireApp attaches SYNC-INGEST to the tunnel Hub on RoleHub and registers the
// Ingestor in a.Repos under RepoNameIngestor. Called from cmd/hugo-cloud/wire.go
// after tunnelhub.WireApp.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleHub {
		return
	}

	var (
		syncCounter    telemetry.Int64Counter
		tracerProvider trace.TracerProvider
		inst           *telemetry.Instruments
	)
	if a.Telemetry != nil {
		inst = a.Telemetry.Instruments
		if inst != nil {
			syncCounter = inst.SyncEvents
		}
		tracerProvider = a.Telemetry.TracerProvider
	}

	var (
		meterMu      sync.Mutex
		derivedCore  *corestore.Store
		derivedMeter ports.UsageMeter
	)

	lookupCore := func() *corestore.Store {
		if a.Repos == nil {
			return nil
		}
		raw, ok := a.Repos.Lookup("core.store")
		if !ok {
			return nil
		}
		cs, _ := raw.(*corestore.Store)
		return cs
	}

	lookupDB := func() *gorm.DB {
		if cs := lookupCore(); cs != nil {
			return cs.DB()
		}
		return nil
	}

	lookupUsageMeter := func() ports.UsageMeter {
		if a.Repos != nil {
			if raw, ok := a.Repos.Lookup("billing.meter"); ok {
				if um, ok := raw.(ports.UsageMeter); ok && um != nil {
					return um
				}
			}
		}
		cs := lookupCore()
		if cs == nil || cs.DB() == nil {
			return nil
		}
		meterMu.Lock()
		defer meterMu.Unlock()
		if derivedCore == cs && derivedMeter != nil {
			return derivedMeter
		}
		dialect := storebilling.DialectPostgres
		if cs.Dialect() == corestore.DialectSQLite {
			dialect = storebilling.DialectSQLite
		}
		bStore, err := storebilling.New(dialect, cs.DB(),
			storebilling.WithClock(a.Clock),
			storebilling.WithLogger(a.Logger),
		)
		if err != nil {
			return nil
		}
		m, err := meter.New(bStore,
			meter.WithClock(a.Clock),
			meter.WithLogger(a.Logger),
			meter.WithInstruments(inst),
			meter.WithServiceName(a.Config.ServiceName),
			meter.WithBudgetEvents(nil, a.Bus),
		)
		if err != nil {
			return nil
		}
		derivedCore = cs
		derivedMeter = m
		return m
	}

	heartbeat := DefaultComputeHeartbeat
	if a.Secrets != nil {
		if raw, err := a.Secrets.Get(context.Background(), string(ports.SecretSchemeEnv)+":"+EnvComputeHeartbeatSec); err == nil {
			if secs, convErr := strconv.Atoi(strings.TrimSpace(raw)); convErr == nil && secs > 0 {
				heartbeat = time.Duration(secs) * time.Second
			}
		}
	} else if hb, err := ComputeHeartbeatFromEnv(); err == nil {
		heartbeat = hb
	}

	ing, err := New(Config{
		DBLookup:          lookupDB,
		BusLookup:         func() ports.Bus { return a.Bus },
		UsageMeterLookup:  lookupUsageMeter,
		Clock:             a.Clock,
		Logger:            a.Logger,
		TracerProvider:    tracerProvider,
		SyncEventsCounter: syncCounter,
		ComputeHeartbeat:  heartbeat,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error("sync/ingest: wire failed", slog.String("error", err.Error()))
		}
		return
	}

	if a.Repos != nil {
		a.Repos.Register(RepoNameIngestor, ing)
		if rawHub, ok := a.Repos.Lookup(tunnelhub.RepoNameHub); ok {
			if h, ok := rawHub.(*tunnelhub.Hub); ok && h != nil {
				h.SetSyncStreamHandler(ing.HandleSyncStream)
			}
		}
	}
}

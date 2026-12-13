package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	ulidAlphabet    = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	ulidEncodedSize = 26
	maxChar26Len    = 26
)

// EventAppender appends canonical AsyncAPI events to hugod's local SQLite event
// log so SYNC-OUTBOX uploads them over the yamux sync stream on reconnect.
// *eventlog.Log satisfies this interface directly.
type EventAppender interface {
	Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error)
}

// EventLister reads persisted envelopes from hugod's local event log for
// restart-safe deduplication. *eventlog.Log satisfies this interface directly.
type EventLister interface {
	ListAfter(ctx context.Context, f eventlog.ListFilter) ([]gen.EventEnvelope, error)
}

// OutboxNotifier wakes hugod's outbox pump immediately after new local fire
// events are appended or when the tunnel reconnects.
// *outbox.Outbox satisfies this interface directly.
type OutboxNotifier interface {
	Notify()
}

// SyncFireRecord pairs a locally claimed RoutineRun with its owning bot ID for
// reconnect upload and cloud reconciliation.
type SyncFireRecord struct {
	BotID string          `json:"bot_id,omitempty"`
	Run   fire.RoutineRun `json:"run"`
}

// Clone returns a defensive copy of r.
func (r SyncFireRecord) Clone() SyncFireRecord {
	return SyncFireRecord{
		BotID: r.BotID,
		Run:   r.Run.Clone(),
	}
}

// CloudReconcileResult summarizes how hugo-cloud reconciled a batch of locally
// executed routine fire rows.
type CloudReconcileResult struct {
	// Recorded counts new fire_id rows inserted into cloud routine_runs.
	Recorded int `json:"recorded"`

	// DroppedPending counts existing cloud `pending` routine_runs rows upgraded
	// to the device's authoritative status so ReconcilePending dispatches nothing.
	DroppedPending int `json:"dropped_pending"`

	// Updated counts existing non-terminal cloud rows advanced to a newer status.
	Updated int `json:"updated"`

	// AlreadyRecorded counts fire_id rows already recorded at an equal or
	// terminal status (idempotent no-ops).
	AlreadyRecorded int `json:"already_recorded"`

	// SkippedOrphans counts fire rows skipped because the referenced routine no
	// longer exists on the cloud (FK miss / ErrNotFound), preventing poison
	// batches from stalling outbox sync.
	SkippedOrphans int `json:"skipped_orphans,omitempty"`

	// FireIDs lists the reconciled fire IDs in order processed.
	FireIDs []string `json:"fire_ids,omitempty"`
}

// CloudFireUploader uploads local routine fire rows directly to hugo-cloud on
// reconnect so the cloud records the same fire_id and drops its pending copies.
type CloudFireUploader interface {
	UploadLocalFires(ctx context.Context, fires []SyncFireRecord) (CloudReconcileResult, error)
}

// CloudFireUploaderFunc adapts a function to CloudFireUploader.
type CloudFireUploaderFunc func(ctx context.Context, fires []SyncFireRecord) (CloudReconcileResult, error)

// UploadLocalFires invokes f(ctx, fires).
func (f CloudFireUploaderFunc) UploadLocalFires(ctx context.Context, fires []SyncFireRecord) (CloudReconcileResult, error) {
	if f == nil {
		return CloudReconcileResult{}, fmt.Errorf("%w: cloud fire uploader function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, fires)
}

// ReconcileResult reports the outcome of one bot-side Reconcile pass on reconnect.
type ReconcileResult struct {
	// Scanned counts local routine_runs rows inspected for the tenant account.
	Scanned int `json:"scanned"`

	// EmittedToOutbox counts local fire rows newly appended to eventlog/outbox.
	EmittedToOutbox int `json:"emitted_to_outbox"`

	// Uploaded counts local fire rows uploaded directly via CloudFireUploader.
	Uploaded int `json:"uploaded"`

	// CloudResult captures the CloudReconcileResult returned by Uploader (if set).
	CloudResult CloudReconcileResult `json:"cloud_result"`

	// FireIDs lists all fire IDs emitted or uploaded during this pass.
	FireIDs []string `json:"fire_ids,omitempty"`
}

// ReconcilerConfig configures a bot-side local fire Reconciler.
type ReconcilerConfig struct {
	// Runs reads locally persisted routine_runs rows (required).
	Runs RunStore

	// DB optionally points at hugod's SQLite database so local-origin markers
	// and emitted/uploaded reconciliation state persist across daemon restarts.
	DB *sql.DB

	// EventsSharesDB indicates Events stores its `events` table inside DB,
	// allowing indexed SQL watermark scans over routine events on restart.
	EventsSharesDB bool

	// Events appends routine.fired and routine.run.finished envelopes to hugod's
	// local SQLite event log for SYNC-OUTBOX upload (optional).
	Events EventAppender

	// Outbox wakes the SYNC-OUTBOX pump after appending events or on reconnect (optional).
	Outbox OutboxNotifier

	// Uploader optionally uploads local fire rows directly to cloud on reconnect.
	Uploader CloudFireUploader

	// BotLookup optionally resolves bot_id for a routine_id when reconciling
	// persisted rows loaded after restart.
	BotLookup func(ctx context.Context, routineID string) string

	// DeviceID stamps device_id on reconciled records when absent (default DefaultDeviceID).
	DeviceID string

	// Clock supplies event timestamps (default ports.RealClock{}).
	Clock ports.Clock

	// Logger receives secret-safe rtn.rtn_sched_local structured logs.
	Logger *slog.Logger
}

// Reconciler bridges local offline routine fires back to hugo-cloud on
// reconnect: it appends canonical routine.fired / routine.run.finished events
// into eventlog for SYNC-OUTBOX upload and/or uploads local fire rows directly
// via CloudFireUploader so the cloud records the same fire_id and drops its
// pending copies.
type Reconciler struct {
	runs           RunStore
	db             *sql.DB
	eventsSharesDB bool
	events         EventAppender
	outbox         OutboxNotifier
	uploader       CloudFireUploader
	botLookup      func(ctx context.Context, routineID string) string
	deviceID       string
	clock          ports.Clock
	logger         *slog.Logger

	mu             sync.Mutex
	firedEmitted   map[string]bool           // accountID+"|"+fireID -> routine.fired emitted
	emitted        map[string]fire.RunStatus // accountID+"|"+fireID -> highest status emitted to Events
	uploaded       map[string]fire.RunStatus // accountID+"|"+fireID -> highest status uploaded to Uploader
	botIDs         map[string]string         // accountID+"|"+routineID -> botID
	syncedEventSeq map[string]int64          // accountID -> highest eventlog seq hydrated

	eventSyncMu sync.Mutex

	fireLocksMu sync.Mutex
	fireLocks   map[string]*fireLockEntry
}

type fireLockEntry struct {
	mu   sync.Mutex
	refs int
}

type localFireTrackRow struct {
	fireID         string
	botID          string
	firedEmitted   bool
	emittedStatus  fire.RunStatus
	uploadedStatus fire.RunStatus
}

// NewReconciler constructs a Reconciler from cfg.
func NewReconciler(cfg ReconcilerConfig) (*Reconciler, error) {
	if cfg.Runs == nil {
		return nil, fmt.Errorf("%w: reconciler requires non-nil RunStore", ports.ErrInvalidInput)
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
		logger = slog.New(slog.DiscardHandler)
	}
	r := &Reconciler{
		runs:           cfg.Runs,
		db:             cfg.DB,
		eventsSharesDB: cfg.EventsSharesDB && cfg.DB != nil,
		events:         cfg.Events,
		outbox:         cfg.Outbox,
		uploader:       cfg.Uploader,
		botLookup:      cfg.BotLookup,
		deviceID:       deviceID,
		clock:          clk,
		logger:         logger,
		firedEmitted:   make(map[string]bool),
		emitted:        make(map[string]fire.RunStatus),
		uploaded:       make(map[string]fire.RunStatus),
		botIDs:         make(map[string]string),
		syncedEventSeq: make(map[string]int64),
		fireLocks:      make(map[string]*fireLockEntry),
	}
	if r.db != nil {
		if err := r.ensureSchema(context.Background()); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *Reconciler) ensureSchema(ctx context.Context) error {
	if r == nil || r.db == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	const ddl = `CREATE TABLE IF NOT EXISTS local_routine_fires (
		account_id      TEXT NOT NULL,
		fire_id         TEXT NOT NULL,
		bot_id          TEXT NOT NULL DEFAULT '',
		fired_emitted   INTEGER NOT NULL DEFAULT 0,
		emitted_status  TEXT NOT NULL DEFAULT '',
		uploaded_status TEXT NOT NULL DEFAULT '',
		updated_at      TEXT NOT NULL,
		PRIMARY KEY (account_id, fire_id)
	)`
	if _, err := r.db.ExecContext(ctx, ddl); err != nil {
		return fmt.Errorf("routines/local: ensure local_routine_fires schema: %w", err)
	}
	return nil
}

// MarkLocalOrigin persistently marks fireID as originating from the local
// scheduler before or during local dispatch so crash recovery reconciles only
// locally originated fires and never re-emits cloud-dispatched runs.
func (r *Reconciler) MarkLocalOrigin(ctx context.Context, botID, fireID string) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	fireID = strings.TrimSpace(fireID)
	if fireID == "" {
		return nil
	}
	botID = strings.TrimSpace(botID)
	return r.upsertLocalFireOrigin(ctx, accountID, fireID, botID)
}

// RecordLocalFire records a locally claimed/executed routine fire into hugod's
// persistent local-origin ledger and event log (when configured) so SYNC-OUTBOX
// uploads it durably upon reconnect, and caches botID for future reconnect
// reconciliation passes.
func (r *Reconciler) RecordLocalFire(ctx context.Context, botID string, run fire.RoutineRun) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(run.FireID) == "" || strings.TrimSpace(run.RoutineID) == "" {
		return fmt.Errorf("%w: fire_id and routine_id are required", ports.ErrInvalidInput)
	}
	if runAcct := strings.TrimSpace(run.AccountID); runAcct != "" && runAcct != accountID {
		return ports.ErrConflict
	}

	botID = strings.TrimSpace(botID)
	if botID != "" {
		r.rememberBotID(accountID, run.RoutineID, botID)
	} else {
		botID = r.resolveBotID(ctx, accountID, run.RoutineID)
	}

	runCopy := r.normalizeRun(accountID, run)
	if err := r.upsertLocalFireOrigin(ctx, accountID, runCopy.FireID, botID); err != nil {
		return err
	}

	emitted, err := r.emitToOutboxIfNeeded(ctx, accountID, botID, runCopy)
	if err != nil {
		return err
	}
	if emitted && r.outbox != nil {
		r.outbox.Notify()
	}
	return nil
}

// Reconcile ensures every unsynced locally originated routine fire for the
// tenant account on ctx is appended to eventlog/outbox (deduplicated
// persistently against eventlog and SQLite local-origin state so daemon
// restarts and cloud-dispatched runs never duplicate events), wakes the outbox
// pump, and (when Uploader is configured) uploads unsynced local fire rows
// directly to hugo-cloud so it records each fire_id and drops pending copies.
func (r *Reconciler) Reconcile(ctx context.Context) (ReconcileResult, error) {
	if r == nil || r.runs == nil {
		return ReconcileResult{}, fmt.Errorf("%w: reconciler is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ReconcileResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ReconcileResult{}, err
	}

	if err := r.syncEmittedFromEventLog(ctx, accountID); err != nil {
		return ReconcileResult{}, err
	}

	var (
		res       ReconcileResult
		toUpload  []SyncFireRecord
		seenFires = make(map[string]struct{})
	)

	if r.db != nil {
		rows, err := r.listPendingLocalFires(ctx, accountID)
		if err != nil {
			return res, err
		}
		for _, tracked := range rows {
			r.hydrateFromTrackedRow(accountID, tracked)

			raw, getErr := r.runs.Get(ctx, tracked.fireID)
			if getErr != nil {
				if errors.Is(getErr, ports.ErrNotFound) {
					continue
				}
				return res, fmt.Errorf("routines/local: load local routine run %s for reconcile: %w", tracked.fireID, getErr)
			}
			if strings.TrimSpace(raw.FireID) == "" || strings.TrimSpace(raw.RoutineID) == "" {
				continue
			}
			if rawAcct := strings.TrimSpace(raw.AccountID); rawAcct != "" && rawAcct != accountID {
				continue
			}
			res.Scanned++

			run := r.normalizeRun(accountID, raw)
			botID := tracked.botID
			if botID == "" {
				botID = r.resolveBotID(ctx, accountID, run.RoutineID)
			} else {
				r.rememberBotID(accountID, run.RoutineID, botID)
			}

			emitted, emitErr := r.emitToOutboxIfNeeded(ctx, accountID, botID, run)
			if emitErr != nil {
				return res, emitErr
			}
			if emitted {
				res.EmittedToOutbox++
				if _, dup := seenFires[run.FireID]; !dup {
					seenFires[run.FireID] = struct{}{}
					res.FireIDs = append(res.FireIDs, run.FireID)
				}
			}

			if r.uploader != nil && r.needsUpload(accountID, run.FireID, run.Status) {
				toUpload = append(toUpload, SyncFireRecord{
					BotID: botID,
					Run:   run,
				})
			}
		}
	} else {
		var cursor string
		for {
			page, listErr := r.runs.List(ctx, ports.ListOpts{
				Cursor: cursor,
				Limit:  ports.MaxPageLimit,
			})
			if listErr != nil {
				return res, fmt.Errorf("routines/local: list local routine runs for reconcile: %w", listErr)
			}

			for _, raw := range page.Items {
				if strings.TrimSpace(raw.FireID) == "" || strings.TrimSpace(raw.RoutineID) == "" {
					continue
				}
				if rawAcct := strings.TrimSpace(raw.AccountID); rawAcct != "" && rawAcct != accountID {
					continue
				}
				// Without a persistent SQLite origin ledger, skip rows owned by
				// other devices or in cloud-originated statuses (pending/dispatched)
				// so cloud-dispatched runs never duplicate into local events.
				if !r.isLikelyLocalRun(raw) {
					continue
				}
				res.Scanned++

				run := r.normalizeRun(accountID, raw)
				botID := r.resolveBotID(ctx, accountID, run.RoutineID)

				emitted, emitErr := r.emitToOutboxIfNeeded(ctx, accountID, botID, run)
				if emitErr != nil {
					return res, emitErr
				}
				if emitted {
					res.EmittedToOutbox++
					if _, dup := seenFires[run.FireID]; !dup {
						seenFires[run.FireID] = struct{}{}
						res.FireIDs = append(res.FireIDs, run.FireID)
					}
				}

				if r.uploader != nil && r.needsUpload(accountID, run.FireID, run.Status) {
					toUpload = append(toUpload, SyncFireRecord{
						BotID: botID,
						Run:   run,
					})
				}
			}

			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
	}

	if r.outbox != nil {
		r.outbox.Notify()
	}

	if r.uploader != nil && len(toUpload) > 0 {
		cloudRes, upErr := r.uploader.UploadLocalFires(ctx, toUpload)
		if upErr != nil {
			r.logger.WarnContext(ctx, LogEvent,
				slog.String("account_id", accountID),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "reconcile_upload_error"),
				slog.Int("count", len(toUpload)),
			)
			return res, fmt.Errorf("routines/local: upload local fires on reconnect: %w", upErr)
		}
		r.markUploaded(ctx, accountID, toUpload)
		res.Uploaded = len(toUpload)
		res.CloudResult = cloudRes
		for _, rec := range toUpload {
			if _, dup := seenFires[rec.Run.FireID]; !dup {
				seenFires[rec.Run.FireID] = struct{}{}
				res.FireIDs = append(res.FireIDs, rec.Run.FireID)
			}
		}
	}

	r.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", "reconciled"),
		slog.Int("scanned", res.Scanned),
		slog.Int("emitted_to_outbox", res.EmittedToOutbox),
		slog.Int("uploaded", res.Uploaded),
		slog.Int("dropped_pending", res.CloudResult.DroppedPending),
	)

	return res, nil
}

// AttachTunnel registers a reconnect listener on tc so every new tunnel session
// automatically reconciles unsynced local routine fires for the session account
// (or defaultAccountID when the session carries no account ID).
func (r *Reconciler) AttachTunnel(tc *tunnelclient.Client, defaultAccountID string) {
	if r == nil || tc == nil {
		return
	}
	fallbackAcct := strings.TrimSpace(defaultAccountID)
	tc.OnConnected(func(sessCtx context.Context, sess *tunnelclient.Session) {
		acct := fallbackAcct
		if sess != nil {
			if sessAcct := strings.TrimSpace(sess.Info().AccountID); sessAcct != "" {
				acct = sessAcct
			}
		}
		if acct == "" {
			return
		}
		_, _ = r.Reconcile(ports.WithAccount(sessCtx, acct))
	})
}

func (r *Reconciler) isLikelyLocalRun(raw fire.RoutineRun) bool {
	if raw.Status == fire.StatusPending || raw.Status == fire.StatusDispatched {
		return false
	}
	if raw.DeviceID != nil {
		dev := strings.TrimSpace(*raw.DeviceID)
		if dev != "" && dev != r.deviceID {
			return false
		}
	}
	return true
}

func (r *Reconciler) emitToOutboxIfNeeded(
	ctx context.Context,
	accountID, botID string,
	run fire.RoutineRun,
) (bool, error) {
	if r.events == nil {
		return false, nil
	}

	key := fireStateKey(accountID, run.FireID)
	unlock := r.lockFire(key)
	defer unlock()

	if err := r.syncEmittedFromEventLog(ctx, accountID); err != nil {
		return false, err
	}
	if r.db != nil {
		if tracked, ok, err := r.getLocalFireTrack(ctx, accountID, run.FireID); err == nil && ok {
			r.hydrateFromTrackedRow(accountID, tracked)
		}
	}

	r.mu.Lock()
	firedAlready := r.firedEmitted[key]
	prev := r.emitted[key]
	r.mu.Unlock()

	needFired := !firedAlready
	needFinished := run.Status.IsTerminal() && !prev.IsTerminal()

	if !needFired && !needFinished {
		// Keep local_routine_fires synchronized with what eventlog already holds
		// (for example when run.Executor emitted events directly before Reconcile).
		if r.db != nil && firedAlready && prev != "" {
			_ = r.persistEmittedState(ctx, accountID, run.FireID, botID, true, prev)
		}
		return false, nil
	}

	runID := ""
	if run.RunID != nil {
		runID = *run.RunID
	}
	at := r.clock.Now().UTC()
	if !run.CreatedAt.IsZero() && needFired {
		at = run.CreatedAt.UTC()
	}

	emittedAny := false

	// Emit routine.fired on first observation using a strictly schema-valid
	// RoutineFiredData.status enum value (dispatched | fired | queued | running);
	// terminal statuses belong solely in routine.run.finished.
	if needFired {
		firedStatus := routineFiredEventStatus(run.Status)
		_, err := r.events.Append(ctx, eventlog.AppendRequest{
			BotID: botID,
			RunID: runID,
			At:    at,
			Event: gen.RoutineFiredEvent{
				FireID:      run.FireID,
				RoutineID:   run.RoutineID,
				Status:      string(firedStatus),
				ScheduledAt: run.ScheduledAt.UTC().Format(time.RFC3339),
				TriggerID:   run.TriggerID,
			},
		})
		if err != nil {
			return false, fmt.Errorf("routines/local: append routine.fired to eventlog: %w", err)
		}
		emittedAny = true
		r.recordEmittedMemory(key, true, firedStatus)
		if r.db != nil {
			_ = r.persistEmittedState(ctx, accountID, run.FireID, botID, true, firedStatus)
		}
	}

	// Emit routine.run.finished when the local run reached a terminal status.
	if needFinished {
		_, err := r.events.Append(ctx, eventlog.AppendRequest{
			BotID: botID,
			RunID: runID,
			At:    r.clock.Now().UTC(),
			Event: gen.RoutineRunFinishedEvent{
				FireID:    run.FireID,
				RoutineID: run.RoutineID,
				Status:    string(run.Status),
			},
		})
		if err != nil {
			return emittedAny, fmt.Errorf("routines/local: append routine.run.finished to eventlog: %w", err)
		}
		emittedAny = true
		r.recordEmittedMemory(key, true, run.Status)
		if r.db != nil {
			_ = r.persistEmittedState(ctx, accountID, run.FireID, botID, true, run.Status)
		}
	}

	return emittedAny, nil
}

// routineFiredEventStatus maps a local RoutineRun status onto the schema-valid
// RoutineFiredData.status enum in api/asyncapi/events.v1.yaml
// (pending | dispatched | fired | queued | running). Terminal statuses belong
// strictly in routine.run.finished, so routine.fired always reports "fired"
// for them as well as for empty or pending local claims.
func routineFiredEventStatus(s fire.RunStatus) fire.RunStatus {
	switch s {
	case fire.StatusDispatched, fire.StatusFired, fire.StatusQueued, fire.StatusRunning:
		return s
	default:
		return fire.StatusFired
	}
}

func (r *Reconciler) recordEmittedMemory(key string, fired bool, status fire.RunStatus) {
	r.mu.Lock()
	if fired {
		r.firedEmitted[key] = true
	}
	if status != "" {
		if prev, ok := r.emitted[key]; !ok || shouldAdvanceStatus(prev, status) {
			r.emitted[key] = status
		}
	}
	r.mu.Unlock()
}

func (r *Reconciler) hydrateFromTrackedRow(accountID string, row localFireTrackRow) {
	key := fireStateKey(accountID, row.fireID)
	r.mu.Lock()
	if row.firedEmitted {
		r.firedEmitted[key] = true
	}
	if row.emittedStatus != "" {
		if prev, ok := r.emitted[key]; !ok || shouldAdvanceStatus(prev, row.emittedStatus) {
			r.emitted[key] = row.emittedStatus
		}
	}
	if row.uploadedStatus != "" {
		if prev, ok := r.uploaded[key]; !ok || shouldAdvanceStatus(prev, row.uploadedStatus) {
			r.uploaded[key] = row.uploadedStatus
		}
	}
	r.mu.Unlock()
}

// syncEmittedFromEventLog incrementally reads any committed routine.fired and
// routine.run.finished events from eventlog beyond the per-account watermark so
// daemon restarts and direct run.Executor emissions never duplicate events.
func (r *Reconciler) syncEmittedFromEventLog(ctx context.Context, accountID string) error {
	if r == nil || r.events == nil {
		return nil
	}

	r.eventSyncMu.Lock()
	defer r.eventSyncMu.Unlock()

	r.mu.Lock()
	lastSeq := r.syncedEventSeq[accountID]
	r.mu.Unlock()

	// Fast path when Reconciler shares hugod's SQLite DB with eventlog:
	// query only routine lifecycle rows above the watermark.
	if r.eventsSharesDB && r.db != nil {
		newMaxSeq, ok, err := r.syncFromSharedEventsTable(ctx, accountID, lastSeq)
		if err != nil {
			return err
		}
		if ok {
			r.mu.Lock()
			if newMaxSeq > r.syncedEventSeq[accountID] {
				r.syncedEventSeq[accountID] = newMaxSeq
			}
			r.mu.Unlock()
			return nil
		}
	}

	lister, ok := r.events.(EventLister)
	if !ok || lister == nil {
		return nil
	}

	acctCtx := ports.WithAccount(ctx, accountID)
	cursorSeq := lastSeq
	for {
		envs, err := lister.ListAfter(acctCtx, eventlog.ListFilter{
			SinceSeq: cursorSeq,
			Limit:    eventlog.DefaultBatchCount,
		})
		if err != nil {
			return fmt.Errorf("routines/local: hydrate emitted routine events from eventlog: %w", err)
		}
		if len(envs) == 0 {
			break
		}
		for _, env := range envs {
			if env.Seq > cursorSeq {
				cursorSeq = env.Seq
			}
			r.applyObservedEventEnvelope(accountID, env)
		}
		if len(envs) < eventlog.DefaultBatchCount {
			break
		}
	}

	r.mu.Lock()
	if cursorSeq > r.syncedEventSeq[accountID] {
		r.syncedEventSeq[accountID] = cursorSeq
	}
	r.mu.Unlock()
	return nil
}

func (r *Reconciler) syncFromSharedEventsTable(ctx context.Context, accountID string, afterSeq int64) (int64, bool, error) {
	var maxSeq sql.NullInt64
	if err := r.db.QueryRowContext(ctx, `
		SELECT MAX(seq) FROM events WHERE account_id = ?1
	`, accountID).Scan(&maxSeq); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return afterSeq, false, nil
		}
		return afterSeq, false, fmt.Errorf("routines/local: query eventlog watermark: %w", err)
	}
	if !maxSeq.Valid || maxSeq.Int64 <= afterSeq {
		return afterSeq, true, nil
	}

	type rawEv struct {
		seq    int64
		evType string
		data   string
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT seq, type, data
		FROM events
		WHERE account_id = ?1
		  AND seq > ?2
		  AND type IN (?3, ?4)
		ORDER BY seq ASC
	`, accountID, afterSeq, string(gen.EventTypeRoutineFired), string(gen.EventTypeRoutineRunFinished))
	if err != nil {
		return afterSeq, false, fmt.Errorf("routines/local: query routine events from eventlog: %w", err)
	}
	var loaded []rawEv
	for rows.Next() {
		var item rawEv
		if scanErr := rows.Scan(&item.seq, &item.evType, &item.data); scanErr != nil {
			_ = rows.Close()
			return afterSeq, false, fmt.Errorf("routines/local: scan eventlog routine event: %w", scanErr)
		}
		loaded = append(loaded, item)
	}
	if err := rows.Close(); err != nil {
		return afterSeq, false, fmt.Errorf("routines/local: close eventlog routine events: %w", err)
	}
	if err := rows.Err(); err != nil {
		return afterSeq, false, fmt.Errorf("routines/local: iterate eventlog routine events: %w", err)
	}

	for _, item := range loaded {
		r.applyObservedEventData(accountID, item.evType, []byte(item.data))
	}
	return maxSeq.Int64, true, nil
}

func (r *Reconciler) applyObservedEventEnvelope(accountID string, env gen.EventEnvelope) {
	if env.Type != string(gen.EventTypeRoutineFired) && env.Type != string(gen.EventTypeRoutineRunFinished) {
		return
	}
	r.applyObservedEventData(accountID, env.Type, env.Data)
}

func (r *Reconciler) applyObservedEventData(accountID, evType string, raw []byte) {
	switch evType {
	case string(gen.EventTypeRoutineFired):
		var ev gen.RoutineFiredEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return
		}
		fid := strings.TrimSpace(ev.FireID)
		if fid == "" {
			return
		}
		status := routineFiredEventStatus(fire.RunStatus(strings.TrimSpace(ev.Status)))
		r.recordEmittedMemory(fireStateKey(accountID, fid), true, status)
	case string(gen.EventTypeRoutineRunFinished):
		var ev gen.RoutineRunFinishedEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return
		}
		fid := strings.TrimSpace(ev.FireID)
		if fid == "" {
			return
		}
		status := fire.RunStatus(strings.TrimSpace(ev.Status))
		if !status.Valid() {
			status = fire.StatusDone
		}
		r.recordEmittedMemory(fireStateKey(accountID, fid), false, status)
	}
}

func (r *Reconciler) upsertLocalFireOrigin(ctx context.Context, accountID, fireID, botID string) error {
	if r == nil || r.db == nil {
		return nil
	}
	now := r.clock.Now().UTC().Format(time.RFC3339Nano)
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO local_routine_fires (
			account_id, fire_id, bot_id, fired_emitted, emitted_status, uploaded_status, updated_at
		) VALUES (?1, ?2, ?3, 0, '', '', ?4)
		ON CONFLICT(account_id, fire_id) DO UPDATE SET
			bot_id = CASE WHEN excluded.bot_id != '' THEN excluded.bot_id ELSE local_routine_fires.bot_id END,
			updated_at = excluded.updated_at
	`, accountID, fireID, botID, now)
	if err != nil {
		return fmt.Errorf("routines/local: persist local fire origin: %w", err)
	}
	return nil
}

func (r *Reconciler) persistEmittedState(ctx context.Context, accountID, fireID, botID string, firedEmitted bool, status fire.RunStatus) error {
	if r == nil || r.db == nil {
		return nil
	}
	firedInt := 0
	if firedEmitted {
		firedInt = 1
	}
	now := r.clock.Now().UTC().Format(time.RFC3339Nano)
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO local_routine_fires (
			account_id, fire_id, bot_id, fired_emitted, emitted_status, uploaded_status, updated_at
		) VALUES (?1, ?2, ?3, ?4, ?5, '', ?6)
		ON CONFLICT(account_id, fire_id) DO UPDATE SET
			bot_id = CASE WHEN excluded.bot_id != '' THEN excluded.bot_id ELSE local_routine_fires.bot_id END,
			fired_emitted = CASE WHEN excluded.fired_emitted = 1 THEN 1 ELSE local_routine_fires.fired_emitted END,
			emitted_status = CASE WHEN excluded.emitted_status != '' THEN excluded.emitted_status ELSE local_routine_fires.emitted_status END,
			updated_at = excluded.updated_at
	`, accountID, fireID, botID, firedInt, string(status), now)
	if err != nil {
		return fmt.Errorf("routines/local: persist emitted state: %w", err)
	}
	return nil
}

func (r *Reconciler) persistUploadedState(ctx context.Context, accountID, fireID string, status fire.RunStatus) error {
	if r == nil || r.db == nil {
		return nil
	}
	now := r.clock.Now().UTC().Format(time.RFC3339Nano)
	_, err := r.db.ExecContext(ctx, `
		UPDATE local_routine_fires
		SET uploaded_status = ?3, updated_at = ?4
		WHERE account_id = ?1 AND fire_id = ?2
	`, accountID, fireID, string(status), now)
	if err != nil {
		return fmt.Errorf("routines/local: persist uploaded state: %w", err)
	}
	return nil
}

func (r *Reconciler) getLocalFireTrack(ctx context.Context, accountID, fireID string) (localFireTrackRow, bool, error) {
	if r == nil || r.db == nil {
		return localFireTrackRow{}, false, nil
	}
	var (
		row      localFireTrackRow
		firedInt int
		emitted  string
		uploaded string
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT fire_id, bot_id, fired_emitted, emitted_status, uploaded_status
		FROM local_routine_fires
		WHERE account_id = ?1 AND fire_id = ?2
	`, accountID, fireID).Scan(&row.fireID, &row.botID, &firedInt, &emitted, &uploaded)
	if errors.Is(err, sql.ErrNoRows) {
		return localFireTrackRow{}, false, nil
	}
	if err != nil {
		return localFireTrackRow{}, false, err
	}
	row.firedEmitted = firedInt != 0
	row.emittedStatus = fire.RunStatus(emitted)
	row.uploadedStatus = fire.RunStatus(uploaded)
	return row, true, nil
}

func (r *Reconciler) listPendingLocalFires(ctx context.Context, accountID string) ([]localFireTrackRow, error) {
	if r == nil || r.db == nil {
		return nil, nil
	}
	const terminalList = `('done','failed','cancelled','skipped','skipped_late','no_changes','coalesced')`
	var clauses []string
	if r.events != nil {
		clauses = append(clauses, `(fired_emitted = 0 OR emitted_status NOT IN `+terminalList+`)`)
	}
	if r.uploader != nil {
		clauses = append(clauses, `(uploaded_status NOT IN `+terminalList+`)`)
	}
	if len(clauses) == 0 {
		return nil, nil
	}

	query := `
		SELECT fire_id, bot_id, fired_emitted, emitted_status, uploaded_status
		FROM local_routine_fires
		WHERE account_id = ?1
		  AND (` + strings.Join(clauses, " OR ") + `)
		ORDER BY fire_id ASC
	`
	rows, err := r.db.QueryContext(ctx, query, accountID)
	if err != nil {
		return nil, fmt.Errorf("routines/local: query pending local fires: %w", err)
	}
	var out []localFireTrackRow
	for rows.Next() {
		var (
			item     localFireTrackRow
			firedInt int
			emitted  string
			uploaded string
		)
		if scanErr := rows.Scan(&item.fireID, &item.botID, &firedInt, &emitted, &uploaded); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("routines/local: scan pending local fire: %w", scanErr)
		}
		item.firedEmitted = firedInt != 0
		item.emittedStatus = fire.RunStatus(emitted)
		item.uploadedStatus = fire.RunStatus(uploaded)
		out = append(out, item)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("routines/local: close pending local fires: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("routines/local: iterate pending local fires: %w", err)
	}
	return out, nil
}

func (r *Reconciler) normalizeRun(accountID string, run fire.RoutineRun) fire.RoutineRun {
	out := run.Clone()
	out.AccountID = accountID
	if out.Status == "" || out.Status == fire.StatusPending {
		out.Status = fire.StatusFired
	}
	if out.DeviceID == nil || strings.TrimSpace(*out.DeviceID) == "" {
		dev := r.deviceID
		out.DeviceID = &dev
	}
	if !out.ScheduledAt.IsZero() {
		out.ScheduledAt = out.ScheduledAt.UTC()
	}
	if out.CreatedAt.IsZero() {
		out.CreatedAt = r.clock.Now().UTC()
	} else {
		out.CreatedAt = out.CreatedAt.UTC()
	}
	return out
}

func (r *Reconciler) needsUpload(accountID, fireID string, status fire.RunStatus) bool {
	key := fireStateKey(accountID, fireID)
	r.mu.Lock()
	prev, ok := r.uploaded[key]
	r.mu.Unlock()
	if !ok {
		return true
	}
	return shouldAdvanceStatus(prev, status)
}

func (r *Reconciler) markUploaded(ctx context.Context, accountID string, recs []SyncFireRecord) {
	r.mu.Lock()
	for _, rec := range recs {
		key := fireStateKey(accountID, rec.Run.FireID)
		if prev, ok := r.uploaded[key]; !ok || shouldAdvanceStatus(prev, rec.Run.Status) {
			r.uploaded[key] = rec.Run.Status
		}
	}
	r.mu.Unlock()

	if r.db != nil {
		for _, rec := range recs {
			_ = r.persistUploadedState(ctx, accountID, rec.Run.FireID, rec.Run.Status)
		}
	}
}

func (r *Reconciler) rememberBotID(accountID, routineID, botID string) {
	r.mu.Lock()
	r.botIDs[routineMapKey(accountID, routineID)] = botID
	r.mu.Unlock()
}

func (r *Reconciler) resolveBotID(ctx context.Context, accountID, routineID string) string {
	key := routineMapKey(accountID, routineID)
	r.mu.Lock()
	botID := r.botIDs[key]
	r.mu.Unlock()
	if botID != "" {
		return botID
	}
	if r.botLookup != nil {
		if resolved := strings.TrimSpace(r.botLookup(ctx, routineID)); resolved != "" {
			r.rememberBotID(accountID, routineID, resolved)
			return resolved
		}
	}
	return ""
}

func (r *Reconciler) lockFire(key string) func() {
	r.fireLocksMu.Lock()
	entry, exists := r.fireLocks[key]
	if !exists {
		entry = &fireLockEntry{}
		r.fireLocks[key] = entry
	}
	entry.refs++
	r.fireLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		r.fireLocksMu.Lock()
		entry.mu.Unlock()
		entry.refs--
		if entry.refs == 0 && r.fireLocks[key] == entry {
			delete(r.fireLocks, key)
		}
		r.fireLocksMu.Unlock()
	}
}

// --- Cloud-side fire reconciliation ---

// NewDirectCloudUploader wraps a cloud RunStore as a CloudFireUploader using
// ReconcileCloudFires.
func NewDirectCloudUploader(cloudRuns RunStore) CloudFireUploader {
	return CloudFireUploaderFunc(func(ctx context.Context, fires []SyncFireRecord) (CloudReconcileResult, error) {
		return ReconcileCloudFires(ctx, cloudRuns, fires)
	})
}

// ReconcileCloudEnvelopes extracts routine.fired and routine.run.finished
// events from a synced batch of gen.EventEnvelopes (e.g. outbox.SyncFrame.Events)
// and applies them idempotently into cloudRuns via ReconcileCloudFires so the
// cloud records every local fire_id and drops its pending duplicate copies.
//
// Non-ULID RunIDs (such as local synthetic "run_..." strings) are omitted as
// nil so PostgreSQL char(26) columns never reject the batch, and missing or
// deleted routines are skipped per-item as orphans rather than wedging sync.
func ReconcileCloudEnvelopes(
	ctx context.Context,
	cloudRuns RunStore,
	envelopes []gen.EventEnvelope,
) (CloudReconcileResult, error) {
	if cloudRuns == nil {
		return CloudReconcileResult{}, fmt.Errorf("%w: cloud run store is required", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CloudReconcileResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return CloudReconcileResult{}, err
	}

	var (
		order          []string
		byFire         = make(map[string]SyncFireRecord)
		skippedOrphans int
	)

	for _, env := range envelopes {
		if env.Type != string(gen.EventTypeRoutineFired) && env.Type != string(gen.EventTypeRoutineRunFinished) {
			continue
		}
		if envAcct := strings.TrimSpace(env.AccountID); envAcct != "" && envAcct != accountID {
			return CloudReconcileResult{}, ports.ErrConflict
		}

		decoded, decErr := env.DecodeData()
		if decErr != nil {
			return CloudReconcileResult{}, fmt.Errorf("routines/local: decode %s event: %w", env.Type, decErr)
		}

		sanitizedRunID := sanitizeOptionalULID(env.RunID)
		sanitizedDeviceID := sanitizeChar26Ptr(optionalNonEmptyPtr(env.DeviceID))

		switch ev := decoded.(type) {
		case *gen.RoutineFiredEvent:
			fid := strings.TrimSpace(ev.FireID)
			rid := strings.TrimSpace(ev.RoutineID)
			if fid == "" || rid == "" {
				skippedOrphans++
				continue
			}
			schedAt := env.At.UTC()
			if ts := strings.TrimSpace(ev.ScheduledAt); ts != "" {
				if parsed, parseErr := time.Parse(time.RFC3339Nano, ts); parseErr == nil {
					schedAt = parsed.UTC()
				} else if parsed, parseErr := time.Parse(time.RFC3339, ts); parseErr == nil {
					schedAt = parsed.UTC()
				}
			}
			status := normalizeSyncedStatus(fire.RunStatus(strings.TrimSpace(ev.Status)))
			rec, exists := byFire[fid]
			if !exists {
				order = append(order, fid)
				rec = SyncFireRecord{
					BotID: strings.TrimSpace(env.BotID),
					Run: fire.RoutineRun{
						FireID:      fid,
						AccountID:   accountID,
						RoutineID:   rid,
						TriggerID:   strings.TrimSpace(ev.TriggerID),
						ScheduledAt: schedAt,
						Status:      status,
						RunID:       sanitizedRunID,
						DeviceID:    sanitizedDeviceID,
						CreatedAt:   env.At.UTC(),
					},
				}
			} else {
				if rec.BotID == "" {
					rec.BotID = strings.TrimSpace(env.BotID)
				}
				if rec.Run.RoutineID == "" {
					rec.Run.RoutineID = rid
				}
				if rec.Run.TriggerID == "" {
					rec.Run.TriggerID = strings.TrimSpace(ev.TriggerID)
				}
				if rec.Run.ScheduledAt.IsZero() {
					rec.Run.ScheduledAt = schedAt
				}
				if rec.Run.DeviceID == nil {
					rec.Run.DeviceID = sanitizedDeviceID
				}
				if rec.Run.RunID == nil {
					rec.Run.RunID = sanitizedRunID
				}
				if shouldAdvanceStatus(rec.Run.Status, status) {
					rec.Run.Status = status
				}
			}
			byFire[fid] = rec

		case *gen.RoutineRunFinishedEvent:
			fid := strings.TrimSpace(ev.FireID)
			rid := strings.TrimSpace(ev.RoutineID)
			if fid == "" || rid == "" {
				skippedOrphans++
				continue
			}
			status := normalizeSyncedStatus(fire.RunStatus(strings.TrimSpace(ev.Status)))
			rec, exists := byFire[fid]
			if !exists {
				order = append(order, fid)
				rec = SyncFireRecord{
					BotID: strings.TrimSpace(env.BotID),
					Run: fire.RoutineRun{
						FireID:      fid,
						AccountID:   accountID,
						RoutineID:   rid,
						ScheduledAt: env.At.UTC(),
						Status:      status,
						RunID:       sanitizedRunID,
						DeviceID:    sanitizedDeviceID,
						CreatedAt:   env.At.UTC(),
					},
				}
			} else {
				if rec.BotID == "" {
					rec.BotID = strings.TrimSpace(env.BotID)
				}
				if rec.Run.RoutineID == "" {
					rec.Run.RoutineID = rid
				}
				if rec.Run.DeviceID == nil {
					rec.Run.DeviceID = sanitizedDeviceID
				}
				if rec.Run.RunID == nil {
					rec.Run.RunID = sanitizedRunID
				}
				if shouldAdvanceStatus(rec.Run.Status, status) {
					rec.Run.Status = status
				}
			}
			byFire[fid] = rec
		}
	}

	if len(order) == 0 {
		return CloudReconcileResult{SkippedOrphans: skippedOrphans}, nil
	}

	fires := make([]SyncFireRecord, 0, len(order))
	for _, fid := range order {
		fires = append(fires, byFire[fid])
	}
	res, err := ReconcileCloudFires(ctx, cloudRuns, fires)
	res.SkippedOrphans += skippedOrphans
	return res, err
}

// ReconcileCloudFires applies locally executed routine fire rows into cloudRuns
// (AC-1):
//   - Only canonical 26-char Crockford Base32 ULIDs are stored in routine_runs.run_id
//     so PostgreSQL char(26) columns never reject synthetic local run IDs.
//   - Missing/deleted routines (ErrNotFound / FK violation) are skipped and logged
//     per-item as orphans rather than failing the entire batch and wedging sync.
//   - If cloud has no row for fire_id, it records the fire_id atomically via
//     ClaimFire with the local non-pending status so future cloud ticks skip it.
//   - If cloud already has a `pending` row for fire_id, it upgrades that row to
//     the local non-pending status (dropping the pending copy) so
//     cloud.Dispatcher.ReconcilePending dispatches nothing.
//   - If cloud already has a non-terminal row and the local fire reached a
//     higher/terminal status, it advances the status monotonically.
//   - If cloud already has a terminal or equal-status row, it is an idempotent no-op.
func ReconcileCloudFires(
	ctx context.Context,
	cloudRuns RunStore,
	fires []SyncFireRecord,
) (CloudReconcileResult, error) {
	if cloudRuns == nil {
		return CloudReconcileResult{}, fmt.Errorf("%w: cloud run store is required", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CloudReconcileResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return CloudReconcileResult{}, err
	}

	var res CloudReconcileResult
	for _, raw := range fires {
		run := raw.Run.Clone()
		run.FireID = strings.TrimSpace(run.FireID)
		run.RoutineID = strings.TrimSpace(run.RoutineID)
		run.TriggerID = strings.TrimSpace(run.TriggerID)
		if run.FireID == "" || run.RoutineID == "" {
			res.SkippedOrphans++
			logOrphanSkip(ctx, accountID, raw.BotID, run, "missing_identifiers")
			continue
		}
		if runAcct := strings.TrimSpace(run.AccountID); runAcct != "" && runAcct != accountID {
			return res, ports.ErrConflict
		}
		run.AccountID = accountID
		run.Status = normalizeSyncedStatus(run.Status)
		run.RunID = sanitizeULIDPtr(run.RunID)
		run.DeviceID = sanitizeChar26Ptr(run.DeviceID)
		if len(run.TriggerID) > maxChar26Len {
			run.TriggerID = run.TriggerID[:maxChar26Len]
		}
		if !run.ScheduledAt.IsZero() {
			run.ScheduledAt = run.ScheduledAt.UTC()
		}
		if run.CreatedAt.IsZero() {
			run.CreatedAt = time.Now().UTC()
		} else {
			run.CreatedAt = run.CreatedAt.UTC()
		}

		// When trigger_id is present, attempt atomic ClaimFire first so concurrent
		// cloud ticks and reconnect uploads resolve cleanly on the unique index.
		if run.TriggerID != "" {
			won, claimErr := cloudRuns.ClaimFire(ctx, run)
			if claimErr != nil {
				if isOrphanRoutineError(claimErr) {
					res.SkippedOrphans++
					logOrphanSkip(ctx, accountID, raw.BotID, run, "routine_missing_or_fk_miss")
					continue
				}
				return res, fmt.Errorf("routines/local: claim synced fire %s in cloud store: %w", run.FireID, claimErr)
			}
			if won {
				res.Recorded++
				res.FireIDs = append(res.FireIDs, run.FireID)
				continue
			}
		}

		// Row already exists (or came from a standalone routine.run.finished event
		// without trigger_id): inspect existing state and drop pending / advance.
		existing, getErr := cloudRuns.Get(ctx, run.FireID)
		if getErr != nil {
			if errors.Is(getErr, ports.ErrNotFound) {
				// Standalone finished event arrived before routine.fired; record with
				// a synthetic non-empty trigger_id so ClaimFire accepts it and blocks
				// duplicate execution.
				if run.TriggerID == "" {
					run.TriggerID = "synced"
				}
				won, claimErr := cloudRuns.ClaimFire(ctx, run)
				if claimErr != nil {
					if isOrphanRoutineError(claimErr) {
						res.SkippedOrphans++
						logOrphanSkip(ctx, accountID, raw.BotID, run, "routine_missing_or_fk_miss")
						continue
					}
					return res, fmt.Errorf("routines/local: claim synced fire %s in cloud store: %w", run.FireID, claimErr)
				}
				if won {
					res.Recorded++
					res.FireIDs = append(res.FireIDs, run.FireID)
					continue
				}
				existing, getErr = cloudRuns.Get(ctx, run.FireID)
				if getErr != nil {
					if errors.Is(getErr, ports.ErrNotFound) {
						res.SkippedOrphans++
						logOrphanSkip(ctx, accountID, raw.BotID, run, "routine_missing_after_claim")
						continue
					}
					return res, fmt.Errorf("routines/local: reload synced fire %s: %w", run.FireID, getErr)
				}
			} else {
				return res, fmt.Errorf("routines/local: load existing cloud fire %s: %w", run.FireID, getErr)
			}
		}

		if existing.Status == fire.StatusPending {
			merged := mergeSyncedRun(accountID, existing, run)
			if putErr := cloudRuns.Put(ctx, merged); putErr != nil {
				if isOrphanRoutineError(putErr) {
					res.SkippedOrphans++
					logOrphanSkip(ctx, accountID, raw.BotID, merged, "routine_missing_or_fk_miss")
					continue
				}
				return res, fmt.Errorf("routines/local: drop pending cloud fire %s: %w", run.FireID, putErr)
			}
			res.DroppedPending++
			res.FireIDs = append(res.FireIDs, run.FireID)
			continue
		}

		if shouldAdvanceStatus(existing.Status, run.Status) {
			merged := mergeSyncedRun(accountID, existing, run)
			if putErr := cloudRuns.Put(ctx, merged); putErr != nil {
				if isOrphanRoutineError(putErr) {
					res.SkippedOrphans++
					logOrphanSkip(ctx, accountID, raw.BotID, merged, "routine_missing_or_fk_miss")
					continue
				}
				return res, fmt.Errorf("routines/local: update cloud fire %s: %w", run.FireID, putErr)
			}
			res.Updated++
			res.FireIDs = append(res.FireIDs, run.FireID)
			continue
		}

		res.AlreadyRecorded++
		res.FireIDs = append(res.FireIDs, run.FireID)
	}

	res.FireIDs = slices.Clip(res.FireIDs)
	return res, nil
}

// isOrphanRoutineError reports whether a store write error indicates a permanent
// per-item orphan or constraint rejection (such as a deleted parent routine
// causing ErrNotFound or an FK violation mapped to ErrInvalidInput) that must
// be skipped rather than failing the entire outbox SyncFrame batch.
func isOrphanRoutineError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ports.ErrMissingAccount) ||
		errors.Is(err, ports.ErrConflict) {
		return false
	}
	if errors.Is(err, ports.ErrNotFound) || errors.Is(err, ports.ErrInvalidInput) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "foreign key") ||
		strings.Contains(msg, "23503") ||
		strings.Contains(msg, "22001")
}

func logOrphanSkip(ctx context.Context, accountID, botID string, run fire.RoutineRun, reason string) {
	runID := ""
	if run.RunID != nil {
		runID = *run.RunID
	}
	slog.Default().WarnContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", runID),
		slog.String("routine_id", run.RoutineID),
		slog.String("trigger_id", run.TriggerID),
		slog.String("fire_id", run.FireID),
		slog.String("outcome", "reconcile_skipped_orphan"),
		slog.String("reason", reason),
	)
}

func mergeSyncedRun(accountID string, existing, incoming fire.RoutineRun) fire.RoutineRun {
	merged := existing.Clone()
	merged.AccountID = accountID
	merged.Status = incoming.Status
	merged.RunID = sanitizeULIDPtr(merged.RunID)
	merged.DeviceID = sanitizeChar26Ptr(merged.DeviceID)
	if validRunID := sanitizeULIDPtr(incoming.RunID); validRunID != nil {
		merged.RunID = validRunID
	}
	if validDevID := sanitizeChar26Ptr(incoming.DeviceID); validDevID != nil {
		merged.DeviceID = validDevID
	}
	if merged.TriggerID == "" && incoming.TriggerID != "" {
		merged.TriggerID = incoming.TriggerID
	}
	if merged.ScheduledAt.IsZero() && !incoming.ScheduledAt.IsZero() {
		merged.ScheduledAt = incoming.ScheduledAt.UTC()
	}
	return merged
}

func normalizeSyncedStatus(s fire.RunStatus) fire.RunStatus {
	if s == "" || s == fire.StatusPending || !s.Valid() {
		return fire.StatusFired
	}
	return s
}

// shouldAdvanceStatus enforces monotonic status progression so reconnect sync
// drops pending cloud copies and advances non-terminal runs to terminal states
// without ever regressing a finished run.
func shouldAdvanceStatus(current, incoming fire.RunStatus) bool {
	if incoming == "" || !incoming.Valid() || current == incoming {
		return false
	}
	if current.IsTerminal() {
		return false
	}
	if current == fire.StatusPending {
		return incoming != fire.StatusPending
	}
	if incoming.IsTerminal() {
		return true
	}
	return statusRank(incoming) > statusRank(current)
}

func statusRank(s fire.RunStatus) int {
	switch s {
	case fire.StatusPending:
		return 0
	case fire.StatusDispatched:
		return 1
	case fire.StatusFired:
		return 2
	case fire.StatusQueued:
		return 3
	case fire.StatusRunning:
		return 4
	default:
		if s.IsTerminal() {
			return 5
		}
		return 0
	}
}

func isValidULID(s string) bool {
	if len(s) != ulidEncodedSize {
		return false
	}
	if s[0] < '0' || s[0] > '7' {
		return false
	}
	for i := 0; i < ulidEncodedSize; i++ {
		if strings.IndexByte(ulidAlphabet, s[i]) < 0 {
			return false
		}
	}
	return true
}

func sanitizeOptionalULID(s string) *string {
	trimmed := strings.TrimSpace(s)
	if !isValidULID(trimmed) {
		return nil
	}
	return &trimmed
}

func sanitizeULIDPtr(p *string) *string {
	if p == nil {
		return nil
	}
	return sanitizeOptionalULID(*p)
}

func sanitizeChar26Ptr(p *string) *string {
	if p == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*p)
	if trimmed == "" || len(trimmed) > maxChar26Len {
		return nil
	}
	return &trimmed
}

func fireStateKey(accountID, fireID string) string {
	return accountID + "|" + fireID
}

func cloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func optionalNonEmptyPtr(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

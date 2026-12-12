package local

import (
	"context"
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

// EventAppender appends canonical AsyncAPI events to hugod's local SQLite event
// log so SYNC-OUTBOX uploads them over the yamux sync stream on reconnect.
// *eventlog.Log satisfies this interface directly.
type EventAppender interface {
	Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error)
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
	runs      RunStore
	events    EventAppender
	outbox    OutboxNotifier
	uploader  CloudFireUploader
	botLookup func(ctx context.Context, routineID string) string
	deviceID  string
	clock     ports.Clock
	logger    *slog.Logger

	mu       sync.Mutex
	emitted  map[string]fire.RunStatus // accountID+"|"+fireID -> highest status emitted to Events
	uploaded map[string]fire.RunStatus // accountID+"|"+fireID -> highest status uploaded to Uploader
	botIDs   map[string]string         // accountID+"|"+routineID -> botID

	fireLocksMu sync.Mutex
	fireLocks   map[string]*fireLockEntry
}

type fireLockEntry struct {
	mu   sync.Mutex
	refs int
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
	return &Reconciler{
		runs:      cfg.Runs,
		events:    cfg.Events,
		outbox:    cfg.Outbox,
		uploader:  cfg.Uploader,
		botLookup: cfg.BotLookup,
		deviceID:  deviceID,
		clock:     clk,
		logger:    logger,
		emitted:   make(map[string]fire.RunStatus),
		uploaded:  make(map[string]fire.RunStatus),
		botIDs:    make(map[string]string),
		fireLocks: make(map[string]*fireLockEntry),
	}, nil
}

// RecordLocalFire records a locally claimed/executed routine fire into hugod's
// event log (when configured) so SYNC-OUTBOX uploads it durably upon reconnect,
// and caches botID for future reconnect reconciliation passes.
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
	emitted, err := r.emitToOutboxIfNeeded(ctx, accountID, botID, runCopy)
	if err != nil {
		return err
	}
	if emitted && r.outbox != nil {
		r.outbox.Notify()
	}
	return nil
}

// Reconcile scans all local routine_runs rows for the tenant account on ctx,
// ensures every unsynced fire is appended to eventlog/outbox, wakes the outbox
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

	var (
		res       ReconcileResult
		toUpload  []SyncFireRecord
		seenFires = make(map[string]struct{})
		cursor    string
	)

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

	if r.outbox != nil && (res.EmittedToOutbox > 0 || res.Scanned > 0) {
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
		r.markUploaded(accountID, toUpload)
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

	r.mu.Lock()
	prev, already := r.emitted[key]
	r.mu.Unlock()

	if already && !shouldAdvanceStatus(prev, run.Status) {
		return false, nil
	}

	runID := ""
	if run.RunID != nil {
		runID = *run.RunID
	}
	at := r.clock.Now().UTC()
	if !run.CreatedAt.IsZero() && !already {
		at = run.CreatedAt.UTC()
	}

	// Emit routine.fired on first observation so cloud receives trigger_id + scheduled_at.
	if !already {
		firedStatus := run.Status
		if firedStatus == "" || firedStatus == fire.StatusPending {
			firedStatus = fire.StatusFired
		}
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
	}

	// Emit routine.run.finished when the local run reached a terminal status.
	if run.Status.IsTerminal() && (!already || !prev.IsTerminal()) {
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
			return false, fmt.Errorf("routines/local: append routine.run.finished to eventlog: %w", err)
		}
	}

	r.mu.Lock()
	r.emitted[key] = run.Status
	r.mu.Unlock()
	return true, nil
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

func (r *Reconciler) markUploaded(accountID string, recs []SyncFireRecord) {
	r.mu.Lock()
	for _, rec := range recs {
		key := fireStateKey(accountID, rec.Run.FireID)
		if prev, ok := r.uploaded[key]; !ok || shouldAdvanceStatus(prev, rec.Run.Status) {
			r.uploaded[key] = rec.Run.Status
		}
	}
	r.mu.Unlock()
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
		order  []string
		byFire = make(map[string]SyncFireRecord)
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

		switch ev := decoded.(type) {
		case *gen.RoutineFiredEvent:
			fid := strings.TrimSpace(ev.FireID)
			if fid == "" {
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
						RoutineID:   strings.TrimSpace(ev.RoutineID),
						TriggerID:   strings.TrimSpace(ev.TriggerID),
						ScheduledAt: schedAt,
						Status:      status,
						RunID:       optionalNonEmptyPtr(env.RunID),
						DeviceID:    optionalNonEmptyPtr(env.DeviceID),
						CreatedAt:   env.At.UTC(),
					},
				}
			} else {
				if rec.BotID == "" {
					rec.BotID = strings.TrimSpace(env.BotID)
				}
				if rec.Run.RoutineID == "" {
					rec.Run.RoutineID = strings.TrimSpace(ev.RoutineID)
				}
				if rec.Run.TriggerID == "" {
					rec.Run.TriggerID = strings.TrimSpace(ev.TriggerID)
				}
				if rec.Run.ScheduledAt.IsZero() {
					rec.Run.ScheduledAt = schedAt
				}
				if rec.Run.DeviceID == nil {
					rec.Run.DeviceID = optionalNonEmptyPtr(env.DeviceID)
				}
				if rec.Run.RunID == nil {
					rec.Run.RunID = optionalNonEmptyPtr(env.RunID)
				}
				if shouldAdvanceStatus(rec.Run.Status, status) {
					rec.Run.Status = status
				}
			}
			byFire[fid] = rec

		case *gen.RoutineRunFinishedEvent:
			fid := strings.TrimSpace(ev.FireID)
			if fid == "" {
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
						RoutineID:   strings.TrimSpace(ev.RoutineID),
						ScheduledAt: env.At.UTC(),
						Status:      status,
						RunID:       optionalNonEmptyPtr(env.RunID),
						DeviceID:    optionalNonEmptyPtr(env.DeviceID),
						CreatedAt:   env.At.UTC(),
					},
				}
			} else {
				if rec.BotID == "" {
					rec.BotID = strings.TrimSpace(env.BotID)
				}
				if rec.Run.RoutineID == "" {
					rec.Run.RoutineID = strings.TrimSpace(ev.RoutineID)
				}
				if rec.Run.DeviceID == nil {
					rec.Run.DeviceID = optionalNonEmptyPtr(env.DeviceID)
				}
				if rec.Run.RunID == nil {
					rec.Run.RunID = optionalNonEmptyPtr(env.RunID)
				}
				if shouldAdvanceStatus(rec.Run.Status, status) {
					rec.Run.Status = status
				}
			}
			byFire[fid] = rec
		}
	}

	if len(order) == 0 {
		return CloudReconcileResult{}, nil
	}

	fires := make([]SyncFireRecord, 0, len(order))
	for _, fid := range order {
		fires = append(fires, byFire[fid])
	}
	return ReconcileCloudFires(ctx, cloudRuns, fires)
}

// ReconcileCloudFires applies locally executed routine fire rows into cloudRuns
// (AC-1):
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
			return res, fmt.Errorf("%w: synced routine fire requires fire_id and routine_id", ports.ErrInvalidInput)
		}
		if runAcct := strings.TrimSpace(run.AccountID); runAcct != "" && runAcct != accountID {
			return res, ports.ErrConflict
		}
		run.AccountID = accountID
		run.Status = normalizeSyncedStatus(run.Status)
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
					return res, fmt.Errorf("routines/local: claim synced fire %s in cloud store: %w", run.FireID, claimErr)
				}
				if won {
					res.Recorded++
					res.FireIDs = append(res.FireIDs, run.FireID)
					continue
				}
				existing, getErr = cloudRuns.Get(ctx, run.FireID)
				if getErr != nil {
					return res, fmt.Errorf("routines/local: reload synced fire %s: %w", run.FireID, getErr)
				}
			} else {
				return res, fmt.Errorf("routines/local: load existing cloud fire %s: %w", run.FireID, getErr)
			}
		}

		if existing.Status == fire.StatusPending {
			merged := mergeSyncedRun(accountID, existing, run)
			if putErr := cloudRuns.Put(ctx, merged); putErr != nil {
				return res, fmt.Errorf("routines/local: drop pending cloud fire %s: %w", run.FireID, putErr)
			}
			res.DroppedPending++
			res.FireIDs = append(res.FireIDs, run.FireID)
			continue
		}

		if shouldAdvanceStatus(existing.Status, run.Status) {
			merged := mergeSyncedRun(accountID, existing, run)
			if putErr := cloudRuns.Put(ctx, merged); putErr != nil {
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

func mergeSyncedRun(accountID string, existing, incoming fire.RoutineRun) fire.RoutineRun {
	merged := existing.Clone()
	merged.AccountID = accountID
	merged.Status = incoming.Status
	if incoming.RunID != nil && strings.TrimSpace(*incoming.RunID) != "" {
		merged.RunID = cloneStrPtr(incoming.RunID)
	}
	if incoming.DeviceID != nil && strings.TrimSpace(*incoming.DeviceID) != "" {
		merged.DeviceID = cloneStrPtr(incoming.DeviceID)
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

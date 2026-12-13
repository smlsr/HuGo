package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	xferstore "github.com/hugo-ai/hugo/internal/store/transfers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// EnvMaxBundleBytes configures the maximum transfer bundle size in bytes.
	EnvMaxBundleBytes = "HUGO_TRANSFER_MAX_BUNDLE_BYTES"

	// DefaultMaxBundleBytes is 2 GiB (docs/spec/DESIGN.md, CR-018 D-080).
	DefaultMaxBundleBytes int64 = 2 * 1024 * 1024 * 1024

	// DefaultDeviceOnlineTTL treats a device seen within the last 5 minutes as online.
	DefaultDeviceOnlineTTL = 5 * time.Minute

	// FailureCodeTargetOffline indicates the requested target device is offline or revoked.
	FailureCodeTargetOffline = "target_device_offline"
	// FailureCodeBundleTooLarge indicates the transfer bundle exceeds HUGO_TRANSFER_MAX_BUNDLE_BYTES.
	FailureCodeBundleTooLarge = "bundle_too_large"
	// FailureCodeOpenApproval indicates the run has an open approval card.
	FailureCodeOpenApproval = "open_approval"
	// FailureCodePinnedModelUnavailable indicates the target lacks the run's pinned model/auth.
	FailureCodePinnedModelUnavailable = park.ErrorCodePinnedModelUnavailable
	// FailureCodePromptPackMismatch indicates the target's prompt pack hash disagreed.
	FailureCodePromptPackMismatch = park.ErrorCodePromptPackMismatch
	// FailureCodeSnapshotCorrupt indicates SHA-256 verification of snapshot/manifest blobs failed.
	FailureCodeSnapshotCorrupt = "snapshot_corrupt"
	// FailureCodeCancelled indicates a transfer was cancelled before lease grant.
	FailureCodeCancelled = "cancelled"
	// FailureCodeSourceParkFailed indicates the source device failed to park/export the run.
	FailureCodeSourceParkFailed = "source_park_failed"
	// FailureCodeLeaseGrantFailed indicates cloud could not grant the target bot lease.
	FailureCodeLeaseGrantFailed = "lease_grant_failed"
	// FailureCodeTargetResumeFailed indicates the target failed to resume the transferred run.
	FailureCodeTargetResumeFailed = "target_resume_failed"
)

var (
	// ErrTargetOffline indicates the target device is offline, revoked, or unavailable.
	ErrTargetOffline = fmt.Errorf("%w: target device is offline", ports.ErrConflict)
	// ErrOpenApproval indicates the run has an open approval card and cannot transfer.
	ErrOpenApproval = fmt.Errorf("%w: run has an open approval card", ports.ErrConflict)
	// ErrBundleTooLarge indicates the transfer bundle exceeds HUGO_TRANSFER_MAX_BUNDLE_BYTES.
	ErrBundleTooLarge = fmt.Errorf("%w: transfer bundle exceeds max allowed size", ports.ErrInvalidInput)
	// ErrAlreadyOnTarget indicates the run is already hosted on the requested target device.
	ErrAlreadyOnTarget = fmt.Errorf("%w: run is already running on target device", ports.ErrConflict)
	// ErrRunNotTransferable indicates the run is in a terminal state and cannot be transferred.
	ErrRunNotTransferable = fmt.Errorf("%w: run is not active or parked", ports.ErrConflict)
	// ErrAuditFailed indicates the mandatory pre-dispatch audit write failed (fail closed).
	ErrAuditFailed = errors.New("transfer: pre-dispatch audit write failed")
)

// ValidationError carries an RFC 9457 JSON pointer for HTTP 422 responses.
type ValidationError struct {
	Pointer string
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

// Actor identifies the principal initiating or cancelling a transfer.
type Actor struct {
	Kind string // user | bot | system
	ID   string
}

// CreateTransferInput captures parameters for POST /api/v1/runs/{runId}/transfers.
type CreateTransferInput struct {
	TargetPlacement  string
	TargetDeviceID   string
	SourceDeviceID   string // Optional explicit source override (used by TransferBotTasks batches).
	Mode             string
	Reason           string
	IncludeWorkspace bool
	IncludeKV        bool
	PinPlacement     bool
	BatchID          string
}

// BatchTransferInput captures parameters for POST /api/v1/bots/{botId}/transfers.
type BatchTransferInput struct {
	TargetPlacement string
	TargetDeviceID  string
	Mode            string
	Reason          string
	PinPlacement    bool
}

// BatchTransferResult is returned by TransferBotTasks.
type BatchTransferResult struct {
	BatchID string
	BotID   string
	Items   []xferstore.RunTransfer
}

// TransferAuditEvent records a pre-dispatch audit row for transfer mutations.
type TransferAuditEvent struct {
	At             time.Time
	AccountID      string
	ActorKind      string
	ActorID        string
	Action         string // transfer.create | transfer.cancel | transfer.bot_batch
	BotID          string
	RunID          string
	TransferID     string
	SourceDeviceID string
	TargetDeviceID string
	Mode           string
	Reason         string
}

// AuditRecorder writes tamper-evident audit rows BEFORE dispatching transfer side effects.
type AuditRecorder interface {
	RecordTransferAudit(ctx context.Context, ev TransferAuditEvent) error
}

// LeaseGranter abstracts cloud bot lease inspection and monotonic takeover (`fence + 1`).
// Satisfied directly by *lease.Manager.
type LeaseGranter interface {
	Current(ctx context.Context, botID string) (lease.Lease, bool, error)
	Pin(ctx context.Context, botID, deviceID string, opts ...lease.GrantOptions) (lease.GrantResult, error)
}

// DeviceLivenessChecker optionally overrides DB `last_seen_at` liveness checks
// (for example via active tunnel presence or deterministic tests).
type DeviceLivenessChecker interface {
	IsDeviceOnline(ctx context.Context, device xferstore.DeviceInfo) bool
}

// ExportedSnapshot carries the source device's exported park snapshot and manifest bytes.
type ExportedSnapshot struct {
	BundleBytes       []byte
	ManifestBytes     []byte
	PromptPackSHA     string
	KVSnapshotVersion int64
	AttachmentCount   int
	AttachmentBytes   int64
	WorkspaceBytes    int64
	CopiedItems       []string
}

// DeviceTransport drives source-device park/export, target-device resume, source close,
// and source cancel-resume across host and companion nodes.
type DeviceTransport interface {
	ParkAndExport(ctx context.Context, sourceDeviceID string, tx xferstore.RunTransfer, includeWorkspace, includeKV bool) (ExportedSnapshot, error)
	ResumeOnTarget(ctx context.Context, targetDeviceID string, tx xferstore.RunTransfer, bundleBytes, manifestBytes []byte, envelopeText string) error
	CloseSource(ctx context.Context, sourceDeviceID, runID, targetDeviceID string, toFence int64) error
	ResumeSourceAfterCancel(ctx context.Context, sourceDeviceID, runID string) error
}

// Config configures the bidirectional task transfer Service.
type Config struct {
	Store           *xferstore.Store
	Blobs           ports.Blobs
	Bus             ports.Bus
	Leases          LeaseGranter
	Transport       DeviceTransport
	Attachments     collab.AttachmentStore
	Auditor         AuditRecorder
	Liveness        DeviceLivenessChecker
	Clock           ports.Clock
	Telemetry       *telemetry.Providers
	Logger          *slog.Logger
	MaxBundleBytes  int64
	DeviceOnlineTTL time.Duration
	// AfterParkedHook is an optional test/orchestration hook invoked immediately
	// after TransitionParked and BEFORE TransitionGranted so callers can observe
	// or cancel a transfer while shipping (before lease grant).
	AfterParkedHook func(ctx context.Context, tx xferstore.RunTransfer)
}

// Service orchestrates voluntary host <-> companion task transfers (D-080 / F35).
type Service struct {
	store           *xferstore.Store
	blobs           ports.Blobs
	bus             ports.Bus
	leases          LeaseGranter
	transport       DeviceTransport
	attachments     collab.AttachmentStore
	auditor         AuditRecorder
	liveness        DeviceLivenessChecker
	clock           ports.Clock
	instruments     *telemetry.Instruments
	tracer          trace.Tracer
	logger          *slog.Logger
	maxBundleBytes  int64
	deviceOnlineTTL time.Duration
	afterParkedHook func(ctx context.Context, tx xferstore.RunTransfer)
}

// NewService constructs a Service from cfg.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: transfers store is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	maxBytes := cfg.MaxBundleBytes
	if maxBytes <= 0 {
		maxBytes = MaxBundleBytesFromEnv()
	}
	ttl := cfg.DeviceOnlineTTL
	if ttl <= 0 {
		ttl = DefaultDeviceOnlineTTL
	}

	var (
		inst   *telemetry.Instruments
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		inst = cfg.Telemetry.Instruments
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.transfer")
		}
		logger = cfg.Telemetry.Logger
	}
	if inst == nil {
		var err error
		inst, err = telemetry.NewInstruments(noop.NewMeterProvider().Meter("hugo.transfer"))
		if err != nil {
			return nil, fmt.Errorf("transfer: init noop instruments: %w", err)
		}
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.transfer")
	}
	if cfg.Logger != nil {
		logger = cfg.Logger
	}
	if logger == nil {
		logger = slog.Default()
	}

	return &Service{
		store:           cfg.Store,
		blobs:           cfg.Blobs,
		bus:             cfg.Bus,
		leases:          cfg.Leases,
		transport:       cfg.Transport,
		attachments:     cfg.Attachments,
		auditor:         cfg.Auditor,
		liveness:        cfg.Liveness,
		clock:           clk,
		instruments:     inst,
		tracer:          tracer,
		logger:          logger,
		maxBundleBytes:  maxBytes,
		deviceOnlineTTL: ttl,
		afterParkedHook: cfg.AfterParkedHook,
	}, nil
}

// MaxBundleBytesFromEnv resolves HUGO_TRANSFER_MAX_BUNDLE_BYTES or DefaultMaxBundleBytes.
func MaxBundleBytesFromEnv() int64 {
	raw := strings.TrimSpace(os.Getenv(EnvMaxBundleBytes))
	if raw == "" {
		return DefaultMaxBundleBytes
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return DefaultMaxBundleBytes
	}
	return n
}

func (s *Service) now() time.Time {
	return s.clock.Now().UTC()
}

// CreateRunTransfer validates pre-conditions, writes the pre-dispatch audit row,
// creates `run_transfers(status=requested)`, and (when a DeviceTransport is wired)
// executes the full requested -> parked -> granted -> resumed state machine.
func (s *Service) CreateRunTransfer(ctx context.Context, runID string, in CreateTransferInput, actor Actor) (xferstore.RunTransfer, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return xferstore.RunTransfer{}, err
	}
	ctx = ports.WithAccount(ctx, acct)

	if err := validateCreateInput(in); err != nil {
		return xferstore.RunTransfer{}, err
	}
	actor = normalizeActor(actor)

	runInfo, err := s.store.ResolveRun(ctx, runID)
	if err != nil {
		return xferstore.RunTransfer{}, err
	}
	if isTerminalRunStatus(runInfo.Status) {
		return xferstore.RunTransfer{}, fmt.Errorf("%w: run %q status is %q", ErrRunNotTransferable, runInfo.ID, runInfo.Status)
	}

	openAppr, err := s.store.HasOpenApproval(ctx, runInfo.ID)
	if err != nil {
		return xferstore.RunTransfer{}, err
	}
	if openAppr {
		return xferstore.RunTransfer{}, ErrOpenApproval
	}

	if _, activeErr := s.store.GetActiveForRun(ctx, runInfo.ID); activeErr == nil {
		return xferstore.RunTransfer{}, xferstore.ErrTransferInFlight
	} else if !errors.Is(activeErr, ports.ErrNotFound) {
		return xferstore.RunTransfer{}, activeErr
	}

	sourceDev, targetDev, fromFence, err := s.resolveTransferEndpoints(ctx, runInfo, in.TargetPlacement, in.TargetDeviceID, in.SourceDeviceID)
	if err != nil {
		return xferstore.RunTransfer{}, err
	}

	// Write audit row strictly BEFORE creating transfer state or dispatching side effects.
	transferID := xferstore.NewULID(s.now())
	if s.auditor != nil {
		if auditErr := s.auditor.RecordTransferAudit(ctx, TransferAuditEvent{
			At:             s.now(),
			AccountID:      acct,
			ActorKind:      actor.Kind,
			ActorID:        actor.ID,
			Action:         "transfer.create",
			BotID:          runInfo.BotID,
			RunID:          runInfo.ID,
			TransferID:     transferID,
			SourceDeviceID: sourceDev.ID,
			TargetDeviceID: targetDev.ID,
			Mode:           in.Mode,
			Reason:         strings.TrimSpace(in.Reason),
		}); auditErr != nil {
			return xferstore.RunTransfer{}, fmt.Errorf("%w: %v", ErrAuditFailed, auditErr)
		}
	}

	startedAt := s.now()
	ctx, span := s.tracer.Start(ctx, "transfer.create",
		trace.WithAttributes(
			attribute.String("mode", in.Mode),
			attribute.String("target_placement", in.TargetPlacement),
		),
	)
	defer span.End()

	var batchPtr, reasonPtr *string
	if strings.TrimSpace(in.BatchID) != "" {
		v := strings.TrimSpace(in.BatchID)
		batchPtr = &v
	}
	if strings.TrimSpace(in.Reason) != "" {
		v := strings.TrimSpace(in.Reason)
		reasonPtr = &v
	}

	tx, err := s.store.Create(ctx, xferstore.RunTransfer{
		ID:              transferID,
		AccountID:       acct,
		BotID:           runInfo.BotID,
		RunID:           runInfo.ID,
		BatchID:         batchPtr,
		SourceDeviceID:  sourceDev.ID,
		TargetDeviceID:  targetDev.ID,
		Mode:            in.Mode,
		FromFence:       fromFence,
		Reason:          reasonPtr,
		RequestedByKind: actor.Kind,
		RequestedByID:   actor.ID,
	})
	if err != nil {
		return xferstore.RunTransfer{}, err
	}

	s.recordTransferEventMetric(ctx, tx.Mode, tx.Status)
	s.publishEvent(ctx, TopicTransferRequested, tx)

	// If no live DeviceTransport is wired (e.g. cloud async command queue mode), return 202 requested row.
	if s.transport == nil {
		if in.PinPlacement {
			_ = s.store.UpdateBotPlacement(ctx, runInfo.BotID, in.TargetPlacement)
		}
		return tx, nil
	}

	return s.executeTransfer(ctx, tx, sourceDev, targetDev, in, startedAt)
}

type parkedRun struct {
	tx          xferstore.RunTransfer
	exp         ExportedSnapshot
	snapSHA     string
	manifestSHA string
	totalBytes  int64
	startedAt   time.Time
	includeWS   bool
	includeKV   bool
	cancelled   bool
}

func (s *Service) executeTransfer(
	ctx context.Context,
	tx xferstore.RunTransfer,
	sourceDev, targetDev xferstore.DeviceInfo,
	in CreateTransferInput,
	startedAt time.Time,
) (xferstore.RunTransfer, error) {
	p, err := s.parkStage(ctx, tx, sourceDev, in, startedAt)
	if err != nil {
		return p.tx, err
	}
	if p.cancelled {
		return p.tx, nil
	}

	// Atomic commit point BEFORE lease handover: ClaimGrant transitions
	// parked -> granted (to_fence NULL) and loses cleanly to a concurrent
	// CancelTransfer without ever touching s.leases.Pin.
	claimed, err := s.store.ClaimGrant(ctx, p.tx.ID)
	if err != nil {
		if errors.Is(err, xferstore.ErrTransferCancelled) {
			return claimed, nil
		}
		return s.failAfterPark(ctx, p.tx, sourceDev.ID, FailureCodeLeaseGrantFailed, startedAt, err, false)
	}
	p.tx = claimed

	// Lease handover: require real Pin fence > FromFence on targetDev when Leases is wired.
	toFence, leaseMoved, pinErr := s.grantLease(ctx, p.tx.BotID, targetDev.ID, p.tx.FromFence)
	if pinErr != nil {
		return s.failAfterPark(ctx, p.tx, sourceDev.ID, FailureCodeLeaseGrantFailed, startedAt, pinErr, leaseMoved)
	}

	tx, err = s.store.RecordGrantFence(ctx, p.tx.ID, toFence)
	if err != nil {
		return s.failAfterPark(ctx, p.tx, sourceDev.ID, FailureCodeLeaseGrantFailed, startedAt, err, true)
	}
	p.tx = tx
	_ = s.store.UpdateRunFence(ctx, p.tx.RunID, toFence)
	if in.PinPlacement {
		_ = s.store.UpdateBotPlacement(ctx, p.tx.BotID, in.TargetPlacement)
	}
	s.recordTransferEventMetric(ctx, p.tx.Mode, p.tx.Status)

	return s.resumeStage(ctx, p, sourceDev, targetDev, toFence)
}

func (s *Service) parkStage(
	ctx context.Context,
	tx xferstore.RunTransfer,
	sourceDev xferstore.DeviceInfo,
	in CreateTransferInput,
	startedAt time.Time,
) (parkedRun, error) {
	// Step 1: Source finishes current tool call, parks, exports bundle & manifest.
	exp, err := s.transport.ParkAndExport(ctx, sourceDev.ID, tx, in.IncludeWorkspace, in.IncludeKV)
	if err != nil {
		failedTx, failErr := s.failTransfer(ctx, tx, FailureCodeSourceParkFailed, startedAt, err)
		return parkedRun{tx: failedTx, startedAt: startedAt}, failErr
	}

	totalBytes := int64(len(exp.BundleBytes)) + int64(len(exp.ManifestBytes)) + exp.AttachmentBytes + exp.WorkspaceBytes
	if totalBytes > s.maxBundleBytes {
		failedTx, _ := s.failAfterPark(ctx, tx, sourceDev.ID, FailureCodeBundleTooLarge, startedAt, ErrBundleTooLarge, false)
		return parkedRun{tx: failedTx, startedAt: startedAt}, fmt.Errorf("%w: bundle size %d exceeds limit %d", ErrBundleTooLarge, totalBytes, s.maxBundleBytes)
	}

	// Step 2: Upload content-addressed snapshot & manifest blobs via ports.Blobs.
	snapSHA, err := s.putBlobVerified(ctx, exp.BundleBytes, "application/json")
	if err != nil {
		failedTx, failErr := s.failAfterPark(ctx, tx, sourceDev.ID, FailureCodeSourceParkFailed, startedAt, err, false)
		return parkedRun{tx: failedTx, startedAt: startedAt}, failErr
	}
	var manifestSHA string
	if len(exp.ManifestBytes) > 0 {
		manifestSHA, err = s.putBlobVerified(ctx, exp.ManifestBytes, "application/json")
		if err != nil {
			failedTx, failErr := s.failAfterPark(ctx, tx, sourceDev.ID, FailureCodeSourceParkFailed, startedAt, err, false)
			return parkedRun{tx: failedTx, startedAt: startedAt}, failErr
		}
	}

	promptPackSHA := strings.TrimSpace(exp.PromptPackSHA)
	if promptPackSHA == "" {
		var parsed park.TransferBundle
		if json.Unmarshal(exp.BundleBytes, &parsed) == nil {
			promptPackSHA = parsed.PromptPackSHA
		}
	}

	parkedTx, err := s.store.TransitionParked(ctx, tx.ID, xferstore.ParkedUpdate{
		SnapshotSHA256:    snapSHA,
		ManifestSHA256:    manifestSHA,
		PromptPackSHA:     promptPackSHA,
		KVSnapshotVersion: exp.KVSnapshotVersion,
		AttachmentCount:   exp.AttachmentCount,
		BytesTotal:        totalBytes,
		BytesMoved:        int64(len(exp.BundleBytes)) + int64(len(exp.ManifestBytes)),
	})
	if err != nil {
		// If cancelled concurrently before TransitionParked completed, return the cancelled row cleanly.
		if cur, getErr := s.store.Get(ctx, tx.ID); getErr == nil && cur.Status == xferstore.StatusCancelled {
			return parkedRun{tx: cur, startedAt: startedAt, cancelled: true}, nil
		}
		failedTx, failErr := s.failAfterPark(ctx, tx, sourceDev.ID, FailureCodeSourceParkFailed, startedAt, err, false)
		return parkedRun{tx: failedTx, startedAt: startedAt}, failErr
	}
	s.recordTransferEventMetric(ctx, parkedTx.Mode, parkedTx.Status)

	if s.afterParkedHook != nil {
		s.afterParkedHook(ctx, parkedTx)
	}

	return parkedRun{
		tx:          parkedTx,
		exp:         exp,
		snapSHA:     snapSHA,
		manifestSHA: manifestSHA,
		totalBytes:  totalBytes,
		startedAt:   startedAt,
		includeWS:   in.IncludeWorkspace,
		includeKV:   in.IncludeKV,
	}, nil
}

// grantLease pins the bot lease to targetDev and validates that the returned
// lease holder is targetDev with a strictly higher fence than fromFence.
// leaseMoved reports whether targetDev now holds the bot lease.
func (s *Service) grantLease(ctx context.Context, botID, targetDeviceID string, fromFence int64) (toFence int64, leaseMoved bool, err error) {
	if s.leases == nil {
		// Local-only unit tests without a lease manager advance fence locally.
		return fromFence + 1, true, nil
	}
	grantRes, pinErr := s.leases.Pin(ctx, botID, targetDeviceID)
	if pinErr != nil {
		return 0, false, pinErr
	}
	if grantRes.Lease.DeviceID != targetDeviceID {
		return 0, false, fmt.Errorf("transfer: lease pin holder mismatch: got %q, want %q", grantRes.Lease.DeviceID, targetDeviceID)
	}
	if grantRes.Lease.Fence <= fromFence {
		return 0, true, fmt.Errorf("transfer: lease pin fence %d did not advance past %d", grantRes.Lease.Fence, fromFence)
	}
	return grantRes.Lease.Fence, true, nil
}

func (s *Service) resumeStage(
	ctx context.Context,
	p parkedRun,
	sourceDev, targetDev xferstore.DeviceInfo,
	toFence int64,
) (xferstore.RunTransfer, error) {
	// Step 4: Target downloads and SHA-256 verifies snapshot & manifest blobs, restores
	// with pinned prompt_pack_sha & pinned models, injects locked envelope.transfer, and resumes.
	bundleBytes, err := s.getBlobVerified(ctx, p.snapSHA, p.exp.BundleBytes)
	if err != nil {
		return s.failAfterPark(ctx, p.tx, sourceDev.ID, FailureCodeSnapshotCorrupt, p.startedAt, err, true)
	}
	var manifestBytes []byte
	if p.manifestSHA != "" {
		manifestBytes, err = s.getBlobVerified(ctx, p.manifestSHA, p.exp.ManifestBytes)
		if err != nil {
			return s.failAfterPark(ctx, p.tx, sourceDev.ID, FailureCodeSnapshotCorrupt, p.startedAt, err, true)
		}
	}

	copied := p.exp.CopiedItems
	if len(copied) == 0 {
		copied = []string{"park_snapshot", "prompt_pack", "pinned_models"}
		if p.exp.AttachmentCount > 0 {
			copied = append(copied, fmt.Sprintf("attachments(%d)", p.exp.AttachmentCount))
		}
		if p.includeWS {
			copied = append(copied, "workspace_manifest")
		}
		if p.includeKV {
			copied = append(copied, fmt.Sprintf("kv_snapshot(v%d)", p.exp.KVSnapshotVersion))
		}
	}
	envText := RenderTransferEnvelope(EnvelopeInput{
		FromDevice: firstNonEmpty(sourceDev.Name, sourceDev.ID),
		ToDevice:   firstNonEmpty(targetDev.Name, targetDev.ID),
		AtLocal:    s.now().Format(time.RFC3339),
		Copied:     copied,
		NotMoved:   park.DefaultNotMoved,
	})

	if resumeErr := s.transport.ResumeOnTarget(ctx, targetDev.ID, p.tx, bundleBytes, manifestBytes, envText); resumeErr != nil {
		code := FailureCodeTargetResumeFailed
		switch {
		case errors.Is(resumeErr, park.ErrPinnedModelUnavailable):
			code = FailureCodePinnedModelUnavailable
		case errors.Is(resumeErr, park.ErrPromptPackMismatch):
			code = FailureCodePromptPackMismatch
		}
		// Lease has already moved to targetDev: never resume source copy.
		return s.failAfterPark(ctx, p.tx, sourceDev.ID, code, p.startedAt, resumeErr, true)
	}

	// Close source copy so the prior holder never executes the transferred run again.
	if closeErr := s.transport.CloseSource(ctx, sourceDev.ID, p.tx.RunID, targetDev.ID, toFence); closeErr != nil {
		s.logger.WarnContext(ctx, "transfer.source_close_failed",
			slog.String("transfer_id", p.tx.ID),
			slog.String("source_device_id", sourceDev.ID),
			slog.String("error", closeErr.Error()),
		)
	}

	resumedTx, err := s.store.TransitionResumed(ctx, p.tx.ID, p.totalBytes)
	if err != nil {
		return p.tx, err
	}

	s.recordTransferEventMetric(ctx, resumedTx.Mode, resumedTx.Status)
	s.recordTransferDuration(ctx, resumedTx.Mode, s.now().Sub(p.startedAt))
	s.publishEvent(ctx, TopicTransferCompleted, resumedTx)
	return resumedTx, nil
}

// CancelTransfer cancels an in-flight transfer strictly before lease grant (`requested` or `parked`),
// resumes the source run in place, and emits `run.transfer.failed`.
// Returns xferstore.ErrCannotCancel (409) once `granted` or terminal.
func (s *Service) CancelTransfer(ctx context.Context, transferID string, actor Actor) (xferstore.RunTransfer, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return xferstore.RunTransfer{}, err
	}
	ctx = ports.WithAccount(ctx, acct)
	actor = normalizeActor(actor)

	existing, err := s.store.Get(ctx, transferID)
	if err != nil {
		return xferstore.RunTransfer{}, err
	}

	if s.auditor != nil {
		if auditErr := s.auditor.RecordTransferAudit(ctx, TransferAuditEvent{
			At:             s.now(),
			AccountID:      acct,
			ActorKind:      actor.Kind,
			ActorID:        actor.ID,
			Action:         "transfer.cancel",
			BotID:          existing.BotID,
			RunID:          existing.RunID,
			TransferID:     existing.ID,
			SourceDeviceID: existing.SourceDeviceID,
			TargetDeviceID: existing.TargetDeviceID,
			Mode:           existing.Mode,
		}); auditErr != nil {
			return xferstore.RunTransfer{}, fmt.Errorf("%w: %v", ErrAuditFailed, auditErr)
		}
	}

	cancelled, err := s.store.TransitionCancelled(ctx, existing.ID)
	if err != nil {
		return xferstore.RunTransfer{}, err
	}

	if s.transport != nil {
		if err := s.transport.ResumeSourceAfterCancel(ctx, cancelled.SourceDeviceID, cancelled.RunID); err != nil {
			s.logger.WarnContext(ctx, "transfer.cancel_source_resume_failed",
				slog.String("transfer_id", cancelled.ID),
				slog.String("source_device_id", cancelled.SourceDeviceID),
				slog.String("error", err.Error()),
			)
		}
	}

	s.recordTransferEventMetric(ctx, cancelled.Mode, cancelled.Status)
	s.recordTransferDuration(ctx, cancelled.Mode, s.now().Sub(cancelled.CreatedAt))
	s.publishEvent(ctx, TopicTransferFailed, cancelled)
	return cancelled, nil
}

// TransferBotTasks transfers every active or parked run of botID to the requested target
// in one two-phase batch (park all runs -> ClaimGrant all -> Pin bot lease ONCE -> resume all)
// and optionally pins bot placement.
func (s *Service) TransferBotTasks(ctx context.Context, botID string, in BatchTransferInput, actor Actor) (BatchTransferResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return BatchTransferResult{}, err
	}
	ctx = ports.WithAccount(ctx, acct)

	if err := validateCreateInput(CreateTransferInput{
		TargetPlacement: in.TargetPlacement,
		TargetDeviceID:  in.TargetDeviceID,
		Mode:            in.Mode,
	}); err != nil {
		return BatchTransferResult{}, err
	}
	actor = normalizeActor(actor)

	runs, err := s.store.ListActiveBotRuns(ctx, botID)
	if err != nil {
		return BatchTransferResult{}, err
	}

	// Verify target device is online even if there are 0 active runs so offline targets always return 409.
	targetDev, err := s.resolveTargetDevice(ctx, in.TargetPlacement, in.TargetDeviceID)
	if err != nil {
		return BatchTransferResult{}, err
	}

	var (
		sourceDev      xferstore.DeviceInfo
		batchFromFence int64
	)
	if len(runs) > 0 {
		var epErr error
		sourceDev, targetDev, batchFromFence, epErr = s.resolveTransferEndpoints(ctx, runs[0], in.TargetPlacement, targetDev.ID, "")
		if epErr != nil {
			return BatchTransferResult{}, epErr
		}
		for _, r := range runs {
			if r.Fence > batchFromFence {
				batchFromFence = r.Fence
			}
			openAppr, apprErr := s.store.HasOpenApproval(ctx, r.ID)
			if apprErr != nil {
				return BatchTransferResult{}, apprErr
			}
			if openAppr {
				return BatchTransferResult{}, ErrOpenApproval
			}
			if _, activeErr := s.store.GetActiveForRun(ctx, r.ID); activeErr == nil {
				return BatchTransferResult{}, xferstore.ErrTransferInFlight
			} else if !errors.Is(activeErr, ports.ErrNotFound) {
				return BatchTransferResult{}, activeErr
			}
		}
	}

	batchID := xferstore.NewULID(s.now())
	if s.auditor != nil {
		if auditErr := s.auditor.RecordTransferAudit(ctx, TransferAuditEvent{
			At:             s.now(),
			AccountID:      acct,
			ActorKind:      actor.Kind,
			ActorID:        actor.ID,
			Action:         "transfer.bot_batch",
			BotID:          botID,
			TransferID:     batchID,
			SourceDeviceID: sourceDev.ID,
			TargetDeviceID: targetDev.ID,
			Mode:           in.Mode,
			Reason:         strings.TrimSpace(in.Reason),
		}); auditErr != nil {
			return BatchTransferResult{}, fmt.Errorf("%w: %v", ErrAuditFailed, auditErr)
		}
	}

	if len(runs) == 0 {
		if in.PinPlacement {
			if err := s.store.UpdateBotPlacement(ctx, botID, in.TargetPlacement); err != nil {
				return BatchTransferResult{BatchID: batchID, BotID: botID, Items: []xferstore.RunTransfer{}}, err
			}
		}
		return BatchTransferResult{BatchID: batchID, BotID: botID, Items: []xferstore.RunTransfer{}}, nil
	}

	var reasonPtr *string
	if r := strings.TrimSpace(in.Reason); r != "" {
		reasonPtr = &r
	}
	batchIDCopy := batchID
	startedAt := s.now()

	// Async cloud mode (no live DeviceTransport): create requested rows and return.
	if s.transport == nil {
		items := make([]xferstore.RunTransfer, 0, len(runs))
		for _, r := range runs {
			tx, txErr := s.store.Create(ctx, xferstore.RunTransfer{
				ID:              xferstore.NewULID(s.now()),
				AccountID:       acct,
				BotID:           botID,
				RunID:           r.ID,
				BatchID:         &batchIDCopy,
				SourceDeviceID:  sourceDev.ID,
				TargetDeviceID:  targetDev.ID,
				Mode:            in.Mode,
				FromFence:       batchFromFence,
				Reason:          reasonPtr,
				RequestedByKind: actor.Kind,
				RequestedByID:   actor.ID,
			})
			if txErr != nil {
				return BatchTransferResult{BatchID: batchID, BotID: botID, Items: items}, txErr
			}
			s.recordTransferEventMetric(ctx, tx.Mode, tx.Status)
			s.publishEvent(ctx, TopicTransferRequested, tx)
			items = append(items, tx)
		}
		if in.PinPlacement {
			if err := s.store.UpdateBotPlacement(ctx, botID, in.TargetPlacement); err != nil {
				return BatchTransferResult{BatchID: batchID, BotID: botID, Items: items}, err
			}
		}
		return BatchTransferResult{BatchID: batchID, BotID: botID, Items: items}, nil
	}

	// Phase 1: Create + park/export every run on sourceDev before touching the bot lease.
	createIn := CreateTransferInput{
		TargetPlacement:  in.TargetPlacement,
		TargetDeviceID:   targetDev.ID,
		SourceDeviceID:   sourceDev.ID,
		Mode:             in.Mode,
		Reason:           in.Reason,
		IncludeWorkspace: true,
		IncludeKV:        true,
		PinPlacement:     in.PinPlacement,
		BatchID:          batchID,
	}
	parked := make([]parkedRun, 0, len(runs))
	items := make([]xferstore.RunTransfer, 0, len(runs))
	for _, r := range runs {
		tx, txErr := s.store.Create(ctx, xferstore.RunTransfer{
			ID:              xferstore.NewULID(s.now()),
			AccountID:       acct,
			BotID:           botID,
			RunID:           r.ID,
			BatchID:         &batchIDCopy,
			SourceDeviceID:  sourceDev.ID,
			TargetDeviceID:  targetDev.ID,
			Mode:            in.Mode,
			FromFence:       batchFromFence,
			Reason:          reasonPtr,
			RequestedByKind: actor.Kind,
			RequestedByID:   actor.ID,
		})
		if txErr != nil {
			for _, prev := range parked {
				failed, _ := s.failAfterPark(ctx, prev.tx, sourceDev.ID, FailureCodeSourceParkFailed, prev.startedAt, txErr, false)
				items = append(items, failed)
			}
			return BatchTransferResult{BatchID: batchID, BotID: botID, Items: items}, txErr
		}
		s.recordTransferEventMetric(ctx, tx.Mode, tx.Status)
		s.publishEvent(ctx, TopicTransferRequested, tx)

		p, parkErr := s.parkStage(ctx, tx, sourceDev, createIn, startedAt)
		if parkErr != nil {
			items = append(items, p.tx)
			for _, prev := range parked {
				failed, _ := s.failAfterPark(ctx, prev.tx, sourceDev.ID, FailureCodeSourceParkFailed, prev.startedAt, parkErr, false)
				items = append(items, failed)
			}
			return BatchTransferResult{BatchID: batchID, BotID: botID, Items: items}, parkErr
		}
		if p.cancelled {
			items = append(items, p.tx)
			continue
		}
		parked = append(parked, p)
	}

	// Phase 2a: Atomically claim grant for every parked row before calling Pin.
	claimed := make([]parkedRun, 0, len(parked))
	for i, p := range parked {
		row, claimErr := s.store.ClaimGrant(ctx, p.tx.ID)
		if claimErr != nil {
			if errors.Is(claimErr, xferstore.ErrTransferCancelled) {
				items = append(items, row)
				continue
			}
			failed, _ := s.failAfterPark(ctx, p.tx, sourceDev.ID, FailureCodeLeaseGrantFailed, p.startedAt, claimErr, false)
			items = append(items, failed)
			for _, prev := range claimed {
				f, _ := s.failAfterPark(ctx, prev.tx, sourceDev.ID, FailureCodeLeaseGrantFailed, prev.startedAt, claimErr, false)
				items = append(items, f)
			}
			for _, rem := range parked[i+1:] {
				f, _ := s.failAfterPark(ctx, rem.tx, sourceDev.ID, FailureCodeLeaseGrantFailed, rem.startedAt, claimErr, false)
				items = append(items, f)
			}
			return BatchTransferResult{BatchID: batchID, BotID: botID, Items: items}, claimErr
		}
		p.tx = row
		claimed = append(claimed, p)
	}

	if len(claimed) == 0 {
		return BatchTransferResult{BatchID: batchID, BotID: botID, Items: items}, nil
	}

	// Phase 2b: Pin bot lease ONCE for the whole batch.
	toFence, leaseMoved, pinErr := s.grantLease(ctx, botID, targetDev.ID, batchFromFence)
	if pinErr != nil {
		for _, p := range claimed {
			failed, _ := s.failAfterPark(ctx, p.tx, sourceDev.ID, FailureCodeLeaseGrantFailed, p.startedAt, pinErr, leaseMoved)
			items = append(items, failed)
		}
		return BatchTransferResult{BatchID: batchID, BotID: botID, Items: items}, pinErr
	}

	if in.PinPlacement {
		if err := s.store.UpdateBotPlacement(ctx, botID, in.TargetPlacement); err != nil {
			s.logger.WarnContext(ctx, "transfer.batch_pin_placement_failed",
				slog.String("bot_id", botID),
				slog.String("error", err.Error()),
			)
		}
	}

	// Phase 2c: Record the shared fence and resume every claimed run on targetDev.
	var firstErr error
	for _, p := range claimed {
		row, recErr := s.store.RecordGrantFence(ctx, p.tx.ID, toFence)
		if recErr != nil {
			failed, _ := s.failAfterPark(ctx, p.tx, sourceDev.ID, FailureCodeLeaseGrantFailed, p.startedAt, recErr, true)
			items = append(items, failed)
			if firstErr == nil {
				firstErr = recErr
			}
			continue
		}
		p.tx = row
		_ = s.store.UpdateRunFence(ctx, p.tx.RunID, toFence)
		s.recordTransferEventMetric(ctx, p.tx.Mode, p.tx.Status)

		resumed, resErr := s.resumeStage(ctx, p, sourceDev, targetDev, toFence)
		items = append(items, resumed)
		if resErr != nil && firstErr == nil {
			firstErr = resErr
		}
	}

	return BatchTransferResult{
		BatchID: batchID,
		BotID:   botID,
		Items:   items,
	}, firstErr
}

// Get returns a single transfer scoped to the caller's tenant.
func (s *Service) Get(ctx context.Context, transferID string) (xferstore.RunTransfer, error) {
	return s.store.Get(ctx, transferID)
}

// ListForRun lists transfer history for runID newest first.
func (s *Service) ListForRun(ctx context.Context, runID, cursor string, limit int) (xferstore.ListPage, error) {
	return s.store.ListForRun(ctx, runID, cursor, limit)
}

func (s *Service) failTransfer(ctx context.Context, tx xferstore.RunTransfer, code string, startedAt time.Time, cause error) (xferstore.RunTransfer, error) {
	failedTx, err := s.store.TransitionFailed(ctx, tx.ID, code)
	if err != nil {
		return tx, cause
	}
	s.recordTransferEventMetric(ctx, failedTx.Mode, failedTx.Status)
	s.recordTransferDuration(ctx, failedTx.Mode, s.now().Sub(startedAt))
	s.publishEvent(ctx, TopicTransferFailed, failedTx)
	return failedTx, cause
}

// failAfterPark transitions tx to failed and resumes the parked source run ONLY
// when the bot lease has NOT moved to the target device. Once Pin has moved the
// lease, the target owns the fence and source must never be resumed (D-080).
func (s *Service) failAfterPark(
	ctx context.Context,
	tx xferstore.RunTransfer,
	sourceDeviceID, code string,
	startedAt time.Time,
	cause error,
	leaseMoved bool,
) (xferstore.RunTransfer, error) {
	failedTx, err := s.store.TransitionFailed(ctx, tx.ID, code)
	if err != nil {
		failedTx = tx
	}
	if !leaseMoved && s.transport != nil {
		if resErr := s.transport.ResumeSourceAfterCancel(ctx, sourceDeviceID, tx.RunID); resErr != nil {
			s.logger.WarnContext(ctx, "transfer.fail_source_resume_failed",
				slog.String("transfer_id", tx.ID),
				slog.String("source_device_id", sourceDeviceID),
				slog.String("error", resErr.Error()),
			)
		}
	}
	if err == nil {
		s.recordTransferEventMetric(ctx, failedTx.Mode, failedTx.Status)
		s.recordTransferDuration(ctx, failedTx.Mode, s.now().Sub(startedAt))
		s.publishEvent(ctx, TopicTransferFailed, failedTx)
	}
	return failedTx, cause
}

func (s *Service) resolveTransferEndpoints(
	ctx context.Context,
	runInfo xferstore.RunInfo,
	targetPlacement, explicitTargetID, explicitSourceID string,
) (sourceDev xferstore.DeviceInfo, targetDev xferstore.DeviceInfo, fromFence int64, err error) {
	targetDev, err = s.resolveTargetDevice(ctx, targetPlacement, explicitTargetID)
	if err != nil {
		return xferstore.DeviceInfo{}, xferstore.DeviceInfo{}, 0, err
	}

	fromFence = runInfo.Fence
	if fromFence <= 0 {
		fromFence = 1
	}

	if srcID := strings.TrimSpace(explicitSourceID); srcID != "" {
		dev, devErr := s.store.ResolveDevice(ctx, srcID)
		if devErr != nil {
			return xferstore.DeviceInfo{}, xferstore.DeviceInfo{}, 0, devErr
		}
		sourceDev = dev
	}

	// Determine source device and current fence from active bot lease when available.
	if s.leases != nil {
		if curLease, ok, leaseErr := s.leases.Current(ctx, runInfo.BotID); leaseErr == nil && ok {
			if curLease.Fence > fromFence {
				fromFence = curLease.Fence
			}
			if sourceDev.ID == "" {
				if dev, devErr := s.store.ResolveDevice(ctx, curLease.DeviceID); devErr == nil {
					sourceDev = dev
				}
			}
		}
	}

	// Fallback: infer source device as the opposite placement device in the same tenant.
	if sourceDev.ID == "" {
		devices, listErr := s.store.ListAccountDevices(ctx)
		if listErr != nil {
			return xferstore.DeviceInfo{}, xferstore.DeviceInfo{}, 0, listErr
		}
		for _, d := range devices {
			if d.ID == targetDev.ID {
				continue
			}
			if targetPlacement == xferstore.PlacementCompanion && d.IsHost() {
				sourceDev = d
				break
			}
			if targetPlacement == xferstore.PlacementHost && d.IsCompanion() {
				sourceDev = d
				break
			}
		}
		if sourceDev.ID == "" {
			for _, d := range devices {
				if d.ID != targetDev.ID {
					sourceDev = d
					break
				}
			}
		}
	}

	if sourceDev.ID == "" {
		return xferstore.DeviceInfo{}, xferstore.DeviceInfo{}, 0, fmt.Errorf("%w: no source device found for bot %q", ports.ErrConflict, runInfo.BotID)
	}
	if sourceDev.ID == targetDev.ID {
		return xferstore.DeviceInfo{}, xferstore.DeviceInfo{}, 0, ErrAlreadyOnTarget
	}
	return sourceDev, targetDev, fromFence, nil
}

func (s *Service) resolveTargetDevice(ctx context.Context, targetPlacement, explicitTargetID string) (xferstore.DeviceInfo, error) {
	if id := strings.TrimSpace(explicitTargetID); id != "" {
		dev, err := s.store.ResolveDevice(ctx, id)
		if err != nil {
			return xferstore.DeviceInfo{}, err
		}
		if !s.isDeviceOnline(ctx, dev) {
			return xferstore.DeviceInfo{}, fmt.Errorf("%w: device %q is offline or revoked", ErrTargetOffline, dev.ID)
		}
		return dev, nil
	}

	devices, err := s.store.ListAccountDevices(ctx)
	if err != nil {
		return xferstore.DeviceInfo{}, err
	}
	var matchedOffline bool
	for _, d := range devices {
		matches := (targetPlacement == xferstore.PlacementCompanion && d.IsCompanion()) ||
			(targetPlacement == xferstore.PlacementHost && d.IsHost())
		if !matches {
			continue
		}
		if s.isDeviceOnline(ctx, d) {
			return d, nil
		}
		matchedOffline = true
	}
	if matchedOffline {
		return xferstore.DeviceInfo{}, fmt.Errorf("%w: no online %s device", ErrTargetOffline, targetPlacement)
	}
	return xferstore.DeviceInfo{}, fmt.Errorf("%w: no %s device registered", ErrTargetOffline, targetPlacement)
}

func (s *Service) isDeviceOnline(ctx context.Context, dev xferstore.DeviceInfo) bool {
	if dev.RevokedAt != nil {
		return false
	}
	if s.liveness != nil {
		return s.liveness.IsDeviceOnline(ctx, dev)
	}
	return dev.IsOnline(s.now(), s.deviceOnlineTTL)
}

func (s *Service) putBlobVerified(ctx context.Context, data []byte, contentType string) (string, error) {
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	if s.blobs == nil {
		return hexSum, nil
	}
	meta, err := s.blobs.Put(ctx, bytes.NewReader(data), contentType)
	if err != nil {
		return "", fmt.Errorf("transfer: put blob: %w", err)
	}
	if strings.ToLower(strings.TrimSpace(meta.SHA256)) != hexSum {
		return "", fmt.Errorf("transfer: put blob digest mismatch: got %s want %s", meta.SHA256, hexSum)
	}
	return hexSum, nil
}

func (s *Service) getBlobVerified(ctx context.Context, expectedSHA string, fallback []byte) ([]byte, error) {
	if s.blobs == nil {
		sum := sha256.Sum256(fallback)
		if hex.EncodeToString(sum[:]) != strings.ToLower(expectedSHA) {
			return nil, fmt.Errorf("transfer: snapshot sha256 mismatch")
		}
		return fallback, nil
	}
	rc, _, err := s.blobs.Get(ctx, expectedSHA)
	if err != nil {
		return nil, fmt.Errorf("transfer: fetch blob %s: %w", expectedSHA, err)
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, fmt.Errorf("transfer: read blob %s: %w", expectedSHA, err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != strings.ToLower(expectedSHA) {
		return nil, fmt.Errorf("transfer: blob %s integrity check failed", expectedSHA)
	}
	return data, nil
}

func (s *Service) recordTransferEventMetric(ctx context.Context, mode, status string) {
	if s.instruments == nil {
		return
	}
	s.instruments.TransferEvents.Add(ctx, 1,
		attribute.String("mode", mode),
		attribute.String("status", status),
	)
}

func (s *Service) recordTransferDuration(ctx context.Context, mode string, d time.Duration) {
	if s.instruments == nil {
		return
	}
	sec := d.Seconds()
	if sec < 0 {
		sec = 0
	}
	s.instruments.TransferDuration.Record(ctx, sec,
		attribute.String("mode", mode),
	)
}

func validateCreateInput(in CreateTransferInput) error {
	if !xferstore.ValidMode(in.Mode) {
		return &ValidationError{
			Pointer: "/mode",
			Message: fmt.Sprintf("mode must be checkpoint or live, got %q", in.Mode),
		}
	}
	if !xferstore.ValidPlacement(in.TargetPlacement) {
		return &ValidationError{
			Pointer: "/target_placement",
			Message: fmt.Sprintf("target_placement must be host or companion, got %q", in.TargetPlacement),
		}
	}
	return nil
}

func isTerminalRunStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "done", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}

func normalizeActor(a Actor) Actor {
	kind := strings.TrimSpace(a.Kind)
	if kind != xferstore.ActorUser && kind != xferstore.ActorBot && kind != xferstore.ActorSystem {
		kind = xferstore.ActorUser
	}
	id := strings.TrimSpace(a.ID)
	if id == "" {
		id = "unknown"
	}
	return Actor{Kind: kind, ID: id}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

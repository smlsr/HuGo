package placement

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	routinescloud "github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	routinesstore "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// RunStatusInterrupted is the canonical terminal status for runs cut off
	// under a stale lease fence during failover.
	RunStatusInterrupted = "interrupted"

	// ApprovalKindRerun is the approval card kind posted when an interrupted
	// run is not eligible for automatic retry (non-routine runs and routines
	// not marked retry: safe).
	ApprovalKindRerun = "rerun"

	// RetryPolicySafe marks a routine as idempotent and safe to automatically
	// rerun from the start when interrupted by failover (DESIGN.md §9).
	RetryPolicySafe = "safe"

	// ReasonStaleFence records why a run was interrupted on failover.
	ReasonStaleFence = "stale_fence"

	// CommandTypeRoutineFire is the cloud-to-bot command type enqueued to
	// automatically rerun an interrupted retry: safe routine.
	CommandTypeRoutineFire = routinescloud.CommandTypeRoutineFire
)

// InterruptedAction classifies the follow-up action taken for an interrupted run.
type InterruptedAction string

const (
	// ActionAutoRerun indicates an interrupted routine run with retry: safe was
	// automatically claimed and enqueued for rerun on the new lease holder.
	ActionAutoRerun InterruptedAction = "auto_rerun"

	// ActionRerunCardPosted indicates an approval rerun card was created so a
	// person can explicitly choose whether to rerun the interrupted run.
	ActionRerunCardPosted InterruptedAction = "rerun_card_posted"

	// ActionBlockedNoKey indicates failover could not auto-rerun a routine on
	// the companion because an own-key provider key is missing from escrow
	// (no_key_on_companion; model was not switched).
	ActionBlockedNoKey InterruptedAction = CodeNoKeyOnCompanion

	// ActionSkippedNotStale indicates the run already belongs to the current or
	// newer lease fence or finished in another terminal state.
	ActionSkippedNotStale InterruptedAction = "skipped_not_stale"
)

// InterruptedConfig configures an InterruptedHandler.
type InterruptedConfig struct {
	// Bots optionally loads the bot record for failover key-escrow validation.
	Bots ports.BotRepo[botsstore.Bot]

	// Runs is the required tenant-scoped runs repository.
	Runs ports.RunRepo[botsstore.Run]

	// Routines optionally resolves routine metadata (retry: safe) for
	// interrupted routine runs.
	Routines ports.RoutineRepo[routinesstore.Routine]

	// RoutineRuns optionally resolves routine_runs rows by run_id and persists
	// rerun records.
	RoutineRuns ports.RoutineRunRepo[routinesstore.RoutineRun]

	// FireClaimer optionally claims rerun fire_ids atomically (at-most-once
	// rerun across concurrent failover and stale-fence events).
	FireClaimer ports.FireClaimer[routinesstore.RoutineRun]

	// Approvals is the required tenant-scoped approvals repository used to post
	// rerun approval cards.
	Approvals ports.ApprovalRepo[approvalsstore.Approval]

	// Leases optionally reads the bot's current lease holder/fence when not
	// explicitly provided on an event.
	Leases ports.BotLeaseRepo[devicesstore.BotLease]

	// Commands optionally enqueues routine.fire commands for retry: safe reruns.
	Commands ports.Commands

	// Escrow optionally verifies companion provider key escrow before
	// auto-rerunning on a companion (HA-PLACEMENT AC-2).
	Escrow *EscrowService

	// Bus optionally publishes run.interrupted, approval.requested, and
	// routine.fired EventEnvelopes after commit.
	Bus ports.Bus

	// Tx optionally wraps state updates atomically.
	Tx ports.Tx

	// Clock controls timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Telemetry supplies OTel tracer and logger.
	Telemetry *telemetry.Providers

	// Tracer optionally overrides Telemetry.TracerProvider.
	Tracer trace.Tracer

	// Logger optionally overrides Telemetry.Logger.
	Logger *slog.Logger
}

// FailoverInterruptRequest triggers interrupted-run reconciliation for a bot
// after its writer lease moves to NewDeviceID at NewFence.
type FailoverInterruptRequest struct {
	BotID       string
	NewDeviceID string
	NewFence    int64
	Reason      string
}

// InterruptedRunOutcome reports what happened to one stale-fence run.
type InterruptedRunOutcome struct {
	RunID               string
	BotID               string
	ConversationID      string
	Origin              string
	PreviousStatus      string
	Status              string
	StaleFence          int64
	CurrentFence        int64
	Action              InterruptedAction
	RoutineID           string
	OriginalFireID      string
	RerunFireID         string
	RerunCommand        *ports.Command
	RerunCard           *approvalsstore.Approval
	DuplicateSuppressed bool
	KeyError            *NoKeyOnCompanionError
}

// FailoverOutcome reports the full result of CoordinateFailover (combining
// placement validation, lease takeover, interrupted-run handling, and companion
// key-escrow readiness).
type FailoverOutcome struct {
	Bot             botsstore.Bot
	Companion       CompanionTarget
	LeaseTransition lease.GrantResult
	InterruptedRuns []InterruptedRunOutcome
	KeyReadiness    *FailoverKeyReadiness
	KeyErrorCode    string
}

// InterruptedHandler transitions stale-fence runs to `interrupted`, auto-reruns
// routines marked `retry: safe`, and posts rerun approval cards for all other
// interrupted runs.
type InterruptedHandler struct {
	bots        ports.BotRepo[botsstore.Bot]
	runs        ports.RunRepo[botsstore.Run]
	routines    ports.RoutineRepo[routinesstore.Routine]
	routineRuns ports.RoutineRunRepo[routinesstore.RoutineRun]
	fireClaimer ports.FireClaimer[routinesstore.RoutineRun]
	approvals   ports.ApprovalRepo[approvalsstore.Approval]
	leases      ports.BotLeaseRepo[devicesstore.BotLease]
	commands    ports.Commands
	escrow      *EscrowService
	bus         ports.Bus
	tx          ports.Tx
	clock       ports.Clock
	tracer      trace.Tracer
	logger      *slog.Logger

	eventSeq atomic.Int64

	runLocksMu sync.Mutex
	runLocks   map[string]*sync.Mutex
}

// NewInterruptedHandler constructs a validated InterruptedHandler from cfg.
func NewInterruptedHandler(cfg InterruptedConfig) (*InterruptedHandler, error) {
	if cfg.Runs == nil {
		return nil, fmt.Errorf("placement: runs repo is required: %w", ports.ErrInvalidInput)
	}
	if cfg.Approvals == nil {
		return nil, fmt.Errorf("placement: approvals repo is required: %w", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &InterruptedHandler{
		bots:        cfg.Bots,
		runs:        cfg.Runs,
		routines:    cfg.Routines,
		routineRuns: cfg.RoutineRuns,
		fireClaimer: cfg.FireClaimer,
		approvals:   cfg.Approvals,
		leases:      cfg.Leases,
		commands:    cfg.Commands,
		escrow:      cfg.Escrow,
		bus:         cfg.Bus,
		tx:          cfg.Tx,
		clock:       clk,
		tracer:      resolveTracer(cfg.Tracer, cfg.Telemetry),
		logger:      resolveLogger(cfg.Logger, cfg.Telemetry),
		runLocks:    make(map[string]*sync.Mutex),
	}, nil
}

// HandleLeaseFailover scans all in-flight runs for req.BotID whose fence is
// strictly below req.NewFence, marks each run `interrupted`, emits
// `run.interrupted`, automatically reruns `retry: safe` routines on
// req.NewDeviceID, and posts rerun approval cards for all other interrupted
// runs.
func (h *InterruptedHandler) HandleLeaseFailover(ctx context.Context, req FailoverInterruptRequest) ([]InterruptedRunOutcome, error) {
	if h == nil {
		return nil, fmt.Errorf("placement: interrupted handler is nil: %w", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	botID := strings.TrimSpace(req.BotID)
	if botID == "" {
		return nil, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	if req.NewFence < 1 {
		return nil, fmt.Errorf("%w: new_fence must be >= 1", ports.ErrInvalidInput)
	}

	ctx, span := h.tracer.Start(ctx, "placement.handle_lease_failover",
		trace.WithAttributes(attribute.Int64("new_fence", req.NewFence)),
	)
	defer span.End()

	runs, err := h.listBotRuns(ctx, botID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_runs_failed")
		return nil, err
	}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = ReasonStaleFence
	}

	var outcomes []InterruptedRunOutcome
	for _, run := range runs {
		if run.Fence >= req.NewFence {
			continue
		}
		if !isInterruptibleStatus(run.Status) && run.Status != RunStatusInterrupted {
			continue
		}
		outcome, procErr := h.InterruptRun(ctx, run.ID, req.NewFence, strings.TrimSpace(req.NewDeviceID), reason)
		if procErr != nil {
			span.RecordError(procErr)
			span.SetStatus(codes.Error, "interrupt_run_failed")
			return outcomes, procErr
		}
		outcomes = append(outcomes, outcome)
	}

	span.SetStatus(codes.Ok, "failover_interrupted_processed")
	h.logOutcome(ctx, acct, botID, "", "failover_interrupted_processed")
	return outcomes, nil
}

// HandleStaleFenceEvent processes a stale-fence event (for example an event
// uploaded by a waking host with env.Fence < currentFence, or a cloud
// `run.interrupted` event emitted by SYNC-INGEST).
func (h *InterruptedHandler) HandleStaleFenceEvent(ctx context.Context, env gen.EventEnvelope) (InterruptedRunOutcome, error) {
	if h == nil {
		return InterruptedRunOutcome{}, fmt.Errorf("placement: interrupted handler is nil: %w", ports.ErrInvalidInput)
	}
	acct := strings.TrimSpace(env.AccountID)
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
		if acct != "" && acct != ctxAcct {
			return InterruptedRunOutcome{}, ports.ErrNotFound
		}
		acct = ctxAcct
	}
	if acct == "" {
		return InterruptedRunOutcome{}, ports.ErrMissingAccount
	}
	acctCtx := ports.WithAccount(ctx, acct)

	runID := strings.TrimSpace(env.RunID)
	if runID == "" && len(env.Data) > 0 {
		var meta struct {
			RunID string `json:"run_id"`
		}
		if json.Unmarshal(env.Data, &meta) == nil {
			runID = strings.TrimSpace(meta.RunID)
		}
	}
	if runID == "" {
		return InterruptedRunOutcome{}, fmt.Errorf("%w: stale fence event missing run_id", ports.ErrInvalidInput)
	}

	run, err := h.runs.Get(acctCtx, runID)
	if err != nil {
		return InterruptedRunOutcome{}, err
	}

	currentFence := env.Fence
	newDeviceID := ""
	if env.Type == string(gen.EventTypeRunInterrupted) && len(env.Data) > 0 {
		var ev gen.RunInterruptedEvent
		if json.Unmarshal(env.Data, &ev) == nil && ev.ExpectedFence != nil && *ev.ExpectedFence > currentFence {
			currentFence = *ev.ExpectedFence
		}
	}
	if h.leases != nil {
		if l, lErr := h.leases.Get(acctCtx, run.BotID); lErr == nil {
			if l.Fence > currentFence {
				currentFence = l.Fence
			}
			newDeviceID = strings.TrimSpace(l.DeviceID)
		}
	}
	if currentFence <= run.Fence {
		return InterruptedRunOutcome{
			RunID:          run.ID,
			BotID:          run.BotID,
			ConversationID: run.ConversationID,
			Origin:         run.Origin,
			PreviousStatus: run.Status,
			Status:         run.Status,
			StaleFence:     run.Fence,
			CurrentFence:   currentFence,
			Action:         ActionSkippedNotStale,
		}, nil
	}

	return h.InterruptRun(acctCtx, run.ID, currentFence, newDeviceID, ReasonStaleFence)
}

// InterruptRun transitions runID to status `interrupted` when its fence is
// strictly below currentFence, emits `run.interrupted` on ports.Bus, and
// executes the idempotent follow-up:
//   - If runID belongs to an enabled routine with `retry: safe`, claims a
//     deterministic rerun fire_id and enqueues `routine.fire` on newDeviceID
//     (checking companion provider key escrow first when configured).
//   - Otherwise, creates (idempotently) an open approval rerun card
//     (`kind = "rerun"`) and publishes `approval.requested` on ports.Bus.
func (h *InterruptedHandler) InterruptRun(ctx context.Context, runID string, currentFence int64, newDeviceID, reason string) (InterruptedRunOutcome, error) {
	if h == nil {
		return InterruptedRunOutcome{}, fmt.Errorf("placement: interrupted handler is nil: %w", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return InterruptedRunOutcome{}, err
	}
	rid := strings.TrimSpace(runID)
	if rid == "" {
		return InterruptedRunOutcome{}, fmt.Errorf("%w: run_id is required", ports.ErrInvalidInput)
	}
	if currentFence < 1 {
		return InterruptedRunOutcome{}, fmt.Errorf("%w: current_fence must be >= 1", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(reason) == "" {
		reason = ReasonStaleFence
	}

	ctx, span := h.tracer.Start(ctx, "placement.interrupt_run",
		trace.WithAttributes(attribute.Int64("current_fence", currentFence)),
	)
	defer span.End()

	mu := h.lockForRun(acct, rid)
	mu.Lock()
	defer mu.Unlock()

	run, err := h.runs.Get(ctx, rid)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "run_lookup_failed")
		return InterruptedRunOutcome{}, err
	}

	outcome := InterruptedRunOutcome{
		RunID:          run.ID,
		BotID:          run.BotID,
		ConversationID: run.ConversationID,
		Origin:         run.Origin,
		PreviousStatus: run.Status,
		Status:         run.Status,
		StaleFence:     run.Fence,
		CurrentFence:   currentFence,
	}

	// Never interrupt a run that belongs to the current or newer lease fence,
	// or a run that already completed in another terminal status.
	if run.Fence >= currentFence || (!isInterruptibleStatus(run.Status) && run.Status != RunStatusInterrupted) {
		outcome.Action = ActionSkippedNotStale
		span.SetStatus(codes.Ok, string(ActionSkippedNotStale))
		return outcome, nil
	}

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	wasAlreadyInterrupted := run.Status == RunStatusInterrupted
	if !wasAlreadyInterrupted {
		run.Status = RunStatusInterrupted
		if run.EndedAt == nil || run.EndedAt.IsZero() {
			endedAt := now
			run.EndedAt = &endedAt
		}
		if err := h.runInTx(ctx, func(txCtx context.Context) error {
			return h.runs.Put(txCtx, run)
		}); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "mark_interrupted_failed")
			return InterruptedRunOutcome{}, err
		}
		outcome.Status = RunStatusInterrupted
		if h.bus != nil {
			h.publishRunInterrupted(ctx, acct, run, currentFence, newDeviceID, reason, now)
		}
	}

	// Resolve whether this run belongs to a routine marked `retry: safe`.
	rtn, rtnRun, isRoutine := h.lookupRoutineForRun(ctx, run)
	if isRoutine {
		outcome.RoutineID = rtn.ID
		outcome.OriginalFireID = rtnRun.FireID
	}

	if isRoutine && isRetrySafe(rtn.Retry) && rtn.Enabled {
		// Before auto-rerunning on a companion device, check companion provider
		// key escrow so we never silently switch models (HA-PLACEMENT AC-2).
		if h.escrow != nil && h.bots != nil && newDeviceID != "" {
			if bot, bErr := h.bots.Get(ctx, run.BotID); bErr == nil {
				if _, keyErr := h.escrow.CheckFailoverKeys(ctx, bot, newDeviceID); keyErr != nil {
					var noKey *NoKeyOnCompanionError
					if errors.As(keyErr, &noKey) {
						outcome.Action = ActionBlockedNoKey
						outcome.KeyError = noKey
						span.RecordError(noKey)
						span.SetStatus(codes.Error, CodeNoKeyOnCompanion)
						h.logOutcome(ctx, acct, run.BotID, run.ID, CodeNoKeyOnCompanion)
						return outcome, nil
					}
					return outcome, keyErr
				}
			}
		}

		if err := h.dispatchSafeRoutineRerun(ctx, acct, run, rtn, rtnRun, currentFence, newDeviceID, now, &outcome); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "auto_rerun_failed")
			return outcome, err
		}
		span.SetStatus(codes.Ok, string(ActionAutoRerun))
		h.logOutcome(ctx, acct, run.BotID, run.ID, string(ActionAutoRerun))
		return outcome, nil
	}

	// Non-routine run OR routine without `retry: safe` -> post rerun approval card.
	if err := h.postRerunCard(ctx, acct, run, rtn, rtnRun, isRoutine, currentFence, newDeviceID, reason, now, &outcome); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "rerun_card_failed")
		return outcome, err
	}

	span.SetStatus(codes.Ok, string(ActionRerunCardPosted))
	h.logOutcome(ctx, acct, run.BotID, run.ID, string(ActionRerunCardPosted))
	return outcome, nil
}

// RunBusSubscriber subscribes to `run.interrupted` on ports.Bus and reconciles
// interrupted runs (auto-rerun for retry: safe routines, rerun approval card
// otherwise) until ctx is canceled.
func (h *InterruptedHandler) RunBusSubscriber(ctx context.Context) error {
	if h == nil || h.bus == nil {
		return nil
	}
	sub, err := h.bus.Subscribe(ctx, string(gen.EventTypeRunInterrupted))
	if err != nil {
		if errors.Is(err, errBusUnavailable) {
			return nil
		}
		return err
	}
	defer func() { _ = sub.Unsubscribe() }()
	ch := sub.Messages()
	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-ch:
			if !ok {
				return nil
			}
			var env gen.EventEnvelope
			if json.Unmarshal(msg.Payload, &env) != nil {
				continue
			}
			if strings.TrimSpace(env.AccountID) == "" {
				continue
			}
			_, _ = h.HandleStaleFenceEvent(ports.WithAccount(ctx, env.AccountID), env)
		}
	}
}

// CoordinateFailover executes a complete placement-aware companion failover:
//  1. Validates bot placement permits failover (`host_with_failover`, rejecting
//     `host`-only bots with ErrFailoverNotAllowed) and resolves its active
//     companion computer/device.
//  2. Moves the bot's writer lease to the companion via leaseMgr.FailoverIfExpired
//     (advancing fence -> fence+1 and enqueuing bot.activate).
//  3. Marks any stale-fence in-flight runs `interrupted`, auto-rerunning
//     `retry: safe` routines and posting rerun approval cards for all others.
//  4. Checks companion provider key escrow (`no_key_on_companion` without
//     silently switching models when own-key provider keys are not escrowed).
func CoordinateFailover(
	ctx context.Context,
	svc *Service,
	leaseMgr *lease.Manager,
	interrupted *InterruptedHandler,
	escrow *EscrowService,
	botID string,
) (FailoverOutcome, error) {
	if svc == nil || leaseMgr == nil {
		return FailoverOutcome{}, fmt.Errorf("placement: service and lease manager are required: %w", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return FailoverOutcome{}, err
	}

	bot, target, err := svc.ResolveFailoverTarget(ctx, botID)
	if err != nil {
		return FailoverOutcome{}, err
	}
	if strings.TrimSpace(target.DeviceID) == "" {
		return FailoverOutcome{}, ErrNoCompanionAvailable
	}

	grantRes, tookOver, err := leaseMgr.FailoverIfExpired(ctx, lease.FailoverCandidate{
		BotID:             bot.ID,
		CompanionDeviceID: target.DeviceID,
		ComputerID:        target.ComputerID,
	})
	if err != nil {
		return FailoverOutcome{}, err
	}
	if !tookOver {
		// If lease was not expired, check whether the companion already holds it.
		cur, active, curErr := leaseMgr.Current(ctx, bot.ID)
		if curErr != nil {
			return FailoverOutcome{}, curErr
		}
		if !active || cur.DeviceID != target.DeviceID {
			return FailoverOutcome{}, lease.ErrLeaseHeld
		}
		grantRes = lease.GrantResult{Lease: cur}
	}

	out := FailoverOutcome{
		Bot:             bot,
		Companion:       target,
		LeaseTransition: grantRes,
	}

	if interrupted != nil {
		intOutcomes, intErr := interrupted.HandleLeaseFailover(ctx, FailoverInterruptRequest{
			BotID:       bot.ID,
			NewDeviceID: grantRes.Lease.DeviceID,
			NewFence:    grantRes.Lease.Fence,
			Reason:      ReasonStaleFence,
		})
		if intErr != nil {
			return out, intErr
		}
		out.InterruptedRuns = intOutcomes
	}

	if escrow != nil {
		readiness, keyErr := escrow.CheckFailoverKeys(ctx, bot, target.DeviceID)
		out.KeyReadiness = &readiness
		if keyErr != nil {
			var noKey *NoKeyOnCompanionError
			if errors.As(keyErr, &noKey) {
				out.KeyErrorCode = noKey.Code
				svc.logOutcome(ctx, acct, bot.ID, "", CodeNoKeyOnCompanion)
				return out, noKey
			}
			return out, keyErr
		}
	}

	svc.logOutcome(ctx, acct, bot.ID, "", "failover_completed")
	return out, nil
}

// RerunFireID derives a deterministic 32-hex SHA-256 fire_id for an automatic
// failover rerun so duplicate triggers never dispatch a second rerun.
func RerunFireID(originalFireID, interruptedRunID string, newFence int64) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "rerun|%s|%s|%d", strings.TrimSpace(originalFireID), strings.TrimSpace(interruptedRunID), newFence)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// deterministicRerunCardID derives a deterministic 26-char Crockford Base32 ID
// for the rerun approval card of (accountID, runID) so retries are idempotent.
func deterministicRerunCardID(accountID, runID string) string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	sum := sha256.Sum256([]byte("hugo-rerun-card:v1\x00" + accountID + "\x00" + runID))
	var out [26]byte
	// First char <= '7' to keep ULID-compatible timestamp range.
	out[0] = alphabet[sum[0]&0x07]
	for i := 1; i < 26; i++ {
		out[i] = alphabet[sum[i]&0x1f]
	}
	return string(out[:])
}

func (h *InterruptedHandler) dispatchSafeRoutineRerun(
	ctx context.Context,
	acct string,
	run botsstore.Run,
	rtn routinesstore.Routine,
	origRun routinesstore.RoutineRun,
	newFence int64,
	newDeviceID string,
	now time.Time,
	outcome *InterruptedRunOutcome,
) error {
	rerunFireID := RerunFireID(origRun.FireID, run.ID, newFence)
	outcome.Action = ActionAutoRerun
	outcome.RerunFireID = rerunFireID

	var devPtr *string
	if newDeviceID != "" {
		d := newDeviceID
		devPtr = &d
	}
	triggerID := origRun.TriggerID
	if triggerID == "" {
		triggerID = rtn.ID
	}

	newRoutineRun := routinesstore.RoutineRun{
		FireID:      rerunFireID,
		AccountID:   acct,
		RoutineID:   rtn.ID,
		TriggerID:   triggerID,
		ScheduledAt: now,
		Status:      string(fire.StatusDispatched),
		DeviceID:    devPtr,
		CreatedAt:   now,
	}

	// Claim fire_id atomically (at-most-once rerun).
	if h.fireClaimer != nil {
		won, claimErr := h.fireClaimer.ClaimFire(ctx, newRoutineRun)
		if claimErr != nil {
			return fmt.Errorf("placement: claim rerun fire %s: %w", rerunFireID, claimErr)
		}
		if !won {
			outcome.DuplicateSuppressed = true
			return nil
		}
	} else if h.routineRuns != nil {
		if _, getErr := h.routineRuns.Get(ctx, rerunFireID); getErr == nil {
			outcome.DuplicateSuppressed = true
			return nil
		}
		if putErr := h.routineRuns.Put(ctx, newRoutineRun); putErr != nil {
			return fmt.Errorf("placement: persist rerun routine_run %s: %w", rerunFireID, putErr)
		}
	}

	if h.commands != nil && newDeviceID != "" {
		cmdPayload, mErr := json.Marshal(routinescloud.RoutineFireCommand{
			FireID:      rerunFireID,
			RoutineID:   rtn.ID,
			TriggerID:   triggerID,
			BotID:       run.BotID,
			TriggerKind: fire.TriggerManual,
			ScheduledAt: now,
			EventID:     "rerun:" + run.ID,
			Fence:       newFence,
		})
		if mErr != nil {
			return fmt.Errorf("placement: marshal routine.fire rerun payload: %w", mErr)
		}
		cmd, enqErr := h.commands.Enqueue(ctx, newDeviceID, CommandTypeRoutineFire, cmdPayload)
		if enqErr != nil {
			return fmt.Errorf("placement: enqueue routine.fire rerun: %w", enqErr)
		}
		outcome.RerunCommand = &cmd
	}

	if h.bus != nil {
		h.publishRoutineFired(ctx, acct, run.BotID, rtn.ID, rerunFireID, newFence, newDeviceID, now)
	}
	return nil
}

func (h *InterruptedHandler) postRerunCard(
	ctx context.Context,
	acct string,
	run botsstore.Run,
	rtn routinesstore.Routine,
	origRun routinesstore.RoutineRun,
	isRoutine bool,
	newFence int64,
	newDeviceID string,
	reason string,
	now time.Time,
	outcome *InterruptedRunOutcome,
) error {
	outcome.Action = ActionRerunCardPosted

	cardID := deterministicRerunCardID(acct, run.ID)

	// Direct deterministic primary-key lookup first: if a rerun card already
	// exists in ANY status (open, approved, denied, expired), return it without
	// calling Put so answered cards can never be overwritten back to open.
	existing, getErr := h.approvals.Get(ctx, cardID)
	if getErr == nil {
		outcome.RerunCard = &existing
		outcome.DuplicateSuppressed = true
		return nil
	}
	if !errors.Is(getErr, ports.ErrNotFound) {
		return fmt.Errorf("placement: lookup existing rerun card: %w", getErr)
	}

	// Defense-in-depth: also check by (run_id, kind=rerun) in case a rerun card
	// was created under a non-deterministic ID; propagate lookup errors rather
	// than falling through to Put.
	existingByRun, found, listErr := h.findExistingRerunCard(ctx, run.ID)
	if listErr != nil {
		return fmt.Errorf("placement: list existing rerun cards: %w", listErr)
	}
	if found {
		outcome.RerunCard = &existingByRun
		outcome.DuplicateSuppressed = true
		return nil
	}

	summary := "Run interrupted during failover — approve to rerun from start"
	if isRoutine {
		summary = fmt.Sprintf("Routine %q interrupted during failover — approve to rerun from start", rtn.Name)
	}

	detailMap := map[string]any{
		"action":          "rerun",
		"reason":          reason,
		"bot_id":          run.BotID,
		"run_id":          run.ID,
		"conversation_id": run.ConversationID,
		"origin":          run.Origin,
		"stale_fence":     run.Fence,
		"current_fence":   newFence,
	}
	if newDeviceID != "" {
		detailMap["new_device_id"] = newDeviceID
	}
	if isRoutine {
		detailMap["routine_id"] = rtn.ID
		detailMap["fire_id"] = origRun.FireID
		detailMap["retry_policy"] = rtn.Retry
	}
	detailBytes, err := json.Marshal(detailMap)
	if err != nil {
		return fmt.Errorf("placement: marshal rerun card detail: %w", err)
	}

	toolCallID := run.ID
	if len(toolCallID) > 26 {
		toolCallID = toolCallID[:26]
	}

	card := approvalsstore.Approval{
		ID:         cardID,
		AccountID:  acct,
		RunID:      run.ID,
		ToolCallID: toolCallID,
		Kind:       ApprovalKindRerun,
		Summary:    summary,
		Detail:     approvalsstore.JSONBytes(detailBytes),
		Status:     approvalsstore.ApprovalStatusOpen,
		CreatedAt:  now,
	}

	if err := h.approvals.Put(ctx, card); err != nil {
		return fmt.Errorf("placement: persist rerun approval card: %w", err)
	}

	outcome.RerunCard = &card
	if h.bus != nil {
		h.publishApprovalRequested(ctx, acct, run, card, detailMap, newFence, newDeviceID, now)
	}
	return nil
}

func (h *InterruptedHandler) findExistingRerunCard(ctx context.Context, runID string) (approvalsstore.Approval, bool, error) {
	cursor := ""
	for {
		page, err := h.approvals.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  50,
			Filter: map[string]string{
				"run_id": runID,
				"kind":   ApprovalKindRerun,
			},
		})
		if err != nil {
			return approvalsstore.Approval{}, false, err
		}
		for _, item := range page.Items {
			if item.RunID == runID && item.Kind == ApprovalKindRerun {
				return item, true, nil
			}
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return approvalsstore.Approval{}, false, nil
}

func (h *InterruptedHandler) lookupRoutineForRun(ctx context.Context, run botsstore.Run) (routinesstore.Routine, routinesstore.RoutineRun, bool) {
	if h.routines == nil || h.routineRuns == nil {
		return routinesstore.Routine{}, routinesstore.RoutineRun{}, false
	}
	page, err := h.routineRuns.List(ctx, ports.ListOpts{
		Limit:  10,
		Filter: map[string]string{"run_id": run.ID},
	})
	if err != nil || len(page.Items) == 0 {
		return routinesstore.Routine{}, routinesstore.RoutineRun{}, false
	}
	rr := page.Items[0]
	rtn, err := h.routines.Get(ctx, rr.RoutineID)
	if err != nil {
		return routinesstore.Routine{}, routinesstore.RoutineRun{}, false
	}
	return rtn, rr, true
}

func (h *InterruptedHandler) listBotRuns(ctx context.Context, botID string) ([]botsstore.Run, error) {
	var all []botsstore.Run
	cursor := ""
	for {
		page, err := h.runs.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"bot_id": botID},
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	slices.SortStableFunc(all, func(a, b botsstore.Run) int {
		return strings.Compare(a.ID, b.ID)
	})
	return all, nil
}

func (h *InterruptedHandler) publishRunInterrupted(
	ctx context.Context,
	acct string,
	run botsstore.Run,
	currentFence int64,
	deviceID string,
	reason string,
	at time.Time,
) {
	dev := deviceID
	if dev == "" {
		dev = "cloud"
	}
	expectedFence := currentFence
	env := gen.EventEnvelope{
		Type:           string(gen.EventTypeRunInterrupted),
		AccountID:      acct,
		DeviceID:       dev,
		Seq:            h.eventSeq.Add(1),
		Fence:          currentFence,
		At:             at,
		BotID:          run.BotID,
		ConversationID: run.ConversationID,
		RunID:          run.ID,
	}
	ev := gen.RunInterruptedEvent{
		RunID:         run.ID,
		Status:        RunStatusInterrupted,
		EndedAt:       at.Format(time.RFC3339Nano),
		ExpectedFence: &expectedFence,
		Reason:        reason,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return
	}
	_ = h.bus.Publish(ctx, string(gen.EventTypeRunInterrupted), payload)
}

func (h *InterruptedHandler) publishApprovalRequested(
	ctx context.Context,
	acct string,
	run botsstore.Run,
	card approvalsstore.Approval,
	detail map[string]any,
	fence int64,
	deviceID string,
	at time.Time,
) {
	dev := deviceID
	if dev == "" {
		dev = "cloud"
	}
	env := gen.EventEnvelope{
		Type:           string(gen.EventTypeApprovalRequested),
		AccountID:      acct,
		DeviceID:       dev,
		Seq:            h.eventSeq.Add(1),
		Fence:          fence,
		At:             at,
		BotID:          run.BotID,
		ConversationID: run.ConversationID,
		RunID:          run.ID,
	}
	ev := gen.ApprovalRequestedEvent{
		ID:         card.ID,
		Kind:       card.Kind,
		Summary:    card.Summary,
		Detail:     detail,
		ToolCallID: card.ToolCallID,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return
	}
	_ = h.bus.Publish(ctx, string(gen.EventTypeApprovalRequested), payload)
}

func (h *InterruptedHandler) publishRoutineFired(
	ctx context.Context,
	acct, botID, routineID, fireID string,
	fence int64,
	deviceID string,
	at time.Time,
) {
	dev := deviceID
	if dev == "" {
		dev = "cloud"
	}
	env := gen.EventEnvelope{
		Type:      string(gen.EventTypeRoutineFired),
		AccountID: acct,
		DeviceID:  dev,
		Seq:       h.eventSeq.Add(1),
		Fence:     fence,
		At:        at,
		BotID:     botID,
	}
	ev := gen.RoutineFiredEvent{
		FireID:    fireID,
		RoutineID: routineID,
		Status:    string(fire.StatusDispatched),
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return
	}
	_ = h.bus.Publish(ctx, string(gen.EventTypeRoutineFired), payload)
}

func (h *InterruptedHandler) lockForRun(acct, runID string) *sync.Mutex {
	key := acct + "\x00" + runID
	h.runLocksMu.Lock()
	defer h.runLocksMu.Unlock()
	m, ok := h.runLocks[key]
	if !ok {
		m = &sync.Mutex{}
		h.runLocks[key] = m
	}
	return m
}

func (h *InterruptedHandler) runInTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	if h.tx != nil {
		return h.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (h *InterruptedHandler) logOutcome(ctx context.Context, acct, botID, runID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", acct),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func isInterruptibleStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "queued", "running", "waiting_approval", "waiting_user":
		return true
	default:
		return false
	}
}

func isRetrySafe(retry string) bool {
	return strings.EqualFold(strings.TrimSpace(retry), RetryPolicySafe)
}

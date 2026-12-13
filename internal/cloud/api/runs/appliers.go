package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// CancelRunCommandPayload is the JSON payload carried by a durable cloud-to-bot
// "run.cancel" command when cancelRun is queued while a bot is offline.
type CancelRunCommandPayload struct {
	RunID          string `json:"run_id"`
	BotID          string `json:"bot_id,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Force          bool   `json:"force,omitempty"`
	CancelledBy    string `json:"cancelled_by,omitempty"`
}

// CancelRunAck is the JSON acknowledgement payload returned by the bot-side
// "run.cancel" command applier.
type CancelRunAck struct {
	RunID   string    `json:"run_id"`
	Status  string    `json:"status"`
	EndedAt time.Time `json:"ended_at"`
}

// RunCanceller stops an active in-flight run on hugod when a run.cancel
// command or local cancelRun request arrives.
type RunCanceller interface {
	CancelRun(ctx context.Context, runID string, reason string) error
}

// ApplierDeps supplies bot-side dependencies for RegisterAppliers.
type ApplierDeps struct {
	Runs      ports.RunRepo[bots.Run]
	Canceller RunCanceller
	Bus       ports.Bus
	Clock     ports.Clock
	Logger    *slog.Logger
}

// RegisterAppliers registers the bot-side runs command appliers ("run.cancel")
// onto reg so hugod applies queued cloud cancellations on reconnect.
func RegisterAppliers(reg ports.Appliers, deps ApplierDeps) error {
	if reg == nil {
		return fmt.Errorf("%w: appliers registry is required", ports.ErrInvalidInput)
	}
	if deps.Runs == nil {
		return fmt.Errorf("%w: runs repository is required", ports.ErrInvalidInput)
	}
	return reg.Register(CommandTypeRunCancel, NewCancelRunApplier(deps))
}

// NewCancelRunApplier constructs the bot-side ports.CommandApplier for
// CommandTypeRunCancel ("run.cancel").
func NewCancelRunApplier(deps ApplierDeps) ports.CommandApplier {
	clk := deps.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		if cmd.AccountID != "" {
			if _, err := ports.RequireAccount(ctx); err != nil {
				ctx = ports.WithAccount(ctx, cmd.AccountID)
			}
		}
		acctID, err := ports.RequireAccount(ctx)
		if err != nil {
			return ports.CommandResult{}, err
		}

		var payload CancelRunCommandPayload
		if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
			return ports.CommandResult{
				Rejected: true,
				Reason:   "invalid run.cancel payload JSON",
			}, nil
		}
		payload.RunID = strings.TrimSpace(payload.RunID)
		if payload.RunID == "" {
			return ports.CommandResult{
				Rejected: true,
				Reason:   "run_id is required",
			}, nil
		}
		if utf8.RuneCountInString(payload.Reason) > maxCancelReasonLen {
			return ports.CommandResult{
				Rejected: true,
				Reason:   "reason exceeds maximum length",
			}, nil
		}

		updated, outcome, rejectedReason, applyErr := applyLocalCancel(ctx, deps.Runs, deps.Canceller, deps.Bus, clk, payload)
		if applyErr != nil {
			logLocalOutcome(logger, ctx, acctID, payload.BotID, payload.RunID, "applier.run.cancel", "error")
			return ports.CommandResult{}, applyErr
		}
		if rejectedReason != "" {
			logLocalOutcome(logger, ctx, acctID, payload.BotID, payload.RunID, "applier.run.cancel", "rejected")
			return ports.CommandResult{
				Rejected: true,
				Reason:   rejectedReason,
			}, nil
		}

		endedAt := clk.Now().UTC()
		if updated.EndedAt != nil && !updated.EndedAt.IsZero() {
			endedAt = updated.EndedAt.UTC()
		}
		ackBytes, _ := json.Marshal(CancelRunAck{
			RunID:   updated.ID,
			Status:  updated.Status,
			EndedAt: endedAt,
		})
		logLocalOutcome(logger, ctx, acctID, updated.BotID, updated.ID, "applier.run.cancel", outcome)
		return ports.CommandResult{
			Rejected: false,
			Data:     ackBytes,
		}, nil
	}
}

// LocalConfig supplies bot-side dependencies for LocalHandler so hugod serves
// the same runs operations (getRun, cancelRun, streamRunEvents, getRunUsage)
// over its local SQLite store.
type LocalConfig struct {
	Runs              ports.RunRepo[bots.Run]
	DeviceEvents      ports.DeviceEventRepo[devices.DeviceEvent]
	Canceller         RunCanceller
	Bus               ports.Bus
	UsageMeter        ports.UsageMeter
	SelectionReceipts modelselect.SelectionReceiptRepo
	SelectionLookup   RunSelectionLookup
	Clock             ports.Clock
	Logger            *slog.Logger
}

// LocalHandler serves the runs API directly on hugod against the local bot
// store, without requiring a cloud tunnel or remote command queue.
type LocalHandler struct {
	runs              ports.RunRepo[bots.Run]
	deviceEvents      ports.DeviceEventRepo[devices.DeviceEvent]
	canceller         RunCanceller
	bus               ports.Bus
	usageMeter        ports.UsageMeter
	selectionReceipts modelselect.SelectionReceiptRepo
	selectionLookup   RunSelectionLookup
	clock             ports.Clock
	logger            *slog.Logger
}

// NewLocalHandler constructs a bot-side runs handler for hugod.
func NewLocalHandler(cfg LocalConfig) (*LocalHandler, error) {
	if cfg.Runs == nil {
		return nil, fmt.Errorf("%w: runs repository is required", ports.ErrInvalidInput)
	}
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &LocalHandler{
		runs:              cfg.Runs,
		deviceEvents:      cfg.DeviceEvents,
		canceller:         cfg.Canceller,
		bus:               cfg.Bus,
		usageMeter:        cfg.UsageMeter,
		selectionReceipts: cfg.SelectionReceipts,
		selectionLookup:   cfg.SelectionLookup,
		clock:             cfg.Clock,
		logger:            cfg.Logger,
	}, nil
}

// GetRun serves GET /api/v1/runs/{runId} locally on hugod.
func (l *LocalHandler) GetRun(w http.ResponseWriter, r *http.Request, runId string) {
	ctx := r.Context()
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return
	}
	id := strings.TrimSpace(runId)
	if id == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/runId", Message: "runId is required"})
		return
	}
	run, err := l.runs.Get(ctx, id)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	dto := l.buildRunDTO(ctx, run)
	logLocalOutcome(l.logger, ctx, acctID, run.BotID, run.ID, "local.getRun", "ok")
	ver := buildinfo.FullVersion()
	_ = (gen.GetRun200JSONResponse{
		Body: dto,
		Headers: gen.GetRun200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}).VisitGetRunResponse(w)
}

// CancelRun serves POST /api/v1/runs/{runId}/cancel locally on hugod.
func (l *LocalHandler) CancelRun(w http.ResponseWriter, r *http.Request, runId string, _ gen.CancelRunParams) {
	ctx := r.Context()
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return
	}
	id := strings.TrimSpace(runId)
	if id == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/runId", Message: "runId is required"})
		return
	}
	_, reason, force, ok := parseCancelBody(w, r)
	if !ok {
		return
	}

	updated, outcome, rejectedReason, applyErr := applyLocalCancel(ctx, l.runs, l.canceller, l.bus, l.clock, CancelRunCommandPayload{
		RunID:  id,
		Reason: reason,
		Force:  force,
	})
	if applyErr != nil {
		httpx.FromError(w, r, applyErr)
		return
	}
	if rejectedReason != "" {
		if strings.Contains(rejectedReason, "not found") {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
			return
		}
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New(rejectedReason))
		return
	}

	dto := l.buildRunDTO(ctx, updated)
	logLocalOutcome(l.logger, ctx, acctID, updated.BotID, updated.ID, "local.cancelRun", outcome)
	ver := buildinfo.FullVersion()
	_ = (gen.CancelRun200JSONResponse{
		Body: dto,
		Headers: gen.CancelRun200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}).VisitCancelRunResponse(w)
}

// StreamRunEvents serves GET /api/v1/runs/{runId}/events locally on hugod.
func (l *LocalHandler) StreamRunEvents(w http.ResponseWriter, r *http.Request, runId string, params gen.StreamRunEventsParams) {
	ctx := r.Context()
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return
	}
	id := strings.TrimSpace(runId)
	if id == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/runId", Message: "runId is required"})
		return
	}
	sinceSeq, limit, ok := parseStreamParams(w, r, params)
	if !ok {
		return
	}
	run, err := l.runs.Get(ctx, id)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	if wantsJSONOnly(r.Header.Get("Accept")) {
		dto := l.buildRunDTO(ctx, run)
		logLocalOutcome(l.logger, ctx, acctID, run.BotID, run.ID, "local.streamRunEvents", "replayed_json")
		ver := buildinfo.FullVersion()
		_ = (gen.StreamRunEvents200JSONResponse{
			Body: dto,
			Headers: gen.StreamRunEvents200ResponseHeaders{
				XHugoVersion: &ver,
			},
		}).VisitStreamRunEventsResponse(w)
		return
	}

	helper := &Handler{
		deviceEvents:      l.deviceEvents,
		selectionReceipts: l.selectionReceipts,
		selectionLookup:   l.selectionLookup,
	}
	meta := helper.resolveSelectionMeta(ctx, run, nil)
	events, listErr := helper.collectRunDeviceEvents(ctx, run.ID, sinceSeq, limit)
	if listErr != nil {
		httpx.FromError(w, r, listErr)
		return
	}
	writeTerminalRunSSE(w, run, meta, events, sinceSeq)
	logLocalOutcome(l.logger, ctx, acctID, run.BotID, run.ID, "local.streamRunEvents", "replayed")
}

// GetRunUsage serves GET /api/v1/runs/{runId}/usage locally on hugod.
func (l *LocalHandler) GetRunUsage(w http.ResponseWriter, r *http.Request, runId string) {
	ctx := r.Context()
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return
	}
	id := strings.TrimSpace(runId)
	if id == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/runId", Message: "runId is required"})
		return
	}
	run, err := l.runs.Get(ctx, id)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if l.usageMeter == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("usage meter is not configured"))
		return
	}
	receipt, err := l.usageMeter.RunReceipt(ctx, run.ID)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	dto := receiptToGen(receipt)
	logLocalOutcome(l.logger, ctx, acctID, run.BotID, run.ID, "local.getRunUsage", "ok")
	ver := buildinfo.FullVersion()
	_ = (gen.GetRunUsage200JSONResponse{
		Body: dto,
		Headers: gen.GetRunUsage200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}).VisitGetRunUsageResponse(w)
}

func (l *LocalHandler) buildRunDTO(ctx context.Context, run bots.Run) gen.Run {
	helper := &Handler{
		usageMeter:        l.usageMeter,
		selectionReceipts: l.selectionReceipts,
		selectionLookup:   l.selectionLookup,
	}
	return helper.buildRunDTO(ctx, run)
}

func applyLocalCancel(
	ctx context.Context,
	runsRepo ports.RunRepo[bots.Run],
	canceller RunCanceller,
	bus ports.Bus,
	clk ports.Clock,
	payload CancelRunCommandPayload,
) (bots.Run, string, string, error) {
	run, err := runsRepo.Get(ctx, payload.RunID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return bots.Run{}, "", "run not found", nil
		}
		return bots.Run{}, "", "", err
	}

	switch strings.ToLower(strings.TrimSpace(run.Status)) {
	case "cancelled":
		return run, "already_cancelled", "", nil
	case "done", "failed", "interrupted":
		return run, "", fmt.Sprintf("run %s is already in terminal state %s", run.ID, run.Status), nil
	}

	if canceller != nil {
		if cancelErr := canceller.CancelRun(ctx, run.ID, payload.Reason); cancelErr != nil {
			if errors.Is(cancelErr, ports.ErrConflict) {
				return run, "", cancelErr.Error(), nil
			}
			if !errors.Is(cancelErr, ports.ErrNotFound) {
				return bots.Run{}, "", "", cancelErr
			}
		}
	}

	now := clk.Now().UTC()
	run.Status = "cancelled"
	run.EndedAt = &now
	if err := runsRepo.Put(ctx, run); err != nil {
		return bots.Run{}, "", "", err
	}

	if bus != nil {
		evt := gen.RunCancelledEvent{
			RunID:       run.ID,
			Status:      run.Status,
			CancelledBy: payload.CancelledBy,
			EndedAt:     now.Format(time.RFC3339Nano),
			Reason:      payload.Reason,
		}
		if raw, mErr := json.Marshal(evt); mErr == nil {
			_ = bus.Publish(ctx, evt.Type(), raw)
		}
	}

	return run, "cancelled", "", nil
}

func logLocalOutcome(logger *slog.Logger, ctx context.Context, accountID, botID, runID, op, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("op", op),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

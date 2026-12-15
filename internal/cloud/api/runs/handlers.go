// Package runs implements the cloud-side HTTP handlers, OpenAPI server wrapper,
// and bot-side command appliers for the runs API (getRun, cancelRun,
// streamRunEvents, getRunUsage) per docs/spec/DOMAIN-FLOWS.md (F1, F4, F22, F29)
// and docs/spec/AUTH-TENANCY.md.
package runs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	// LogEvent is the structured slog event name for runs API outcomes.
	LogEvent = "api.api_runs"

	// CommandTypeRunCancel is the ordered cloud-to-bot command type enqueued
	// when cancelRun targets an offline bot.
	CommandTypeRunCancel = "run.cancel"

	// HeaderLastEventID is the standard SSE resume header supported on streamRunEvents.
	HeaderLastEventID = "Last-Event-ID"

	// HeaderQueued is set to "true" on 202 Accepted offline cancel responses.
	HeaderQueued = "X-Hugo-Queued"

	// HeaderCommandID identifies the queued cloud-to-bot command ("<device_id>:<cseq>").
	HeaderCommandID = "X-Hugo-Command-Id"

	authzObjRun   = "run"
	authzActRead  = "read"
	authzActWrite = "write"

	maxCancelBodyBytes = 64 << 10
	maxCancelReasonLen = 500
	defaultStreamLimit = 50
	maxStreamLimit     = 200
	maxEventScanPages  = 50
)

// RunSelectionMeta holds optional CR-010 model selection attributes attached
// to a run (docs/spec/DOMAIN-FLOWS.md F22, D-065).
type RunSelectionMeta struct {
	SelectionID     string
	SelectionMode   modelselect.SelectionMode
	ProfileID       string
	ResolvedModel   string
	ReasoningEffort modelselect.ReasoningEffort
}

// RunSelectionLookup resolves optional CR-010 model selection metadata for a
// run within the caller's tenant context.
type RunSelectionLookup interface {
	LookupRunSelection(ctx context.Context, runID string) (RunSelectionMeta, bool, error)
}

// Config supplies the hexagonal ports used by Handler.
type Config struct {
	Runs              ports.RunRepo[bots.Run]
	BotLeases         ports.BotLeaseRepo[devices.BotLease]
	DeviceEvents      ports.DeviceEventRepo[devices.DeviceEvent]
	Commands          ports.Commands
	Forwarder         ports.Forwarder
	UsageMeter        ports.UsageMeter
	SelectionReceipts modelselect.SelectionReceiptRepo
	SelectionLookup   RunSelectionLookup
	CloudExecutor     *CloudExecutor
	Idempotency       ports.Repo[httpx.IdempotencyRecord]
	Enforcer          *enforcer.Enforcer
	Auditor           enforcer.AuditRecorder
	Clock             ports.Clock
	Logger            *slog.Logger
}

// Handler serves the cloud-side runs API endpoints (getRun, cancelRun,
// streamRunEvents, getRunUsage).
type Handler struct {
	runs              ports.RunRepo[bots.Run]
	botLeases         ports.BotLeaseRepo[devices.BotLease]
	deviceEvents      ports.DeviceEventRepo[devices.DeviceEvent]
	commands          ports.Commands
	forwarder         ports.Forwarder
	usageMeter        ports.UsageMeter
	selectionReceipts modelselect.SelectionReceiptRepo
	selectionLookup   RunSelectionLookup
	cloudExecutor     *CloudExecutor
	idempotencyMW     *httpx.IdempotencyMiddleware
	enforcer          *enforcer.Enforcer
	auditor           enforcer.AuditRecorder
	clock             ports.Clock
	logger            *slog.Logger
}

// New constructs a cloud runs Handler from cfg.
func New(cfg Config) (*Handler, error) {
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	h := &Handler{
		runs:              cfg.Runs,
		botLeases:         cfg.BotLeases,
		deviceEvents:      cfg.DeviceEvents,
		commands:          cfg.Commands,
		forwarder:         cfg.Forwarder,
		usageMeter:        cfg.UsageMeter,
		selectionReceipts: cfg.SelectionReceipts,
		selectionLookup:   cfg.SelectionLookup,
		cloudExecutor:     cfg.CloudExecutor,
		enforcer:          cfg.Enforcer,
		auditor:           cfg.Auditor,
		clock:             cfg.Clock,
		logger:            cfg.Logger,
	}
	if cfg.Idempotency != nil {
		h.idempotencyMW = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.Idempotency,
			Clock: cfg.Clock,
		})
	}
	return h, nil
}

// RunsServer is the subset of gen.ServerInterface implemented by Handler and
// LocalHandler.
type RunsServer interface {
	GetRun(w http.ResponseWriter, r *http.Request, runId string)
	CancelRun(w http.ResponseWriter, r *http.Request, runId string, params gen.CancelRunParams)
	StreamRunEvents(w http.ResponseWriter, r *http.Request, runId string, params gen.StreamRunEventsParams)
	GetRunUsage(w http.ResponseWriter, r *http.Request, runId string)
}

type serverWrapper struct {
	gen.ServerInterface
	runs RunsServer
}

// WrapServer composes runs handlers onto an existing gen.ServerInterface
// (defaulting to gen.Unimplemented{} when base is nil).
func WrapServer(base gen.ServerInterface, runs RunsServer) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if runs == nil {
		return base
	}
	return &serverWrapper{
		ServerInterface: base,
		runs:            runs,
	}
}

func (s *serverWrapper) GetRun(w http.ResponseWriter, r *http.Request, runId string) {
	s.runs.GetRun(w, r, runId)
}

func (s *serverWrapper) CancelRun(w http.ResponseWriter, r *http.Request, runId string, params gen.CancelRunParams) {
	s.runs.CancelRun(w, r, runId, params)
}

func (s *serverWrapper) StreamRunEvents(w http.ResponseWriter, r *http.Request, runId string, params gen.StreamRunEventsParams) {
	s.runs.StreamRunEvents(w, r, runId, params)
}

func (s *serverWrapper) GetRunUsage(w http.ResponseWriter, r *http.Request, runId string) {
	s.runs.GetRunUsage(w, r, runId)
}

// deviceCommandsAdapter adapts devices.CommandRepo to pkg/ports.Commands.
type deviceCommandsAdapter struct {
	repo *devices.CommandRepo
}

func (a deviceCommandsAdapter) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if a.repo == nil {
		return ports.Command{}, ports.ErrBotOffline
	}
	cmd, err := a.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

// WireApp attaches the cloud runs handlers and backing Postgres repositories
// onto hugo-cloud's App container during composition root initialization.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI {
		return
	}

	cfg := Config{
		Commands:  a.Commands,
		Forwarder: a.Forwarder,
		Clock:     a.Clock,
		Logger:    a.Logger,
	}
	if a.Repos != nil {
		cfg.Idempotency = a.Repos.Idempotency
		if v, ok := a.Repos.Lookup("bots.runs"); ok {
			if r, ok := v.(ports.RunRepo[bots.Run]); ok {
				cfg.Runs = r
			}
		}
		if v, ok := a.Repos.Lookup("devices.bot_leases"); ok {
			if r, ok := v.(ports.BotLeaseRepo[devices.BotLease]); ok {
				cfg.BotLeases = r
			}
		}
		if v, ok := a.Repos.Lookup("devices.events"); ok {
			if r, ok := v.(ports.DeviceEventRepo[devices.DeviceEvent]); ok {
				cfg.DeviceEvents = r
			}
		}
		if v, ok := a.Repos.Lookup("billing.meter"); ok {
			if m, ok := v.(ports.UsageMeter); ok {
				cfg.UsageMeter = m
			}
		}
		if v, ok := a.Repos.Lookup("modelselect.receipts"); ok {
			if r, ok := v.(modelselect.SelectionReceiptRepo); ok {
				cfg.SelectionReceipts = r
			}
		}
		if v, ok := a.Repos.Lookup("authz.enforcer"); ok {
			if enf, ok := v.(*enforcer.Enforcer); ok {
				cfg.Enforcer = enf
			}
		}
	}
	if cfg.Enforcer == nil {
		if enf, ok := a.Enforcer.(*enforcer.Enforcer); ok {
			cfg.Enforcer = enf
		}
	}

	// Share the existing core Postgres *gorm.DB pool when repositories were not
	// explicitly registered by another feature module.
	if a.Repos != nil {
		if rawCore, ok := a.Repos.Lookup("core.store"); ok {
			if coreSt, ok := rawCore.(*corestore.Store); ok && coreSt != nil && coreSt.DB() != nil {
				db := coreSt.DB()
				var bStore *bots.Store
				if rawBots, ok := a.Repos.Lookup("bots.store"); ok {
					bStore, _ = rawBots.(*bots.Store)
				}
				if bStore == nil {
					bDialect := bots.DialectPostgres
					if coreSt.Dialect() == corestore.DialectSQLite {
						bDialect = bots.DialectSQLite
					}
					if bs, err := bots.New(db, bDialect, bots.WithClock(a.Clock), bots.WithLogger(a.Logger)); err == nil {
						bStore = bs
						a.Repos.Register("bots.store", bStore)
					}
				}
				if cfg.Runs == nil && bStore != nil {
					cfg.Runs = bStore.Runs()
					a.Repos.Register("bots.runs", cfg.Runs)
				}
				var devicesRepo ports.DeviceRepo[devices.Device]
				if rawDevStore, ok := a.Repos.Lookup("devices.store"); ok {
					if ds, ok := rawDevStore.(*devices.Store); ok && ds != nil {
						devicesRepo = ds.Devices
						if cfg.BotLeases == nil {
							cfg.BotLeases = ds.BotLeases
						}
						if cfg.DeviceEvents == nil {
							cfg.DeviceEvents = ds.DeviceEvents
						}
						if cfg.Commands == nil {
							cfg.Commands = deviceCommandsAdapter{repo: ds.Commands}
						}
					}
				}
				if devicesRepo == nil || cfg.BotLeases == nil || cfg.DeviceEvents == nil || cfg.Commands == nil {
					dDialect := devices.DialectPostgres
					if coreSt.Dialect() == corestore.DialectSQLite {
						dDialect = devices.DialectSQLite
					}
					if dStore, err := devices.NewStore(db, dDialect, devices.WithClock(a.Clock), devices.WithLogger(a.Logger)); err == nil {
						if devicesRepo == nil {
							devicesRepo = dStore.Devices
						}
						if cfg.BotLeases == nil {
							cfg.BotLeases = dStore.BotLeases
						}
						if cfg.DeviceEvents == nil {
							cfg.DeviceEvents = dStore.DeviceEvents
						}
						if cfg.Commands == nil {
							cfg.Commands = deviceCommandsAdapter{repo: dStore.Commands}
						}
						a.Repos.Register("devices.store", dStore)
						a.Repos.Register("devices.bot_leases", dStore.BotLeases)
						a.Repos.Register("devices.events", dStore.DeviceEvents)
					}
				}
				var balanceLedger ports.BalanceLedger
				if v, ok := a.Repos.Lookup("billing.ledger"); ok {
					if l, ok := v.(ports.BalanceLedger); ok {
						balanceLedger = l
					}
				}
				if cfg.UsageMeter == nil || balanceLedger == nil {
					billDialect := storebilling.DialectPostgres
					if coreSt.Dialect() == corestore.DialectSQLite {
						billDialect = storebilling.DialectSQLite
					}
					if billStore, err := storebilling.New(billDialect, db, storebilling.WithClock(a.Clock), storebilling.WithLogger(a.Logger)); err == nil {
						if balanceLedger == nil {
							balanceLedger = billStore.BalanceLedger()
							a.Repos.Register("billing.ledger", balanceLedger)
						}
						if cfg.UsageMeter == nil {
							meterOpts := []meter.Option{
								meter.WithClock(a.Clock),
								meter.WithLogger(a.Logger),
								meter.WithServiceName(a.Config.ServiceName),
							}
							if a.Telemetry != nil && a.Telemetry.Instruments != nil {
								meterOpts = append(meterOpts, meter.WithInstruments(a.Telemetry.Instruments))
							}
							if m, mErr := meter.New(billStore, meterOpts...); mErr == nil {
								cfg.UsageMeter = m
								a.Repos.Register("billing.store", billStore)
								a.Repos.Register("billing.meter", m)
							}
						}
					}
				}
				if cfg.CloudExecutor == nil && bStore != nil {
					if exec, execErr := NewCloudExecutor(CloudExecutorConfig{
						Env:           a.Config.Env,
						DB:            db,
						Dialect:       coreSt.Dialect(),
						Bots:          bStore.Bots(),
						Conversations: bStore.Conversations(),
						Messages:      bStore.Messages(),
						Runs:          bStore.Runs(),
						Devices:       devicesRepo,
						DeviceEvents:  cfg.DeviceEvents,
						UsageMeter:    cfg.UsageMeter,
						BalanceLedger: balanceLedger,
						Blobs:         a.Blobs,
						Bus:           a.Bus,
						Clock:         a.Clock,
						Telemetry:     a.Telemetry,
						Logger:        a.Logger,
					}); execErr == nil {
						cfg.CloudExecutor = exec
						a.Repos.Register("runs.cloud_executor", exec)
						a.AddCloser(exec.Close)
					} else if a.Logger != nil {
						a.Logger.Error("wire cloud executor failed", slog.String("err", execErr.Error()))
					}
				}
			}
		}
	}

	h, err := New(cfg)
	if err != nil {
		return
	}
	a.Server = WrapServer(a.Server, h)
}

// GetRun implements GET /api/v1/runs/{runId}.
func (h *Handler) GetRun(w http.ResponseWriter, r *http.Request, runId string) {
	ctx, acctID, _, ok := h.authorize(w, r, authzObjRun, authzActRead, "getRun")
	if !ok {
		return
	}
	id := strings.TrimSpace(runId)
	if id == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/runId", Message: "runId is required"})
		return
	}
	if h.runs == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("runs repository is not configured"))
		return
	}

	run, err := h.runs.Get(ctx, id)
	if err != nil {
		h.writeRepoError(w, r, ctx, acctID, "", id, "getRun", err)
		return
	}

	dto := h.buildRunDTO(ctx, run)
	h.logOutcome(ctx, acctID, run.BotID, run.ID, "getRun", "ok")
	ver := buildinfo.FullVersion()
	_ = (gen.GetRun200JSONResponse{
		Body: dto,
		Headers: gen.GetRun200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}).VisitGetRunResponse(w)
}

// CancelRun implements POST /api/v1/runs/{runId}/cancel.
func (h *Handler) CancelRun(w http.ResponseWriter, r *http.Request, runId string, params gen.CancelRunParams) {
	if h.idempotencyMW != nil {
		h.idempotencyMW.Middleware(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
			h.cancelRun(rw, req, runId, params)
		})).ServeHTTP(w, r)
		return
	}
	h.cancelRun(w, r, runId, params)
}

func (h *Handler) cancelRun(w http.ResponseWriter, r *http.Request, runId string, _ gen.CancelRunParams) {
	ctx, acctID, actor, ok := h.authorize(w, r, authzObjRun, authzActWrite, "cancelRun")
	if !ok {
		return
	}
	id := strings.TrimSpace(runId)
	if id == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/runId", Message: "runId is required"})
		return
	}

	rawBody, reason, force, ok := parseCancelBody(w, r)
	if !ok {
		return
	}
	if h.runs == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("runs repository is not configured"))
		return
	}

	run, err := h.runs.Get(ctx, id)
	if err != nil {
		h.writeRepoError(w, r, ctx, acctID, "", id, "cancelRun", err)
		return
	}

	switch strings.ToLower(strings.TrimSpace(run.Status)) {
	case "cancelled":
		dto := h.buildRunDTO(ctx, run)
		h.logOutcome(ctx, acctID, run.BotID, run.ID, "cancelRun", "already_cancelled")
		ver := buildinfo.FullVersion()
		_ = (gen.CancelRun200JSONResponse{
			Body: dto,
			Headers: gen.CancelRun200ResponseHeaders{
				XHugoVersion: &ver,
			},
		}).VisitCancelRunResponse(w)
		return
	case "done", "failed", "interrupted":
		h.logOutcome(ctx, acctID, run.BotID, run.ID, "cancelRun", "conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, fmt.Errorf("run %s is already in terminal state %s", run.ID, run.Status))
		return
	}

	cancelCloud := func() bool {
		updated, cancelErr := h.cloudExecutor.CancelAndPersist(ctx, acctID, run.ID, reason)
		if cancelErr != nil {
			if errors.Is(cancelErr, ports.ErrConflict) {
				h.logOutcome(ctx, acctID, run.BotID, run.ID, "cancelRun", "conflict")
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, fmt.Errorf("run %s is already in terminal state %s", updated.ID, updated.Status))
				return true
			}
			h.writeRepoError(w, r, ctx, acctID, run.BotID, run.ID, "cancelRun", cancelErr)
			return true
		}
		dto := h.buildRunDTO(ctx, updated)
		h.logOutcome(ctx, acctID, updated.BotID, updated.ID, "cancelRun", "cloud_cancelled")
		ver := buildinfo.FullVersion()
		_ = (gen.CancelRun200JSONResponse{
			Body: dto,
			Headers: gen.CancelRun200ResponseHeaders{
				XHugoVersion: &ver,
			},
		}).VisitCancelRunResponse(w)
		return true
	}

	if h.cloudExecutor != nil && (h.cloudExecutor.HasStream(acctID, run.ID) || h.cloudExecutor.HasPersistedCloudEvents(ctx, acctID, run.ID)) {
		if cancelCloud() {
			return
		}
	}

	deviceID := h.resolveActiveDeviceID(ctx, run.BotID)

	if h.forwarder != nil && deviceID != "" {
		fwdReq := r.Clone(ctx)
		fwdReq.Body = io.NopCloser(bytes.NewReader(rawBody))
		fwdReq.ContentLength = int64(len(rawBody))
		fwdErr := h.forwarder.Forward(w, fwdReq, deviceID)
		if fwdErr == nil {
			h.logOutcome(ctx, acctID, run.BotID, run.ID, "cancelRun", "forwarded")
			return
		}
		if !errors.Is(fwdErr, ports.ErrBotOffline) {
			h.logOutcome(ctx, acctID, run.BotID, run.ID, "cancelRun", "forward_error")
			httpx.FromError(w, r, fwdErr)
			return
		}
		if h.cloudExecutor != nil && h.cloudExecutor.IsCloudRun(ctx, acctID, run) {
			if cancelCloud() {
				return
			}
		}
	} else if h.cloudExecutor != nil && h.cloudExecutor.IsCloudRun(ctx, acctID, run) {
		if cancelCloud() {
			return
		}
	}

	// Bot is offline (or no forwarder is configured): enqueue durable run.cancel
	// command per DOMAIN-FLOWS.md F4 and return 202 Accepted.
	if h.commands != nil && deviceID != "" {
		payloadBytes, mErr := json.Marshal(CancelRunCommandPayload{
			RunID:          run.ID,
			BotID:          run.BotID,
			ConversationID: run.ConversationID,
			Reason:         reason,
			Force:          force,
			CancelledBy:    actor,
		})
		if mErr != nil {
			httpx.FromError(w, r, mErr)
			return
		}
		cmd, enqErr := h.commands.Enqueue(ctx, deviceID, CommandTypeRunCancel, payloadBytes)
		if enqErr != nil {
			h.logOutcome(ctx, acctID, run.BotID, run.ID, "cancelRun", "enqueue_error")
			httpx.FromError(w, r, enqErr)
			return
		}
		dto := h.buildRunDTO(ctx, run)
		h.logOutcome(ctx, acctID, run.BotID, run.ID, "cancelRun", "queued")
		ver := buildinfo.FullVersion()
		queued := "true"
		cmdID := fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq)
		_ = (gen.CancelRun202JSONResponse{
			Body: dto,
			Headers: gen.CancelRun202ResponseHeaders{
				XHugoVersion:   &ver,
				XHugoQueued:    &queued,
				XHugoCommandId: &cmdID,
			},
		}).VisitCancelRunResponse(w)
		return
	}

	h.logOutcome(ctx, acctID, run.BotID, run.ID, "cancelRun", "bot_offline")
	httpx.FromError(w, r, ports.ErrBotOffline)
}

// StreamRunEvents implements GET /api/v1/runs/{runId}/events.
func (h *Handler) StreamRunEvents(w http.ResponseWriter, r *http.Request, runId string, params gen.StreamRunEventsParams) {
	ctx, acctID, _, ok := h.authorize(w, r, authzObjRun, authzActRead, "streamRunEvents")
	if !ok {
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
	if h.runs == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("runs repository is not configured"))
		return
	}

	run, err := h.runs.Get(ctx, id)
	if err != nil {
		h.writeRepoError(w, r, ctx, acctID, "", id, "streamRunEvents", err)
		return
	}

	if !isTerminalStatus(run.Status) {
		if h.cloudExecutor != nil && h.cloudExecutor.StreamLiveSSE(w, r, acctID, run.ID, sinceSeq) {
			h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "cloud_streamed")
			return
		}
		if h.cloudExecutor != nil && h.cloudExecutor.HasPersistedCloudEvents(ctx, acctID, run.ID) {
			if h.cloudExecutor.StreamRemoteSSE(w, r, acctID, run, sinceSeq) {
				h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "cloud_streamed_remote")
				return
			}
		}
		deviceID := h.resolveActiveDeviceID(ctx, run.BotID)
		if h.forwarder != nil && deviceID != "" {
			fwdErr := h.forwarder.Forward(w, r.WithContext(ctx), deviceID)
			if fwdErr == nil {
				h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "forwarded")
				return
			}
			if errors.Is(fwdErr, ports.ErrBotOffline) {
				if h.cloudExecutor != nil && h.cloudExecutor.IsCloudRun(ctx, acctID, run) {
					if h.cloudExecutor.StreamRemoteSSE(w, r, acctID, run, sinceSeq) {
						h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "cloud_streamed_remote")
						return
					}
				}
				h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "bot_offline")
			} else {
				h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "forward_error")
			}
			httpx.FromError(w, r, fwdErr)
			return
		}
		if h.cloudExecutor != nil && h.cloudExecutor.IsCloudRun(ctx, acctID, run) {
			if h.cloudExecutor.StreamRemoteSSE(w, r, acctID, run, sinceSeq) {
				h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "cloud_streamed_remote")
				return
			}
		}
		h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "bot_offline")
		httpx.FromError(w, r, ports.ErrBotOffline)
		return
	}

	// Terminal runs are served directly from the cloud copy even while the bot
	// is offline. Clients explicitly requesting application/json (without
	// text/event-stream) receive the Run projection; all other clients receive
	// Server-Sent Events replayed from cloud live buffers or synced device_events.
	if wantsJSONOnly(r.Header.Get("Accept")) {
		dto := h.buildRunDTO(ctx, run)
		h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "replayed_json")
		ver := buildinfo.FullVersion()
		_ = (gen.StreamRunEvents200JSONResponse{
			Body: dto,
			Headers: gen.StreamRunEvents200ResponseHeaders{
				XHugoVersion: &ver,
			},
		}).VisitStreamRunEventsResponse(w)
		return
	}

	if h.cloudExecutor != nil && h.cloudExecutor.StreamLiveSSE(w, r, acctID, run.ID, sinceSeq) {
		h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "cloud_replayed")
		return
	}

	meta := h.resolveSelectionMeta(ctx, run, nil)
	events, listErr := h.collectRunDeviceEvents(ctx, run.ID, sinceSeq, limit)
	if listErr != nil {
		h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "replay_error")
		httpx.FromError(w, r, listErr)
		return
	}

	writeTerminalRunSSE(w, run, meta, events, sinceSeq)
	h.logOutcome(ctx, acctID, run.BotID, run.ID, "streamRunEvents", "replayed")
}

// GetRunUsage implements GET /api/v1/runs/{runId}/usage (CR-012).
func (h *Handler) GetRunUsage(w http.ResponseWriter, r *http.Request, runId string) {
	ctx, acctID, _, ok := h.authorize(w, r, authzObjRun, authzActRead, "getRunUsage")
	if !ok {
		return
	}
	id := strings.TrimSpace(runId)
	if id == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/runId", Message: "runId is required"})
		return
	}
	if h.runs == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("runs repository is not configured"))
		return
	}

	// Verify run existence inside the caller's tenant first so cross-tenant and
	// missing runIds consistently return 404 rather than an empty 200 receipt.
	run, err := h.runs.Get(ctx, id)
	if err != nil {
		h.writeRepoError(w, r, ctx, acctID, "", id, "getRunUsage", err)
		return
	}
	if h.usageMeter == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("usage meter is not configured"))
		return
	}

	receipt, err := h.usageMeter.RunReceipt(ctx, run.ID)
	if err != nil {
		h.logOutcome(ctx, acctID, run.BotID, run.ID, "getRunUsage", "meter_error")
		httpx.FromError(w, r, err)
		return
	}

	dto := receiptToGen(receipt)
	h.logOutcome(ctx, acctID, run.BotID, run.ID, "getRunUsage", "ok")
	ver := buildinfo.FullVersion()
	_ = (gen.GetRunUsage200JSONResponse{
		Body: dto,
		Headers: gen.GetRunUsage200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}).VisitGetRunUsageResponse(w)
}

func (h *Handler) authorize(
	w http.ResponseWriter,
	r *http.Request,
	obj string,
	act string,
	op string,
) (context.Context, string, string, bool) {
	ctx := r.Context()
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		if hasPrincipal && strings.TrimSpace(principal.AccountID) != "" {
			acctID = strings.TrimSpace(principal.AccountID)
			ctx = ports.WithAccount(ctx, acctID)
		} else {
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return ctx, "", "", false
		}
	}

	if h.enforcer != nil && hasPrincipal {
		allowed, enfErr := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), obj, act)
		if enfErr != nil {
			h.logOutcome(ctx, acctID, "", "", op, "authz_error")
			httpx.FromError(w, r, enfErr)
			return ctx, acctID, principal.Subject, false
		}
		if !allowed {
			h.logOutcome(ctx, acctID, "", "", op, "forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return ctx, acctID, principal.Subject, false
		}
	}

	actor := ""
	if hasPrincipal {
		actor = strings.TrimSpace(principal.Subject)
	}
	return ctx, acctID, actor, true
}

func (h *Handler) writeRepoError(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acctID string,
	botID string,
	runID string,
	op string,
	err error,
) {
	if errors.Is(err, ports.ErrNotFound) {
		h.logOutcome(ctx, acctID, botID, runID, op, "not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
		return
	}
	h.logOutcome(ctx, acctID, botID, runID, op, "error")
	httpx.FromError(w, r, err)
}

func (h *Handler) resolveActiveDeviceID(ctx context.Context, botID string) string {
	if h.botLeases == nil || strings.TrimSpace(botID) == "" {
		return ""
	}
	lease, err := h.botLeases.Get(ctx, botID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(lease.DeviceID)
}

func (h *Handler) buildRunDTO(ctx context.Context, run bots.Run) gen.Run {
	var receiptPtr *ports.RunUsageReceipt
	if h.usageMeter != nil {
		if rc, err := h.usageMeter.RunReceipt(ctx, run.ID); err == nil && rc.TotalEvents > 0 {
			receiptPtr = &rc
		}
	}
	meta := h.resolveSelectionMeta(ctx, run, receiptPtr)
	return runToGen(run, meta, receiptPtr)
}

func (h *Handler) resolveSelectionMeta(ctx context.Context, run bots.Run, receipt *ports.RunUsageReceipt) RunSelectionMeta {
	var meta RunSelectionMeta
	if h.selectionLookup != nil {
		if found, ok, err := h.selectionLookup.LookupRunSelection(ctx, run.ID); err == nil && ok {
			meta = found
		}
	}

	embedded := extractSelectionMetaFromUsage(run.Usage)
	mergeSelectionMeta(&meta, embedded)

	if meta.SelectionID == "" && receipt != nil {
		for _, item := range receipt.Items {
			if sid := strings.TrimSpace(item.SelectionID); sid != "" {
				meta.SelectionID = sid
				break
			}
		}
	}

	if h.selectionReceipts != nil && meta.SelectionID != "" {
		if rec, err := h.selectionReceipts.Get(ctx, meta.SelectionID); err == nil {
			mergeSelectionMeta(&meta, RunSelectionMeta{
				SelectionID:     rec.SelectionID,
				SelectionMode:   rec.ModeRequested,
				ProfileID:       rec.ProfileID,
				ResolvedModel:   rec.ResolvedTarget,
				ReasoningEffort: rec.ReasoningEffort,
			})
		}
	}

	if meta.ResolvedModel == "" && receipt != nil {
		for _, item := range receipt.Items {
			if isRouterDipUsageItem(item) {
				continue
			}
			if ref := strings.TrimSpace(item.ModelRef); ref != "" {
				if parsed, err := modelselect.ParseModelRef(ref); err == nil {
					meta.ResolvedModel = parsed.String()
					break
				}
				scope := "cloud"
				if item.HostedBy == ports.HostedByLocal {
					scope = "local"
				}
				if parsed, err := modelselect.ParseModelRef(scope + ":" + ref); err == nil {
					meta.ResolvedModel = parsed.String()
					break
				}
			}
		}
	}

	return sanitizeSelectionMeta(meta)
}

func isRouterDipUsageItem(item ports.UsageLedgerRecord) bool {
	if item.Kind == ports.UsageKindRouter || item.CallKind == ports.CallKindRouter {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(item.SKU), "jev-decision-dip") ||
		strings.EqualFold(strings.TrimSpace(item.Model), "jev-decision-dip") ||
		strings.Contains(strings.ToLower(strings.TrimSpace(item.ModelRef)), "jev-decision-dip") {
		return true
	}
	return false
}

func (h *Handler) collectRunDeviceEvents(ctx context.Context, runID string, sinceSeq int64, limit int) ([]devices.DeviceEvent, error) {
	if h.deviceEvents == nil {
		return nil, nil
	}
	var (
		cursor  string
		matched []devices.DeviceEvent
	)
	for pageNum := 0; pageNum < maxEventScanPages; pageNum++ {
		page, err := h.deviceEvents.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  maxStreamLimit,
		})
		if err != nil {
			return nil, err
		}
		for _, ev := range page.Items {
			if ev.Seq <= sinceSeq || ev.Type == cloudRunClaimEventType {
				continue
			}
			if eventMatchesRun(ev, runID) {
				matched = append(matched, ev)
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].Seq != matched[j].Seq {
			return matched[i].Seq < matched[j].Seq
		}
		return matched[i].DeviceID < matched[j].DeviceID
	})
	if len(matched) > limit {
		matched = matched[:limit]
	}
	return matched, nil
}

func (h *Handler) logOutcome(ctx context.Context, accountID, botID, runID, op, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("op", op),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

func parseCancelBody(w http.ResponseWriter, r *http.Request) ([]byte, string, bool, bool) {
	if r.Body == nil {
		return []byte("{}"), "", false, true
	}
	limited := io.LimitReader(r.Body, maxCancelBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("failed to read request body"))
		return nil, "", false, false
	}
	if len(raw) > maxCancelBodyBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body exceeds maximum allowed size"))
		return nil, "", false, false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []byte("{}"), "", false, true
	}

	var decoded any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
		return nil, "", false, false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unexpected trailing tokens in JSON body"))
		return nil, "", false, false
	}

	obj, ok := decoded.(map[string]any)
	if !ok {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/", Message: "request body must be a JSON object"})
		return nil, "", false, false
	}

	var reason string
	if rawReason, exists := obj["reason"]; exists && rawReason != nil {
		s, isStr := rawReason.(string)
		if !isStr {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/reason", Message: "reason must be a string"})
			return nil, "", false, false
		}
		if utf8.RuneCountInString(s) > maxCancelReasonLen {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/reason", Message: fmt.Sprintf("reason must be at most %d characters", maxCancelReasonLen)})
			return nil, "", false, false
		}
		reason = strings.TrimSpace(s)
	}

	var force bool
	if rawForce, exists := obj["force"]; exists && rawForce != nil {
		b, isBool := rawForce.(bool)
		if !isBool {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/force", Message: "force must be a boolean"})
			return nil, "", false, false
		}
		force = b
	}

	return trimmed, reason, force, true
}

func parseStreamParams(w http.ResponseWriter, r *http.Request, params gen.StreamRunEventsParams) (int64, int, bool) {
	var sinceSeq int64
	lastEventID := strings.TrimSpace(r.Header.Get(HeaderLastEventID))
	if lastEventID == "" && params.LastEventID != nil {
		lastEventID = strings.TrimSpace(*params.LastEventID)
	}
	if lastEventID != "" {
		v, err := strconv.ParseInt(lastEventID, 10, 64)
		if err != nil || v < 0 {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/header/Last-Event-ID", Message: "Last-Event-ID must be a non-negative integer sequence"})
			return 0, 0, false
		}
		sinceSeq = v
	} else if params.Cursor != nil && strings.TrimSpace(*params.Cursor) != "" {
		rawCursor := strings.TrimSpace(*params.Cursor)
		v, err := strconv.ParseInt(rawCursor, 10, 64)
		if err != nil || v < 0 {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/query/cursor", Message: "cursor must be a non-negative integer sequence"})
			return 0, 0, false
		}
		sinceSeq = v
	}

	limit := defaultStreamLimit
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > maxStreamLimit {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidLimit, fmt.Errorf("limit must be between 1 and %d", maxStreamLimit))
			return 0, 0, false
		}
		limit = *params.Limit
	}
	return sinceSeq, limit, true
}

func isTerminalStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "done", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}

func wantsJSONOnly(acceptHeader string) bool {
	trimmed := strings.TrimSpace(strings.ToLower(acceptHeader))
	if trimmed == "" || strings.Contains(trimmed, "text/event-stream") || strings.Contains(trimmed, "*/*") {
		return false
	}
	return strings.Contains(trimmed, "application/json")
}

func runToGen(run bots.Run, meta RunSelectionMeta, receipt *ports.RunUsageReceipt) gen.Run {
	id := run.ID
	botID := run.BotID
	convID := run.ConversationID
	origin := run.Origin
	status := run.Status
	fence := run.Fence
	startedAt := run.StartedAt.UTC()

	out := gen.Run{
		Id:             &id,
		BotId:          &botID,
		ConversationId: &convID,
		Origin:         &origin,
		Status:         &status,
		Fence:          &fence,
		StartedAt:      &startedAt,
	}
	if run.ParentRun != nil && strings.TrimSpace(*run.ParentRun) != "" {
		pr := strings.TrimSpace(*run.ParentRun)
		out.ParentRun = &pr
	}
	if run.EndedAt != nil && !run.EndedAt.IsZero() {
		ea := run.EndedAt.UTC()
		out.EndedAt = &ea
	}
	if meta.SelectionID != "" {
		v := meta.SelectionID
		out.SelectionId = &v
	}
	if meta.SelectionMode != "" {
		v := string(meta.SelectionMode)
		out.SelectionMode = &v
	}
	if meta.ProfileID != "" {
		v := meta.ProfileID
		out.ProfileId = &v
	}
	if meta.ResolvedModel != "" {
		v := meta.ResolvedModel
		out.ResolvedModel = &v
	}
	if meta.ReasoningEffort != "" {
		v := string(meta.ReasoningEffort)
		out.ReasoningEffort = &v
	}

	var usageVal any
	if run.Usage != nil && len(*run.Usage) > 0 {
		var parsed any
		if err := json.Unmarshal(*run.Usage, &parsed); err == nil {
			usageVal = parsed
		}
	}
	if receipt != nil && receipt.TotalEvents > 0 {
		summary := map[string]any{
			"total_events":                    receipt.TotalEvents,
			"total_tokens":                    tokenCountsToGen(receipt.TotalTokens),
			"total_billed_micros":             receipt.TotalBilledMicros,
			"total_estimated_provider_micros": receipt.TotalEstimatedProviderMicros,
			"cloud_billed":                    bucketToGen(receipt.CloudBilled),
			"byok":                            bucketToGen(receipt.BYOK),
			"local":                           bucketToGen(receipt.Local),
			"platform_included":               bucketToGen(receipt.PlatformIncluded),
		}
		if existingMap, ok := usageVal.(map[string]any); ok {
			merged := make(map[string]any, len(existingMap)+len(summary))
			for k, v := range existingMap {
				merged[k] = v
			}
			for k, v := range summary {
				merged[k] = v
			}
			usageVal = merged
		} else {
			usageVal = summary
		}
	}
	out.Usage = usageVal
	return out
}

func extractSelectionMetaFromUsage(raw *bots.JSON) RunSelectionMeta {
	if raw == nil || len(*raw) == 0 {
		return RunSelectionMeta{}
	}
	var m map[string]any
	if err := json.Unmarshal(*raw, &m); err != nil {
		return RunSelectionMeta{}
	}
	var out RunSelectionMeta
	if s, ok := m["selection_id"].(string); ok {
		out.SelectionID = strings.TrimSpace(s)
	}
	if s, ok := m["selection_mode"].(string); ok {
		out.SelectionMode = modelselect.SelectionMode(strings.TrimSpace(s))
	}
	if s, ok := m["profile_id"].(string); ok {
		out.ProfileID = strings.TrimSpace(s)
	}
	if s, ok := m["resolved_model"].(string); ok {
		out.ResolvedModel = strings.TrimSpace(s)
	}
	if s, ok := m["reasoning_effort"].(string); ok {
		out.ReasoningEffort = modelselect.ReasoningEffort(strings.TrimSpace(s))
	}
	return out
}

func mergeSelectionMeta(dst *RunSelectionMeta, src RunSelectionMeta) {
	if dst.SelectionID == "" {
		dst.SelectionID = strings.TrimSpace(src.SelectionID)
	}
	if dst.SelectionMode == "" {
		dst.SelectionMode = src.SelectionMode
	}
	if dst.ProfileID == "" {
		dst.ProfileID = strings.TrimSpace(src.ProfileID)
	}
	if dst.ResolvedModel == "" {
		dst.ResolvedModel = strings.TrimSpace(src.ResolvedModel)
	}
	if dst.ReasoningEffort == "" {
		dst.ReasoningEffort = src.ReasoningEffort
	}
}

func sanitizeSelectionMeta(in RunSelectionMeta) RunSelectionMeta {
	out := RunSelectionMeta{
		SelectionID: strings.TrimSpace(in.SelectionID),
		ProfileID:   strings.TrimSpace(in.ProfileID),
	}
	if in.SelectionMode.Valid() {
		out.SelectionMode = in.SelectionMode
	}
	if in.ReasoningEffort.Valid() {
		out.ReasoningEffort = in.ReasoningEffort
	}
	if trimmed := strings.TrimSpace(in.ResolvedModel); trimmed != "" {
		if parsed, err := modelselect.ParseModelRef(trimmed); err == nil {
			out.ResolvedModel = parsed.String()
		}
	}
	return out
}

func (m RunSelectionMeta) hasAny() bool {
	return m.SelectionID != "" || m.SelectionMode != "" || m.ProfileID != "" || m.ResolvedModel != "" || m.ReasoningEffort != ""
}

func eventMatchesRun(ev devices.DeviceEvent, runID string) bool {
	if len(ev.Payload) == 0 {
		return false
	}
	var payload struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(ev.Payload, &payload); err != nil {
		return false
	}
	return strings.TrimSpace(payload.RunID) == runID
}

func writeTerminalRunSSE(
	w http.ResponseWriter,
	run bots.Run,
	meta RunSelectionMeta,
	events []devices.DeviceEvent,
	sinceSeq int64,
) {
	rc := http.NewResponseController(w)
	flush := func() {
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
			return
		}
		_ = rc.Flush()
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Hugo-Version", buildinfo.FullVersion())
	w.WriteHeader(http.StatusOK)
	flush()

	// Emit CR-010 initial run metadata frame when starting from the beginning
	// of the stream so clients always observe canonical model selection details
	// even if no run.started event is present in device_events.
	if sinceSeq == 0 && meta.hasAny() {
		metaPayload := map[string]any{
			"run_id": run.ID,
			"status": run.Status,
		}
		if meta.SelectionID != "" {
			metaPayload["selection_id"] = meta.SelectionID
		}
		if meta.SelectionMode != "" {
			metaPayload["selection_mode"] = string(meta.SelectionMode)
		}
		if meta.ProfileID != "" {
			metaPayload["profile_id"] = meta.ProfileID
		}
		if meta.ResolvedModel != "" {
			metaPayload["resolved_model"] = meta.ResolvedModel
		}
		if meta.ReasoningEffort != "" {
			metaPayload["reasoning_effort"] = string(meta.ReasoningEffort)
		}
		if encoded, err := json.Marshal(metaPayload); err == nil {
			_, _ = fmt.Fprintf(w, "event: run.metadata\ndata: %s\n\n", encoded)
			flush()
		}
	}

	for _, ev := range events {
		data := enrichEventPayloadWithSelection(ev.Type, ev.Payload, meta)
		_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Type, data)
		flush()
	}
}

func enrichEventPayloadWithSelection(evType string, payload devices.JSONB, meta RunSelectionMeta) []byte {
	if evType != string(gen.EventTypeRunStarted) || !meta.hasAny() {
		if len(payload) == 0 {
			return []byte("{}")
		}
		return payload
	}
	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err != nil || obj == nil {
		return payload
	}
	if _, exists := obj["selection_id"]; !exists && meta.SelectionID != "" {
		obj["selection_id"] = meta.SelectionID
	}
	if _, exists := obj["selection_mode"]; !exists && meta.SelectionMode != "" {
		obj["selection_mode"] = string(meta.SelectionMode)
	}
	if _, exists := obj["profile_id"]; !exists && meta.ProfileID != "" {
		obj["profile_id"] = meta.ProfileID
	}
	if _, exists := obj["resolved_model"]; !exists && meta.ResolvedModel != "" {
		obj["resolved_model"] = meta.ResolvedModel
	}
	if _, exists := obj["reasoning_effort"]; !exists && meta.ReasoningEffort != "" {
		obj["reasoning_effort"] = string(meta.ReasoningEffort)
	}
	encoded, err := json.Marshal(obj)
	if err != nil {
		return payload
	}
	return encoded
}

func receiptToGen(r ports.RunUsageReceipt) gen.RunUsageReceipt {
	byCallKind := make(map[string]gen.RunUsageBucket, len(r.ByCallKind))
	for k, b := range r.ByCallKind {
		byCallKind[string(k)] = bucketToGen(b)
	}
	items := make([]gen.RunUsageItem, 0, len(r.Items))
	for _, it := range r.Items {
		items = append(items, ledgerRecordToGen(it))
	}
	return gen.RunUsageReceipt{
		RunId:                        r.RunID,
		CloudBilled:                  bucketToGen(r.CloudBilled),
		Byok:                         bucketToGen(r.BYOK),
		Local:                        bucketToGen(r.Local),
		PlatformIncluded:             bucketToGen(r.PlatformIncluded),
		ByCallKind:                   byCallKind,
		TotalEvents:                  r.TotalEvents,
		TotalTokens:                  tokenCountsToGen(r.TotalTokens),
		TotalBilledMicros:            r.TotalBilledMicros,
		TotalEstimatedProviderMicros: r.TotalEstimatedProviderMicros,
		Items:                        items,
	}
}

func bucketToGen(b ports.RunUsageBucket) gen.RunUsageBucket {
	out := gen.RunUsageBucket{
		EventCount:                  b.EventCount,
		Tokens:                      tokenCountsToGen(b.Tokens),
		ProviderCostMicros:          b.ProviderCostMicros,
		MarkupMicros:                b.MarkupMicros,
		BilledCostMicros:            b.BilledCostMicros,
		EstimatedProviderCostMicros: b.EstimatedProviderCostMicros,
	}
	if b.Seconds > 0 {
		v := b.Seconds
		out.Seconds = &v
	}
	if b.Bytes > 0 {
		v := b.Bytes
		out.Bytes = &v
	}
	return out
}

func tokenCountsToGen(t ports.TokenCounts) gen.UsageTokenCounts {
	out := gen.UsageTokenCounts{
		InputTokens:         t.InputTokens,
		UncachedInputTokens: t.UncachedInputTokens,
		CacheReadTokens:     t.CacheReadTokens,
		CacheWriteTokens:    t.CacheWriteTokens,
		OutputTokens:        t.OutputTokens,
		ReasoningTokens:     t.ReasoningTokens,
		TotalTokens:         t.TotalTokens,
	}
	if t.EmbeddingTokens > 0 {
		v := t.EmbeddingTokens
		out.EmbeddingTokens = &v
	}
	return out
}

func ledgerRecordToGen(it ports.UsageLedgerRecord) gen.RunUsageItem {
	out := gen.RunUsageItem{
		Id:                          it.ID,
		At:                          it.At.UTC(),
		Kind:                        string(it.Kind),
		CallKind:                    string(it.CallKind),
		HostedBy:                    string(it.HostedBy),
		BillingMode:                 string(it.HostedBy),
		Provider:                    it.Provider,
		Tokens:                      tokenCountsToGen(it.Tokens),
		LatencyMs:                   it.LatencyMS,
		Outcome:                     string(it.Outcome),
		ProviderCostMicros:          it.ProviderCostMicros,
		MarkupMicros:                it.MarkupMicros,
		BilledCostMicros:            it.BilledCostMicros,
		EstimatedProviderCostMicros: it.EstimatedProviderCostMicros,
	}
	if it.Model != "" {
		v := it.Model
		out.Model = &v
	}
	if it.ModelRef != "" {
		v := it.ModelRef
		out.ModelRef = &v
	}
	if it.SKU != "" {
		v := it.SKU
		out.Sku = &v
	}
	if it.UnitKind != "" {
		v := string(it.UnitKind)
		out.UnitKind = &v
	}
	if it.Quantity > 0 {
		v := it.Quantity
		out.Quantity = &v
	}
	if it.BotID != "" {
		v := it.BotID
		out.BotId = &v
	}
	if it.ConversationID != "" {
		v := it.ConversationID
		out.ConversationId = &v
	}
	if it.RunID != "" {
		v := it.RunID
		out.RunId = &v
	}
	if it.RootRunID != "" {
		v := it.RootRunID
		out.RootRunId = &v
	}
	if it.StepIndex != nil {
		v := *it.StepIndex
		out.StepIndex = &v
	}
	if it.SelectionID != "" {
		v := it.SelectionID
		out.SelectionId = &v
	}
	if it.AudioInputSeconds > 0 {
		v := it.AudioInputSeconds
		out.AudioInputSeconds = &v
	}
	if it.AudioOutputSeconds > 0 {
		v := it.AudioOutputSeconds
		out.AudioOutputSeconds = &v
	}
	if it.ImageCount > 0 {
		v := it.ImageCount
		out.ImageCount = &v
	}
	if it.Seconds > 0 {
		v := it.Seconds
		out.Seconds = &v
	}
	if it.Bytes > 0 {
		v := it.Bytes
		out.Bytes = &v
	}
	if it.RateCardVersion != "" {
		v := it.RateCardVersion
		out.RateCardVersion = &v
	}
	return out
}

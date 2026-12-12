// Package signin implements the Cloud API and bot-side local/command handlers
// for interactive browser sign-in handoffs (API-SIGNIN), CR-007 Live View
// handoffs, and CR-009 ephemeral MFA quick-entry & per-site MFA policies.
package signin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/browser/live"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// LogEvent is the structured log event name for API-SIGNIN operations.
	LogEvent = "api.api_signin"

	// Status constants matching sign_in_requests lifecycle.
	StatusPending   = "pending"
	StatusTakenOver = "taken_over"
	StatusFinished  = "finished"
	StatusCancelled = "cancelled"

	// Command types enqueued over ports.Commands for offline/async bot sync.
	CommandTypeSignInTakeOver = "signin.take_over"
	CommandTypeSignInFinish   = "signin.finish"
	CommandTypeSignInCancel   = "signin.cancel"

	// Repo registry keys used with app.App.Repos.
	RepoNameSignInRequests  = "sign_in_requests"
	RepoNameComputers       = "computers"
	RepoNameSignInLiveViews = "sign_in_live_views"
	RepoNameMFABroker       = "mfa.broker"

	maxHolderIDLen     = 128
	maxNoteOrReasonLen = 500
	maxDomainLen       = 253
	maxChallengeIDLen  = 128
	minMFACodeLen      = 4
	maxMFACodeLen      = 12
	minOTPWindowSec    = 1
	maxOTPWindowSec    = 600
	defaultOTPWindow   = 120
	minMFAAttempts     = 1
	maxMFAAttempts     = 10
	defaultMFAAttempts = 3
	maxSenderAllowlist = 50
	maxSenderEntryLen  = 256
	maxRequestBytes    = 1 << 20
)

// LiveViewStore abstracts KMS-backed sign_in_requests Live View metadata and
// on-demand URL decryption (satisfied by *browserbackends.SignInLiveViewRepo).
type LiveViewStore interface {
	GetLiveViewHandoff(ctx context.Context, signInID string, decryptURL bool) (ports.LiveViewHandoff, error)
	SetLiveViewHandoff(ctx context.Context, signInID string, handoff ports.LiveViewHandoff) error
}

// MFASitePolicyStore abstracts tenant-scoped mfa_site_policies persistence
// (satisfied by *prodcap.MFASitePolicyRepo).
type MFASitePolicyStore interface {
	ports.Repo[prodcapstore.MFASitePolicy]
	LookupByDomain(ctx context.Context, botID, domain string) (prodcapstore.MFASitePolicy, error)
}

// SignInStatusUpdater is an optional fast-path interface implemented by
// *computers.SignInRequestRepository to update status atomically.
type SignInStatusUpdater interface {
	UpdateStatus(ctx context.Context, id, status string) error
}

// CrossTenantChecker reports whether a record ID exists in another tenant's
// partition strictly for refusal-audit recording without leaking existence.
type CrossTenantChecker func(ctx context.Context, resource, id, callerAccountID string) bool

// DeviceResolver resolves the target device ID for a sign-in request when
// forwarding live through the tunnel or enqueueing durable commands.
type DeviceResolver func(ctx context.Context, req computers.SignInRequest) (string, error)

// LiveViewRefreshFunc mints a fresh short-lived signed provider Live View
// handoff when a caller requests refresh or the cached handoff is expired.
type LiveViewRefreshFunc func(ctx context.Context, req computers.SignInRequest, current ports.LiveViewHandoff) (ports.LiveViewHandoff, error)

// HandlerConfig configures a cloud or local Handler for API-SIGNIN operations.
type HandlerConfig struct {
	SignInRequests     ports.SignInRequestRepo[computers.SignInRequest]
	Computers          ports.ComputerRepo[computers.Computer]
	LiveViews          LiveViewStore
	MFAPolicies        MFASitePolicyStore
	MFABroker          portprodcap.MFABroker
	Commands           ports.Commands
	Forwarder          ports.Forwarder
	Bus                ports.Bus
	Clock              ports.Clock
	Logger             *slog.Logger
	Enforcer           *enforcer.Enforcer
	Auditor            enforcer.AuditRecorder
	IdempotencyRepo    ports.Repo[httpx.IdempotencyRecord]
	CrossTenantChecker CrossTenantChecker
	DeviceResolver     DeviceResolver
	LiveViewRefresh    LiveViewRefreshFunc
	ForbiddenSecrets   func(ctx context.Context) []string
	BotActions         BotActions
}

// Handler implements the seven OpenAPI signin and MFA endpoints declared in
// api/openapi/paths/signin.yaml using only generated api/gen types.
type Handler struct {
	signIns            ports.SignInRequestRepo[computers.SignInRequest]
	computers          ports.ComputerRepo[computers.Computer]
	liveViews          LiveViewStore
	mfaPolicies        MFASitePolicyStore
	mfaBroker          portprodcap.MFABroker
	commands           ports.Commands
	forwarder          ports.Forwarder
	bus                ports.Bus
	clock              ports.Clock
	logger             *slog.Logger
	enforcer           *enforcer.Enforcer
	auditor            enforcer.AuditRecorder
	idempotency        *httpx.IdempotencyMiddleware
	crossTenantChecker CrossTenantChecker
	deviceResolver     DeviceResolver
	liveViewRefresh    LiveViewRefreshFunc
	forbiddenSecrets   func(ctx context.Context) []string
	botActions         BotActions
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg HandlerConfig) *Handler {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	var idem *httpx.IdempotencyMiddleware
	if cfg.IdempotencyRepo != nil {
		idem = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.IdempotencyRepo,
			Clock: clk,
		})
	}
	return &Handler{
		signIns:            cfg.SignInRequests,
		computers:          cfg.Computers,
		liveViews:          cfg.LiveViews,
		mfaPolicies:        cfg.MFAPolicies,
		mfaBroker:          cfg.MFABroker,
		commands:           cfg.Commands,
		forwarder:          cfg.Forwarder,
		bus:                cfg.Bus,
		clock:              clk,
		logger:             logger,
		enforcer:           cfg.Enforcer,
		auditor:            cfg.Auditor,
		idempotency:        idem,
		crossTenantChecker: cfg.CrossTenantChecker,
		deviceResolver:     cfg.DeviceResolver,
		liveViewRefresh:    cfg.LiveViewRefresh,
		forbiddenSecrets:   cfg.ForbiddenSecrets,
		botActions:         cfg.BotActions,
	}
}

type signinServer struct {
	gen.ServerInterface
	handler *Handler
}

// WrapServer composes h onto base so the seven signin and MFA OpenAPI
// operations are served by h while all other operations delegate to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	return &signinServer{
		ServerInterface: base,
		handler:         h,
	}
}

func (s *signinServer) ListSignInRequests(w http.ResponseWriter, r *http.Request, params gen.ListSignInRequestsParams) {
	s.handler.ListSignInRequests(w, r, params)
}

func (s *signinServer) TakeOverSignIn(w http.ResponseWriter, r *http.Request, requestId string, params gen.TakeOverSignInParams) {
	s.handler.TakeOverSignIn(w, r, requestId, params)
}

func (s *signinServer) FinishSignIn(w http.ResponseWriter, r *http.Request, requestId string, params gen.FinishSignInParams) {
	s.handler.FinishSignIn(w, r, requestId, params)
}

func (s *signinServer) CancelSignIn(w http.ResponseWriter, r *http.Request, requestId string, params gen.CancelSignInParams) {
	s.handler.CancelSignIn(w, r, requestId, params)
}

func (s *signinServer) SubmitSignInMFACode(w http.ResponseWriter, r *http.Request, requestId string, params gen.SubmitSignInMFACodeParams) {
	s.handler.SubmitSignInMFACode(w, r, requestId, params)
}

func (s *signinServer) ListMFASitePolicies(w http.ResponseWriter, r *http.Request, params gen.ListMFASitePoliciesParams) {
	s.handler.ListMFASitePolicies(w, r, params)
}

func (s *signinServer) PutMFASitePolicy(w http.ResponseWriter, r *http.Request, params gen.PutMFASitePolicyParams) {
	s.handler.PutMFASitePolicy(w, r, params)
}

// ListSignInRequests implements GET /api/v1/sign-in-requests (`sign_in:read`).
// Reads from cloud repositories so it works while target bots are offline.
// Never decrypts or returns `live_view_url`.
func (h *Handler) ListSignInRequests(w http.ResponseWriter, r *http.Request, params gen.ListSignInRequestsParams) {
	ctx, acct, principal, ok := h.requireTenantAuth(w, r, "sign_in", "read")
	if !ok {
		return
	}
	if h.signIns == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("sign-in store unavailable"))
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	filter := make(map[string]string)
	if params.BotId != nil && strings.TrimSpace(*params.BotId) != "" {
		botID := strings.TrimSpace(*params.BotId)
		if !computers.IsValidULID(botID) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/query/bot_id", Message: "bot_id must be a valid 26-character ULID"})
			return
		}
		filter["bot_id"] = botID
	}
	if params.ComputerId != nil && strings.TrimSpace(*params.ComputerId) != "" {
		compID := strings.TrimSpace(*params.ComputerId)
		if !computers.IsValidULID(compID) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/query/computer_id", Message: "computer_id must be a valid 26-character ULID"})
			return
		}
		filter["computer_id"] = compID
	}
	if params.Status != nil && strings.TrimSpace(string(*params.Status)) != "" {
		st := strings.TrimSpace(string(*params.Status))
		if !isValidSignInStatus(st) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/query/status", Message: "status must be one of pending, taken_over, finished, cancelled"})
			return
		}
		filter["status"] = st
	}
	if params.Site != nil && strings.TrimSpace(*params.Site) != "" {
		filter["site"] = strings.TrimSpace(*params.Site)
	}

	page, err := h.signIns.List(ctx, ports.ListOpts{
		Cursor: pageParams.Cursor,
		Limit:  pageParams.Limit,
		Filter: filter,
	})
	if err != nil {
		h.logOp(ctx, acct, filter["bot_id"], "", "list_sign_in_requests", "error")
		if errors.Is(err, ports.ErrInvalidInput) && pageParams.Cursor != "" {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/query/cursor", Message: "invalid pagination cursor"})
			return
		}
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.SignInRequest, 0, len(page.Items))
	for _, row := range page.Items {
		// Explicitly pass decryptURL=false: live_view_url MUST NEVER appear in list responses.
		handoff := h.readLiveViewMetadata(ctx, row.ID, false)
		dto := mapSignInRequestDTO(row, handoff, false, "", false, nil)
		items = append(items, dto)
	}

	var resp gen.ListSignInRequests200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.Body.NextCursor = &nc
		httpx.WriteNextLink(w, r, page.NextCursor)
	}

	h.logOp(ctx, acct, filter["bot_id"], "", "list_sign_in_requests", "ok")
	_ = principal
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// TakeOverSignIn implements POST /api/v1/sign-in-requests/{requestId}/take-over (`sign_in:write`).
// Decrypts and returns short-lived signed `live_view_url` ONLY in this
// authenticated response after Casbin authorization and tenant ownership checks.
func (h *Handler) TakeOverSignIn(w http.ResponseWriter, r *http.Request, requestId string, _ gen.TakeOverSignInParams) {
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		h.handleTakeOverSignIn(w, r, requestId)
	})
}

func (h *Handler) handleTakeOverSignIn(w http.ResponseWriter, r *http.Request, requestId string) {
	ctx, acct, principal, ok := h.requireTenantAuth(w, r, "sign_in", "write")
	if !ok {
		return
	}
	if h.signIns == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("sign-in store unavailable"))
		return
	}

	requestId = strings.TrimSpace(requestId)
	if !computers.IsValidULID(requestId) {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/path/requestId", Message: "requestId must be a valid 26-character ULID"})
		return
	}

	var input gen.SignInTakeOverInput
	rawBody, err := readAndDecodeJSON(r, &input, false)
	if err != nil {
		h.writeDecodeError(w, r, err)
		return
	}
	if fieldErr := validateTakeOverInput(input); fieldErr != nil {
		httpx.FromError(w, r, fieldErr)
		return
	}

	row, found := h.getSignInOrReject(w, r, ctx, acct, principal, "sign_in", "write", requestId)
	if !found {
		return
	}
	if row.Status == StatusFinished || row.Status == StatusCancelled {
		h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("sign-in request is already closed"))
		return
	}

	holder := principal.Subject
	if input.HolderId != nil && strings.TrimSpace(*input.HolderId) != "" {
		holder = strings.TrimSpace(*input.HolderId)
	}
	if holder == "" {
		holder = "user:unknown"
	}

	handoff, handoffErr := h.readLiveViewWithDecrypt(ctx, row.ID, true)
	if handoffErr != nil && !errors.Is(handoffErr, ports.ErrNotFound) {
		h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "live_view_decrypt_failed")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to prepare live-view handoff"))
		return
	}

	effectiveMode := handoff.Mode
	if input.HandoffMode != nil && strings.TrimSpace(string(*input.HandoffMode)) != "" {
		effectiveMode = ports.LiveViewHandoffMode(strings.TrimSpace(string(*input.HandoffMode)))
		handoff.Mode = effectiveMode
	}
	if effectiveMode == "" {
		effectiveMode = ports.LiveViewModeBoxScreencast
		handoff.Mode = effectiveMode
	}
	if handoff.BackendKind == "" {
		handoff.BackendKind = ports.BrowserBackendBoxChromeDP
	}

	now := h.clock.Now().UTC()
	forbidden := h.collectForbiddenSecrets(ctx)

	if effectiveMode == ports.LiveViewModeProviderLiveView {
		needRefresh := (input.RefreshLiveView != nil && *input.RefreshLiveView) ||
			strings.TrimSpace(handoff.URL) == "" ||
			handoff.ExpiresAt.IsZero() ||
			!handoff.ExpiresAt.After(now)
		if needRefresh && h.liveViewRefresh != nil {
			fresh, rerr := h.liveViewRefresh(ctx, row, handoff)
			if rerr != nil {
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "live_view_refresh_failed")
				httpx.FromError(w, r, rerr)
				return
			}
			handoff = fresh
			if h.liveViews != nil {
				_ = h.liveViews.SetLiveViewHandoff(ctx, row.ID, handoff)
			}
		}
		if verr := live.ValidateLiveViewHandoff(handoff, now, forbidden...); verr != nil {
			switch {
			case errors.Is(verr, live.ErrCredentialLeak):
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "credential_leak_blocked")
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("live-view handoff rejected by security policy"))
				return
			case errors.Is(verr, live.ErrHandoffExpired):
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "live_view_expired")
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("provider live-view handoff has expired"))
				return
			default:
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "invalid_handoff")
				httpx.FromError(w, r, &httpx.FieldError{Field: "/handoff_mode", Message: "invalid provider live-view handoff"})
				return
			}
		}
	} else {
		// Box screencast and local host window never return a provider live_view_url;
		// validate any non-empty screencast metadata against expiry and credential leaks.
		if effectiveMode == ports.LiveViewModeLocalHostWindow {
			handoff.URL = ""
		}
		if verr := live.ValidateLiveViewHandoff(handoff, now, forbidden...); verr != nil {
			if errors.Is(verr, live.ErrCredentialLeak) {
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "credential_leak_blocked")
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("live-view handoff rejected by security policy"))
				return
			}
		}

		// Live screencast/host takeover requires an online bot when Forwarder is configured.
		if h.forwarder != nil {
			deviceID := h.resolveDeviceID(ctx, row)
			if deviceID != "" {
				fwdReq := cloneRequestWithBody(r, ctx, rawBody, acct, principal)
				if ferr := h.forwarder.Forward(w, fwdReq, deviceID); ferr != nil {
					if errors.Is(ferr, ports.ErrBotOffline) {
						h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "bot_offline")
						httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
						return
					}
					h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "forward_error")
					httpx.FromError(w, r, ferr)
					return
				}
				_ = h.updateSignInStatus(ctx, row, StatusTakenOver)
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "forwarded")
				return
			}
		}
	}

	if err := h.updateSignInStatus(ctx, row, StatusTakenOver); err != nil {
		h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "update_error")
		httpx.FromError(w, r, err)
		return
	}
	row.Status = StatusTakenOver

	if h.botActions != nil {
		if err := h.botActions.OnTakeOver(ctx, row, holder, input); err != nil {
			h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "bot_action_error")
			httpx.FromError(w, r, err)
			return
		}
	}

	var cmdCSeq *int64
	if h.commands != nil {
		if deviceID := h.resolveDeviceID(ctx, row); deviceID != "" {
			// Command payload NEVER includes decrypted live_view_url or secrets.
			payload, _ := json.Marshal(signInCommandPayload{
				RequestID:   row.ID,
				BotID:       row.BotID,
				ComputerID:  row.ComputerID,
				Site:        row.Site,
				Actor:       holder,
				HandoffMode: string(effectiveMode),
			})
			if cmd, err := h.commands.Enqueue(ctx, deviceID, CommandTypeSignInTakeOver, payload); err == nil {
				cseq := cmd.CSeq
				cmdCSeq = &cseq
			}
		}
	}

	includeURL := effectiveMode == ports.LiveViewModeProviderLiveView ||
		(effectiveMode == ports.LiveViewModeBoxScreencast && strings.TrimSpace(handoff.URL) != "")
	dto := mapSignInRequestDTO(row, handoff, includeURL, holder, false, cmdCSeq)

	h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "ok")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, dto)
}

// FinishSignIn implements POST /api/v1/sign-in-requests/{requestId}/finish (`sign_in:write`).
// Forwards live through the tunnel when online, or durably enqueues `signin.finish`
// and returns 202 Accepted when offline. Never returns `live_view_url`.
func (h *Handler) FinishSignIn(w http.ResponseWriter, r *http.Request, requestId string, _ gen.FinishSignInParams) {
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		h.handleCompleteSignIn(w, r, requestId, StatusFinished)
	})
}

// CancelSignIn implements POST /api/v1/sign-in-requests/{requestId}/cancel (`sign_in:write`).
// Forwards live through the tunnel when online, or durably enqueues `signin.cancel`
// and returns 202 Accepted when offline. Never returns `live_view_url`.
func (h *Handler) CancelSignIn(w http.ResponseWriter, r *http.Request, requestId string, _ gen.CancelSignInParams) {
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		h.handleCompleteSignIn(w, r, requestId, StatusCancelled)
	})
}

func (h *Handler) handleCompleteSignIn(w http.ResponseWriter, r *http.Request, requestId, targetStatus string) {
	opName := "finish_sign_in"
	cmdType := CommandTypeSignInFinish
	if targetStatus == StatusCancelled {
		opName = "cancel_sign_in"
		cmdType = CommandTypeSignInCancel
	}

	ctx, acct, principal, ok := h.requireTenantAuth(w, r, "sign_in", "write")
	if !ok {
		return
	}
	if h.signIns == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("sign-in store unavailable"))
		return
	}

	requestId = strings.TrimSpace(requestId)
	if !computers.IsValidULID(requestId) {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/path/requestId", Message: "requestId must be a valid 26-character ULID"})
		return
	}

	var (
		rawBody []byte
		err     error
		note    string
	)
	if targetStatus == StatusFinished {
		var input gen.SignInFinishInput
		rawBody, err = readAndDecodeJSON(r, &input, false)
		if err != nil {
			h.writeDecodeError(w, r, err)
			return
		}
		if fieldErr := validateFinishInput(input); fieldErr != nil {
			httpx.FromError(w, r, fieldErr)
			return
		}
		if input.Note != nil {
			note = strings.TrimSpace(*input.Note)
		}
	} else {
		var input gen.SignInCancelInput
		rawBody, err = readAndDecodeJSON(r, &input, false)
		if err != nil {
			h.writeDecodeError(w, r, err)
			return
		}
		if fieldErr := validateCancelInput(input); fieldErr != nil {
			httpx.FromError(w, r, fieldErr)
			return
		}
		if input.Reason != nil {
			note = strings.TrimSpace(*input.Reason)
		}
	}

	row, found := h.getSignInOrReject(w, r, ctx, acct, principal, "sign_in", "write", requestId)
	if !found {
		return
	}
	if row.Status == StatusFinished || row.Status == StatusCancelled {
		h.logOp(ctx, acct, row.BotID, "", opName, "conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("sign-in request is already closed"))
		return
	}

	deviceID := h.resolveDeviceID(ctx, row)
	queued := false

	if h.forwarder != nil && deviceID != "" {
		fwdReq := cloneRequestWithBody(r, ctx, rawBody, acct, principal)
		ferr := h.forwarder.Forward(w, fwdReq, deviceID)
		if ferr == nil {
			_ = h.updateSignInStatus(ctx, row, targetStatus)
			row.Status = targetStatus
			h.publishSignInFinished(ctx, acct, row)
			h.logOp(ctx, acct, row.BotID, "", opName, "forwarded")
			return
		}
		if !errors.Is(ferr, ports.ErrBotOffline) {
			h.logOp(ctx, acct, row.BotID, "", opName, "forward_error")
			httpx.FromError(w, r, ferr)
			return
		}
		// Bot is offline: durably queue command and return 202 Accepted if Commands is wired.
		if h.commands == nil {
			h.logOp(ctx, acct, row.BotID, "", opName, "bot_offline")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return
		}
		queued = true
	}

	if err := h.updateSignInStatus(ctx, row, targetStatus); err != nil {
		h.logOp(ctx, acct, row.BotID, "", opName, "update_error")
		httpx.FromError(w, r, err)
		return
	}
	row.Status = targetStatus

	if h.botActions != nil {
		var actionErr error
		if targetStatus == StatusFinished {
			actionErr = h.botActions.OnFinish(ctx, row, principal.Subject, note)
		} else {
			actionErr = h.botActions.OnCancel(ctx, row, principal.Subject, note)
		}
		if actionErr != nil {
			h.logOp(ctx, acct, row.BotID, "", opName, "bot_action_error")
			httpx.FromError(w, r, actionErr)
			return
		}
	}

	var cmdCSeq *int64
	if h.commands != nil && deviceID != "" {
		payload, _ := json.Marshal(signInCommandPayload{
			RequestID:  row.ID,
			BotID:      row.BotID,
			ComputerID: row.ComputerID,
			Site:       row.Site,
			Actor:      principal.Subject,
			Note:       note,
		})
		cmd, err := h.commands.Enqueue(ctx, deviceID, cmdType, payload)
		if err != nil {
			h.logOp(ctx, acct, row.BotID, "", opName, "enqueue_error")
			httpx.FromError(w, r, err)
			return
		}
		cseq := cmd.CSeq
		cmdCSeq = &cseq
	}

	h.publishSignInFinished(ctx, acct, row)

	// Explicitly pass decryptURL=false: live_view_url MUST NEVER appear on finish/cancel.
	handoff := h.readLiveViewMetadata(ctx, row.ID, false)
	dto := mapSignInRequestDTO(row, handoff, false, "", queued, cmdCSeq)

	statusCode := http.StatusOK
	outcome := "ok"
	if queued {
		statusCode = http.StatusAccepted
		outcome = "queued"
	}
	h.logOp(ctx, acct, row.BotID, "", opName, outcome)
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, statusCode, dto)
}

// SubmitSignInMFACode implements POST /api/v1/sign-in-requests/{requestId}/mfa-code
// (`signin:write`, CR-009 D-056). Streams the ephemeral code straight to
// MFABroker.SubmitHITLCode and immediately zeroizes the raw body and code bytes.
// Never persists, emits, echoes, or logs the submitted code.
func (h *Handler) SubmitSignInMFACode(w http.ResponseWriter, r *http.Request, requestId string, _ gen.SubmitSignInMFACodeParams) {
	ctx, acct, principal, ok := h.requireTenantAuth(w, r, "signin", "write")
	if !ok {
		return
	}
	if h.signIns == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("sign-in store unavailable"))
		return
	}

	requestId = strings.TrimSpace(requestId)
	if !computers.IsValidULID(requestId) {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/path/requestId", Message: "requestId must be a valid 26-character ULID"})
		return
	}

	var input gen.SignInMFACodeInput
	rawBody, err := readAndDecodeJSON(r, &input, true)
	defer clear(rawBody)
	if err != nil {
		h.writeDecodeError(w, r, err)
		return
	}

	// Copy code into mutable buffer and zeroize immediately on return.
	var codeBuf []byte
	if input.Code != nil {
		codeBuf = []byte(strings.TrimSpace(*input.Code))
		*input.Code = ""
	}
	defer clear(codeBuf)

	if fieldErr := validateMFACodeInput(codeBuf, input); fieldErr != nil {
		httpx.FromError(w, r, fieldErr)
		return
	}

	row, found := h.getSignInOrReject(w, r, ctx, acct, principal, "signin", "write", requestId)
	if !found {
		return
	}
	if row.Status == StatusFinished || row.Status == StatusCancelled {
		h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("sign-in request is already closed"))
		return
	}

	if h.mfaBroker == nil {
		if h.forwarder != nil {
			if deviceID := h.resolveDeviceID(ctx, row); deviceID != "" {
				fwdReq := cloneRequestWithBody(r, ctx, rawBody, acct, principal)
				if ferr := h.forwarder.Forward(w, fwdReq, deviceID); ferr != nil {
					if errors.Is(ferr, ports.ErrBotOffline) {
						h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "bot_offline")
						httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
						return
					}
					h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "forward_error")
					httpx.FromError(w, r, ferr)
					return
				}
				h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "forwarded")
				return
			}
		}
		h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "broker_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("MFA broker unavailable"))
		return
	}

	challengeID := row.ID
	if input.ChallengeId != nil && strings.TrimSpace(*input.ChallengeId) != "" {
		challengeID = strings.TrimSpace(*input.ChallengeId)
	}
	domain := normalizeDomain(row.Site)
	if input.Domain != nil && strings.TrimSpace(*input.Domain) != "" {
		domain = normalizeDomain(*input.Domain)
	}
	if domain == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/domain", Message: "domain is required"})
		return
	}

	sub := portprodcap.HITLCodeSubmission{
		AccountID:   acct,
		BotID:       row.BotID,
		Domain:      domain,
		ChallengeID: challengeID,
		Code:        string(codeBuf),
		SubmittedBy: principal.Subject,
	}
	clear(codeBuf)

	res, err := h.mfaBroker.SubmitHITLCode(ctx, sub)
	sub.Code = ""
	res.Code = ""
	if err != nil {
		switch {
		case errors.Is(err, portprodcap.ErrMFAAttemptCapExceeded):
			h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "attempt_cap_exceeded")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("MFA attempt cap exceeded; complete sign-in via live browser takeover"))
			return
		case errors.Is(err, portprodcap.ErrMFAWindowExpired):
			h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "window_expired")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("MFA challenge window expired"))
			return
		case errors.Is(err, ports.ErrBotOffline):
			h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "bot_offline")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return
		case errors.Is(err, ports.ErrInvalidInput):
			h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "invalid_input")
			httpx.FromError(w, r, &httpx.FieldError{Field: "/code", Message: "invalid MFA code submission"})
			return
		default:
			h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to submit MFA code"))
			return
		}
	}

	expiresAt := res.ExpiresAt.UTC()
	if expiresAt.IsZero() {
		expiresAt = h.clock.Now().UTC().Add(60 * time.Second)
	}
	strategy := string(res.Strategy)
	if strategy == "" {
		strategy = string(portprodcap.MFAStrategyHITLQuickEntry)
	}
	attempt := res.Attempt
	if attempt < 1 {
		attempt = 1
	}
	remaining := res.AttemptsRemaining
	if remaining < 0 {
		remaining = 0
	}

	out := gen.SignInMFACodeResult{
		RequestId:         row.ID,
		Strategy:          strategy,
		Accepted:          true,
		Attempt:           attempt,
		AttemptsRemaining: remaining,
		ExpiresAt:         expiresAt,
	}

	h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "ok")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, out)
}

// ListMFASitePolicies implements GET /api/v1/mfa/site-policies (`mfa_policy:read`).
// Reads from cloud repositories so it works while target bots are offline.
func (h *Handler) ListMFASitePolicies(w http.ResponseWriter, r *http.Request, params gen.ListMFASitePoliciesParams) {
	ctx, acct, _, ok := h.requireTenantAuth(w, r, "mfa_policy", "read")
	if !ok {
		return
	}
	if h.mfaPolicies == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("MFA site policy store unavailable"))
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	filter := make(map[string]string)
	if params.Domain != nil && strings.TrimSpace(*params.Domain) != "" {
		dom := normalizeDomain(*params.Domain)
		if !isValidHostname(dom) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/query/domain", Message: "domain must be a valid hostname"})
			return
		}
		filter["domain"] = dom
	}
	if params.BotId != nil && strings.TrimSpace(*params.BotId) != "" {
		botID := strings.TrimSpace(*params.BotId)
		if !computers.IsValidULID(botID) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/query/bot_id", Message: "bot_id must be a valid 26-character ULID"})
			return
		}
		filter["bot_id"] = botID
	}

	page, err := h.mfaPolicies.List(ctx, ports.ListOpts{
		Cursor: pageParams.Cursor,
		Limit:  pageParams.Limit,
		Filter: filter,
	})
	if err != nil {
		h.logOp(ctx, acct, filter["bot_id"], "", "list_mfa_site_policies", "error")
		if errors.Is(err, ports.ErrInvalidInput) && pageParams.Cursor != "" {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/query/cursor", Message: "invalid pagination cursor"})
			return
		}
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.MFASitePolicy, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, mapMFASitePolicyDTO(row))
	}

	var resp gen.ListMFASitePolicies200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.Body.NextCursor = &nc
		httpx.WriteNextLink(w, r, page.NextCursor)
	}

	h.logOp(ctx, acct, filter["bot_id"], "", "list_mfa_site_policies", "ok")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// PutMFASitePolicy implements PUT /api/v1/mfa/site-policies (`mfa_policy:admin`).
// Rejects plaintext TOTP seeds and unknown fields; stores only opaque
// `vault_totp_secret_id` references.
func (h *Handler) PutMFASitePolicy(w http.ResponseWriter, r *http.Request, _ gen.PutMFASitePolicyParams) {
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		h.handlePutMFASitePolicy(w, r)
	})
}

func (h *Handler) handlePutMFASitePolicy(w http.ResponseWriter, r *http.Request) {
	ctx, acct, principal, ok := h.requireTenantAuth(w, r, "mfa_policy", "admin")
	if !ok {
		return
	}
	if h.mfaPolicies == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("MFA site policy store unavailable"))
		return
	}

	var input gen.MFASitePolicyInput
	if _, err := readAndDecodeJSON(r, &input, true); err != nil {
		h.writeDecodeError(w, r, err)
		return
	}
	if fieldErr := validateMFASitePolicyInput(input); fieldErr != nil {
		httpx.FromError(w, r, fieldErr)
		return
	}

	domain := normalizeDomain(input.Domain)
	var botIDPtr *string
	botIDVal := ""
	if input.BotId != nil && strings.TrimSpace(*input.BotId) != "" {
		b := strings.TrimSpace(*input.BotId)
		botIDPtr = &b
		botIDVal = b
	}

	var vaultRefPtr *string
	if input.VaultTotpSecretId != nil && strings.TrimSpace(*input.VaultTotpSecretId) != "" {
		v := strings.TrimSpace(*input.VaultTotpSecretId)
		vaultRefPtr = &v
	}

	preferLocal := true
	if input.PreferLocalHostProfile != nil {
		preferLocal = *input.PreferLocalHostProfile
	}
	allowMail := false
	if input.AllowMailOtpMatch != nil {
		allowMail = *input.AllowMailOtpMatch
	}
	allowSMS := false
	if input.AllowSmsOtpMatch != nil {
		allowSMS = *input.AllowSmsOtpMatch
	}
	otpWindow := defaultOTPWindow
	if input.OtpWindowSec != nil {
		otpWindow = *input.OtpWindowSec
	}
	maxAttempts := defaultMFAAttempts
	if input.MaxAttempts != nil {
		maxAttempts = *input.MaxAttempts
	}

	allowlist := make([]string, 0)
	if input.OtpSenderAllowlist != nil {
		for _, entry := range *input.OtpSenderAllowlist {
			allowlist = append(allowlist, strings.TrimSpace(entry))
		}
	}
	allowlistRaw, err := json.Marshal(allowlist)
	if err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/otp_sender_allowlist", Message: "invalid otp_sender_allowlist"})
		return
	}

	policyID := ""
	if input.Id != nil && strings.TrimSpace(*input.Id) != "" {
		policyID = strings.TrimSpace(*input.Id)
		if _, gerr := h.mfaPolicies.Get(ctx, policyID); errors.Is(gerr, ports.ErrNotFound) {
			if h.crossTenantChecker != nil && h.crossTenantChecker(ctx, "mfa_site_policies", policyID, acct) {
				enforcer.RejectCrossTenant(w, r, principal, "mfa_policy", "admin", h.auditor, h.enforcer, h.logger)
				return
			}
		}
	} else {
		// Upsert existing policy matching (account_id, bot_id, domain) cleanly.
		if existing, found := h.findExactMFAPolicy(ctx, botIDPtr, domain); found {
			policyID = existing.ID
		} else {
			policyID = computers.NewULID()
		}
	}

	now := h.clock.Now().UTC()
	rec := prodcapstore.MFASitePolicy{
		ID:                     policyID,
		AccountID:              acct,
		BotID:                  botIDPtr,
		Domain:                 domain,
		PreferLocalHostProfile: preferLocal,
		VaultTOTPSecretID:      vaultRefPtr,
		AllowMailOTPMatch:      allowMail,
		AllowSMSOTPMatch:       allowSMS,
		OTPSenderAllowlist:     prodcapstore.JSONText(allowlistRaw),
		OTPWindowSec:           otpWindow,
		MaxAttempts:            maxAttempts,
		UpdatedAt:              now,
	}

	if err := h.mfaPolicies.Put(ctx, rec); err != nil {
		if errors.Is(err, ports.ErrConflict) && input.Id != nil {
			// Cross-tenant ID collision: never leak existence with 409; answer 404 + audit.
			enforcer.RejectCrossTenant(w, r, principal, "mfa_policy", "admin", h.auditor, h.enforcer, h.logger)
			return
		}
		h.logOp(ctx, acct, botIDVal, "", "put_mfa_site_policy", "error")
		httpx.FromError(w, r, err)
		return
	}

	dto := mapMFASitePolicyDTO(rec)
	h.logOp(ctx, acct, botIDVal, "", "put_mfa_site_policy", "ok")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, dto)
}

// --- Internal helpers ---

func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, fn http.HandlerFunc) {
	if h.idempotency == nil {
		fn(w, r)
		return
	}
	h.idempotency.Middleware(fn).ServeHTTP(w, r)
}

func (h *Handler) requireTenantAuth(w http.ResponseWriter, r *http.Request, obj, act string) (context.Context, string, enforcer.Principal, bool) {
	ctx := r.Context()
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	acct, hasAcct := ports.AccountFromContext(ctx)
	if !hasAcct && hasPrincipal && strings.TrimSpace(principal.AccountID) != "" {
		acct = strings.TrimSpace(principal.AccountID)
		ctx = ports.WithAccount(ctx, acct)
		hasAcct = true
	}
	if !hasAcct || strings.TrimSpace(acct) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return ctx, "", enforcer.Principal{}, false
	}

	// Defense-in-depth: if an Enforcer is attached and a Principal is present,
	// ensure Casbin allows `(sub, acct:<account_id>, obj, act)` even when the
	// handler is mounted directly without the outer middleware.
	if h.enforcer != nil && hasPrincipal {
		allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), obj, act)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return ctx, "", enforcer.Principal{}, false
		}
		if !allowed {
			if h.auditor != nil {
				_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
					At:        h.clock.Now().UTC(),
					AccountID: principal.AccountID,
					Actor:     principal.Subject,
					Obj:       obj,
					Act:       act,
					Target:    obj,
					Outcome:   "deny",
					Reason:    "forbidden",
					Status:    http.StatusForbidden,
				})
			}
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return ctx, "", enforcer.Principal{}, false
		}
	}

	return ctx, strings.TrimSpace(acct), principal, true
}

func (h *Handler) getSignInOrReject(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	principal enforcer.Principal,
	obj, act, requestID string,
) (computers.SignInRequest, bool) {
	row, err := h.signIns.Get(ctx, requestID)
	if err == nil {
		if row.AccountID != "" && row.AccountID != acct {
			enforcer.RejectCrossTenant(w, r, principal, obj, act, h.auditor, h.enforcer, h.logger)
			return computers.SignInRequest{}, false
		}
		return row, true
	}
	if errors.Is(err, ports.ErrNotFound) {
		if h.crossTenantChecker != nil && h.crossTenantChecker(ctx, "sign_in_requests", requestID, acct) {
			enforcer.RejectCrossTenant(w, r, principal, obj, act, h.auditor, h.enforcer, h.logger)
			return computers.SignInRequest{}, false
		}
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
		return computers.SignInRequest{}, false
	}
	httpx.FromError(w, r, err)
	return computers.SignInRequest{}, false
}

func (h *Handler) updateSignInStatus(ctx context.Context, row computers.SignInRequest, status string) error {
	if updater, ok := h.signIns.(SignInStatusUpdater); ok {
		return updater.UpdateStatus(ctx, row.ID, status)
	}
	row.Status = status
	return h.signIns.Put(ctx, row)
}

func (h *Handler) readLiveViewMetadata(ctx context.Context, signInID string, decryptURL bool) ports.LiveViewHandoff {
	handoff, err := h.readLiveViewWithDecrypt(ctx, signInID, decryptURL)
	if err != nil {
		return ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeBoxScreencast,
			BackendKind: ports.BrowserBackendBoxChromeDP,
		}
	}
	return handoff
}

func (h *Handler) readLiveViewWithDecrypt(ctx context.Context, signInID string, decryptURL bool) (ports.LiveViewHandoff, error) {
	if h.liveViews == nil {
		return ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeBoxScreencast,
			BackendKind: ports.BrowserBackendBoxChromeDP,
		}, nil
	}
	handoff, err := h.liveViews.GetLiveViewHandoff(ctx, signInID, decryptURL)
	if err != nil {
		return ports.LiveViewHandoff{}, err
	}
	if !decryptURL {
		handoff.URL = ""
	}
	if handoff.Mode == "" {
		handoff.Mode = ports.LiveViewModeBoxScreencast
	}
	if handoff.BackendKind == "" {
		handoff.BackendKind = ports.BrowserBackendBoxChromeDP
	}
	return handoff, nil
}

func (h *Handler) resolveDeviceID(ctx context.Context, row computers.SignInRequest) string {
	if h.deviceResolver != nil {
		if id, err := h.deviceResolver(ctx, row); err == nil && strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id)
		}
	}
	if h.computers != nil && row.ComputerID != "" {
		if comp, err := h.computers.Get(ctx, row.ComputerID); err == nil && comp.DeviceID != nil {
			if id := strings.TrimSpace(*comp.DeviceID); id != "" {
				return id
			}
		}
	}
	return ""
}

func (h *Handler) publishSignInFinished(ctx context.Context, _ string, row computers.SignInRequest) {
	if h.bus == nil {
		return
	}
	// Canonical SigninFinishedEvent carries zero live_view_url, cookies, MFA codes, or secrets.
	payload, err := json.Marshal(gen.SigninFinishedEvent{
		RequestID:  row.ID,
		Site:       row.Site,
		ComputerID: row.ComputerID,
		Status:     row.Status,
	})
	if err != nil {
		return
	}
	_ = h.bus.Publish(ctx, string(gen.EventTypeSigninFinished), payload)
}

func (h *Handler) findExactMFAPolicy(ctx context.Context, botID *string, domain string) (prodcapstore.MFASitePolicy, bool) {
	filter := map[string]string{"domain": domain}
	if botID != nil && *botID != "" {
		filter["bot_id"] = *botID
	}
	page, err := h.mfaPolicies.List(ctx, ports.ListOpts{Limit: 100, Filter: filter})
	if err != nil {
		return prodcapstore.MFASitePolicy{}, false
	}
	for _, item := range page.Items {
		if botID == nil && item.BotID == nil {
			return item, true
		}
		if botID != nil && item.BotID != nil && *botID == *item.BotID {
			return item, true
		}
	}
	return prodcapstore.MFASitePolicy{}, false
}

func (h *Handler) collectForbiddenSecrets(ctx context.Context) []string {
	if h.forbiddenSecrets == nil {
		return nil
	}
	return h.forbiddenSecrets(ctx)
}

func (h *Handler) logOp(ctx context.Context, accountID, botID, runID, op, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	// Structured api.api_signin log: never logs tokens, codes, URLs, secrets, cookies, or emails.
	h.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("op", op),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

func (h *Handler) writeDecodeError(w http.ResponseWriter, r *http.Request, err error) {
	var fieldErr *httpx.FieldError
	if errors.As(err, &fieldErr) {
		httpx.FromError(w, r, fieldErr)
		return
	}
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		httpx.FromError(w, r, err)
		return
	}
	httpx.FromError(w, r, &httpx.FieldError{Field: "", Message: "request body must be a valid JSON object"})
}

// --- DTO mappers (strictly api/gen types) ---

func mapSignInRequestDTO(
	row computers.SignInRequest,
	handoff ports.LiveViewHandoff,
	includeLiveViewURL bool,
	takeoverHolder string,
	queued bool,
	commandCSeq *int64,
) gen.SignInRequest {
	id := row.ID
	botID := row.BotID
	compID := row.ComputerID
	site := row.Site
	status := row.Status
	createdAt := row.CreatedAt.UTC()

	dto := gen.SignInRequest{
		Id:         &id,
		BotId:      &botID,
		ComputerId: &compID,
		Site:       &site,
		Reason:     row.Reason,
		Status:     &status,
		CreatedAt:  &createdAt,
	}
	if handoff.Mode != "" {
		mode := gen.SignInRequestHandoffMode(handoff.Mode)
		dto.HandoffMode = &mode
	}
	if handoff.BackendKind != "" {
		kind := gen.SignInRequestBackendKind(handoff.BackendKind)
		dto.BackendKind = &kind
	}
	if !handoff.ExpiresAt.IsZero() {
		exp := handoff.ExpiresAt.UTC()
		dto.LiveViewExpiresAt = &exp
	}
	// Security invariant (CR-007): live_view_url is ONLY set when includeLiveViewURL is true
	// (strictly inside authenticated takeOverSignIn responses).
	if includeLiveViewURL && strings.TrimSpace(handoff.URL) != "" {
		u := strings.TrimSpace(handoff.URL)
		dto.LiveViewUrl = &u
	}
	if strings.TrimSpace(takeoverHolder) != "" {
		h := strings.TrimSpace(takeoverHolder)
		dto.TakeoverHolder = &h
	}
	if queued {
		q := true
		dto.Queued = &q
	}
	if commandCSeq != nil {
		c := *commandCSeq
		dto.CommandCseq = &c
	}
	return dto
}

func mapMFASitePolicyDTO(row prodcapstore.MFASitePolicy) gen.MFASitePolicy {
	var allowlist []string
	if len(row.OTPSenderAllowlist) > 0 {
		_ = json.Unmarshal([]byte(row.OTPSenderAllowlist), &allowlist)
	}
	if allowlist == nil {
		allowlist = []string{}
	}
	hasVault := row.VaultTOTPSecretID != nil && strings.TrimSpace(*row.VaultTOTPSecretID) != ""
	var vaultRef *string
	if hasVault {
		v := strings.TrimSpace(*row.VaultTOTPSecretID)
		vaultRef = &v
	}
	return gen.MFASitePolicy{
		Id:                     row.ID,
		BotId:                  row.BotID,
		Domain:                 row.Domain,
		PreferLocalHostProfile: row.PreferLocalHostProfile,
		VaultTotpSecretId:      vaultRef,
		HasVaultTotp:           hasVault,
		AllowMailOtpMatch:      row.AllowMailOTPMatch,
		AllowSmsOtpMatch:       row.AllowSMSOTPMatch,
		OtpSenderAllowlist:     allowlist,
		OtpWindowSec:           row.OTPWindowSec,
		MaxAttempts:            row.MaxAttempts,
		UpdatedAt:              row.UpdatedAt.UTC(),
	}
}

// --- Request decoding and field validation ---

var forbiddenSecretKeys = map[string]struct{}{
	"password":     {},
	"passwd":       {},
	"cookie":       {},
	"cookies":      {},
	"totp_seed":    {},
	"totp_secret":  {},
	"secret":       {},
	"api_key":      {},
	"apikey":       {},
	"access_token": {},
	"private_key":  {},
}

func readAndDecodeJSON(r *http.Request, dst any, disallowUnknown bool) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, &httpx.FieldError{Field: "", Message: "request body is required"}
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxRequestBytes {
		clear(body)
		return nil, &http.MaxBytesError{Limit: maxRequestBytes}
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return body, &httpx.FieldError{Field: "", Message: "request body must be a JSON object"}
	}
	if trimmed[0] != '{' {
		return body, &httpx.FieldError{Field: "", Message: "request body must be a JSON object"}
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if disallowUnknown {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		if fieldErr := jsonDecodeFieldError(err); fieldErr != nil {
			return body, fieldErr
		}
		return body, &httpx.FieldError{Field: "", Message: "invalid JSON request body"}
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return body, &httpx.FieldError{Field: "", Message: "request body must contain a single JSON object"}
	}
	return body, nil
}

func jsonDecodeFieldError(err error) *httpx.FieldError {
	if err == nil {
		return nil
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		ptr := ""
		if typeErr.Field != "" {
			ptr = "/" + strings.ReplaceAll(typeErr.Field, ".", "/")
		}
		return &httpx.FieldError{
			Field:   ptr,
			Message: "field has invalid JSON type",
		}
	}
	msg := err.Error()
	const unknownPrefix = "json: unknown field "
	if idx := strings.Index(msg, unknownPrefix); idx >= 0 {
		rawField := strings.Trim(strings.TrimSpace(msg[idx+len(unknownPrefix):]), `"`)
		if rawField != "" {
			if _, secret := forbiddenSecretKeys[strings.ToLower(rawField)]; secret {
				return &httpx.FieldError{
					Field:   "/" + rawField,
					Message: "plaintext secrets and credentials are not accepted on this endpoint",
				}
			}
			return &httpx.FieldError{
				Field:   "/" + rawField,
				Message: "unknown field is not allowed",
			}
		}
	}
	return nil
}

func validateTakeOverInput(in gen.SignInTakeOverInput) *httpx.FieldError {
	if err := checkForbiddenAdditionalProps(in.AdditionalProperties); err != nil {
		return err
	}
	if in.HolderId != nil {
		h := strings.TrimSpace(*in.HolderId)
		if len(h) > maxHolderIDLen || containsControlChars(h) {
			return &httpx.FieldError{Field: "/holder_id", Message: "holder_id must be at most 128 printable characters"}
		}
	}
	if in.HandoffMode != nil {
		mode := ports.LiveViewHandoffMode(strings.TrimSpace(string(*in.HandoffMode)))
		if !mode.Valid() {
			return &httpx.FieldError{Field: "/handoff_mode", Message: "handoff_mode must be one of box_screencast, provider_live_view, local_host_window"}
		}
	}
	if in.Note != nil {
		note := strings.TrimSpace(*in.Note)
		if len(note) > maxNoteOrReasonLen || containsControlChars(note) {
			return &httpx.FieldError{Field: "/note", Message: "note must be at most 500 printable characters"}
		}
	}
	return nil
}

func validateFinishInput(in gen.SignInFinishInput) *httpx.FieldError {
	if err := checkForbiddenAdditionalProps(in.AdditionalProperties); err != nil {
		return err
	}
	if in.Note != nil {
		note := strings.TrimSpace(*in.Note)
		if len(note) > maxNoteOrReasonLen || containsControlChars(note) {
			return &httpx.FieldError{Field: "/note", Message: "note must be at most 500 printable characters"}
		}
	}
	return nil
}

func validateCancelInput(in gen.SignInCancelInput) *httpx.FieldError {
	if err := checkForbiddenAdditionalProps(in.AdditionalProperties); err != nil {
		return err
	}
	if in.Reason != nil {
		reason := strings.TrimSpace(*in.Reason)
		if len(reason) > maxNoteOrReasonLen || containsControlChars(reason) {
			return &httpx.FieldError{Field: "/reason", Message: "reason must be at most 500 printable characters"}
		}
	}
	return nil
}

func validateMFACodeInput(codeBuf []byte, in gen.SignInMFACodeInput) *httpx.FieldError {
	if len(codeBuf) == 0 {
		return &httpx.FieldError{Field: "/code", Message: "code is required"}
	}
	if len(codeBuf) < minMFACodeLen || len(codeBuf) > maxMFACodeLen {
		return &httpx.FieldError{Field: "/code", Message: "code must be between 4 and 12 alphanumeric characters"}
	}
	for _, b := range codeBuf {
		isDigit := b >= '0' && b <= '9'
		isUpper := b >= 'A' && b <= 'Z'
		isLower := b >= 'a' && b <= 'z'
		if !isDigit && !isUpper && !isLower {
			return &httpx.FieldError{Field: "/code", Message: "code must contain only ASCII alphanumeric characters"}
		}
	}
	if in.ChallengeId != nil {
		cid := strings.TrimSpace(*in.ChallengeId)
		if len(cid) > maxChallengeIDLen || containsControlChars(cid) {
			return &httpx.FieldError{Field: "/challenge_id", Message: "challenge_id must be at most 128 printable characters"}
		}
	}
	if in.Domain != nil && strings.TrimSpace(*in.Domain) != "" {
		dom := normalizeDomain(*in.Domain)
		if !isValidHostname(dom) {
			return &httpx.FieldError{Field: "/domain", Message: "domain must be a valid hostname"}
		}
	}
	return nil
}

func validateMFASitePolicyInput(in gen.MFASitePolicyInput) *httpx.FieldError {
	if in.Id != nil && strings.TrimSpace(*in.Id) != "" {
		if !computers.IsValidULID(strings.TrimSpace(*in.Id)) {
			return &httpx.FieldError{Field: "/id", Message: "id must be a valid 26-character ULID"}
		}
	}
	if in.BotId != nil && strings.TrimSpace(*in.BotId) != "" {
		if !computers.IsValidULID(strings.TrimSpace(*in.BotId)) {
			return &httpx.FieldError{Field: "/bot_id", Message: "bot_id must be a valid 26-character ULID"}
		}
	}
	dom := normalizeDomain(in.Domain)
	if dom == "" || !isValidHostname(dom) {
		return &httpx.FieldError{Field: "/domain", Message: "domain must be a valid hostname"}
	}
	if in.VaultTotpSecretId != nil && strings.TrimSpace(*in.VaultTotpSecretId) != "" {
		ref := strings.TrimSpace(*in.VaultTotpSecretId)
		if !computers.IsValidULID(ref) {
			return &httpx.FieldError{Field: "/vault_totp_secret_id", Message: "vault_totp_secret_id must be a 26-character Login Vault ULID reference (never a plaintext TOTP seed)"}
		}
	}
	if in.OtpWindowSec != nil {
		if *in.OtpWindowSec < minOTPWindowSec || *in.OtpWindowSec > maxOTPWindowSec {
			return &httpx.FieldError{Field: "/otp_window_sec", Message: "otp_window_sec must be between 1 and 600"}
		}
	}
	if in.MaxAttempts != nil {
		if *in.MaxAttempts < minMFAAttempts || *in.MaxAttempts > maxMFAAttempts {
			return &httpx.FieldError{Field: "/max_attempts", Message: "max_attempts must be between 1 and 10"}
		}
	}
	if in.OtpSenderAllowlist != nil {
		if len(*in.OtpSenderAllowlist) > maxSenderAllowlist {
			return &httpx.FieldError{Field: "/otp_sender_allowlist", Message: "otp_sender_allowlist may contain at most 50 entries"}
		}
		for i, entry := range *in.OtpSenderAllowlist {
			trimmed := strings.TrimSpace(entry)
			if trimmed == "" || len(trimmed) > maxSenderEntryLen || containsControlChars(trimmed) {
				return &httpx.FieldError{
					Field:   fmt.Sprintf("/otp_sender_allowlist/%d", i),
					Message: "sender allowlist entry must be a non-empty printable string",
				}
			}
		}
	}
	return nil
}

func checkForbiddenAdditionalProps(props map[string]any) *httpx.FieldError {
	if len(props) == 0 {
		return nil
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if _, forbidden := forbiddenSecretKeys[strings.ToLower(strings.TrimSpace(k))]; forbidden {
			return &httpx.FieldError{
				Field:   "/" + k,
				Message: "plaintext credentials, cookies, and secrets are never accepted on sign-in endpoints",
			}
		}
	}
	return nil
}

func isValidSignInStatus(s string) bool {
	switch s {
	case StatusPending, StatusTakenOver, StatusFinished, StatusCancelled:
		return true
	default:
		return false
	}
}

func normalizeDomain(d string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
}

func isValidHostname(d string) bool {
	if len(d) == 0 || len(d) > maxDomainLen {
		return false
	}
	if strings.Contains(d, "://") || strings.ContainsAny(d, "/\\ \t\r\n@:?") {
		return false
	}
	labels := strings.Split(d, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

func containsControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return true
		}
	}
	return false
}

func cloneRequestWithBody(r *http.Request, ctx context.Context, body []byte, acct string, principal enforcer.Principal) *http.Request {
	cloned := r.Clone(ctx)
	cloned.Body = io.NopCloser(bytes.NewReader(body))
	cloned.ContentLength = int64(len(body))
	if acct != "" {
		cloned.Header.Set("X-Hugo-Account", acct)
	}
	if principal.Subject != "" {
		cloned.Header.Set("X-Hugo-Actor", principal.Subject)
	}
	return cloned
}

// --- In-process fallback Ephemeral HITL MFA Broker (used until CAP-MFA-BROKER wires) ---

// EphemeralHITLMFABroker is a zero-persistence, in-memory prodcap.MFABroker
// that streams human-entered HITL codes while enforcing per-site anti-lockout
// attempt caps from mfa_site_policies. It never persists codes to Postgres,
// events, or logs.
type EphemeralHITLMFABroker struct {
	policies MFASitePolicyStore
	clock    ports.Clock

	mu       sync.Mutex
	attempts map[string]int
}

var _ portprodcap.MFABroker = (*EphemeralHITLMFABroker)(nil)

// NewEphemeralHITLMFABroker constructs an EphemeralHITLMFABroker backed by policies.
func NewEphemeralHITLMFABroker(policies MFASitePolicyStore, clk ports.Clock) *EphemeralHITLMFABroker {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &EphemeralHITLMFABroker{
		policies: policies,
		clock:    clk,
		attempts: make(map[string]int),
	}
}

func (b *EphemeralHITLMFABroker) ResolveStrategy(ctx context.Context, req portprodcap.MFAStrategyRequest) (portprodcap.MFAStrategyDecision, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return portprodcap.MFAStrategyDecision{}, err
	}
	return portprodcap.MFAStrategyDecision{
		Strategy:    portprodcap.MFAStrategyHITLQuickEntry,
		MaxAttempts: b.maxAttemptsFor(ctx, req.BotID, req.Domain),
	}, nil
}

func (b *EphemeralHITLMFABroker) GenerateTOTP(_ context.Context, _ portprodcap.TOTPRequest) (portprodcap.MFACodeResult, error) {
	return portprodcap.MFACodeResult{}, portprodcap.ErrMFAVaultSecretRequired
}

func (b *EphemeralHITLMFABroker) MatchScopedOTP(_ context.Context, _ portprodcap.ScopedOTPRequest) (portprodcap.MFACodeResult, error) {
	return portprodcap.MFACodeResult{}, portprodcap.ErrMFAChannelDisabled
}

func (b *EphemeralHITLMFABroker) SubmitHITLCode(ctx context.Context, req portprodcap.HITLCodeSubmission) (portprodcap.MFACodeResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return portprodcap.MFACodeResult{}, err
	}
	norm := normalizeDomain(req.Domain)
	if norm == "" || strings.TrimSpace(req.ChallengeID) == "" || strings.TrimSpace(req.Code) == "" {
		return portprodcap.MFACodeResult{}, fmt.Errorf("%w: domain, challenge_id, and code are required", ports.ErrInvalidInput)
	}
	maxAttempts := b.maxAttemptsFor(ctx, req.BotID, norm)
	key := acct + "|" + norm + "|" + strings.TrimSpace(req.ChallengeID)

	b.mu.Lock()
	current := b.attempts[key]
	if current >= maxAttempts {
		b.mu.Unlock()
		return portprodcap.MFACodeResult{}, portprodcap.ErrMFAAttemptCapExceeded
	}
	current++
	b.attempts[key] = current
	b.mu.Unlock()

	rem := maxAttempts - current
	if rem < 0 {
		rem = 0
	}
	return portprodcap.MFACodeResult{
		Strategy:          portprodcap.MFAStrategyHITLQuickEntry,
		ExpiresAt:         b.clock.Now().UTC().Add(60 * time.Second),
		Attempt:           current,
		AttemptsRemaining: rem,
	}, nil
}

func (b *EphemeralHITLMFABroker) maxAttemptsFor(ctx context.Context, botID, domain string) int {
	if b.policies != nil {
		if pol, err := b.policies.LookupByDomain(ctx, botID, domain); err == nil && pol.MaxAttempts > 0 {
			return pol.MaxAttempts
		}
	}
	return defaultMFAAttempts
}

// --- hugo-cloud composition root wiring (cmd/hugo-cloud/wire.go) ---

// WireApp wires the API-SIGNIN handlers (listSignInRequests, takeOverSignIn,
// finishSignIn, cancelSignIn, submitSignInMFACode, listMFASitePolicies,
// putMFASitePolicy) onto hugo-cloud's API App container.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var (
		coreDB      *gorm.DB
		coreDialect corestore.Dialect
	)
	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
			coreDB = cs.DB()
			coreDialect = cs.Dialect()
		}
	}

	var signInRepo ports.SignInRequestRepo[computers.SignInRequest]
	var compRepo ports.ComputerRepo[computers.Computer]
	if raw, ok := a.Repos.Lookup(RepoNameSignInRequests); ok {
		if r, ok := raw.(ports.SignInRequestRepo[computers.SignInRequest]); ok {
			signInRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup(RepoNameComputers); ok {
		if r, ok := raw.(ports.ComputerRepo[computers.Computer]); ok {
			compRepo = r
		}
	}
	if (signInRepo == nil || compRepo == nil) && coreDB != nil {
		if cStore, err := computers.NewStore(coreDB, computers.Dialect(coreDialect), computers.WithLogger(a.Logger)); err == nil {
			if signInRepo == nil {
				signInRepo = cStore.SignInRequests()
				a.Repos.Register(RepoNameSignInRequests, signInRepo)
			}
			if compRepo == nil {
				compRepo = cStore.Computers()
				a.Repos.Register(RepoNameComputers, compRepo)
			}
		}
	}

	var liveViewRepo LiveViewStore
	if raw, ok := a.Repos.Lookup(RepoNameSignInLiveViews); ok {
		if r, ok := raw.(LiveViewStore); ok {
			liveViewRepo = r
		}
	}
	if liveViewRepo == nil && coreDB != nil {
		opts := []browserbackends.StoreOption{
			browserbackends.WithLogger(a.Logger),
			browserbackends.WithClock(a.Clock),
		}
		if a.Secrets != nil {
			if wrapper, err := browserbackends.NewSecretKMSWrapper(a.Secrets, browserbackends.DefaultKMSKeySecretRef); err == nil {
				if cipher, cerr := browserbackends.NewEnvelopeCipher(wrapper); cerr == nil {
					opts = append(opts, browserbackends.WithCipher(cipher))
				}
			}
		}
		if bStore, err := browserbackends.NewStore(coreDB, browserbackends.Dialect(coreDialect), opts...); err == nil {
			liveViewRepo = bStore.SignInLiveViews()
			a.Repos.Register(RepoNameSignInLiveViews, liveViewRepo)
		}
	}

	var mfaPolicyRepo MFASitePolicyStore
	if raw, ok := a.Repos.Lookup(prodcapstore.RepoNameMFASitePolicies); ok {
		if r, ok := raw.(MFASitePolicyStore); ok {
			mfaPolicyRepo = r
		}
	}
	if mfaPolicyRepo == nil && coreDB != nil {
		if pStore, err := prodcapstore.NewFromGORM(coreDB, prodcapstore.Dialect(coreDialect), prodcapstore.WithLogger(a.Logger), prodcapstore.WithClock(a.Clock)); err == nil {
			mfaPolicyRepo = pStore.MFASitePolicies()
			a.Repos.Register(prodcapstore.RepoNameMFASitePolicies, mfaPolicyRepo)
		}
	}

	var mfaBroker portprodcap.MFABroker
	if raw, ok := a.Repos.Lookup(RepoNameMFABroker); ok {
		if b, ok := raw.(portprodcap.MFABroker); ok {
			mfaBroker = b
		}
	}
	if mfaBroker == nil {
		mfaBroker = NewEphemeralHITLMFABroker(mfaPolicyRepo, a.Clock)
		a.Repos.Register(RepoNameMFABroker, mfaBroker)
	}

	var enf *enforcer.Enforcer
	if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if e, ok := raw.(*enforcer.Enforcer); ok {
			enf = e
		}
	}
	var auditor enforcer.AuditRecorder
	if coreDB != nil {
		if appStore, err := approvals.OpenGORM(coreDB, approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
			auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
		}
	}

	var crossChecker CrossTenantChecker
	if coreDB != nil {
		crossChecker = gormCrossTenantChecker(coreDB)
	}

	if signInRepo == nil && mfaPolicyRepo == nil {
		return
	}

	handler := NewHandler(HandlerConfig{
		SignInRequests:     signInRepo,
		Computers:          compRepo,
		LiveViews:          liveViewRepo,
		MFAPolicies:        mfaPolicyRepo,
		MFABroker:          mfaBroker,
		Commands:           a.Commands,
		Forwarder:          a.Forwarder,
		Bus:                a.Bus,
		Clock:              a.Clock,
		Logger:             a.Logger,
		Enforcer:           enf,
		Auditor:            auditor,
		IdempotencyRepo:    a.Repos.Idempotency,
		CrossTenantChecker: crossChecker,
	})
	a.Server = WrapServer(a.Server, handler)
}

func gormCrossTenantChecker(db *gorm.DB) CrossTenantChecker {
	return func(ctx context.Context, resource, id, callerAccountID string) bool {
		if db == nil || !computers.IsValidULID(id) {
			return false
		}
		var table string
		switch resource {
		case "sign_in_requests":
			table = "sign_in_requests"
		case "mfa_site_policies":
			table = "mfa_site_policies"
		default:
			return false
		}
		var owner string
		err := db.WithContext(ctx).
			Table(table).
			Select("account_id").
			Where("id = ?", id).
			Limit(1).
			Scan(&owner).Error
		if err != nil {
			return false
		}
		owner = strings.TrimSpace(owner)
		return owner != "" && owner != strings.TrimSpace(callerAccountID)
	}
}

// Package signin implements the Cloud API and bot-side local/command handlers
// for interactive browser sign-in handoffs (API-SIGNIN), CR-007 Live View
// handoffs, and CR-009 ephemeral MFA quick-entry & per-site MFA policies.
package signin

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
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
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

	maxHolderIDLen          = 128
	maxNoteOrReasonLen      = 500
	maxDomainLen            = 253
	maxChallengeIDLen       = 128
	minMFACodeLen           = 4
	maxMFACodeLen           = 12
	minOTPWindowSec         = 1
	maxOTPWindowSec         = 600
	defaultOTPWindow        = 120
	minMFAAttempts          = 1
	maxMFAAttempts          = 10
	defaultMFAAttempts      = 3
	maxSenderAllowlist      = 50
	maxSenderEntryLen       = 256
	maxRequestBytes         = 1 << 20
	defaultMFAAttemptTTL    = 15 * time.Minute
	maxMFAAttemptEntries    = 10000
	defaultTakeoverTTL      = 2 * time.Hour
	maxTakeoverHolderSize   = 10000
	localOwnerCasbinSubject = "role:owner"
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
	// LocalMode marks a bot-side hugod handler where Casbin enforcement is
	// optional because authentication occurs at the local install-token or
	// authenticated TransportTunnel boundary. Cloud handlers leave LocalMode
	// false and ALWAYS fail closed if Enforcer or Principal is missing.
	LocalMode bool
	// App optionally binds the handler to hugo-cloud's *app.App so late-wired
	// ports (Forwarder, Commands, Bus, IdempotencyRepo, mfa.broker, Enforcer)
	// are resolved dynamically instead of being snapshotted at init time.
	App *app.App
}

type takeoverLease struct {
	accountID string
	holder    string
	updatedAt time.Time
}

type reqLockEntry struct {
	mu   sync.Mutex
	refs int
}

// Handler implements the seven OpenAPI signin and MFA endpoints declared in
// api/openapi/paths/signin.yaml using only generated api/gen types.
type Handler struct {
	app                *app.App
	localMode          bool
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
	idemMu             sync.Mutex
	idemRepoCached     ports.Repo[httpx.IdempotencyRecord]
	crossTenantChecker CrossTenantChecker
	deviceResolver     DeviceResolver
	liveViewRefresh    LiveViewRefreshFunc
	forbiddenSecrets   func(ctx context.Context) []string
	botActions         BotActions

	reqLockMu       sync.Mutex
	reqLocks        map[string]*reqLockEntry
	takeoverMu      sync.Mutex
	takeoverHolders map[string]takeoverLease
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
		app:                cfg.App,
		localMode:          cfg.LocalMode,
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
		idemRepoCached:     cfg.IdempotencyRepo,
		crossTenantChecker: cfg.CrossTenantChecker,
		deviceResolver:     cfg.DeviceResolver,
		liveViewRefresh:    cfg.LiveViewRefresh,
		forbiddenSecrets:   cfg.ForbiddenSecrets,
		botActions:         cfg.BotActions,
		reqLocks:           make(map[string]*reqLockEntry),
		takeoverHolders:    make(map[string]takeoverLease),
	}
}

type signinServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

// WrapServer composes h onto base so the seven signin and MFA OpenAPI
// operations are served by h while all other operations delegate to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newSigninServer(base, h, nil)
	s.resolve()
	return s
}

func newSigninServer(base gen.ServerInterface, h *Handler, a *app.App) *signinServer {
	if prev, ok := base.(*signinServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &signinServer{
		handler: h,
		base:    base,
		app:     a,
	}
}

func (s *signinServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *signinServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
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
	ctx, acct, _, ok := h.requireTenantAuth(w, r, "sign_in", "read")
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
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// TakeOverSignIn implements POST /api/v1/sign-in-requests/{requestId}/take-over (`sign_in:write`).
// Enforces Casbin authorization BEFORE any idempotency lookup, scopes idempotency
// keys to the authenticated principal, NEVER persists plaintext `live_view_url`
// in IdempotencyRepo, and decrypts/validates `live_view_url` dynamically ONLY
// for authenticated `provider_live_view` responses.
func (h *Handler) TakeOverSignIn(w http.ResponseWriter, r *http.Request, requestId string, _ gen.TakeOverSignInParams) {
	ctx, acct, principal, ok := h.requireTenantAuth(w, r, "sign_in", "write")
	if !ok {
		return
	}

	// Capture scrubbed response through principal-scoped idempotency so
	// plaintext live_view_url is NEVER stored in IdempotencyRepo.
	idem := h.resolveIdempotency()
	if idem == nil || r.Header.Get(httpx.HeaderIdempotencyKey) == "" {
		h.handleTakeOverSignIn(w, r.WithContext(ctx), ctx, acct, principal, requestId, true)
		return
	}

	scopedReq := cloneWithScopedIdempotencyKey(r.WithContext(ctx), principal.Subject)
	rec := httptest.NewRecorder()
	idem.Middleware(http.HandlerFunc(func(iw http.ResponseWriter, ir *http.Request) {
		// Write scrubbed DTO (LiveViewUrl=nil) to idempotency cache writer.
		h.handleTakeOverSignIn(iw, ir, ctx, acct, principal, requestId, false)
	})).ServeHTTP(rec, scopedReq)

	if rec.Code != http.StatusOK {
		copyRecorderToWriter(w, rec)
		return
	}

	var dto gen.SignInRequest
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		copyRecorderToWriter(w, rec)
		return
	}

	// Dynamically re-decrypt and re-validate provider_live_view URL on BOTH first
	// call and idempotent replay; never replay an expired or leaked URL.
	if dto.HandoffMode != nil && *dto.HandoffMode == gen.SignInRequestHandoffModeProviderLiveView {
		row, found := h.getSignInOrReject(w, r, ctx, acct, principal, "sign_in", "write", strings.TrimSpace(requestId))
		if !found {
			return
		}
		if row.Status == StatusFinished || row.Status == StatusCancelled {
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("sign-in request is already closed"))
			return
		}
		if existingHolder, known := h.getTakeoverHolder(acct, row.ID); !known || existingHolder != principal.Subject {
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("sign-in request is already taken over"))
			return
		}
		handoff, err := h.readLiveViewWithDecrypt(ctx, row.ID, true)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to prepare live-view handoff"))
			return
		}
		now := h.clock.Now().UTC()
		if verr := live.ValidateLiveViewHandoff(handoff, now, h.collectForbiddenSecrets(ctx)...); verr != nil {
			h.writeLiveViewValidationError(w, r, ctx, acct, row.BotID, verr)
			return
		}
		u := strings.TrimSpace(handoff.URL)
		dto.LiveViewUrl = &u
		if !handoff.ExpiresAt.IsZero() {
			exp := handoff.ExpiresAt.UTC()
			dto.LiveViewExpiresAt = &exp
		}
		copyNonLengthHeaders(w.Header(), rec.Header())
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, dto)
		return
	}

	copyNonLengthHeaders(w.Header(), rec.Header())
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(rec.Code)
	_, _ = w.Write(scrubLiveViewURLFromJSON(rec.Body.Bytes()))
}

func (h *Handler) handleTakeOverSignIn(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	principal enforcer.Principal,
	requestId string,
	includeLiveViewURLInResponse bool,
) {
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

	// Never allow holder_id spoofing: holder is strictly bound to authenticated principal.
	holder := strings.TrimSpace(principal.Subject)
	if holder == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return
	}
	if input.HolderId != nil && strings.TrimSpace(*input.HolderId) != "" {
		requestedHolder := strings.TrimSpace(*input.HolderId)
		if requestedHolder != holder && (principal.UserID == "" || requestedHolder != principal.UserID) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/holder_id", Message: "holder_id must match the authenticated caller"})
			return
		}
	}

	unlock := h.lockRequest(requestId)
	defer unlock()

	row, found := h.getSignInOrReject(w, r, ctx, acct, principal, "sign_in", "write", requestId)
	if !found {
		return
	}
	if row.Status == StatusFinished || row.Status == StatusCancelled {
		h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("sign-in request is already closed"))
		return
	}
	// Prevent concurrent/second-user hijack of an active takeover lease.
	if row.Status == StatusTakenOver {
		existingHolder, known := h.getTakeoverHolder(acct, row.ID)
		if !known || existingHolder != holder {
			h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "already_taken_over")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("sign-in request is already taken over"))
			return
		}
	}

	// Read stored Live View metadata without decrypting first to determine authoritative mode.
	metaHandoff, metaErr := h.readLiveViewWithDecrypt(ctx, row.ID, false)
	if metaErr != nil && !errors.Is(metaErr, ports.ErrNotFound) {
		h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "live_view_read_failed")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to prepare live-view handoff"))
		return
	}
	storedMode := metaHandoff.Mode
	if storedMode == "" {
		storedMode = ports.LiveViewModeBoxScreencast
		metaHandoff.Mode = storedMode
	}
	if metaHandoff.BackendKind == "" {
		metaHandoff.BackendKind = ports.BrowserBackendBoxChromeDP
	}

	// Reject incompatible caller handoff_mode overrides so callers cannot bypass
	// bot_offline checks or leak expired provider URLs through mode switching.
	if input.HandoffMode != nil && strings.TrimSpace(string(*input.HandoffMode)) != "" {
		requestedMode := ports.LiveViewHandoffMode(strings.TrimSpace(string(*input.HandoffMode)))
		if requestedMode != storedMode {
			h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "handoff_mode_mismatch")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("requested handoff_mode does not match sign-in request handoff mode"))
			return
		}
	}

	handoff := metaHandoff
	now := h.clock.Now().UTC()
	forbidden := h.collectForbiddenSecrets(ctx)

	if storedMode == ports.LiveViewModeProviderLiveView {
		// Decrypt KMS-protected URL strictly for provider_live_view takeOverSignIn.
		decrypted, decErr := h.readLiveViewWithDecrypt(ctx, row.ID, true)
		if decErr != nil {
			h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "live_view_decrypt_failed")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to prepare live-view handoff"))
			return
		}
		handoff = decrypted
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
				if serr := h.liveViews.SetLiveViewHandoff(ctx, row.ID, handoff); serr != nil {
					h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "live_view_save_failed")
					httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to store refreshed live-view handoff"))
					return
				}
			}
		}
		if verr := live.ValidateLiveViewHandoff(handoff, now, forbidden...); verr != nil {
			h.writeLiveViewValidationError(w, r, ctx, acct, row.BotID, verr)
			return
		}
	} else {
		// Non-provider modes (box_screencast, local_host_window) NEVER decrypt or return live_view_url.
		handoff.URL = ""
		if verr := live.ValidateLiveViewHandoff(handoff, now, forbidden...); verr != nil {
			h.writeLiveViewValidationError(w, r, ctx, acct, row.BotID, verr)
			return
		}

		// Live screencast/host takeover requires an online bot whenever Forwarder is configured.
		if fwd := h.resolveForwarder(); fwd != nil {
			deviceID := h.resolveDeviceID(ctx, row)
			if deviceID == "" {
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "bot_offline")
				httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
				return
			}
			fwdReq := cloneRequestWithBody(r, ctx, rawBody, acct, principal)
			fwdRec := httptest.NewRecorder()
			scw := &statusCaptureResponseWriter{ResponseWriter: fwdRec}
			if ferr := fwd.Forward(scw, fwdReq, deviceID); ferr != nil {
				if errors.Is(ferr, ports.ErrBotOffline) {
					h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "bot_offline")
					httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
					return
				}
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "forward_error")
				httpx.FromError(w, r, ferr)
				return
			}
			// Only transition cloud state if downstream bot answered 2xx!
			if scw.code() >= 200 && scw.code() < 300 {
				if uerr := h.updateSignInStatus(ctx, row, StatusTakenOver); uerr == nil {
					h.setTakeoverHolder(row.ID, acct, holder)
				}
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "forwarded")
				copyNonLengthHeaders(w.Header(), fwdRec.Header())
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(scw.code())
				// Non-provider mode MUST never leak or cache a live_view_url.
				_, _ = w.Write(scrubLiveViewURLFromJSON(fwdRec.Body.Bytes()))
			} else {
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "forward_downstream_error")
				copyRecorderToWriter(w, fwdRec)
			}
			return
		}
	}

	// Execute local bot action and durable command enqueue BEFORE persisting StatusTakenOver
	// so failed side effects never wedge the DB row in taken_over state.
	if h.botActions != nil {
		if err := h.botActions.OnTakeOver(ctx, row, holder, input); err != nil {
			h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "bot_action_error")
			httpx.FromError(w, r, err)
			return
		}
	}

	var cmdCSeq *int64
	if cmds := h.resolveCommands(); cmds != nil {
		if deviceID := h.resolveDeviceID(ctx, row); deviceID != "" {
			// Command payload NEVER includes decrypted live_view_url or secrets.
			payload, _ := json.Marshal(signInCommandPayload{
				RequestID:   row.ID,
				BotID:       row.BotID,
				ComputerID:  row.ComputerID,
				Site:        row.Site,
				Actor:       holder,
				HandoffMode: string(storedMode),
			})
			cmd, err := cmds.Enqueue(ctx, deviceID, CommandTypeSignInTakeOver, payload)
			if err != nil {
				h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "enqueue_error")
				httpx.FromError(w, r, err)
				return
			}
			cseq := cmd.CSeq
			cmdCSeq = &cseq
		}
	}

	if err := h.updateSignInStatus(ctx, row, StatusTakenOver); err != nil {
		h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "update_error")
		httpx.FromError(w, r, err)
		return
	}
	row.Status = StatusTakenOver
	h.setTakeoverHolder(row.ID, acct, holder)

	includeURL := includeLiveViewURLInResponse && storedMode == ports.LiveViewModeProviderLiveView
	dto := mapSignInRequestDTO(row, handoff, includeURL, holder, false, cmdCSeq)

	h.logOp(ctx, acct, row.BotID, "", "take_over_sign_in", "ok")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, dto)
}

// FinishSignIn implements POST /api/v1/sign-in-requests/{requestId}/finish (`sign_in:write`).
// Enforces Casbin authorization BEFORE principal-scoped idempotency, forwards live
// through the tunnel when online (checking downstream 2xx before mutating cloud status),
// or durably enqueues `signin.finish` BEFORE persisting terminal status and returns 202.
func (h *Handler) FinishSignIn(w http.ResponseWriter, r *http.Request, requestId string, _ gen.FinishSignInParams) {
	ctx, acct, principal, ok := h.requireTenantAuth(w, r, "sign_in", "write")
	if !ok {
		return
	}
	h.withScopedIdempotency(w, r.WithContext(ctx), principal, func(w http.ResponseWriter, r *http.Request) {
		h.handleCompleteSignIn(w, r, ctx, acct, principal, requestId, StatusFinished)
	})
}

// CancelSignIn implements POST /api/v1/sign-in-requests/{requestId}/cancel (`sign_in:write`).
// Enforces Casbin authorization BEFORE principal-scoped idempotency, forwards live
// through the tunnel when online (checking downstream 2xx before mutating cloud status),
// or durably enqueues `signin.cancel` BEFORE persisting terminal status and returns 202.
func (h *Handler) CancelSignIn(w http.ResponseWriter, r *http.Request, requestId string, _ gen.CancelSignInParams) {
	ctx, acct, principal, ok := h.requireTenantAuth(w, r, "sign_in", "write")
	if !ok {
		return
	}
	h.withScopedIdempotency(w, r.WithContext(ctx), principal, func(w http.ResponseWriter, r *http.Request) {
		h.handleCompleteSignIn(w, r, ctx, acct, principal, requestId, StatusCancelled)
	})
}

func (h *Handler) handleCompleteSignIn(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	principal enforcer.Principal,
	requestId, targetStatus string,
) {
	opName := "finish_sign_in"
	cmdType := CommandTypeSignInFinish
	if targetStatus == StatusCancelled {
		opName = "cancel_sign_in"
		cmdType = CommandTypeSignInCancel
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

	unlock := h.lockRequest(requestId)
	defer unlock()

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
	fwd := h.resolveForwarder()
	cmds := h.resolveCommands()

	if fwd != nil && deviceID != "" {
		fwdReq := cloneRequestWithBody(r, ctx, rawBody, acct, principal)
		scw := &statusCaptureResponseWriter{ResponseWriter: w}
		ferr := fwd.Forward(scw, fwdReq, deviceID)
		if ferr == nil {
			// Only persist terminal status and publish event when downstream succeeded (2xx).
			if scw.code() >= 200 && scw.code() < 300 {
				if uerr := h.updateSignInStatus(ctx, row, targetStatus); uerr == nil {
					row.Status = targetStatus
					h.clearTakeoverHolder(row.ID)
					h.publishSignInFinished(ctx, acct, row)
				}
				h.logOp(ctx, acct, row.BotID, "", opName, "forwarded")
			} else {
				h.logOp(ctx, acct, row.BotID, "", opName, "forward_downstream_error")
			}
			return
		}
		if !errors.Is(ferr, ports.ErrBotOffline) {
			h.logOp(ctx, acct, row.BotID, "", opName, "forward_error")
			httpx.FromError(w, r, ferr)
			return
		}
		// Bot is offline: durably queue command and return 202 Accepted if Commands is wired.
		if cmds == nil {
			h.logOp(ctx, acct, row.BotID, "", opName, "bot_offline")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return
		}
		queued = true
	}

	// Execute botActions and commands.Enqueue BEFORE committing terminal status so
	// transient failures never wedge the row into finished/cancelled.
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
	if cmds != nil && deviceID != "" {
		payload, _ := json.Marshal(signInCommandPayload{
			RequestID:  row.ID,
			BotID:      row.BotID,
			ComputerID: row.ComputerID,
			Site:       row.Site,
			Actor:      principal.Subject,
			Note:       note,
		})
		cmd, err := cmds.Enqueue(ctx, deviceID, cmdType, payload)
		if err != nil {
			h.logOp(ctx, acct, row.BotID, "", opName, "enqueue_error")
			httpx.FromError(w, r, err)
			return
		}
		cseq := cmd.CSeq
		cmdCSeq = &cseq
	}

	if err := h.updateSignInStatus(ctx, row, targetStatus); err != nil {
		h.logOp(ctx, acct, row.BotID, "", opName, "update_error")
		httpx.FromError(w, r, err)
		return
	}
	row.Status = targetStatus
	h.clearTakeoverHolder(row.ID)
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
// (`signin:write`, CR-009 D-056). Binds challenge_id and domain strictly to the
// stored SignInRequest, streams the ephemeral code to MFABroker.SubmitHITLCode
// (or forwards over the tunnel to the bot when Forwarder is wired and no cloud
// MFABroker is registered), and zeroizes raw body and code bytes immediately.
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

	// Strictly bind challenge_id and domain to the stored SignInRequest so callers
	// cannot spoof another site's policy or reset anti-lockout attempt counters.
	boundChallengeID := row.ID
	if input.ChallengeId != nil && strings.TrimSpace(*input.ChallengeId) != "" {
		if strings.TrimSpace(*input.ChallengeId) != boundChallengeID {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/challenge_id", Message: "challenge_id must match the sign-in request"})
			return
		}
	}
	boundDomain := siteToDomain(row.Site)
	if boundDomain == "" || !isValidHostname(boundDomain) {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/domain", Message: "sign-in request site is not a valid domain"})
		return
	}
	if input.Domain != nil && strings.TrimSpace(*input.Domain) != "" {
		if normalizeDomain(*input.Domain) != boundDomain {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/domain", Message: "domain must match the sign-in request site"})
			return
		}
	}

	// Precedence: explicit/registered MFABroker -> live tunnel Forwarder to bot -> 503.
	broker := h.resolveMFABroker()
	if broker == nil {
		if fwd := h.resolveForwarder(); fwd != nil {
			deviceID := h.resolveDeviceID(ctx, row)
			if deviceID == "" {
				h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "bot_offline")
				httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
				return
			}
			fwdReq := cloneRequestWithBody(r, ctx, rawBody, acct, principal)
			scw := &statusCaptureResponseWriter{ResponseWriter: w}
			if ferr := fwd.Forward(scw, fwdReq, deviceID); ferr != nil {
				if errors.Is(ferr, ports.ErrBotOffline) {
					h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "bot_offline")
					httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
					return
				}
				h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "forward_error")
				httpx.FromError(w, r, ferr)
				return
			}
			if scw.code() >= 200 && scw.code() < 300 {
				h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "forwarded")
			} else {
				h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "forward_downstream_error")
			}
			return
		}
		h.logOp(ctx, acct, row.BotID, "", "submit_mfa_code", "broker_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("MFA broker unavailable"))
		return
	}

	sub := portprodcap.HITLCodeSubmission{
		AccountID:   acct,
		BotID:       row.BotID,
		Domain:      boundDomain,
		ChallengeID: boundChallengeID,
		Code:        string(codeBuf),
		SubmittedBy: principal.Subject,
	}
	clear(codeBuf)

	res, err := broker.SubmitHITLCode(ctx, sub)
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
// Enforces Casbin authorization BEFORE principal-scoped idempotency; rejects
// plaintext TOTP seeds and unknown fields; stores only opaque ULID refs.
func (h *Handler) PutMFASitePolicy(w http.ResponseWriter, r *http.Request, _ gen.PutMFASitePolicyParams) {
	ctx, acct, principal, ok := h.requireTenantAuth(w, r, "mfa_policy", "admin")
	if !ok {
		return
	}
	h.withScopedIdempotency(w, r.WithContext(ctx), principal, func(w http.ResponseWriter, r *http.Request) {
		h.handlePutMFASitePolicy(w, r, ctx, acct, principal)
	})
}

func (h *Handler) handlePutMFASitePolicy(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	principal enforcer.Principal,
) {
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

	enf := h.resolveEnforcer()
	policyID := ""
	if input.Id != nil && strings.TrimSpace(*input.Id) != "" {
		policyID = strings.TrimSpace(*input.Id)
		if _, gerr := h.mfaPolicies.Get(ctx, policyID); errors.Is(gerr, ports.ErrNotFound) {
			if h.crossTenantChecker != nil && h.crossTenantChecker(ctx, "mfa_site_policies", policyID, acct) {
				enforcer.RejectCrossTenant(w, r, principal, "mfa_policy", "admin", h.auditor, enf, h.logger)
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
			enforcer.RejectCrossTenant(w, r, principal, "mfa_policy", "admin", h.auditor, enf, h.logger)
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

func (h *Handler) resolveEnforcer() *enforcer.Enforcer {
	if h.enforcer != nil {
		return h.enforcer
	}
	if h.app != nil && h.app.Repos != nil {
		if raw, ok := h.app.Repos.Lookup("authz.enforcer"); ok {
			if e, ok := raw.(*enforcer.Enforcer); ok && e != nil {
				return e
			}
		}
	}
	return nil
}

func (h *Handler) resolveForwarder() ports.Forwarder {
	if h.forwarder != nil {
		return h.forwarder
	}
	if h.app != nil {
		return h.app.Forwarder
	}
	return nil
}

func (h *Handler) resolveCommands() ports.Commands {
	if h.commands != nil {
		return h.commands
	}
	if h.app != nil {
		return h.app.Commands
	}
	return nil
}

func (h *Handler) resolveBus() ports.Bus {
	if h.bus != nil {
		return h.bus
	}
	if h.app != nil {
		return h.app.Bus
	}
	return nil
}

func (h *Handler) resolveMFABroker() portprodcap.MFABroker {
	if h.mfaBroker != nil {
		return h.mfaBroker
	}
	if h.app != nil && h.app.Repos != nil {
		if raw, ok := h.app.Repos.Lookup(RepoNameMFABroker); ok {
			if b, ok := raw.(portprodcap.MFABroker); ok && b != nil {
				return b
			}
		}
	}
	return nil
}

func (h *Handler) resolveIdempotency() *httpx.IdempotencyMiddleware {
	h.idemMu.Lock()
	defer h.idemMu.Unlock()
	if h.idempotency != nil && (h.app == nil || h.app.Repos == nil || h.app.Repos.Idempotency == nil || h.idemRepoCached == h.app.Repos.Idempotency) {
		return h.idempotency
	}
	if h.app == nil || h.app.Repos == nil || h.app.Repos.Idempotency == nil {
		return h.idempotency
	}
	h.idemRepoCached = h.app.Repos.Idempotency
	h.idempotency = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  h.app.Repos.Idempotency,
		Clock: h.clock,
	})
	return h.idempotency
}

func (h *Handler) withScopedIdempotency(w http.ResponseWriter, r *http.Request, principal enforcer.Principal, fn http.HandlerFunc) {
	idem := h.resolveIdempotency()
	if idem == nil || r.Header.Get(httpx.HeaderIdempotencyKey) == "" {
		fn(w, r)
		return
	}
	scopedReq := cloneWithScopedIdempotencyKey(r, principal.Subject)
	idem.Middleware(fn).ServeHTTP(w, scopedReq)
}

func cloneWithScopedIdempotencyKey(r *http.Request, subject string) *http.Request {
	trimmed, ok := normalizeIdempotencyKey(r.Header.Get(httpx.HeaderIdempotencyKey))
	if !ok {
		// Pass malformed key through untouched so httpx.IdempotencyMiddleware emits its canonical 400 problem.
		return r
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(subject) + "\x00" + trimmed))
	cloned := r.Clone(r.Context())
	cloned.Header = r.Header.Clone()
	cloned.Header.Set(httpx.HeaderIdempotencyKey, hex.EncodeToString(sum[:]))
	return cloned
}

func normalizeIdempotencyKey(raw string) (string, bool) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return "", false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return "", false
		}
	}
	return key, true
}

// requireTenantAuth fails closed on missing principal or missing cloud Casbin
// enforcer, binds caller principal.AccountID strictly to the resolved tenant
// account (returning 404 + refusal audit on any cross-tenant mismatch), and
// enforces Casbin in the matched tenant domain.
//
// In localMode (hugod) on non-tunnel transports (loopback/socket), when
// enforcer.Principal is absent, an authenticated install-token local owner
// (botapp.CallerFromContext with IsOwner=true and AccountFromContext) is
// mapped to Subject "user:local-owner" while unauthenticated requests and
// tunnel streams without enforcer.Principal still fail closed with 401.
func (h *Handler) requireTenantAuth(w http.ResponseWriter, r *http.Request, obj, act string) (context.Context, string, enforcer.Principal, bool) {
	ctx := r.Context()
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	localInstallOwner := false
	if (!hasPrincipal || strings.TrimSpace(principal.Subject) == "") && h.localMode && botapp.TransportFromContext(ctx) != botapp.TransportTunnel {
		if caller, ok := botapp.CallerFromContext(ctx); ok && caller.IsOwner && caller.Transport != botapp.TransportTunnel && strings.TrimSpace(caller.Actor) != "" {
			if localAcct, okAcct := ports.AccountFromContext(ctx); okAcct && strings.TrimSpace(localAcct) != "" {
				actor := strings.TrimSpace(caller.Actor)
				subject := actor
				if !strings.HasPrefix(subject, enforcer.UserSubjectPrefix) {
					subject = enforcer.UserSubjectPrefix + subject
				}
				principal = enforcer.Principal{
					Subject:    subject,
					UserID:     strings.TrimPrefix(subject, enforcer.UserSubjectPrefix),
					AccountID:  strings.TrimSpace(localAcct),
					AuthMethod: "install_token",
				}
				hasPrincipal = true
				localInstallOwner = true
				ctx = enforcer.WithPrincipal(ctx, principal)
			}
		}
	}
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return ctx, "", enforcer.Principal{}, false
	}

	pAcct := strings.TrimSpace(principal.AccountID)
	ctxAcct, hasAcct := ports.AccountFromContext(ctx)
	ctxAcct = strings.TrimSpace(ctxAcct)

	if pAcct == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return ctx, "", enforcer.Principal{}, false
	}

	enf := h.resolveEnforcer()

	// Cross-tenant domain mismatch between authenticated principal and context target account -> 404 + audit.
	if hasAcct && ctxAcct != "" && ctxAcct != pAcct {
		enforcer.RejectCrossTenant(w, r, principal, obj, act, h.auditor, enf, h.logger)
		return ctx, "", enforcer.Principal{}, false
	}
	// In cloud mode, also reject any mismatched X-Hugo-Account target header with 404 + audit.
	if !h.localMode {
		if hdrAcct := strings.TrimSpace(r.Header.Get(enforcer.HeaderTargetAccount)); hdrAcct != "" && hdrAcct != pAcct {
			enforcer.RejectCrossTenant(w, r, principal, obj, act, h.auditor, enf, h.logger)
			return ctx, "", enforcer.Principal{}, false
		}
	}

	acct := pAcct
	ctx = ports.WithAccount(ctx, acct)

	// Cloud handlers MUST fail closed when no Casbin enforcer is attached.
	if !h.localMode && enf == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return ctx, "", enforcer.Principal{}, false
	}

	if enf != nil {
		authzSubject := principal.Subject
		if localInstallOwner {
			// Local hugod install-token owner evaluates against policy.csv's role:owner
			// (matching internal/bot/api.Server.Authorize) while preserving principal.Subject
			// ("user:local-owner") for audit and takeover_holder attribution.
			authzSubject = localOwnerCasbinSubject
		}
		allowed, err := enf.Enforce(ctx, authzSubject, enforcer.DomainForAccount(acct), obj, act)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return ctx, "", enforcer.Principal{}, false
		}
		if !allowed {
			if h.auditor != nil {
				_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
					At:        h.clock.Now().UTC(),
					AccountID: acct,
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

	return ctx, acct, principal, true
}

func (h *Handler) lockRequest(requestID string) func() {
	h.reqLockMu.Lock()
	entry, ok := h.reqLocks[requestID]
	if !ok {
		entry = &reqLockEntry{}
		h.reqLocks[requestID] = entry
	}
	entry.refs++
	h.reqLockMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		h.reqLockMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(h.reqLocks, requestID)
		}
		h.reqLockMu.Unlock()
	}
}

func (h *Handler) getTakeoverHolder(accountID, requestID string) (string, bool) {
	now := h.clock.Now().UTC()
	h.takeoverMu.Lock()
	defer h.takeoverMu.Unlock()
	lease, ok := h.takeoverHolders[requestID]
	if !ok {
		return "", false
	}
	if lease.accountID != accountID {
		return "", false
	}
	if now.Sub(lease.updatedAt) > defaultTakeoverTTL {
		delete(h.takeoverHolders, requestID)
		return "", false
	}
	return lease.holder, true
}

func (h *Handler) setTakeoverHolder(requestID, accountID, holder string) {
	now := h.clock.Now().UTC()
	h.takeoverMu.Lock()
	defer h.takeoverMu.Unlock()
	if _, exists := h.takeoverHolders[requestID]; !exists && len(h.takeoverHolders) >= maxTakeoverHolderSize {
		for k, v := range h.takeoverHolders {
			if now.Sub(v.updatedAt) > defaultTakeoverTTL {
				delete(h.takeoverHolders, k)
			}
		}
		if len(h.takeoverHolders) >= maxTakeoverHolderSize {
			var oldestKey string
			var oldestAt time.Time
			for k, v := range h.takeoverHolders {
				if oldestKey == "" || v.updatedAt.Before(oldestAt) {
					oldestKey = k
					oldestAt = v.updatedAt
				}
			}
			if oldestKey != "" {
				delete(h.takeoverHolders, oldestKey)
			}
		}
	}
	h.takeoverHolders[requestID] = takeoverLease{
		accountID: accountID,
		holder:    holder,
		updatedAt: now,
	}
}

func (h *Handler) clearTakeoverHolder(requestID string) {
	h.takeoverMu.Lock()
	delete(h.takeoverHolders, requestID)
	h.takeoverMu.Unlock()
}

func (h *Handler) writeLiveViewValidationError(w http.ResponseWriter, r *http.Request, ctx context.Context, acct, botID string, verr error) {
	switch {
	case errors.Is(verr, live.ErrCredentialLeak):
		h.logOp(ctx, acct, botID, "", "take_over_sign_in", "credential_leak_blocked")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("live-view handoff rejected by security policy"))
	case errors.Is(verr, live.ErrHandoffExpired):
		h.logOp(ctx, acct, botID, "", "take_over_sign_in", "live_view_expired")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("provider live-view handoff has expired"))
	default:
		h.logOp(ctx, acct, botID, "", "take_over_sign_in", "invalid_handoff")
		httpx.FromError(w, r, &httpx.FieldError{Field: "/handoff_mode", Message: "invalid live-view handoff"})
	}
}

func (h *Handler) getSignInOrReject(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	acct string,
	principal enforcer.Principal,
	obj, act, requestID string,
) (computers.SignInRequest, bool) {
	enf := h.resolveEnforcer()
	row, err := h.signIns.Get(ctx, requestID)
	if err == nil {
		if row.AccountID != "" && row.AccountID != acct {
			enforcer.RejectCrossTenant(w, r, principal, obj, act, h.auditor, enf, h.logger)
			return computers.SignInRequest{}, false
		}
		return row, true
	}
	if errors.Is(err, ports.ErrNotFound) {
		if h.crossTenantChecker != nil && h.crossTenantChecker(ctx, "sign_in_requests", requestID, acct) {
			enforcer.RejectCrossTenant(w, r, principal, obj, act, h.auditor, enf, h.logger)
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
	bus := h.resolveBus()
	if bus == nil {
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
	_ = bus.Publish(ctx, string(gen.EventTypeSigninFinished), payload)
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

// statusCaptureResponseWriter intercepts the HTTP status written by Forwarder.Forward
// so cloud handlers only transition state on downstream 2xx responses.
type statusCaptureResponseWriter struct {
	http.ResponseWriter
	statusCode int
	wrote      bool
}

func (w *statusCaptureResponseWriter) WriteHeader(code int) {
	if !w.wrote {
		w.statusCode = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCaptureResponseWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.statusCode = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusCaptureResponseWriter) Flush() {
	if fl, ok := w.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (w *statusCaptureResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusCaptureResponseWriter) code() int {
	if !w.wrote {
		return 0
	}
	return w.statusCode
}

func copyNonLengthHeaders(dst, src http.Header) {
	for k, vals := range src {
		if strings.EqualFold(k, "Content-Length") {
			continue
		}
		dst.Del(k)
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func copyRecorderToWriter(w http.ResponseWriter, rec *httptest.ResponseRecorder) {
	copyNonLengthHeaders(w.Header(), rec.Header())
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

func scrubLiveViewURLFromJSON(body []byte) []byte {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return body
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return body
	}
	if _, has := m["live_view_url"]; !has {
		return body
	}
	delete(m, "live_view_url")
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}

func siteToDomain(site string) string {
	s := strings.TrimSpace(site)
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return normalizeDomain(u.Hostname())
		}
	}
	return normalizeDomain(s)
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
	// (strictly inside authenticated provider_live_view takeOverSignIn responses).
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
	cloned.Header = r.Header.Clone()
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

// --- Bounded in-process Ephemeral HITL MFA Broker (for local hugod & tests) ---

type mfaAttemptEntry struct {
	count     int
	expiresAt time.Time
}

// EphemeralHITLMFABroker is a zero-persistence, memory-bounded prodcap.MFABroker
// that streams human-entered HITL codes while enforcing per-site anti-lockout
// attempt caps from mfa_site_policies with TTL eviction. It never persists
// codes to Postgres, events, or logs.
type EphemeralHITLMFABroker struct {
	policies   MFASitePolicyStore
	clock      ports.Clock
	ttl        time.Duration
	maxEntries int

	mu       sync.Mutex
	attempts map[string]mfaAttemptEntry
}

var _ portprodcap.MFABroker = (*EphemeralHITLMFABroker)(nil)

// NewEphemeralHITLMFABroker constructs an EphemeralHITLMFABroker backed by policies.
func NewEphemeralHITLMFABroker(policies MFASitePolicyStore, clk ports.Clock) *EphemeralHITLMFABroker {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &EphemeralHITLMFABroker{
		policies:   policies,
		clock:      clk,
		ttl:        defaultMFAAttemptTTL,
		maxEntries: maxMFAAttemptEntries,
		attempts:   make(map[string]mfaAttemptEntry),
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
	cid := strings.TrimSpace(req.ChallengeID)
	if norm == "" || cid == "" || strings.TrimSpace(req.Code) == "" {
		return portprodcap.MFACodeResult{}, fmt.Errorf("%w: domain, challenge_id, and code are required", ports.ErrInvalidInput)
	}
	maxAttempts := b.maxAttemptsFor(ctx, req.BotID, norm)
	key := acct + "|" + norm + "|" + cid
	now := b.clock.Now().UTC()

	b.mu.Lock()
	b.evictExpiredLocked(now)
	entry, exists := b.attempts[key]
	if !entry.expiresAt.After(now) {
		entry = mfaAttemptEntry{}
		exists = false
	}
	if entry.count >= maxAttempts {
		b.mu.Unlock()
		return portprodcap.MFACodeResult{}, portprodcap.ErrMFAAttemptCapExceeded
	}
	if !exists && len(b.attempts) >= b.maxEntries {
		b.evictOldestLocked()
	}
	entry.count++
	entry.expiresAt = now.Add(b.ttl)
	b.attempts[key] = entry
	current := entry.count
	b.mu.Unlock()

	rem := maxAttempts - current
	if rem < 0 {
		rem = 0
	}
	return portprodcap.MFACodeResult{
		Strategy:          portprodcap.MFAStrategyHITLQuickEntry,
		ExpiresAt:         now.Add(60 * time.Second),
		Attempt:           current,
		AttemptsRemaining: rem,
	}, nil
}

func (b *EphemeralHITLMFABroker) evictExpiredLocked(now time.Time) {
	for k, v := range b.attempts {
		if !v.expiresAt.After(now) {
			delete(b.attempts, k)
		}
	}
}

func (b *EphemeralHITLMFABroker) evictOldestLocked() {
	var oldestKey string
	var oldestTime time.Time
	for k, v := range b.attempts {
		if oldestKey == "" || v.expiresAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.expiresAt
		}
	}
	if oldestKey != "" {
		delete(b.attempts, oldestKey)
	}
}

// AttemptEntryCount returns the active tracked attempt entries (for testing bounds/eviction).
func (b *EphemeralHITLMFABroker) AttemptEntryCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.attempts)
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
//
// Late-wired ports (Forwarder, Commands, Bus, IdempotencyRepo, mfa.broker,
// authz.enforcer) are resolved dynamically via a rather than snapshotted early,
// and signinServer chains cleanly onto existing a.Server or a.StrictServer
// without shadowing unrelated operations.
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

	// Do NOT register a local fallback mfa.broker here: let CAP-MFA-BROKER
	// register mfa.broker or let SubmitSignInMFACode forward live over a.Forwarder.
	handler := NewHandler(HandlerConfig{
		App:                a,
		SignInRequests:     signInRepo,
		Computers:          compRepo,
		LiveViews:          liveViewRepo,
		MFAPolicies:        mfaPolicyRepo,
		Clock:              a.Clock,
		Logger:             a.Logger,
		Auditor:            auditor,
		CrossTenantChecker: crossChecker,
	})

	srv := newSigninServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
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

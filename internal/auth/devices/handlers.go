package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// DefaultStartLinkRateRequests is the default per-IP rate limit for the
	// public startDeviceLink endpoint.
	DefaultStartLinkRateRequests = 30

	// DefaultStartLinkRateWindow is the window for DefaultStartLinkRateRequests.
	DefaultStartLinkRateWindow = time.Minute

	maxDeviceRequestBodyBytes = 64 * 1024
)

// HandlerConfig configures the HTTP Handler serving the six OpenAPI device
// operations (`listDevices`, `startDeviceLink`, `pollDeviceLink`,
// `approveDeviceLink`, `getDevice`, `revokeDevice`).
type HandlerConfig struct {
	Service              *Service
	Enforcer             *enforcer.Enforcer
	Auditor              enforcer.AuditRecorder
	StartLinkRateLimiter *httpx.RateLimiter
	IdempotencyRepo      ports.Repo[httpx.IdempotencyRecord]
	Logger               *slog.Logger
}

// Handler implements the generated OpenAPI device HTTP endpoints.
type Handler struct {
	service      *Service
	enforcer     *enforcer.Enforcer
	auditor      enforcer.AuditRecorder
	startLimiter *httpx.RateLimiter
	idempotency  *httpx.IdempotencyMiddleware
	logger       *slog.Logger
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg HandlerConfig) (*Handler, error) {
	if cfg.Service == nil {
		return nil, fmt.Errorf("%w: device service is required", ports.ErrInvalidInput)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = cfg.Service.logger
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	limiter := cfg.StartLinkRateLimiter
	if limiter == nil {
		limiter = httpx.NewRateLimiter(httpx.RateLimitConfig{
			Requests: DefaultStartLinkRateRequests,
			Window:   DefaultStartLinkRateWindow,
			Clock:    cfg.Service.clock,
			KeyFunc:  httpx.ClientIP,
		})
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:         idemRepo,
		Clock:        cfg.Service.clock,
		MaxBodyBytes: maxDeviceRequestBodyBytes,
	})
	return &Handler{
		service:      cfg.Service,
		enforcer:     cfg.Enforcer,
		auditor:      cfg.Auditor,
		startLimiter: limiter,
		idempotency:  idemMW,
		logger:       logger,
	}, nil
}

// ListDevices handles `GET /api/v1/devices` (`listDevices`).
func (h *Handler) ListDevices(w http.ResponseWriter, r *http.Request, _ gen.ListDevicesParams) {
	if _, ok := requireAuthenticatedAccount(w, r); !ok {
		return
	}
	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	page, err := h.service.ListDevices(r.Context(), pageParams.ListOpts(nil))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.Device, 0, len(page.Items))
	for _, d := range page.Items {
		items = append(items, DeviceToGen(d))
	}

	var resp gen.ListDevices200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.Body.NextCursor = &nc
		httpx.WriteNextLink(w, r, page.NextCursor)
	}

	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// StartDeviceLink handles `POST /api/v1/devices/link/start` (`startDeviceLink`).
func (h *Handler) StartDeviceLink(w http.ResponseWriter, r *http.Request, _ gen.StartDeviceLinkParams) {
	if h.startLimiter != nil {
		allowed, remaining, retryAfter := h.startLimiter.Allow(httpx.ClientIP(r))
		w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
		if !allowed {
			secs := max(1, int(math.Ceil(retryAfter.Seconds())))
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			w.Header().Set("Cache-Control", "no-store")
			httpx.ErrorContext(w, r.Context(), http.StatusTooManyRequests, httpx.CodeRateLimited, errors.New("rate limit exceeded"))
			return
		}
	}

	h.serveWithPublicIdempotency(w, r, "public:start:"+httpx.ClientIP(r), func(w http.ResponseWriter, r *http.Request) {
		var req gen.StartDeviceLinkJSONRequestBody
		if !decodeJSONBody(w, r, &req, false) {
			return
		}

		resp, err := h.service.StartDeviceLink(r.Context(), req)
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// PollDeviceLink handles `POST /api/v1/devices/link/poll` (`pollDeviceLink`).
//
// Every link refusal maps to the single canonical 401 problem+json body
// (`code: "invalid_credentials"`) required by docs/spec/AUTH-TENANCY.md §4.
func (h *Handler) PollDeviceLink(w http.ResponseWriter, r *http.Request, _ gen.PollDeviceLinkParams) {
	var req gen.PollDeviceLinkJSONRequestBody
	if !decodeJSONBody(w, r, &req, false) {
		return
	}

	resp, err := h.service.PollDeviceLink(r.Context(), req)
	if err != nil {
		switch {
		case errors.Is(err, ErrLinkRefused):
			writeLinkRefusal(w, r)
		case errors.Is(err, ErrLinkExpired):
			writeLinkExpired(w, r)
		default:
			httpx.FromError(w, r, err)
		}
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// ApproveDeviceLink handles `POST /api/v1/devices/link/approve` (`approveDeviceLink`).
func (h *Handler) ApproveDeviceLink(w http.ResponseWriter, r *http.Request, _ gen.ApproveDeviceLinkParams) {
	principal, ok := requireAuthenticatedAccount(w, r)
	if !ok {
		return
	}

	h.serveWithIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		var req gen.DeviceLinkApproveRequest
		if !decodeJSONBody(w, r, &req, false) {
			return
		}

		approvedBy := principal.UserID
		if approvedBy == "" {
			approvedBy = strings.TrimPrefix(principal.Subject, "user:")
		}

		resp, err := h.service.ApproveDeviceLink(r.Context(), approvedBy, req)
		if err != nil {
			if errors.Is(err, ErrLinkExpired) {
				writeLinkExpired(w, r)
				return
			}
			httpx.FromError(w, r, err)
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// GetDevice handles `GET /api/v1/devices/{deviceId}` (`getDevice`).
func (h *Handler) GetDevice(w http.ResponseWriter, r *http.Request, deviceId string) {
	principal, ok := requireAuthenticatedAccount(w, r)
	if !ok {
		return
	}

	dev, crossTenant, err := h.service.GetDevice(r.Context(), deviceId)
	if crossTenant {
		enforcer.RejectCrossTenant(w, r, principal, "device", "read", h.auditor, h.enforcer, h.logger)
		return
	}
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, DeviceToGen(dev))
}

// RevokeDevice handles `POST /api/v1/devices/{deviceId}/revoke` (`revokeDevice`).
func (h *Handler) RevokeDevice(w http.ResponseWriter, r *http.Request, deviceId string, _ gen.RevokeDeviceParams) {
	principal, ok := requireAuthenticatedAccount(w, r)
	if !ok {
		return
	}

	h.serveWithIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		var body gen.RevokeDeviceJSONRequestBody
		if !decodeJSONBody(w, r, &body, true) {
			return
		}

		var reason string
		if rawReason, exists := body["reason"]; exists && rawReason != nil {
			s, isStr := rawReason.(string)
			if !isStr {
				httpx.FromError(w, r, &httpx.FieldError{Field: "/reason", Message: "reason must be a string"})
				return
			}
			reason = s
		}

		actor := principal.Subject
		if actor == "" {
			actor = principal.UserID
		}

		dev, crossTenant, err := h.service.RevokeDevice(r.Context(), deviceId, actor, reason)
		if crossTenant {
			enforcer.RejectCrossTenant(w, r, principal, "device", "admin", h.auditor, h.enforcer, h.logger)
			return
		}
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, DeviceToGen(dev))
	})
}

func (h *Handler) serveWithIdempotency(w http.ResponseWriter, r *http.Request, fn http.HandlerFunc) {
	if h == nil || h.idempotency == nil || r.Header.Get(httpx.HeaderIdempotencyKey) == "" {
		fn(w, r)
		return
	}
	h.idempotency.Middleware(fn).ServeHTTP(w, r)
}

func (h *Handler) serveWithPublicIdempotency(w http.ResponseWriter, r *http.Request, scope string, fn http.HandlerFunc) {
	if h == nil || h.idempotency == nil || r.Header.Get(httpx.HeaderIdempotencyKey) == "" {
		fn(w, r)
		return
	}
	origCtx := r.Context()
	scopedReq := r.WithContext(ports.WithAccount(origCtx, scope))
	h.idempotency.Middleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fn(w, req.WithContext(origCtx))
	})).ServeHTTP(w, scopedReq)
}

// writeLinkRefusal emits the single canonical 401 problem+json body required by
// docs/spec/AUTH-TENANCY.md §4 for every link refusal.
func writeLinkRefusal(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusUnauthorized),
		Status:  http.StatusUnauthorized,
		Code:    httpx.CodeInvalidCredentials,
		Detail:  "invalid credentials",
		TraceID: httpx.TraceIDFromContext(r.Context()),
	})
}

func writeLinkExpired(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusGone),
		Status:  http.StatusGone,
		Code:    CodeLinkExpired,
		Detail:  "device link code has expired",
		TraceID: httpx.TraceIDFromContext(r.Context()),
	})
}

func requireAuthenticatedAccount(w http.ResponseWriter, r *http.Request) (enforcer.Principal, bool) {
	principal, ok := enforcer.PrincipalFromContext(r.Context())
	if !ok {
		writeLinkRefusal(w, r)
		return enforcer.Principal{}, false
	}
	if _, err := ports.RequireAccount(r.Context()); err != nil {
		writeLinkRefusal(w, r)
		return enforcer.Principal{}, false
	}
	return principal, true
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) bool {
	if r == nil || r.Body == nil {
		if allowEmpty {
			return true
		}
		httpx.ErrorContext(w, context.Background(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return false
	}
	reader := io.LimitReader(r.Body, maxDeviceRequestBodyBytes+1)
	raw, err := io.ReadAll(reader)
	if err != nil {
		if httpx.IsBodyTooLarge(err) {
			httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body exceeds maximum size"))
			return false
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("failed to read request body"))
		return false
	}
	if int64(len(raw)) > maxDeviceRequestBodyBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body exceeds maximum size"))
		return false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		if allowEmpty {
			return true
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return false
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if err := dec.Decode(dst); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must contain a single JSON object"))
		return false
	}
	return true
}

// devicesServer wraps a base gen.ServerInterface to serve the six device
// operations while delegating every other OpenAPI operation to base.
type devicesServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

// WrapServer composes h onto base so the six device operations are served by h
// while every other operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newDevicesServer(base, h, nil)
	s.resolve()
	return s
}

func newDevicesServer(base gen.ServerInterface, h *Handler, a *app.App) *devicesServer {
	if prev, ok := base.(*devicesServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &devicesServer{handler: h, base: base, app: a}
}

func (s *devicesServer) resolve() {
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

func (s *devicesServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *devicesServer) ListDevices(w http.ResponseWriter, r *http.Request, params gen.ListDevicesParams) {
	s.handler.ListDevices(w, r, params)
}

func (s *devicesServer) StartDeviceLink(w http.ResponseWriter, r *http.Request, params gen.StartDeviceLinkParams) {
	s.handler.StartDeviceLink(w, r, params)
}

func (s *devicesServer) PollDeviceLink(w http.ResponseWriter, r *http.Request, params gen.PollDeviceLinkParams) {
	s.handler.PollDeviceLink(w, r, params)
}

func (s *devicesServer) ApproveDeviceLink(w http.ResponseWriter, r *http.Request, params gen.ApproveDeviceLinkParams) {
	s.handler.ApproveDeviceLink(w, r, params)
}

func (s *devicesServer) GetDevice(w http.ResponseWriter, r *http.Request, deviceId string) {
	s.handler.GetDevice(w, r, deviceId)
}

func (s *devicesServer) RevokeDevice(w http.ResponseWriter, r *http.Request, deviceId string, params gen.RevokeDeviceParams) {
	s.handler.RevokeDevice(w, r, deviceId, params)
}

type coreAccountSlugResolver struct {
	accounts *corestore.AccountRepo
}

func (r coreAccountSlugResolver) ResolveAccountSlug(ctx context.Context, accountID string) (string, bool) {
	if r.accounts == nil || strings.TrimSpace(accountID) == "" {
		return "", false
	}
	acct, err := r.accounts.Get(ctx, accountID)
	if err != nil {
		return "", false
	}
	return acct.Slug, acct.Slug != ""
}

// WireApp wires the device store, tunnel challenge Verifier, device-link
// Service, and HTTP device endpoints into hugo-cloud from
// `cmd/hugo-cloud/wire.go` whenever `core.store` is registered.
//
// For both RoleAPI and RoleHub it registers `"devices.store"` and
// `"devices.verifier"` on `a.Repos` so TUN-HUB can verify Ed25519 tunnel
// handshake challenges against the shared database. On RoleAPI it additionally
// registers `"devices.service"` and wraps `a.Server` with the six device routes.
func WireApp(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	if a.Config.Role != app.RoleAPI && a.Config.Role != app.RoleHub {
		return
	}

	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	coreStore, ok := rawCore.(*corestore.Store)
	if !ok || coreStore == nil || coreStore.DB() == nil {
		return
	}

	dialect := storedevices.DialectPostgres
	if coreStore.Dialect() == corestore.DialectSQLite {
		dialect = storedevices.DialectSQLite
	}

	devStore, err := storedevices.NewStore(
		coreStore.DB(),
		dialect,
		storedevices.WithLogger(a.Logger),
		storedevices.WithClock(a.Clock),
	)
	if err != nil {
		logWireError(a.Logger, "wire_devices_store_failed")
		return
	}

	lookup := NewGORMDeviceLookup(coreStore.DB())
	verifier := NewVerifier(lookup, a.Logger)
	a.Repos.Register("devices.store", devStore)
	a.Repos.Register("devices.verifier", verifier)

	if a.Config.Role != app.RoleAPI {
		return
	}

	signingKey := resolveAppSessionSigningKey(context.Background(), a)
	svc, err := NewService(ServiceConfig{
		Devices:         devStore.Devices,
		Links:           devStore.DeviceLinks,
		Tx:              devStore.Tx,
		Lookup:          lookup,
		Bus:             a.Bus,
		Clock:           a.Clock,
		SigningKeyRaw:   signingKey,
		Env:             a.Config.Env,
		BaseURL:         a.Config.BaseURL,
		AccountResolver: coreAccountSlugResolver{accounts: coreStore.Accounts()},
		Logger:          a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "wire_devices_service_failed")
		return
	}

	var enf *enforcer.Enforcer
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		enf, _ = rawEnf.(*enforcer.Enforcer)
	}

	var auditor enforcer.AuditRecorder
	if appStore, appErr := approvals.OpenGORM(coreStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	handler, err := NewHandler(HandlerConfig{
		Service:         svc,
		Enforcer:        enf,
		Auditor:         auditor,
		IdempotencyRepo: a.Repos.Idempotency,
		Logger:          a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "wire_devices_handler_failed")
		return
	}

	a.Repos.Register("devices.service", svc)

	srv := newDevicesServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

func logWireError(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelError, "auth.auth_device_cred",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func resolveAppSessionSigningKey(ctx context.Context, a *app.App) string {
	if a == nil || a.Secrets == nil {
		return ""
	}
	if val, err := a.Secrets.Get(ctx, "env:SESSION_SIGNING_KEY"); err == nil {
		trimmed := strings.TrimSpace(val)
		if trimmed != "" && trimmed != "__GENERATE_HEX32__" {
			if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
				if gsmVal, gsmErr := a.Secrets.Get(ctx, trimmed); gsmErr == nil && strings.TrimSpace(gsmVal) != "" {
					return strings.TrimSpace(gsmVal)
				}
			} else {
				return trimmed
			}
		}
	}
	for _, key := range []string{"SESSION_SIGNING_KEY", "hugo-session-signing-key"} {
		if id, ok := a.Config.SecretIDs[key]; ok && strings.TrimSpace(id) != "" {
			ref := strings.TrimSpace(id)
			if !strings.HasPrefix(strings.ToLower(ref), string(ports.SecretSchemeGSM)+":") {
				ref = string(ports.SecretSchemeGSM) + ":" + ref
			}
			if gsmVal, err := a.Secrets.Get(ctx, ref); err == nil && strings.TrimSpace(gsmVal) != "" {
				return strings.TrimSpace(gsmVal)
			}
		}
	}
	return ""
}

package devices

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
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
	"gorm.io/gorm"
)

const (
	// DefaultStartLinkRateRequests is the default per-IP rate limit for the
	// public startDeviceLink endpoint.
	DefaultStartLinkRateRequests = 30

	// DefaultStartLinkRateWindow is the window for DefaultStartLinkRateRequests.
	DefaultStartLinkRateWindow = time.Minute

	maxDeviceRequestBodyBytes = 64 * 1024
	maxStartIdemEntries       = 4096
	maxIdempotencyKeyLen      = 128
)

// Authorizer evaluates tenant-scoped Casbin authorization decisions.
// Satisfied by both *enforcer.Enforcer and app.Enforcer.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// EnforcerResolver lazily resolves the active Casbin enforcer at request time.
type EnforcerResolver func() (Authorizer, *enforcer.Enforcer)

// HandlerConfig configures the HTTP Handler serving the six OpenAPI device
// operations (`listDevices`, `startDeviceLink`, `pollDeviceLink`,
// `approveDeviceLink`, `getDevice`, `revokeDevice`).
type HandlerConfig struct {
	Service              *Service
	DB                   *gorm.DB
	Enforcer             *enforcer.Enforcer
	Authorizer           Authorizer
	EnforcerResolver     EnforcerResolver
	Auditor              enforcer.AuditRecorder
	StartLinkRateLimiter *httpx.RateLimiter
	IdempotencyRepo      ports.Repo[httpx.IdempotencyRecord]
	Logger               *slog.Logger
}

type startLinkIdemKey struct {
	pkFingerprint string
	key           string
}

type startLinkIdemEntry struct {
	reqHash   string
	resp      gen.DeviceLinkStartResponse
	expiresAt time.Time
}

type startLinkInflight struct {
	done chan struct{}
}

type startLinkIdemCache struct {
	mu       sync.Mutex
	entries  map[startLinkIdemKey]startLinkIdemEntry
	inflight map[startLinkIdemKey]*startLinkInflight
	maxSize  int
}

func newStartLinkIdemCache(maxSize int) *startLinkIdemCache {
	if maxSize <= 0 {
		maxSize = maxStartIdemEntries
	}
	return &startLinkIdemCache{
		entries:  make(map[startLinkIdemKey]startLinkIdemEntry),
		inflight: make(map[startLinkIdemKey]*startLinkInflight),
		maxSize:  maxSize,
	}
}

func (c *startLinkIdemCache) pruneExpiredLocked(now time.Time) {
	for k, v := range c.entries {
		if !v.expiresAt.After(now) {
			delete(c.entries, k)
		}
	}
}

func (c *startLinkIdemCache) putLocked(k startLinkIdemKey, e startLinkIdemEntry, now time.Time) {
	c.pruneExpiredLocked(now)
	if _, exists := c.entries[k]; !exists && len(c.entries) >= c.maxSize {
		var oldestKey startLinkIdemKey
		var oldestExp time.Time
		first := true
		for ek, ev := range c.entries {
			if first || ev.expiresAt.Before(oldestExp) {
				oldestKey = ek
				oldestExp = ev.expiresAt
				first = false
			}
		}
		if !first {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[k] = e
}

// Handler implements the generated OpenAPI device HTTP endpoints.
type Handler struct {
	service          *Service
	db               *gorm.DB
	enforcer         *enforcer.Enforcer
	authorizer       Authorizer
	enforcerResolver EnforcerResolver
	auditor          enforcer.AuditRecorder
	startLimiter     *httpx.RateLimiter
	startIdem        *startLinkIdemCache
	idempotency      *httpx.IdempotencyMiddleware
	logger           *slog.Logger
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
		service:          cfg.Service,
		db:               cfg.DB,
		enforcer:         cfg.Enforcer,
		authorizer:       cfg.Authorizer,
		enforcerResolver: cfg.EnforcerResolver,
		auditor:          cfg.Auditor,
		startLimiter:     limiter,
		startIdem:        newStartLinkIdemCache(maxStartIdemEntries),
		idempotency:      idemMW,
		logger:           logger,
	}, nil
}

// ListDevices handles `GET /api/v1/devices` (`listDevices`).
func (h *Handler) ListDevices(w http.ResponseWriter, r *http.Request, _ gen.ListDevicesParams) {
	principal, _, _, ok := h.authorize(w, r, "listDevices")
	if !ok {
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
	h.enrichGenDevices(r.Context(), principal.AccountID, items)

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
//
// Idempotency for this public endpoint is scoped strictly to
// `(ed25519_public_key_fingerprint, Idempotency-Key)` in a bounded cache with
// TTL <= DefaultLinkTTL (never by client IP alone and never persisted in the
// tenant-scoped SQL idempotency table). Expired or already-consumed cached
// links are invalidated and re-minted automatically.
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

	var req gen.StartDeviceLinkJSONRequestBody
	rawBody, ok := decodeJSONBodyWithRaw(w, r, &req, false)
	if !ok {
		return
	}

	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" {
		resp, err := h.service.StartDeviceLink(r.Context(), req)
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	idemKey, validKey := validateIdempotencyKeyHeader(rawKey)
	if !validKey {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
			Pointer: "/header/Idempotency-Key",
		})
		return
	}

	pubRaw, err := extractOptionalStringField(req, "public_key")
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	pub, err := ParseEd25519PublicKey(derefString(pubRaw))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	pkSum := sha256.Sum256(pub)
	cacheKey := startLinkIdemKey{
		pkFingerprint: hex.EncodeToString(pkSum[:]),
		key:           idemKey,
	}
	reqHash := httpx.HashRequest(r.Method, canonicalRequestPath(r.URL), rawBody)

	h.serveStartDeviceLinkIdempotent(w, r, req, cacheKey, reqHash)
}

func (h *Handler) serveStartDeviceLinkIdempotent(
	w http.ResponseWriter,
	r *http.Request,
	req gen.StartDeviceLinkJSONRequestBody,
	cacheKey startLinkIdemKey,
	reqHash string,
) {
	ctx := r.Context()
	for {
		now := h.service.clock.Now().UTC()

		h.startIdem.mu.Lock()
		h.startIdem.pruneExpiredLocked(now)
		if inflight, busy := h.startIdem.inflight[cacheKey]; busy {
			h.startIdem.mu.Unlock()
			select {
			case <-inflight.done:
				continue
			case <-ctx.Done():
				httpx.FromError(w, r, ctx.Err())
				return
			}
		}
		entry, found := h.startIdem.entries[cacheKey]
		if found {
			h.startIdem.mu.Unlock()
			if entry.expiresAt.After(now) && h.service.IsLinkActive(ctx, entry.resp.DeviceCode) {
				if entry.reqHash != reqHash {
					w.Header().Set("Cache-Control", "no-store")
					httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeIdempotencyKeyReuse, errors.New("Idempotency-Key already used with a different request payload"))
					return
				}
				w.Header().Set("Cache-Control", "no-store")
				_ = httpx.WriteJSON(w, http.StatusOK, entry.resp)
				return
			}
			// Cached link expired or was consumed; invalidate and loop to re-mint.
			h.startIdem.mu.Lock()
			if cur, stillThere := h.startIdem.entries[cacheKey]; stillThere && cur.resp.DeviceCode == entry.resp.DeviceCode {
				delete(h.startIdem.entries, cacheKey)
			}
			h.startIdem.mu.Unlock()
			continue
		}

		// Claim in-flight slot so concurrent identical retries deduplicate.
		slot := &startLinkInflight{done: make(chan struct{})}
		h.startIdem.inflight[cacheKey] = slot
		h.startIdem.mu.Unlock()

		resp, err := h.service.StartDeviceLink(ctx, req)

		h.startIdem.mu.Lock()
		if err == nil {
			nowAfter := h.service.clock.Now().UTC()
			maxExp := nowAfter.Add(DefaultLinkTTL)
			exp := resp.ExpiresAt.UTC()
			if exp.After(maxExp) {
				exp = maxExp
			}
			if exp.After(nowAfter) {
				h.startIdem.putLocked(cacheKey, startLinkIdemEntry{
					reqHash:   reqHash,
					resp:      resp,
					expiresAt: exp,
				}, nowAfter)
			}
		}
		delete(h.startIdem.inflight, cacheKey)
		close(slot.done)
		h.startIdem.mu.Unlock()

		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}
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
	principal, _, _, ok := h.authorize(w, r, "approveDeviceLink")
	if !ok {
		return
	}

	h.serveWithPrincipalIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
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
	principal, concreteEnf, rule, ok := h.authorize(w, r, "getDevice")
	if !ok {
		return
	}

	dev, crossTenant, err := h.service.GetDevice(r.Context(), deviceId)
	if crossTenant {
		enforcer.RejectCrossTenant(w, r, principal, rule.Obj, rule.Act, h.auditor, concreteEnf, h.logger)
		return
	}
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	items := []gen.Device{DeviceToGen(dev)}
	h.enrichGenDevices(r.Context(), principal.AccountID, items)
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, items[0])
}

// RevokeDevice handles `POST /api/v1/devices/{deviceId}/revoke` (`revokeDevice`).
func (h *Handler) RevokeDevice(w http.ResponseWriter, r *http.Request, deviceId string, _ gen.RevokeDeviceParams) {
	principal, concreteEnf, rule, ok := h.authorize(w, r, "revokeDevice")
	if !ok {
		return
	}

	h.serveWithPrincipalIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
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
			enforcer.RejectCrossTenant(w, r, principal, rule.Obj, rule.Act, h.auditor, concreteEnf, h.logger)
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

func (h *Handler) resolveEnforcer() (Authorizer, *enforcer.Enforcer) {
	if h == nil {
		return nil, nil
	}
	if h.enforcer != nil {
		return h.enforcer, h.enforcer
	}
	if h.authorizer != nil {
		return h.authorizer, nil
	}
	if h.enforcerResolver != nil {
		return h.enforcerResolver()
	}
	return nil, nil
}

// authorize verifies caller authentication, fails closed when no Casbin
// enforcer is configured, and evaluates `(sub, acct:<account_id>, obj, act)`
// from api/gen/authz.gen.go, auditing refusals without caller email.
func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, opID string) (enforcer.Principal, *enforcer.Enforcer, gen.OperationAuthz, bool) {
	principal, ok := requireAuthenticatedAccount(w, r)
	if !ok {
		return enforcer.Principal{}, nil, gen.OperationAuthz{}, false
	}

	authz, concreteEnf := h.resolveEnforcer()
	if authz == nil {
		if h.logger != nil {
			h.logger.LogAttrs(r.Context(), slog.LevelError, "auth.auth_device_cred",
				slog.String("account_id", principal.AccountID),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "authz_enforcer_unavailable"),
			)
		}
		w.Header().Set("Cache-Control", "no-store")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return enforcer.Principal{}, nil, gen.OperationAuthz{}, false
	}

	rule, found := gen.LookupOperationAuthz(opID)
	if !found {
		w.Header().Set("Cache-Control", "no-store")
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("operation authorization rule not configured"))
		return enforcer.Principal{}, nil, gen.OperationAuthz{}, false
	}

	allowed, err := authz.Enforce(r.Context(), principal.Subject, principal.Domain(), rule.Obj, rule.Act)
	if err != nil {
		if h.logger != nil {
			h.logger.LogAttrs(r.Context(), slog.LevelError, "auth.auth_device_cred",
				slog.String("account_id", principal.AccountID),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "authz_eval_error"),
			)
		}
		w.Header().Set("Cache-Control", "no-store")
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return enforcer.Principal{}, nil, gen.OperationAuthz{}, false
	}
	if !allowed {
		if h.auditor != nil {
			_ = h.auditor.RecordAuthzRefusal(r.Context(), enforcer.RefusalAuditEvent{
				At:        h.service.clock.Now().UTC(),
				AccountID: principal.AccountID,
				Actor:     sanitizeAuditActor(principal.Subject),
				Obj:       rule.Obj,
				Act:       rule.Act,
				Operation: opID,
				Target:    rule.Obj,
				Outcome:   "deny",
				Reason:    "forbidden",
				Status:    http.StatusForbidden,
			})
		}
		if h.logger != nil {
			h.logger.LogAttrs(r.Context(), slog.LevelInfo, "auth.auth_device_cred",
				slog.String("account_id", principal.AccountID),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "forbidden"),
			)
		}
		w.Header().Set("Cache-Control", "no-store")
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return enforcer.Principal{}, nil, gen.OperationAuthz{}, false
	}

	return principal, concreteEnf, rule, true
}

// serveWithPrincipalIdempotency binds Idempotency-Key strictly to
// `(accountID, principal.Subject, method, path, key)` while keeping
// `ports.RequireAccount(ctx)` as the real 26-char account ULID.
func (h *Handler) serveWithPrincipalIdempotency(w http.ResponseWriter, r *http.Request, principal enforcer.Principal, fn http.HandlerFunc) {
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if h == nil || h.idempotency == nil || rawKey == "" {
		fn(w, r)
		return
	}
	cleanKey, valid := validateIdempotencyKeyHeader(rawKey)
	if !valid {
		h.idempotency.Middleware(fn).ServeHTTP(w, r)
		return
	}

	scopedKey := buildPrincipalIdempotencyKey(principal.AccountID, principal.Subject, r.Method, canonicalRequestPath(r.URL), cleanKey)
	scopedReq := r.Clone(r.Context())
	scopedReq.Header = r.Header.Clone()
	scopedReq.Header.Set(httpx.HeaderIdempotencyKey, scopedKey)

	h.idempotency.Middleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		restored := req.Clone(req.Context())
		restored.Header = req.Header.Clone()
		restored.Header.Set(httpx.HeaderIdempotencyKey, rawKey)
		fn(w, restored)
	})).ServeHTTP(w, scopedReq)
}

func buildPrincipalIdempotencyKey(accountID, subject, method, path, key string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(accountID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(subject))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(path))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(key))
	return "devidem:" + hex.EncodeToString(h.Sum(nil))
}

func validateIdempotencyKeyHeader(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxIdempotencyKeyLen {
		return "", false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x21 || trimmed[i] > 0x7e {
			return "", false
		}
	}
	return trimmed, true
}

func canonicalRequestPath(u *url.URL) string {
	if u == nil {
		return "/"
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		return path + "?" + u.RawQuery
	}
	return path
}

func sanitizeAuditActor(subject string) string {
	s := strings.TrimSpace(subject)
	if s == "" || strings.Contains(s, "@") {
		return "unknown"
	}
	return s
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
	if !ok || strings.TrimSpace(principal.Subject) == "" {
		writeLinkRefusal(w, r)
		return enforcer.Principal{}, false
	}
	acct, err := ports.RequireAccount(r.Context())
	if err != nil {
		writeLinkRefusal(w, r)
		return enforcer.Principal{}, false
	}
	if strings.TrimSpace(principal.AccountID) == "" {
		principal.AccountID = acct
	} else if principal.AccountID != acct {
		writeLinkRefusal(w, r)
		return enforcer.Principal{}, false
	}
	return principal, true
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) bool {
	_, ok := decodeJSONBodyWithRaw(w, r, dst, allowEmpty)
	return ok
}

func decodeJSONBodyWithRaw(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) ([]byte, bool) {
	if r == nil || r.Body == nil {
		if allowEmpty {
			return nil, true
		}
		httpx.ErrorContext(w, context.Background(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return nil, false
	}
	reader := io.LimitReader(r.Body, maxDeviceRequestBodyBytes+1)
	raw, err := io.ReadAll(reader)
	if err != nil {
		if httpx.IsBodyTooLarge(err) {
			httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body exceeds maximum size"))
			return nil, false
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("failed to read request body"))
		return nil, false
	}
	if int64(len(raw)) > maxDeviceRequestBodyBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body exceeds maximum size"))
		return nil, false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		if allowEmpty {
			return raw, true
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if err := dec.Decode(dst); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return nil, false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must contain a single JSON object"))
		return nil, false
	}
	return raw, true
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

func (s *devicesServer) GetDeviceDetails(w http.ResponseWriter, r *http.Request, deviceId string, params gen.GetDeviceDetailsParams) {
	s.handler.GetDeviceDetails(w, r, deviceId, params)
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

func appEnforcerResolver(a *app.App) EnforcerResolver {
	return func() (Authorizer, *enforcer.Enforcer) {
		if a == nil {
			return nil, nil
		}
		if a.Repos != nil {
			if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok && rawEnf != nil {
				if concrete, ok := rawEnf.(*enforcer.Enforcer); ok {
					if concrete != nil {
						return concrete, concrete
					}
				} else if authz, ok := rawEnf.(Authorizer); ok {
					return authz, nil
				}
			}
		}
		if a.Enforcer != nil {
			if concrete, ok := a.Enforcer.(*enforcer.Enforcer); ok {
				if concrete != nil {
					return concrete, concrete
				}
				return nil, nil
			}
			return a.Enforcer, nil
		}
		return nil, nil
	}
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

	var auditor enforcer.AuditRecorder
	if appStore, appErr := approvals.OpenGORM(coreStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	handler, err := NewHandler(HandlerConfig{
		Service:          svc,
		DB:               coreStore.DB(),
		EnforcerResolver: appEnforcerResolver(a),
		Auditor:          auditor,
		IdempotencyRepo:  a.Repos.Idempotency,
		Logger:           a.Logger,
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

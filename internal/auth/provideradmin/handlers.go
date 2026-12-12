// Package provideradmin implements the tenant-scoped OIDC identity provider
// admin HTTP API (`listOidcProviders`, `createOidcProvider`,
// `updateOidcProvider`, `testOidcProvider`) with fail-closed Casbin enforcement
// and 5s-bounded issuer discovery/JWKS probing via ssokit.
package provideradmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ttec-digital-humanify/ssokit/oidc"
	"github.com/ttec-digital-humanify/ssokit/provider"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	"github.com/hugo-ai/hugo/internal/auth/providers"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// DefaultProbeTimeout bounds oidc.ProbeIssuer discovery + JWKS checks (AC-2).
	DefaultProbeTimeout = 5 * time.Second

	// LogEvent is the structured log event emitted by AUTH-PROVIDER-API.
	LogEvent = "auth.auth_provider_api"

	// AuthzObj and AuthzAct match api/openapi/paths/oidc.yaml x-authz metadata
	// and config/casbin/policy.csv.
	AuthzObj = "oidc_provider"
	AuthzAct = "admin"

	// RepoKeyAuditor is the optional App.Repos key for an enforcer.AuditRecorder.
	RepoKeyAuditor = "authz.auditor"

	// RepoKeyProbeHTTPClient is the optional App.Repos key for an *http.Client
	// used by oidc.ProbeIssuer when probing OIDC discovery and JWKS endpoints.
	RepoKeyProbeHTTPClient = "auth.provider_probe_client"

	// RepoKeyProbeTimeout is the optional App.Repos key for overriding the probe
	// timeout duration in tests.
	RepoKeyProbeTimeout = "auth.provider_probe_timeout"
)

var forbiddenSecretKeys = map[string]struct{}{
	"client_secret": {},
	"clientsecret":  {},
	"secret":        {},
	"password":      {},
	"private_key":   {},
	"privatekey":    {},
	"access_token":  {},
	"refresh_token": {},
}

// Config configures Handler.
type Config struct {
	// Store persists tenant-scoped OIDC provider records via ssokit's provider.Store (required).
	Store provider.Store

	// Enforcer evaluates Casbin `(sub, dom, "oidc_provider", "admin")` decisions.
	// Required whenever LocalMode is false (fail closed).
	Enforcer app.Enforcer

	// LocalMode explicitly opts into local/test construction without an Enforcer.
	// Cloud wiring (WireApp) always sets LocalMode to false so a missing Enforcer fails closed.
	LocalMode bool

	// Auditor records email-free 403/404 authorization refusal audit rows.
	Auditor enforcer.AuditRecorder

	// HTTPClient is used by ssokit's oidc.ProbeIssuer. Cloned with Timeout <= ProbeTimeout.
	HTTPClient *http.Client

	// ProbeTimeout bounds oidc.ProbeIssuer discovery and JWKS requests.
	// Defaults to DefaultProbeTimeout (5s).
	ProbeTimeout time.Duration

	// MaxBodyBytes bounds JSON request body decoding (defaults to httpx.DefaultMaxBodyBytes).
	MaxBodyBytes int64

	// IdempotencyRepo stores Idempotency-Key records for safe mutation retries.
	// Defaults to a process-local in-memory ports.Repo[httpx.IdempotencyRecord].
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// Clock supplies wall time for probe metadata, idempotency TTLs, and refusal audits.
	// Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger receives structured auth.auth_provider_api logs (never secrets or refusal emails).
	// Defaults to slog.New(slog.DiscardHandler).
	Logger *slog.Logger
}

// Handler serves the four OpenAPI OIDC provider admin operations using
// generated API request/response types, ssokit validation/probing, and
// fail-closed Casbin authorization.
type Handler struct {
	store        provider.Store
	enforcer     app.Enforcer
	concreteEnf  *enforcer.Enforcer
	localMode    bool
	auditor      enforcer.AuditRecorder
	httpClient   *http.Client
	probeTimeout time.Duration
	maxBodyBytes int64
	idempotency  *httpx.IdempotencyMiddleware
	clock        ports.Clock
	logger       *slog.Logger
}

// NewHandler validates cfg and returns a Handler.
// It fails closed if Store is nil or if LocalMode is false and Enforcer is nil.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, errors.New("provideradmin: store is required")
	}
	if !cfg.LocalMode && cfg.Enforcer == nil {
		return nil, errors.New("provideradmin: enforcer is required when LocalMode is false")
	}

	timeout := cfg.ProbeTimeout
	if timeout <= 0 {
		timeout = DefaultProbeTimeout
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = httpx.DefaultMaxBodyBytes
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = fakes.NewMemoryRepo[httpx.IdempotencyRecord](
			httpx.IdempotencyRecordID,
			fakes.WithClone(httpx.CloneIdempotencyRecord),
		)
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:         idemRepo,
		Clock:        clk,
		MaxBodyBytes: maxBody,
	})

	concreteEnf, _ := cfg.Enforcer.(*enforcer.Enforcer)

	return &Handler{
		store:        cfg.Store,
		enforcer:     cfg.Enforcer,
		concreteEnf:  concreteEnf,
		localMode:    cfg.LocalMode,
		auditor:      cfg.Auditor,
		httpClient:   cfg.HTTPClient,
		probeTimeout: timeout,
		maxBodyBytes: maxBody,
		idempotency:  idemMW,
		clock:        clk,
		logger:       logger,
	}, nil
}

// ListOidcProviders implements GET /api/v1/oidc-providers (`listOidcProviders`).
func (h *Handler) ListOidcProviders(w http.ResponseWriter, r *http.Request, _ gen.ListOidcProvidersParams) {
	_, accountID, ok := h.authorize(w, r, "listOidcProviders")
	if !ok {
		return
	}

	page, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	afterID := ""
	if page.Cursor != "" {
		decoded, err := httpx.DecodeCursor(page.Cursor)
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		afterID = decoded
	}

	acctCtx := ports.WithAccount(r.Context(), accountID)
	items, err := h.store.List(acctCtx)
	if err != nil {
		h.logOutcome(r.Context(), slog.LevelError, accountID, "list_error", slog.String("operation", "listOidcProviders"))
		h.writeStoreError(w, r, err)
		return
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].ID < items[j].ID
	})

	filtered := make([]provider.Provider, 0, len(items))
	for _, item := range items {
		if afterID != "" && item.ID <= afterID {
			continue
		}
		filtered = append(filtered, item)
	}

	var nextCursorPtr *string
	if len(filtered) > page.Limit {
		filtered = filtered[:page.Limit]
		if len(filtered) > 0 {
			nc := httpx.EncodeCursor(filtered[len(filtered)-1].ID)
			nextCursorPtr = &nc
			httpx.WriteNextLink(w, r, nc)
		}
	}

	resp := gen.OidcProviderList{
		Items:      providers.ToAPIList(filtered),
		NextCursor: nextCursorPtr,
	}

	h.logOutcome(r.Context(), slog.LevelInfo, accountID, "list_ok",
		slog.String("operation", "listOidcProviders"),
		slog.Int("count", len(resp.Items)),
	)
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// CreateOidcProvider implements POST /api/v1/oidc-providers (`createOidcProvider`).
func (h *Handler) CreateOidcProvider(w http.ResponseWriter, r *http.Request, _ gen.CreateOidcProviderParams) {
	_, accountID, ok := h.authorize(w, r, "createOidcProvider")
	if !ok {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.OidcProviderCreateRequest
		if !h.decodeJSONObject(w, r, &req, false) {
			return
		}
		if !h.rejectForbiddenFields(w, r, req.AdditionalProperties, "") {
			return
		}

		p := provider.Provider{
			ID:  corestore.NewULID(),
			Org: accountID,
		}
		if req.Idp != nil {
			p.IDP = *req.Idp
		}
		if req.Issuer != nil {
			p.Issuer = *req.Issuer
		}
		if req.ClientId != nil {
			p.ClientID = *req.ClientId
		}
		if req.RedirectUris != nil {
			p.RedirectURIs = append([]string(nil), (*req.RedirectUris)...)
		}
		if req.SecretRef != nil {
			p.SecretRef = *req.SecretRef
		}
		if req.Enabled != nil {
			p.Enabled = *req.Enabled
		}

		p, err := normalizeAndValidate(p)
		if err != nil {
			h.logOutcome(r.Context(), slog.LevelWarn, accountID, "create_validation_failed", slog.String("operation", "createOidcProvider"))
			kit.WriteError(w, r, err)
			return
		}

		acctCtx := ports.WithAccount(r.Context(), accountID)
		saved, err := h.store.Put(acctCtx, p)
		if err != nil {
			h.logOutcome(r.Context(), slog.LevelWarn, accountID, "create_error", slog.String("operation", "createOidcProvider"))
			h.writeStoreError(w, r, err)
			return
		}

		dto := providers.ToAPI(saved)
		h.logOutcome(r.Context(), slog.LevelInfo, accountID, "create_ok",
			slog.String("operation", "createOidcProvider"),
			slog.String("idp", saved.IDP),
			slog.Bool("enabled", saved.Enabled),
		)
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, dto)
	})
}

// UpdateOidcProvider implements PATCH /api/v1/oidc-providers/{providerId} (`updateOidcProvider`).
func (h *Handler) UpdateOidcProvider(w http.ResponseWriter, r *http.Request, providerId string, _ gen.UpdateOidcProviderParams) {
	principal, accountID, ok := h.authorize(w, r, "updateOidcProvider")
	if !ok {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(providerId)
		if id == "" {
			h.rejectNotFoundOrCrossTenant(w, r, principal, "updateOidcProvider", "update_not_found")
			return
		}

		var req gen.OidcProviderUpdateRequest
		if !h.decodeJSONObject(w, r, &req, false) {
			return
		}
		if !h.rejectForbiddenFields(w, r, req.AdditionalProperties, id) {
			return
		}

		acctCtx := ports.WithAccount(r.Context(), accountID)
		existing, err := h.store.Get(acctCtx, id)
		if err != nil {
			if errors.Is(err, provider.ErrNotFound) || errors.Is(err, ports.ErrNotFound) {
				h.rejectNotFoundOrCrossTenant(w, r, principal, "updateOidcProvider", "update_not_found")
				return
			}
			h.logOutcome(r.Context(), slog.LevelError, accountID, "update_get_error", slog.String("operation", "updateOidcProvider"))
			h.writeStoreError(w, r, err)
			return
		}

		existing.ID = id
		existing.Org = accountID
		if req.Idp != nil {
			existing.IDP = *req.Idp
		}
		if req.Issuer != nil {
			existing.Issuer = *req.Issuer
		}
		if req.ClientId != nil {
			existing.ClientID = *req.ClientId
		}
		if req.RedirectUris != nil {
			existing.RedirectURIs = append([]string(nil), (*req.RedirectUris)...)
		}
		if req.SecretRef != nil {
			existing.SecretRef = *req.SecretRef
		}
		if req.Enabled != nil {
			existing.Enabled = *req.Enabled
		}

		existing, err = normalizeAndValidate(existing)
		if err != nil {
			h.logOutcome(r.Context(), slog.LevelWarn, accountID, "update_validation_failed", slog.String("operation", "updateOidcProvider"))
			kit.WriteError(w, r, err)
			return
		}

		saved, err := h.store.Put(acctCtx, existing)
		if err != nil {
			h.logOutcome(r.Context(), slog.LevelWarn, accountID, "update_error", slog.String("operation", "updateOidcProvider"))
			h.writeStoreError(w, r, err)
			return
		}

		dto := providers.ToAPI(saved)
		h.logOutcome(r.Context(), slog.LevelInfo, accountID, "update_ok",
			slog.String("operation", "updateOidcProvider"),
			slog.String("idp", saved.IDP),
			slog.Bool("enabled", saved.Enabled),
		)
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, dto)
	})
}

// TestOidcProvider implements POST /api/v1/oidc-providers/{providerId}:test (`testOidcProvider`).
func (h *Handler) TestOidcProvider(w http.ResponseWriter, r *http.Request, providerId string, _ gen.TestOidcProviderParams) {
	principal, accountID, ok := h.authorize(w, r, "testOidcProvider")
	if !ok {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(providerId)
		if id == "" {
			h.rejectNotFoundOrCrossTenant(w, r, principal, "testOidcProvider", "test_not_found")
			return
		}

		var req gen.OidcProviderTestRequest
		if !h.decodeJSONObject(w, r, &req, true) {
			return
		}
		if len(req) > 0 && !h.rejectForbiddenFields(w, r, req, id) {
			return
		}

		acctCtx := ports.WithAccount(r.Context(), accountID)
		existing, err := h.store.Get(acctCtx, id)
		if err != nil {
			if errors.Is(err, provider.ErrNotFound) || errors.Is(err, ports.ErrNotFound) {
				h.rejectNotFoundOrCrossTenant(w, r, principal, "testOidcProvider", "test_not_found")
				return
			}
			h.logOutcome(r.Context(), slog.LevelError, accountID, "test_get_error", slog.String("operation", "testOidcProvider"))
			h.writeStoreError(w, r, err)
			return
		}

		existing = provider.Normalize(existing)
		if !provider.IsHTTPURL(existing.Issuer) {
			h.logOutcome(r.Context(), slog.LevelWarn, accountID, "probe_invalid_issuer", slog.String("operation", "testOidcProvider"))
			kit.WriteError(w, r, &provider.FieldError{
				Field:   "issuer",
				Message: "issuer must be an absolute http(s) URL",
			})
			return
		}

		timeout := h.probeTimeout
		if timeout <= 0 {
			timeout = DefaultProbeTimeout
		}
		probeCtx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()

		probeClient := h.probeHTTPClient(timeout)
		start := h.clock.Now().UTC()
		probeErr := oidc.ProbeIssuer(probeCtx, existing.Issuer, probeClient)
		checkedAt := h.clock.Now().UTC()
		latencyMs := checkedAt.Sub(start).Milliseconds()
		if latencyMs < 0 {
			latencyMs = 0
		}

		if probeErr != nil {
			h.logOutcome(r.Context(), slog.LevelWarn, accountID, "probe_unavailable",
				slog.String("operation", "testOidcProvider"),
				slog.String("idp", existing.IDP),
				slog.Int64("latency_ms", latencyMs),
			)
			httpx.ErrorContext(
				w,
				r.Context(),
				http.StatusServiceUnavailable,
				httpx.CodeUpstreamUnavailable,
				oidc.ErrProviderUnavailable,
			)
			return
		}

		base := providers.ToAPI(existing)
		reachable := true
		discoveryReachable := true
		jwksReachable := true
		res := gen.OidcProviderTestResult{
			Id:                 base.Id,
			Idp:                base.Idp,
			Issuer:             base.Issuer,
			ClientId:           base.ClientId,
			RedirectUris:       base.RedirectUris,
			Enabled:            base.Enabled,
			Reachable:          &reachable,
			DiscoveryReachable: &discoveryReachable,
			JwksReachable:      &jwksReachable,
			CheckedAt:          &checkedAt,
			LatencyMs:          &latencyMs,
		}

		h.logOutcome(r.Context(), slog.LevelInfo, accountID, "probe_ok",
			slog.String("operation", "testOidcProvider"),
			slog.String("idp", existing.IDP),
			slog.Int64("latency_ms", latencyMs),
		)
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, res)
	})
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, opID string) (enforcer.Principal, string, bool) {
	ctx := r.Context()
	if h == nil || (!h.localMode && h.enforcer == nil) {
		if h != nil {
			h.logOutcome(ctx, slog.LevelError, "", "enforcer_unavailable", slog.String("operation", opID))
		}
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return enforcer.Principal{}, "", false
	}

	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		if h.localMode && h.enforcer == nil {
			if acct, hasAcct := ports.AccountFromContext(ctx); hasAcct && strings.TrimSpace(acct) != "" {
				trimmed := strings.TrimSpace(acct)
				return enforcer.Principal{AccountID: trimmed}, trimmed, true
			}
		}
		h.logOutcome(ctx, slog.LevelInfo, "", "unauthenticated", slog.String("operation", opID))
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return enforcer.Principal{}, "", false
	}

	accountID := strings.TrimSpace(principal.AccountID)
	if accountID == "" {
		if acct, hasAcct := ports.AccountFromContext(ctx); hasAcct {
			accountID = strings.TrimSpace(acct)
		}
	}
	if accountID == "" {
		h.logOutcome(ctx, slog.LevelInfo, "", "missing_account", slog.String("operation", opID))
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return enforcer.Principal{}, "", false
	}
	principal.AccountID = accountID

	if h.enforcer != nil {
		allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), AuthzObj, AuthzAct)
		if err != nil {
			h.logOutcome(ctx, slog.LevelError, accountID, "authz_error", slog.String("operation", opID))
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return enforcer.Principal{}, "", false
		}
		if !allowed {
			h.recordRefusalAudit(ctx, principal, opID, "forbidden", http.StatusForbidden)
			h.logOutcome(ctx, slog.LevelInfo, accountID, "forbidden", slog.String("operation", opID))
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return enforcer.Principal{}, "", false
		}
	}

	return principal, accountID, true
}

func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, accountID string, next http.HandlerFunc) {
	reqWithAcct := r.WithContext(ports.WithAccount(r.Context(), accountID))
	if h.idempotency == nil || strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey)) == "" {
		next.ServeHTTP(w, reqWithAcct)
		return
	}
	h.idempotency.Middleware(next).ServeHTTP(w, reqWithAcct)
}

func (h *Handler) decodeJSONObject(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) bool {
	if r == nil || r.Body == nil {
		if allowEmpty {
			return true
		}
		httpx.ErrorContext(w, context.Background(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must be a JSON object"))
		return false
	}

	limit := h.maxBodyBytes
	if limit <= 0 {
		limit = httpx.DefaultMaxBodyBytes
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return false
	}
	if int64(len(raw)) > limit {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body exceeds maximum allowed size"))
		return false
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return true
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must be a JSON object"))
		return false
	}
	if trimmed[0] != '{' {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must be a JSON object"))
		return false
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr != nil && typeErr.Field != "" {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, &httpx.FieldError{
				Field:   "/" + sanitizePointerSegment(typeErr.Field),
				Message: "invalid field type",
			})
			return false
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON request body"))
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unexpected trailing tokens in JSON request body"))
		return false
	}
	return true
}

func (h *Handler) rejectForbiddenFields(w http.ResponseWriter, r *http.Request, extra map[string]any, expectedID string) bool {
	if len(extra) == 0 {
		return true
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		lower := strings.ToLower(strings.TrimSpace(k))
		if _, forbidden := forbiddenSecretKeys[lower]; forbidden {
			kit.WriteError(w, r, &provider.FieldError{
				Field:   sanitizePointerSegment(k),
				Message: "raw secrets are not accepted; use secret_ref with env:, gsm:, or keychain:",
			})
			return false
		}
		if lower == "account_id" || lower == "org" {
			kit.WriteError(w, r, &provider.FieldError{
				Field:   sanitizePointerSegment(k),
				Message: "tenant account is derived from caller credentials and cannot be supplied in the request body",
			})
			return false
		}
		if lower == "id" && expectedID != "" {
			if rawID, ok := extra[k].(string); !ok || strings.TrimSpace(rawID) != expectedID {
				kit.WriteError(w, r, &provider.FieldError{
					Field:   "id",
					Message: "provider id is immutable and must match the path parameter",
				})
				return false
			}
		}
	}
	return true
}

func normalizeAndValidate(p provider.Provider) (provider.Provider, error) {
	p = provider.Normalize(p)
	if err := provider.Validate(p); err != nil {
		return provider.Provider{}, err
	}
	if p.SecretRef != "" {
		parsedRef, err := ports.ParseSecretRef(p.SecretRef)
		if err != nil {
			// Static message only — never echo raw secret or secret_ref input.
			return provider.Provider{}, &provider.FieldError{
				Field:   "secret_ref",
				Message: "secret_ref must use env:, gsm:, or keychain: scheme",
			}
		}
		p.SecretRef = parsedRef.String()
	}
	return p, nil
}

func (h *Handler) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	var fe *provider.FieldError
	if errors.As(err, &fe) && fe != nil {
		kit.WriteError(w, r, fe)
		return
	}
	if errors.Is(err, providers.ErrDuplicateEnabledIDP) {
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, errors.New("an enabled OIDC provider already exists for this idp"))
		return
	}
	if errors.Is(err, provider.ErrNotFound) || errors.Is(err, ports.ErrNotFound) {
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
		return
	}
	if errors.Is(err, ports.ErrConflict) {
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, errors.New("resource conflict"))
		return
	}
	if errors.Is(err, oidc.ErrProviderUnavailable) {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, oidc.ErrProviderUnavailable)
		return
	}
	httpx.FromError(w, r, err)
}

func (h *Handler) rejectNotFoundOrCrossTenant(
	w http.ResponseWriter,
	r *http.Request,
	principal enforcer.Principal,
	opID string,
	outcome string,
) {
	h.logOutcome(r.Context(), slog.LevelInfo, principal.AccountID, outcome, slog.String("operation", opID))
	enforcer.RejectCrossTenant(
		w,
		r,
		principal,
		AuthzObj,
		AuthzAct,
		h.auditor,
		h.concreteEnf,
		h.logger,
	)
}

func (h *Handler) recordRefusalAudit(ctx context.Context, principal enforcer.Principal, opID, reason string, status int) {
	if h == nil || h.auditor == nil {
		return
	}
	ev := enforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: principal.AccountID,
		Actor:     sanitizeAuditActor(principal.Subject),
		Obj:       AuthzObj,
		Act:       AuthzAct,
		Operation: opID,
		Target:    AuthzObj,
		Outcome:   "deny",
		Reason:    reason,
		Status:    status,
	}
	if err := h.auditor.RecordAuthzRefusal(ctx, ev); err != nil {
		h.logOutcome(ctx, slog.LevelWarn, principal.AccountID, "audit_record_failed", slog.String("operation", opID))
	}
}

func (h *Handler) probeHTTPClient(timeout time.Duration) *http.Client {
	if h.httpClient == nil {
		return &http.Client{Timeout: timeout}
	}
	cloned := *h.httpClient
	if cloned.Timeout <= 0 || cloned.Timeout > timeout {
		cloned.Timeout = timeout
	}
	return &cloned
}

func (h *Handler) logOutcome(ctx context.Context, level slog.Level, accountID, outcome string, extra ...slog.Attr) {
	if h == nil || h.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
	attrs = append(attrs, extra...)
	h.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

func sanitizeAuditActor(actor string) string {
	trimmed := strings.TrimSpace(actor)
	if trimmed == "" || strings.Contains(trimmed, "@") {
		return "user:redacted"
	}
	return trimmed
}

func sanitizePointerSegment(seg string) string {
	s := strings.TrimSpace(seg)
	s = strings.TrimLeft(s, "/")
	s = strings.ReplaceAll(s, "~", "~0")
	s = strings.ReplaceAll(s, "/", "~1")
	if s == "" {
		return "body"
	}
	return s
}

// providerAdminServer wraps a base gen.ServerInterface to serve the four OIDC
// provider admin operations while delegating every other operation to base.
type providerAdminServer struct {
	gen.ServerInterface

	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	store   provider.Store
	once    sync.Once
}

// WrapServer composes h onto base so listOidcProviders, createOidcProvider,
// updateOidcProvider, and testOidcProvider are served by h while every other
// OpenAPI operation delegates to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newProviderAdminServer(base, h, nil, nil)
	s.resolve()
	return s
}

func newProviderAdminServer(base gen.ServerInterface, h *Handler, a *app.App, store provider.Store) *providerAdminServer {
	if prev, ok := base.(*providerAdminServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
		if store == nil {
			store = prev.store
		}
	}
	return &providerAdminServer{
		handler: h,
		base:    base,
		app:     a,
		store:   store,
	}
}

func (s *providerAdminServer) resolve() {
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

		if s.handler != nil || s.app == nil || s.store == nil {
			return
		}

		enf := resolveAppEnforcer(s.app)
		auditor := resolveAppAuditor(s.app)
		httpClient := resolveAppProbeClient(s.app)
		probeTimeout := resolveAppProbeTimeout(s.app)

		var idemRepo ports.Repo[httpx.IdempotencyRecord]
		if s.app.Repos != nil {
			idemRepo = s.app.Repos.Idempotency
		}

		// Cloud WireApp NEVER sets LocalMode=true: if Enforcer is nil, NewHandler
		// returns an error and s.handler stays nil so every request fails closed.
		h, err := NewHandler(Config{
			Store:           s.store,
			Enforcer:        enf,
			LocalMode:       false,
			Auditor:         auditor,
			HTTPClient:      httpClient,
			ProbeTimeout:    probeTimeout,
			MaxBodyBytes:    s.app.Config.MaxBodyBytes,
			IdempotencyRepo: idemRepo,
			Clock:           s.app.Clock,
			Logger:          s.app.Logger,
		})
		if err != nil {
			if s.app.Logger != nil {
				s.app.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
					slog.String("account_id", ""),
					slog.String("bot_id", ""),
					slog.String("run_id", ""),
					slog.String("outcome", "wire_fail_closed_no_enforcer"),
				)
			}
			return
		}
		s.handler = h
	})
}

func (s *providerAdminServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *providerAdminServer) failClosedIfUnready(w http.ResponseWriter, r *http.Request) bool {
	s.resolve()
	if s.handler != nil {
		return false
	}
	httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
	return true
}

func (s *providerAdminServer) ListOidcProviders(w http.ResponseWriter, r *http.Request, params gen.ListOidcProvidersParams) {
	if s.failClosedIfUnready(w, r) {
		return
	}
	s.handler.ListOidcProviders(w, r, params)
}

func (s *providerAdminServer) CreateOidcProvider(w http.ResponseWriter, r *http.Request, params gen.CreateOidcProviderParams) {
	if s.failClosedIfUnready(w, r) {
		return
	}
	s.handler.CreateOidcProvider(w, r, params)
}

func (s *providerAdminServer) UpdateOidcProvider(w http.ResponseWriter, r *http.Request, providerId string, params gen.UpdateOidcProviderParams) {
	if s.failClosedIfUnready(w, r) {
		return
	}
	s.handler.UpdateOidcProvider(w, r, providerId, params)
}

func (s *providerAdminServer) TestOidcProvider(w http.ResponseWriter, r *http.Request, providerId string, params gen.TestOidcProviderParams) {
	if s.failClosedIfUnready(w, r) {
		return
	}
	s.handler.TestOidcProvider(w, r, providerId, params)
}

// WireApp wires the OIDC provider admin API handlers onto hugo-cloud's API App
// from cmd/hugo-cloud/wire.go when "auth.provider_store" is registered on
// App.Repos. Enforcer resolution is deferred until after all wire.go
// registrations complete and fails closed whenever Enforcer is nil.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}
	rawStore, ok := a.Repos.Lookup(providers.RepoKeyProviderStore)
	if !ok {
		return
	}
	store, ok := rawStore.(provider.Store)
	if !ok || store == nil {
		return
	}

	srv := newProviderAdminServer(a.Server, nil, a, store)
	a.Server = srv
	a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
}

func resolveAppEnforcer(a *app.App) app.Enforcer {
	if a == nil {
		return nil
	}
	if a.Enforcer != nil {
		return a.Enforcer
	}
	if a.Repos != nil {
		if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
			if enf, ok := raw.(app.Enforcer); ok && enf != nil {
				return enf
			}
		}
	}
	return nil
}

func resolveAppAuditor(a *app.App) enforcer.AuditRecorder {
	if a == nil || a.Repos == nil {
		return nil
	}
	if raw, ok := a.Repos.Lookup(RepoKeyAuditor); ok {
		if aud, ok := raw.(enforcer.AuditRecorder); ok && aud != nil {
			return aud
		}
	}
	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
			if appStore, err := approvals.OpenGORM(cs.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
				return enforcer.NewAuditChainAdapter(appStore.AuditChain())
			}
		}
	}
	return nil
}

func resolveAppProbeClient(a *app.App) *http.Client {
	if a == nil || a.Repos == nil {
		return nil
	}
	if raw, ok := a.Repos.Lookup(RepoKeyProbeHTTPClient); ok {
		if c, ok := raw.(*http.Client); ok && c != nil {
			return c
		}
	}
	return nil
}

func resolveAppProbeTimeout(a *app.App) time.Duration {
	if a == nil || a.Repos == nil {
		return 0
	}
	if raw, ok := a.Repos.Lookup(RepoKeyProbeTimeout); ok {
		if d, ok := raw.(time.Duration); ok && d > 0 {
			return d
		}
	}
	return 0
}

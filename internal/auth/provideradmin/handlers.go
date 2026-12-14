// Package provideradmin implements the tenant-scoped OIDC identity provider
// admin HTTP API (`listOidcProviders`, `createOidcProvider`,
// `updateOidcProvider`, `testOidcProvider`) with fail-closed Casbin enforcement
// and 5s-bounded issuer discovery/JWKS probing via ssokit.
package provideradmin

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
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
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

	// RepoKeyAllowLoopbackHTTP is the optional App.Repos key (bool) enabling
	// loopback http:// issuers, redirect_uris, and loopback dials for local/test
	// harnesses (defaults to false — strict HTTPS + public-IP SSRF guard).
	RepoKeyAllowLoopbackHTTP = "auth.provider_allow_loopback_http"

	// RepoKeyProbeResolver is the optional App.Repos key for injecting a
	// ProbeResolver in deterministic SSRF/DNS tests.
	RepoKeyProbeResolver = "auth.provider_probe_resolver"

	maxProbeRedirects = 5
)

// ProbeResolver resolves hostnames to IP addresses for dial-time SSRF checks.
type ProbeResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

var (
	errSSRFBlocked = errors.New("provideradmin: outbound issuer probe blocked by SSRF guard")

	blockedProbePrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
		netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT (RFC 6598) & Alibaba IMDS
		netip.MustParsePrefix("169.254.0.0/16"),  // IPv4 link-local & cloud IMDS (169.254.169.254)
		netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
		netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
		netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
		netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
		netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
		netip.MustParsePrefix("240.0.0.0/4"),     // reserved & broadcast
		netip.MustParsePrefix("::/128"),          // IPv6 unspecified
		netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 well-known prefix
		netip.MustParsePrefix("64:ff9b:1::/48"),  // NAT64 local-use prefix
		netip.MustParsePrefix("100::/64"),        // IPv6 discard
		netip.MustParsePrefix("2001:db8::/32"),   // IPv6 documentation
		netip.MustParsePrefix("2002::/16"),       // 6to4
		netip.MustParsePrefix("fd00:ec2::254/128"),
	}

	blockedMetadataHosts = map[string]struct{}{
		"metadata":                   {},
		"metadata.google.internal":   {},
		"metadata.goog":              {},
		"metadata.azure.internal":    {},
		"metadata.tencentyun.com":    {},
		"instance-data":              {},
		"instance-data.ec2.internal": {},
	}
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

	// HTTPClient is used by ssokit's oidc.ProbeIssuer. Cloned with Timeout <= ProbeTimeout
	// and hardened with SSRF dial-time IP and redirect guards.
	HTTPClient *http.Client

	// ProbeTimeout bounds oidc.ProbeIssuer discovery and JWKS requests.
	// Defaults to DefaultProbeTimeout (5s).
	ProbeTimeout time.Duration

	// AllowLoopbackHTTP permits http:// on loopback hosts (localhost, 127.0.0.1, ::1)
	// and loopback IP dials for local/test fake IdP harnesses only.
	// Defaults to false (strict HTTPS and public-IP SSRF guard).
	AllowLoopbackHTTP bool

	// ProbeResolver overrides DNS resolution for dial-time SSRF validation.
	// Defaults to net.DefaultResolver.
	ProbeResolver ProbeResolver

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
	store             provider.Store
	enforcer          app.Enforcer
	concreteEnf       *enforcer.Enforcer
	localMode         bool
	auditor           enforcer.AuditRecorder
	httpClient        *http.Client
	probeTimeout      time.Duration
	allowLoopbackHTTP bool
	probeResolver     ProbeResolver
	maxBodyBytes      int64
	idempotency       *httpx.IdempotencyMiddleware
	clock             ports.Clock
	logger            *slog.Logger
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
	resolver := cfg.ProbeResolver
	if resolver == nil {
		resolver = net.DefaultResolver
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
		store:             cfg.Store,
		enforcer:          cfg.Enforcer,
		concreteEnf:       concreteEnf,
		localMode:         cfg.LocalMode,
		auditor:           cfg.Auditor,
		httpClient:        cfg.HTTPClient,
		probeTimeout:      timeout,
		allowLoopbackHTTP: cfg.AllowLoopbackHTTP,
		probeResolver:     resolver,
		maxBodyBytes:      maxBody,
		idempotency:       idemMW,
		clock:             clk,
		logger:            logger,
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

// activeIDPActivator is optionally implemented by *providers.Store for atomic
// single-active-IdP activation (CR-035).
type activeIDPActivator interface {
	Activate(ctx context.Context, id string) (provider.Provider, []string, error)
}

// CreateOidcProvider implements POST /api/v1/oidc-providers (`createOidcProvider`).
func (h *Handler) CreateOidcProvider(w http.ResponseWriter, r *http.Request, _ gen.CreateOidcProviderParams) {
	principal, accountID, ok := h.authorize(w, r, "createOidcProvider")
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, accountID, func(w http.ResponseWriter, r *http.Request) {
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
		switchActive := req.SwitchActive != nil && *req.SwitchActive

		p, err := h.normalizeAndValidate(p)
		if err != nil {
			h.logOutcome(r.Context(), slog.LevelInfo, accountID, "create_validation_failed", slog.String("operation", "createOidcProvider"))
			kit.WriteError(w, r, err)
			return
		}

		acctCtx := ports.WithAccount(r.Context(), accountID)
		putCtx := acctCtx
		if switchActive && p.Enabled {
			putCtx = providers.WithSwitchActiveIDP(acctCtx)
		}
		if p.Enabled {
			if _, isAtomic := h.store.(activeIDPActivator); !isAtomic {
				if err := h.enforceSingleActiveFallback(acctCtx, p.ID, switchActive); err != nil {
					h.logOutcome(r.Context(), slog.LevelWarn, accountID, "create_single_active_conflict", slog.String("operation", "createOidcProvider"))
					h.writeStoreError(w, r, err)
					return
				}
			}
		}
		saved, err := h.store.Put(putCtx, p)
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

	h.withIdempotency(w, r, principal, accountID, func(w http.ResponseWriter, r *http.Request) {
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
		switchActive := req.SwitchActive != nil && *req.SwitchActive
		putCtx := acctCtx
		if req.Enabled != nil {
			existing.Enabled = *req.Enabled
			if !*req.Enabled {
				putCtx = providers.WithExplicitDisable(acctCtx)
			}
		}
		if switchActive && existing.Enabled {
			putCtx = providers.WithSwitchActiveIDP(putCtx)
		}

		existing, err = h.normalizeAndValidate(existing)
		if err != nil {
			h.logOutcome(r.Context(), slog.LevelInfo, accountID, "update_validation_failed", slog.String("operation", "updateOidcProvider"))
			kit.WriteError(w, r, err)
			return
		}

		if existing.Enabled {
			if _, isAtomic := h.store.(activeIDPActivator); !isAtomic {
				if err := h.enforceSingleActiveFallback(acctCtx, existing.ID, switchActive); err != nil {
					h.logOutcome(r.Context(), slog.LevelWarn, accountID, "update_single_active_conflict", slog.String("operation", "updateOidcProvider"))
					h.writeStoreError(w, r, err)
					return
				}
			}
		}

		saved, err := h.store.Put(putCtx, existing)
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

// ActivateOidcProvider implements POST /api/v1/oidc-providers/{providerId}/activate (`activateOidcProvider`, CR-035).
func (h *Handler) ActivateOidcProvider(w http.ResponseWriter, r *http.Request, providerId string, _ gen.ActivateOidcProviderParams) {
	principal, accountID, ok := h.authorize(w, r, "activateOidcProvider")
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, accountID, func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(providerId)
		if id == "" {
			h.rejectNotFoundOrCrossTenant(w, r, principal, "activateOidcProvider", "activate_not_found")
			return
		}

		acctCtx := ports.WithAccount(r.Context(), accountID)
		var saved provider.Provider
		var deactivatedIDs []string
		var err error

		if act, isAtomic := h.store.(activeIDPActivator); isAtomic {
			saved, deactivatedIDs, err = act.Activate(acctCtx, id)
		} else {
			saved, deactivatedIDs, err = h.activateFallback(acctCtx, id)
		}
		if err != nil {
			if errors.Is(err, provider.ErrNotFound) || errors.Is(err, ports.ErrNotFound) {
				h.rejectNotFoundOrCrossTenant(w, r, principal, "activateOidcProvider", "activate_not_found")
				return
			}
			h.logOutcome(r.Context(), slog.LevelWarn, accountID, "activate_error", slog.String("operation", "activateOidcProvider"))
			h.writeStoreError(w, r, err)
			return
		}
		if deactivatedIDs == nil {
			deactivatedIDs = []string{}
		}

		res := gen.OidcProviderActivationResult{
			Provider:       providers.ToAPI(saved),
			DeactivatedIds: deactivatedIDs,
		}
		h.logOutcome(r.Context(), slog.LevelInfo, accountID, "activate_ok",
			slog.String("operation", "activateOidcProvider"),
			slog.String("idp", saved.IDP),
			slog.Int("deactivated_count", len(deactivatedIDs)),
		)
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, res)
	})
}

func (h *Handler) enforceSingleActiveFallback(acctCtx context.Context, targetID string, switchActive bool) error {
	items, err := h.store.List(acctCtx)
	if err != nil {
		return err
	}
	for _, it := range items {
		if !it.Enabled || it.ID == targetID {
			continue
		}
		if !switchActive {
			return providers.ErrSingleActiveIDPConflict
		}
		it.Enabled = false
		if _, err := h.store.Put(providers.WithExplicitDisable(acctCtx), it); err != nil {
			return err
		}
	}
	return nil
}

func (h *Handler) activateFallback(acctCtx context.Context, targetID string) (provider.Provider, []string, error) {
	target, err := h.store.Get(acctCtx, targetID)
	if err != nil {
		return provider.Provider{}, nil, err
	}
	items, err := h.store.List(acctCtx)
	if err != nil {
		return provider.Provider{}, nil, err
	}
	deactivated := make([]string, 0)
	for _, it := range items {
		if !it.Enabled || it.ID == target.ID {
			continue
		}
		it.Enabled = false
		if _, putErr := h.store.Put(providers.WithExplicitDisable(acctCtx), it); putErr != nil {
			return provider.Provider{}, nil, putErr
		}
		deactivated = append(deactivated, it.ID)
	}
	target.Enabled = true
	saved, err := h.store.Put(acctCtx, target)
	if err != nil {
		return provider.Provider{}, nil, err
	}
	return saved, deactivated, nil
}

// TestOidcProvider implements POST /api/v1/oidc-providers/{providerId}:test (`testOidcProvider`).
func (h *Handler) TestOidcProvider(w http.ResponseWriter, r *http.Request, providerId string, _ gen.TestOidcProviderParams) {
	principal, accountID, ok := h.authorize(w, r, "testOidcProvider")
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, accountID, func(w http.ResponseWriter, r *http.Request) {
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
		if err := validateIssuerURL(existing.Issuer, h.allowLoopbackHTTP); err != nil {
			h.logOutcome(r.Context(), slog.LevelInfo, accountID, "probe_invalid_issuer", slog.String("operation", "testOidcProvider"))
			kit.WriteError(w, r, err)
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
			h.logOutcome(r.Context(), slog.LevelInfo, accountID, "probe_unavailable",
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

func (h *Handler) withIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	principal enforcer.Principal,
	accountID string,
	next http.HandlerFunc,
) {
	reqWithAcct := r.WithContext(ports.WithAccount(r.Context(), accountID))
	vals := r.Header.Values(httpx.HeaderIdempotencyKey)
	if h.idempotency == nil || len(vals) == 0 {
		next.ServeHTTP(w, reqWithAcct)
		return
	}
	if len(vals) > 1 {
		writeInvalidIdempotencyKey(w, r.Context())
		return
	}
	rawKey := vals[0]
	key, valid := parseIdempotencyKey(rawKey)
	if !valid {
		if rawKey == "" {
			writeInvalidIdempotencyKey(w, r.Context())
			return
		}
		h.idempotency.Middleware(next).ServeHTTP(w, reqWithAcct)
		return
	}

	scoped := reqWithAcct.Clone(reqWithAcct.Context())
	scoped.Header.Set(httpx.HeaderIdempotencyKey, scopeIdempotencyKey(accountID, principal.Subject, key))
	h.idempotency.Middleware(next).ServeHTTP(w, scoped)
}

func writeInvalidIdempotencyKey(w http.ResponseWriter, ctx context.Context) {
	httpx.ErrorContext(
		w,
		ctx,
		http.StatusBadRequest,
		httpx.CodeInvalidRequest,
		httpx.Problem{
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
			Pointer: "/header/Idempotency-Key",
		},
	)
}

func parseIdempotencyKey(raw string) (string, bool) {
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

func scopeIdempotencyKey(accountID, subject, key string) string {
	sum := sha256.New()
	_, _ = sum.Write([]byte("provideradmin:v1"))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(strings.TrimSpace(accountID)))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(strings.TrimSpace(subject)))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(key))
	return "p:" + hex.EncodeToString(sum.Sum(nil))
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

func (h *Handler) normalizeAndValidate(p provider.Provider) (provider.Provider, error) {
	p = provider.Normalize(p)
	if err := provider.Validate(p); err != nil {
		return provider.Provider{}, err
	}
	if err := validateIssuerURL(p.Issuer, h.allowLoopbackHTTP); err != nil {
		return provider.Provider{}, err
	}
	for i, rawURI := range p.RedirectURIs {
		if err := validateRedirectURI(rawURI, i, h.allowLoopbackHTTP); err != nil {
			return provider.Provider{}, err
		}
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

func validateIssuerURL(raw string, allowLoopbackHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || strings.TrimSpace(u.Hostname()) == "" {
		return &provider.FieldError{
			Field:   "issuer",
			Message: "issuer must be a valid absolute https URL",
		}
	}
	if u.User != nil {
		return &provider.FieldError{
			Field:   "issuer",
			Message: "issuer must not contain embedded credentials",
		}
	}
	if !isAllowedScheme(u.Scheme, u.Hostname(), allowLoopbackHTTP) {
		return &provider.FieldError{
			Field:   "issuer",
			Message: "issuer must use https",
		}
	}
	return nil
}

func validateRedirectURI(raw string, idx int, allowLoopbackHTTP bool) error {
	field := fmt.Sprintf("redirect_uris/%d", idx)
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || strings.TrimSpace(u.Hostname()) == "" {
		return &provider.FieldError{
			Field:   field,
			Message: "redirect URI must be a valid absolute https URL",
		}
	}
	if u.User != nil {
		return &provider.FieldError{
			Field:   field,
			Message: "redirect URI must not contain embedded credentials",
		}
	}
	if !isAllowedScheme(u.Scheme, u.Hostname(), allowLoopbackHTTP) {
		return &provider.FieldError{
			Field:   field,
			Message: "redirect URI must use https",
		}
	}
	return nil
}

func isAllowedScheme(scheme, host string, allowLoopbackHTTP bool) bool {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "https":
		return true
	case "http":
		return allowLoopbackHTTP && isLoopbackHost(host)
	default:
		return false
	}
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.WithZone("").Unmap().IsLoopback()
	}
	return false
}

func (h *Handler) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	var fe *provider.FieldError
	if errors.As(err, &fe) && fe != nil {
		kit.WriteError(w, r, fe)
		return
	}
	if errors.Is(err, providers.ErrSingleActiveIDPConflict) {
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, "single_active_idp_conflict", errors.New("an organization can have at most one active SSO identity provider; use switch_active or activate to switch"))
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
	var c http.Client
	if h.httpClient != nil {
		c = *h.httpClient
	}
	if c.Timeout <= 0 || c.Timeout > timeout {
		c.Timeout = timeout
	}

	resolver := h.probeResolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}

	var baseTransport http.RoundTripper
	switch tr := c.Transport.(type) {
	case nil:
		cloned := http.DefaultTransport.(*http.Transport).Clone()
		cloned.Proxy = nil
		cloned.Dial = nil
		cloned.DialTLS = nil
		cloned.DialContext = safeProbeDialContext(cloned.DialContext, resolver, h.allowLoopbackHTTP)
		baseTransport = cloned
	case *http.Transport:
		cloned := tr.Clone()
		cloned.Proxy = nil
		cloned.Dial = nil
		cloned.DialTLS = nil
		cloned.DialContext = safeProbeDialContext(cloned.DialContext, resolver, h.allowLoopbackHTTP)
		if cloned.DialTLSContext != nil {
			cloned.DialTLSContext = safeProbeDialTLSContext(cloned.DialTLSContext, resolver, h.allowLoopbackHTTP)
		}
		baseTransport = cloned
	default:
		baseTransport = tr
	}

	c.Transport = &probeSSRFRoundTripper{
		base:              baseTransport,
		resolver:          resolver,
		allowLoopbackHTTP: h.allowLoopbackHTTP,
	}

	callerRedirect := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxProbeRedirects {
			return errSSRFBlocked
		}
		if len(via) > 0 && strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return errSSRFBlocked
		}
		if err := validateProbeURL(req.URL, h.allowLoopbackHTTP); err != nil {
			return err
		}
		if err := resolveAndCheckHost(req.Context(), req.URL.Hostname(), resolver, h.allowLoopbackHTTP); err != nil {
			return err
		}
		if callerRedirect != nil {
			return callerRedirect(req, via)
		}
		return nil
	}

	return &c
}

type probeSSRFRoundTripper struct {
	base              http.RoundTripper
	resolver          ProbeResolver
	allowLoopbackHTTP bool
}

func (rt *probeSSRFRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errSSRFBlocked
	}
	if err := validateProbeURL(req.URL, rt.allowLoopbackHTTP); err != nil {
		return nil, err
	}
	// If the underlying transport is not *http.Transport (so DialContext isn't
	// invoked by us), enforce DNS resolution checks here before forwarding.
	if _, isHTTPTransport := rt.base.(*http.Transport); !isHTTPTransport {
		if err := resolveAndCheckHost(req.Context(), req.URL.Hostname(), rt.resolver, rt.allowLoopbackHTTP); err != nil {
			return nil, err
		}
	}
	return rt.base.RoundTrip(req)
}

func validateProbeURL(u *url.URL, allowLoopbackHTTP bool) error {
	if u == nil || u.Host == "" || strings.TrimSpace(u.Hostname()) == "" {
		return errSSRFBlocked
	}
	if u.User != nil {
		return errSSRFBlocked
	}
	host := u.Hostname()
	if !isAllowedScheme(u.Scheme, host, allowLoopbackHTTP) {
		return errSSRFBlocked
	}
	if isBlockedProbeHost(host, allowLoopbackHTTP) {
		return errSSRFBlocked
	}
	if ip, ok := parseHostIP(host); ok {
		if isBlockedProbeIP(ip, allowLoopbackHTTP) {
			return errSSRFBlocked
		}
	}
	return nil
}

func isBlockedProbeHost(host string, allowLoopbackHTTP bool) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return true
	}
	if _, blocked := blockedMetadataHosts[h]; blocked {
		return true
	}
	if strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".local") {
		return true
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return !allowLoopbackHTTP
	}
	return false
}

func isBlockedProbeIP(addr netip.Addr, allowLoopbackHTTP bool) bool {
	if !addr.IsValid() {
		return true
	}
	ip := addr.WithZone("").Unmap()
	if ip.IsLoopback() {
		return !allowLoopbackHTTP
	}
	if ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() {
		return true
	}
	for _, pfx := range blockedProbePrefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

func parseHostIP(host string) (netip.Addr, bool) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr, true
	}
	if i := strings.IndexByte(host, '%'); i > 0 {
		if addr, err := netip.ParseAddr(host[:i]); err == nil {
			return addr, true
		}
	}
	return parseLegacyIPv4(host)
}

func parseLegacyIPv4(host string) (netip.Addr, bool) {
	if host == "" || strings.ContainsAny(host, ":[] ") {
		return netip.Addr{}, false
	}
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, part := range parts {
		if part == "" {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(part, 0, 64)
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	var combined uint32
	switch len(vals) {
	case 1:
		if vals[0] > 0xffffffff {
			return netip.Addr{}, false
		}
		combined = uint32(vals[0])
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return netip.Addr{}, false
		}
		combined = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return netip.Addr{}, false
		}
		combined = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
			return netip.Addr{}, false
		}
		combined = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	return netip.AddrFrom4([4]byte{
		byte(combined >> 24),
		byte(combined >> 16),
		byte(combined >> 8),
		byte(combined),
	}), true
}

func resolveAndCheckHost(ctx context.Context, host string, resolver ProbeResolver, allowLoopbackHTTP bool) error {
	if isBlockedProbeHost(host, allowLoopbackHTTP) {
		return errSSRFBlocked
	}
	if ip, ok := parseHostIP(host); ok {
		if isBlockedProbeIP(ip, allowLoopbackHTTP) {
			return errSSRFBlocked
		}
		return nil
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return errSSRFBlocked
	}
	for _, ip := range ips {
		if isBlockedProbeIP(ip, allowLoopbackHTTP) {
			return errSSRFBlocked
		}
	}
	return nil
}

func safeProbeDialContext(
	baseDial func(ctx context.Context, network, addr string) (net.Conn, error),
	resolver ProbeResolver,
	allowLoopbackHTTP bool,
) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if baseDial == nil {
		d := &net.Dialer{Timeout: DefaultProbeTimeout}
		baseDial = d.DialContext
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || isBlockedProbeHost(host, allowLoopbackHTTP) {
			return nil, errSSRFBlocked
		}
		if ip, ok := parseHostIP(host); ok {
			if isBlockedProbeIP(ip, allowLoopbackHTTP) {
				return nil, errSSRFBlocked
			}
			return baseDial(ctx, network, net.JoinHostPort(ip.WithZone("").Unmap().String(), port))
		}
		ips, err := resolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, errSSRFBlocked
		}
		for _, ip := range ips {
			if isBlockedProbeIP(ip, allowLoopbackHTTP) {
				return nil, errSSRFBlocked
			}
		}
		var dialErr error
		for _, ip := range ips {
			conn, cErr := baseDial(ctx, network, net.JoinHostPort(ip.WithZone("").Unmap().String(), port))
			if cErr == nil {
				return conn, nil
			}
			dialErr = cErr
		}
		return nil, dialErr
	}
}

func safeProbeDialTLSContext(
	baseDialTLS func(ctx context.Context, network, addr string) (net.Conn, error),
	resolver ProbeResolver,
	allowLoopbackHTTP bool,
) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, errSSRFBlocked
		}
		if err := resolveAndCheckHost(ctx, host, resolver, allowLoopbackHTTP); err != nil {
			return nil, err
		}
		return baseDialTLS(ctx, network, addr)
	}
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
		allowLoopbackHTTP := resolveAppAllowLoopbackHTTP(s.app)
		probeResolver := resolveAppProbeResolver(s.app)

		var idemRepo ports.Repo[httpx.IdempotencyRecord]
		if s.app.Repos != nil {
			idemRepo = s.app.Repos.Idempotency
		}

		// Cloud WireApp NEVER sets LocalMode=true: if Enforcer is nil, NewHandler
		// returns an error and s.handler stays nil so every request fails closed.
		h, err := NewHandler(Config{
			Store:             s.store,
			Enforcer:          enf,
			LocalMode:         false,
			Auditor:           auditor,
			HTTPClient:        httpClient,
			ProbeTimeout:      probeTimeout,
			AllowLoopbackHTTP: allowLoopbackHTTP,
			ProbeResolver:     probeResolver,
			MaxBodyBytes:      s.app.Config.MaxBodyBytes,
			IdempotencyRepo:   idemRepo,
			Clock:             s.app.Clock,
			Logger:            s.app.Logger,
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

func (s *providerAdminServer) ActivateOidcProvider(w http.ResponseWriter, r *http.Request, providerId string, params gen.ActivateOidcProviderParams) {
	if s.failClosedIfUnready(w, r) {
		return
	}
	s.handler.ActivateOidcProvider(w, r, providerId, params)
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

func resolveAppAllowLoopbackHTTP(a *app.App) bool {
	if a == nil || a.Repos == nil {
		return false
	}
	if raw, ok := a.Repos.Lookup(RepoKeyAllowLoopbackHTTP); ok {
		if allow, ok := raw.(bool); ok {
			return allow
		}
	}
	return false
}

func resolveAppProbeResolver(a *app.App) ProbeResolver {
	if a == nil || a.Repos == nil {
		return nil
	}
	if raw, ok := a.Repos.Lookup(RepoKeyProbeResolver); ok {
		if r, ok := raw.(ProbeResolver); ok && r != nil {
			return r
		}
	}
	return nil
}

// Package jevrouting implements the Cloud API HTTP handlers for CR-037:
//
// Level 1 — Platform Cloud JEV Engine & Default Profiles (platform_jev:read|write):
//   - GET    /api/v1/platform/jev
//   - PUT    /api/v1/platform/jev/settings
//   - GET    /api/v1/platform/jev/profiles
//   - POST   /api/v1/platform/jev/profiles
//   - PATCH  /api/v1/platform/jev/profiles/{profileId}
//   - DELETE /api/v1/platform/jev/profiles/{profileId}
//
// Level 2 — Team / Org JEV Routing Governance & Team Profiles (team_jev:read|admin):
//   - GET    /api/v1/team/jev
//   - PUT    /api/v1/team/jev/policy
//   - POST   /api/v1/team/jev/profiles
//   - PATCH  /api/v1/team/jev/profiles/{profileId}
//   - DELETE /api/v1/team/jev/profiles/{profileId}
//
// Level 3 — Individual / User JEV Profiles & Eligible Summary (user_jev:read|write):
//   - GET    /api/v1/me/jev
//   - POST   /api/v1/me/jev/profiles
//   - PATCH  /api/v1/me/jev/profiles/{profileId}
//   - DELETE /api/v1/me/jev/profiles/{profileId}
//
// Runtime JEV Prompt Decisioning + Mandatory Dip Billing (inference:use):
//   - POST   /api/v1/inference/jev/decide
package jevrouting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/jev"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	jevstore "github.com/hugo-ai/hugo/internal/store/jevrouting"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// RepoKeyStore registers *jevstore.Store on cloud App.Repos.
	RepoKeyStore = "jevrouting.store"
	// RepoKeyEngine registers *jev.Engine on cloud App.Repos.
	RepoKeyEngine = "jevrouting.engine"

	// LogEvent is the canonical structured log event name for CR-037 endpoints.
	LogEvent = "api.jev_routing"

	// Error codes returned in Problem Details responses.
	CodeTeamJevOrgRequired          = "team_jev_org_required"
	CodePersonalProfilesDisabled    = "personal_jev_profiles_disabled_by_team"
	CodeSystemProfileProtected      = "jev_system_profile_protected"
	CodeJevDisabled                 = "jev_disabled"
	CodeJevProfileDisabled          = "jev_profile_disabled"
	CodeJevModelNotEligible         = "jev_model_not_eligible"
	CodeJevNoEligibleCandidates     = "jev_no_eligible_candidates"
	maxRequestBodyBytes             = httpx.DefaultMaxBodyBytes
	personalAllowedOrgPolicyNotice  = "Your organization allows members to create and maintain personal JEV routing profiles."
	personalDisabledOrgPolicyNotice = "Your organization has disabled personal JEV routing profiles. Use Platform or Team profiles, or contact your Org Admin."
	personalStandalonePolicyNotice  = "Personal accounts can create and maintain custom JEV routing profiles."
)

// Authorizer evaluates Casbin authorization tuples.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// AuditAppender records tamper-evident tenant audit_events rows.
type AuditAppender interface {
	Append(ctx context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error)
}

// PlatformAuditAppender appends immutable hash-chained rows to platform_admin_audit.
type PlatformAuditAppender interface {
	Append(ctx context.Context, ev platformadmin.PlatformAdminAudit) (platformadmin.PlatformAdminAudit, error)
}

// Config configures the CR-037 JEV Routing API Handler.
type Config struct {
	Store              *jevstore.Store
	Engine             *jev.Engine
	Prices             ports.PriceCatalog
	Enforcer           Authorizer
	Auditor            AuditAppender
	PlatformAdminStore *platformadmin.Store
	PlatformAuditor    PlatformAuditAppender
	IdempotencyRepo    ports.Repo[httpx.IdempotencyRecord]
	Clock              ports.Clock
	Logger             *slog.Logger
}

// Handler serves all 16 CR-037 JEV Routing endpoints.
type Handler struct {
	store              *jevstore.Store
	engine             *jev.Engine
	prices             ports.PriceCatalog
	enforcer           Authorizer
	auditor            AuditAppender
	platformAdminStore *platformadmin.Store
	platformAuditor    PlatformAuditAppender
	idempotency        *httpx.IdempotencyMiddleware
	clock              ports.Clock
	logger             *slog.Logger
}

// New constructs a CR-037 Handler.
func New(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, errors.New("jevrouting api: store is required")
	}
	if cfg.Engine == nil {
		return nil, errors.New("jevrouting api: engine is required")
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
		idemRepo = fakes.NewMemoryRepo(
			httpx.IdempotencyRecordID,
			fakes.WithClone(httpx.CloneIdempotencyRecord),
		)
	}
	paAud := cfg.PlatformAuditor
	if paAud == nil && cfg.PlatformAdminStore != nil {
		paAud = cfg.PlatformAdminStore.Audit()
	}
	return &Handler{
		store:              cfg.Store,
		engine:             cfg.Engine,
		prices:             cfg.Prices,
		enforcer:           cfg.Enforcer,
		auditor:            cfg.Auditor,
		platformAdminStore: cfg.PlatformAdminStore,
		platformAuditor:    paAud,
		idempotency: httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  idemRepo,
			Clock: clk,
		}),
		clock:  clk,
		logger: logger,
	}, nil
}

// ---- Authorization & Helpers ----

func (h *Handler) authorizePlatform(w http.ResponseWriter, r *http.Request, obj, act string) (authzenforcer.Principal, bool) {
	ctx := r.Context()
	principal, hasPrincipal := authzenforcer.PrincipalFromContext(ctx)
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" {
		h.logOutcome(ctx, "", "", "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return authzenforcer.Principal{}, false
	}
	if h.enforcer == nil {
		h.logOutcome(ctx, "", principal.UserID, "enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("authorization enforcer unavailable"))
		return authzenforcer.Principal{}, false
	}
	allowed, err := h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, obj, act)
	if err != nil {
		h.logOutcome(ctx, "", principal.UserID, "authz_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization check failed"))
		return authzenforcer.Principal{}, false
	}
	if !allowed {
		h.logOutcome(ctx, "", principal.UserID, "forbidden")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, fmt.Errorf("missing platform permission %s:%s", obj, act))
		return authzenforcer.Principal{}, false
	}
	return principal, true
}

func (h *Handler) authorizeTenant(w http.ResponseWriter, r *http.Request, obj, act string) (authzenforcer.Principal, string, bool) {
	ctx := r.Context()
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		h.logOutcome(ctx, "", "", "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return authzenforcer.Principal{}, "", false
	}
	principal, hasPrincipal := authzenforcer.PrincipalFromContext(ctx)
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" {
		h.logOutcome(ctx, accountID, "", "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return authzenforcer.Principal{}, "", false
	}
	if h.enforcer == nil {
		h.logOutcome(ctx, accountID, principal.UserID, "enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("authorization enforcer unavailable"))
		return authzenforcer.Principal{}, "", false
	}
	dom := authzenforcer.DomainForAccount(accountID)
	allowed, enfErr := h.enforcer.Enforce(ctx, principal.Subject, dom, obj, act)
	if enfErr != nil {
		h.logOutcome(ctx, accountID, principal.UserID, "authz_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization check failed"))
		return authzenforcer.Principal{}, "", false
	}
	if !allowed {
		h.logOutcome(ctx, accountID, principal.UserID, "forbidden")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, fmt.Errorf("missing permission %s:%s", obj, act))
		return authzenforcer.Principal{}, "", false
	}
	return principal, accountID, true
}

func (h *Handler) requireOrgAccount(w http.ResponseWriter, r *http.Request, accountID string) (jevstore.AccountInfo, bool) {
	acct, err := h.store.LookupAccount(r.Context(), accountID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("account not found"))
			return jevstore.AccountInfo{}, false
		}
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to resolve account"))
		return jevstore.AccountInfo{}, false
	}
	if !strings.EqualFold(strings.TrimSpace(acct.Kind), "org") {
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, CodeTeamJevOrgRequired, errors.New("team JEV routing governance is only available on organization accounts"))
		return jevstore.AccountInfo{}, false
	}
	return acct, true
}

func (h *Handler) requireCallerUserID(w http.ResponseWriter, r *http.Request, principal authzenforcer.Principal) (string, bool) {
	uid := strings.TrimSpace(principal.UserID)
	if uid == "" {
		sub := strings.TrimSpace(principal.Subject)
		if strings.HasPrefix(sub, "user:") {
			uid = strings.TrimSpace(strings.TrimPrefix(sub, "user:"))
		}
	}
	if uid == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authenticated user identity required"))
		return "", false
	}
	return uid, true
}

func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, scopeKey string, next func(http.ResponseWriter, *http.Request)) {
	if h.idempotency == nil || strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
		next(w, r)
		return
	}
	ctx := ports.WithAccount(r.Context(), scopeKey)
	h.idempotency.Middleware(http.HandlerFunc(next)).ServeHTTP(w, r.WithContext(ctx))
}

// runPlatformMutation executes mutate and appends an immutable platform_admin_audit
// row atomically inside platformadmin.Store.InSerializedTx (fail-closed: an audit
// failure rolls back the state mutation).
func (h *Handler) runPlatformMutation(
	ctx context.Context,
	actor, action, reason string,
	mutate func(txCtx context.Context, txStore *jevstore.Store) (targetID string, metadata map[string]any, err error),
) error {
	if actor == "" {
		actor = "platform-admin"
	}
	buildAudit := func(targetID string, metadata map[string]any) platformadmin.PlatformAdminAudit {
		meta := platformadmin.JSONMap{}
		for k, v := range metadata {
			meta[k] = v
		}
		return platformadmin.PlatformAdminAudit{
			At:           h.clock.Now().UTC(),
			Actor:        actor,
			Action:       action,
			ResourceType: "jev_routing",
			ResourceID:   targetID,
			Outcome:      "allow",
			Reason:       strings.TrimSpace(reason),
			Metadata:     meta,
		}
	}
	if h.platformAdminStore != nil {
		return h.platformAdminStore.InSerializedTx(ctx, "hugo:platform_admin:jev", func(txCtx context.Context) error {
			txStore := h.store.WithTx(h.platformAdminStore.TxDB(txCtx))
			targetID, meta, err := mutate(txCtx, txStore)
			if err != nil {
				return err
			}
			if _, err := h.platformAdminStore.Audit().Append(txCtx, buildAudit(targetID, meta)); err != nil {
				if h.logger != nil {
					h.logger.ErrorContext(txCtx, "platform_jev: failed to append platform_admin_audit; rolling back mutation", "action", action, "error", err)
				}
				return fmt.Errorf("platform_jev: append audit: %w", err)
			}
			return nil
		})
	}
	targetID, meta, err := mutate(ctx, h.store)
	if err != nil {
		return err
	}
	if h.platformAuditor != nil {
		if _, err := h.platformAuditor.Append(ctx, buildAudit(targetID, meta)); err != nil {
			if h.logger != nil {
				h.logger.ErrorContext(ctx, "platform_jev: failed to append platform_admin_audit", "action", action, "error", err)
			}
			return fmt.Errorf("platform_jev: append audit: %w", err)
		}
	}
	return nil
}

func (h *Handler) recordTenantAudit(ctx context.Context, accountID, actor, action, target string) {
	if h == nil || h.auditor == nil {
		return
	}
	if actor == "" {
		actor = "system"
	}
	kind := "jev_routing"
	tgt := target
	_, _ = h.auditor.Append(ports.WithAccount(ctx, accountID), approvals.AuditEvent{
		AccountID: accountID,
		At:        h.clock.Now().UTC(),
		Actor:     actor,
		Action:    action,
		Kind:      &kind,
		Target:    &tgt,
		Outcome:   "ok",
	})
}

func (h *Handler) logOutcome(ctx context.Context, accountID, userID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("user_id", userID),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

func decodeJSONBody(r *http.Request, dst any) error {
	if r == nil || r.Body == nil {
		return errors.New("empty request body")
	}
	lr := io.LimitReader(r.Body, maxRequestBodyBytes+1)
	raw, err := io.ReadAll(lr)
	if err != nil {
		return errors.New("failed to read request body")
	}
	if int64(len(raw)) > maxRequestBodyBytes {
		return errors.New("request body exceeds maximum allowed size")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func (h *Handler) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	ctx := r.Context()
	switch {
	case errors.Is(err, ports.ErrNotFound):
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("routing profile not found"))
	case errors.Is(err, jevstore.ErrSystemProfileProtected):
		httpx.ErrorContext(w, ctx, http.StatusConflict, CodeSystemProfileProtected, errors.New("system profile cannot be deleted"))
	case errors.Is(err, ports.ErrConflict):
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
	case errors.Is(err, ports.ErrInvalidInput):
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
	case errors.Is(err, jev.ErrJevDisabled):
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, CodeJevDisabled, err)
	case errors.Is(err, jev.ErrPersonalProfilesDisabled):
		httpx.ErrorContext(w, ctx, http.StatusForbidden, CodePersonalProfilesDisabled, err)
	case errors.Is(err, jev.ErrProfileDisabled):
		httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeJevProfileDisabled, err)
	case errors.Is(err, jev.ErrModelNotEligible):
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, CodeJevModelNotEligible, err)
	case errors.Is(err, jev.ErrNoEligibleCandidates):
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, CodeJevNoEligibleCandidates, err)
	default:
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("internal error"))
	}
}

func (h *Handler) listClassifierCandidates(ctx context.Context) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, 8)
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" {
			return
		}
		if _, dup := seen[m]; !dup {
			seen[m] = struct{}{}
			out = append(out, m)
		}
	}
	add(jevstore.DefaultClassifierModel)
	add("gemini-3-flash-preview")
	add("gemini-3.1-flash-lite")
	add("gemini-3.5-flash")
	add("gpt-4o-mini")
	add("claude-3-5-haiku")
	if h.prices != nil {
		if list, err := h.prices.ListPrices(ctx); err == nil {
			for _, p := range list {
				if p.Enabled && (p.SKUKind == ports.UsageKindLLM || p.SKUKind == ports.UsageKindRouter) && p.Model != jevstore.DefaultDipSKU {
					add(p.Model)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// =============================================================================
// Level 1: Platform Cloud JEV Settings & Profiles
// =============================================================================

// GetPlatformJevConfig handles GET /api/v1/platform/jev.
func (h *Handler) GetPlatformJevConfig(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authorizePlatform(w, r, "platform_jev", "read"); !ok {
		return
	}
	settings, err := h.store.GetPlatformSettings(r.Context())
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	profiles, err := h.store.ListPlatformProfiles(r.Context())
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	metrics, err := h.store.AggregateDipMetrics(r.Context())
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	resp := gen.PlatformJevOverview{
		Settings:             toGenPlatformSettings(settings),
		Metrics:              toGenDipMetrics(metrics),
		Profiles:             toGenProfiles(profiles),
		ClassifierCandidates: h.listClassifierCandidates(r.Context()),
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// PutPlatformJevSettings handles PUT /api/v1/platform/jev/settings.
func (h *Handler) PutPlatformJevSettings(w http.ResponseWriter, r *http.Request, _ gen.PutPlatformJevSettingsParams) {
	principal, ok := h.authorizePlatform(w, r, "platform_jev", "write")
	if !ok {
		return
	}
	h.withIdempotency(w, r, "platform", func(w http.ResponseWriter, r *http.Request) {
		var body gen.PutPlatformJevSettingsRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		reason := ""
		if body.Reason != nil {
			reason = *body.Reason
		}
		var saved jevstore.PlatformSettings
		err := h.runPlatformMutation(r.Context(), principal.Subject, "platform_jev.settings.updated", reason, func(txCtx context.Context, txStore *jevstore.Store) (string, map[string]any, error) {
			var mErr error
			saved, mErr = txStore.UpsertPlatformSettings(txCtx, jevstore.UpsertPlatformSettingsInput{
				Enabled:                 body.Enabled,
				ClassifierModel:         body.ClassifierModel,
				DipFeeMicros:            body.DipFeeMicros,
				IncludeClassifierTokens: body.IncludeClassifierTokens,
				ExpectedVersion:         body.ExpectedVersion,
				UpdatedBy:               principal.Subject,
			})
			if mErr != nil {
				return "", nil, mErr
			}
			return saved.ID, map[string]any{
				"enabled":                   saved.Enabled,
				"classifier_model":          saved.ClassifierModel,
				"dip_fee_micros":            saved.DipFeeMicros,
				"include_classifier_tokens": saved.IncludeClassifierTokens,
				"version":                   saved.Version,
			}, nil
		})
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, toGenPlatformSettings(saved))
	})
}

// ListPlatformJevProfiles handles GET /api/v1/platform/jev/profiles.
func (h *Handler) ListPlatformJevProfiles(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authorizePlatform(w, r, "platform_jev", "read"); !ok {
		return
	}
	profiles, err := h.store.ListPlatformProfiles(r.Context())
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, gen.JevRoutingProfileListResponse{
		Items: toGenProfiles(profiles),
	})
}

// CreatePlatformJevProfile handles POST /api/v1/platform/jev/profiles.
func (h *Handler) CreatePlatformJevProfile(w http.ResponseWriter, r *http.Request, _ gen.CreatePlatformJevProfileParams) {
	principal, ok := h.authorizePlatform(w, r, "platform_jev", "write")
	if !ok {
		return
	}
	h.withIdempotency(w, r, "platform", func(w http.ResponseWriter, r *http.Request) {
		var body gen.CreateJevRoutingProfileRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		var created jevstore.Profile
		err := h.runPlatformMutation(r.Context(), principal.Subject, "platform_jev.profile.created", "", func(txCtx context.Context, txStore *jevstore.Store) (string, map[string]any, error) {
			var mErr error
			created, mErr = txStore.CreateProfile(txCtx, fromCreateRequest(jevstore.ScopePlatform, "", "", principal.Subject, body))
			if mErr != nil {
				return "", nil, mErr
			}
			return created.ID, map[string]any{
				"slug":         created.Slug,
				"display_name": created.DisplayName,
			}, nil
		})
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, toGenProfile(created))
	})
}

// UpdatePlatformJevProfile handles PATCH /api/v1/platform/jev/profiles/{profileId}.
func (h *Handler) UpdatePlatformJevProfile(w http.ResponseWriter, r *http.Request, profileId string, _ gen.UpdatePlatformJevProfileParams) {
	principal, ok := h.authorizePlatform(w, r, "platform_jev", "write")
	if !ok {
		return
	}
	h.withIdempotency(w, r, "platform", func(w http.ResponseWriter, r *http.Request) {
		var body gen.UpdateJevRoutingProfileRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		var updated jevstore.Profile
		err := h.runPlatformMutation(r.Context(), principal.Subject, "platform_jev.profile.updated", "", func(txCtx context.Context, txStore *jevstore.Store) (string, map[string]any, error) {
			var mErr error
			updated, mErr = txStore.UpdateProfile(txCtx, fromUpdateRequest(profileId, jevstore.ScopePlatform, "", "", principal.Subject, body))
			if mErr != nil {
				return "", nil, mErr
			}
			return updated.ID, map[string]any{
				"slug":    updated.Slug,
				"enabled": updated.Enabled,
				"version": updated.Version,
			}, nil
		})
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, toGenProfile(updated))
	})
}

// DeletePlatformJevProfile handles DELETE /api/v1/platform/jev/profiles/{profileId}.
func (h *Handler) DeletePlatformJevProfile(w http.ResponseWriter, r *http.Request, profileId string) {
	principal, ok := h.authorizePlatform(w, r, "platform_jev", "write")
	if !ok {
		return
	}
	err := h.runPlatformMutation(r.Context(), principal.Subject, "platform_jev.profile.deleted", "", func(txCtx context.Context, txStore *jevstore.Store) (string, map[string]any, error) {
		deleted, mErr := txStore.DeleteProfile(txCtx, jevstore.ScopePlatform, "", "", profileId)
		if mErr != nil {
			return "", nil, mErr
		}
		return deleted.ID, map[string]any{
			"slug": deleted.Slug,
		}, nil
	})
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// =============================================================================
// Level 2: Team / Org JEV Routing Governance & Team Profiles
// =============================================================================

// GetTeamJevConfig handles GET /api/v1/team/jev.
func (h *Handler) GetTeamJevConfig(w http.ResponseWriter, r *http.Request) {
	_, accountID, ok := h.authorizeTenant(w, r, "team_jev", "read")
	if !ok {
		return
	}
	acct, ok := h.requireOrgAccount(w, r, accountID)
	if !ok {
		return
	}
	cfg, err := h.buildTeamJevConfig(r.Context(), acct)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, cfg)
}

// PutTeamJevPolicy handles PUT /api/v1/team/jev/policy.
func (h *Handler) PutTeamJevPolicy(w http.ResponseWriter, r *http.Request, _ gen.PutTeamJevPolicyParams) {
	principal, accountID, ok := h.authorizeTenant(w, r, "team_jev", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireOrgAccount(w, r, accountID)
	if !ok {
		return
	}
	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var body gen.PutTeamJevPolicyRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		_, err := h.store.UpsertTeamPolicy(r.Context(), jevstore.UpsertTeamPolicyInput{
			AccountID:                    accountID,
			AllowPersonalRoutingProfiles: body.AllowPersonalRoutingProfiles,
			EnabledPlatformProfileIDs:    body.EnabledPlatformProfileIds,
			DefaultProfileID:             body.DefaultProfileId,
			ExpectedVersion:              body.ExpectedVersion,
			UpdatedBy:                    principal.Subject,
		})
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordTenantAudit(r.Context(), accountID, principal.Subject, "team_jev.policy.updated", accountID)
		cfg, err := h.buildTeamJevConfig(r.Context(), acct)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, cfg)
	})
}

// CreateTeamJevProfile handles POST /api/v1/team/jev/profiles.
func (h *Handler) CreateTeamJevProfile(w http.ResponseWriter, r *http.Request, _ gen.CreateTeamJevProfileParams) {
	principal, accountID, ok := h.authorizeTenant(w, r, "team_jev", "admin")
	if !ok {
		return
	}
	if _, ok := h.requireOrgAccount(w, r, accountID); !ok {
		return
	}
	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var body gen.CreateJevRoutingProfileRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		created, err := h.store.CreateProfile(r.Context(), fromCreateRequest(jevstore.ScopeTeam, accountID, "", principal.Subject, body))
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordTenantAudit(r.Context(), accountID, principal.Subject, "team_jev.profile.created", created.ID)
		httpx.WriteJSON(w, http.StatusCreated, toGenProfile(created))
	})
}

// UpdateTeamJevProfile handles PATCH /api/v1/team/jev/profiles/{profileId}.
func (h *Handler) UpdateTeamJevProfile(w http.ResponseWriter, r *http.Request, profileId string, _ gen.UpdateTeamJevProfileParams) {
	principal, accountID, ok := h.authorizeTenant(w, r, "team_jev", "admin")
	if !ok {
		return
	}
	if _, ok := h.requireOrgAccount(w, r, accountID); !ok {
		return
	}
	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var body gen.UpdateJevRoutingProfileRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		updated, err := h.store.UpdateProfile(r.Context(), fromUpdateRequest(profileId, jevstore.ScopeTeam, accountID, "", principal.Subject, body))
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordTenantAudit(r.Context(), accountID, principal.Subject, "team_jev.profile.updated", updated.ID)
		httpx.WriteJSON(w, http.StatusOK, toGenProfile(updated))
	})
}

// DeleteTeamJevProfile handles DELETE /api/v1/team/jev/profiles/{profileId}.
func (h *Handler) DeleteTeamJevProfile(w http.ResponseWriter, r *http.Request, profileId string) {
	principal, accountID, ok := h.authorizeTenant(w, r, "team_jev", "admin")
	if !ok {
		return
	}
	if _, ok := h.requireOrgAccount(w, r, accountID); !ok {
		return
	}
	deleted, err := h.store.DeleteProfile(r.Context(), jevstore.ScopeTeam, accountID, "", profileId)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	h.recordTenantAudit(r.Context(), accountID, principal.Subject, "team_jev.profile.deleted", deleted.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) buildTeamJevConfig(ctx context.Context, acct jevstore.AccountInfo) (gen.TeamJevConfig, error) {
	settings, err := h.store.GetPlatformSettings(ctx)
	if err != nil {
		return gen.TeamJevConfig{}, err
	}
	pol, err := h.store.GetTeamPolicy(ctx, acct.ID)
	if err != nil {
		return gen.TeamJevConfig{}, err
	}
	platProfiles, err := h.store.ListPlatformProfiles(ctx)
	if err != nil {
		return gen.TeamJevConfig{}, err
	}
	teamProfiles, err := h.store.ListTeamProfiles(ctx, acct.ID)
	if err != nil {
		return gen.TeamJevConfig{}, err
	}

	avail := make([]gen.JevPlatformProfileAvailability, 0, len(platProfiles))
	for _, p := range platProfiles {
		avail = append(avail, gen.JevPlatformProfileAvailability{
			Profile:        toGenProfile(p),
			EnabledForTeam: p.Enabled && jevstore.IsPlatformProfileEnabledForTeam(pol, p.ID),
		})
	}
	var defPtr *string
	if pol.DefaultProfileID != "" {
		d := pol.DefaultProfileID
		defPtr = &d
	}
	enabledIDs := pol.EnabledPlatformProfileIDs
	if enabledIDs == nil {
		enabledIDs = []string{}
	}
	return gen.TeamJevConfig{
		AccountId:                    acct.ID,
		AccountName:                  acct.Name,
		AccountKind:                  gen.TeamJevConfigAccountKindOrg,
		JevEnabled:                   settings.Enabled,
		DipFeeMicros:                 settings.DipFeeMicros,
		AllowPersonalRoutingProfiles: pol.AllowPersonalRoutingProfiles,
		PlatformProfilesConfigured:   pol.PlatformProfilesConfigured,
		EnabledPlatformProfileIds:    enabledIDs,
		DefaultProfileId:             defPtr,
		PlatformProfiles:             avail,
		TeamProfiles:                 toGenProfiles(teamProfiles),
		Version:                      pol.Version,
		UpdatedBy:                    pol.UpdatedBy,
		UpdatedAt:                    pol.UpdatedAt,
	}, nil
}

// =============================================================================
// Level 3: Individual / User JEV Routing Profiles & Eligible View
// =============================================================================

func (h *Handler) checkCanManagePersonalProfiles(ctx context.Context, accountID string) (acct jevstore.AccountInfo, allowed bool, notice string, pol jevstore.TeamPolicy, err error) {
	acct, err = h.store.LookupAccount(ctx, accountID)
	if err != nil {
		return jevstore.AccountInfo{}, false, "", jevstore.TeamPolicy{}, err
	}
	if !strings.EqualFold(acct.Kind, "org") {
		return acct, true, personalStandalonePolicyNotice, jevstore.TeamPolicy{
			AccountID:                    accountID,
			AllowPersonalRoutingProfiles: true,
			PlatformProfilesConfigured:   false,
		}, nil
	}
	pol, err = h.store.GetTeamPolicy(ctx, accountID)
	if err != nil {
		return jevstore.AccountInfo{}, false, "", jevstore.TeamPolicy{}, err
	}
	if pol.AllowPersonalRoutingProfiles {
		return acct, true, personalAllowedOrgPolicyNotice, pol, nil
	}
	return acct, false, personalDisabledOrgPolicyNotice, pol, nil
}

// GetMyJevRoutingConfig handles GET /api/v1/me/jev.
func (h *Handler) GetMyJevRoutingConfig(w http.ResponseWriter, r *http.Request) {
	principal, accountID, ok := h.authorizeTenant(w, r, "user_jev", "read")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	acct, canManage, notice, pol, err := h.checkCanManagePersonalProfiles(r.Context(), accountID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	settings, err := h.store.GetPlatformSettings(r.Context())
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	isOrg := strings.EqualFold(acct.Kind, "org")

	platAll, err := h.store.ListPlatformProfiles(r.Context())
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	platEligible := make([]jevstore.Profile, 0, len(platAll))
	for _, p := range platAll {
		if !p.Enabled {
			continue
		}
		if isOrg && !jevstore.IsPlatformProfileEnabledForTeam(pol, p.ID) {
			continue
		}
		platEligible = append(platEligible, p)
	}

	var teamProfiles []jevstore.Profile
	if isOrg {
		teamAll, err := h.store.ListTeamProfiles(r.Context(), accountID)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		for _, p := range teamAll {
			if p.Enabled {
				teamProfiles = append(teamProfiles, p)
			}
		}
	}

	personalProfiles, err := h.store.ListPersonalProfiles(r.Context(), accountID, userID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}

	userDisplay := userID
	if uInfo, uErr := h.store.LookupUser(r.Context(), userID); uErr == nil && uInfo.DisplayName != "" {
		userDisplay = uInfo.DisplayName
	}

	acctKind := gen.MyJevRoutingConfigAccountKindPersonal
	if isOrg {
		acctKind = gen.MyJevRoutingConfigAccountKindOrg
	}

	resp := gen.MyJevRoutingConfig{
		AccountId:                    acct.ID,
		AccountName:                  acct.Name,
		AccountKind:                  acctKind,
		UserId:                       userID,
		UserDisplayName:              userDisplay,
		JevEnabled:                   settings.Enabled,
		DipFeeMicros:                 settings.DipFeeMicros,
		CanManagePersonalProfiles:    canManage,
		PersonalProfilesPolicyNotice: notice,
		PlatformProfiles:             toGenProfiles(platEligible),
		TeamProfiles:                 toGenProfiles(teamProfiles),
		PersonalProfiles:             toGenProfiles(personalProfiles),
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// CreateMyJevProfile handles POST /api/v1/me/jev/profiles.
func (h *Handler) CreateMyJevProfile(w http.ResponseWriter, r *http.Request, _ gen.CreateMyJevProfileParams) {
	principal, accountID, ok := h.authorizeTenant(w, r, "user_jev", "write")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	_, canManage, notice, _, err := h.checkCanManagePersonalProfiles(r.Context(), accountID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	if !canManage {
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, CodePersonalProfilesDisabled, errors.New(notice))
		return
	}
	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var body gen.CreateJevRoutingProfileRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		created, err := h.store.CreateProfile(r.Context(), fromCreateRequest(jevstore.ScopeIndividual, accountID, userID, principal.Subject, body))
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordTenantAudit(r.Context(), accountID, principal.Subject, "user_jev.profile.created", created.ID)
		httpx.WriteJSON(w, http.StatusCreated, toGenProfile(created))
	})
}

// UpdateMyJevProfile handles PATCH /api/v1/me/jev/profiles/{profileId}.
func (h *Handler) UpdateMyJevProfile(w http.ResponseWriter, r *http.Request, profileId string, _ gen.UpdateMyJevProfileParams) {
	principal, accountID, ok := h.authorizeTenant(w, r, "user_jev", "write")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	_, canManage, notice, _, err := h.checkCanManagePersonalProfiles(r.Context(), accountID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	if !canManage {
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, CodePersonalProfilesDisabled, errors.New(notice))
		return
	}
	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var body gen.UpdateJevRoutingProfileRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		updated, err := h.store.UpdateProfile(r.Context(), fromUpdateRequest(profileId, jevstore.ScopeIndividual, accountID, userID, principal.Subject, body))
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordTenantAudit(r.Context(), accountID, principal.Subject, "user_jev.profile.updated", updated.ID)
		httpx.WriteJSON(w, http.StatusOK, toGenProfile(updated))
	})
}

// DeleteMyJevProfile handles DELETE /api/v1/me/jev/profiles/{profileId}.
func (h *Handler) DeleteMyJevProfile(w http.ResponseWriter, r *http.Request, profileId string) {
	principal, accountID, ok := h.authorizeTenant(w, r, "user_jev", "write")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	_, canManage, notice, _, err := h.checkCanManagePersonalProfiles(r.Context(), accountID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	if !canManage {
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, CodePersonalProfilesDisabled, errors.New(notice))
		return
	}
	deleted, err := h.store.DeleteProfile(r.Context(), jevstore.ScopeIndividual, accountID, userID, profileId)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	h.recordTenantAudit(r.Context(), accountID, principal.Subject, "user_jev.profile.deleted", deleted.ID)
	w.WriteHeader(http.StatusNoContent)
}

// =============================================================================
// Runtime JEV Prompt Decisioning + Mandatory Dip Billing
// =============================================================================

// DecideJevModel handles POST /api/v1/inference/jev/decide.
func (h *Handler) DecideJevModel(w http.ResponseWriter, r *http.Request, params gen.DecideJevModelParams) {
	principal, accountID, ok := h.authorizeTenant(w, r, "inference", "use")
	if !ok {
		return
	}
	userID := strings.TrimSpace(principal.UserID)
	if userID == "" && strings.HasPrefix(principal.Subject, "user:") {
		userID = strings.TrimSpace(strings.TrimPrefix(principal.Subject, "user:"))
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var body gen.JevDecideRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		idemKey := ""
		if params.IdempotencyKey != nil {
			idemKey = strings.TrimSpace(*params.IdempotencyKey)
		}
		if idemKey == "" && body.IdempotencyKey != nil {
			idemKey = strings.TrimSpace(*body.IdempotencyKey)
		}
		res, err := h.engine.Decide(r.Context(), jev.DecideInput{
			AccountID:      accountID,
			UserID:         userID,
			SelectionMode:  jev.SelectionMode(body.SelectionMode),
			DirectModelRef: derefStr(body.DirectModelRef),
			ProfileID:      derefStr(body.ProfileId),
			ProfileSlug:    derefStr(body.ProfileSlug),
			Prompt:         derefStr(body.Prompt),
			BotID:          derefStr(body.BotId),
			RunID:          derefStr(body.RunId),
			ConversationID: derefStr(body.ConversationId),
			DryRun:         body.DryRun != nil && *body.DryRun,
			IdempotencyKey: idemKey,
		})
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, toGenDecideResponse(res))
	})
}

// ---- Wire / Mapping Helpers ----

func fromCreateRequest(scope jevstore.Scope, accountID, ownerUserID, actor string, body gen.CreateJevRoutingProfileRequest) jevstore.CreateProfileInput {
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	costW := 34
	if body.CostWeight != nil {
		costW = int(*body.CostWeight)
	}
	qualW := 33
	if body.QualityWeight != nil {
		qualW = int(*body.QualityWeight)
	}
	latW := 33
	if body.LatencyWeight != nil {
		latW = int(*body.LatencyWeight)
	}
	simpleMax := jevstore.DefaultSimpleMaxChars
	if body.SimpleMaxChars != nil {
		simpleMax = int(*body.SimpleMaxChars)
	}
	complexMin := jevstore.DefaultComplexMinChars
	if body.ComplexMinChars != nil {
		complexMin = int(*body.ComplexMinChars)
	}
	maxTier := jevstore.MaxCostTierFlagship
	if body.MaxCostTier != nil {
		maxTier = jevstore.MaxCostTier(*body.MaxCostTier)
	}
	var candidates []string
	if body.CandidateModels != nil {
		candidates = *body.CandidateModels
	}
	return jevstore.CreateProfileInput{
		Scope:           scope,
		AccountID:       accountID,
		OwnerUserID:     ownerUserID,
		Slug:            body.Slug,
		DisplayName:     body.DisplayName,
		Description:     derefStr(body.Description),
		IsSystem:        false,
		Enabled:         enabled,
		CostWeight:      costW,
		QualityWeight:   qualW,
		LatencyWeight:   latW,
		SimpleMaxChars:  simpleMax,
		ComplexMinChars: complexMin,
		MaxCostTier:     maxTier,
		CandidateModels: candidates,
		RoutingRules:    fromGenRoutingRules(body.RoutingRules),
		Actor:           actor,
	}
}

func fromUpdateRequest(id string, scope jevstore.Scope, accountID, ownerUserID, actor string, body gen.UpdateJevRoutingProfileRequest) jevstore.UpdateProfileInput {
	in := jevstore.UpdateProfileInput{
		ID:              id,
		Scope:           scope,
		AccountID:       accountID,
		OwnerUserID:     ownerUserID,
		DisplayName:     body.DisplayName,
		Description:     body.Description,
		Enabled:         body.Enabled,
		CandidateModels: body.CandidateModels,
		ExpectedVersion: body.ExpectedVersion,
		Actor:           actor,
	}
	if body.CostWeight != nil {
		v := int(*body.CostWeight)
		in.CostWeight = &v
	}
	if body.QualityWeight != nil {
		v := int(*body.QualityWeight)
		in.QualityWeight = &v
	}
	if body.LatencyWeight != nil {
		v := int(*body.LatencyWeight)
		in.LatencyWeight = &v
	}
	if body.SimpleMaxChars != nil {
		v := int(*body.SimpleMaxChars)
		in.SimpleMaxChars = &v
	}
	if body.ComplexMinChars != nil {
		v := int(*body.ComplexMinChars)
		in.ComplexMinChars = &v
	}
	if body.MaxCostTier != nil {
		v := jevstore.MaxCostTier(*body.MaxCostTier)
		in.MaxCostTier = &v
	}
	if body.RoutingRules != nil {
		v := fromGenRoutingRules(body.RoutingRules)
		in.RoutingRules = &v
	}
	return in
}

func fromGenRoutingRules(in *gen.JevRoutingRules) jevstore.RoutingRules {
	if in == nil {
		return jevstore.RoutingRules{}
	}
	return jevstore.RoutingRules{
		PreferBYOK:           in.PreferByok != nil && *in.PreferByok,
		PreferToolsModel:     in.PreferToolsModel != nil && *in.PreferToolsModel,
		PreferReasoningModel: in.PreferReasoningModel != nil && *in.PreferReasoningModel,
		SystemHint:           derefStr(in.SystemHint),
	}
}

func toGenPlatformSettings(s jevstore.PlatformSettings) gen.PlatformJevSettings {
	return gen.PlatformJevSettings{
		Enabled:                 s.Enabled,
		ClassifierModel:         s.ClassifierModel,
		DipFeeMicros:            s.DipFeeMicros,
		DipPricePer1kUsd:        s.DipPricePer1kUSD(),
		DipSku:                  s.DipSKU,
		IncludeClassifierTokens: s.IncludeClassifierTokens,
		Version:                 s.Version,
		UpdatedBy:               s.UpdatedBy,
		UpdatedAt:               s.UpdatedAt,
	}
}

func toGenDipMetrics(m jevstore.DipMetrics) gen.JevDipMetricsSummary {
	return gen.JevDipMetricsSummary{
		TotalDips:              m.TotalDips,
		CloudDipsBilled:        m.CloudDipsBilled,
		ByokDipsBilled:         m.ByokDipsBilled,
		TeamByokDipsBilled:     m.TeamByokDipsBilled,
		PersonalByokDipsBilled: m.PersonalByokDipsBilled,
		TotalDipRevenueMicros:  m.TotalDipRevenueMicros,
	}
}

func toGenProfile(p jevstore.Profile) gen.JevRoutingProfile {
	var acctPtr *string
	if p.AccountID != "" {
		v := p.AccountID
		acctPtr = &v
	}
	var ownerPtr *string
	if p.OwnerUserID != "" {
		v := p.OwnerUserID
		ownerPtr = &v
	}
	var createdByPtr *string
	if p.CreatedBy != "" {
		v := p.CreatedBy
		createdByPtr = &v
	}
	var updatedByPtr *string
	if p.UpdatedBy != "" {
		v := p.UpdatedBy
		updatedByPtr = &v
	}
	cands := p.CandidateModels
	if cands == nil {
		cands = []string{}
	}
	preferByok := p.RoutingRules.PreferBYOK
	preferTools := p.RoutingRules.PreferToolsModel
	preferReason := p.RoutingRules.PreferReasoningModel
	var hintPtr *string
	if p.RoutingRules.SystemHint != "" {
		v := p.RoutingRules.SystemHint
		hintPtr = &v
	}
	return gen.JevRoutingProfile{
		Id:              p.ID,
		Scope:           gen.JevProfileScope(p.Scope),
		AccountId:       acctPtr,
		OwnerUserId:     ownerPtr,
		Slug:            p.Slug,
		DisplayName:     p.DisplayName,
		Description:     p.Description,
		IsSystem:        p.IsSystem,
		Enabled:         p.Enabled,
		CostWeight:      int32(p.CostWeight),
		QualityWeight:   int32(p.QualityWeight),
		LatencyWeight:   int32(p.LatencyWeight),
		SimpleMaxChars:  int32(p.SimpleMaxChars),
		ComplexMinChars: int32(p.ComplexMinChars),
		MaxCostTier:     gen.JevMaxCostTier(p.MaxCostTier),
		CandidateModels: cands,
		RoutingRules: gen.JevRoutingRules{
			PreferByok:           &preferByok,
			PreferToolsModel:     &preferTools,
			PreferReasoningModel: &preferReason,
			SystemHint:           hintPtr,
		},
		Version:   p.Version,
		CreatedBy: createdByPtr,
		UpdatedBy: updatedByPtr,
		CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt,
	}
}

func toGenProfiles(list []jevstore.Profile) []gen.JevRoutingProfile {
	out := make([]gen.JevRoutingProfile, len(list))
	for i, p := range list {
		out[i] = toGenProfile(p)
	}
	return out
}

func toGenDecideResponse(r jev.DecideResult) gen.JevDecideResponse {
	var profIDPtr *string
	if r.ProfileID != "" {
		v := r.ProfileID
		profIDPtr = &v
	}
	var profNamePtr *string
	if r.ProfileName != "" {
		v := r.ProfileName
		profNamePtr = &v
	}
	var profScopePtr *gen.JevProfileScope
	if r.ProfileScope != "" {
		v := gen.JevProfileScope(r.ProfileScope)
		profScopePtr = &v
	}
	var ledgerIDPtr *string
	if r.UsageLedgerID != "" {
		v := r.UsageLedgerID
		ledgerIDPtr = &v
	}
	cues := r.PromptSignals.Cues
	if cues == nil {
		cues = []string{}
	}
	return gen.JevDecideResponse{
		DecisionId:                r.DecisionID,
		SelectionMode:             gen.JevSelectionMode(r.SelectionMode),
		JevInvoked:                r.JevInvoked,
		DipBilled:                 r.DipBilled,
		DipCostMicros:             r.DipCostMicros,
		DipFeeMicros:              r.DipFeeMicros,
		ClassifierTokenCostMicros: r.ClassifierTokenCostMicros,
		ClassifierModel:           r.ClassifierModel,
		ProfileId:                 profIDPtr,
		ProfileName:               profNamePtr,
		ProfileScope:              profScopePtr,
		ResolvedModel:             r.ResolvedModel,
		ResolvedModelDisplayName:  r.ResolvedModelDisplayName,
		ResolvedProvider:          r.ResolvedProvider,
		KeySource:                 gen.JevKeySource(r.KeySource),
		CompletionBillingSource:   gen.JevCompletionBillingSource(r.CompletionBillingSource),
		ReasoningTier:             gen.JevReasoningTier(r.ReasoningTier),
		PromptSignals: gen.JevPromptSignals{
			CharCount:       int32(r.PromptSignals.CharCount),
			EstimatedTokens: int32(r.PromptSignals.EstimatedTokens),
			ComplexityTier:  gen.JevPromptComplexityTier(r.PromptSignals.ComplexityTier),
			Cues:            cues,
		},
		Rationale:     r.Rationale,
		UsageLedgerId: ledgerIDPtr,
	}
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// Package inferencetiers implements the Cloud API HTTP handlers and wiring for CR-031:
//
// Tier 2 — Team / Org Inference & BYOK Governance:
//   - GET    /api/v1/team/inference                         (getTeamInferenceConfig)
//   - PUT    /api/v1/team/inference                         (putTeamInferenceConfig)
//   - GET    /api/v1/team/inference/byok-keys               (listTeamByokKeys)
//   - POST   /api/v1/team/inference/byok-keys               (createTeamByokKey)
//   - POST   /api/v1/team/inference/byok-keys/{keyId}/rotate (rotateTeamByokKey)
//   - DELETE /api/v1/team/inference/byok-keys/{keyId}       (revokeTeamByokKey)
//
// Tier 3 — User Personal BYOK & Models + Unified 3-Tier Bot Selector:
//   - GET    /api/v1/me/byok/keys                           (listMyByokKeys)
//   - POST   /api/v1/me/byok/keys                           (createMyByokKey)
//   - POST   /api/v1/me/byok/keys/{keyId}/rotate            (rotateMyByokKey)
//   - DELETE /api/v1/me/byok/keys/{keyId}                   (revokeMyByokKey)
//   - GET    /api/v1/me/byok/models                         (listMyByokModels)
//   - POST   /api/v1/me/byok/models                         (createMyByokModel)
//   - PATCH  /api/v1/me/byok/models/{modelId}               (updateMyByokModel)
//   - DELETE /api/v1/me/byok/models/{modelId}               (deleteMyByokModel)
//   - GET    /api/v1/me/available-models                    (listMyAvailableModels)
//
// Security invariants:
//   - Every operation authorizes through Casbin (zero role checks in code, fail closed).
//   - Tier 2 routes require accounts.kind == "org" (standalone personal accounts get 403).
//   - Tier 3 routes strictly isolate by (account_id, user_id); cross-user/cross-tenant IDs return 404.
//   - BYOK plaintext API keys are write-only, envelope-encrypted at rest, never echoed, never logged,
//     and strictly isolated from Cloud Bifrost (routing_plane: direct_provider).
package inferencetiers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/inference/proxy"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	tiersstore "github.com/hugo-ai/hugo/internal/store/inferencetiers"
	permstore "github.com/hugo-ai/hugo/internal/store/teampermissions"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// RepoKeyStore registers *tiersstore.Store on cloud App.Repos so inference proxy,
	// bots policy checks, and Tier 2/3 API handlers share one store instance.
	RepoKeyStore = "inferencetiers.store"

	// LogEvent is the canonical structured log event name for Tier 2/3 inference endpoints.
	LogEvent = "api.inference_tiers"

	// CodeTeamInferenceOrgRequired is returned with 403 when a personal account calls Team/Org routes.
	CodeTeamInferenceOrgRequired = "team_inference_org_required"

	// CodePersonalTokensDisabledByOrg is returned with 403 when an Org disables Personal BYOK tokens (CR-034).
	CodePersonalTokensDisabledByOrg = "personal_tokens_disabled_by_org"

	// PersonalTokensDisabledNote is returned in AvailableModelsResponse when an Org forbids personal tokens.
	PersonalTokensDisabledNote = "Personal BYOK tokens are disabled by Organization policy. Use Company (Team BYOK) and/or HuGo Cloud Inference models instead."

	// BifrostBoundaryStatement is surfaced in API responses to make the routing boundary explicit.
	BifrostBoundaryStatement = "Only platform-managed HuGo Inference routes through the Cloud Bifrost router. Team BYOK and Personal BYOK keys are never accepted by Cloud Bifrost and execute directly from the bot runtime to the configured upstream provider."

	maxRequestBodyBytes = httpx.DefaultMaxBodyBytes
)

// Authorizer evaluates Casbin authorization tuples.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// AuditAppender records tamper-evident audit_events rows.
type AuditAppender interface {
	Append(ctx context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error)
}

// Config configures a Tier 2 / Tier 3 inference & BYOK Handler.
type Config struct {
	Store           *tiersstore.Store
	DB              *gorm.DB
	Prices          ports.PriceCatalog
	Enforcer        Authorizer
	Auditor         AuditAppender
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	TeamPermissions func() *permstore.Store
	Clock           ports.Clock
	Logger          *slog.Logger
}

// Handler implements the CR-031 Tier 2 and Tier 3 operations on gen.ServerInterface.
type Handler struct {
	store           *tiersstore.Store
	db              *gorm.DB
	prices          ports.PriceCatalog
	enforcer        Authorizer
	auditor         AuditAppender
	idempotency     *httpx.IdempotencyMiddleware
	teamPermissions func() *permstore.Store
	clock           ports.Clock
	logger          *slog.Logger
}

// New constructs a Handler from cfg.
func New(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, errors.New("inferencetiers api: store is required")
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
	return &Handler{
		store:    cfg.Store,
		db:       cfg.DB,
		prices:   cfg.Prices,
		enforcer: cfg.Enforcer,
		auditor:  cfg.Auditor,
		idempotency: httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  idemRepo,
			Clock: clk,
		}),
		teamPermissions: cfg.TeamPermissions,
		clock:           clk,
		logger:          logger,
	}, nil
}

// ---- Authorization & Shared Helpers ----

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, obj, act string) (authzenforcer.Principal, string, bool) {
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

func (h *Handler) requireOrgAccount(w http.ResponseWriter, r *http.Request, accountID string) (tiersstore.AccountInfo, bool) {
	acct, err := h.store.LookupAccount(r.Context(), accountID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("account not found"))
			return tiersstore.AccountInfo{}, false
		}
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to resolve account"))
		return tiersstore.AccountInfo{}, false
	}
	if strings.ToLower(strings.TrimSpace(acct.Kind)) != "org" {
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, CodeTeamInferenceOrgRequired, errors.New("team/org inference and Team BYOK are only available on organization accounts"))
		return tiersstore.AccountInfo{}, false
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

func (h *Handler) requirePersonalByokAllowed(w http.ResponseWriter, r *http.Request, accountID, userID string) bool {
	if err := h.store.EvaluatePersonalByokAllowed(r.Context(), accountID); err != nil {
		if errors.Is(err, tiersstore.ErrPersonalByokDisabledByOrg) {
			h.logOutcome(r.Context(), accountID, userID, "personal_tokens_disabled_by_org")
			httpx.ErrorContext(w, r.Context(), http.StatusForbidden, CodePersonalTokensDisabledByOrg, err)
			return false
		}
		h.writeStoreError(w, r, err)
		return false
	}
	return true
}

func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, accountID string, next func(http.ResponseWriter, *http.Request)) {
	if h.idempotency == nil || strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
		next(w, r)
		return
	}
	ctx := ports.WithAccount(r.Context(), accountID)
	h.idempotency.Middleware(http.HandlerFunc(next)).ServeHTTP(w, r.WithContext(ctx))
}

func (h *Handler) recordAudit(ctx context.Context, accountID, actor, action, target string, _ map[string]any) {
	if h == nil || h.auditor == nil {
		return
	}
	if actor == "" {
		actor = "system"
	}
	kind := "inference_tiers"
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
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > maxRequestBodyBytes {
		return errors.New("request body exceeds maximum allowed size")
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return errors.New("empty JSON request body")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func (h *Handler) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ports.ErrNotFound):
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
	case errors.Is(err, ports.ErrConflict), errors.Is(err, tiersstore.ErrKeyRevoked):
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, err)
	case errors.Is(err, ports.ErrInvalidInput), errors.Is(err, tiersstore.ErrInvalidInput):
		httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err)
	case errors.Is(err, tiersstore.ErrAccountBlocked):
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeAccountBlocked, err)
	case errors.Is(err, tiersstore.ErrOrgRequired):
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, CodeTeamInferenceOrgRequired, err)
	case errors.Is(err, tiersstore.ErrTeamTokenDisabled),
		errors.Is(err, tiersstore.ErrTeamByokDisabled),
		errors.Is(err, tiersstore.ErrModelNotEnabledByOrgAdmin):
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, err)
	default:
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("internal store error"))
	}
}

func (h *Handler) listHugoCatalogModels(ctx context.Context) []gen.InferenceModel {
	dialect := storebilling.DialectPostgres
	if h.db != nil && h.db.Dialector != nil && strings.Contains(strings.ToLower(h.db.Dialector.Name()), "sqlite") {
		dialect = storebilling.DialectSQLite
	}
	cat := proxy.NewCatalog(h.db, dialect, h.prices)
	items, _, err := cat.List(ctx, "", 200, h.clock.Now().UTC())
	if err != nil || len(items) == 0 {
		return defaultFallbackCatalogModels()
	}
	return items
}

func defaultFallbackCatalogModels() []gen.InferenceModel {
	type seedSpec struct {
		id       string
		name     string
		provider gen.InferenceModelProvider
		ctxWin   int
		vision   bool
		tools    bool
	}
	specs := []seedSpec{
		{id: "hugo/fast", name: "HuGo Fast", provider: gen.InferenceModelProviderHugo, ctxWin: 128000, vision: true, tools: true},
		{id: "hugo/smart", name: "HuGo Smart", provider: gen.InferenceModelProviderHugo, ctxWin: 200000, vision: true, tools: true},
		{id: "claude-sonnet-4-6", name: "Claude Sonnet 4.6", provider: gen.InferenceModelProviderAnthropic, ctxWin: 200000, vision: true, tools: true},
		{id: "gemini-2.5-pro", name: "Gemini 2.5 Pro", provider: gen.InferenceModelProviderGoogle, ctxWin: 1000000, vision: true, tools: true},
		{id: "gpt-5", name: "GPT-5", provider: gen.InferenceModelProviderOpenai, ctxWin: 256000, vision: true, tools: true},
		{id: "grok-4", name: "Grok 4", provider: gen.InferenceModelProviderXai, ctxWin: 256000, vision: true, tools: true},
	}
	out := make([]gen.InferenceModel, 0, len(specs))
	for _, s := range specs {
		en := true
		cw := s.ctxWin
		vis := s.vision
		tl := s.tools
		out = append(out, gen.InferenceModel{
			Id:            s.id,
			DisplayName:   s.name,
			Provider:      s.provider,
			Enabled:       &en,
			ContextWindow: &cw,
			Vision:        &vis,
			ToolCalls:     &tl,
		})
	}
	return out
}

func (h *Handler) queryCurrentMonthSpendMicros(ctx context.Context, accountID string) int64 {
	if h.store == nil || strings.TrimSpace(accountID) == "" {
		return 0
	}
	spend, err := h.store.MonthlyCloudTokenSpendMicros(ctx, accountID, h.clock.Now().UTC())
	if err != nil {
		return 0
	}
	return spend
}

type providerModelSuggestion struct {
	modelID       string
	displayName   string
	contextWindow int32
	tools         bool
	vision        bool
}

var teamByokSuggestionsByProvider = map[string][]providerModelSuggestion{
	"openai": {
		{modelID: "gpt-4.1-mini", displayName: "GPT-4.1 Mini (Team BYOK)", contextWindow: 1047576, tools: true, vision: true},
		{modelID: "gpt-4.1", displayName: "GPT-4.1 (Team BYOK)", contextWindow: 1047576, tools: true, vision: true},
	},
	"anthropic": {
		{modelID: "claude-sonnet-4-6", displayName: "Claude Sonnet 4.6 (Team BYOK)", contextWindow: 200000, tools: true, vision: true},
		{modelID: "claude-haiku-4-5", displayName: "Claude Haiku 4.5 (Team BYOK)", contextWindow: 200000, tools: true, vision: true},
	},
	"google": {
		{modelID: "gemini-2.5-pro", displayName: "Gemini 2.5 Pro (Team BYOK)", contextWindow: 1000000, tools: true, vision: true},
		{modelID: "gemini-2.5-flash", displayName: "Gemini 2.5 Flash (Team BYOK)", contextWindow: 1000000, tools: true, vision: true},
	},
	"xai": {
		{modelID: "grok-4", displayName: "Grok 4 (Team BYOK)", contextWindow: 256000, tools: true, vision: true},
	},
	"compat": {
		{modelID: "default", displayName: "OpenAI-Compatible Endpoint (Team BYOK)", contextWindow: 128000, tools: true, vision: false},
	},
}

func (h *Handler) buildTeamInferenceConfigResponse(ctx context.Context, acct tiersstore.AccountInfo) (gen.TeamInferenceConfig, error) {
	gov, err := h.store.ResolveCloudInferenceGovernance(ctx, acct.ID)
	if err != nil {
		return gen.TeamInferenceConfig{}, err
	}
	pol := gov.OrgPolicy
	found := gov.OrgPolicyFound
	if !found {
		pol = tiersstore.TeamInferencePolicy{
			AccountID:             acct.ID,
			TeamTokenEnabled:      true,
			TeamByokEnabled:       true,
			CloudInferenceEnabled: tiersstore.BoolPtr(true),
			AllowPersonalByok:     tiersstore.BoolPtr(true),
			EnabledModels:         []string{},
			Version:               0,
			UpdatedAt:             h.clock.Now().UTC(),
		}
	}

	keys, err := h.store.ListTeamByokKeys(ctx, acct.ID)
	if err != nil {
		return gen.TeamInferenceConfig{}, err
	}
	keysOut := make([]gen.TeamByokKey, 0, len(keys))
	activeKeysByProvider := make(map[string]tiersstore.TeamByokKey)
	for _, k := range keys {
		keysOut = append(keysOut, teamKeyToGen(k))
		if k.Status == tiersstore.StatusActive {
			if _, exists := activeKeysByProvider[k.Provider]; !exists {
				activeKeysByProvider[k.Provider] = k
			}
		}
	}

	spend := h.queryCurrentMonthSpendMicros(ctx, acct.ID)
	remaining := int64(0)
	if pol.MonthlyBudgetMicros > 0 {
		remaining = pol.MonthlyBudgetMicros - spend
		if remaining < 0 {
			remaining = 0
		}
	}
	orgCloudEnabled := pol.IsCloudInferenceEnabled()
	allowPersonalByok := pol.IsPersonalByokAllowed()
	planCloudEnabled := gov.PlanHugoInferenceEnabled
	teamTokenAvailable := planCloudEnabled && orgCloudEnabled && pol.TeamTokenEnabled && (pol.MonthlyBudgetMicros == 0 || remaining > 0)

	catalogOut := make([]gen.TeamInferenceCatalogModel, 0, 16)
	planAllowedCloudModels := make([]string, 0, 16)
	seenRefs := make(map[string]bool)

	hugoModels := h.listHugoCatalogModels(ctx)
	for _, m := range hugoModels {
		var aliases []string
		if m.Aliases != nil {
			aliases = *m.Aliases
		}
		if gov.BifrostModelsConfigured && !tiersstore.ModelMatchesAllowlist(m.Id, aliases, gov.BifrostEnabledModels) {
			continue
		}
		if !planCloudEnabled {
			continue
		}
		if gov.PlanModelsConfigured && !tiersstore.ModelMatchesAllowlist(m.Id, aliases, gov.PlanCloudInferenceModels) {
			continue
		}
		planAllowedCloudModels = append(planAllowedCloudModels, m.Id)
		orgRestrictsModels := found && pol.IsEnabledModelsRestricted()
		enabled := !orgRestrictsModels || tiersstore.ModelMatchesAllowlist(m.Id, aliases, pol.EnabledModels)
		provStr := string(m.Provider)
		catalogOut = append(catalogOut, gen.TeamInferenceCatalogModel{
			ModelRef:            tiersstore.CanonicalCloudModelRef(provStr, m.Id),
			DisplayName:         m.DisplayName,
			Provider:            provStr,
			ProviderDisplayName: tiersstore.ProviderDisplayName(provStr),
			Source:              gen.TeamInferenceCatalogModelSourceHugoInference,
			RoutingPlane:        gen.CloudBifrost,
			Enabled:             enabled,
		})
		seenRefs[strings.ToLower(m.Id)] = true
		seenRefs[strings.ToLower(tiersstore.CanonicalCloudModelRef(provStr, m.Id))] = true
	}

	// Surface Team BYOK models backed by active Team BYOK keys (direct_provider plane).
	providersSorted := make([]string, 0, len(activeKeysByProvider))
	for p := range activeKeysByProvider {
		providersSorted = append(providersSorted, p)
	}
	sort.Strings(providersSorted)
	for _, prov := range providersSorted {
		key := activeKeysByProvider[prov]
		for _, sug := range teamByokSuggestionsByProvider[prov] {
			ref := tiersstore.CanonicalTeamByokModelRef(prov, sug.modelID)
			if seenRefs[strings.ToLower(ref)] {
				continue
			}
			keyID := key.ID
			keyLabel := key.Label
			enabled := tiersstore.ModelMatchesAllowlist(ref, nil, pol.EnabledModels)
			catalogOut = append(catalogOut, gen.TeamInferenceCatalogModel{
				ModelRef:            ref,
				DisplayName:         sug.displayName,
				Provider:            prov,
				ProviderDisplayName: tiersstore.ProviderDisplayName(prov),
				Source:              gen.TeamInferenceCatalogModelSourceTeamByok,
				RoutingPlane:        gen.DirectProvider,
				KeyId:               &keyID,
				KeyLabel:            &keyLabel,
				Enabled:             enabled,
			})
			seenRefs[strings.ToLower(ref)] = true
		}
	}

	// Include any additional team_byok:* / org_byok:* entries explicitly present in enabled_models.
	for _, raw := range pol.EnabledModels {
		norm := strings.ToLower(strings.TrimSpace(raw))
		if !tiersstore.IsTeamByokModelRef(norm) {
			continue
		}
		rest := tiersstore.TrimTeamByokPrefix(norm)
		prov, mod, ok := strings.Cut(rest, "/")
		if !ok || prov == "" || mod == "" {
			continue
		}
		canonical := tiersstore.CanonicalTeamByokModelRef(prov, mod)
		if seenRefs[strings.ToLower(canonical)] || seenRefs[norm] {
			continue
		}
		var keyIDPtr, keyLabelPtr *string
		if k, exists := activeKeysByProvider[prov]; exists {
			idCopy := k.ID
			lblCopy := k.Label
			keyIDPtr = &idCopy
			keyLabelPtr = &lblCopy
		}
		catalogOut = append(catalogOut, gen.TeamInferenceCatalogModel{
			ModelRef:            canonical,
			DisplayName:         fmt.Sprintf("%s (%s Team BYOK)", mod, tiersstore.ProviderDisplayName(prov)),
			Provider:            prov,
			ProviderDisplayName: tiersstore.ProviderDisplayName(prov),
			Source:              gen.TeamInferenceCatalogModelSourceTeamByok,
			RoutingPlane:        gen.DirectProvider,
			KeyId:               keyIDPtr,
			KeyLabel:            keyLabelPtr,
			Enabled:             true,
		})
		seenRefs[strings.ToLower(canonical)] = true
		seenRefs[norm] = true
	}

	var updatedBy *string
	if strings.TrimSpace(pol.UpdatedBy) != "" {
		u := pol.UpdatedBy
		updatedBy = &u
	}
	var enabledModelsOut []string
	if pol.IsEnabledModelsRestricted() {
		enabledModelsOut = append([]string(nil), pol.EnabledModels...)
	} else {
		// When the org has not yet restricted models via Team Policy, report the
		// effective enabled models from catalogOut so a read-modify-write PUT
		// touching another field (e.g. budget or allow_personal_byok) does not
		// send an empty allowlist and inadvertently revoke Cloud Inference.
		enabledModelsOut = make([]string, 0, len(catalogOut))
		for _, m := range catalogOut {
			if m.Enabled {
				enabledModelsOut = append(enabledModelsOut, m.ModelRef)
			}
		}
	}
	if enabledModelsOut == nil {
		enabledModelsOut = []string{}
	}

	return gen.TeamInferenceConfig{
		AccountId:                 acct.ID,
		AccountName:               acct.Name,
		AccountKind:               gen.TeamInferenceConfigAccountKind(acct.Kind),
		TeamTokenEnabled:          pol.TeamTokenEnabled,
		TeamTokenAvailable:        teamTokenAvailable,
		MonthlyBudgetMicros:       pol.MonthlyBudgetMicros,
		RemainingBudgetMicros:     remaining,
		TeamByokEnabled:           pol.TeamByokEnabled,
		CloudInferenceEnabled:     &orgCloudEnabled,
		AllowPersonalByok:         &allowPersonalByok,
		PlanCloudInferenceEnabled: &planCloudEnabled,
		PlanCloudInferenceModels:  &planAllowedCloudModels,
		EnabledModels:             enabledModelsOut,
		AvailableCatalogModels:    catalogOut,
		ByokKeys:                  keysOut,
		Version:                   pol.Version,
		UpdatedBy:                 updatedBy,
		UpdatedAt:                 pol.UpdatedAt.UTC(),
	}, nil
}

// ---- Tier 2: Team / Org Inference & BYOK Handlers ----

// GetTeamInferenceConfig handles GET /api/v1/team/inference.
func (h *Handler) GetTeamInferenceConfig(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "team_inference", "read")
	if !ok {
		return
	}
	acct, ok := h.requireOrgAccount(w, r, accountID)
	if !ok {
		return
	}
	resp, err := h.buildTeamInferenceConfigResponse(r.Context(), acct)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	h.logOutcome(r.Context(), accountID, principal.UserID, "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// PutTeamInferenceConfig handles PUT /api/v1/team/inference.
func (h *Handler) PutTeamInferenceConfig(w http.ResponseWriter, r *http.Request, _ gen.PutTeamInferenceConfigParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "team_inference", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireOrgAccount(w, r, accountID)
	if !ok {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.PutTeamInferenceConfigRequest
		if err := decodeJSONBody(r, &req); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		if req.MonthlyBudgetMicros < 0 {
			httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, errors.New("monthly_budget_micros must be >= 0"))
			return
		}
		// Reject any personal_byok:* entries from being put into Team/Org policy.
		for _, m := range req.EnabledModels {
			if tiersstore.IsPersonalByokModelRef(m) {
				httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, errors.New("personal_byok models cannot be configured in team/org policy"))
				return
			}
		}

		updated, err := h.store.PutTeamPolicy(r.Context(), tiersstore.TeamInferencePolicy{
			AccountID:             accountID,
			TeamTokenEnabled:      req.TeamTokenEnabled,
			MonthlyBudgetMicros:   req.MonthlyBudgetMicros,
			TeamByokEnabled:       req.TeamByokEnabled,
			CloudInferenceEnabled: req.CloudInferenceEnabled,
			AllowPersonalByok:     req.AllowPersonalByok,
			EnabledModels:         req.EnabledModels,
			UpdatedBy:             principal.Subject,
		}, req.ExpectedVersion)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordAudit(r.Context(), accountID, principal.Subject, "team_inference.policy.updated", "team_inference:"+accountID, map[string]any{
			"team_token_enabled":      updated.TeamTokenEnabled,
			"team_byok_enabled":       updated.TeamByokEnabled,
			"cloud_inference_enabled": updated.IsCloudInferenceEnabled(),
			"allow_personal_byok":     updated.IsPersonalByokAllowed(),
			"monthly_budget_micros":   updated.MonthlyBudgetMicros,
			"enabled_models_count":    len(updated.EnabledModels),
			"version":                 updated.Version,
		})

		// Keep CR-036 team_permissions_policies synchronized with Cloud Inference, Personal BYOK, & Allowed Models.
		if h.teamPermissions != nil {
			if permSt := h.teamPermissions(); permSt != nil {
				effectiveCloudInf := updated.IsCloudInferenceEnabled() && updated.TeamTokenEnabled
				allowPersonal := updated.IsPersonalByokAllowed()
				_ = permSt.SyncInferencePolicy(r.Context(), accountID, effectiveCloudInf, &allowPersonal, updated.EnabledModels, updated.UpdatedBy)
			}
		}

		resp, err := h.buildTeamInferenceConfigResponse(r.Context(), acct)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), accountID, principal.UserID, "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// ListTeamByokKeys handles GET /api/v1/team/inference/byok-keys.
func (h *Handler) ListTeamByokKeys(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "team_inference", "read")
	if !ok {
		return
	}
	if _, ok := h.requireOrgAccount(w, r, accountID); !ok {
		return
	}
	keys, err := h.store.ListTeamByokKeys(r.Context(), accountID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	out := make([]gen.TeamByokKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, teamKeyToGen(k))
	}
	h.logOutcome(r.Context(), accountID, principal.UserID, "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, gen.TeamByokKeyList{Items: out})
}

// CreateTeamByokKey handles POST /api/v1/team/inference/byok-keys.
func (h *Handler) CreateTeamByokKey(w http.ResponseWriter, r *http.Request, _ gen.CreateTeamByokKeyParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "team_inference", "admin")
	if !ok {
		return
	}
	if _, ok := h.requireOrgAccount(w, r, accountID); !ok {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.CreateByokKeyRequest
		if err := decodeJSONBody(r, &req); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		apiKey := ""
		if req.ApiKey != nil {
			apiKey = *req.ApiKey
		}
		if strings.TrimSpace(apiKey) == "" {
			httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, errors.New("api_key is required"))
			return
		}
		baseURL := ""
		if req.BaseUrl != nil {
			baseURL = *req.BaseUrl
		}
		created, err := h.store.CreateTeamByokKey(r.Context(), accountID, principal.Subject, string(req.Provider), req.Label, baseURL, apiKey)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordAudit(r.Context(), accountID, principal.Subject, "team_byok.key.created", "team_byok_key:"+created.ID, map[string]any{
			"key_id":        created.ID,
			"provider":      created.Provider,
			"label":         created.Label,
			"fingerprint":   created.Fingerprint,
			"routing_plane": tiersstore.RoutingPlaneDirectProvider,
		})
		h.logOutcome(r.Context(), accountID, principal.UserID, "ok")
		_ = httpx.WriteJSON(w, http.StatusCreated, teamKeyToGen(created))
	})
}

// RotateTeamByokKey handles POST /api/v1/team/inference/byok-keys/{keyId}/rotate.
func (h *Handler) RotateTeamByokKey(w http.ResponseWriter, r *http.Request, keyId string, _ gen.RotateTeamByokKeyParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "team_inference", "admin")
	if !ok {
		return
	}
	if _, ok := h.requireOrgAccount(w, r, accountID); !ok {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.RotateByokKeyRequest
		if err := decodeJSONBody(r, &req); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		apiKey := ""
		if req.ApiKey != nil {
			apiKey = *req.ApiKey
		}
		rotated, err := h.store.RotateTeamByokKey(r.Context(), accountID, keyId, apiKey, req.Label, req.BaseUrl)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordAudit(r.Context(), accountID, principal.Subject, "team_byok.key.rotated", "team_byok_key:"+rotated.ID, map[string]any{
			"key_id":      rotated.ID,
			"provider":    rotated.Provider,
			"fingerprint": rotated.Fingerprint,
			"version":     rotated.Version,
		})
		h.logOutcome(r.Context(), accountID, principal.UserID, "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, teamKeyToGen(rotated))
	})
}

// RevokeTeamByokKey handles DELETE /api/v1/team/inference/byok-keys/{keyId}.
func (h *Handler) RevokeTeamByokKey(w http.ResponseWriter, r *http.Request, keyId string, _ gen.RevokeTeamByokKeyParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "team_inference", "admin")
	if !ok {
		return
	}
	if _, ok := h.requireOrgAccount(w, r, accountID); !ok {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		revoked, err := h.store.RevokeTeamByokKey(r.Context(), accountID, keyId)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordAudit(r.Context(), accountID, principal.Subject, "team_byok.key.revoked", "team_byok_key:"+revoked.ID, map[string]any{
			"key_id":   revoked.ID,
			"provider": revoked.Provider,
			"version":  revoked.Version,
		})
		h.logOutcome(r.Context(), accountID, principal.UserID, "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, teamKeyToGen(revoked))
	})
}

// ---- Tier 3: User Personal BYOK Keys & Models ----

// ListMyByokKeys handles GET /api/v1/me/byok/keys.
func (h *Handler) ListMyByokKeys(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "user_byok", "read")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	keys, err := h.store.ListUserByokKeys(r.Context(), accountID, userID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	out := make([]gen.UserByokKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, userKeyToGen(k))
	}
	h.logOutcome(r.Context(), accountID, userID, "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, gen.UserByokKeyList{Items: out})
}

func (h *Handler) checkPersonalByokAllowed(w http.ResponseWriter, r *http.Request, accountID, userID string) bool {
	if h == nil || h.teamPermissions == nil {
		return true
	}
	st := h.teamPermissions()
	if st == nil {
		return true
	}
	eff, err := st.EffectivePolicy(r.Context(), accountID)
	if err != nil {
		h.logOutcome(r.Context(), accountID, userID, "team_permissions_error")
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate team permissions policy"))
		return false
	}
	if eff.Enforced && !eff.AllowPersonalBYOK {
		h.logOutcome(r.Context(), accountID, userID, permstore.CodePersonalBYOKDisabled)
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, permstore.CodePersonalBYOKDisabled, errors.New("personal models and BYOK are disabled by Team Permissions"))
		return false
	}
	return true
}

// CreateMyByokKey handles POST /api/v1/me/byok/keys.
func (h *Handler) CreateMyByokKey(w http.ResponseWriter, r *http.Request, _ gen.CreateMyByokKeyParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "user_byok", "write")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	if !h.checkPersonalByokAllowed(w, r, accountID, userID) || !h.requirePersonalByokAllowed(w, r, accountID, userID) {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.CreateByokKeyRequest
		if err := decodeJSONBody(r, &req); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		apiKey := ""
		if req.ApiKey != nil {
			apiKey = *req.ApiKey
		}
		if strings.TrimSpace(apiKey) == "" {
			httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, errors.New("api_key is required"))
			return
		}
		baseURL := ""
		if req.BaseUrl != nil {
			baseURL = *req.BaseUrl
		}
		created, err := h.store.CreateUserByokKey(r.Context(), accountID, userID, string(req.Provider), req.Label, baseURL, apiKey)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordAudit(r.Context(), accountID, principal.Subject, "user_byok.key.created", "user_byok_key:"+created.ID, map[string]any{
			"key_id":        created.ID,
			"user_id":       userID,
			"provider":      created.Provider,
			"label":         created.Label,
			"fingerprint":   created.Fingerprint,
			"routing_plane": tiersstore.RoutingPlaneDirectProvider,
		})
		h.logOutcome(r.Context(), accountID, userID, "ok")
		_ = httpx.WriteJSON(w, http.StatusCreated, userKeyToGen(created))
	})
}

// RotateMyByokKey handles POST /api/v1/me/byok/keys/{keyId}/rotate.
func (h *Handler) RotateMyByokKey(w http.ResponseWriter, r *http.Request, keyId string, _ gen.RotateMyByokKeyParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "user_byok", "write")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	if !h.checkPersonalByokAllowed(w, r, accountID, userID) || !h.requirePersonalByokAllowed(w, r, accountID, userID) {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.RotateByokKeyRequest
		if err := decodeJSONBody(r, &req); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		apiKey := ""
		if req.ApiKey != nil {
			apiKey = *req.ApiKey
		}
		rotated, err := h.store.RotateUserByokKey(r.Context(), accountID, userID, keyId, apiKey, req.Label, req.BaseUrl)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordAudit(r.Context(), accountID, principal.Subject, "user_byok.key.rotated", "user_byok_key:"+rotated.ID, map[string]any{
			"key_id":      rotated.ID,
			"user_id":     userID,
			"provider":    rotated.Provider,
			"fingerprint": rotated.Fingerprint,
			"version":     rotated.Version,
		})
		h.logOutcome(r.Context(), accountID, userID, "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, userKeyToGen(rotated))
	})
}

// RevokeMyByokKey handles DELETE /api/v1/me/byok/keys/{keyId}.
func (h *Handler) RevokeMyByokKey(w http.ResponseWriter, r *http.Request, keyId string, _ gen.RevokeMyByokKeyParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "user_byok", "write")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		revoked, err := h.store.RevokeUserByokKey(r.Context(), accountID, userID, keyId)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		h.recordAudit(r.Context(), accountID, principal.Subject, "user_byok.key.revoked", "user_byok_key:"+revoked.ID, map[string]any{
			"key_id":   revoked.ID,
			"user_id":  userID,
			"provider": revoked.Provider,
			"version":  revoked.Version,
		})
		h.logOutcome(r.Context(), accountID, userID, "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, userKeyToGen(revoked))
	})
}

// ListMyByokModels handles GET /api/v1/me/byok/models.
func (h *Handler) ListMyByokModels(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "user_byok", "read")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	models, err := h.store.ListUserByokModels(r.Context(), accountID, userID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	keys, _ := h.store.ListUserByokKeys(r.Context(), accountID, userID)
	keyLabels := make(map[string]string, len(keys))
	for _, k := range keys {
		keyLabels[k.ID] = k.Label
	}
	out := make([]gen.UserByokModel, 0, len(models))
	for _, m := range models {
		out = append(out, userModelToGen(m, keyLabels[m.KeyID]))
	}
	h.logOutcome(r.Context(), accountID, userID, "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, gen.UserByokModelList{Items: out})
}

// CreateMyByokModel handles POST /api/v1/me/byok/models.
func (h *Handler) CreateMyByokModel(w http.ResponseWriter, r *http.Request, _ gen.CreateMyByokModelParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "user_byok", "write")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	if !h.checkPersonalByokAllowed(w, r, accountID, userID) || !h.requirePersonalByokAllowed(w, r, accountID, userID) {
		return
	}

	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.CreateUserByokModelRequest
		if err := decodeJSONBody(r, &req); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		supportsTools := true
		if req.SupportsTools != nil {
			supportsTools = *req.SupportsTools
		}
		supportsVision := false
		if req.SupportsVision != nil {
			supportsVision = *req.SupportsVision
		}
		ctxWin := int32(128000)
		if req.ContextWindow != nil {
			if *req.ContextWindow < 1024 || *req.ContextWindow > 10_000_000 {
				httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed,
					errors.New("context_window must be between 1024 and 10000000"))
				return
			}
			ctxWin = *req.ContextWindow
		}
		created, err := h.store.CreateUserByokModel(r.Context(), tiersstore.UserByokModel{
			AccountID:      accountID,
			UserID:         userID,
			KeyID:          req.KeyId,
			ModelID:        req.ModelId,
			DisplayName:    req.DisplayName,
			Enabled:        enabled,
			SupportsTools:  supportsTools,
			SupportsVision: supportsVision,
			ContextWindow:  ctxWin,
		})
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		keyLabel := ""
		if k, kErr := h.store.GetUserByokKey(r.Context(), accountID, userID, created.KeyID); kErr == nil {
			keyLabel = k.Label
		}
		h.recordAudit(r.Context(), accountID, principal.Subject, "user_byok.model.created", "user_byok_model:"+created.ID, map[string]any{
			"model_id":      created.ID,
			"model_ref":     created.ModelRef,
			"user_id":       userID,
			"key_id":        created.KeyID,
			"routing_plane": tiersstore.RoutingPlaneDirectProvider,
		})
		h.logOutcome(r.Context(), accountID, userID, "ok")
		_ = httpx.WriteJSON(w, http.StatusCreated, userModelToGen(created, keyLabel))
	})
}

// UpdateMyByokModel handles PATCH /api/v1/me/byok/models/{modelId}.
func (h *Handler) UpdateMyByokModel(w http.ResponseWriter, r *http.Request, modelId string) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "user_byok", "write")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}

	var req gen.UpdateUserByokModelRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}
	// CR-034 + CR-036 fail-closed enforcement: allow disabling an existing personal BYOK model
	// (`enabled: false` only), while re-enabling or mutating model metadata requires `allow_personal_byok`.
	disableOnly := req.Enabled != nil && !*req.Enabled &&
		req.DisplayName == nil && req.SupportsTools == nil &&
		req.SupportsVision == nil && req.ContextWindow == nil
	if !disableOnly && (!h.checkPersonalByokAllowed(w, r, accountID, userID) || !h.requirePersonalByokAllowed(w, r, accountID, userID)) {
		return
	}
	updated, err := h.store.UpdateUserByokModel(r.Context(), accountID, userID, modelId, tiersstore.UserByokModelPatch{
		DisplayName:    req.DisplayName,
		Enabled:        req.Enabled,
		SupportsTools:  req.SupportsTools,
		SupportsVision: req.SupportsVision,
		ContextWindow:  req.ContextWindow,
	})
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	keyLabel := ""
	if k, kErr := h.store.GetUserByokKey(r.Context(), accountID, userID, updated.KeyID); kErr == nil {
		keyLabel = k.Label
	}
	h.recordAudit(r.Context(), accountID, principal.Subject, "user_byok.model.updated", "user_byok_model:"+updated.ID, map[string]any{
		"model_id":  updated.ID,
		"model_ref": updated.ModelRef,
		"enabled":   updated.Enabled,
		"user_id":   userID,
	})
	h.logOutcome(r.Context(), accountID, userID, "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, userModelToGen(updated, keyLabel))
}

// DeleteMyByokModel handles DELETE /api/v1/me/byok/models/{modelId}.
func (h *Handler) DeleteMyByokModel(w http.ResponseWriter, r *http.Request, modelId string) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "user_byok", "write")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	if err := h.store.DeleteUserByokModel(r.Context(), accountID, userID, modelId); err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	h.recordAudit(r.Context(), accountID, principal.Subject, "user_byok.model.deleted", "user_byok_model:"+modelId, map[string]any{
		"model_id": modelId,
		"user_id":  userID,
	})
	h.logOutcome(r.Context(), accountID, userID, "ok")
	w.WriteHeader(http.StatusNoContent)
}

// ListMyAvailableModels handles GET /api/v1/me/available-models.
// Returns the caller's selectable bot models grouped across all 3 tiers:
//   - hugo_inference (Cloud Bifrost)
//   - team_org (Team/Org Token + Team BYOK enabled by Org Admin; populated only on org accounts)
//   - personal_byok (User Personal BYOK models, direct_provider)
func (h *Handler) ListMyAvailableModels(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, accountID, ok := h.authorize(w, r, "user_byok", "read")
	if !ok {
		return
	}
	userID, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}

	acct, err := h.store.LookupAccount(r.Context(), accountID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			acct = tiersstore.AccountInfo{ID: accountID, Name: accountID, Kind: "personal"}
		} else {
			h.writeStoreError(w, r, err)
			return
		}
	}
	userInfo, _ := h.store.LookupUser(r.Context(), userID)
	userDisplayName := strings.TrimSpace(userInfo.DisplayName)
	if userDisplayName == "" {
		userDisplayName = strings.TrimSpace(userInfo.Email)
	}
	if userDisplayName == "" {
		userDisplayName = userID
	}

	gov, err := h.store.ResolveCloudInferenceGovernance(r.Context(), accountID)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}

	isOrg := strings.EqualFold(acct.Kind, "org")
	pol := gov.OrgPolicy
	polFound := gov.OrgPolicyFound
	var teamTokenAvailable bool
	var teamByokAvailable bool
	activeTeamKeys := make(map[string]tiersstore.TeamByokKey)

	var (
		permEff        permstore.EffectivePolicy
		hasTeamPermEff bool
	)
	if h.teamPermissions != nil {
		if permSt := h.teamPermissions(); permSt != nil {
			eff, pErr := permSt.EffectivePolicy(r.Context(), accountID)
			if pErr != nil {
				httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate team permissions policy"))
				return
			}
			permEff = eff
			hasTeamPermEff = true
		}
	}

	if isOrg {
		if !polFound {
			pol = tiersstore.TeamInferencePolicy{
				AccountID:             accountID,
				TeamTokenEnabled:      true,
				TeamByokEnabled:       true,
				CloudInferenceEnabled: tiersstore.BoolPtr(true),
				AllowPersonalByok:     tiersstore.BoolPtr(true),
			}
		}
		spend := h.queryCurrentMonthSpendMicros(r.Context(), accountID)
		teamTokenAvailable = gov.CloudInferenceEnabled && pol.TeamTokenEnabled && (pol.MonthlyBudgetMicros == 0 || pol.MonthlyBudgetMicros-spend > 0)
		if hasTeamPermEff && permEff.Enforced && !permEff.CloudInferenceEnabled {
			teamTokenAvailable = false
		}

		tKeys, err := h.store.ListTeamByokKeys(r.Context(), accountID)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		for _, k := range tKeys {
			if k.Status == tiersstore.StatusActive {
				if _, exists := activeTeamKeys[k.Provider]; !exists {
					activeTeamKeys[k.Provider] = k
				}
			}
		}
		teamByokAvailable = pol.TeamByokEnabled && len(activeTeamKeys) > 0
	}

	hugoOut := make([]gen.TieredSelectableModel, 0, 8)
	teamOrgOut := make([]gen.TieredSelectableModel, 0, 8)
	personalOut := make([]gen.TieredSelectableModel, 0, 8)

	catalog := h.listHugoCatalogModels(r.Context())
	for _, m := range catalog {
		var aliases []string
		if m.Aliases != nil {
			aliases = *m.Aliases
		}
		ctxWin := int32(128000)
		if m.ContextWindow != nil && *m.ContextWindow > 0 {
			ctxWin = int32(*m.ContextWindow)
		}
		tools := m.ToolCalls != nil && *m.ToolCalls
		vision := m.Vision != nil && *m.Vision
		provStr := string(m.Provider)
		provDisplay := tiersstore.ProviderDisplayName(provStr)
		cloudModelRef := tiersstore.CanonicalCloudModelRef(provStr, m.Id)

		bifrostAllows := !gov.BifrostModelsConfigured || tiersstore.ModelMatchesAllowlist(m.Id, aliases, gov.BifrostEnabledModels)
		planAllows := gov.PlanHugoInferenceEnabled && (!gov.PlanModelsConfigured || tiersstore.ModelMatchesAllowlist(m.Id, aliases, gov.PlanCloudInferenceModels))
		orgRestrictsModels := polFound && pol.IsEnabledModelsRestricted()
		orgAllows := !isOrg || (gov.OrgCloudInferenceEnabled && (!orgRestrictsModels || tiersstore.ModelMatchesAllowlist(m.Id, aliases, pol.EnabledModels)))
		if isOrg && hasTeamPermEff && permEff.Enforced && len(permEff.AllowedModels) > 0 {
			orgAllows = orgAllows && tiersstore.ModelMatchesAllowlist(m.Id, aliases, permEff.AllowedModels)
		}
		effectiveCloudInf := gov.CloudInferenceEnabled && !(hasTeamPermEff && permEff.Enforced && !permEff.CloudInferenceEnabled)
		canUseHugoInference := effectiveCloudInf && bifrostAllows && planAllows && ((!isOrg) || (teamTokenAvailable && orgAllows))

		// Tier 1: Platform HuGo Inference (Cloud Bifrost)
		if canUseHugoInference {
			hugoOut = append(hugoOut, gen.TieredSelectableModel{
				ModelRef:            cloudModelRef,
				DisplayName:         m.DisplayName,
				Provider:            provStr,
				ProviderDisplayName: provDisplay,
				Tier:                gen.InferenceTierKindHugoInference,
				RoutingPlane:        gen.CloudBifrost,
				CredentialOwner:     gen.TieredSelectableModelCredentialOwnerPlatform,
				Enabled:             true,
				SupportsTools:       tools,
				SupportsVision:      vision,
				ContextWindow:       ctxWin,
			})
		}

		// Tier 2a: Team/Org Token backed HuGo Inference models enabled by Org Admin
		if isOrg && gov.CloudInferenceEnabled && bifrostAllows && planAllows && teamTokenAvailable && orgAllows {
			teamOrgOut = append(teamOrgOut, gen.TieredSelectableModel{
				ModelRef:            cloudModelRef,
				DisplayName:         m.DisplayName,
				Provider:            provStr,
				ProviderDisplayName: provDisplay,
				Tier:                gen.InferenceTierKindTeamOrg,
				RoutingPlane:        gen.CloudBifrost,
				CredentialOwner:     gen.TieredSelectableModelCredentialOwnerOrgToken,
				Enabled:             true,
				SupportsTools:       tools,
				SupportsVision:      vision,
				ContextWindow:       ctxWin,
			})
		}
	}

	// Tier 2b: Team/Org BYOK models enabled by Org Admin (direct_provider — never Cloud Bifrost)
	if isOrg && teamByokAvailable {
		seenTeamByok := make(map[string]bool)
		providersSorted := make([]string, 0, len(activeTeamKeys))
		for p := range activeTeamKeys {
			providersSorted = append(providersSorted, p)
		}
		sort.Strings(providersSorted)
		for _, prov := range providersSorted {
			k := activeTeamKeys[prov]
			for _, sug := range teamByokSuggestionsByProvider[prov] {
				ref := tiersstore.CanonicalTeamByokModelRef(prov, sug.modelID)
				if !tiersstore.ModelMatchesAllowlist(ref, nil, pol.EnabledModels) {
					continue
				}
				keyID := k.ID
				keyLabel := k.Label
				teamOrgOut = append(teamOrgOut, gen.TieredSelectableModel{
					ModelRef:            ref,
					DisplayName:         sug.displayName,
					Provider:            prov,
					ProviderDisplayName: tiersstore.ProviderDisplayName(prov),
					Tier:                gen.InferenceTierKindTeamOrg,
					RoutingPlane:        gen.DirectProvider,
					CredentialOwner:     gen.TieredSelectableModelCredentialOwnerTeamByok,
					KeyId:               &keyID,
					KeyLabel:            &keyLabel,
					Enabled:             true,
					SupportsTools:       sug.tools,
					SupportsVision:      sug.vision,
					ContextWindow:       sug.contextWindow,
				})
				seenTeamByok[strings.ToLower(ref)] = true
			}
		}
		for _, raw := range pol.EnabledModels {
			norm := strings.ToLower(strings.TrimSpace(raw))
			if !tiersstore.IsTeamByokModelRef(norm) {
				continue
			}
			rest := tiersstore.TrimTeamByokPrefix(norm)
			prov, mod, ok := strings.Cut(rest, "/")
			if !ok || prov == "" || mod == "" {
				continue
			}
			canonical := tiersstore.CanonicalTeamByokModelRef(prov, mod)
			if seenTeamByok[strings.ToLower(canonical)] || seenTeamByok[norm] {
				continue
			}
			k, hasActive := activeTeamKeys[prov]
			if !hasActive {
				continue
			}
			keyID := k.ID
			keyLabel := k.Label
			teamOrgOut = append(teamOrgOut, gen.TieredSelectableModel{
				ModelRef:            canonical,
				DisplayName:         fmt.Sprintf("%s (%s Team BYOK)", mod, tiersstore.ProviderDisplayName(prov)),
				Provider:            prov,
				ProviderDisplayName: tiersstore.ProviderDisplayName(prov),
				Tier:                gen.InferenceTierKindTeamOrg,
				RoutingPlane:        gen.DirectProvider,
				CredentialOwner:     gen.TieredSelectableModelCredentialOwnerTeamByok,
				KeyId:               &keyID,
				KeyLabel:            &keyLabel,
				Enabled:             true,
				SupportsTools:       true,
				SupportsVision:      false,
				ContextWindow:       128000,
			})
			seenTeamByok[strings.ToLower(canonical)] = true
			seenTeamByok[norm] = true
		}
	}

	// Tier 3: User Personal BYOK models (direct_provider — never Cloud Bifrost),
	// suppressed when the active Organization policy or Team Permissions disables personal tokens (CR-034 + CR-036).
	allowPersonalByok := gov.PersonalTokensAllowed
	if hasTeamPermEff && permEff.Enforced && !permEff.AllowPersonalBYOK {
		allowPersonalByok = false
	}
	if allowPersonalByok {
		myKeys, err := h.store.ListUserByokKeys(r.Context(), accountID, userID)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		activeUserKeys := make(map[string]tiersstore.UserByokKey, len(myKeys))
		for _, k := range myKeys {
			if k.Status == tiersstore.StatusActive {
				activeUserKeys[k.ID] = k
			}
		}
		myModels, err := h.store.ListUserByokModels(r.Context(), accountID, userID)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
		for _, m := range myModels {
			if !m.Enabled {
				continue
			}
			key, keyActive := activeUserKeys[m.KeyID]
			if !keyActive {
				continue
			}
			keyID := key.ID
			keyLabel := key.Label
			personalOut = append(personalOut, gen.TieredSelectableModel{
				ModelRef:            m.ModelRef,
				DisplayName:         m.DisplayName,
				Provider:            m.Provider,
				ProviderDisplayName: tiersstore.ProviderDisplayName(m.Provider),
				Tier:                gen.InferenceTierKindPersonalByok,
				RoutingPlane:        gen.DirectProvider,
				CredentialOwner:     gen.TieredSelectableModelCredentialOwnerUserByok,
				KeyId:               &keyID,
				KeyLabel:            &keyLabel,
				Enabled:             true,
				SupportsTools:       m.SupportsTools,
				SupportsVision:      m.SupportsVision,
				ContextWindow:       m.ContextWindow,
			})
		}
	}

	acctKind := gen.AvailableModelsResponseAccountKindPersonal
	if isOrg {
		acctKind = gen.AvailableModelsResponseAccountKindOrg
	}

	cloudInfEnabled := gov.CloudInferenceEnabled && !(hasTeamPermEff && permEff.Enforced && !permEff.CloudInferenceEnabled)
	personalAllowed := allowPersonalByok
	var personalNote *string
	if !personalAllowed {
		note := PersonalTokensDisabledNote
		personalNote = &note
	}

	resp := gen.AvailableModelsResponse{
		AccountId:                acct.ID,
		AccountName:              acct.Name,
		AccountKind:              acctKind,
		UserId:                   userID,
		UserDisplayName:          userDisplayName,
		TeamTokenAvailable:       teamTokenAvailable,
		TeamByokAvailable:        teamByokAvailable,
		CloudInferenceEnabled:    &cloudInfEnabled,
		PersonalTokensAllowed:    &personalAllowed,
		PersonalTokensPolicyNote: personalNote,
		BifrostBoundaryNote:      BifrostBoundaryStatement,
		HugoInference:            hugoOut,
		TeamOrg:                  teamOrgOut,
		PersonalByok:             personalOut,
	}
	h.logOutcome(r.Context(), accountID, userID, "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// ---- Conversions ----

func teamKeyToGen(k tiersstore.TeamByokKey) gen.TeamByokKey {
	var baseURL *string
	if strings.TrimSpace(k.BaseURL) != "" {
		u := k.BaseURL
		baseURL = &u
	}
	var createdBy *string
	if strings.TrimSpace(k.CreatedBy) != "" {
		c := k.CreatedBy
		createdBy = &c
	}
	return gen.TeamByokKey{
		Id:                  k.ID,
		AccountId:           k.AccountID,
		Provider:            gen.ByokProvider(k.Provider),
		ProviderDisplayName: tiersstore.ProviderDisplayName(k.Provider),
		Label:               k.Label,
		BaseUrl:             baseURL,
		Fingerprint:         k.Fingerprint,
		Status:              gen.ByokKeyStatus(k.Status),
		RoutingPlane:        gen.DirectProvider,
		Version:             k.Version,
		CreatedBy:           createdBy,
		CreatedAt:           k.CreatedAt.UTC(),
		RotatedAt:           k.RotatedAt,
		RevokedAt:           k.RevokedAt,
	}
}

func userKeyToGen(k tiersstore.UserByokKey) gen.UserByokKey {
	var baseURL *string
	if strings.TrimSpace(k.BaseURL) != "" {
		u := k.BaseURL
		baseURL = &u
	}
	return gen.UserByokKey{
		Id:                  k.ID,
		AccountId:           k.AccountID,
		UserId:              k.UserID,
		Provider:            gen.ByokProvider(k.Provider),
		ProviderDisplayName: tiersstore.ProviderDisplayName(k.Provider),
		Label:               k.Label,
		BaseUrl:             baseURL,
		Fingerprint:         k.Fingerprint,
		Status:              gen.ByokKeyStatus(k.Status),
		RoutingPlane:        gen.DirectProvider,
		Version:             k.Version,
		CreatedAt:           k.CreatedAt.UTC(),
		RotatedAt:           k.RotatedAt,
		RevokedAt:           k.RevokedAt,
	}
}

func userModelToGen(m tiersstore.UserByokModel, keyLabel string) gen.UserByokModel {
	if strings.TrimSpace(keyLabel) == "" {
		keyLabel = m.KeyID
	}
	return gen.UserByokModel{
		Id:                  m.ID,
		AccountId:           m.AccountID,
		UserId:              m.UserID,
		KeyId:               m.KeyID,
		KeyLabel:            keyLabel,
		Provider:            gen.ByokProvider(m.Provider),
		ProviderDisplayName: tiersstore.ProviderDisplayName(m.Provider),
		ModelId:             m.ModelID,
		DisplayName:         m.DisplayName,
		ModelRef:            m.ModelRef,
		RoutingPlane:        gen.DirectProvider,
		Enabled:             m.Enabled,
		SupportsTools:       m.SupportsTools,
		SupportsVision:      m.SupportsVision,
		ContextWindow:       m.ContextWindow,
		CreatedAt:           m.CreatedAt.UTC(),
		UpdatedAt:           m.UpdatedAt.UTC(),
	}
}

// ---- ServerInterface wrapper & Cloud App wiring ----

type serverWrapper struct {
	gen.ServerInterface
	h *Handler
}

// WrapServer layers Tier 2 and Tier 3 inference & BYOK endpoints onto next.
func WrapServer(next gen.ServerInterface, h *Handler) gen.ServerInterface {
	if next == nil {
		next = gen.Unimplemented{}
	}
	return &serverWrapper{ServerInterface: next, h: h}
}

func (s *serverWrapper) GetTeamInferenceConfig(w http.ResponseWriter, r *http.Request) {
	s.h.GetTeamInferenceConfig(w, r)
}
func (s *serverWrapper) PutTeamInferenceConfig(w http.ResponseWriter, r *http.Request, params gen.PutTeamInferenceConfigParams) {
	s.h.PutTeamInferenceConfig(w, r, params)
}
func (s *serverWrapper) ListTeamByokKeys(w http.ResponseWriter, r *http.Request) {
	s.h.ListTeamByokKeys(w, r)
}
func (s *serverWrapper) CreateTeamByokKey(w http.ResponseWriter, r *http.Request, params gen.CreateTeamByokKeyParams) {
	s.h.CreateTeamByokKey(w, r, params)
}
func (s *serverWrapper) RotateTeamByokKey(w http.ResponseWriter, r *http.Request, keyId string, params gen.RotateTeamByokKeyParams) {
	s.h.RotateTeamByokKey(w, r, keyId, params)
}
func (s *serverWrapper) RevokeTeamByokKey(w http.ResponseWriter, r *http.Request, keyId string, params gen.RevokeTeamByokKeyParams) {
	s.h.RevokeTeamByokKey(w, r, keyId, params)
}
func (s *serverWrapper) ListMyByokKeys(w http.ResponseWriter, r *http.Request) {
	s.h.ListMyByokKeys(w, r)
}
func (s *serverWrapper) CreateMyByokKey(w http.ResponseWriter, r *http.Request, params gen.CreateMyByokKeyParams) {
	s.h.CreateMyByokKey(w, r, params)
}
func (s *serverWrapper) RotateMyByokKey(w http.ResponseWriter, r *http.Request, keyId string, params gen.RotateMyByokKeyParams) {
	s.h.RotateMyByokKey(w, r, keyId, params)
}
func (s *serverWrapper) RevokeMyByokKey(w http.ResponseWriter, r *http.Request, keyId string, params gen.RevokeMyByokKeyParams) {
	s.h.RevokeMyByokKey(w, r, keyId, params)
}
func (s *serverWrapper) ListMyByokModels(w http.ResponseWriter, r *http.Request) {
	s.h.ListMyByokModels(w, r)
}
func (s *serverWrapper) CreateMyByokModel(w http.ResponseWriter, r *http.Request, params gen.CreateMyByokModelParams) {
	s.h.CreateMyByokModel(w, r, params)
}
func (s *serverWrapper) UpdateMyByokModel(w http.ResponseWriter, r *http.Request, modelId string) {
	s.h.UpdateMyByokModel(w, r, modelId)
}
func (s *serverWrapper) DeleteMyByokModel(w http.ResponseWriter, r *http.Request, modelId string) {
	s.h.DeleteMyByokModel(w, r, modelId)
}
func (s *serverWrapper) ListMyAvailableModels(w http.ResponseWriter, r *http.Request) {
	s.h.ListMyAvailableModels(w, r)
}

type dynamicAppAuthorizer struct {
	app *app.App
}

func (d *dynamicAppAuthorizer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if d == nil || d.app == nil {
		return false, errors.New("inferencetiers: app unavailable")
	}
	enf := d.app.Enforcer
	if enf == nil && d.app.Repos != nil {
		if raw, ok := d.app.Repos.Lookup("authz.enforcer"); ok {
			enf, _ = raw.(app.Enforcer)
		}
	}
	if enf == nil {
		return false, errors.New("inferencetiers: enforcer unavailable")
	}
	return enf.Enforce(ctx, sub, dom, obj, act)
}

// WireApp attaches CR-031 Tier 2 & Tier 3 inference and BYOK endpoints onto hugo-cloud.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}
	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	cs, ok := rawCore.(*corestore.Store)
	if !ok || cs == nil || cs.DB() == nil {
		return
	}

	dialect := tiersstore.DialectPostgres
	if cs.Dialect() == corestore.DialectSQLite {
		dialect = tiersstore.DialectSQLite
	}

	var cipher *vault.EnvelopeCipher
	if a.Secrets != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		wrapper, err := vault.NewKeyWrapperFromSecrets(ctx, a.Secrets, vault.DefaultKMSKeySecretRef)
		cancel()
		if err == nil {
			cipher, _ = vault.NewEnvelopeCipher(wrapper)
		}
	}
	if cipher == nil && isNonProdEnv(a.Config.Env) {
		rawKey := sha256.Sum256([]byte("hugo-local-dev-byok-kek-v1"))
		if ring, err := vault.NewLocalKeyRing("byok-dev-v1", map[string][]byte{"byok-dev-v1": rawKey[:]}); err == nil {
			cipher, _ = vault.NewEnvelopeCipher(ring)
		}
	}

	opts := []tiersstore.Option{tiersstore.WithClock(a.Clock)}
	if cipher != nil {
		opts = append(opts, tiersstore.WithCipher(cipher))
	}
	st, err := tiersstore.New(dialect, cs.DB(), opts...)
	if err != nil {
		return
	}
	if dialect == tiersstore.DialectSQLite {
		_ = st.EnsureSchema(context.Background())
	}

	var prices ports.PriceCatalog
	if rawPrices, ok := a.Repos.Lookup("billing.price_catalog"); ok {
		prices, _ = rawPrices.(ports.PriceCatalog)
	}
	var auditor AuditAppender
	if rawAud, ok := a.Repos.Lookup("approvals.audit_chain"); ok {
		auditor, _ = rawAud.(AuditAppender)
	}
	if auditor == nil {
		if appStore, err := approvals.OpenGORM(cs.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
			auditor = appStore.AuditChain()
		}
	}

	h, err := New(Config{
		Store:           st,
		DB:              cs.DB(),
		Prices:          prices,
		Enforcer:        &dynamicAppAuthorizer{app: a},
		Auditor:         auditor,
		IdempotencyRepo: a.Repos.Idempotency,
		TeamPermissions: func() *permstore.Store {
			if raw, ok := a.Repos.Lookup(permstore.RepoKeyStore); ok {
				if st, ok := raw.(*permstore.Store); ok {
					return st
				}
			}
			return nil
		},
		Clock:  a.Clock,
		Logger: a.Logger,
	})
	if err != nil {
		return
	}

	a.Repos.Register(RepoKeyStore, st)
	a.Server = WrapServer(a.Server, h)
}

func isNonProdEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "", "dev", "local", "test", "development":
		return true
	default:
		return false
	}
}

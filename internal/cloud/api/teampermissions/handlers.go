// Package teampermissions implements the Cloud API HTTP handlers and wiring for CR-036:
//
// Team / Org Admin Permissions Governance:
//   - GET    /api/v1/accounts/{accountId}/permissions                          (getTeamPermissions)
//   - PUT    /api/v1/accounts/{accountId}/permissions                          (putTeamPermissions)
//   - GET    /api/v1/accounts/{accountId}/permissions/mcp-servers              (listTeamMcpServers)
//   - POST   /api/v1/accounts/{accountId}/permissions/mcp-servers              (createTeamMcpServer)
//   - PATCH  /api/v1/accounts/{accountId}/permissions/mcp-servers/{serverId}   (updateTeamMcpServer)
//   - DELETE /api/v1/accounts/{accountId}/permissions/mcp-servers/{serverId}   (deleteTeamMcpServer)
//   - POST   /api/v1/accounts/{accountId}/permissions/integrations             (upsertTeamSharedIntegration)
//   - DELETE /api/v1/accounts/{accountId}/permissions/integrations/{id}        (deleteTeamSharedIntegration)
//   - POST   /api/v1/accounts/{accountId}/permissions/skills                   (upsertTeamSharedSkill)
//   - DELETE /api/v1/accounts/{accountId}/permissions/skills/{skillId}         (deleteTeamSharedSkill)
//   - POST   /api/v1/accounts/{accountId}/permissions/plugins                  (upsertTeamSharedPlugin)
//   - DELETE /api/v1/accounts/{accountId}/permissions/plugins/{pluginId}       (deleteTeamSharedPlugin)
//
// Member Effective Capabilities & Per-Member Team MCP Auth:
//   - GET    /api/v1/me/workspace-capabilities                                 (getMyWorkspaceCapabilities)
//   - GET    /api/v1/me/team-mcp-servers                                       (listMyTeamMcpServers)
//   - PUT    /api/v1/me/team-mcp-servers/{serverId}/auth                       (connectMyTeamMcpAuth)
//   - DELETE /api/v1/me/team-mcp-servers/{serverId}/auth                       (disconnectMyTeamMcpAuth)
//
// Security invariants:
//   - Every decision goes through Casbin (zero role checks in code, fail closed).
//   - Org Permissions endpoints require accounts.kind == "org" (standalone personal accounts get 403).
//   - Cross-tenant accountId path parameters return 404.
//   - Team-Enabled MCP Servers always enforce per_member_auth == true; member tokens are write-only,
//     envelope-encrypted per (account_id, user_id, server_id), and never shared or echoed.
package teampermissions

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

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	inferencetiersapi "github.com/hugo-ai/hugo/internal/cloud/api/inferencetiers"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	tiersstore "github.com/hugo-ai/hugo/internal/store/inferencetiers"
	permstore "github.com/hugo-ai/hugo/internal/store/teampermissions"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// RepoKeyStore registers *permstore.Store on cloud App.Repos so MCP, Skills,
	// Plugins, and BYOK handlers can enforce Team Permissions fail-closed.
	RepoKeyStore = "teampermissions.store"

	// LogEvent is the canonical structured log event name for Team Permissions endpoints.
	LogEvent = "api.team_permissions"

	// CodeTeamPermissionsOrgRequired is returned with 403 when a standalone personal account calls Org-only routes.
	CodeTeamPermissionsOrgRequired = "team_permissions_org_required"

	// Enforcement error codes returned fail-closed with 403 when Team Policy disables a personal capability.
	CodePersonalMCPDisabled          = "personal_mcp_disabled"
	CodeMCPNotAllowlisted            = "mcp_not_allowlisted"
	CodePersonalIntegrationsDisabled = "personal_integrations_disabled"
	CodePersonalSkillsDisabled       = "personal_skills_disabled"
	CodePersonalPluginsDisabled      = "personal_plugins_disabled"
	CodePersonalBYOKDisabled         = "personal_byok_disabled"

	promptsPolicySummary = "Prompts are maintained at the Platform layer and are visible in User Settings only for individual accounts and admins."
	storagePolicySummary = "Storage for Org members is managed centrally on the Team / Org Portal (/portal/storage). Individual users manage storage in User Settings."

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

// Config configures a Team Permissions Handler.
type Config struct {
	Store           *permstore.Store
	TiersStore      func() *tiersstore.Store
	Prices          ports.PriceCatalog
	Enforcer        Authorizer
	Auditor         AuditAppender
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	Clock           ports.Clock
	Logger          *slog.Logger
}

// Handler implements the CR-036 operations on gen.ServerInterface.
type Handler struct {
	store       *permstore.Store
	tiersStore  func() *tiersstore.Store
	prices      ports.PriceCatalog
	enforcer    Authorizer
	auditor     AuditAppender
	idempotency *httpx.IdempotencyMiddleware
	clock       ports.Clock
	logger      *slog.Logger
}

// New constructs a Handler from cfg.
func New(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, errors.New("teampermissions api: store is required")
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
		store:      cfg.Store,
		tiersStore: cfg.TiersStore,
		prices:     cfg.Prices,
		enforcer:   cfg.Enforcer,
		auditor:    cfg.Auditor,
		idempotency: httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  idemRepo,
			Clock: clk,
		}),
		clock:  clk,
		logger: logger,
	}, nil
}

// ---- Authorization & Helpers ----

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

// requireTenantAccount enforces strict tenant isolation: a mismatched path accountId
// returns 404 (never 403) so cross-tenant IDs cannot be enumerated.
func (h *Handler) requireTenantOrgAccount(w http.ResponseWriter, r *http.Request, callerAccountID, pathAccountID string) (permstore.AccountInfo, bool) {
	targetID := strings.TrimSpace(pathAccountID)
	if targetID == "" || targetID != strings.TrimSpace(callerAccountID) {
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("account not found"))
		return permstore.AccountInfo{}, false
	}
	acct, err := h.store.LookupAccount(r.Context(), targetID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("account not found"))
			return permstore.AccountInfo{}, false
		}
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to resolve account"))
		return permstore.AccountInfo{}, false
	}
	if acct.Kind != permstore.AccountKindOrg {
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, CodeTeamPermissionsOrgRequired, errors.New("team permissions governance is only available to organization accounts"))
		return permstore.AccountInfo{}, false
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

func (h *Handler) actorLabel(ctx context.Context, principal authzenforcer.Principal) string {
	uid := strings.TrimSpace(principal.UserID)
	if uid != "" {
		if u, err := h.store.LookupUser(ctx, uid); err == nil && strings.TrimSpace(u.Email) != "" {
			return u.Email
		}
	}
	if strings.TrimSpace(principal.Subject) != "" {
		return principal.Subject
	}
	return "unknown"
}

func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, accountID string, next func(http.ResponseWriter, *http.Request)) {
	if h.idempotency == nil || strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
		next(w, r)
		return
	}
	ctx := ports.WithAccount(r.Context(), accountID)
	h.idempotency.Middleware(http.HandlerFunc(next)).ServeHTTP(w, r.WithContext(ctx))
}

func (h *Handler) decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("empty request body"))
		return false
	}
	limited := io.LimitReader(r.Body, maxRequestBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unable to read request body"))
		return false
	}
	if int64(len(raw)) > maxRequestBodyBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodeInvalidRequest, errors.New("request body exceeds maximum size"))
		return false
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, fmt.Errorf("invalid JSON payload: %w", err))
		return false
	}
	return true
}

func (h *Handler) writeJSON(w http.ResponseWriter, status int, payload any) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (h *Handler) logOutcome(ctx context.Context, accountID, userID, outcome string) {
	if h.logger == nil {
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

func (h *Handler) recordAudit(ctx context.Context, accountID string, principal authzenforcer.Principal, action, target, decision string, _ map[string]any) {
	if h.auditor == nil {
		return
	}
	actor := strings.TrimSpace(principal.Subject)
	if actor == "" {
		actor = "user:" + strings.TrimSpace(principal.UserID)
	}
	kind := "team_permissions"
	tgt := target
	outcome := decision
	if outcome == "" {
		outcome = "ok"
	}
	_, _ = h.auditor.Append(ports.WithAccount(ctx, accountID), approvals.AuditEvent{
		AccountID: accountID,
		At:        h.clock.Now().UTC(),
		Actor:     actor,
		Action:    action,
		Kind:      &kind,
		Target:    &tgt,
		Outcome:   outcome,
	})
}

func (h *Handler) catalogModels(ctx context.Context) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, 12)
	add := func(m string) {
		t := strings.TrimSpace(m)
		if t == "" {
			return
		}
		low := strings.ToLower(t)
		if _, dup := seen[low]; dup {
			return
		}
		seen[low] = struct{}{}
		out = append(out, t)
	}
	if h.prices != nil {
		if rows, err := h.prices.ListPrices(ctx); err == nil {
			for _, row := range rows {
				add(row.Model)
			}
		}
	}
	if len(out) == 0 {
		for _, def := range []string{"hugo/fast", "hugo/smart", "claude-sonnet-4-6", "gpt-5", "gemini-2.5-pro", "grok-4"} {
			add(def)
		}
	}
	sort.Strings(out)
	return out
}

func (h *Handler) currentTiersStore() *tiersstore.Store {
	if h.tiersStore == nil {
		return nil
	}
	return h.tiersStore()
}

func (h *Handler) buildConfigResponse(ctx context.Context, acct permstore.AccountInfo) (gen.TeamPermissionsConfig, error) {
	pol, exists, err := h.store.GetPolicy(ctx, acct.ID)
	if err != nil {
		return gen.TeamPermissionsConfig{}, err
	}
	// If no explicit team_permissions_policies row exists yet, bootstrap Cloud Inference
	// and Allowed Models from team_inference_policies when present.
	if !exists {
		if ts := h.currentTiersStore(); ts != nil {
			if tpol, tExists, err := ts.GetTeamPolicy(ctx, acct.ID); err == nil && tExists {
				pol.CloudInferenceEnabled = tpol.IsCloudInferenceEnabled() && tpol.TeamTokenEnabled
				pol.AllowPersonalBYOK = tpol.IsPersonalByokAllowed()
				pol.AllowedModels = tpol.EnabledModels
			}
		}
	}

	mcpServers, err := h.store.ListTeamMCPServers(ctx, acct.ID)
	if err != nil {
		return gen.TeamPermissionsConfig{}, err
	}
	integrations, err := h.store.ListTeamSharedIntegrations(ctx, acct.ID, false)
	if err != nil {
		return gen.TeamPermissionsConfig{}, err
	}
	skills, err := h.store.ListTeamSharedSkills(ctx, acct.ID, false)
	if err != nil {
		return gen.TeamPermissionsConfig{}, err
	}
	plugins, err := h.store.ListTeamSharedPlugins(ctx, acct.ID, false)
	if err != nil {
		return gen.TeamPermissionsConfig{}, err
	}

	avail := h.catalogModels(ctx)
	return gen.TeamPermissionsConfig{
		AccountId:                 acct.ID,
		AccountName:               acct.Name,
		AccountSlug:               acct.Slug,
		AccountKind:               gen.TeamPermissionsConfigAccountKind(acct.Kind),
		AllowPersonalMcp:          pol.AllowPersonalMCP,
		McpAllowlist:              nonNilStrings(pol.MCPAllowlist),
		AllowPersonalIntegrations: pol.AllowPersonalIntegrations,
		AllowPersonalSkills:       pol.AllowPersonalSkills,
		AllowPersonalPlugins:      pol.AllowPersonalPlugins,
		AllowPersonalByok:         pol.AllowPersonalBYOK,
		CloudInferenceEnabled:     pol.CloudInferenceEnabled,
		AllowedModels:             nonNilStrings(pol.AllowedModels),
		AvailableModels:           nonNilStrings(avail),
		TeamMcpServers:            toGenTeamMCPServers(mcpServers),
		TeamIntegrations:          toGenTeamIntegrations(integrations),
		TeamSkills:                toGenTeamSkills(skills),
		TeamPlugins:               toGenTeamPlugins(plugins),
		PromptsPolicy: gen.TeamPromptsPolicySummary{
			Scope:                    gen.TeamPromptsPolicySummaryScopePlatformManaged,
			OrgMemberAccess:          false,
			IndividualAndAdminAccess: true,
			Summary:                  promptsPolicySummary,
		},
		StoragePolicy: gen.TeamStoragePolicySummary{
			Scope:                         gen.TeamOrgPortal,
			PortalRoute:                   "/portal/storage",
			OrgMemberUserSettingsVisible:  false,
			IndividualUserSettingsVisible: true,
			Summary:                       storagePolicySummary,
		},
		Version:   int(pol.Version),
		UpdatedBy: pol.UpdatedBy,
		UpdatedAt: pol.UpdatedAt.UTC(),
	}, nil
}

// ---- Team / Org Permissions Endpoints ----

// GetTeamPermissions handles GET /api/v1/accounts/{accountId}/permissions.
func (h *Handler) GetTeamPermissions(w http.ResponseWriter, r *http.Request, accountId string) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "read")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	resp, err := h.buildConfigResponse(r.Context(), acct)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load team permissions"))
		return
	}
	h.logOutcome(r.Context(), acct.ID, principal.UserID, "get_team_permissions_ok")
	h.writeJSON(w, http.StatusOK, resp)
}

// PutTeamPermissions handles PUT /api/v1/accounts/{accountId}/permissions.
func (h *Handler) PutTeamPermissions(w http.ResponseWriter, r *http.Request, accountId string, _ gen.PutTeamPermissionsParams) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct.ID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.PutTeamPermissionsRequest
		if !h.decodeBody(w, r, &req) {
			return
		}
		// Validate MCP allowlist patterns up front before mutating team_inference_policies.
		if req.McpAllowlist != nil {
			if _, aErr := permstore.NormalizeAllowlist(*req.McpAllowlist); aErr != nil {
				h.handleStoreErr(w, r, aErr)
				return
			}
		}

		// Validate allowed_models before persisting: Team/Org allowlists may never include
		// personal_byok / user_byok / local:* references (mirrors inferencetiers policy rules).
		if req.AllowedModels != nil {
			for _, rawModel := range *req.AllowedModels {
				low := strings.ToLower(strings.TrimSpace(rawModel))
				if tiersstore.IsPersonalByokModelRef(low) || strings.HasPrefix(low, "local:") {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest,
						fmt.Errorf("allowed_models cannot contain personal BYOK or local model ref %q", strings.TrimSpace(rawModel)))
					return
				}
			}
		}

		// Pre-read team_inference_policies before writing so transient lookup errors fail
		// cleanly, optimistic locking prevents clobbering concurrent inference edits, and
		// first-time partial updates inherit any existing restrictive team_inference_policies row.
		var (
			syncTiersStore  *tiersstore.Store
			syncTiersPol    tiersstore.TeamInferencePolicy
			syncTiersExists bool
			needTiersSync   bool
		)
		if ts := h.currentTiersStore(); ts != nil {
			cur, exists, gErr := ts.GetTeamPolicy(r.Context(), acct.ID)
			if gErr != nil {
				httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal,
					errors.New("failed to load team inference policy for synchronization"))
				return
			}
			syncTiersStore = ts
			syncTiersExists = exists
			if exists {
				syncTiersPol = cur
			} else {
				syncTiersPol = tiersstore.TeamInferencePolicy{
					AccountID:        acct.ID,
					TeamTokenEnabled: true,
					TeamByokEnabled:  true,
				}
			}
			if req.CloudInferenceEnabled != nil || req.AllowedModels != nil || req.AllowPersonalByok != nil {
				needTiersSync = true
			}
		}

		// On first creation of team_permissions_policies, inherit existing team_inference_policies
		// fields whenever the partial PUT omits them so we never silently relax inference governance.
		cloudInfUpd := req.CloudInferenceEnabled
		allowedModelsUpd := req.AllowedModels
		allowPersonalByokUpd := req.AllowPersonalByok
		if syncTiersExists && (cloudInfUpd == nil || allowedModelsUpd == nil || allowPersonalByokUpd == nil) {
			if _, permExists, gErr := h.store.GetPolicy(r.Context(), acct.ID); gErr == nil && !permExists {
				if cloudInfUpd == nil {
					v := syncTiersPol.IsCloudInferenceEnabled() && syncTiersPol.TeamTokenEnabled
					cloudInfUpd = &v
				}
				if allowPersonalByokUpd == nil {
					v := syncTiersPol.IsPersonalByokAllowed()
					allowPersonalByokUpd = &v
				}
				if allowedModelsUpd == nil && len(syncTiersPol.EnabledModels) > 0 {
					copied := append([]string(nil), syncTiersPol.EnabledModels...)
					allowedModelsUpd = &copied
				}
			}
		}

		// Validate MCP allowlist BEFORE mutating team_inference_policies so a 422 validation
		// error never leaves team_inference_policies and team_permissions_policies out of sync.
		if req.McpAllowlist != nil {
			if _, err := permstore.NormalizeAllowlist(*req.McpAllowlist); err != nil {
				h.handleStoreErr(w, r, err)
				return
			}
		}

		actor := h.actorLabel(r.Context(), principal)
		// Synchronize team_inference_policies FIRST with optimistic version check so a
		// concurrent edit conflict returns 409 before mutating team_permissions_policies.
		if needTiersSync {
			if req.CloudInferenceEnabled != nil {
				syncTiersPol.TeamTokenEnabled = *req.CloudInferenceEnabled
				syncTiersPol.CloudInferenceEnabled = tiersstore.BoolPtr(*req.CloudInferenceEnabled)
			}
			if req.AllowPersonalByok != nil {
				syncTiersPol.AllowPersonalByok = tiersstore.BoolPtr(*req.AllowPersonalByok)
			}
			if req.AllowedModels != nil {
				syncTiersPol.EnabledModels = *req.AllowedModels
				syncTiersPol.EnabledModelsRestricted = tiersstore.BoolPtr(true)
			} else if !syncTiersExists {
				syncTiersPol.EnabledModelsRestricted = tiersstore.BoolPtr(false)
			}
			syncTiersPol.UpdatedBy = actor
			var expectedVer *int64
			if syncTiersExists {
				v := syncTiersPol.Version
				expectedVer = &v
			}
			if _, pErr := syncTiersStore.PutTeamPolicy(r.Context(), syncTiersPol, expectedVer); pErr != nil {
				if errors.Is(pErr, ports.ErrConflict) {
					httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict,
						errors.New("team inference policy was modified concurrently; retry"))
					return
				}
				httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal,
					errors.New("failed to synchronize team inference policy"))
				return
			}
		}

		pol, err := h.store.UpsertPolicy(r.Context(), acct.ID, permstore.PolicyUpdate{
			AllowPersonalMCP:          req.AllowPersonalMcp,
			MCPAllowlist:              req.McpAllowlist,
			AllowPersonalIntegrations: req.AllowPersonalIntegrations,
			AllowPersonalSkills:       req.AllowPersonalSkills,
			AllowPersonalPlugins:      req.AllowPersonalPlugins,
			AllowPersonalBYOK:         allowPersonalByokUpd,
			CloudInferenceEnabled:     cloudInfUpd,
			AllowedModels:             allowedModelsUpd,
			UpdatedBy:                 actor,
		})
		if err != nil {
			h.handleStoreErr(w, r, err)
			return
		}

		h.recordAudit(r.Context(), acct.ID, principal, "team_permissions.updated", "account:"+acct.ID, "allow", map[string]any{
			"allow_personal_mcp":          pol.AllowPersonalMCP,
			"mcp_allowlist_count":         len(pol.MCPAllowlist),
			"allow_personal_integrations": pol.AllowPersonalIntegrations,
			"allow_personal_skills":       pol.AllowPersonalSkills,
			"allow_personal_plugins":      pol.AllowPersonalPlugins,
			"allow_personal_byok":         pol.AllowPersonalBYOK,
			"cloud_inference_enabled":     pol.CloudInferenceEnabled,
			"allowed_models_count":        len(pol.AllowedModels),
			"version":                     pol.Version,
		})

		resp, err := h.buildConfigResponse(r.Context(), acct)
		if err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to reload team permissions"))
			return
		}
		h.logOutcome(r.Context(), acct.ID, principal.UserID, "put_team_permissions_ok")
		h.writeJSON(w, http.StatusOK, resp)
	})
}

// ListTeamMcpServers handles GET /api/v1/accounts/{accountId}/permissions/mcp-servers.
func (h *Handler) ListTeamMcpServers(w http.ResponseWriter, r *http.Request, accountId string) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "read")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	items, err := h.store.ListTeamMCPServers(r.Context(), acct.ID)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to list team mcp servers"))
		return
	}
	h.logOutcome(r.Context(), acct.ID, principal.UserID, "list_team_mcp_servers_ok")
	h.writeJSON(w, http.StatusOK, gen.TeamMcpServerList{
		Items: toGenTeamMCPServers(items),
	})
}

// CreateTeamMcpServer handles POST /api/v1/accounts/{accountId}/permissions/mcp-servers.
func (h *Handler) CreateTeamMcpServer(w http.ResponseWriter, r *http.Request, accountId string, _ gen.CreateTeamMcpServerParams) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct.ID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.CreateTeamMcpServerRequest
		if !h.decodeBody(w, r, &req) {
			return
		}
		var scopes []string
		if req.RequiredScopes != nil {
			scopes = *req.RequiredScopes
		}
		desc := ""
		if req.Description != nil {
			desc = *req.Description
		}
		srv, err := h.store.CreateTeamMCPServer(r.Context(), acct.ID, permstore.CreateTeamMCPServerInput{
			Name:           req.Name,
			DisplayName:    req.DisplayName,
			Description:    desc,
			ServerURL:      req.ServerUrl,
			Transport:      string(req.Transport),
			AuthType:       string(req.AuthType),
			RequiredScopes: scopes,
			Enabled:        req.Enabled,
			CreatedBy:      h.actorLabel(r.Context(), principal),
		})
		if err != nil {
			h.handleStoreErr(w, r, err)
			return
		}
		h.recordAudit(r.Context(), acct.ID, principal, "team_permissions.mcp_server.created", "team_mcp_server:"+srv.ID, "allow", map[string]any{
			"name":            srv.Name,
			"per_member_auth": true,
			"enabled":         srv.Enabled,
		})
		h.logOutcome(r.Context(), acct.ID, principal.UserID, "create_team_mcp_server_ok")
		h.writeJSON(w, http.StatusCreated, toGenTeamMCPServer(srv))
	})
}

// UpdateTeamMcpServer handles PATCH /api/v1/accounts/{accountId}/permissions/mcp-servers/{serverId}.
func (h *Handler) UpdateTeamMcpServer(w http.ResponseWriter, r *http.Request, accountId string, serverId string) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	var req gen.UpdateTeamMcpServerRequest
	if !h.decodeBody(w, r, &req) {
		return
	}
	var transportPtr *string
	if req.Transport != nil {
		s := string(*req.Transport)
		transportPtr = &s
	}
	var authTypePtr *string
	if req.AuthType != nil {
		s := string(*req.AuthType)
		authTypePtr = &s
	}
	srv, err := h.store.UpdateTeamMCPServer(r.Context(), acct.ID, serverId, permstore.UpdateTeamMCPServerInput{
		DisplayName:    req.DisplayName,
		Description:    req.Description,
		ServerURL:      req.ServerUrl,
		Transport:      transportPtr,
		AuthType:       authTypePtr,
		RequiredScopes: req.RequiredScopes,
		Enabled:        req.Enabled,
	})
	if err != nil {
		h.handleStoreErr(w, r, err)
		return
	}
	h.recordAudit(r.Context(), acct.ID, principal, "team_permissions.mcp_server.updated", "team_mcp_server:"+srv.ID, "allow", map[string]any{
		"name":    srv.Name,
		"enabled": srv.Enabled,
		"version": srv.Version,
	})
	h.logOutcome(r.Context(), acct.ID, principal.UserID, "update_team_mcp_server_ok")
	h.writeJSON(w, http.StatusOK, toGenTeamMCPServer(srv))
}

// DeleteTeamMcpServer handles DELETE /api/v1/accounts/{accountId}/permissions/mcp-servers/{serverId}.
func (h *Handler) DeleteTeamMcpServer(w http.ResponseWriter, r *http.Request, accountId string, serverId string) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	if err := h.store.DeleteTeamMCPServer(r.Context(), acct.ID, serverId); err != nil {
		h.handleStoreErr(w, r, err)
		return
	}
	h.recordAudit(r.Context(), acct.ID, principal, "team_permissions.mcp_server.deleted", "team_mcp_server:"+serverId, "allow", nil)
	h.logOutcome(r.Context(), acct.ID, principal.UserID, "delete_team_mcp_server_ok")
	h.writeJSON(w, http.StatusOK, gen.TeamPermissionDeleteResult{Deleted: true, Id: serverId})
}

// UpsertTeamSharedIntegration handles POST /api/v1/accounts/{accountId}/permissions/integrations.
func (h *Handler) UpsertTeamSharedIntegration(w http.ResponseWriter, r *http.Request, accountId string, _ gen.UpsertTeamSharedIntegrationParams) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct.ID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.UpsertTeamSharedIntegrationRequest
		if !h.decodeBody(w, r, &req) {
			return
		}
		cat := ""
		if req.Category != nil {
			cat = *req.Category
		}
		desc := ""
		if req.Description != nil {
			desc = *req.Description
		}
		authMode := ""
		if req.AuthMode != nil {
			authMode = string(*req.AuthMode)
		}
		saved, err := h.store.UpsertTeamSharedIntegration(r.Context(), acct.ID, permstore.UpsertTeamSharedIntegrationInput{
			IntegrationKey: req.IntegrationKey,
			DisplayName:    req.DisplayName,
			Category:       cat,
			Description:    desc,
			AuthMode:       authMode,
			Enabled:        req.Enabled,
			UpdatedBy:      h.actorLabel(r.Context(), principal),
		})
		if err != nil {
			h.handleStoreErr(w, r, err)
			return
		}
		h.recordAudit(r.Context(), acct.ID, principal, "team_permissions.integration.upserted", "team_integration:"+saved.ID, "allow", map[string]any{
			"integration_key": saved.IntegrationKey,
			"enabled":         saved.Enabled,
		})
		h.writeJSON(w, http.StatusOK, toGenTeamIntegration(saved))
	})
}

// DeleteTeamSharedIntegration handles DELETE /api/v1/accounts/{accountId}/permissions/integrations/{integrationId}.
func (h *Handler) DeleteTeamSharedIntegration(w http.ResponseWriter, r *http.Request, accountId string, integrationId string) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	if err := h.store.DeleteTeamSharedIntegration(r.Context(), acct.ID, integrationId); err != nil {
		h.handleStoreErr(w, r, err)
		return
	}
	h.recordAudit(r.Context(), acct.ID, principal, "team_permissions.integration.deleted", "team_integration:"+integrationId, "allow", nil)
	h.writeJSON(w, http.StatusOK, gen.TeamPermissionDeleteResult{Deleted: true, Id: integrationId})
}

// UpsertTeamSharedSkill handles POST /api/v1/accounts/{accountId}/permissions/skills.
func (h *Handler) UpsertTeamSharedSkill(w http.ResponseWriter, r *http.Request, accountId string, _ gen.UpsertTeamSharedSkillParams) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct.ID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.UpsertTeamSharedSkillRequest
		if !h.decodeBody(w, r, &req) {
			return
		}
		desc := ""
		if req.Description != nil {
			desc = *req.Description
		}
		saved, err := h.store.UpsertTeamSharedSkill(r.Context(), acct.ID, permstore.UpsertTeamSharedSkillInput{
			SkillKey:    req.SkillKey,
			DisplayName: req.DisplayName,
			Description: desc,
			Enabled:     req.Enabled,
			UpdatedBy:   h.actorLabel(r.Context(), principal),
		})
		if err != nil {
			h.handleStoreErr(w, r, err)
			return
		}
		h.recordAudit(r.Context(), acct.ID, principal, "team_permissions.skill.upserted", "team_skill:"+saved.ID, "allow", map[string]any{
			"skill_key": saved.SkillKey,
			"enabled":   saved.Enabled,
		})
		h.writeJSON(w, http.StatusOK, toGenTeamSkill(saved))
	})
}

// DeleteTeamSharedSkill handles DELETE /api/v1/accounts/{accountId}/permissions/skills/{skillId}.
func (h *Handler) DeleteTeamSharedSkill(w http.ResponseWriter, r *http.Request, accountId string, skillId string) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	if err := h.store.DeleteTeamSharedSkill(r.Context(), acct.ID, skillId); err != nil {
		h.handleStoreErr(w, r, err)
		return
	}
	h.recordAudit(r.Context(), acct.ID, principal, "team_permissions.skill.deleted", "team_skill:"+skillId, "allow", nil)
	h.writeJSON(w, http.StatusOK, gen.TeamPermissionDeleteResult{Deleted: true, Id: skillId})
}

// UpsertTeamSharedPlugin handles POST /api/v1/accounts/{accountId}/permissions/plugins.
func (h *Handler) UpsertTeamSharedPlugin(w http.ResponseWriter, r *http.Request, accountId string, _ gen.UpsertTeamSharedPluginParams) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct.ID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.UpsertTeamSharedPluginRequest
		if !h.decodeBody(w, r, &req) {
			return
		}
		desc := ""
		if req.Description != nil {
			desc = *req.Description
		}
		pinned := ""
		if req.PinnedVersion != nil {
			pinned = *req.PinnedVersion
		}
		saved, err := h.store.UpsertTeamSharedPlugin(r.Context(), acct.ID, permstore.UpsertTeamSharedPluginInput{
			PluginName:    req.PluginName,
			DisplayName:   req.DisplayName,
			Description:   desc,
			PinnedVersion: pinned,
			Enabled:       req.Enabled,
			UpdatedBy:     h.actorLabel(r.Context(), principal),
		})
		if err != nil {
			h.handleStoreErr(w, r, err)
			return
		}
		h.recordAudit(r.Context(), acct.ID, principal, "team_permissions.plugin.upserted", "team_plugin:"+saved.ID, "allow", map[string]any{
			"plugin_name": saved.PluginName,
			"enabled":     saved.Enabled,
		})
		h.writeJSON(w, http.StatusOK, toGenTeamPlugin(saved))
	})
}

// DeleteTeamSharedPlugin handles DELETE /api/v1/accounts/{accountId}/permissions/plugins/{pluginId}.
func (h *Handler) DeleteTeamSharedPlugin(w http.ResponseWriter, r *http.Request, accountId string, pluginId string) {
	principal, callerAcctID, ok := h.authorize(w, r, "team_permissions", "admin")
	if !ok {
		return
	}
	acct, ok := h.requireTenantOrgAccount(w, r, callerAcctID, accountId)
	if !ok {
		return
	}
	if err := h.store.DeleteTeamSharedPlugin(r.Context(), acct.ID, pluginId); err != nil {
		h.handleStoreErr(w, r, err)
		return
	}
	h.recordAudit(r.Context(), acct.ID, principal, "team_permissions.plugin.deleted", "team_plugin:"+pluginId, "allow", nil)
	h.writeJSON(w, http.StatusOK, gen.TeamPermissionDeleteResult{Deleted: true, Id: pluginId})
}

// ---- Member Effective Capabilities & Per-Member Team MCP Auth ----

// GetMyWorkspaceCapabilities handles GET /api/v1/me/workspace-capabilities.
func (h *Handler) GetMyWorkspaceCapabilities(w http.ResponseWriter, r *http.Request) {
	principal, accountID, ok := h.authorize(w, r, "self", "read")
	if !ok {
		return
	}
	ctx := r.Context()
	acct, err := h.store.LookupAccount(ctx, accountID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			acct = permstore.AccountInfo{ID: accountID, Kind: permstore.AccountKindPersonal}
		} else {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to resolve account"))
			return
		}
	}

	dom := authzenforcer.DomainForAccount(accountID)
	isOrgAdmin, _ := h.enforcer.Enforce(ctx, principal.Subject, dom, "team_permissions", "admin")
	isPlatformAdmin := false
	if okPlat, err := h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, "platform_admin", "read"); err == nil && okPlat {
		isPlatformAdmin = true
	} else if okDomPlat, err := h.enforcer.Enforce(ctx, principal.Subject, dom, "platform_admin", "read"); err == nil && okDomPlat {
		isPlatformAdmin = true
	}

	isOrg := acct.Kind == permstore.AccountKindOrg
	membershipStatus := gen.WorkspaceCapabilitiesMembershipStatusIndividual
	if isOrg {
		membershipStatus = gen.WorkspaceCapabilitiesMembershipStatusMember
	}

	// Prompts: visible ONLY for individual accounts OR Org/Platform admins.
	canAccessPrompts := !isOrg || isOrgAdmin || isPlatformAdmin
	// Storage in User Settings: visible ONLY for individual accounts; Org members manage storage on /portal/storage.
	canAccessUserStorage := !isOrg
	canAccessPortalStorage := isOrg && isOrgAdmin

	eff, err := h.store.EffectivePolicy(ctx, accountID)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate effective policy"))
		return
	}

	var memberMCP []permstore.MemberTeamMCPServer
	var teamIntegrations []permstore.TeamSharedIntegration
	var teamSkills []permstore.TeamSharedSkill
	var teamPlugins []permstore.TeamSharedPlugin

	if isOrg {
		uid := strings.TrimSpace(principal.UserID)
		if uid == "" && strings.HasPrefix(principal.Subject, "user:") {
			uid = strings.TrimSpace(strings.TrimPrefix(principal.Subject, "user:"))
		}
		memberMCP, _ = h.store.ListMemberTeamMCPServers(ctx, accountID, uid)
		teamIntegrations, _ = h.store.ListTeamSharedIntegrations(ctx, accountID, true)
		teamSkills, _ = h.store.ListTeamSharedSkills(ctx, accountID, true)
		teamPlugins, _ = h.store.ListTeamSharedPlugins(ctx, accountID, true)
	}

	menu := gen.WorkspaceSettingsMenuCapabilities{
		Skills: buildMenuItemCap(
			true,
			eff.AllowPersonalSkills,
			len(teamSkills),
			"Personal skills are disabled by Team Permissions and no Team skills are currently shared.",
			"Personal skills are disabled by Team Permissions; Team-shared skills remain available.",
		),
		Plugins: buildMenuItemCap(
			true,
			eff.AllowPersonalPlugins,
			len(teamPlugins),
			"Personal plugins are disabled by Team Permissions and no Team plugins are currently shared.",
			"Personal plugins are disabled by Team Permissions; Team-approved plugins remain available.",
		),
		Mcp: buildMenuItemCap(
			true,
			eff.AllowPersonalMCP,
			len(memberMCP),
			"Personal MCP servers are disabled by Team Permissions and no Team MCP servers are currently enabled.",
			"Personal MCP servers are disabled by Team Permissions; connect your own auth to Team-enabled MCP servers.",
		),
		Integrations: buildMenuItemCap(
			true,
			eff.AllowPersonalIntegrations,
			len(teamIntegrations),
			"Personal integrations are disabled by Team Permissions and no Team integrations are currently enabled.",
			"Personal integrations are disabled by Team Permissions; Team-enabled integrations remain available.",
		),
		Models: func() gen.SettingsMenuItemCapability {
			hasUsableTeamModel := false
			for _, m := range eff.AllowedModels {
				if tiersstore.IsTeamByokModelRef(m) {
					hasUsableTeamModel = true
					break
				}
				if eff.CloudInferenceEnabled {
					hasUsableTeamModel = true
					break
				}
			}
			modelsEnabled := eff.CloudInferenceEnabled || eff.AllowPersonalBYOK || hasUsableTeamModel
			reason := ""
			switch {
			case !modelsEnabled:
				reason = "Cloud Inference and Personal BYOK are disabled by Team Permissions."
			case !eff.CloudInferenceEnabled && !eff.AllowPersonalBYOK:
				reason = "Cloud Inference and Personal BYOK are disabled; only Team BYOK models remain available."
			case !eff.CloudInferenceEnabled:
				reason = "Cloud Inference is disabled by Team Permissions; Personal BYOK remains allowed."
			case !eff.AllowPersonalBYOK:
				reason = "Personal Models & BYOK are disabled by Team Permissions; use Team-allowed Cloud models."
			}
			return gen.SettingsMenuItemCapability{
				Visible:         true,
				Enabled:         modelsEnabled,
				PersonalAllowed: eff.AllowPersonalBYOK,
				TeamSharedCount: len(eff.AllowedModels),
				Reason:          reason,
			}
		}(),
		Byok: gen.SettingsMenuItemCapability{
			Visible:         true,
			Enabled:         eff.AllowPersonalBYOK,
			PersonalAllowed: eff.AllowPersonalBYOK,
			TeamSharedCount: 0,
			Reason: func() string {
				if !eff.AllowPersonalBYOK {
					return "Personal Models & BYOK are disabled by Team Permissions."
				}
				return ""
			}(),
		},
		Prompts: gen.SettingsMenuItemCapability{
			Visible:         canAccessPrompts,
			Enabled:         canAccessPrompts,
			PersonalAllowed: canAccessPrompts,
			TeamSharedCount: 0,
			Reason: func() string {
				if !canAccessPrompts {
					return "Prompts are maintained at the Platform layer and hidden for organization members."
				}
				return ""
			}(),
		},
		Storage: gen.SettingsMenuItemCapability{
			Visible:         canAccessUserStorage,
			Enabled:         canAccessUserStorage,
			PersonalAllowed: canAccessUserStorage,
			TeamSharedCount: 0,
			Reason: func() string {
				if !canAccessUserStorage {
					return "Storage for organization members is managed centrally on the Team / Org Portal (/portal/storage)."
				}
				return ""
			}(),
		},
	}

	resp := gen.WorkspaceCapabilities{
		AccountId:                 acct.ID,
		AccountName:               acct.Name,
		AccountSlug:               acct.Slug,
		AccountKind:               gen.WorkspaceCapabilitiesAccountKind(acct.Kind),
		MembershipStatus:          membershipStatus,
		IsOrgAdmin:                isOrgAdmin,
		IsPlatformAdmin:           isPlatformAdmin,
		CanAccessPrompts:          canAccessPrompts,
		CanAccessUserStorage:      canAccessUserStorage,
		CanAccessPortalStorage:    canAccessPortalStorage,
		AllowPersonalMcp:          eff.AllowPersonalMCP,
		McpAllowlist:              nonNilStrings(eff.MCPAllowlist),
		AllowPersonalIntegrations: eff.AllowPersonalIntegrations,
		AllowPersonalSkills:       eff.AllowPersonalSkills,
		AllowPersonalPlugins:      eff.AllowPersonalPlugins,
		AllowPersonalByok:         eff.AllowPersonalBYOK,
		CloudInferenceEnabled:     eff.CloudInferenceEnabled,
		AllowedModels:             nonNilStrings(eff.AllowedModels),
		TeamMcpServers:            toGenMemberTeamMCPServers(memberMCP),
		TeamIntegrations:          toGenTeamIntegrations(teamIntegrations),
		TeamSkills:                toGenTeamSkills(teamSkills),
		TeamPlugins:               toGenTeamPlugins(teamPlugins),
		SettingsMenu:              menu,
	}
	h.logOutcome(ctx, acct.ID, principal.UserID, "get_workspace_capabilities_ok")
	h.writeJSON(w, http.StatusOK, resp)
}

// ListMyTeamMcpServers handles GET /api/v1/me/team-mcp-servers.
func (h *Handler) ListMyTeamMcpServers(w http.ResponseWriter, r *http.Request) {
	principal, accountID, ok := h.authorize(w, r, "mcp_server", "read")
	if !ok {
		return
	}
	uid, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	items, err := h.store.ListMemberTeamMCPServers(r.Context(), accountID, uid)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to list team mcp servers"))
		return
	}
	h.writeJSON(w, http.StatusOK, gen.MemberTeamMcpServerList{
		Items: toGenMemberTeamMCPServers(items),
	})
}

// ConnectMyTeamMcpAuth handles PUT /api/v1/me/team-mcp-servers/{serverId}/auth.
func (h *Handler) ConnectMyTeamMcpAuth(w http.ResponseWriter, r *http.Request, serverId string, _ gen.ConnectMyTeamMcpAuthParams) {
	principal, accountID, ok := h.authorize(w, r, "self", "write")
	if !ok {
		return
	}
	uid, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	h.withIdempotency(w, r, accountID, func(w http.ResponseWriter, r *http.Request) {
		var req gen.ConnectTeamMcpAuthRequest
		if !h.decodeBody(w, r, &req) {
			return
		}
		hint := ""
		if req.AccountHint != nil {
			hint = *req.AccountHint
		}
		var scopes []string
		if req.Scopes != nil {
			scopes = *req.Scopes
		}
		cred := ""
		if req.Credential != nil {
			cred = *req.Credential
		}
		res, err := h.store.ConnectMemberMCPAuth(r.Context(), accountID, uid, serverId, cred, hint, scopes)
		if err != nil {
			h.handleStoreErr(w, r, err)
			return
		}
		h.recordAudit(r.Context(), accountID, principal, "team_mcp.member_auth.connected", "team_mcp_server:"+serverId, "allow", map[string]any{
			"user_id":     uid,
			"fingerprint": res.MemberFingerprint,
		})
		h.writeJSON(w, http.StatusOK, toGenMemberTeamMCPServer(res))
	})
}

// DisconnectMyTeamMcpAuth handles DELETE /api/v1/me/team-mcp-servers/{serverId}/auth.
func (h *Handler) DisconnectMyTeamMcpAuth(w http.ResponseWriter, r *http.Request, serverId string) {
	principal, accountID, ok := h.authorize(w, r, "self", "write")
	if !ok {
		return
	}
	uid, ok := h.requireCallerUserID(w, r, principal)
	if !ok {
		return
	}
	res, err := h.store.DisconnectMemberMCPAuth(r.Context(), accountID, uid, serverId)
	if err != nil {
		h.handleStoreErr(w, r, err)
		return
	}
	h.recordAudit(r.Context(), accountID, principal, "team_mcp.member_auth.disconnected", "team_mcp_server:"+serverId, "allow", map[string]any{
		"user_id": uid,
	})
	h.writeJSON(w, http.StatusOK, toGenMemberTeamMCPServer(res))
}

// ---- Error Mapping & DTO Converters ----

func (h *Handler) handleStoreErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ports.ErrNotFound):
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
	case errors.Is(err, permstore.ErrOrgRequired):
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, CodeTeamPermissionsOrgRequired, err)
	case errors.Is(err, permstore.ErrConflict):
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, err)
	case errors.Is(err, permstore.ErrServerDisabled):
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("team mcp server is disabled or unavailable"))
	case errors.Is(err, permstore.ErrInvalidInput):
		httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err)
	case errors.Is(err, permstore.ErrCipherUnavailable):
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
	default:
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("internal team permissions error"))
	}
}

func buildMenuItemCap(visible, personalAllowed bool, teamCount int, disabledReason, teamOnlyReason string) gen.SettingsMenuItemCapability {
	enabled := personalAllowed || teamCount > 0
	reason := ""
	if !enabled {
		reason = disabledReason
	} else if !personalAllowed && teamCount > 0 {
		reason = teamOnlyReason
	}
	return gen.SettingsMenuItemCapability{
		Visible:         visible,
		Enabled:         enabled,
		PersonalAllowed: personalAllowed,
		TeamSharedCount: teamCount,
		Reason:          reason,
	}
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func toGenTeamMCPServer(s permstore.TeamMCPServer) gen.TeamMcpServer {
	return gen.TeamMcpServer{
		Id:                   s.ID,
		AccountId:            s.AccountID,
		Name:                 s.Name,
		DisplayName:          s.DisplayName,
		Description:          s.Description,
		ServerUrl:            s.ServerURL,
		Transport:            gen.TeamMcpServerTransport(s.Transport),
		AuthType:             gen.TeamMcpServerAuthType(s.AuthType),
		RequiredScopes:       nonNilStrings(s.RequiredScopes),
		PerMemberAuth:        true,
		Enabled:              s.Enabled,
		ConnectedMemberCount: s.ConnectedMemberCount,
		Version:              int(s.Version),
		CreatedAt:            s.CreatedAt.UTC(),
		UpdatedAt:            s.UpdatedAt.UTC(),
	}
}

func toGenTeamMCPServers(in []permstore.TeamMCPServer) []gen.TeamMcpServer {
	out := make([]gen.TeamMcpServer, 0, len(in))
	for _, item := range in {
		out = append(out, toGenTeamMCPServer(item))
	}
	return out
}

func toGenMemberTeamMCPServer(s permstore.MemberTeamMCPServer) gen.MemberTeamMcpServer {
	out := gen.MemberTeamMcpServer{
		Id:               s.ID,
		AccountId:        s.AccountID,
		Name:             s.Name,
		DisplayName:      s.DisplayName,
		Description:      s.Description,
		ServerUrl:        s.ServerURL,
		Transport:        gen.MemberTeamMcpServerTransport(s.Transport),
		AuthType:         gen.MemberTeamMcpServerAuthType(s.AuthType),
		RequiredScopes:   nonNilStrings(s.RequiredScopes),
		PerMemberAuth:    true,
		Enabled:          s.Enabled,
		MemberAuthStatus: gen.MemberTeamMcpServerMemberAuthStatus(s.MemberAuthStatus),
		MemberScopes:     nonNilStrings(s.MemberScopes),
	}
	if s.MemberAccountHint != "" {
		hint := s.MemberAccountHint
		out.MemberAccountHint = &hint
	}
	if s.MemberFingerprint != "" {
		fp := s.MemberFingerprint
		out.MemberFingerprint = &fp
	}
	if s.MemberConnectedAt != nil {
		t := s.MemberConnectedAt.UTC()
		out.MemberConnectedAt = &t
	}
	return out
}

func toGenMemberTeamMCPServers(in []permstore.MemberTeamMCPServer) []gen.MemberTeamMcpServer {
	out := make([]gen.MemberTeamMcpServer, 0, len(in))
	for _, item := range in {
		out = append(out, toGenMemberTeamMCPServer(item))
	}
	return out
}

func toGenTeamIntegration(s permstore.TeamSharedIntegration) gen.TeamSharedIntegration {
	return gen.TeamSharedIntegration{
		Id:             s.ID,
		AccountId:      s.AccountID,
		IntegrationKey: s.IntegrationKey,
		DisplayName:    s.DisplayName,
		Category:       s.Category,
		Description:    s.Description,
		AuthMode:       gen.TeamSharedIntegrationAuthMode(s.AuthMode),
		Enabled:        s.Enabled,
		UpdatedBy:      s.UpdatedBy,
		CreatedAt:      s.CreatedAt.UTC(),
		UpdatedAt:      s.UpdatedAt.UTC(),
	}
}

func toGenTeamIntegrations(in []permstore.TeamSharedIntegration) []gen.TeamSharedIntegration {
	out := make([]gen.TeamSharedIntegration, 0, len(in))
	for _, item := range in {
		out = append(out, toGenTeamIntegration(item))
	}
	return out
}

func toGenTeamSkill(s permstore.TeamSharedSkill) gen.TeamSharedSkill {
	return gen.TeamSharedSkill{
		Id:          s.ID,
		AccountId:   s.AccountID,
		SkillKey:    s.SkillKey,
		DisplayName: s.DisplayName,
		Description: s.Description,
		Enabled:     s.Enabled,
		UpdatedBy:   s.UpdatedBy,
		CreatedAt:   s.CreatedAt.UTC(),
		UpdatedAt:   s.UpdatedAt.UTC(),
	}
}

func toGenTeamSkills(in []permstore.TeamSharedSkill) []gen.TeamSharedSkill {
	out := make([]gen.TeamSharedSkill, 0, len(in))
	for _, item := range in {
		out = append(out, toGenTeamSkill(item))
	}
	return out
}

func toGenTeamPlugin(s permstore.TeamSharedPlugin) gen.TeamSharedPlugin {
	return gen.TeamSharedPlugin{
		Id:            s.ID,
		AccountId:     s.AccountID,
		PluginName:    s.PluginName,
		DisplayName:   s.DisplayName,
		Description:   s.Description,
		PinnedVersion: s.PinnedVersion,
		Enabled:       s.Enabled,
		UpdatedBy:     s.UpdatedBy,
		CreatedAt:     s.CreatedAt.UTC(),
		UpdatedAt:     s.UpdatedAt.UTC(),
	}
}

func toGenTeamPlugins(in []permstore.TeamSharedPlugin) []gen.TeamSharedPlugin {
	out := make([]gen.TeamSharedPlugin, 0, len(in))
	for _, item := range in {
		out = append(out, toGenTeamPlugin(item))
	}
	return out
}

// ---- ServerInterface Wrapper & App Wiring ----

type serverWrapper struct {
	gen.ServerInterface
	h *Handler
}

// WrapServer wraps base so CR-036 operations route to h while delegating all other operations.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	return &serverWrapper{ServerInterface: base, h: h}
}

func (s *serverWrapper) GetTeamPermissions(w http.ResponseWriter, r *http.Request, accountId string) {
	s.h.GetTeamPermissions(w, r, accountId)
}
func (s *serverWrapper) PutTeamPermissions(w http.ResponseWriter, r *http.Request, accountId string, params gen.PutTeamPermissionsParams) {
	s.h.PutTeamPermissions(w, r, accountId, params)
}
func (s *serverWrapper) ListTeamMcpServers(w http.ResponseWriter, r *http.Request, accountId string) {
	s.h.ListTeamMcpServers(w, r, accountId)
}
func (s *serverWrapper) CreateTeamMcpServer(w http.ResponseWriter, r *http.Request, accountId string, params gen.CreateTeamMcpServerParams) {
	s.h.CreateTeamMcpServer(w, r, accountId, params)
}
func (s *serverWrapper) UpdateTeamMcpServer(w http.ResponseWriter, r *http.Request, accountId string, serverId string) {
	s.h.UpdateTeamMcpServer(w, r, accountId, serverId)
}
func (s *serverWrapper) DeleteTeamMcpServer(w http.ResponseWriter, r *http.Request, accountId string, serverId string) {
	s.h.DeleteTeamMcpServer(w, r, accountId, serverId)
}
func (s *serverWrapper) UpsertTeamSharedIntegration(w http.ResponseWriter, r *http.Request, accountId string, params gen.UpsertTeamSharedIntegrationParams) {
	s.h.UpsertTeamSharedIntegration(w, r, accountId, params)
}
func (s *serverWrapper) DeleteTeamSharedIntegration(w http.ResponseWriter, r *http.Request, accountId string, integrationId string) {
	s.h.DeleteTeamSharedIntegration(w, r, accountId, integrationId)
}
func (s *serverWrapper) UpsertTeamSharedSkill(w http.ResponseWriter, r *http.Request, accountId string, params gen.UpsertTeamSharedSkillParams) {
	s.h.UpsertTeamSharedSkill(w, r, accountId, params)
}
func (s *serverWrapper) DeleteTeamSharedSkill(w http.ResponseWriter, r *http.Request, accountId string, skillId string) {
	s.h.DeleteTeamSharedSkill(w, r, accountId, skillId)
}
func (s *serverWrapper) UpsertTeamSharedPlugin(w http.ResponseWriter, r *http.Request, accountId string, params gen.UpsertTeamSharedPluginParams) {
	s.h.UpsertTeamSharedPlugin(w, r, accountId, params)
}
func (s *serverWrapper) DeleteTeamSharedPlugin(w http.ResponseWriter, r *http.Request, accountId string, pluginId string) {
	s.h.DeleteTeamSharedPlugin(w, r, accountId, pluginId)
}
func (s *serverWrapper) GetMyWorkspaceCapabilities(w http.ResponseWriter, r *http.Request) {
	s.h.GetMyWorkspaceCapabilities(w, r)
}
func (s *serverWrapper) ListMyTeamMcpServers(w http.ResponseWriter, r *http.Request) {
	s.h.ListMyTeamMcpServers(w, r)
}
func (s *serverWrapper) ConnectMyTeamMcpAuth(w http.ResponseWriter, r *http.Request, serverId string, params gen.ConnectMyTeamMcpAuthParams) {
	s.h.ConnectMyTeamMcpAuth(w, r, serverId, params)
}
func (s *serverWrapper) DisconnectMyTeamMcpAuth(w http.ResponseWriter, r *http.Request, serverId string) {
	s.h.DisconnectMyTeamMcpAuth(w, r, serverId)
}

type dynamicAppAuthorizer struct {
	app *app.App
}

func (d *dynamicAppAuthorizer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if d == nil || d.app == nil {
		return false, errors.New("teampermissions: app unavailable")
	}
	enf := d.app.Enforcer
	if enf == nil && d.app.Repos != nil {
		if raw, ok := d.app.Repos.Lookup("authz.enforcer"); ok {
			enf, _ = raw.(app.Enforcer)
		}
	}
	if enf == nil {
		return false, errors.New("teampermissions: enforcer unavailable")
	}
	return enf.Enforce(ctx, sub, dom, obj, act)
}

// WireApp attaches CR-036 Team Permissions governance and workspace capability endpoints onto hugo-cloud.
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

	dialect := permstore.DialectPostgres
	if cs.Dialect() == corestore.DialectSQLite {
		dialect = permstore.DialectSQLite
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
		rawKey := sha256.Sum256([]byte("hugo-local-dev-team-mcp-kek-v1"))
		if ring, err := vault.NewLocalKeyRing("team-mcp-dev-v1", map[string][]byte{"team-mcp-dev-v1": rawKey[:]}); err == nil {
			cipher, _ = vault.NewEnvelopeCipher(ring)
		}
	}

	opts := []permstore.Option{permstore.WithClock(a.Clock)}
	if cipher != nil {
		opts = append(opts, permstore.WithCipher(cipher))
	}
	st, err := permstore.New(dialect, cs.DB(), opts...)
	if err != nil {
		return
	}
	if dialect == permstore.DialectSQLite {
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

	tiersLookup := func() *tiersstore.Store {
		if raw, ok := a.Repos.Lookup(inferencetiersapi.RepoKeyStore); ok {
			if ts, ok := raw.(*tiersstore.Store); ok {
				return ts
			}
		}
		return nil
	}

	h, err := New(Config{
		Store:           st,
		TiersStore:      tiersLookup,
		Prices:          prices,
		Enforcer:        &dynamicAppAuthorizer{app: a},
		Auditor:         auditor,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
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

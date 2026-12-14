// Package modelprofiles implements the cloud-side HTTP handlers and OpenAPI
// server wrapper for CR-010 model profiles, enterprise model governance
// policies, the unified selectable model catalog, and F22 two-step pre-flight
// model selection + conversation run execution (CAP-MDL-API).
package modelprofiles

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
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/inference/selector"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	// LogEvent is the structured slog event name for CAP-MDL-API outcomes.
	LogEvent = "api.cap_mdl_api"

	// HeaderSelectionID carries the pinned CR-010 selection receipt ULID.
	HeaderSelectionID = "X-Hugo-Selection-Id"
	// HeaderConversationID carries the reused or minted conversation ULID.
	HeaderConversationID = "X-Hugo-Conversation-Id"
	// HeaderRunID carries the created run ULID.
	HeaderRunID = "X-Hugo-Run-Id"
	// HeaderMessageID carries the persisted user message ULID.
	HeaderMessageID = "X-Hugo-Message-Id"
	// HeaderCommandID carries the queued offline bot command identifier.
	HeaderCommandID = "X-Hugo-Command-Id"
	// HeaderQueued is set to "true" on 202 Accepted offline run responses.
	HeaderQueued = "X-Hugo-Queued"
	// HeaderRunContext is the inbound run identifier checked against TaintChecker.
	HeaderRunContext = "X-Hugo-Run"
	// HeaderTaintedContext marks an explicitly tainted caller context for defense-in-depth.
	HeaderTaintedContext = "X-Hugo-Tainted"

	// CommandTypeConversationRunCreate is the cloud-to-bot command enqueued when
	// createConversationRun targets an offline bot.
	CommandTypeConversationRunCreate = "conversation.run.create"

	// RFC 9457 machine-readable error codes for CR-010.
	CodeModelPolicyViolation = "model_policy_violation"
	CodeModelNotAllowed      = "model_not_allowed"
	CodeProfileLocked        = "profile_locked"
	CodeProfileInUse         = "profile_in_use"
	CodeStageExpired         = "stage_expired"
	CodeStageAlreadyConsumed = "stage_already_consumed"
	CodeStagePayloadTooLarge = "stage_payload_too_large"
	CodeIdempotencyConflict  = "idempotency_key_reuse"
	CodeTaintHardBlock       = "taint_hard_block"

	authzObjModelProfile = "model_profile"
	authzObjModelPolicy  = "model_policy"
	authzObjConversation = "conversation"
	authzObjInference    = "inference"

	authzActRead  = "read"
	authzActWrite = "write"
	authzActAdmin = "admin"
	authzActUse   = "use"

	maxJSONBodyBytes   = 2 << 20 // 2 MiB ceiling so 1 MiB staged prompts pass JSON decoding and hit stage cap cleanly.
	maxSmallBodyBytes  = 256 << 10
	defaultPageLimit   = 50
	maxPageLimit       = 200
	defaultServiceName = "hugo-cloud"
)

// TaintChecker reports whether a run has absorbed untrusted external content
// (satisfied directly by *internal/policy/taint.Tracker and *taint.Guard).
type TaintChecker interface {
	Tainted(ctx context.Context, runID string) (bool, error)
}

// AccountOwnerResolver resolves a tenant user ID to satisfy the non-null
// model_profiles.owner_user_id FK when an API-key principal creates an
// account- or bot-scoped model profile.
type AccountOwnerResolver interface {
	ResolveAccountOwnerUserID(ctx context.Context) (string, error)
}

// BotDeviceResolver resolves the active paired device ID holding a bot lease.
type BotDeviceResolver interface {
	ResolveBotDevice(ctx context.Context, botID string) (string, bool, error)
}

// ModelProfilesServer is the 15-operation subset of gen.ServerInterface
// implemented by Handler.
type ModelProfilesServer interface {
	ListModelProfiles(w http.ResponseWriter, r *http.Request, params gen.ListModelProfilesParams)
	CreateModelProfile(w http.ResponseWriter, r *http.Request, params gen.CreateModelProfileParams)
	GetModelProfile(w http.ResponseWriter, r *http.Request, profileId string)
	UpdateModelProfile(w http.ResponseWriter, r *http.Request, profileId string, params gen.UpdateModelProfileParams)
	DeleteModelProfile(w http.ResponseWriter, r *http.Request, profileId string)
	TestModelProfile(w http.ResponseWriter, r *http.Request)
	GetAccountModelPolicy(w http.ResponseWriter, r *http.Request)
	PutAccountModelPolicy(w http.ResponseWriter, r *http.Request, params gen.PutAccountModelPolicyParams)
	DeleteAccountModelPolicyOverride(w http.ResponseWriter, r *http.Request, overrideId string)
	GetEffectiveModelPolicy(w http.ResponseWriter, r *http.Request, params gen.GetEffectiveModelPolicyParams)
	ListSelectableModels(w http.ResponseWriter, r *http.Request, params gen.ListSelectableModelsParams)
	SelectRunModel(w http.ResponseWriter, r *http.Request, botId string, params gen.SelectRunModelParams)
	SelectInferenceModel(w http.ResponseWriter, r *http.Request, params gen.SelectInferenceModelParams)
	EvictStagedSelection(w http.ResponseWriter, r *http.Request, selectionId string)
	CreateConversationRun(w http.ResponseWriter, r *http.Request, botId string, conversationId string, params gen.CreateConversationRunParams)
}

// CloudModelFilterBuilder constructs a per-account cloud inference model filter
// enforcing Bifrost Router -> Plan -> Org governance (CR-034).
type CloudModelFilterBuilder interface {
	BuildOrgCloudModelFilter(ctx context.Context, accountID string) (func(modelID, upstreamModel string, aliases []string) bool, error)
}

// Config supplies hexagonal ports and middleware dependencies for Handler.
type Config struct {
	Profiles         modelselect.ModelProfileRepo
	Policies         modelselect.AccountModelPolicyRepo
	Receipts         modelselect.SelectionReceiptRepo
	StagedPrompts    modelselect.StagedPromptStore
	Selector         modelselect.ModelSelector
	Catalog          selector.CatalogProvider
	CloudModelFilter CloudModelFilterBuilder
	Bots             ports.BotRepo[bots.Bot]
	Conversations    ports.ConversationRepo[bots.Conversation]
	Messages         ports.MessageRepo[bots.Message]
	Runs             ports.RunRepo[bots.Run]
	BotLeases        ports.BotLeaseRepo[devices.BotLease]
	DeviceResolver   BotDeviceResolver
	Commands         ports.Commands
	Forwarder        ports.Forwarder
	Bus              ports.Bus
	Idempotency      ports.Repo[httpx.IdempotencyRecord]
	Enforcer         *authzenforcer.Enforcer
	Auditor          authzenforcer.AuditRecorder
	PolicyAudit      *audit.Recorder
	Taint            TaintChecker
	OwnerResolver    AccountOwnerResolver
	Clock            ports.Clock
	Logger           *slog.Logger
	ServiceName      string
	DeviceID         string
}

// Handler serves the 15 CR-010 model profiles, governance policy, catalog,
// pre-flight select, and conversation run endpoints.
type Handler struct {
	profiles         modelselect.ModelProfileRepo
	policies         modelselect.AccountModelPolicyRepo
	receipts         modelselect.SelectionReceiptRepo
	staged           modelselect.StagedPromptStore
	selector         modelselect.ModelSelector
	catalog          selector.CatalogProvider
	cloudModelFilter CloudModelFilterBuilder
	bots             ports.BotRepo[bots.Bot]
	conversations    ports.ConversationRepo[bots.Conversation]
	messages         ports.MessageRepo[bots.Message]
	runs             ports.RunRepo[bots.Run]
	botLeases        ports.BotLeaseRepo[devices.BotLease]
	deviceResolver   BotDeviceResolver
	commands         ports.Commands
	forwarder        ports.Forwarder
	bus              ports.Bus
	idempotencyMW    *httpx.IdempotencyMiddleware
	enforcer         *authzenforcer.Enforcer
	auditor          authzenforcer.AuditRecorder
	policyAudit      *audit.Recorder
	taint            TaintChecker
	ownerResolver    AccountOwnerResolver
	clock            ports.Clock
	logger           *slog.Logger
	serviceName      string
	deviceID         string
}

// New constructs a CAP-MDL-API Handler from cfg.
func New(cfg Config) (*Handler, error) {
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if strings.TrimSpace(cfg.ServiceName) == "" {
		cfg.ServiceName = defaultServiceName
	}
	if strings.TrimSpace(cfg.DeviceID) == "" {
		cfg.DeviceID = "00000000000000000000000000"
	}
	if cfg.Catalog == nil {
		cfg.Catalog = selector.NewStaticCatalogProvider(selector.DefaultCloudCatalog())
	}
	h := &Handler{
		profiles:         cfg.Profiles,
		policies:         cfg.Policies,
		receipts:         cfg.Receipts,
		staged:           cfg.StagedPrompts,
		selector:         cfg.Selector,
		catalog:          cfg.Catalog,
		cloudModelFilter: cfg.CloudModelFilter,
		bots:             cfg.Bots,
		conversations:    cfg.Conversations,
		messages:         cfg.Messages,
		runs:             cfg.Runs,
		botLeases:        cfg.BotLeases,
		deviceResolver:   cfg.DeviceResolver,
		commands:         cfg.Commands,
		forwarder:        cfg.Forwarder,
		bus:              cfg.Bus,
		enforcer:         cfg.Enforcer,
		auditor:          cfg.Auditor,
		policyAudit:      cfg.PolicyAudit,
		taint:            cfg.Taint,
		ownerResolver:    cfg.OwnerResolver,
		clock:            cfg.Clock,
		logger:           cfg.Logger,
		serviceName:      cfg.ServiceName,
		deviceID:         cfg.DeviceID,
	}
	if cfg.Idempotency != nil {
		h.idempotencyMW = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:         cfg.Idempotency,
			Clock:        cfg.Clock,
			MaxBodyBytes: maxJSONBodyBytes,
		})
	}
	return h, nil
}

type serverWrapper struct {
	gen.ServerInterface
	api ModelProfilesServer
}

// WrapServer composes modelprofiles handlers onto an existing
// gen.ServerInterface (defaulting to gen.Unimplemented{} when base is nil).
func WrapServer(base gen.ServerInterface, api ModelProfilesServer) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if api == nil {
		return base
	}
	return &serverWrapper{
		ServerInterface: base,
		api:             api,
	}
}

func (s *serverWrapper) ListModelProfiles(w http.ResponseWriter, r *http.Request, params gen.ListModelProfilesParams) {
	s.api.ListModelProfiles(w, r, params)
}

func (s *serverWrapper) CreateModelProfile(w http.ResponseWriter, r *http.Request, params gen.CreateModelProfileParams) {
	s.api.CreateModelProfile(w, r, params)
}

func (s *serverWrapper) GetModelProfile(w http.ResponseWriter, r *http.Request, profileId string) {
	s.api.GetModelProfile(w, r, profileId)
}

func (s *serverWrapper) UpdateModelProfile(w http.ResponseWriter, r *http.Request, profileId string, params gen.UpdateModelProfileParams) {
	s.api.UpdateModelProfile(w, r, profileId, params)
}

func (s *serverWrapper) DeleteModelProfile(w http.ResponseWriter, r *http.Request, profileId string) {
	s.api.DeleteModelProfile(w, r, profileId)
}

func (s *serverWrapper) TestModelProfile(w http.ResponseWriter, r *http.Request) {
	s.api.TestModelProfile(w, r)
}

func (s *serverWrapper) GetAccountModelPolicy(w http.ResponseWriter, r *http.Request) {
	s.api.GetAccountModelPolicy(w, r)
}

func (s *serverWrapper) PutAccountModelPolicy(w http.ResponseWriter, r *http.Request, params gen.PutAccountModelPolicyParams) {
	s.api.PutAccountModelPolicy(w, r, params)
}

func (s *serverWrapper) DeleteAccountModelPolicyOverride(w http.ResponseWriter, r *http.Request, overrideId string) {
	s.api.DeleteAccountModelPolicyOverride(w, r, overrideId)
}

func (s *serverWrapper) GetEffectiveModelPolicy(w http.ResponseWriter, r *http.Request, params gen.GetEffectiveModelPolicyParams) {
	s.api.GetEffectiveModelPolicy(w, r, params)
}

func (s *serverWrapper) ListSelectableModels(w http.ResponseWriter, r *http.Request, params gen.ListSelectableModelsParams) {
	s.api.ListSelectableModels(w, r, params)
}

func (s *serverWrapper) SelectRunModel(w http.ResponseWriter, r *http.Request, botId string, params gen.SelectRunModelParams) {
	s.api.SelectRunModel(w, r, botId, params)
}

func (s *serverWrapper) SelectInferenceModel(w http.ResponseWriter, r *http.Request, params gen.SelectInferenceModelParams) {
	s.api.SelectInferenceModel(w, r, params)
}

func (s *serverWrapper) EvictStagedSelection(w http.ResponseWriter, r *http.Request, selectionId string) {
	s.api.EvictStagedSelection(w, r, selectionId)
}

func (s *serverWrapper) CreateConversationRun(w http.ResponseWriter, r *http.Request, botId string, conversationId string, params gen.CreateConversationRunParams) {
	s.api.CreateConversationRun(w, r, botId, conversationId, params)
}

// runWithIdempotency wraps mutating endpoints with principal-, method-, and
// path-scoped Idempotency-Key replay AFTER Casbin authorization, secondary
// permission checks, and resource visibility/ownership checks succeed.
func (h *Handler) runWithIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	principal authzenforcer.Principal,
	fn func(http.ResponseWriter, *http.Request),
) {
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if h.idempotencyMW != nil && strings.TrimSpace(rawKey) != "" {
		cloned := r.Clone(ctx)
		if trimmed, ok := validateIdempotencyKey(rawKey); ok {
			cloned.Header.Set(httpx.HeaderIdempotencyKey, scopeIdempotencyKey(principal, r, trimmed))
		}
		h.idempotencyMW.Middleware(http.HandlerFunc(fn)).ServeHTTP(w, cloned)
		return
	}
	fn(w, r.WithContext(ctx))
}

func validateIdempotencyKey(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > httpx.MaxIdempotencyKeyLength {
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
	if u.Path == "" {
		return "/"
	}
	return u.Path
}

func scopeIdempotencyKey(principal authzenforcer.Principal, r *http.Request, trimmedRawKey string) string {
	method := ""
	var reqURL *url.URL
	if r != nil {
		method = strings.ToUpper(strings.TrimSpace(r.Method))
		reqURL = r.URL
	}
	sum := sha256.Sum256([]byte(
		strings.TrimSpace(principal.Subject) + "|" +
			method + "|" +
			canonicalRequestPath(reqURL) + "|" +
			trimmedRawKey,
	))
	return hex.EncodeToString(sum[:])
}

// enforce authenticates and authorizes the caller via Casbin (fail-closed) and
// returns a tenant-scoped context carrying ports.WithAccount.
func (h *Handler) enforce(w http.ResponseWriter, r *http.Request, obj, act, op string) (context.Context, authzenforcer.Principal, bool) {
	ctx := r.Context()
	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		h.logOutcome(ctx, "", "", "", op, "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return ctx, authzenforcer.Principal{}, false
	}
	tenantCtx := ports.WithAccount(ctx, principal.AccountID)
	if h.enforcer == nil {
		h.logOutcome(tenantCtx, principal.AccountID, "", "", op, "enforcer_unavailable")
		httpx.ErrorContext(w, tenantCtx, http.StatusForbidden, httpx.CodeForbidden, errors.New("authorization enforcer unavailable"))
		return tenantCtx, principal, false
	}
	allowed, err := h.enforcer.Enforce(tenantCtx, principal.Subject, principal.Domain(), obj, act)
	if err != nil {
		h.logOutcome(tenantCtx, principal.AccountID, "", "", op, "authz_error")
		httpx.ErrorContext(w, tenantCtx, http.StatusForbidden, httpx.CodeForbidden, errors.New("authorization denied"))
		return tenantCtx, principal, false
	}
	if !allowed {
		h.recordRefusalAudit(tenantCtx, principal, obj, act, "forbidden")
		h.logOutcome(tenantCtx, principal.AccountID, "", "", op, "forbidden")
		httpx.ErrorContext(w, tenantCtx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return tenantCtx, principal, false
	}
	return tenantCtx, principal, true
}

// hasPermission evaluates an additional Casbin permission check without writing
// an HTTP response, keeping Casbin as the sole authorization authority.
func (h *Handler) hasPermission(ctx context.Context, principal authzenforcer.Principal, obj, act string) bool {
	if h.enforcer == nil {
		return false
	}
	allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), obj, act)
	return err == nil && allowed
}

// requireExtraPermission enforces a secondary Casbin check (for example
// model_profile:admin for account-scoped/org-locked profile mutations) and
// writes 403 + refusal audit on denial.
func (h *Handler) requireExtraPermission(w http.ResponseWriter, ctx context.Context, principal authzenforcer.Principal, obj, act, op string) bool {
	if h.hasPermission(ctx, principal, obj, act) {
		return true
	}
	h.recordRefusalAudit(ctx, principal, obj, act, "forbidden")
	h.logOutcome(ctx, principal.AccountID, "", "", op, "forbidden_admin_required")
	httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, fmt.Errorf("permission %s:%s required", obj, act))
	return false
}

// checkTaintMutation enforces POL-TAINT: tainted runs can never mutate
// model_profiles or account_model_policies. On refusal it appends an
// audit_events row and responds 403 taint_hard_block.
func (h *Handler) checkTaintMutation(w http.ResponseWriter, r *http.Request, ctx context.Context, principal authzenforcer.Principal, op string) bool {
	runID := strings.TrimSpace(r.Header.Get(HeaderRunID))
	if runID == "" {
		runID = strings.TrimSpace(r.Header.Get(HeaderRunContext))
	}
	tainted := strings.EqualFold(strings.TrimSpace(r.Header.Get(HeaderTaintedContext)), "true")
	if !tainted && runID != "" && h.taint != nil {
		isTainted, err := h.taint.Tainted(ctx, runID)
		if err != nil || isTainted {
			tainted = true
		}
	}
	if !tainted {
		return false
	}

	// Confirm the canonical POL-TAINT hard-block rule metadata.
	dec, matched := taint.EvaluateTaintHardBlock(ports.PolicyRequest{
		AccountID: principal.AccountID,
		RunID:     runID,
		Target:    "model_policy",
		Call:      ports.ToolCall{Name: op},
	})
	ruleID := taint.RuleHardBlockModelPolicy
	if matched && dec.RuleID != "" {
		ruleID = dec.RuleID
	}

	h.recordPolicyAudit(ctx, principal, "", runID, op, string(ports.PolicyOutcomeDeny), ruleID, "tainted_run_mutation_blocked")
	h.logOutcome(ctx, principal.AccountID, "", runID, op, "taint_hard_block")
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusForbidden),
		Status:  http.StatusForbidden,
		Code:    CodeTaintHardBlock,
		Detail:  "tainted run cannot mutate model profiles or model governance policies",
		TraceID: httpx.TraceIDFromContext(ctx),
	})
	return true
}

// resolveCallerRoles reads the caller's assigned roles in the active tenant
// domain from Casbin grouping policies (never hardcoding role authorization).
func (h *Handler) resolveCallerRoles(ctx context.Context, principal authzenforcer.Principal) []string {
	if h.enforcer == nil || strings.TrimSpace(principal.Subject) == "" {
		return nil
	}
	raw := h.enforcer.Synced().GetRolesForUserInDomain(principal.Subject, principal.Domain())
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, role := range raw {
		norm := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(role), "role:")))
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	slices.Sort(out)
	return out
}

// resolveEffectivePolicy computes the strictest-wins EffectiveModelPolicy for
// botID across every role assigned to principal (or explicitRole when set).
func (h *Handler) resolveEffectivePolicy(ctx context.Context, principal authzenforcer.Principal, botID, explicitRole string) (modelselect.EffectiveModelPolicy, string, error) {
	if h.policies == nil {
		eff := modelselect.IntersectPolicies(principal.AccountID, botID, explicitRole)
		return eff, explicitRole, nil
	}
	if role := strings.ToLower(strings.TrimSpace(explicitRole)); role != "" {
		eff, err := h.policies.ResolveEffectivePolicy(ctx, botID, role)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return modelselect.IntersectPolicies(principal.AccountID, botID, role), role, nil
			}
			return modelselect.EffectiveModelPolicy{}, role, err
		}
		return eff, role, nil
	}

	roles := h.resolveCallerRoles(ctx, principal)
	if len(roles) == 0 {
		eff, err := h.policies.ResolveEffectivePolicy(ctx, botID, "")
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return modelselect.IntersectPolicies(principal.AccountID, botID, ""), "", nil
			}
			return modelselect.EffectiveModelPolicy{}, "", err
		}
		return eff, "", nil
	}
	if len(roles) == 1 {
		eff, err := h.policies.ResolveEffectivePolicy(ctx, botID, roles[0])
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return modelselect.IntersectPolicies(principal.AccountID, botID, roles[0]), roles[0], nil
			}
			return modelselect.EffectiveModelPolicy{}, roles[0], err
		}
		return eff, roles[0], nil
	}

	// Multiple assigned roles: intersect all applicable layers via
	// AccountModelPolicy rows so no role restriction can ever be bypassed, and
	// select the strictest single role for downstream single-role selector calls.
	all, err := h.listAllPolicies(ctx)
	if err != nil {
		return modelselect.EffectiveModelPolicy{}, roles[0], err
	}
	layers := filterPolicyLayers(all, botID, roles)
	eff := modelselect.IntersectPolicies(principal.AccountID, botID, strings.Join(roles, ","), layers...)
	strictestRole := pickStrictestRole(principal.AccountID, botID, roles, all)
	return eff, strictestRole, nil
}

func filterPolicyLayers(all []modelselect.AccountModelPolicy, botID string, roles []string) []modelselect.AccountModelPolicy {
	roleSet := make(map[string]bool, len(roles))
	for _, r := range roles {
		roleSet[strings.ToLower(strings.TrimSpace(r))] = true
	}
	var acctDefault, roleOverrides, botOverrides, botRoleOverrides []modelselect.AccountModelPolicy
	for _, p := range all {
		pRole := strings.ToLower(strings.TrimSpace(p.RoleName))
		switch {
		case p.BotID == "" && pRole == "":
			acctDefault = append(acctDefault, p)
		case p.BotID == "" && pRole != "" && roleSet[pRole]:
			roleOverrides = append(roleOverrides, p)
		case botID != "" && p.BotID == botID && pRole == "":
			botOverrides = append(botOverrides, p)
		case botID != "" && p.BotID == botID && pRole != "" && roleSet[pRole]:
			botRoleOverrides = append(botRoleOverrides, p)
		}
	}
	sortPoliciesDeterministic := func(ps []modelselect.AccountModelPolicy) {
		sort.Slice(ps, func(i, j int) bool {
			if ps[i].RoleName != ps[j].RoleName {
				return ps[i].RoleName < ps[j].RoleName
			}
			return ps[i].ID < ps[j].ID
		})
	}
	sortPoliciesDeterministic(acctDefault)
	sortPoliciesDeterministic(roleOverrides)
	sortPoliciesDeterministic(botOverrides)
	sortPoliciesDeterministic(botRoleOverrides)

	layers := make([]modelselect.AccountModelPolicy, 0, len(acctDefault)+len(roleOverrides)+len(botOverrides)+len(botRoleOverrides))
	layers = append(layers, acctDefault...)
	layers = append(layers, roleOverrides...)
	layers = append(layers, botOverrides...)
	layers = append(layers, botRoleOverrides...)
	return layers
}

func pickStrictestRole(accountID, botID string, roles []string, all []modelselect.AccountModelPolicy) string {
	if len(roles) == 0 {
		return ""
	}
	bestRole := roles[0]
	bestEff := modelselect.IntersectPolicies(accountID, botID, bestRole, filterPolicyLayers(all, botID, []string{bestRole})...)
	for _, role := range roles[1:] {
		candEff := modelselect.IntersectPolicies(accountID, botID, role, filterPolicyLayers(all, botID, []string{role})...)
		if policyMoreRestrictive(candEff, bestEff) {
			bestRole = role
			bestEff = candEff
		}
	}
	return bestRole
}

func policyMoreRestrictive(a, b modelselect.EffectiveModelPolicy) bool {
	if a.LockMode.Strictness() != b.LockMode.Strictness() {
		return a.LockMode.Strictness() > b.LockMode.Strictness()
	}
	if len(a.AllowedModes) != len(b.AllowedModes) {
		return len(a.AllowedModes) < len(b.AllowedModes)
	}
	if a.AllowLocalBYOK != b.AllowLocalBYOK {
		return !a.AllowLocalBYOK
	}
	if a.AllowCustomProfileText != b.AllowCustomProfileText {
		return !a.AllowCustomProfileText
	}
	if a.MaxCostTier.Rank() != b.MaxCostTier.Rank() {
		return a.MaxCostTier.Rank() < b.MaxCostTier.Rank()
	}
	if a.MaxReasoningEffort.CeilingRank() != b.MaxReasoningEffort.CeilingRank() {
		return a.MaxReasoningEffort.CeilingRank() < b.MaxReasoningEffort.CeilingRank()
	}
	if a.CloudModelsRestricted != b.CloudModelsRestricted {
		return a.CloudModelsRestricted
	}
	if a.CloudModelsRestricted && len(a.AllowedCloudModels) != len(b.AllowedCloudModels) {
		return len(a.AllowedCloudModels) < len(b.AllowedCloudModels)
	}
	if a.LocalProvidersRestricted != b.LocalProvidersRestricted {
		return a.LocalProvidersRestricted
	}
	if a.LocalProvidersRestricted && len(a.AllowedLocalProviders) != len(b.AllowedLocalProviders) {
		return len(a.AllowedLocalProviders) < len(b.AllowedLocalProviders)
	}
	return false
}

type preparedSelection struct {
	ctx           context.Context
	combinedEff   modelselect.EffectiveModelPolicy
	strictestRole string
	effectiveSel  modelselect.ModelSelection
	multiRole     bool
}

// prepareSelectionForPolicy resolves the caller's strictest-wins policy across
// every Casbin role held by principal. For multi-role callers it attaches the
// pre-intersected combinedEff via selector.WithEffectivePolicyOverride so
// *selector.Service evaluates candidate filtering, reasoning-effort clamping,
// cloud prompt staging, and receipt persistence directly against combinedEff.
func (h *Handler) prepareSelectionForPolicy(
	ctx context.Context,
	principal authzenforcer.Principal,
	botID string,
	callerID string,
	sel modelselect.ModelSelection,
	localCandidates []modelselect.SelectionCandidate,
	isTestProfile bool,
) (preparedSelection, error) {
	roles := h.resolveCallerRoles(ctx, principal)
	if len(roles) == 0 {
		return preparedSelection{ctx: ctx, effectiveSel: sel}, nil
	}
	if len(roles) == 1 || h.policies == nil {
		return preparedSelection{
			ctx:           ctx,
			strictestRole: roles[0],
			effectiveSel:  sel,
		}, nil
	}

	combinedEff, strictestRole, err := h.resolveEffectivePolicy(ctx, principal, botID, "")
	if err != nil {
		return preparedSelection{}, err
	}
	selCtx := selector.WithEffectivePolicyOverride(ctx, combinedEff)
	effectiveSel := sel

	// *selector.Service honors EffectivePolicyOverrideFromContext natively
	// before candidate filtering, effort clamping, staging, and receipt writes.
	// Pass the canonical sorted role set as ActorRole for stable idempotency
	// fingerprinting; keep strictestRole + pre-validation for custom/fake impls.
	actorRole := strictestRole
	if _, isNative := h.selector.(*selector.Service); isNative {
		actorRole = strings.Join(roles, ",")
	} else {
		eval := selector.NewPolicyEvaluator(selector.NewAuditRecorder(h.policyAudit))
		var evaluated selector.EvaluatedSelection
		if isTestProfile {
			evaluated, err = eval.EvaluateTestProfileRequest(ctx, combinedEff, sel, callerID, botID)
		} else {
			evaluated, err = eval.EvaluateRequest(ctx, combinedEff, sel, callerID, botID)
		}
		if err != nil {
			return preparedSelection{}, err
		}
		effectiveSel = evaluated.EffectiveSelection

		if !isTestProfile && evaluated.EffectiveSelection.Mode == modelselect.SelectionModeManual {
			cloudCatalog, catErr := h.catalog.ListCloudCandidates(ctx)
			if catErr != nil {
				return preparedSelection{}, catErr
			}
			if _, err := eval.CheckManualCandidate(ctx, combinedEff, evaluated.EffectiveSelection.ModelRef, cloudCatalog, localCandidates, callerID, botID); err != nil {
				return preparedSelection{}, err
			}
		}
	}

	return preparedSelection{
		ctx:           selCtx,
		combinedEff:   combinedEff,
		strictestRole: actorRole,
		effectiveSel:  effectiveSel,
		multiRole:     true,
	}, nil
}

// verifyMultiRoleDecision is a non-mutating fail-closed guard verifying that a
// selector decision satisfies the combined multi-role EffectiveModelPolicy
// (including ReasoningEffort ceiling, preventing any custom/fake ModelSelector
// from returning an unclamped staged prompt or receipt).
func (h *Handler) verifyMultiRoleDecision(
	ctx context.Context,
	prep preparedSelection,
	dec modelselect.SelectDecision,
	localCandidates []modelselect.SelectionCandidate,
	callerID string,
	botID string,
) (modelselect.SelectDecision, error) {
	if !prep.multiRole {
		return dec, nil
	}
	policy := selector.NormalizePolicy(prep.combinedEff)

	evictIfStaged := func() {
		if dec.Staged && h.staged != nil && dec.SelectionID != "" {
			_ = h.staged.Evict(ctx, dec.SelectionID)
		}
	}

	if policy.LockMode == modelselect.LockModeProfileLocked &&
		strings.TrimSpace(policy.LockedProfileID) != "" &&
		strings.TrimSpace(dec.ProfileID) != strings.TrimSpace(policy.LockedProfileID) {
		evictIfStaged()
		return modelselect.SelectDecision{}, fmt.Errorf("%w: account is locked to profile %q", modelselect.ErrProfileLocked, policy.LockedProfileID)
	}

	parsed, err := modelselect.ParseModelRef(dec.Target)
	if err != nil {
		evictIfStaged()
		return modelselect.SelectDecision{}, err
	}
	if !selector.AllowsCandidateRef(policy, parsed) {
		evictIfStaged()
		return modelselect.SelectDecision{}, fmt.Errorf("%w: model %q is outside combined role policy allowlist", modelselect.ErrModelNotAllowed, parsed.String())
	}

	if policy.MaxCostTier != "" && policy.MaxCostTier != modelselect.CostTierUnlimited {
		canon := parsed.String()
		switch parsed.Scope {
		case modelselect.ProviderScopeCloud:
			cloudCatalog, catErr := h.catalog.ListCloudCandidates(ctx)
			if catErr != nil {
				evictIfStaged()
				return modelselect.SelectDecision{}, catErr
			}
			var found bool
			var tier modelselect.CostTier
			for _, c := range cloudCatalog {
				if cp, pErr := modelselect.ParseModelRef(c.Ref); pErr == nil && cp.String() == canon {
					found = true
					tier = c.CostTier
					break
				}
			}
			if found && tier != "" {
				if !policy.AllowsCostTier(tier) {
					evictIfStaged()
					return modelselect.SelectDecision{}, fmt.Errorf("%w: model %q exceeds combined role max_cost_tier %q", modelselect.ErrModelNotAllowed, canon, policy.MaxCostTier)
				}
			} else {
				evictIfStaged()
				return modelselect.SelectDecision{}, fmt.Errorf("%w: model %q has unknown cost tier under max_cost_tier %q", modelselect.ErrModelPolicyViolation, canon, policy.MaxCostTier)
			}
		case modelselect.ProviderScopeLocal:
			for _, c := range localCandidates {
				if cp, pErr := modelselect.ParseModelRef(c.Ref); pErr == nil && cp.String() == canon {
					if c.CostTier != "" && !policy.AllowsCostTier(c.CostTier) {
						evictIfStaged()
						return modelselect.SelectDecision{}, fmt.Errorf("%w: model %q exceeds combined role max_cost_tier %q", modelselect.ErrModelNotAllowed, canon, policy.MaxCostTier)
					}
					break
				}
			}
		}
	}

	eff := dec.ReasoningEffort
	if eff == "" {
		eff = modelselect.ReasoningEffortAuto
	}
	if modelselect.ClampReasoningEffort(eff, policy.MaxReasoningEffort) != eff {
		evictIfStaged()
		return modelselect.SelectDecision{}, fmt.Errorf("%w: reasoning_effort %q exceeds combined role max_reasoning_effort %q", modelselect.ErrModelPolicyViolation, eff, policy.MaxReasoningEffort)
	}
	_ = callerID
	_ = botID
	return dec, nil
}

func (h *Handler) listAllPolicies(ctx context.Context) ([]modelselect.AccountModelPolicy, error) {
	if h.policies == nil {
		return nil, nil
	}
	var out []modelselect.AccountModelPolicy
	cursor := ""
	for page := 0; page < 50; page++ {
		res, err := h.policies.List(ctx, ports.ListOpts{Cursor: cursor, Limit: maxPageLimit})
		if err != nil {
			return nil, err
		}
		out = append(out, res.Items...)
		if res.NextCursor == "" || len(res.Items) == 0 {
			break
		}
		cursor = res.NextCursor
	}
	return out, nil
}

// verifyBotInTenant validates that botID exists in the caller's tenant and is
// not deleted. Cross-tenant or missing bots return 404 + refusal audit.
func (h *Handler) verifyBotInTenant(w http.ResponseWriter, ctx context.Context, principal authzenforcer.Principal, botID, op string) (bots.Bot, bool) {
	if h.bots == nil {
		return bots.Bot{ID: botID, AccountID: principal.AccountID}, true
	}
	bot, err := h.bots.Get(ctx, botID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.writeNotFound(w, ctx, principal, "bot", authzActRead, op)
			return bots.Bot{}, false
		}
		h.writeError(w, ctx, principal, botID, "", op, err)
		return bots.Bot{}, false
	}
	if bot.DeletedAt != nil || (bot.AccountID != "" && bot.AccountID != principal.AccountID) {
		h.writeNotFound(w, ctx, principal, "bot", authzActRead, op)
		return bots.Bot{}, false
	}
	return bot, true
}

func (h *Handler) writeNotFound(w http.ResponseWriter, ctx context.Context, principal authzenforcer.Principal, obj, act, op string) {
	h.recordRefusalAudit(ctx, principal, obj, act, "not_found")
	h.logOutcome(ctx, principal.AccountID, "", "", op, "not_found")
	httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
}

func (h *Handler) writeValidation(w http.ResponseWriter, ctx context.Context, pointer, detail string) {
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusUnprocessableEntity),
		Status:  http.StatusUnprocessableEntity,
		Code:    httpx.CodeValidationFailed,
		Detail:  detail,
		Pointer: pointer,
		TraceID: httpx.TraceIDFromContext(ctx),
	})
}

func (h *Handler) writeError(w http.ResponseWriter, ctx context.Context, principal authzenforcer.Principal, botID, runID, op string, err error) {
	switch {
	case errors.Is(err, modelselect.ErrModelPolicyViolation):
		h.recordPolicyAudit(ctx, principal, botID, runID, op, string(ports.PolicyOutcomeDeny), CodeModelPolicyViolation, "model_policy_violation")
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, CodeModelPolicyViolation)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, err)
	case errors.Is(err, modelselect.ErrModelNotAllowed):
		h.recordPolicyAudit(ctx, principal, botID, runID, op, string(ports.PolicyOutcomeDeny), CodeModelNotAllowed, "model_not_allowed")
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, CodeModelNotAllowed)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelNotAllowed, err)
	case errors.Is(err, modelselect.ErrProfileLocked):
		h.recordPolicyAudit(ctx, principal, botID, runID, op, string(ports.PolicyOutcomeDeny), CodeProfileLocked, "profile_locked")
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, CodeProfileLocked)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeProfileLocked, err)
	case errors.Is(err, modelselect.ErrStageExpired):
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, CodeStageExpired)
		httpx.ErrorContext(w, ctx, http.StatusGone, CodeStageExpired, err)
	case errors.Is(err, modelselect.ErrStageConsumed):
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, CodeStageAlreadyConsumed)
		httpx.ErrorContext(w, ctx, http.StatusGone, CodeStageAlreadyConsumed, err)
	case errors.Is(err, modelselect.ErrStagePayloadTooLarge):
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, CodeStagePayloadTooLarge)
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, CodeStagePayloadTooLarge, err)
	case errors.Is(err, modelselect.ErrProfileInUse):
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, CodeProfileInUse)
		httpx.ErrorContext(w, ctx, http.StatusConflict, CodeProfileInUse, err)
	case errors.Is(err, selector.ErrIdempotencyConflict):
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, CodeIdempotencyConflict)
		httpx.ErrorContext(w, ctx, http.StatusConflict, CodeIdempotencyConflict, err)
	case errors.Is(err, ports.ErrConflict):
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, "conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
	case errors.Is(err, ports.ErrNotFound):
		h.writeNotFound(w, ctx, principal, authzObjModelProfile, authzActRead, op)
	case errors.Is(err, modelselect.ErrInvalidModelRef), errors.Is(err, ports.ErrInvalidInput):
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, "validation_failed")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err)
	case errors.Is(err, ports.ErrBotOffline), errors.Is(err, ports.ErrUpstreamUnavailable):
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, "unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
	default:
		h.logOutcome(ctx, principal.AccountID, botID, runID, op, "internal_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("internal server error"))
	}
}

func (h *Handler) recordRefusalAudit(ctx context.Context, principal authzenforcer.Principal, obj, act, reason string) {
	if h.auditor == nil {
		return
	}
	status := http.StatusForbidden
	if reason == "not_found" {
		status = http.StatusNotFound
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: principal.AccountID,
		Actor:     principal.Subject,
		Obj:       obj,
		Act:       act,
		Target:    obj,
		Outcome:   "deny",
		Reason:    reason,
		Status:    status,
	})
}

func (h *Handler) recordPolicyAudit(ctx context.Context, principal authzenforcer.Principal, botID, runID, action, outcome, ruleID, target string) {
	if h.policyAudit != nil {
		_, _ = h.policyAudit.Record(ctx, audit.Entry{
			AccountID: principal.AccountID,
			Actor:     principal.Subject,
			BotID:     botID,
			RunID:     runID,
			Tool:      action,
			Kind:      ports.ActionKindChange,
			Target:    target,
			Outcome:   outcome,
			RuleID:    ruleID,
		})
		return
	}
	h.recordRefusalAudit(ctx, principal, authzObjModelPolicy, action, ruleID)
}

func (h *Handler) writeJSON(w http.ResponseWriter, status int, payload any) {
	buildinfo.WriteHealthHeader(w)
	_ = httpx.WriteJSON(w, status, payload)
}

func (h *Handler) writeNoContent(w http.ResponseWriter) {
	buildinfo.WriteHealthHeader(w)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) logOutcome(ctx context.Context, accountID, botID, runID, op, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.InfoContext(ctx, LogEvent,
		slog.String("service", h.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("op", op),
		slog.String("outcome", outcome),
	)
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	if r.Body == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return false
	}
	defer func() { _ = r.Body.Close() }()
	limited := io.LimitReader(r.Body, maxBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("failed to read request body"))
		return false
	}
	if int64(len(raw)) > maxBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, CodeStagePayloadTooLarge, modelselect.ErrStagePayloadTooLarge)
		return false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must not be empty"))
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON request body"))
		return false
	}
	// Restore r.Body so downstream idempotency middleware still hashes the exact
	// request bytes after pre-idempotency authz and visibility checks succeed.
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	return true
}

const maxULIDLen = 26

func isAPIKeyPrincipal(principal authzenforcer.Principal) bool {
	if strings.TrimSpace(principal.UserID) != "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(principal.AuthMethod), "api_key") {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(principal.Subject), "key:")
}

// authenticatedUserID returns the caller's 26-char user ULID when authenticated
// as a user principal. API-key principals (UserID == "" and Subject "key:...")
// return ("", false).
func authenticatedUserID(principal authzenforcer.Principal) (string, bool) {
	if u := strings.TrimSpace(principal.UserID); u != "" {
		if strings.HasPrefix(u, "key:") || len(u) > maxULIDLen {
			return "", false
		}
		return u, true
	}
	if isAPIKeyPrincipal(principal) {
		return "", false
	}
	s := strings.TrimSpace(principal.Subject)
	if strings.HasPrefix(s, authzenforcer.UserSubjectPrefix) {
		u := strings.TrimSpace(strings.TrimPrefix(s, authzenforcer.UserSubjectPrefix))
		if u != "" && len(u) <= maxULIDLen {
			return u, true
		}
	}
	return "", false
}

// actorReceiptID returns the validated <=26-char caller ULID for receipt and
// staged-prompt ownership binding (char(26) NOT NULL, no users FK): the user
// ULID for user principals, or the stripped 26-char API key ULID for API-key
// principals ("key:<ulid>" -> "<ulid>").
func actorReceiptID(principal authzenforcer.Principal) (string, error) {
	if u := strings.TrimSpace(principal.UserID); u != "" {
		if len(u) > maxULIDLen {
			return "", fmt.Errorf("%w: actor_user_id must be at most 26 characters", ports.ErrInvalidInput)
		}
		return u, nil
	}
	s := strings.TrimSpace(principal.Subject)
	switch {
	case strings.HasPrefix(s, authzenforcer.UserSubjectPrefix):
		s = strings.TrimSpace(strings.TrimPrefix(s, authzenforcer.UserSubjectPrefix))
	case strings.HasPrefix(s, "key:"):
		s = strings.TrimSpace(strings.TrimPrefix(s, "key:"))
	}
	if s == "" || len(s) > maxULIDLen {
		return "", fmt.Errorf("%w: caller principal lacks a valid 26-character actor identifier", ports.ErrInvalidInput)
	}
	return s, nil
}

// policyUpdatedBy returns the nullable char(26) updated_by identifier for
// account_model_policies: the user ULID for user principals, or "" (SQL NULL)
// for API-key principals without an associated user_id.
func policyUpdatedBy(principal authzenforcer.Principal) (string, error) {
	if isAPIKeyPrincipal(principal) {
		return "", nil
	}
	if u := strings.TrimSpace(principal.UserID); u != "" {
		if len(u) > maxULIDLen {
			return "", fmt.Errorf("%w: updated_by must be at most 26 characters", ports.ErrInvalidInput)
		}
		return u, nil
	}
	if u, ok := authenticatedUserID(principal); ok {
		return u, nil
	}
	if s := strings.TrimSpace(principal.Subject); s != "" && len(s) <= maxULIDLen {
		return s, nil
	}
	return "", fmt.Errorf("%w: updated_by must be at most 26 characters", ports.ErrInvalidInput)
}

// resolveProfileOwnerUserID resolves a valid <=26-char owner_user_id for
// account- or bot-scoped model_profiles. User principals use their own user
// ULID; API-key principals resolve an account owner/member user via
// OwnerResolver when configured (satisfying Postgres model_profiles.owner_user_id
// REFERENCES users), falling back to the 26-char key ULID when no core user
// directory is wired.
func (h *Handler) resolveProfileOwnerUserID(ctx context.Context, principal authzenforcer.Principal) (string, error) {
	if u, ok := authenticatedUserID(principal); ok {
		return u, nil
	}
	if !isAPIKeyPrincipal(principal) {
		return "", fmt.Errorf("%w: valid user principal required for owner_user_id", ports.ErrInvalidInput)
	}
	if h.ownerResolver != nil {
		uid, err := h.ownerResolver.ResolveAccountOwnerUserID(ctx)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return "", fmt.Errorf("%w: cannot resolve account owner user for API-key profile creation", ports.ErrInvalidInput)
			}
			return "", err
		}
		uid = strings.TrimSpace(uid)
		if uid == "" || len(uid) > maxULIDLen {
			return "", fmt.Errorf("%w: resolved account owner user_id is invalid", ports.ErrInvalidInput)
		}
		return uid, nil
	}
	return actorReceiptID(principal)
}

func (h *Handler) newULID() string {
	return corestore.NewULID()
}

func stringPtrIfNonEmpty(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

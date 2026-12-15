package proxy

import (
	"bufio"
	"bytes"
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
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	authzObjInference = "inference"
	authzActUse       = "use"

	maxRequestPayloadBytes    int64 = 4 << 20  // 4 MiB cap on incoming JSON inference payloads
	maxJSONResponseBytes      int64 = 20 << 20 // 20 MiB cap on non-streaming upstream JSON responses
	maxErrorResponseBytes     int64 = 64 << 10 // 64 KiB cap on upstream error responses
	defaultMaxOutputEstimate  int64 = 512
	maxOutputEstimateCap      int64 = 16_384
	defaultSettlementTimeout        = 10 * time.Second
	defaultDisconnectDrain          = 2 * time.Second
	minCreditReservationMicro int64 = 1

	headerSelectionID      = "X-Hugo-Selection-Id"
	headerConversation     = "X-Hugo-Conversation"
	headerCredentialSource = "X-Hugo-Credential-Source"
	headerHostedBy         = "X-Hugo-Hosted-By"
	headerBillingMode      = "X-Hugo-Billing-Mode"
	headerRoutingPlane     = "X-Hugo-Routing-Plane"
	headerUpstreamReqID    = "X-Upstream-Request-Id"
	headerRateRemaining    = "X-RateLimit-Remaining"
	headerIdempotencyMode  = "X-Hugo-Idempotency-Mode"
)

// forbiddenBYOKHeaders are client headers that attempt to inject tenant/team/user
// BYOK provider keys or spoof a Bifrost virtual key on the platform-managed proxy.
var forbiddenBYOKHeaders = []string{
	"X-Bf-Vk",
	"X-Hugo-Byok-Key",
	"X-Hugo-Byok-Key-Id",
	"X-Hugo-Team-Byok-Key",
	"X-Hugo-User-Byok-Key",
	"X-Hugo-Personal-Byok-Key",
	"X-Provider-Api-Key",
	"X-Openai-Api-Key",
	"X-Anthropic-Api-Key",
	"X-Google-Api-Key",
	"X-Xai-Api-Key",
	"X-Api-Key",
}

// forbiddenBYOKBodyFields are JSON keys that must never be accepted on the
// platform-managed HUGO Inference proxy path.
var forbiddenBYOKBodyFields = []string{
	"api_key",
	"byok_key",
	"byok_key_id",
	"team_byok_key",
	"org_byok_key",
	"user_byok_key",
	"personal_byok_key",
	"provider_api_key",
	"virtual_key",
}

// hugoInternalBodyFields are HUGO control fields consumed by the proxy and
// stripped before forwarding OpenAI-compatible payloads to Bifrost.
var hugoInternalBodyFields = []string{
	"selection_id",
	"credential_source",
	"hosted_by",
	"billing_mode",
	"routing_plane",
	"account_id",
	"bot_id",
	"conversation_id",
	"run_id",
	"root_run_id",
	"call_kind",
}

// OrgAccessEvaluator enforces CR-031 Team/Org Token availability and Org Admin
// enabled-models allowlists on Cloud Bifrost HuGo Inference requests.
type OrgAccessEvaluator interface {
	EvaluateOrgInferenceAccess(ctx context.Context, accountID, modelRef string, aliases []string) error
}

// MeteredLimitChecker enforces CR-035 enabled per-member and aggregate team
// monthly token/spend limits on Cloud Bifrost HUGO Inference requests.
type MeteredLimitChecker interface {
	CheckProxyMeteredLimits(ctx context.Context, accountID, userID string, projectedTokens, projectedSpendCents int64) error
}

func principalCallerUserID(p enforcer.Principal) string {
	uid := strings.TrimSpace(p.UserID)
	if uid == "" && strings.HasPrefix(strings.TrimSpace(p.Subject), "user:") {
		uid = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p.Subject), "user:"))
	}
	return uid
}

type perUserBudgetChecker interface {
	CheckPerUserBudget(ctx context.Context, userID string, estimatedCloudMicros int64, hostedBy ports.HostedBy) (meter.PerUserBudgetCheckResult, error)
}

// AccountForwarder executes an inference request for an account using its
// Bifrost virtual key. *upstream.VirtualKeyManager implements this interface.
type AccountForwarder interface {
	DoForAccount(ctx context.Context, req ports.InferenceRequest) (ports.InferenceResponse, error)
}

// directUpstreamForwarder adapts a raw ports.InferenceUpstream when callers
// inject a fake upstream without a VirtualKeyManager in unit tests.
type directUpstreamForwarder struct {
	upstream ports.InferenceUpstream
}

func (d directUpstreamForwarder) DoForAccount(ctx context.Context, req ports.InferenceRequest) (ports.InferenceResponse, error) {
	return d.upstream.Do(ctx, req)
}

// Config configures the INFER-PROXY HTTP handler.
type Config struct {
	Catalog                *Catalog
	DB                     *gorm.DB
	Dialect                storebilling.Dialect
	PriceCatalog           ports.PriceCatalog
	Ledger                 ports.BalanceLedger
	Meter                  ports.UsageMeter
	Forwarder              AccountForwarder
	Upstream               ports.InferenceUpstream
	StageStore             modelselect.StagedPromptStore
	IdempotencyRepo        ports.Repo[httpx.IdempotencyRecord]
	IdempotencyTTL         time.Duration
	Enforcer               *enforcer.Enforcer
	AuditRecorder          enforcer.AuditRecorder
	Limiter                *Limiter
	Limits                 LimitsConfig
	Instruments            *telemetry.Instruments
	Logger                 *slog.Logger
	Clock                  ports.Clock
	ServiceName            string
	DefaultMarkupBPS       int
	SettlementTimeout      time.Duration
	DisconnectDrainTimeout time.Duration
	OrgAccess              OrgAccessEvaluator
	OrgAccessLookup        func() OrgAccessEvaluator
	LimitChecker           MeteredLimitChecker
	LimitCheckerLookup     func() MeteredLimitChecker
}

// Handler serves /api/v1/inference/models, /chat/completions, /responses, and
// /embeddings over the generated OpenAPI ServerInterface.
type Handler struct {
	catalog                *Catalog
	ledger                 ports.BalanceLedger
	meter                  ports.UsageMeter
	forwarder              AccountForwarder
	stageStore             modelselect.StagedPromptStore
	idempRepo              ports.Repo[httpx.IdempotencyRecord]
	idempTTL               time.Duration
	idempMu                sync.Mutex
	idempInflight          map[string]struct{}
	enforcer               *enforcer.Enforcer
	auditRecorder          enforcer.AuditRecorder
	limiter                *Limiter
	instruments            *telemetry.Instruments
	logger                 *slog.Logger
	clock                  ports.Clock
	serviceName            string
	defaultMarkupBPS       int
	settlementTimeout      time.Duration
	disconnectDrainTimeout time.Duration
	orgAccess              OrgAccessEvaluator
	orgAccessLookup        func() OrgAccessEvaluator
	limitChecker           MeteredLimitChecker
	limitCheckerLookup     func() MeteredLimitChecker
}

// New constructs a validated inference proxy Handler.
func New(cfg Config) (*Handler, error) {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	svc := strings.TrimSpace(cfg.ServiceName)
	if svc == "" {
		svc = "hugo-cloud-api"
	}

	cat := cfg.Catalog
	if cat == nil {
		priceCat := cfg.PriceCatalog
		if priceCat == nil {
			if pc, ok := cfg.Meter.(ports.PriceCatalog); ok {
				priceCat = pc
			}
		}
		cat = NewCatalog(cfg.DB, cfg.Dialect, priceCat)
	}

	fwd := cfg.Forwarder
	if fwd == nil && cfg.Upstream != nil {
		fwd = directUpstreamForwarder{upstream: cfg.Upstream}
	}

	lim := cfg.Limiter
	if lim == nil {
		lcfg := cfg.Limits
		if lcfg.Clock == nil {
			lcfg.Clock = clk
		}
		lim = NewLimiter(lcfg)
	}

	idempRepo := cfg.IdempotencyRepo
	if idempRepo == nil {
		idempRepo = newMemoryIdempotencyRepo()
	}
	idempTTL := cfg.IdempotencyTTL
	if idempTTL <= 0 {
		idempTTL = httpx.DefaultIdempotencyTTL
	}

	settleTimeout := cfg.SettlementTimeout
	if settleTimeout <= 0 {
		settleTimeout = defaultSettlementTimeout
	}
	drainTimeout := cfg.DisconnectDrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = defaultDisconnectDrain
	}

	return &Handler{
		catalog:                cat,
		ledger:                 cfg.Ledger,
		meter:                  cfg.Meter,
		forwarder:              fwd,
		stageStore:             cfg.StageStore,
		idempRepo:              idempRepo,
		idempTTL:               idempTTL,
		idempInflight:          make(map[string]struct{}),
		enforcer:               cfg.Enforcer,
		auditRecorder:          cfg.AuditRecorder,
		limiter:                lim,
		instruments:            cfg.Instruments,
		logger:                 logger,
		clock:                  clk,
		serviceName:            svc,
		defaultMarkupBPS:       cfg.DefaultMarkupBPS,
		settlementTimeout:      settleTimeout,
		disconnectDrainTimeout: drainTimeout,
		orgAccess:              cfg.OrgAccess,
		orgAccessLookup:        cfg.OrgAccessLookup,
		limitChecker:           cfg.LimitChecker,
		limitCheckerLookup:     cfg.LimitCheckerLookup,
	}, nil
}

func (h *Handler) resolveOrgAccess() OrgAccessEvaluator {
	if h == nil {
		return nil
	}
	if h.orgAccess != nil {
		return h.orgAccess
	}
	if h.orgAccessLookup != nil {
		return h.orgAccessLookup()
	}
	return nil
}

func (h *Handler) resolveLimitChecker() MeteredLimitChecker {
	if h == nil {
		return nil
	}
	if h.limitChecker != nil {
		return h.limitChecker
	}
	if h.limitCheckerLookup != nil {
		return h.limitCheckerLookup()
	}
	return nil
}

// WrapServer wraps base so all four /api/v1/inference/* ServerInterface
// operations dispatch to h while delegating all other operations to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if h == nil {
		return base
	}
	return &serverWrapper{ServerInterface: base, handler: h}
}

type serverWrapper struct {
	gen.ServerInterface
	handler *Handler
}

func (s *serverWrapper) ListInferenceModels(w http.ResponseWriter, r *http.Request, params gen.ListInferenceModelsParams) {
	s.handler.ListInferenceModels(w, r, params)
}

func (s *serverWrapper) CreateChatCompletion(w http.ResponseWriter, r *http.Request, params gen.CreateChatCompletionParams) {
	s.handler.CreateChatCompletion(w, r, params)
}

func (s *serverWrapper) CreateResponse(w http.ResponseWriter, r *http.Request, params gen.CreateResponseParams) {
	s.handler.CreateResponse(w, r, params)
}

func (s *serverWrapper) CreateEmbedding(w http.ResponseWriter, r *http.Request, params gen.CreateEmbeddingParams) {
	s.handler.CreateEmbedding(w, r, params)
}

// WireApp wires the INFER-PROXY handler into hugo-cloud's API process from
// append-only cmd/hugo-cloud/wire.go.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI {
		return
	}

	cfg := Config{
		Logger:      a.Logger,
		Clock:       a.Clock,
		ServiceName: a.Config.ServiceName,
	}
	if a.Telemetry != nil {
		cfg.Instruments = a.Telemetry.Instruments
	}
	if enf, ok := a.Enforcer.(*enforcer.Enforcer); ok {
		cfg.Enforcer = enf
	}

	var billStore *storebilling.Store
	if a.Repos != nil {
		cfg.IdempotencyRepo = a.Repos.Idempotency
		if cfg.Enforcer == nil {
			if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
				if enf, ok := rawEnf.(*enforcer.Enforcer); ok && enf != nil {
					cfg.Enforcer = enf
				}
			}
		}
		if raw, ok := a.Repos.Lookup("billing.store"); ok {
			if st, ok := raw.(*storebilling.Store); ok && st != nil {
				billStore = st
			}
		}
		if raw, ok := a.Repos.Lookup("billing.meter"); ok {
			if m, ok := raw.(ports.UsageMeter); ok && m != nil {
				cfg.Meter = m
			}
		}
		if st, ok := stage.Lookup(a.Repos); ok {
			cfg.StageStore = st
		}
		if raw, ok := a.Repos.Lookup("audit.chain"); ok {
			if chain, ok := raw.(*approvals.AuditChain); ok && chain != nil {
				cfg.AuditRecorder = enforcer.NewAuditChainAdapter(chain)
			}
		}
		if cfg.AuditRecorder == nil {
			if raw, ok := a.Repos.Lookup("authz.refusal_auditor"); ok {
				if aud, ok := raw.(enforcer.AuditRecorder); ok {
					cfg.AuditRecorder = aud
				}
			}
		}
		if raw, ok := a.Repos.Lookup("inference.forwarder"); ok {
			if fwd, ok := raw.(AccountForwarder); ok && fwd != nil {
				cfg.Forwarder = fwd
			}
		}
		if raw, ok := a.Repos.Lookup("inference.upstream"); ok {
			if up, ok := raw.(ports.InferenceUpstream); ok && up != nil {
				cfg.Upstream = up
			}
		}

		if rawCore, ok := a.Repos.Lookup("core.store"); ok {
			if coreSt, ok := rawCore.(*corestore.Store); ok && coreSt != nil && coreSt.DB() != nil {
				cfg.DB = coreSt.DB()
				if coreSt.Dialect() == corestore.DialectSQLite {
					cfg.Dialect = storebilling.DialectSQLite
				} else {
					cfg.Dialect = storebilling.DialectPostgres
				}
				if cfg.AuditRecorder == nil {
					if appStore, err := approvals.OpenGORM(cfg.DB, approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
						cfg.AuditRecorder = enforcer.NewAuditChainAdapter(appStore.AuditChain())
						a.Repos.Register("audit.chain", appStore.AuditChain())
					}
				}
				if billStore == nil {
					if st, err := storebilling.New(cfg.Dialect, cfg.DB, storebilling.WithClock(a.Clock), storebilling.WithLogger(a.Logger)); err == nil {
						billStore = st
						a.Repos.Register("billing.store", billStore)
					}
				}
			}
		}
	}

	if billStore != nil {
		cfg.Ledger = billStore.BalanceLedger()
		if cfg.Meter == nil {
			meterOpts := []meter.Option{
				meter.WithClock(a.Clock),
				meter.WithLogger(a.Logger),
				meter.WithServiceName(a.Config.ServiceName),
			}
			if a.Telemetry != nil && a.Telemetry.Instruments != nil {
				meterOpts = append(meterOpts, meter.WithInstruments(a.Telemetry.Instruments))
			}
			if m, err := meter.New(billStore, meterOpts...); err == nil {
				cfg.Meter = m
				if a.Repos != nil {
					a.Repos.Register("billing.meter", m)
				}
			}
		}
	}

	if cfg.Upstream == nil {
		if client, err := upstream.NewBifrostClient(upstream.Config{
			BaseURL:     a.Config.BifrostURL,
			VKHeader:    a.Config.BifrostVKHeader,
			Secrets:     a.Secrets,
			Clock:       a.Clock,
			Logger:      a.Logger,
			ServiceName: a.Config.ServiceName,
		}); err == nil {
			cfg.Upstream = client
			if a.Repos != nil {
				a.Repos.Register("inference.upstream", client)
			}
		}
	}

	if cfg.Forwarder == nil && cfg.Upstream != nil && billStore != nil && a.Secrets != nil {
		if kw, err := upstream.NewSecretKMSWrapper(a.Secrets, upstream.DefaultKMSKeySecretRef); err == nil {
			if ciph, err := upstream.NewEnvelopeCipher(kw); err == nil {
				if vkm, err := upstream.NewVirtualKeyManager(upstream.VirtualKeyManagerConfig{
					Upstream:    cfg.Upstream,
					Repo:        billStore.VirtualKeys(),
					Cipher:      ciph,
					Clock:       a.Clock,
					Logger:      a.Logger,
					ServiceName: a.Config.ServiceName,
				}); err == nil {
					cfg.Forwarder = vkm
					if a.Repos != nil {
						a.Repos.Register("inference.forwarder", vkm)
					}
				}
			}
		}
	}

	if a.Repos != nil {
		repos := a.Repos
		cfg.OrgAccessLookup = func() OrgAccessEvaluator {
			if raw, ok := repos.Lookup("inferencetiers.store"); ok {
				if eval, ok := raw.(OrgAccessEvaluator); ok && eval != nil {
					return eval
				}
			}
			return nil
		}
		cfg.LimitCheckerLookup = func() MeteredLimitChecker {
			if raw, ok := repos.Lookup("entitlements.service"); ok {
				if lim, ok := raw.(MeteredLimitChecker); ok && lim != nil {
					return lim
				}
			}
			return nil
		}
	}

	h, err := New(cfg)
	if err != nil {
		return
	}
	a.Server = WrapServer(a.Server, h)
}

// ListInferenceModels implements GET /api/v1/inference/models.
func (h *Handler) ListInferenceModels(w http.ResponseWriter, r *http.Request, params gen.ListInferenceModelsParams) {
	ctx, principal, ok := h.authorize(w, r, "listInferenceModels")
	if !ok {
		return
	}

	limRes := h.checkRateLimit(w, r, ctx, principal, "listInferenceModels")
	if !limRes.Allowed {
		return
	}

	cursor := ""
	if params.Cursor != nil {
		cursor = strings.TrimSpace(*params.Cursor)
	}
	limit := defaultCatalogLimit
	if params.Limit != nil {
		limit = *params.Limit
	}
	if limit < 1 || limit > maxCatalogLimit {
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/limit",
			Message: fmt.Sprintf("limit must be between 1 and %d", maxCatalogLimit),
		})
		return
	}

	var keepFn func(modelID, upstreamModel string, aliases []string) bool
	if orgEval := h.resolveOrgAccess(); orgEval != nil && strings.TrimSpace(principal.AccountID) != "" {
		if builder, ok := orgEval.(interface {
			BuildOrgCloudModelFilter(ctx context.Context, accountID string) (func(modelID, upstreamModel string, aliases []string) bool, error)
		}); ok {
			var filterErr error
			keepFn, filterErr = builder.BuildOrgCloudModelFilter(ctx, principal.AccountID)
			if filterErr != nil {
				h.logEvent(ctx, slog.LevelError, principal.AccountID, "", "", "", "", "", "org_policy_error", 0)
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate organization inference policy"))
				return
			}
		} else {
			var evalFatal error
			keepFn = func(modelID, _ string, aliases []string) bool {
				if evalFatal != nil {
					return false
				}
				evalErr := orgEval.EvaluateOrgInferenceAccess(ctx, principal.AccountID, modelID, aliases)
				if evalErr == nil {
					return true
				}
				if errors.Is(evalErr, inferencetiers.ErrTeamTokenDisabled) ||
					errors.Is(evalErr, inferencetiers.ErrTeamByokDisabled) ||
					errors.Is(evalErr, inferencetiers.ErrAccountBlocked) ||
					errors.Is(evalErr, inferencetiers.ErrPlanCloudInferenceDisabled) ||
					errors.Is(evalErr, inferencetiers.ErrOrgCloudInferenceDisabled) ||
					errors.Is(evalErr, inferencetiers.ErrModelNotEnabledInBifrost) ||
					errors.Is(evalErr, inferencetiers.ErrModelNotEnabledInPlan) ||
					errors.Is(evalErr, inferencetiers.ErrModelNotEnabledByOrgAdmin) ||
					errors.Is(evalErr, inferencetiers.ErrOrgRequired) {
					return false
				}
				evalFatal = evalErr
				return false
			}
			items, nextCursor, err := h.catalog.ListFiltered(ctx, cursor, limit, h.clock.Now().UTC(), keepFn)
			if evalFatal != nil {
				h.logEvent(ctx, slog.LevelError, principal.AccountID, "", "", "", "", "", "org_policy_error", 0)
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate organization inference policy"))
				return
			}
			if err != nil {
				h.logEvent(ctx, slog.LevelWarn, principal.AccountID, "", "", "", "", "", "catalog_error", 0)
				httpx.FromError(w, r, err)
				return
			}
			h.writeListModelsResponse(w, r, principal.AccountID, limRes.Remaining, items, nextCursor)
			return
		}
	}

	items, nextCursor, err := h.catalog.ListFiltered(ctx, cursor, limit, h.clock.Now().UTC(), keepFn)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, principal.AccountID, "", "", "", "", "", "catalog_error", 0)
		httpx.FromError(w, r, err)
		return
	}

	h.writeListModelsResponse(w, r, principal.AccountID, limRes.Remaining, items, nextCursor)
}

func (h *Handler) writeListModelsResponse(w http.ResponseWriter, r *http.Request, accountID string, remaining int, items []gen.InferenceModel, nextCursor string) {
	ctx := r.Context()
	h.logEvent(ctx, slog.LevelInfo, accountID, "", "", "", "", "", "ok", 0)
	ver := buildinfo.FullVersion()
	rem := remaining
	w.Header().Set(buildinfo.HeaderCommit, buildinfo.ShortHash())
	if nextCursor != "" {
		httpx.WriteNextLink(w, r, nextCursor)
	}
	resp := gen.ListInferenceModels200JSONResponse{
		Headers: gen.ListInferenceModels200ResponseHeaders{
			XHugoVersion:        &ver,
			XRateLimitRemaining: &rem,
		},
	}
	resp.Body.Items = items
	if nextCursor != "" {
		nc := nextCursor
		resp.Body.NextCursor = &nc
	}
	_ = resp.VisitListInferenceModelsResponse(w)
}

// CreateChatCompletion implements POST /api/v1/inference/chat/completions.
func (h *Handler) CreateChatCompletion(w http.ResponseWriter, r *http.Request, params gen.CreateChatCompletionParams) {
	h.proxyEndpoint(w, r, endpointSpec{
		op:           "createChatCompletion",
		upstreamPath: "/v1/chat/completions",
		kind:         ports.UsageKindLLM,
		allowStream:  true,
		headers:      extractChatParams(params, r),
	})
}

// CreateResponse implements POST /api/v1/inference/responses.
func (h *Handler) CreateResponse(w http.ResponseWriter, r *http.Request, params gen.CreateResponseParams) {
	h.proxyEndpoint(w, r, endpointSpec{
		op:           "createResponse",
		upstreamPath: "/v1/responses",
		kind:         ports.UsageKindLLM,
		allowStream:  true,
		headers:      extractResponseParams(params, r),
	})
}

// CreateEmbedding implements POST /api/v1/inference/embeddings.
func (h *Handler) CreateEmbedding(w http.ResponseWriter, r *http.Request, params gen.CreateEmbeddingParams) {
	h.proxyEndpoint(w, r, endpointSpec{
		op:           "createEmbedding",
		upstreamPath: "/v1/embeddings",
		kind:         ports.UsageKindEmbedding,
		allowStream:  false,
		headers:      extractEmbeddingParams(params, r),
	})
}

type attributionHeaders struct {
	idempotencyKey string
	callKind       ports.CallKind
	runID          string
	rootRunID      string
	botID          string
	conversationID string
	selectionID    string
}

type endpointSpec struct {
	op           string
	upstreamPath string
	kind         ports.UsageKind
	allowStream  bool
	headers      attributionHeaders
}

func (h *Handler) proxyEndpoint(w http.ResponseWriter, r *http.Request, spec endpointSpec) {
	start := h.clock.Now()

	ctx, principal, ok := h.authorize(w, r, spec.op)
	if !ok {
		return
	}
	acctID := principal.AccountID
	acctCtx := ports.WithAccount(ctx, acctID)

	// Step 1: Strict platform_managed vs tenant_byok separation (CR-012/CR-014).
	if field, msg, rejected := checkBYOKHeaders(r); rejected {
		h.logEvent(acctCtx, slog.LevelInfo, acctID, spec.headers.botID, spec.headers.runID, spec.headers.selectionID, "", "", "byok_rejected", 0)
		httpx.FromError(w, r, &httpx.FieldError{Field: field, Message: msg})
		return
	}

	// Step 2: Parse request JSON payload with bounded body read.
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxRequestPayloadBytes+1))
	if err != nil {
		httpx.ErrorContext(w, acctCtx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unable to read request body"))
		return
	}
	if int64(len(rawBody)) > maxRequestPayloadBytes {
		httpx.ErrorContext(w, acctCtx, http.StatusRequestEntityTooLarge, httpx.CodeInvalidRequest, errors.New("request body exceeds maximum size"))
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(rawBody, &payload); err != nil || payload == nil {
		httpx.ErrorContext(w, acctCtx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must be a JSON object"))
		return
	}

	// Reject explicit cross-tenant account_id inside payload -> 404.
	if bodyAcct := stringField(payload, "account_id"); bodyAcct != "" {
		if bodyAcct != acctID && (principal.AccountSlug == "" || bodyAcct != principal.AccountSlug) {
			enforcer.RejectCrossTenant(w, r, principal, authzObjInference, authzActUse, h.auditRecorder, h.enforcer, h.logger)
			return
		}
	}

	// Reject tenant BYOK fields or non-platform billing modes inside payload.
	if field, msg, rejected := checkBYOKBody(payload); rejected {
		h.logEvent(acctCtx, slog.LevelInfo, acctID, spec.headers.botID, spec.headers.runID, spec.headers.selectionID, "", "", "byok_rejected", 0)
		httpx.FromError(w, r, &httpx.FieldError{Field: field, Message: msg})
		return
	}

	// Step 3: Validate optional Idempotency-Key and enforce request-level
	// deduplication/replay/conflict BEFORE staged consume, rate-limit, reserve,
	// or upstream Bifrost forwarding so a reused key can never trigger free
	// upstream inference.
	var (
		idempKey      string
		idempRecordID string
		idempPath     string
		idempHash     string
	)
	rawIdempHeader := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawIdempHeader == "" {
		rawIdempHeader = spec.headers.idempotencyKey
	}
	if rawIdempHeader != "" {
		validKey, okKey := validateIdempotencyKeyHeader(rawIdempHeader)
		if !okKey {
			httpx.ErrorContext(
				w,
				acctCtx,
				http.StatusBadRequest,
				httpx.CodeInvalidRequest,
				httpx.Problem{
					Status:  http.StatusBadRequest,
					Code:    httpx.CodeInvalidRequest,
					Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
					Pointer: "/header/Idempotency-Key",
				},
			)
			return
		}
		idempKey = validKey
		idempPath = canonicalRequestPath(r.URL)
		idempHash = httpx.HashRequest(r.Method, idempPath, rawBody)
		idempRecordID = idempotencyRecordKey(acctID, principal, idempKey)

		releaseInflight, proceed := h.beginIdempotency(w, r, acctCtx, acctID, idempRecordID, r.Method, idempPath, idempHash)
		if !proceed {
			return
		}
		defer releaseInflight()
	}

	// Step 4: Pre-validate all attribution ULID headers and JSON body fields
	// BEFORE rate-limiting, staged consume, credit reserve, or Bifrost call so
	// malformed/overlong IDs never fail Postgres char(26) settlement post-call.
	if fieldErr := validateAttributionULIDs(r, spec.headers, payload); fieldErr != nil {
		httpx.FromError(w, r, fieldErr)
		return
	}

	// Merge optional attribution fields from payload when headers omit them.
	attr := mergeBodyAttribution(spec.headers, payload)
	attr.idempotencyKey = idempKey

	// Step 5: Pre-validate all non-staged request parameters BEFORE rate
	// limiting or destructively consuming a single-use staged selection_id.
	isStream, streamErr := parseStreamField(payload, spec.allowStream)
	if streamErr != nil {
		httpx.FromError(w, r, streamErr)
		return
	}

	requestedModel := stringField(payload, "model")
	if requestedModel != "" && inferencetiers.IsBYOKModelRef(requestedModel) {
		h.logEvent(acctCtx, slog.LevelInfo, acctID, attr.botID, attr.runID, attr.selectionID, requestedModel, "", "byok_rejected", 0)
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/model",
			Message: ErrBYOKNotAllowed.Error(),
		})
		return
	}

	needsStagedConsume := spec.kind == ports.UsageKindLLM && attr.selectionID != "" && !hasInlinePrompt(spec.op, payload)
	if needsStagedConsume {
		if h.stageStore == nil {
			httpx.ErrorContext(w, acctCtx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("staged prompt store is not configured"))
			return
		}
		if strings.TrimSpace(attr.conversationID) == "" {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/conversation_id",
				Message: "conversation_id or X-Hugo-Conversation header is required when consuming a staged selection_id",
			})
			return
		}
	} else {
		if requestedModel == "" {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/model", Message: "model is required"})
			return
		}
		if errField := validateEndpointPayload(spec, payload); errField != nil {
			httpx.FromError(w, r, errField)
			return
		}
	}

	// Step 6: Per-account and per-key rate limiting BEFORE destructive staged
	// prompt consumption so 429 responses never burn single-use selection_ids.
	limRes := h.checkRateLimit(w, r, acctCtx, principal, spec.op)
	if !limRes.Allowed {
		return
	}

	// Step 7: Optional F22 {selection_id} staged prompt resolution (CR-010).
	if needsStagedConsume {
		if !h.consumeStagedPrompt(w, r, acctCtx, principal, spec.op, &attr, payload) {
			return
		}
		if field, msg, rejected := checkBYOKBody(payload); rejected {
			h.logEvent(acctCtx, slog.LevelInfo, acctID, attr.botID, attr.runID, attr.selectionID, "", "", "byok_rejected", 0)
			httpx.FromError(w, r, &httpx.FieldError{Field: field, Message: msg})
			return
		}
		requestedModel = stringField(payload, "model")
		if requestedModel == "" {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/model", Message: "model is required"})
			return
		}
		if inferencetiers.IsBYOKModelRef(requestedModel) {
			h.logEvent(acctCtx, slog.LevelInfo, acctID, attr.botID, attr.runID, attr.selectionID, requestedModel, "", "byok_rejected", 0)
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/model",
				Message: ErrBYOKNotAllowed.Error(),
			})
			return
		}
		if errField := validateEndpointPayload(spec, payload); errField != nil {
			httpx.FromError(w, r, errField)
			return
		}
		// Re-evaluate stream from the merged payload so staged prompts with
		// "stream": true still enforce include_usage=true, streaming drain
		// cancellation, ports.InferenceRequest.Stream=true, and streaming
		// idempotency semantics.
		isStream, streamErr = parseStreamField(payload, spec.allowStream)
		if streamErr != nil {
			httpx.FromError(w, r, streamErr)
			return
		}
	}

	// Step 8: Resolve requested logical/pinned model from active price_list catalog.
	resolved, err := h.catalog.Resolve(acctCtx, requestedModel, h.clock.Now().UTC())
	if err != nil {
		if errors.Is(err, ErrBYOKNotAllowed) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/model", Message: err.Error()})
			return
		}
		if errors.Is(err, ports.ErrNotFound) {
			h.logEvent(acctCtx, slog.LevelInfo, acctID, attr.botID, attr.runID, attr.selectionID, requestedModel, "", "model_not_found", 0)
			httpx.ErrorContext(w, acctCtx, http.StatusNotFound, httpx.CodeNotFound, errors.New("model not found or disabled"))
			return
		}
		httpx.FromError(w, r, err)
		return
	}

	// Step 8b: Enforce CR-031 Tier 2 Team/Org Token availability and Org Admin enabled-models allowlist.
	// When attr.selectionID is populated, internal/inference/selector already emitted
	// hugo.model.selections with the authoritative selection_mode; only emit here for
	// direct un-routed proxy requests so selections are never double-counted or mislabeled.
	selectionMode := ""
	if strings.TrimSpace(attr.selectionID) == "" {
		selectionMode = "direct"
	}
	if orgEval := h.resolveOrgAccess(); orgEval != nil {
		var aliases []string
		if resolved.CatalogModel.Aliases != nil {
			aliases = *resolved.CatalogModel.Aliases
		}
		if evalErr := orgEval.EvaluateOrgInferenceAccess(acctCtx, acctID, resolved.LogicalModel, aliases); evalErr != nil {
			switch {
			case errors.Is(evalErr, inferencetiers.ErrAccountBlocked):
				h.logEvent(acctCtx, slog.LevelInfo, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, resolved.Provider, "account_blocked", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusForbidden, httpx.CodeAccountBlocked, inferencetiers.ErrAccountBlocked)
			case errors.Is(evalErr, inferencetiers.ErrPlanCloudInferenceDisabled):
				h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, resolved.Provider, "plan_cloud_inference_disabled", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusForbidden, "plan_cloud_inference_disabled", inferencetiers.ErrPlanCloudInferenceDisabled)
			case errors.Is(evalErr, inferencetiers.ErrOrgCloudInferenceDisabled):
				h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, resolved.Provider, "org_cloud_inference_disabled", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusForbidden, "org_cloud_inference_disabled", inferencetiers.ErrOrgCloudInferenceDisabled)
			case errors.Is(evalErr, inferencetiers.ErrModelNotEnabledInBifrost):
				h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, resolved.Provider, "bifrost_model_disabled", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusForbidden, "model_not_enabled_in_bifrost", inferencetiers.ErrModelNotEnabledInBifrost)
			case errors.Is(evalErr, inferencetiers.ErrModelNotEnabledInPlan):
				h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, resolved.Provider, "plan_model_denied", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusForbidden, "model_not_enabled_in_plan", inferencetiers.ErrModelNotEnabledInPlan)
			case errors.Is(evalErr, inferencetiers.ErrTeamTokenDisabled):
				h.recordModelSelection(acctCtx, selectionMode, resolved.Provider, resolved.LogicalModel, "policy_denied")
				h.recordModelFallback(acctCtx, resolved.Provider, resolved.LogicalModel, "policy_block")
				h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, resolved.Provider, "org_model_denied", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusForbidden, "team_token_disabled", inferencetiers.ErrTeamTokenDisabled)
			case errors.Is(evalErr, inferencetiers.ErrOrgRequired):
				h.recordModelSelection(acctCtx, selectionMode, resolved.Provider, resolved.LogicalModel, "policy_denied")
				h.recordModelFallback(acctCtx, resolved.Provider, resolved.LogicalModel, "policy_block")
				h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, resolved.Provider, "org_model_denied", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusForbidden, "team_inference_org_required", inferencetiers.ErrOrgRequired)
			case errors.Is(evalErr, inferencetiers.ErrModelNotEnabledByOrgAdmin):
				h.recordModelSelection(acctCtx, selectionMode, resolved.Provider, resolved.LogicalModel, "policy_denied")
				h.recordModelFallback(acctCtx, resolved.Provider, resolved.LogicalModel, "policy_block")
				h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, resolved.Provider, "org_model_denied", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusForbidden, "model_not_enabled_by_org_admin", inferencetiers.ErrModelNotEnabledByOrgAdmin)
			case errors.Is(evalErr, inferencetiers.ErrTeamByokDisabled):
				h.recordModelSelection(acctCtx, selectionMode, resolved.Provider, resolved.LogicalModel, "policy_denied")
				h.recordModelFallback(acctCtx, resolved.Provider, resolved.LogicalModel, "policy_block")
				h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, resolved.Provider, "org_model_denied", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusForbidden, "team_byok_disabled", inferencetiers.ErrTeamByokDisabled)
			default:
				h.recordModelSelection(acctCtx, selectionMode, resolved.Provider, resolved.LogicalModel, "error")
				h.recordRuntimeError(acctCtx, "proxy", "internal")
				h.logEvent(acctCtx, slog.LevelError, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, resolved.Provider, "org_policy_error", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate organization inference policy"))
			}
			return
		}
	}

	// Prepare clean OpenAI-compatible outbound payload for Bifrost.
	outboundPayload := prepareOutboundPayload(payload, resolved, spec, isStream)
	outboundBytes, err := json.Marshal(outboundPayload)
	if err != nil {
		h.recordRuntimeError(acctCtx, "proxy", "internal")
		httpx.ErrorContext(w, acctCtx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to encode inference request"))
		return
	}

	// Step 7: Compute conservative reservation estimate and verify monthly budget + prepaid credit.
	reserveMicros := h.estimateReservationMicros(resolved, spec.kind, len(outboundBytes), payload)

	if h.meter != nil {
		if _, err := h.meter.CheckBudget(acctCtx, attr.botID, reserveMicros, ports.HostedByHugoCloud); err != nil {
			if errors.Is(err, ports.ErrBudgetExceeded) {
				h.recordModelFallback(acctCtx, resolved.Provider, resolved.LogicalModel, "policy_block")
				h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, "", "budget_exceeded", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusPaymentRequired, "budget_exceeded", errors.New("monthly usage budget exceeded"))
				return
			}
			h.recordRuntimeError(acctCtx, "proxy", "internal")
			httpx.FromError(w, r, err)
			return
		}
		callerUID := principalCallerUserID(principal)
		if pub, ok := h.meter.(perUserBudgetChecker); ok && callerUID != "" {
			if _, pubErr := pub.CheckPerUserBudget(acctCtx, callerUID, reserveMicros, ports.HostedByHugoCloud); pubErr != nil {
				if errors.Is(pubErr, meter.ErrPerUserBudgetExceeded) {
					h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, "", "per_user_budget_exceeded", 0)
					httpx.ErrorContext(w, acctCtx, http.StatusPaymentRequired, "per_user_budget_exceeded", errors.New("per-user hard budget exceeded"))
					return
				}
				httpx.FromError(w, r, pubErr)
				return
			}
		}
		if lim := h.resolveLimitChecker(); lim != nil {
			reserveCents := (reserveMicros + 9999) / 10000
			if limErr := lim.CheckProxyMeteredLimits(acctCtx, acctID, callerUID, 0, reserveCents); limErr != nil {
				h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, "", "plan_limit_exceeded", 0)
				httpx.ErrorContext(w, acctCtx, http.StatusPaymentRequired, "plan_limit_exceeded", limErr)
				return
			}
		}
	}

	if h.ledger == nil || h.forwarder == nil {
		httpx.ErrorContext(w, acctCtx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("inference proxy dependencies are not configured"))
		return
	}

	if err := h.ledger.Reserve(acctCtx, reserveMicros); err != nil {
		if errors.Is(err, ports.ErrInsufficientBalance) {
			h.recordQuotaCheck(acctCtx, "org_budget", "hard_stop")
			h.recordModelFallback(acctCtx, resolved.Provider, resolved.LogicalModel, "policy_block")
			h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, "", "insufficient_credit", 0)
			httpx.ErrorContext(w, acctCtx, http.StatusPaymentRequired, "insufficient_credit", errors.New("insufficient credit balance"))
			return
		}
		h.recordRuntimeError(acctCtx, "db", "internal")
		httpx.FromError(w, r, err)
		return
	}

	// Step 8: Forward to Bifrost using account's virtual key.
	// Use a dedicated upstream context decoupled from client cancellation when
	// streaming so an abrupt mid-stream client disconnect still lets us drain
	// the upstream final usage chunk within disconnectDrainTimeout and settle
	// accurately (AC-3).
	upCtx, cancelUp := context.WithCancel(context.WithoutCancel(acctCtx))
	defer cancelUp()

	var clientWatchStop chan struct{}
	if !isStream {
		// For non-streaming calls, propagate client cancel directly to upstream.
		clientWatchStop = make(chan struct{})
		go func() {
			select {
			case <-r.Context().Done():
				cancelUp()
			case <-clientWatchStop:
			}
		}()
	}

	upReq := ports.InferenceRequest{
		AccountID: acctID,
		Method:    http.MethodPost,
		Path:      spec.upstreamPath,
		Model:     resolved.UpstreamModel,
		Stream:    isStream,
		Headers:   buildForwardHeaders(r, attr),
		Body:      outboundBytes,
	}

	upResp, err := h.forwarder.DoForAccount(upCtx, upReq)
	if clientWatchStop != nil {
		close(clientWatchStop)
	}
	if err != nil {
		h.releaseReservation(acctCtx, reserveMicros)
		latencyMS := int(h.clock.Now().Sub(start).Milliseconds())
		if latencyMS < 0 {
			latencyMS = 0
		}
		if errors.Is(err, ports.ErrUpstreamUnavailable) {
			h.recordModelSelection(acctCtx, selectionMode, resolved.Provider, resolved.LogicalModel, "error")
			h.recordModelFallback(acctCtx, resolved.Provider, resolved.LogicalModel, "unavailable")
			h.recordLLMInferenceDuration(acctCtx, resolved.Provider, resolved.LogicalModel, isStream, "error", float64(latencyMS))
			h.recordRuntimeError(acctCtx, "upstream", "unavailable")
			h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, "", "upstream_unavailable", latencyMS)
			httpx.ErrorContext(w, acctCtx, http.StatusBadGateway, "upstream_unavailable", errors.New("inference upstream unavailable"))
			return
		}
		if r.Context().Err() != nil {
			h.recordModelSelection(acctCtx, selectionMode, resolved.Provider, resolved.LogicalModel, "error")
			h.recordLLMInferenceDuration(acctCtx, resolved.Provider, resolved.LogicalModel, isStream, "cancelled", float64(latencyMS))
			h.logEvent(acctCtx, slog.LevelInfo, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, "", "cancelled", latencyMS)
			return
		}
		fbReason, llmOutcome, errKind := "upstream_5xx", "error", "internal"
		if errors.Is(err, context.DeadlineExceeded) {
			fbReason, llmOutcome, errKind = "timeout", "timeout", "timeout"
		}
		h.recordModelSelection(acctCtx, selectionMode, resolved.Provider, resolved.LogicalModel, "error")
		h.recordModelFallback(acctCtx, resolved.Provider, resolved.LogicalModel, fbReason)
		h.recordLLMInferenceDuration(acctCtx, resolved.Provider, resolved.LogicalModel, isStream, llmOutcome, float64(latencyMS))
		h.recordRuntimeError(acctCtx, "upstream", errKind)
		h.logEvent(acctCtx, slog.LevelError, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, "", "upstream_error", latencyMS)
		httpx.FromError(w, r, err)
		return
	}
	if upResp.Body != nil {
		defer func() { _ = upResp.Body.Close() }()
	}

	// Step 9: Map upstream 4xx/5xx errors cleanly and release full reservation.
	if upResp.StatusCode >= 400 {
		h.releaseReservation(acctCtx, reserveMicros)
		if upResp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(upResp.Body, maxErrorResponseBytes))
		}
		latencyMS := int(h.clock.Now().Sub(start).Milliseconds())
		if latencyMS < 0 {
			latencyMS = 0
		}
		fbReason, llmOutcome, errKind := "upstream_5xx", "error", "internal"
		switch {
		case upResp.StatusCode == http.StatusTooManyRequests:
			fbReason, llmOutcome, errKind = "rate_limit", "rate_limited", "rate_limit"
		case upResp.StatusCode == http.StatusGatewayTimeout || upResp.StatusCode == http.StatusRequestTimeout:
			fbReason, llmOutcome, errKind = "timeout", "timeout", "timeout"
		case upResp.StatusCode == http.StatusForbidden:
			fbReason, llmOutcome, errKind = "policy_block", "error", "internal"
		case upResp.StatusCode == http.StatusServiceUnavailable || upResp.StatusCode == http.StatusBadGateway:
			fbReason, llmOutcome, errKind = "unavailable", "error", "unavailable"
		}
		h.recordModelSelection(acctCtx, selectionMode, resolved.Provider, resolved.LogicalModel, "error")
		h.recordModelFallback(acctCtx, resolved.Provider, resolved.LogicalModel, fbReason)
		h.recordLLMInferenceDuration(acctCtx, resolved.Provider, resolved.LogicalModel, isStream, llmOutcome, float64(latencyMS))
		if upResp.StatusCode >= 500 || upResp.StatusCode == http.StatusTooManyRequests {
			h.recordRuntimeError(acctCtx, "upstream", errKind)
		}
		h.logEvent(acctCtx, slog.LevelWarn, acctID, attr.botID, attr.runID, attr.selectionID, resolved.LogicalModel, upResp.UpstreamRequestID, "upstream_http_error", latencyMS)
		writeUpstreamError(w, acctCtx, upResp)
		return
	}

	// Step 10: Forward response (SSE streaming or JSON) + capture usage + settle.
	upContentType := ""
	if upResp.Headers != nil {
		upContentType = upResp.Headers.Get("Content-Type")
	}
	isSSE := isStream || strings.Contains(strings.ToLower(upContentType), "text/event-stream")
	var (
		captured           capturedUsage
		clientDisconnected bool
		ttftMS             float64 = -1
	)

	if isSSE {
		if idempRecordID != "" {
			h.storeIdempotencyRecord(acctCtx, httpx.IdempotencyRecord{
				ID:          idempRecordID,
				AccountID:   acctID,
				Key:         idempKey,
				Method:      r.Method,
				Path:        idempPath,
				RequestHash: idempHash,
				StatusCode:  http.StatusOK,
				Headers:     map[string][]string{headerIdempotencyMode: {"stream"}},
			})
		}
		captured, clientDisconnected, ttftMS = h.streamSSE(w, r, cancelUp, upResp, limRes.Remaining, start)
	} else {
		var (
			statusCode  int
			respHeaders map[string][]string
			respBody    []byte
		)
		captured, statusCode, respHeaders, respBody = h.forwardJSON(w, upResp, limRes.Remaining)
		ttftMS = float64(h.clock.Now().Sub(start).Microseconds()) / 1000.0
		if ttftMS < 0 {
			ttftMS = 0
		}
		if idempRecordID != "" && isCacheableIdempotencyStatus(statusCode) {
			h.storeIdempotencyRecord(acctCtx, httpx.IdempotencyRecord{
				ID:          idempRecordID,
				AccountID:   acctID,
				Key:         idempKey,
				Method:      r.Method,
				Path:        idempPath,
				RequestHash: idempHash,
				StatusCode:  statusCode,
				Headers:     respHeaders,
				Body:        respBody,
			})
		}
	}

	if captured.upstreamID == "" {
		captured.upstreamID = strings.TrimSpace(upResp.UpstreamRequestID)
	}
	if captured.upstreamID == "" {
		captured.upstreamID = "inf_" + storebilling.NewULID(h.clock.Now().UTC())
	}

	// Merge any non-streaming usage already peeked by BifrostClient.
	if !captured.hasUsage && upResp.Usage != nil && (upResp.Usage.InputTokens > 0 || upResp.Usage.OutputTokens > 0 || upResp.Usage.TotalTokens > 0) {
		captured.tokens.InputTokens = int64(upResp.Usage.InputTokens)
		captured.tokens.OutputTokens = int64(upResp.Usage.OutputTokens)
		captured.tokens.TotalTokens = int64(upResp.Usage.TotalTokens)
		captured.hasUsage = true
	}

	if spec.kind == ports.UsageKindEmbedding && captured.tokens.EmbeddingTokens == 0 {
		if captured.tokens.InputTokens > 0 {
			captured.tokens.EmbeddingTokens = captured.tokens.InputTokens
		} else if captured.tokens.TotalTokens > 0 {
			captured.tokens.EmbeddingTokens = captured.tokens.TotalTokens
		}
	}

	outcome := ports.UsageOutcomeOK
	if clientDisconnected {
		outcome = ports.UsageOutcomeCancelled
	}
	latencyMS := int(h.clock.Now().Sub(start).Milliseconds())
	if latencyMS < 0 {
		latencyMS = 0
	}

	h.settleAndRecordTelemetry(
		acctCtx,
		principal,
		resolved,
		spec,
		attr,
		reserveMicros,
		captured,
		outcome,
		latencyMS,
		isSSE,
		ttftMS,
		selectionMode,
	)
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, op string) (context.Context, enforcer.Principal, bool) {
	ctx := r.Context()
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	if !hasPrincipal || strings.TrimSpace(principal.AccountID) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return ctx, enforcer.Principal{}, false
	}

	// Fail closed on cross-tenant account selector mismatch -> 404.
	if target := strings.TrimSpace(r.Header.Get(enforcer.HeaderTargetAccount)); target != "" {
		if target != principal.AccountID && (principal.AccountSlug == "" || target != principal.AccountSlug) {
			enforcer.RejectCrossTenant(w, r, principal, authzObjInference, authzActUse, h.auditRecorder, h.enforcer, h.logger)
			return ctx, enforcer.Principal{}, false
		}
	}
	for _, qk := range []string{"account_id", "account"} {
		if target := strings.TrimSpace(r.URL.Query().Get(qk)); target != "" {
			if target != principal.AccountID && (principal.AccountSlug == "" || target != principal.AccountSlug) {
				enforcer.RejectCrossTenant(w, r, principal, authzObjInference, authzActUse, h.auditRecorder, h.enforcer, h.logger)
				return ctx, enforcer.Principal{}, false
			}
		}
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)
	if h.enforcer != nil {
		allowed, err := h.enforcer.Enforce(acctCtx, principal.Subject, principal.Domain(), authzObjInference, authzActUse)
		if err != nil {
			h.logEvent(acctCtx, slog.LevelError, principal.AccountID, "", "", "", "", "", "authz_error", 0)
			httpx.FromError(w, r, err)
			return acctCtx, principal, false
		}
		if !allowed {
			h.logEvent(acctCtx, slog.LevelWarn, principal.AccountID, "", "", "", "", "", "forbidden", 0)
			httpx.ErrorContext(w, acctCtx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return acctCtx, principal, false
		}
	}

	_ = op
	return acctCtx, principal, true
}

func (h *Handler) checkRateLimit(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	principal enforcer.Principal,
	op string,
) LimitResult {
	keyID := ""
	if strings.EqualFold(principal.AuthMethod, "api_key") || strings.HasPrefix(principal.Subject, "key:") {
		keyID = principal.Subject
	}
	res := h.limiter.Allow(principal.AccountID, keyID)
	w.Header().Set(headerRateRemaining, strconv.Itoa(res.Remaining))
	if !res.Allowed {
		h.recordQuotaCheck(ctx, "rate_limit", "hard_stop")
		h.recordModelFallback(ctx, "hugo", "rate_limited", "rate_limit")
		retrySecs := int(math.Ceil(res.RetryAfter.Seconds()))
		if retrySecs < 1 {
			retrySecs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retrySecs))
		h.logEvent(ctx, slog.LevelWarn, principal.AccountID, "", "", "", "", "", "rate_limited_"+res.Scope, 0)
		httpx.ErrorContext(w, ctx, http.StatusTooManyRequests, httpx.CodeRateLimited, errors.New("inference rate limit exceeded"))
		_ = r
		_ = op
	} else {
		h.recordQuotaCheck(ctx, "rate_limit", "allow")
	}
	return res
}

func (h *Handler) consumeStagedPrompt(
	w http.ResponseWriter,
	r *http.Request,
	acctCtx context.Context,
	principal enforcer.Principal,
	op string,
	attr *attributionHeaders,
	payload map[string]any,
) bool {
	if h.stageStore == nil {
		httpx.ErrorContext(w, acctCtx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("staged prompt store is not configured"))
		return false
	}
	if strings.TrimSpace(attr.conversationID) == "" {
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/conversation_id",
			Message: "conversation_id or X-Hugo-Conversation header is required when consuming a staged selection_id",
		})
		return false
	}
	actor := strings.TrimSpace(principal.UserID)
	if actor == "" {
		actor = strings.TrimSpace(principal.Subject)
	}
	staged, err := h.stageStore.Consume(acctCtx, modelselect.StageConsumeRequest{
		SelectionID:    attr.selectionID,
		ConversationID: attr.conversationID,
		ActorUserID:    actor,
	})
	if err != nil {
		switch {
		case errors.Is(err, modelselect.ErrStageExpired):
			h.logEvent(acctCtx, slog.LevelWarn, principal.AccountID, attr.botID, attr.runID, attr.selectionID, "", "", "stage_expired", 0)
			httpx.ErrorContext(w, acctCtx, http.StatusGone, "stage_expired", errors.New("staged prompt expired"))
		case errors.Is(err, modelselect.ErrStageConsumed):
			h.logEvent(acctCtx, slog.LevelWarn, principal.AccountID, attr.botID, attr.runID, attr.selectionID, "", "", "stage_already_consumed", 0)
			httpx.ErrorContext(w, acctCtx, http.StatusGone, "stage_already_consumed", errors.New("staged prompt already consumed"))
		case errors.Is(err, ports.ErrNotFound):
			h.logEvent(acctCtx, slog.LevelWarn, principal.AccountID, attr.botID, attr.runID, attr.selectionID, "", "", "stage_not_found", 0)
			httpx.ErrorContext(w, acctCtx, http.StatusNotFound, httpx.CodeNotFound, errors.New("staged selection not found"))
		default:
			httpx.FromError(w, r, err)
		}
		return false
	}

	if inferencetiers.IsBYOKModelRef(staged.ResolvedTarget) {
		h.logEvent(acctCtx, slog.LevelInfo, principal.AccountID, staged.BotID, attr.runID, staged.SelectionID, staged.ResolvedTarget, "", "byok_rejected", 0)
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/selection_id",
			Message: ErrBYOKNotAllowed.Error(),
		})
		return false
	}

	if stringField(payload, "model") == "" && strings.TrimSpace(staged.ResolvedTarget) != "" {
		payload["model"] = staged.ResolvedTarget
	}
	if _, hasEffort := payload["reasoning_effort"]; !hasEffort && staged.ReasoningEffort != "" && staged.ReasoningEffort != modelselect.ReasoningEffortAuto {
		payload["reasoning_effort"] = string(staged.ReasoningEffort)
	}
	if attr.botID == "" {
		if bid := strings.TrimSpace(staged.BotID); corestore.IsValidULID(bid) {
			attr.botID = bid
		}
	}
	if attr.conversationID == "" {
		if cid := strings.TrimSpace(staged.ConversationID); corestore.IsValidULID(cid) {
			attr.conversationID = cid
		}
	}

	mergeStagedPromptPayload(op, payload, staged.PromptPayload)
	return true
}

func mergeStagedPromptPayload(op string, payload map[string]any, raw []byte) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err == nil && obj != nil {
		stagedText, isPromptStr := obj["text"].(string)
		hasStagedPromptText := isPromptStr && strings.TrimSpace(stagedText) != ""
		for k, v := range obj {
			if k == "text" && hasStagedPromptText {
				// Map staged prompt string to messages/input below instead of
				// copying or deleting any caller-supplied Responses API `text`
				// structured-output/verbosity configuration object.
				continue
			}
			if _, exists := payload[k]; !exists {
				payload[k] = v
			}
		}
		if hasStagedPromptText {
			switch op {
			case "createChatCompletion":
				if _, hasMsgs := payload["messages"]; !hasMsgs {
					payload["messages"] = []any{
						map[string]any{"role": "user", "content": stagedText},
					}
				}
			default:
				if _, hasInput := payload["input"]; !hasInput {
					payload["input"] = stagedText
				}
			}
		}
		return
	}
	var arr []any
	if err := json.Unmarshal(trimmed, &arr); err == nil && len(arr) > 0 {
		if op == "createChatCompletion" {
			payload["messages"] = arr
		} else {
			payload["input"] = arr
		}
		return
	}
	text := string(trimmed)
	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil && strings.TrimSpace(str) != "" {
		text = str
	}
	if op == "createChatCompletion" {
		payload["messages"] = []any{
			map[string]any{"role": "user", "content": text},
		}
	} else {
		payload["input"] = text
	}
}

func hasInlinePrompt(op string, payload map[string]any) bool {
	switch op {
	case "createChatCompletion":
		_, ok := payload["messages"]
		return ok
	case "createResponse":
		_, hasInput := payload["input"]
		_, hasMsgs := payload["messages"]
		return hasInput || hasMsgs
	default:
		_, ok := payload["input"]
		return ok
	}
}

func checkBYOKHeaders(r *http.Request) (field, msg string, rejected bool) {
	for _, h := range forbiddenBYOKHeaders {
		if strings.TrimSpace(r.Header.Get(h)) != "" {
			return "/headers", ErrBYOKNotAllowed.Error(), true
		}
	}
	for _, h := range []string{headerCredentialSource, headerHostedBy, headerBillingMode} {
		v := strings.ToLower(strings.TrimSpace(r.Header.Get(h)))
		if v == "" {
			continue
		}
		switch v {
		case "platform_managed", "hugo_cloud", "cloud":
			// Allowed platform-managed declaration.
		default:
			return "/headers", ErrBYOKNotAllowed.Error(), true
		}
	}
	if plane := strings.ToLower(strings.TrimSpace(r.Header.Get(headerRoutingPlane))); plane != "" && plane != inferencetiers.RoutingPlaneCloudBifrost {
		return "/headers", ErrBYOKNotAllowed.Error(), true
	}
	return "", "", false
}

func checkBYOKBody(payload map[string]any) (field, msg string, rejected bool) {
	for _, k := range forbiddenBYOKBodyFields {
		if v, exists := payload[k]; exists && v != nil {
			if s, ok := v.(string); !ok || strings.TrimSpace(s) != "" {
				return "/" + k, ErrBYOKNotAllowed.Error(), true
			}
		}
	}
	for _, k := range []string{"credential_source", "hosted_by", "billing_mode"} {
		v := strings.ToLower(stringField(payload, k))
		if v == "" {
			continue
		}
		switch v {
		case "platform_managed", "hugo_cloud", "cloud":
			// Allowed.
		default:
			return "/" + k, ErrBYOKNotAllowed.Error(), true
		}
	}
	if plane := strings.ToLower(stringField(payload, "routing_plane")); plane != "" && plane != inferencetiers.RoutingPlaneCloudBifrost {
		return "/routing_plane", ErrBYOKNotAllowed.Error(), true
	}
	return "", "", false
}

func parseStreamField(payload map[string]any, allowStream bool) (bool, *httpx.FieldError) {
	rawStream, ok := payload["stream"]
	if !ok {
		return false, nil
	}
	b, isBool := rawStream.(bool)
	if !isBool {
		return false, &httpx.FieldError{Field: "/stream", Message: "stream must be a boolean"}
	}
	if b && !allowStream {
		return false, &httpx.FieldError{Field: "/stream", Message: "streaming is not supported for embeddings"}
	}
	return b, nil
}

func validateEndpointPayload(spec endpointSpec, payload map[string]any) *httpx.FieldError {
	switch spec.op {
	case "createChatCompletion":
		msgs, ok := payload["messages"].([]any)
		if !ok || len(msgs) == 0 {
			return &httpx.FieldError{Field: "/messages", Message: "messages must be a non-empty array"}
		}
	case "createResponse":
		_, hasInput := payload["input"]
		_, hasMsgs := payload["messages"]
		if !hasInput && !hasMsgs {
			return &httpx.FieldError{Field: "/input", Message: "input is required"}
		}
	case "createEmbedding":
		in, ok := payload["input"]
		if !ok || in == nil {
			return &httpx.FieldError{Field: "/input", Message: "input is required"}
		}
		switch v := in.(type) {
		case string:
			if strings.TrimSpace(v) == "" {
				return &httpx.FieldError{Field: "/input", Message: "input must not be empty"}
			}
		case []any:
			if len(v) == 0 {
				return &httpx.FieldError{Field: "/input", Message: "input array must not be empty"}
			}
		default:
			return &httpx.FieldError{Field: "/input", Message: "input must be a string or non-empty array"}
		}
	}
	return nil
}

func prepareOutboundPayload(
	payload map[string]any,
	resolved ResolvedModel,
	spec endpointSpec,
	isStream bool,
) map[string]any {
	out := make(map[string]any, len(payload)+2)
	for k, v := range payload {
		out[k] = v
	}
	for _, k := range hugoInternalBodyFields {
		delete(out, k)
	}
	out["model"] = resolved.UpstreamModel

	if effort, ok := out["reasoning_effort"].(string); ok {
		if strings.EqualFold(strings.TrimSpace(effort), "auto") || strings.TrimSpace(effort) == "" {
			delete(out, "reasoning_effort")
		}
	}

	if isStream && spec.op == "createChatCompletion" {
		opts, _ := out["stream_options"].(map[string]any)
		cloned := make(map[string]any, len(opts)+1)
		for k, v := range opts {
			cloned[k] = v
		}
		// Always force include_usage=true so callers cannot suppress the final
		// usage SSE chunk and settle a streaming completion at zero cost.
		cloned["include_usage"] = true
		out["stream_options"] = cloned
	}
	return out
}

func (h *Handler) estimateReservationMicros(
	resolved ResolvedModel,
	kind ports.UsageKind,
	requestBytes int,
	payload map[string]any,
) int64 {
	inTokens := int64(requestBytes / 4)
	if inTokens < 1 {
		inTokens = 1
	}

	var outTokens int64
	if kind == ports.UsageKindLLM {
		outTokens = defaultMaxOutputEstimate
		for _, key := range []string{"max_completion_tokens", "max_output_tokens", "max_tokens"} {
			if n := intField(payload, key); n > 0 {
				outTokens = n
				break
			}
		}
		if outTokens > maxOutputEstimateCap {
			outTokens = maxOutputEstimateCap
		}
	}

	rec := ports.UsageRecord{
		Kind:     kind,
		HostedBy: ports.HostedByHugoCloud,
		Provider: resolved.Provider,
		Model:    resolved.LogicalModel,
		SKU:      resolved.LogicalModel,
	}
	if kind == ports.UsageKindEmbedding {
		rec.Tokens = ports.TokenCounts{
			InputTokens:     inTokens,
			EmbeddingTokens: inTokens,
			TotalTokens:     inTokens,
		}
	} else {
		rec.Tokens = ports.TokenCounts{
			InputTokens:         inTokens,
			UncachedInputTokens: inTokens,
			OutputTokens:        outTokens,
			TotalTokens:         inTokens + outTokens,
		}
	}

	priceCopy := resolved.Price
	cost, err := meter.CalculateCost(rec, &priceCopy, h.defaultMarkupBPS)
	if err != nil || cost.BilledCostMicros < minCreditReservationMicro {
		return minCreditReservationMicro
	}
	return cost.BilledCostMicros
}

type capturedUsage struct {
	upstreamID string
	model      string
	tokens     ports.TokenCounts
	hasUsage   bool
}

func (h *Handler) forwardJSON(w http.ResponseWriter, upResp ports.InferenceResponse, rateRemaining int) (capturedUsage, int, map[string][]string, []byte) {
	var body []byte
	if upResp.Body != nil {
		body, _ = io.ReadAll(io.LimitReader(upResp.Body, maxJSONResponseBytes))
	}

	captured := parseUsageFromJSON(body)
	if captured.upstreamID == "" {
		captured.upstreamID = strings.TrimSpace(upResp.UpstreamRequestID)
	}

	ct := ""
	if upResp.Headers != nil {
		ct = strings.TrimSpace(upResp.Headers.Get("Content-Type"))
	}
	if ct == "" {
		ct = "application/json"
	}
	status := upResp.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set(buildinfo.HeaderVersion, buildinfo.FullVersion())
	w.Header().Set(buildinfo.HeaderCommit, buildinfo.ShortHash())
	w.Header().Set(headerRateRemaining, strconv.Itoa(rateRemaining))
	if captured.upstreamID != "" {
		w.Header().Set(headerUpstreamReqID, captured.upstreamID)
	}
	cachedHeaders := map[string][]string{
		"Content-Type": {ct},
	}
	if captured.upstreamID != "" {
		cachedHeaders[headerUpstreamReqID] = []string{captured.upstreamID}
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
	return captured, status, cachedHeaders, slices.Clone(body)
}

// streamSSE forwards Server-Sent Events from upResp.Body to w line-by-line
// with immediate flushing and zero full-response buffering. If the client
// disconnects mid-stream, streamSSE drains the remaining upstream chunks for
// up to h.disconnectDrainTimeout so usage reported at upstream completion is
// captured and settled accurately (AC-3).
func (h *Handler) streamSSE(
	w http.ResponseWriter,
	r *http.Request,
	cancelUp context.CancelFunc,
	upResp ports.InferenceResponse,
	rateRemaining int,
	start time.Time,
) (capturedUsage, bool, float64) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set(buildinfo.HeaderVersion, buildinfo.FullVersion())
	w.Header().Set(buildinfo.HeaderCommit, buildinfo.ShortHash())
	w.Header().Set(headerRateRemaining, strconv.Itoa(rateRemaining))
	if id := strings.TrimSpace(upResp.UpstreamRequestID); id != "" {
		w.Header().Set(headerUpstreamReqID, id)
	}

	status := upResp.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)

	rc := http.NewResponseController(w)
	_ = rc.Flush()

	if upResp.Body == nil {
		return capturedUsage{upstreamID: strings.TrimSpace(upResp.UpstreamRequestID)}, r.Context().Err() != nil, -1
	}

	// Watch client disconnect asynchronously so even a stalled upstream read is
	// bounded by disconnectDrainTimeout once the client drops.
	doneReading := make(chan struct{})
	writeFailedCh := make(chan struct{}, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-r.Context().Done():
		case <-writeFailedCh:
		case <-doneReading:
			return
		}
		timer := time.NewTimer(h.disconnectDrainTimeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancelUp()
		case <-doneReading:
		}
	}()
	defer func() {
		close(doneReading)
		wg.Wait()
	}()

	var (
		captured           capturedUsage
		clientDisconnected bool
		ttftMS             float64 = -1
	)
	captured.upstreamID = strings.TrimSpace(upResp.UpstreamRequestID)

	markClientDisconnected := func() {
		if clientDisconnected {
			return
		}
		clientDisconnected = true
		select {
		case writeFailedCh <- struct{}{}:
		default:
		}
	}

	reader := bufio.NewReaderSize(upResp.Body, 4096)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			if ttftMS < 0 && bytes.HasPrefix(bytes.TrimSpace(line), []byte("data:")) {
				trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(line)), "data:"))
				if trimmed != "" && trimmed != "[DONE]" {
					ttftMS = float64(h.clock.Now().Sub(start).Microseconds()) / 1000.0
					if ttftMS < 0 {
						ttftMS = 0
					}
				}
			}
			captureSSELine(&captured, line)
			if !clientDisconnected && r.Context().Err() != nil {
				markClientDisconnected()
			}
			if !clientDisconnected {
				if _, writeErr := w.Write(line); writeErr != nil {
					markClientDisconnected()
				} else if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
					markClientDisconnected()
				}
			}
		}

		if readErr != nil {
			break
		}
	}

	if r.Context().Err() != nil {
		clientDisconnected = true
	}
	return captured, clientDisconnected, ttftMS
}

func (h *Handler) settleAndRecordTelemetry(
	acctCtx context.Context,
	principal enforcer.Principal,
	resolved ResolvedModel,
	spec endpointSpec,
	attr attributionHeaders,
	reserveMicros int64,
	captured capturedUsage,
	outcome ports.UsageOutcome,
	latencyMS int,
	streaming bool,
	ttftMS float64,
	selectionMode string,
) {
	// Always settle / release with context.WithoutCancel so client cancellation
	// cannot abort ledger accounting or leak a balance reservation (AC-3).
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(acctCtx), h.settlementTimeout)
	defer cancel()

	// Always key usage_ledger by the upstream completion ID so every executed
	// upstream Bifrost call is settled accurately (HTTP-level Idempotency-Key
	// deduplication runs before upstream dispatch).
	idempKey := meter.InferenceIdempotencyKey(captured.upstreamID)

	modelLabel := resolved.LogicalModel
	recordedModel := strings.TrimSpace(captured.model)
	if recordedModel == "" {
		recordedModel = resolved.LogicalModel
	}

	usageRec := ports.UsageRecord{
		AccountID:      principal.AccountID,
		IdempotencyKey: idempKey,
		At:             h.clock.Now().UTC(),
		Kind:           spec.kind,
		CallKind:       attr.callKind,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       resolved.Provider,
		Model:          recordedModel,
		ModelRef:       "cloud:" + resolved.UpstreamModel,
		SKU:            resolved.LogicalModel,
		BotID:          attr.botID,
		UserID:         principalCallerUserID(principal),
		ConversationID: attr.conversationID,
		RunID:          attr.runID,
		RootRunID:      attr.rootRunID,
		SelectionID:    attr.selectionID,
		UpstreamID:     captured.upstreamID,
		Tokens:         captured.tokens,
		LatencyMS:      latencyMS,
		Outcome:        outcome,
	}

	var billedMicros int64
	var settledTokens ports.TokenCounts

	if h.meter != nil {
		ledgerRec, err := h.meter.SettleInference(settleCtx, reserveMicros, usageRec)
		if err != nil {
			// Never leak a credit reservation on unexpected settlement failure.
			h.releaseReservation(acctCtx, reserveMicros)
			h.logEvent(acctCtx, slog.LevelError, principal.AccountID, attr.botID, attr.runID, attr.selectionID, modelLabel, captured.upstreamID, "settle_error", latencyMS)
			return
		}
		if ledgerRec.Duplicate && reserveMicros > 0 {
			// Idempotent replay did not execute settleCreditBalanceTx; release our
			// reservation immediately so reserved_micros never leaks.
			h.releaseReservation(acctCtx, reserveMicros)
		}
		billedMicros = ledgerRec.BilledCostMicros
		settledTokens = ledgerRec.Tokens
	} else {
		h.releaseReservation(acctCtx, reserveMicros)
		settledTokens = meter.NormalizeTokens(captured.tokens, resolved.Provider)
	}

	// Emit INFER-PROXY + CR-038 catalog OTel metrics (OBSERVABILITY.md):
	// strictly zero entity IDs in metric attributes!
	if h.instruments != nil {
		providerLabel := strings.TrimSpace(resolved.Provider)
		if providerLabel == "" {
			providerLabel = "unknown"
		}
		inTokens := settledTokens.InputTokens
		uncachedInTokens := settledTokens.UncachedInputTokens
		if spec.kind == ports.UsageKindEmbedding && settledTokens.EmbeddingTokens > 0 {
			inTokens = settledTokens.EmbeddingTokens
			uncachedInTokens = settledTokens.EmbeddingTokens
		}
		outTokens := settledTokens.OutputTokens + settledTokens.ReasoningTokens
		if inTokens > 0 {
			h.instruments.InferenceTokens.Add(settleCtx, inTokens,
				attribute.String("model", modelLabel),
				attribute.String("direction", "in"),
			)
		}
		if uncachedInTokens > 0 {
			h.instruments.LLMTokens.Add(settleCtx, uncachedInTokens,
				attribute.String("token_kind", "input"),
				attribute.String("provider", providerLabel),
				attribute.String("model", modelLabel),
				attribute.String("inference_tier", "cloud_bifrost"),
			)
		}
		if outTokens > 0 {
			h.instruments.InferenceTokens.Add(settleCtx, outTokens,
				attribute.String("model", modelLabel),
				attribute.String("direction", "out"),
			)
		}
		if settledTokens.OutputTokens > 0 {
			h.instruments.LLMTokens.Add(settleCtx, settledTokens.OutputTokens,
				attribute.String("token_kind", "output"),
				attribute.String("provider", providerLabel),
				attribute.String("model", modelLabel),
				attribute.String("inference_tier", "cloud_bifrost"),
			)
		}
		if cachedTokens := settledTokens.CacheReadTokens + settledTokens.CacheWriteTokens; cachedTokens > 0 {
			h.instruments.LLMTokens.Add(settleCtx, cachedTokens,
				attribute.String("token_kind", "cached"),
				attribute.String("provider", providerLabel),
				attribute.String("model", modelLabel),
				attribute.String("inference_tier", "cloud_bifrost"),
			)
		}
		if settledTokens.ReasoningTokens > 0 {
			h.instruments.LLMTokens.Add(settleCtx, settledTokens.ReasoningTokens,
				attribute.String("token_kind", "reasoning"),
				attribute.String("provider", providerLabel),
				attribute.String("model", modelLabel),
				attribute.String("inference_tier", "cloud_bifrost"),
			)
		}
		if billedMicros > 0 {
			h.instruments.InferenceCostMicros.Add(settleCtx, billedMicros,
				attribute.String("model", modelLabel),
			)
		}
		llmOutcome := "ok"
		if outcome == ports.UsageOutcomeCancelled {
			llmOutcome = "cancelled"
		}
		h.recordModelSelection(settleCtx, selectionMode, providerLabel, modelLabel, "ok")
		h.recordLLMInferenceDuration(settleCtx, providerLabel, modelLabel, streaming, llmOutcome, float64(latencyMS))
		if ttftMS >= 0 {
			h.instruments.LLMTTFT.Record(settleCtx, ttftMS,
				attribute.String("provider", providerLabel),
				attribute.String("model", modelLabel),
				attribute.String("inference_tier", "cloud_bifrost"),
				attribute.Bool("streaming", streaming),
			)
		}
	}

	h.logEvent(acctCtx, slog.LevelInfo, principal.AccountID, attr.botID, attr.runID, attr.selectionID, modelLabel, captured.upstreamID, string(outcome), latencyMS)
}

func (h *Handler) recordModelSelection(ctx context.Context, selectionMode, provider, model, outcome string) {
	if h == nil || h.instruments == nil || strings.TrimSpace(selectionMode) == "" {
		return
	}
	if strings.TrimSpace(provider) == "" {
		provider = "unknown"
	}
	if strings.TrimSpace(model) == "" {
		model = "unknown"
	}
	h.instruments.ModelSelections.Add(ctx, 1,
		attribute.String("selection_mode", selectionMode),
		attribute.String("inference_tier", "cloud_bifrost"),
		attribute.String("provider", provider),
		attribute.String("model", model),
		attribute.String("outcome", outcome),
	)
}

func (h *Handler) recordModelFallback(ctx context.Context, provider, model, reason string) {
	if h == nil || h.instruments == nil {
		return
	}
	if strings.TrimSpace(provider) == "" {
		provider = "unknown"
	}
	if strings.TrimSpace(model) == "" {
		model = "unknown"
	}
	h.instruments.ModelFallbacks.Add(ctx, 1,
		attribute.String("provider", provider),
		attribute.String("model", model),
		attribute.String("inference_tier", "cloud_bifrost"),
		attribute.String("reason", reason),
	)
}

func (h *Handler) recordLLMInferenceDuration(ctx context.Context, provider, model string, streaming bool, outcome string, durationMS float64) {
	if h == nil || h.instruments == nil {
		return
	}
	if strings.TrimSpace(provider) == "" {
		provider = "unknown"
	}
	if strings.TrimSpace(model) == "" {
		model = "unknown"
	}
	h.instruments.LLMInferenceDuration.Record(ctx, durationMS,
		attribute.String("provider", provider),
		attribute.String("model", model),
		attribute.String("inference_tier", "cloud_bifrost"),
		attribute.Bool("streaming", streaming),
		attribute.String("outcome", outcome),
	)
}

func (h *Handler) recordQuotaCheck(ctx context.Context, limitKind, action string) {
	if h == nil || h.instruments == nil {
		return
	}
	h.instruments.QuotaChecks.Add(ctx, 1,
		attribute.String("limit_kind", limitKind),
		attribute.String("action", action),
	)
}

func (h *Handler) recordRuntimeError(ctx context.Context, component, errorKind string) {
	if h == nil || h.instruments == nil {
		return
	}
	h.instruments.RuntimeErrors.Add(ctx, 1,
		attribute.String("component", component),
		attribute.String("error_kind", errorKind),
	)
}

func (h *Handler) releaseReservation(acctCtx context.Context, reserveMicros int64) {
	if h.ledger == nil || reserveMicros <= 0 {
		return
	}
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(acctCtx), h.settlementTimeout)
	defer cancel()
	_ = h.ledger.Release(releaseCtx, reserveMicros)
}

func (h *Handler) logEvent(
	ctx context.Context,
	level slog.Level,
	accountID string,
	botID string,
	runID string,
	selectionID string,
	model string,
	upstreamID string,
	outcome string,
	latencyMS int,
) {
	if h.logger == nil {
		return
	}
	var traceID, spanID string
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		traceID = sc.TraceID().String()
		spanID = sc.SpanID().String()
	}
	attrs := []slog.Attr{
		slog.String("service", h.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("trace_id", traceID),
		slog.String("span_id", spanID),
		slog.String("account_id", accountID),
		slog.String("outcome", outcome),
	}
	if botID != "" {
		attrs = append(attrs, slog.String("bot_id", botID))
	}
	if runID != "" {
		attrs = append(attrs, slog.String("run_id", runID))
	}
	if selectionID != "" {
		attrs = append(attrs, slog.String("selection_id", selectionID))
	}
	if model != "" {
		attrs = append(attrs, slog.String("model", model))
	}
	if upstreamID != "" {
		attrs = append(attrs, slog.String("upstream_id", upstreamID))
	}
	if latencyMS > 0 {
		attrs = append(attrs, slog.Int("latency_ms", latencyMS))
	}
	h.logger.LogAttrs(ctx, level, "infer.infer_proxy", attrs...)
}

func writeUpstreamError(w http.ResponseWriter, ctx context.Context, upResp ports.InferenceResponse) {
	switch {
	case upResp.StatusCode == http.StatusTooManyRequests:
		if ra := strings.TrimSpace(upResp.Headers.Get("Retry-After")); ra != "" {
			w.Header().Set("Retry-After", ra)
		}
		httpx.ErrorContext(w, ctx, http.StatusTooManyRequests, httpx.CodeRateLimited, errors.New("upstream inference rate limited"))
	case upResp.StatusCode == http.StatusBadRequest || upResp.StatusCode == http.StatusUnprocessableEntity:
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, errors.New("upstream rejected inference parameters"))
	case upResp.StatusCode == http.StatusNotFound:
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("upstream model not found"))
	case upResp.StatusCode >= 500:
		httpx.ErrorContext(w, ctx, http.StatusBadGateway, "upstream_unavailable", errors.New("inference upstream error"))
	default:
		httpx.ErrorContext(w, ctx, http.StatusBadGateway, "upstream_unavailable", errors.New("inference upstream error"))
	}
}

func buildForwardHeaders(r *http.Request, attr attributionHeaders) http.Header {
	out := make(http.Header)
	for _, key := range []string{"Traceparent", "Tracestate", "X-Request-Id", "Accept"} {
		if v := strings.TrimSpace(r.Header.Get(key)); v != "" {
			out.Set(key, v)
		}
	}
	if attr.runID != "" {
		out.Set(ports.HeaderUsageRun, attr.runID)
	}
	if attr.rootRunID != "" {
		out.Set(ports.HeaderUsageRootRun, attr.rootRunID)
	}
	if attr.botID != "" {
		out.Set(ports.HeaderUsageBot, attr.botID)
	}
	if attr.callKind != "" {
		out.Set(ports.HeaderUsageCallKind, string(attr.callKind))
	}
	if attr.selectionID != "" {
		out.Set(ports.HeaderUsageSelection, attr.selectionID)
	}
	return out
}

func extractChatParams(params gen.CreateChatCompletionParams, r *http.Request) attributionHeaders {
	h := attributionHeaders{
		idempotencyKey: derefTrim(params.IdempotencyKey),
		runID:          firstNonEmpty(derefTrim(params.XHugoRun), r.Header.Get(ports.HeaderUsageRun)),
		rootRunID:      firstNonEmpty(derefTrim(params.XHugoRootRun), r.Header.Get(ports.HeaderUsageRootRun)),
		botID:          firstNonEmpty(derefTrim(params.XHugoBot), r.Header.Get(ports.HeaderUsageBot)),
		conversationID: firstNonEmpty(derefTrim(params.XHugoConversation), r.Header.Get(headerConversation)),
		selectionID:    firstNonEmpty(derefTrim(params.XHugoSelectionId), derefTrim(params.XHugoSelection), r.Header.Get(headerSelectionID), r.Header.Get(ports.HeaderUsageSelection)),
	}
	if params.XHugoCallKind != nil {
		h.callKind = parseCallKind(string(*params.XHugoCallKind))
	} else {
		h.callKind = parseCallKind(r.Header.Get(ports.HeaderUsageCallKind))
	}
	return h
}

func extractResponseParams(params gen.CreateResponseParams, r *http.Request) attributionHeaders {
	h := attributionHeaders{
		idempotencyKey: derefTrim(params.IdempotencyKey),
		runID:          firstNonEmpty(derefTrim(params.XHugoRun), r.Header.Get(ports.HeaderUsageRun)),
		rootRunID:      firstNonEmpty(derefTrim(params.XHugoRootRun), r.Header.Get(ports.HeaderUsageRootRun)),
		botID:          firstNonEmpty(derefTrim(params.XHugoBot), r.Header.Get(ports.HeaderUsageBot)),
		conversationID: firstNonEmpty(derefTrim(params.XHugoConversation), r.Header.Get(headerConversation)),
		selectionID:    firstNonEmpty(derefTrim(params.XHugoSelectionId), derefTrim(params.XHugoSelection), r.Header.Get(headerSelectionID), r.Header.Get(ports.HeaderUsageSelection)),
	}
	if params.XHugoCallKind != nil {
		h.callKind = parseCallKind(string(*params.XHugoCallKind))
	} else {
		h.callKind = parseCallKind(r.Header.Get(ports.HeaderUsageCallKind))
	}
	return h
}

func extractEmbeddingParams(params gen.CreateEmbeddingParams, r *http.Request) attributionHeaders {
	h := attributionHeaders{
		idempotencyKey: derefTrim(params.IdempotencyKey),
		runID:          firstNonEmpty(derefTrim(params.XHugoRun), r.Header.Get(ports.HeaderUsageRun)),
		rootRunID:      firstNonEmpty(derefTrim(params.XHugoRootRun), r.Header.Get(ports.HeaderUsageRootRun)),
		botID:          firstNonEmpty(derefTrim(params.XHugoBot), r.Header.Get(ports.HeaderUsageBot)),
		conversationID: firstNonEmpty(derefTrim(params.XHugoConversation), r.Header.Get(headerConversation)),
	}
	if params.XHugoCallKind != nil {
		h.callKind = parseCallKind(string(*params.XHugoCallKind))
	} else {
		h.callKind = parseCallKind(r.Header.Get(ports.HeaderUsageCallKind))
	}
	return h
}

func mergeBodyAttribution(h attributionHeaders, payload map[string]any) attributionHeaders {
	if h.selectionID == "" {
		h.selectionID = stringField(payload, "selection_id")
	}
	if h.botID == "" {
		h.botID = stringField(payload, "bot_id")
	}
	if h.conversationID == "" {
		h.conversationID = stringField(payload, "conversation_id")
	}
	if h.runID == "" {
		h.runID = stringField(payload, "run_id")
	}
	if h.rootRunID == "" {
		h.rootRunID = stringField(payload, "root_run_id")
	}
	if h.callKind == "" {
		h.callKind = parseCallKind(stringField(payload, "call_kind"))
	}
	if h.callKind == "" {
		h.callKind = ports.CallKindTurn
	}
	return h
}

func parseCallKind(raw string) ports.CallKind {
	ck := ports.CallKind(strings.ToLower(strings.TrimSpace(raw)))
	switch ck {
	case ports.CallKindTurn,
		ports.CallKindRouter,
		ports.CallKindAutoReview,
		ports.CallKindComputerMode,
		ports.CallKindUpkeep,
		ports.CallKindCompaction,
		ports.CallKindSubagent:
		return ck
	default:
		return ""
	}
}

func captureSSELine(dst *capturedUsage, line []byte) {
	trimmed := bytes.TrimSpace(line)
	if !bytes.HasPrefix(trimmed, []byte("data:")) {
		return
	}
	data := bytes.TrimSpace(bytes.TrimPrefix(trimmed, []byte("data:")))
	if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
		return
	}
	parsed := parseUsageFromJSON(data)
	if parsed.upstreamID != "" && dst.upstreamID == "" {
		dst.upstreamID = parsed.upstreamID
	}
	if parsed.model != "" {
		dst.model = parsed.model
	}
	if parsed.hasUsage {
		dst.tokens = parsed.tokens
		dst.hasUsage = true
	}
}

type usageBlockWire struct {
	PromptTokens             int64 `json:"prompt_tokens"`
	CompletionTokens         int64 `json:"completion_tokens"`
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	TotalTokens              int64 `json:"total_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	PromptTokensDetails      *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputTokensDetails *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	OutputTokensDetails *struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func parseUsageFromJSON(data []byte) capturedUsage {
	if len(data) == 0 {
		return capturedUsage{}
	}
	var env struct {
		ID       string          `json:"id"`
		Model    string          `json:"model"`
		Usage    *usageBlockWire `json:"usage"`
		Response *struct {
			ID    string          `json:"id"`
			Model string          `json:"model"`
			Usage *usageBlockWire `json:"usage"`
		} `json:"response"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return capturedUsage{}
	}

	out := capturedUsage{
		upstreamID: strings.TrimSpace(env.ID),
		model:      strings.TrimSpace(env.Model),
	}
	usage := env.Usage
	if env.Response != nil {
		if out.upstreamID == "" {
			out.upstreamID = strings.TrimSpace(env.Response.ID)
		}
		if out.model == "" {
			out.model = strings.TrimSpace(env.Response.Model)
		}
		if usage == nil {
			usage = env.Response.Usage
		}
	}
	if usage == nil {
		return out
	}

	inTok := usage.PromptTokens
	if inTok == 0 {
		inTok = usage.InputTokens
	}
	outTok := usage.CompletionTokens
	if outTok == 0 {
		outTok = usage.OutputTokens
	}
	cacheRead := usage.CacheReadInputTokens
	if cacheRead == 0 && usage.PromptTokensDetails != nil {
		cacheRead = usage.PromptTokensDetails.CachedTokens
	}
	if cacheRead == 0 && usage.InputTokensDetails != nil {
		cacheRead = usage.InputTokensDetails.CachedTokens
	}
	cacheWrite := usage.CacheCreationInputTokens
	reasoning := int64(0)
	if usage.CompletionTokensDetails != nil {
		reasoning = usage.CompletionTokensDetails.ReasoningTokens
	}
	if reasoning == 0 && usage.OutputTokensDetails != nil {
		reasoning = usage.OutputTokensDetails.ReasoningTokens
	}

	total := usage.TotalTokens
	cached := cacheRead + cacheWrite
	isInclusiveOpenAI := usage.PromptTokens > 0 || usage.PromptTokensDetails != nil || usage.InputTokensDetails != nil

	var (
		normInput    int64
		normUncached int64
	)
	if cached > 0 {
		if isInclusiveOpenAI {
			// OpenAI-compatible responses (including Bifrost's /v1/chat/completions
			// and /v1/responses for Anthropic models) report prompt_tokens/input_tokens
			// INCLUSIVE of cached tokens. Populate UncachedInputTokens explicitly so
			// meter.NormalizeTokens never treats Anthropic responses as disjoint and
			// double-bills cached tokens. On 100% cache hits (uncached == 0), set
			// InputTokens = 0 so NormalizeTokens computes InputTokens = 0 + cached.
			uncached := inTok - cached
			if uncached > 0 {
				normUncached = uncached
				normInput = inTok
			} else {
				normUncached = 0
				normInput = 0
			}
			if total == 0 {
				total = inTok + outTok
			}
		} else {
			// Native Anthropic disjoint payload (input_tokens + cache_*_input_tokens
			// without prompt_tokens or *_tokens_details).
			if inTok > 0 {
				normUncached = inTok
				normInput = inTok + cached
			} else {
				normUncached = 0
				normInput = 0
			}
			if total == 0 {
				total = inTok + cached + outTok
			}
		}
	} else {
		normInput = inTok
		normUncached = inTok
		if total == 0 {
			total = inTok + outTok
		}
	}

	if inTok > 0 || outTok > 0 || total > 0 || cacheRead > 0 || cacheWrite > 0 || reasoning > 0 {
		out.hasUsage = true
		out.tokens = ports.TokenCounts{
			InputTokens:         normInput,
			UncachedInputTokens: normUncached,
			CacheReadTokens:     cacheRead,
			CacheWriteTokens:    cacheWrite,
			OutputTokens:        outTok,
			ReasoningTokens:     reasoning,
			TotalTokens:         total,
		}
	}
	return out
}

func validateAttributionULIDs(r *http.Request, hdr attributionHeaders, payload map[string]any) *httpx.FieldError {
	headerChecks := []struct {
		name string
		val  string
	}{
		{ports.HeaderUsageRun, firstNonEmpty(hdr.runID, r.Header.Get(ports.HeaderUsageRun))},
		{ports.HeaderUsageRootRun, firstNonEmpty(hdr.rootRunID, r.Header.Get(ports.HeaderUsageRootRun))},
		{ports.HeaderUsageBot, firstNonEmpty(hdr.botID, r.Header.Get(ports.HeaderUsageBot))},
		{headerConversation, firstNonEmpty(hdr.conversationID, r.Header.Get(headerConversation))},
		{headerSelectionID, strings.TrimSpace(r.Header.Get(headerSelectionID))},
		{ports.HeaderUsageSelection, strings.TrimSpace(r.Header.Get(ports.HeaderUsageSelection))},
	}
	for _, hc := range headerChecks {
		if hc.val != "" && !corestore.IsValidULID(hc.val) {
			return &httpx.FieldError{
				Field:   "/header/" + hc.name,
				Message: hc.name + " must be a valid 26-character ULID",
			}
		}
	}
	if hdr.selectionID != "" && !corestore.IsValidULID(hdr.selectionID) {
		return &httpx.FieldError{
			Field:   "/header/" + headerSelectionID,
			Message: headerSelectionID + " must be a valid 26-character ULID",
		}
	}

	for _, key := range []string{"run_id", "root_run_id", "bot_id", "conversation_id", "selection_id"} {
		raw, exists := payload[key]
		if !exists || raw == nil {
			continue
		}
		s, ok := raw.(string)
		if !ok {
			return &httpx.FieldError{
				Field:   "/" + key,
				Message: key + " must be a valid 26-character ULID",
			}
		}
		trimmed := strings.TrimSpace(s)
		if trimmed != "" && !corestore.IsValidULID(trimmed) {
			return &httpx.FieldError{
				Field:   "/" + key,
				Message: key + " must be a valid 26-character ULID",
			}
		}
	}
	return nil
}

func validateIdempotencyKeyHeader(raw string) (string, bool) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return "", false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c < 0x21 || c > 0x7e {
			return "", false
		}
	}
	return key, true
}

func idempotencyRecordKey(accountID string, principal enforcer.Principal, key string) string {
	principalID := firstNonEmpty(principal.Subject, principal.UserID, accountID)
	sum := sha256.Sum256([]byte(accountID + "\x00" + principalID + "\x00" + key))
	return "infer:" + hex.EncodeToString(sum[:])
}

func canonicalRequestPath(u *url.URL) string {
	if u == nil {
		return ""
	}
	if u.RawQuery == "" {
		return u.Path
	}
	return u.Path + "?" + u.Query().Encode()
}

func (h *Handler) beginIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	acctCtx context.Context,
	acctID, recordID, method, reqPath, reqHash string,
) (func(), bool) {
	h.idempMu.Lock()
	if _, active := h.idempInflight[recordID]; active {
		h.idempMu.Unlock()
		writeIdempotencyConflict(w, acctCtx, "a request with this Idempotency-Key is already in progress")
		return nil, false
	}
	h.idempInflight[recordID] = struct{}{}
	h.idempMu.Unlock()

	release := func() {
		h.idempMu.Lock()
		delete(h.idempInflight, recordID)
		h.idempMu.Unlock()
	}

	existing, err := h.idempRepo.Get(acctCtx, recordID)
	if err == nil {
		now := h.clock.Now().UTC()
		if existing.AccountID == acctID && !isIdempotencyRecordExpired(existing, now, h.idempTTL) {
			release()
			if existing.RequestHash != reqHash || existing.Method != method || existing.Path != reqPath {
				writeIdempotencyConflict(w, acctCtx, "Idempotency-Key was previously used with a different request payload")
				return nil, false
			}
			if isStreamingIdempotencyRecord(existing) {
				writeIdempotencyConflict(w, acctCtx, "Idempotency-Key was already used for a streaming inference request")
				return nil, false
			}
			replayIdempotencyRecord(w, existing)
			return nil, false
		}
	} else if !errors.Is(err, ports.ErrNotFound) {
		release()
		httpx.FromError(w, r, err)
		return nil, false
	}

	return release, true
}

func (h *Handler) storeIdempotencyRecord(acctCtx context.Context, rec httpx.IdempotencyRecord) {
	if h.idempRepo == nil || rec.ID == "" {
		return
	}
	now := h.clock.Now().UTC()
	rec.CreatedAt = now
	rec.ExpiresAt = now.Add(h.idempTTL)
	putCtx, cancel := context.WithTimeout(context.WithoutCancel(acctCtx), h.settlementTimeout)
	defer cancel()
	_ = h.idempRepo.Put(putCtx, httpx.CloneIdempotencyRecord(rec))
}

func isIdempotencyRecordExpired(rec httpx.IdempotencyRecord, now time.Time, ttl time.Duration) bool {
	if !rec.ExpiresAt.IsZero() {
		return !now.Before(rec.ExpiresAt)
	}
	if !rec.CreatedAt.IsZero() {
		return !now.Before(rec.CreatedAt.Add(ttl))
	}
	return false
}

func isCacheableIdempotencyStatus(status int) bool {
	if status >= http.StatusInternalServerError {
		return false
	}
	if status == http.StatusTooManyRequests || status == http.StatusRequestTimeout {
		return false
	}
	return true
}

func isStreamingIdempotencyRecord(rec httpx.IdempotencyRecord) bool {
	if rec.Headers == nil {
		return false
	}
	for _, v := range rec.Headers[headerIdempotencyMode] {
		if strings.EqualFold(strings.TrimSpace(v), "stream") {
			return true
		}
	}
	return false
}

func writeIdempotencyConflict(w http.ResponseWriter, ctx context.Context, detail string) {
	httpx.ErrorContext(
		w,
		ctx,
		http.StatusConflict,
		httpx.CodeIdempotencyKeyReuse,
		httpx.Problem{
			Status: http.StatusConflict,
			Code:   httpx.CodeIdempotencyKeyReuse,
			Detail: detail,
		},
	)
}

func replayIdempotencyRecord(w http.ResponseWriter, rec httpx.IdempotencyRecord) {
	dst := w.Header()
	for k, vals := range rec.Headers {
		if strings.EqualFold(k, headerIdempotencyMode) {
			continue
		}
		dst[k] = slices.Clone(vals)
	}
	buildinfo.WriteHealthHeader(w)
	status := rec.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if len(rec.Body) > 0 {
		_, _ = w.Write(rec.Body)
	}
}

// memoryIdempotencyRepo is a lightweight tenant-scoped in-process fallback for
// ports.Repo[httpx.IdempotencyRecord] when no external repository is supplied.
type memoryIdempotencyRepo struct {
	mu      sync.RWMutex
	records map[string]map[string]httpx.IdempotencyRecord
}

func newMemoryIdempotencyRepo() *memoryIdempotencyRepo {
	return &memoryIdempotencyRepo{
		records: make(map[string]map[string]httpx.IdempotencyRecord),
	}
}

func (m *memoryIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.records[acct][id]
	if !ok {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.CloneIdempotencyRecord(rec), nil
}

func (m *memoryIdempotencyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	bucket := m.records[acct]
	ids := make([]string, 0, len(bucket))
	for id := range bucket {
		if opts.Cursor != "" && id <= opts.Cursor {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	var next string
	if len(ids) > limit {
		ids = ids[:limit]
		next = ids[len(ids)-1]
	}
	items := make([]httpx.IdempotencyRecord, 0, len(ids))
	for _, id := range ids {
		items = append(items, httpx.CloneIdempotencyRecord(bucket[id]))
	}
	return ports.Page[httpx.IdempotencyRecord]{Items: items, NextCursor: next}, nil
}

func (m *memoryIdempotencyRepo) Put(ctx context.Context, item httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	bucket := m.records[acct]
	if bucket == nil {
		bucket = make(map[string]httpx.IdempotencyRecord)
		m.records[acct] = bucket
	}
	bucket[item.ID] = httpx.CloneIdempotencyRecord(item)
	return nil
}

func (m *memoryIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	bucket := m.records[acct]
	if _, ok := bucket[id]; !ok {
		return ports.ErrNotFound
	}
	delete(bucket, id)
	return nil
}

func stringField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func intField(m map[string]any, key string) int64 {
	v, ok := m[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	default:
		return 0
	}
}

func derefTrim(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// Package platform implements the Cloud API `platform` handlers (API-PLATFORM,
// plus CR-009 client version policy & signed known connector directory endpoints
// and CR-012 versioned SKU price-list management):
//
//   - GET  /api/v1/admin/fleet                              (getFleetDetail)
//   - GET  /api/v1/admin/plans                              (listPlans)
//   - PUT  /api/v1/admin/plans/{planId}                     (putPlan)
//   - GET  /api/v1/client/version-policy                    (getClientVersionPolicy, public)
//   - PUT  /api/v1/admin/client-version-policies/{platform} (putClientVersionPolicy)
//   - PUT  /api/v1/admin/integrations/directory/{entryId}   (putKnownDirectoryEntry)
//   - PUT  /api/v1/operator/price-list                      (putPriceListEntry)
//
// All handlers use generated api/gen types exclusively, depend on pkg/ports
// interfaces, enforce authorization strictly via the Casbin enforcer (fail
// closed when enforcer or principal is absent, zero role checks in handler
// code), and write tamper-evident audit_events rows fail-closed on every
// platform mutation.
package platform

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
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authproviders "github.com/hugo-ai/hugo/internal/auth/providers"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	platformsvc "github.com/hugo-ai/hugo/internal/platform"
	platformbifrost "github.com/hugo-ai/hugo/internal/platform/bifrost"
	platformotel "github.com/hugo-ai/hugo/internal/platform/otel"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/store/pipelineprompts"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// LogEvent is the canonical structured log event name for API-PLATFORM.
	LogEvent = "api.api_platform"

	// HeaderTargetDevice optionally identifies a target bot device when
	// forwarding a live read request or queuing an asynchronous cloud-to-bot
	// platform sync command after cloud persistence.
	HeaderTargetDevice = "X-Hugo-Device"

	// Repo registry keys checked by WireApp before falling back to shared stores.
	RepoKeyFleetProber          = "fleet.prober"
	RepoKeyPlans                = "computers.plans"
	RepoKeyPriceCatalog         = "billing.price_catalog"
	RepoKeyAuditChain           = "approvals.audit_chain"
	RepoKeyPlatformAdminService = "platform.admin_service"
	RepoKeyPlatformOtelService  = "platform.otel_service"

	maxPlanIDLen        = 64
	maxPlanNameLen      = 128
	maxDirectoryIDLen   = 128
	maxModelKeyLen      = 128
	maxShortFieldLen    = 256
	maxMessageLen       = 1024
	maxURLLen           = 2048
	maxSignatureLen     = 4096
	maxCapabilitiesLen  = 128
	maxRequestBodyBytes = httpx.DefaultMaxBodyBytes

	// platformAuditAccountID is the 26-char sentinel account scope used ONLY
	// after Casbin authorizes an authenticated principal via PlatformDomain
	// ("*") whose principal carries no tenant account_id. Unauthenticated
	// callers are always rejected with 401 before this scope is ever consulted.
	platformAuditAccountID = "00000000000000000000000000"

	// stagedDisabledSuffix marks a future-scheduled model@version staging row
	// whose operator-requested enabled state is false (scheduled SKU retirement).
	// sanitizeVersionTag never emits '!', so this suffix cannot collide with any
	// user-supplied rate_card_version while allowing staged rows to stay
	// Enabled=false in ListPrices until promotion.
	stagedDisabledSuffix = "!disabled"
)

var (
	planIDPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	trailingDigitsRE = regexp.MustCompile(`^(.*?)(\d+)$`)
)

// FleetProber probes all configured fleet services and returns the full
// unredacted FleetReport (implemented by *fleet.Prober).
type FleetProber interface {
	ProbeAll(ctx context.Context) (*gen.FleetReport, error)
}

// AuditAppender records tamper-evident audit_events rows (implemented by
// *approvals.AuditChain).
type AuditAppender interface {
	Append(ctx context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error)
}

// priceUpdateTxCatalog is an optional internal capability implemented by
// DB-backed price catalogs to run versioned price updates and audit recording
// atomically inside a single SQL transaction with row-level locking.
type priceUpdateTxCatalog interface {
	RunPriceUpdateTx(
		ctx context.Context,
		model string,
		fn func(txCtx context.Context, txCatalog ports.PriceCatalog, txAuditor AuditAppender, deleteModel func(string) error) error,
	) error
}

// planUpdateTxRepo is an optional internal capability implemented by DB-backed
// plan repositories to run plan upserts and audit recording atomically inside a
// single SQL transaction.
type planUpdateTxRepo interface {
	RunPlanUpdateTx(
		ctx context.Context,
		fn func(txCtx context.Context, txPlans ports.PlanRepo[computers.Plan], txAuditor AuditAppender) error,
	) error
}

// versionPolicyUpdateTxStore is an optional internal capability implemented by
// DB-backed version policy stores to run policy upserts and audit recording
// atomically inside a single SQL transaction.
type versionPolicyUpdateTxStore interface {
	RunVersionPolicyUpdateTx(
		ctx context.Context,
		fn func(txCtx context.Context, txPolicies portprodcap.VersionPolicyStore, txAuditor AuditAppender) error,
	) error
}

// directoryUpdateTxRepo is an optional internal capability implemented by
// DB-backed known connector directory repositories to run directory upserts and
// audit recording atomically inside a single SQL transaction.
type directoryUpdateTxRepo interface {
	RunDirectoryUpdateTx(
		ctx context.Context,
		fn func(txCtx context.Context, txDir ports.Repo[prodcapstore.KnownConnectorEntry], txAuditor AuditAppender) error,
	) error
}

// Config configures a platform API Handler.
type Config struct {
	Enforcer            app.Enforcer
	CoreStore           *corestore.Store
	PlatformAdminStore  *platformadmin.Store
	PolicyReloader      PolicyReloader
	Prober              FleetProber
	Plans               ports.PlanRepo[computers.Plan]
	VersionPolicies     portprodcap.VersionPolicyStore
	Directory           ports.Repo[prodcapstore.KnownConnectorEntry]
	Prices              ports.PriceCatalog
	PlatformAdmin       *platformsvc.Service
	PlatformBifrost     *platformbifrost.Service
	PlatformOtel        *platformotel.Service
	PipelinePrompts     *pipelineprompts.Store
	DB                  *gorm.DB
	Auditor             AuditAppender
	Tx                  ports.Tx
	Commands            ports.Commands
	Forwarder           ports.Forwarder
	IdempotencyRepo     ports.Repo[httpx.IdempotencyRecord]
	DeviceAccountLookup func(ctx context.Context, deviceID string) (string, error)
	AccountLookup       func(ctx context.Context, idOrSlug string) (string, error)
	PlanAccountCounts   func(ctx context.Context) (map[string]int, error)
	AllowLoopbackHTTP   bool
	Clock               ports.Clock
	Logger              *slog.Logger
}

// Handler implements the Cloud API platform & Platform Admin control-plane
// operations on gen.ServerInterface.
type Handler struct {
	enforcer            app.Enforcer
	coreStore           *corestore.Store
	platformAdminStore  *platformadmin.Store
	policyReloader      PolicyReloader
	prober              FleetProber
	plans               ports.PlanRepo[computers.Plan]
	versionPolicies     portprodcap.VersionPolicyStore
	directory           ports.Repo[prodcapstore.KnownConnectorEntry]
	prices              ports.PriceCatalog
	platformAdmin       *platformsvc.Service
	platformBifrost     *platformbifrost.Service
	platformOtel        *platformotel.Service
	pipelinePrompts     *pipelineprompts.Store
	db                  *gorm.DB
	auditor             AuditAppender
	commands            ports.Commands
	forwarder           ports.Forwarder
	deviceAccountLookup func(ctx context.Context, deviceID string) (string, error)
	accountLookup       func(ctx context.Context, idOrSlug string) (string, error)
	planAccountCounts   func(ctx context.Context) (map[string]int, error)
	planMutationMu      sync.Mutex
	idempotency         *httpx.IdempotencyMiddleware
	allowLoopbackHTTP   bool
	clock               ports.Clock
	logger              *slog.Logger
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg Config) *Handler {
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
	paStore := cfg.PlatformAdminStore
	if paStore == nil && cfg.PlatformAdmin != nil {
		paStore = cfg.PlatformAdmin.Store()
	}
	reloader := cfg.PolicyReloader
	if reloader == nil {
		if r, ok := cfg.Enforcer.(PolicyReloader); ok {
			reloader = r
		}
	}
	return &Handler{
		enforcer:            cfg.Enforcer,
		coreStore:           cfg.CoreStore,
		platformAdminStore:  paStore,
		policyReloader:      reloader,
		prober:              cfg.Prober,
		plans:               cfg.Plans,
		versionPolicies:     cfg.VersionPolicies,
		directory:           cfg.Directory,
		prices:              cfg.Prices,
		platformAdmin:       cfg.PlatformAdmin,
		platformBifrost:     cfg.PlatformBifrost,
		platformOtel:        cfg.PlatformOtel,
		pipelinePrompts:     cfg.PipelinePrompts,
		db:                  cfg.DB,
		auditor:             cfg.Auditor,
		commands:            cfg.Commands,
		forwarder:           cfg.Forwarder,
		deviceAccountLookup: cfg.DeviceAccountLookup,
		accountLookup:       cfg.AccountLookup,
		planAccountCounts:   cfg.PlanAccountCounts,
		idempotency: httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  idemRepo,
			Clock: clk,
		}),
		allowLoopbackHTTP: cfg.AllowLoopbackHTTP,
		clock:             clk,
		logger:            logger,
	}
}

// GetFleetDetail handles GET /api/v1/admin/fleet (operationId getFleetDetail).
// Authorization (`platform:read`) is enforced fail-closed via Casbin.
func (h *Handler) GetFleetDetail(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform", "read"); !ok {
		return
	}

	if handled := h.maybeForwardRead(w, r); handled {
		return
	}

	if h == nil || h.prober == nil {
		h.logOutcome(r.Context(), "fleet_unavailable")
		writeFleetUnavailable(w, r)
		return
	}

	report, err := h.prober.ProbeAll(r.Context())
	if err != nil || report == nil {
		h.logOutcome(r.Context(), "fleet_unavailable")
		writeFleetUnavailable(w, r)
		return
	}

	scrubFleetReport(report)
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, report)
}

// ListPlans handles GET /api/v1/admin/plans (operationId listPlans).
// Authorization (`platform:read`) is enforced fail-closed via Casbin.
func (h *Handler) ListPlans(w http.ResponseWriter, r *http.Request, _ gen.ListPlansParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform", "read"); !ok {
		return
	}

	if handled := h.maybeForwardRead(w, r); handled {
		return
	}

	if h == nil || h.plans == nil {
		h.logOutcome(r.Context(), "plans_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("plan store unavailable"))
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOutcome(r.Context(), "invalid_pagination")
		httpx.FromError(w, r, err)
		return
	}

	page, err := h.plans.List(r.Context(), pageParams.ListOpts(nil))
	if err != nil {
		h.logOutcome(r.Context(), "list_plans_error")
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.Plan, 0, len(page.Items))
	for _, p := range page.Items {
		items = append(items, planToGen(p))
	}

	httpx.WriteNextLink(w, r, page.NextCursor)

	var resp gen.ListPlans200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// PutPlan handles PUT /api/v1/admin/plans/{planId} (operationId putPlan).
// Authorization (`platform:admin`) is enforced fail-closed via Casbin.
func (h *Handler) PutPlan(w http.ResponseWriter, r *http.Request, planId string, _ gen.PutPlanParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform", "admin")
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")

		id, err := validatePlanID(planId)
		if err != nil {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, err)
			return
		}

		bodyBytes, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_body")
			httpx.FromError(w, r, err)
			return
		}

		var req gen.PutPlanRequest
		if err := decodeStrictJSON(bodyBytes, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_json")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		if len(req.AdditionalProperties) > 0 {
			for k := range req.AdditionalProperties {
				h.logOutcome(r.Context(), "validation_failed")
				httpx.FromError(w, r, &httpx.FieldError{
					Field:   "/" + k,
					Message: fmt.Sprintf("unknown field %q", k),
				})
				return
			}
		}

		plan, err := validatePutPlanRequest(id, req)
		if err != nil {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, err)
			return
		}

		if h == nil || h.plans == nil {
			h.logOutcome(r.Context(), "plans_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("plan store unavailable"))
			return
		}
		if h.auditor == nil {
			h.logOutcome(r.Context(), "audit_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("audit log unavailable"))
			return
		}

		h.planMutationMu.Lock()
		defer h.planMutationMu.Unlock()

		if txPlans, ok := h.plans.(planUpdateTxRepo); ok {
			err = txPlans.RunPlanUpdateTx(r.Context(), func(txCtx context.Context, plansRepo ports.PlanRepo[computers.Plan], txAuditor AuditAppender) error {
				if err := h.recordAuditWith(txCtx, txAuditor, principal, "platform.plan.put", "plan:"+id, "allow"); err != nil {
					return fmt.Errorf("audit plan put: %w", err)
				}
				return plansRepo.Put(txCtx, plan)
			})
		} else {
			err = h.putPlanWithAuditRollback(r.Context(), principal, id, plan)
		}
		if err != nil {
			h.logOutcome(r.Context(), "put_plan_error")
			httpx.FromError(w, r, err)
			return
		}

		if deviceID := targetDeviceID(r); deviceID != "" {
			h.enqueueDeviceSync(r, principal, deviceID, CommandPutPlan, PutPlanCommand{
				PlanID:  id,
				Request: req,
			})
		}

		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, planToGen(plan))
	})
}

// GetClientVersionPolicy handles public GET /api/v1/client/version-policy
// (operationId getClientVersionPolicy, CR-009 D-051).
//
// Because this endpoint is intentionally unauthenticated (`security: []`), it
// always validates `platform` and serves exclusively from the cloud store —
// never probing or forwarding to device tunnels via `X-Hugo-Device`.
func (h *Handler) GetClientVersionPolicy(w http.ResponseWriter, r *http.Request, params gen.GetClientVersionPolicyParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	plat := portprodcap.Platform(strings.ToLower(strings.TrimSpace(string(params.Platform))))
	if !plat.Valid() {
		h.logOutcome(r.Context(), "validation_failed")
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/query/platform",
			Message: fmt.Sprintf("platform must be one of macos, windows, linux, ios, android, web, hugod (got %q)", params.Platform),
		})
		return
	}

	if h == nil || h.versionPolicies == nil {
		h.logOutcome(r.Context(), "version_policy_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("version policy store unavailable"))
		return
	}

	pol, err := h.versionPolicies.GetPolicy(r.Context(), plat)
	if err != nil {
		h.logOutcome(r.Context(), "get_version_policy_error")
		httpx.FromError(w, r, err)
		return
	}

	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, versionPolicyToGen(pol))
}

// PutClientVersionPolicy handles PUT /api/v1/admin/client-version-policies/{platform}
// (operationId putClientVersionPolicy, CR-009 D-051).
// Authorization (`platform:admin`) is enforced fail-closed via Casbin.
func (h *Handler) PutClientVersionPolicy(w http.ResponseWriter, r *http.Request, platform gen.ClientPlatform, _ gen.PutClientVersionPolicyParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform", "admin")
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")

		plat := portprodcap.Platform(strings.ToLower(strings.TrimSpace(string(platform))))
		if !plat.Valid() {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/platform",
				Message: fmt.Sprintf("platform must be one of macos, windows, linux, ios, android, web, hugod (got %q)", platform),
			})
			return
		}

		bodyBytes, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_body")
			httpx.FromError(w, r, err)
			return
		}

		var req gen.PutClientVersionPolicyRequest
		if err := decodeStrictJSON(bodyBytes, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_json")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		actor := actorFromPrincipal(principal)
		pol, err := validatePutVersionPolicyRequest(plat, req, actor, h.clock.Now().UTC(), h.allowLoopbackHTTP)
		if err != nil {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, err)
			return
		}

		if h == nil || h.versionPolicies == nil {
			h.logOutcome(r.Context(), "version_policy_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("version policy store unavailable"))
			return
		}
		if h.auditor == nil {
			h.logOutcome(r.Context(), "audit_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("audit log unavailable"))
			return
		}

		if txPolicies, ok := h.versionPolicies.(versionPolicyUpdateTxStore); ok {
			err = txPolicies.RunVersionPolicyUpdateTx(r.Context(), func(txCtx context.Context, policiesStore portprodcap.VersionPolicyStore, txAuditor AuditAppender) error {
				if err := h.recordAuditWith(txCtx, txAuditor, principal, "platform.version_policy.put", "client_version_policy:"+string(plat), "allow"); err != nil {
					return fmt.Errorf("audit version policy put: %w", err)
				}
				return policiesStore.UpsertPolicy(txCtx, pol)
			})
		} else {
			err = h.putVersionPolicyWithAuditRollback(r.Context(), principal, plat, pol)
		}
		if err != nil {
			h.logOutcome(r.Context(), "put_version_policy_error")
			httpx.FromError(w, r, err)
			return
		}

		if deviceID := targetDeviceID(r); deviceID != "" {
			h.enqueueDeviceSync(r, principal, deviceID, CommandPutVersionPolicy, PutVersionPolicyCommand{
				Platform:  gen.ClientPlatform(plat),
				UpdatedBy: actor,
				Request:   req,
			})
		}

		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, versionPolicyToGen(pol))
	})
}

// PutKnownDirectoryEntry handles PUT /api/v1/admin/integrations/directory/{entryId}
// (operationId putKnownDirectoryEntry, CR-009 D-058).
// Authorization (`platform:admin`) is enforced fail-closed via Casbin.
func (h *Handler) PutKnownDirectoryEntry(w http.ResponseWriter, r *http.Request, entryId string, _ gen.PutKnownDirectoryEntryParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform", "admin")
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")

		id := strings.TrimSpace(entryId)
		if id == "" || len(id) > maxDirectoryIDLen {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/entryId",
				Message: "entryId must be 1 to 128 characters",
			})
			return
		}

		bodyBytes, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_body")
			httpx.FromError(w, r, err)
			return
		}

		var req gen.PutKnownDirectoryEntryRequest
		if err := decodeStrictJSON(bodyBytes, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_json")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		entry, caps, err := validatePutDirectoryEntryRequest(id, req, h.clock.Now().UTC(), h.allowLoopbackHTTP)
		if err != nil {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, err)
			return
		}

		if h == nil || h.directory == nil {
			h.logOutcome(r.Context(), "directory_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("known connector directory store unavailable"))
			return
		}
		if h.auditor == nil {
			h.logOutcome(r.Context(), "audit_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("audit log unavailable"))
			return
		}

		if txDir, ok := h.directory.(directoryUpdateTxRepo); ok {
			err = txDir.RunDirectoryUpdateTx(r.Context(), func(txCtx context.Context, dirRepo ports.Repo[prodcapstore.KnownConnectorEntry], txAuditor AuditAppender) error {
				if err := h.recordAuditWith(txCtx, txAuditor, principal, "platform.directory_entry.put", "directory_entry:"+id, "allow"); err != nil {
					return fmt.Errorf("audit directory entry put: %w", err)
				}
				return dirRepo.Put(txCtx, entry)
			})
		} else {
			err = h.putDirectoryEntryWithAuditRollback(r.Context(), principal, id, entry)
		}
		if err != nil {
			h.logOutcome(r.Context(), "put_directory_entry_error")
			httpx.FromError(w, r, err)
			return
		}

		if deviceID := targetDeviceID(r); deviceID != "" {
			h.enqueueDeviceSync(r, principal, deviceID, CommandPutDirectoryEntry, PutDirectoryEntryCommand{
				EntryID: id,
				Request: req,
			})
		}

		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, directoryEntryToGen(entry, caps))
	})
}

// PutPriceListEntry handles PUT /api/v1/operator/price-list
// (operationId putPriceListEntry, CR-012 D-074).
// Authorization (`platform:admin`) is enforced fail-closed via Casbin.
//
// Updating an existing SKU serializes per model (and inside a SQL transaction
// with row-level locking when backed by a database), preserves any earlier
// prior.EffectiveTo, keeps the canonical active SKU live when effective_from is
// scheduled in the future, marks archived/staged model@version rows disabled so
// ListPrices never exposes them as active SKUs, and never mutates historical
// usage_ledger rows.
func (h *Handler) PutPriceListEntry(w http.ResponseWriter, r *http.Request, _ gen.PutPriceListEntryParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform", "admin")
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")

		bodyBytes, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_body")
			httpx.FromError(w, r, err)
			return
		}

		var req gen.PutPriceListEntryRequest
		if err := decodeStrictJSON(bodyBytes, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_json")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		now := h.clock.Now().UTC()
		candidate, explicitFrom, err := validatePutPriceListRequest(req, now)
		if err != nil {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, err)
			return
		}

		if h == nil || h.prices == nil {
			h.logOutcome(r.Context(), "price_catalog_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("price catalog unavailable"))
			return
		}
		if h.auditor == nil {
			h.logOutcome(r.Context(), "audit_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("audit log unavailable"))
			return
		}

		var resp gen.PriceListEntry
		err = runSerializedPriceUpdate(r.Context(), h.prices, candidate.Model, func(txCtx context.Context, txCatalog ports.PriceCatalog, txAuditor AuditAppender, deleteModel func(string) error) error {
			aud := txAuditor
			if aud == nil {
				aud = h.auditor
			}
			var applyErr error
			resp, applyErr = applyVersionedPriceUpdateLocked(txCtx, txCatalog, candidate, explicitFrom, now, deleteModel, func(resolved ports.PriceEntry) error {
				return h.recordAuditWith(txCtx, aud, principal, "platform.price_list.put", "price_list:"+resolved.Model+"@"+resolved.RateCardVersion, "allow")
			})
			return applyErr
		})
		if err != nil {
			h.logOutcome(r.Context(), "put_price_list_error")
			httpx.FromError(w, r, err)
			return
		}

		if deviceID := targetDeviceID(r); deviceID != "" {
			syncReq := req
			resolvedVer := resp.RateCardVersion
			resolvedFrom := resp.EffectiveFrom.UTC()
			syncReq.RateCardVersion = &resolvedVer
			syncReq.EffectiveFrom = &resolvedFrom
			h.enqueueDeviceSync(r, principal, deviceID, CommandPutPriceListEntry, PutPriceListEntryCommand{
				Request: syncReq,
			})
		}

		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// --- Per-model serialization & atomic versioned price_list helpers ---

type modelMutexEntry struct {
	mu   sync.Mutex
	refs int
}

var (
	priceModelLocksMu sync.Mutex
	priceModelLocks   = make(map[string]*modelMutexEntry)
)

// lockPriceModel serializes concurrent price_list updates targeting the same
// canonical SKU across HTTP handlers and bot command appliers in-process.
func lockPriceModel(model string) func() {
	key := strings.TrimSpace(model)
	priceModelLocksMu.Lock()
	entry, ok := priceModelLocks[key]
	if !ok {
		entry = &modelMutexEntry{}
		priceModelLocks[key] = entry
	}
	entry.refs++
	priceModelLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		priceModelLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(priceModelLocks, key)
		}
		priceModelLocksMu.Unlock()
	}
}

func rawPriceCatalog(catalog ports.PriceCatalog) ports.PriceCatalog {
	switch c := catalog.(type) {
	case *dbPriceCatalog:
		return c.PriceCatalog
	case *promotingPriceCatalog:
		return c.PriceCatalog
	default:
		return catalog
	}
}

func isStagedDisabledKey(modelKey string) bool {
	return strings.HasSuffix(modelKey, stagedDisabledSuffix)
}

func runSerializedPriceUpdate(
	ctx context.Context,
	catalog ports.PriceCatalog,
	model string,
	fn func(txCtx context.Context, txCatalog ports.PriceCatalog, txAuditor AuditAppender, deleteModel func(string) error) error,
) error {
	unlock := lockPriceModel(model)
	defer unlock()

	if txCat, ok := catalog.(priceUpdateTxCatalog); ok {
		return txCat.RunPriceUpdateTx(ctx, model, fn)
	}
	return fn(ctx, rawPriceCatalog(catalog), nil, nil)
}

// PromoteDuePrices promotes any future-scheduled SKU price windows whose
// effective_from <= h.clock.Now() onto their canonical model key so live
// LookupPrice calls resolve the newly effective rate card without interruption.
func (h *Handler) PromoteDuePrices(ctx context.Context) (int, error) {
	if h == nil || h.prices == nil {
		return 0, nil
	}
	return PromoteDuePriceWindows(ctx, h.prices, h.clock.Now().UTC())
}

// PromoteDuePriceWindows scans catalog for staged future `model@version` rows
// whose effective_from <= now, archives the superseded canonical window with
// Enabled=false, and activates the latest reached window on the canonical model key.
func PromoteDuePriceWindows(ctx context.Context, catalog ports.PriceCatalog, now time.Time) (int, error) {
	if catalog == nil {
		return 0, nil
	}
	now = now.UTC()
	entries, err := rawPriceCatalog(catalog).ListPrices(ctx)
	if err != nil {
		return 0, err
	}

	canonicalModels := make(map[string]struct{})
	for _, e := range entries {
		if idx := strings.IndexByte(e.Model, '@'); idx > 0 {
			canonicalModels[e.Model[:idx]] = struct{}{}
		}
	}
	models := make([]string, 0, len(canonicalModels))
	for m := range canonicalModels {
		if hasDueStagedWindow(entries, m, now) {
			models = append(models, m)
		}
	}
	sort.Strings(models)

	promoted := 0
	for _, model := range models {
		var didPromote bool
		err := runSerializedPriceUpdate(ctx, catalog, model, func(txCtx context.Context, txCatalog ports.PriceCatalog, _ AuditAppender, deleteModel func(string) error) error {
			var pErr error
			didPromote, pErr = promoteDueForModelLocked(txCtx, txCatalog, model, now, deleteModel)
			return pErr
		})
		if err != nil {
			return promoted, err
		}
		if didPromote {
			promoted++
		}
	}
	return promoted, nil
}

// promoteDueForModelLocked promotes the latest reached staged window for
// canonical model (any staged row with prior.EffectiveFrom < EffectiveFrom <= now,
// including bounded windows whose EffectiveTo already passed or scheduled
// disabled retirement windows), archiving the superseded prior canonical window
// with Enabled=false. Caller must hold lockPriceModel(model).
func promoteDueForModelLocked(
	ctx context.Context,
	catalog ports.PriceCatalog,
	model string,
	now time.Time,
	deleteModel func(string) error,
) (bool, error) {
	now = now.UTC()
	existing, err := catalog.ListPrices(ctx)
	if err != nil {
		return false, err
	}

	existingByModel := make(map[string]ports.PriceEntry, len(existing))
	versionedPrefix := model + "@"
	var stagedDue []ports.PriceEntry
	for _, item := range existing {
		existingByModel[item.Model] = item
	}
	prior, found := existingByModel[model]
	if !found {
		return false, nil
	}

	priorFrom := prior.EffectiveFrom.UTC()
	for _, item := range existing {
		if !strings.HasPrefix(item.Model, versionedPrefix) {
			continue
		}
		rf := item.EffectiveFrom.UTC()
		if !rf.After(priorFrom) || rf.After(now) {
			continue
		}
		stagedDue = append(stagedDue, item)
	}
	if len(stagedDue) == 0 {
		return false, nil
	}

	sort.Slice(stagedDue, func(i, j int) bool {
		return stagedDue[i].EffectiveFrom.UTC().Before(stagedDue[j].EffectiveFrom.UTC())
	})

	// Pick the latest reached staged window (EffectiveFrom <= now). Keeping its
	// EffectiveTo and intended Enabled state intact guarantees bounded expired
	// windows close prior instead of leaving stale prior active, and scheduled
	// retirements (Enabled=false) promote as disabled.
	winnerIdx := len(stagedDue) - 1
	winner := stagedDue[winnerIdx]
	earliestDueFrom := stagedDue[0].EffectiveFrom.UTC()

	priorVer := strings.TrimSpace(prior.RateCardVersion)
	if priorVer == "" {
		priorVer = "v1"
	}
	closedAt := earliestDueFrom
	if prior.EffectiveTo != nil && prior.EffectiveTo.UTC().Before(closedAt) {
		closedAt = prior.EffectiveTo.UTC()
	}

	archiveKey := archiveKeyForPrior(prior, priorVer, closedAt, existingByModel)
	archived := prior
	archived.Model = archiveKey
	archived.RateCardVersion = priorVer
	archived.EffectiveTo = &closedAt
	archived.Enabled = false

	promoted := winner
	promoted.Model = model
	promoted.Enabled = !isStagedDisabledKey(winner.Model)

	if err := catalog.UpsertPrice(ctx, archived); err != nil {
		return false, err
	}
	// Close any intermediate due windows strictly before winner so historical
	// windows remain non-overlapping.
	for i := 0; i < winnerIdx; i++ {
		nextStart := stagedDue[i+1].EffectiveFrom.UTC()
		inter := stagedDue[i]
		if inter.EffectiveTo == nil || inter.EffectiveTo.UTC().After(nextStart) {
			capAt := nextStart
			inter.EffectiveTo = &capAt
			inter.Enabled = false
			if err := catalog.UpsertPrice(ctx, inter); err != nil {
				return false, err
			}
		}
	}
	if err := catalog.UpsertPrice(ctx, promoted); err != nil {
		return false, err
	}
	if deleteModel != nil && winner.Model != model && winner.Model != archiveKey {
		if err := deleteModel(winner.Model); err != nil {
			return false, err
		}
	}
	return true, nil
}

// archiveKeyForPrior returns the archive key for prior. When prior was
// previously promoted from a staged row on a non-deletable catalog, reusing
// that exact same model@version key avoids duplicate archive entries.
func archiveKeyForPrior(prior ports.PriceEntry, priorVer string, closedAt time.Time, existing map[string]ports.PriceEntry) string {
	base := fmt.Sprintf("%s@%s", prior.Model, sanitizeVersionTag(priorVer))
	for _, key := range []string{base, base + stagedDisabledSuffix} {
		if row, exists := existing[key]; exists {
			if strings.TrimSpace(row.RateCardVersion) == priorVer && row.EffectiveFrom.UTC().Equal(prior.EffectiveFrom.UTC()) {
				return key
			}
		}
	}
	return uniqueVersionedKey(prior.Model, priorVer, closedAt, existing)
}

// applyVersionedPriceUpdateLocked performs a versioned price_list update while
// the caller holds the per-model serialization lock (and SQL transaction when
// backed by a database).
func applyVersionedPriceUpdateLocked(
	ctx context.Context,
	catalog ports.PriceCatalog,
	candidate ports.PriceEntry,
	explicitFrom bool,
	now time.Time,
	deleteModel func(string) error,
	beforeWrite func(resolved ports.PriceEntry) error,
) (gen.PriceListEntry, error) {
	now = now.UTC()

	// Promote any due future-scheduled windows for this SKU first so canonical
	// state and version history are strictly up to date before applying candidate.
	if _, err := promoteDueForModelLocked(ctx, catalog, candidate.Model, now, deleteModel); err != nil {
		return gen.PriceListEntry{}, err
	}

	existing, err := catalog.ListPrices(ctx)
	if err != nil {
		return gen.PriceListEntry{}, err
	}

	existingByModel := make(map[string]ports.PriceEntry, len(existing))
	versionedPrefix := candidate.Model + "@"
	var versionedRows []ports.PriceEntry
	for _, item := range existing {
		existingByModel[item.Model] = item
		if strings.HasPrefix(item.Model, versionedPrefix) {
			versionedRows = append(versionedRows, item)
		}
	}

	usedVersions := make(map[string]struct{}, len(versionedRows)+1)
	usedTags := make(map[string]struct{}, len(versionedRows)+1)
	allModelRows := make([]ports.PriceEntry, 0, len(versionedRows)+1)

	prior, found := existingByModel[candidate.Model]
	if found {
		allModelRows = append(allModelRows, prior)
	}
	allModelRows = append(allModelRows, versionedRows...)

	for _, row := range allModelRows {
		ver := strings.TrimSpace(row.RateCardVersion)
		if ver == "" {
			ver = "v1"
		}
		usedVersions[ver] = struct{}{}
		usedTags[sanitizeVersionTag(ver)] = struct{}{}
		if strings.HasPrefix(row.Model, versionedPrefix) {
			suffix := strings.TrimSuffix(strings.TrimPrefix(row.Model, versionedPrefix), stagedDisabledSuffix)
			if suffix != "" {
				usedVersions[suffix] = struct{}{}
				usedTags[sanitizeVersionTag(suffix)] = struct{}{}
			}
		}
	}

	var (
		prevVersion *string
		prevEffTo   *time.Time
		archivedKey *string
	)

	if found {
		// Enforce monotonic effective_from relative to the canonical prior window
		// and any future-scheduled windows already staged for this SKU.
		latestFrom := prior.EffectiveFrom.UTC()
		for _, row := range versionedRows {
			rf := row.EffectiveFrom.UTC()
			if rf.After(now) && rf.After(latestFrom) {
				latestFrom = rf
			}
		}

		if explicitFrom {
			if !latestFrom.IsZero() && !candidate.EffectiveFrom.After(latestFrom) {
				return gen.PriceListEntry{}, &httpx.FieldError{
					Field:   "/effective_from",
					Message: fmt.Sprintf("effective_from must be strictly after prior window effective_from (%s)", latestFrom.Format(time.RFC3339Nano)),
				}
			}
		} else if !latestFrom.IsZero() && !candidate.EffectiveFrom.After(latestFrom) {
			candidate.EffectiveFrom = latestFrom.Add(time.Microsecond)
		}

		if candidate.EffectiveTo != nil && !candidate.EffectiveTo.After(candidate.EffectiveFrom) {
			return gen.PriceListEntry{}, &httpx.FieldError{
				Field:   "/effective_to",
				Message: "effective_to must be strictly after effective_from",
			}
		}
	}

	// Resolve a strictly unused RateCardVersion across the canonical row AND
	// every archived/staged model@version row for this SKU.
	candidate.RateCardVersion = resolveNextRateCardVersion(candidate.RateCardVersion, allModelRows, usedVersions, usedTags, existingByModel, candidate.Model)

	if !found {
		if beforeWrite != nil {
			if err := beforeWrite(candidate); err != nil {
				return gen.PriceListEntry{}, err
			}
		}
		if err := catalog.UpsertPrice(ctx, candidate); err != nil {
			return gen.PriceListEntry{}, err
		}
		return priceEntryToGen(candidate), nil
	}

	priorVer := strings.TrimSpace(prior.RateCardVersion)
	if priorVer == "" {
		priorVer = "v1"
	}

	// Preserve an existing earlier prior.EffectiveTo instead of extending it.
	closedAt := candidate.EffectiveFrom.UTC()
	if prior.EffectiveTo != nil && prior.EffectiveTo.UTC().Before(closedAt) {
		closedAt = prior.EffectiveTo.UTC()
	}

	// Future-scheduled update while a canonical window already exists:
	// Leave the canonical SKU row untouched (including prior.EffectiveTo) so
	// direct LookupPrice(model, at) calls never hit a dead-zone ErrPriceNotFound
	// when wall-clock time crosses effective_from before promotion runs. Stage
	// the future window under a disabled model@version key so ListPrices never
	// exposes it as an active SKU until promoted.
	if candidate.EffectiveFrom.After(now) {
		stagedKey := uniqueStagedKey(candidate.Model, candidate.RateCardVersion, candidate.EffectiveFrom, !candidate.Enabled, existingByModel)
		staged := candidate
		staged.Model = stagedKey
		staged.Enabled = false

		// If an earlier future-scheduled window already exists without a tighter
		// closing boundary, cap its EffectiveTo at candidate.EffectiveFrom.
		var tightenedScheduled []ports.PriceEntry
		for _, row := range versionedRows {
			rf := row.EffectiveFrom.UTC()
			if rf.After(now) && rf.Before(candidate.EffectiveFrom) {
				if row.EffectiveTo == nil || row.EffectiveTo.UTC().After(candidate.EffectiveFrom) {
					capAt := candidate.EffectiveFrom.UTC()
					updatedRow := row
					updatedRow.EffectiveTo = &capAt
					updatedRow.Enabled = false
					tightenedScheduled = append(tightenedScheduled, updatedRow)
				}
			}
		}

		if beforeWrite != nil {
			if err := beforeWrite(candidate); err != nil {
				return gen.PriceListEntry{}, err
			}
		}

		if err := catalog.UpsertPrice(ctx, staged); err != nil {
			return gen.PriceListEntry{}, err
		}
		for _, row := range tightenedScheduled {
			if err := catalog.UpsertPrice(ctx, row); err != nil {
				return gen.PriceListEntry{}, err
			}
		}

		pv := priorVer
		prevVersion = &pv
		prevEffTo = &closedAt

		out := priceEntryToGen(candidate)
		out.PreviousRateCardVersion = prevVersion
		out.PreviousEffectiveTo = prevEffTo
		return out, nil
	}

	// Immediate activation (effective_from <= now): archive the closed prior
	// window with Enabled=false so ListPrices never surfaces archived history
	// rows as active SKUs, cap any earlier unclosed staged windows, and activate
	// candidate on the canonical model key.
	archiveKey := archiveKeyForPrior(prior, priorVer, closedAt, existingByModel)
	archived := prior
	archived.Model = archiveKey
	archived.RateCardVersion = priorVer
	archived.EffectiveTo = &closedAt
	archived.Enabled = false

	var tightenedPriorVersions []ports.PriceEntry
	for _, row := range versionedRows {
		if row.Model == archiveKey {
			continue
		}
		rf := row.EffectiveFrom.UTC()
		if !rf.IsZero() && rf.Before(candidate.EffectiveFrom) {
			if row.EffectiveTo == nil || row.EffectiveTo.UTC().After(candidate.EffectiveFrom) {
				capAt := candidate.EffectiveFrom.UTC()
				updatedRow := row
				updatedRow.EffectiveTo = &capAt
				updatedRow.Enabled = false
				tightenedPriorVersions = append(tightenedPriorVersions, updatedRow)
			}
		}
	}

	if beforeWrite != nil {
		if err := beforeWrite(candidate); err != nil {
			return gen.PriceListEntry{}, err
		}
	}

	if err := catalog.UpsertPrice(ctx, archived); err != nil {
		return gen.PriceListEntry{}, err
	}
	for _, row := range tightenedPriorVersions {
		if err := catalog.UpsertPrice(ctx, row); err != nil {
			return gen.PriceListEntry{}, err
		}
	}
	if err := catalog.UpsertPrice(ctx, candidate); err != nil {
		return gen.PriceListEntry{}, err
	}

	pv := priorVer
	ak := archiveKey
	prevVersion = &pv
	prevEffTo = &closedAt
	archivedKey = &ak

	out := priceEntryToGen(candidate)
	out.PreviousRateCardVersion = prevVersion
	out.PreviousEffectiveTo = prevEffTo
	out.ArchivedModelKey = archivedKey
	return out, nil
}

func resolveNextRateCardVersion(
	requested string,
	allRows []ports.PriceEntry,
	usedVersions map[string]struct{},
	usedTags map[string]struct{},
	existingByModel map[string]ports.PriceEntry,
	canonicalModel string,
) string {
	req := strings.TrimSpace(requested)
	if len(allRows) == 0 {
		if req != "" {
			return req
		}
		return "v1"
	}

	isUsed := func(v string) bool {
		if _, ok := usedVersions[v]; ok {
			return true
		}
		tag := sanitizeVersionTag(v)
		if _, ok := usedTags[tag]; ok {
			return true
		}
		if _, ok := existingByModel[fmt.Sprintf("%s@%s", canonicalModel, tag)]; ok {
			return true
		}
		if _, ok := existingByModel[fmt.Sprintf("%s@%s%s", canonicalModel, tag, stagedDisabledSuffix)]; ok {
			return true
		}
		return false
	}

	if req != "" && !isUsed(req) {
		return req
	}

	seed := highestExistingVersion(allRows, canonicalModel+"@")
	next := nextRateCardVersion(seed)
	for isUsed(next) {
		next = nextRateCardVersion(next)
	}
	return next
}

func highestExistingVersion(rows []ports.PriceEntry, versionedPrefix string) string {
	best := "v1"
	bestPrefix := "v"
	bestNum := 0
	hasNumeric := false

	consider := func(raw string) {
		ver := strings.TrimSpace(raw)
		if ver == "" {
			return
		}
		if m := trailingDigitsRE.FindStringSubmatch(ver); len(m) == 3 {
			if n, err := strconv.Atoi(m[2]); err == nil {
				if !hasNumeric || n > bestNum || (n == bestNum && m[1] > bestPrefix) {
					hasNumeric = true
					bestNum = n
					bestPrefix = m[1]
					best = ver
				}
				return
			}
		}
		if !hasNumeric && ver > best {
			best = ver
		}
	}

	for _, r := range rows {
		ver := strings.TrimSpace(r.RateCardVersion)
		if ver == "" {
			ver = "v1"
		}
		consider(ver)
		if versionedPrefix != "" && strings.HasPrefix(r.Model, versionedPrefix) {
			consider(strings.TrimSuffix(strings.TrimPrefix(r.Model, versionedPrefix), stagedDisabledSuffix))
		}
	}
	return best
}

func uniqueStagedKey(canonicalModel, version string, ts time.Time, disabled bool, existing map[string]ports.PriceEntry) string {
	if !disabled {
		return uniqueVersionedKey(canonicalModel, version, ts, existing)
	}
	base := fmt.Sprintf("%s@%s%s", canonicalModel, sanitizeVersionTag(version), stagedDisabledSuffix)
	if _, exists := existing[base]; !exists {
		return base
	}
	baseNoSuffix := fmt.Sprintf("%s@%s", canonicalModel, sanitizeVersionTag(version))
	key := fmt.Sprintf("%s@%d%s", baseNoSuffix, ts.UTC().UnixNano(), stagedDisabledSuffix)
	for suffix := 1; ; suffix++ {
		if _, exists := existing[key]; !exists {
			return key
		}
		key = fmt.Sprintf("%s@%d-%d%s", baseNoSuffix, ts.UTC().UnixNano(), suffix, stagedDisabledSuffix)
	}
}

func uniqueVersionedKey(canonicalModel, version string, ts time.Time, existing map[string]ports.PriceEntry) string {
	base := fmt.Sprintf("%s@%s", canonicalModel, sanitizeVersionTag(version))
	if _, exists := existing[base]; !exists {
		return base
	}
	key := fmt.Sprintf("%s@%d", base, ts.UTC().UnixNano())
	for suffix := 1; ; suffix++ {
		if _, exists := existing[key]; !exists {
			return key
		}
		key = fmt.Sprintf("%s@%d-%d", base, ts.UTC().UnixNano(), suffix)
	}
}

// --- Authorization, idempotency, forwarding, sync, audit, logging helpers ---

// authorizeProtected enforces authentication and Casbin authorization
// fail-closed on protected platform endpoints (never defaulting missing
// principals to "system" or an unauthenticated account ID).
//
// Platform staff hold `role:operator` in the wildcard PlatformDomain (`*`) and
// may authenticate with or without a tenant AccountID. When the tenant domain
// does not grant `(obj, act)`, authorizeProtected also evaluates the wildcard
// PlatformDomain (`*`).
func (h *Handler) authorizeProtected(w http.ResponseWriter, r *http.Request, obj, act string) (authzenforcer.Principal, bool) {
	ctx := r.Context()
	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.Subject) == "" {
		h.logOutcome(ctx, "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return authzenforcer.Principal{}, false
	}

	if h == nil || h.enforcer == nil {
		h.logOutcome(ctx, "enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return authzenforcer.Principal{}, false
	}

	// Enforce cross-tenant isolation when invoked directly (e.g. local routes)
	// without upstream enforcer middleware.
	if targetAcct := targetAccountFromRequest(r); targetAcct != "" && !principalMatchesAccount(principal, targetAcct) {
		platformAllowed, err := h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, obj, act)
		if err != nil {
			h.logOutcome(ctx, "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return authzenforcer.Principal{}, false
		}
		if !platformAllowed {
			h.recordPlatformAuthzRefusal(ctx, principal, obj, act, "cross_tenant")
			h.logOutcome(ctx, "cross_tenant_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
			return authzenforcer.Principal{}, false
		}
		return principal, true
	}

	allowed := false
	dom := strings.TrimSpace(principal.Domain())
	if dom != "" && dom != authzenforcer.PlatformDomain {
		var err error
		allowed, err = h.enforcer.Enforce(ctx, principal.Subject, dom, obj, act)
		if err != nil {
			h.logOutcome(ctx, "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return authzenforcer.Principal{}, false
		}
	}
	if !allowed {
		var err error
		allowed, err = h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, obj, act)
		if err != nil {
			h.logOutcome(ctx, "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return authzenforcer.Principal{}, false
		}
	}
	if !allowed {
		h.recordPlatformAuthzRefusal(ctx, principal, obj, act, "forbidden")
		h.logOutcome(ctx, "forbidden")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return authzenforcer.Principal{}, false
	}

	return principal, true
}

func (h *Handler) requireAuthzMiddleware(obj, act string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := h.authorizeProtected(w, r, obj, act); !ok {
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func targetAccountFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if hdr := strings.TrimSpace(r.Header.Get(authzenforcer.HeaderTargetAccount)); hdr != "" {
		return hdr
	}
	if r.URL != nil {
		q := r.URL.Query()
		if v := strings.TrimSpace(q.Get("account_id")); v != "" {
			return v
		}
		if v := strings.TrimSpace(q.Get("account")); v != "" {
			return v
		}
	}
	return ""
}

func principalMatchesAccount(p authzenforcer.Principal, targetRaw string) bool {
	target := strings.TrimSpace(targetRaw)
	if target == "" {
		return true
	}
	target = strings.TrimSpace(strings.TrimPrefix(target, authzenforcer.AccountDomainPrefix))
	if p.AccountID != "" && strings.EqualFold(target, p.AccountID) {
		return true
	}
	if p.AccountSlug != "" && strings.EqualFold(target, p.AccountSlug) {
		return true
	}
	return false
}

// effectiveAccountID returns the authenticated account scope for audit rows,
// idempotency keys, and sync commands AFTER authorizeProtected has succeeded.
// Platform-wide operators authorized via PlatformDomain ("*") without a tenant
// AccountID record under platformAuditAccountID.
func effectiveAccountID(ctx context.Context, principal authzenforcer.Principal) string {
	if acct := strings.TrimSpace(principal.AccountID); acct != "" {
		return acct
	}
	if acct, err := ports.RequireAccount(ctx); err == nil && strings.TrimSpace(acct) != "" {
		return strings.TrimSpace(acct)
	}
	return platformAuditAccountID
}

func (h *Handler) putPlanWithAuditRollback(ctx context.Context, principal authzenforcer.Principal, id string, plan computers.Plan) error {
	prior, priorErr := h.plans.Get(ctx, id)
	existed := priorErr == nil
	if priorErr != nil && !errors.Is(priorErr, ports.ErrNotFound) {
		return priorErr
	}
	if err := h.plans.Put(ctx, plan); err != nil {
		return err
	}
	if err := h.recordAuditWith(ctx, h.auditor, principal, "platform.plan.put", "plan:"+id, "allow"); err != nil {
		if existed {
			_ = h.plans.Put(ctx, prior)
		} else {
			_ = h.plans.Delete(ctx, id)
		}
		return fmt.Errorf("audit plan put: %w", err)
	}
	return nil
}

func (h *Handler) putVersionPolicyWithAuditRollback(ctx context.Context, principal authzenforcer.Principal, plat portprodcap.Platform, pol portprodcap.ClientVersionPolicy) error {
	prior, priorErr := h.versionPolicies.GetPolicy(ctx, plat)
	existed := priorErr == nil
	if priorErr != nil && !errors.Is(priorErr, ports.ErrNotFound) {
		return priorErr
	}
	if existed {
		if err := h.versionPolicies.UpsertPolicy(ctx, pol); err != nil {
			return err
		}
		if err := h.recordAuditWith(ctx, h.auditor, principal, "platform.version_policy.put", "client_version_policy:"+string(plat), "allow"); err != nil {
			_ = h.versionPolicies.UpsertPolicy(ctx, prior)
			return fmt.Errorf("audit version policy put: %w", err)
		}
		return nil
	}
	// VersionPolicyStore has no DeletePolicy method; for net-new inserts on
	// non-transactional stores, append audit first so an audit failure never
	// leaves an un-deletable row behind.
	if err := h.recordAuditWith(ctx, h.auditor, principal, "platform.version_policy.put", "client_version_policy:"+string(plat), "allow"); err != nil {
		return fmt.Errorf("audit version policy put: %w", err)
	}
	return h.versionPolicies.UpsertPolicy(ctx, pol)
}

func (h *Handler) putDirectoryEntryWithAuditRollback(ctx context.Context, principal authzenforcer.Principal, id string, entry prodcapstore.KnownConnectorEntry) error {
	prior, priorErr := h.directory.Get(ctx, id)
	existed := priorErr == nil
	if priorErr != nil && !errors.Is(priorErr, ports.ErrNotFound) {
		return priorErr
	}
	if err := h.directory.Put(ctx, entry); err != nil {
		return err
	}
	if err := h.recordAuditWith(ctx, h.auditor, principal, "platform.directory_entry.put", "directory_entry:"+id, "allow"); err != nil {
		if existed {
			_ = h.directory.Put(ctx, prior)
		} else {
			_ = h.directory.Delete(ctx, id)
		}
		return fmt.Errorf("audit directory entry put: %w", err)
	}
	return nil
}

func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, principal authzenforcer.Principal, next http.HandlerFunc) {
	if h == nil || h.idempotency == nil {
		next(w, r)
		return
	}
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" {
		next(w, r)
		return
	}

	if strings.TrimSpace(principal.Subject) == "" {
		h.logOutcome(r.Context(), "unauthenticated")
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return
	}
	acctID := effectiveAccountID(r.Context(), principal)

	reqCtx := ports.WithAccount(r.Context(), acctID)
	trimmedKey, valid := validateRawIdempotencyKey(rawKey)
	if !valid {
		// Delegate malformed keys unmodified so httpx.IdempotencyMiddleware emits
		// its canonical 400 Problem with /header/Idempotency-Key pointer.
		h.idempotency.Middleware(next).ServeHTTP(w, r.WithContext(reqCtx))
		return
	}

	origURL := r.URL
	idemReq := r.Clone(reqCtx)
	idemReq.Header = r.Header.Clone()
	idemReq.Header.Set(httpx.HeaderIdempotencyKey, scopedIdempotencyKey(principal.Subject, trimmedKey))

	if deviceID := targetDeviceID(r); deviceID != "" && idemReq.URL != nil {
		urlCopy := *idemReq.URL
		// Use a NUL separator so no caller-controlled path or query string can
		// ever collide with the X-Hugo-Device scoping component.
		urlCopy.Path = origURL.Path + "\x00device=" + deviceID
		idemReq.URL = &urlCopy
	}

	h.idempotency.Middleware(http.HandlerFunc(func(rw http.ResponseWriter, innerReq *http.Request) {
		restored := innerReq.Clone(innerReq.Context())
		restored.URL = origURL
		restored.Header = innerReq.Header.Clone()
		restored.Header.Set(httpx.HeaderIdempotencyKey, rawKey)
		next(rw, restored)
	})).ServeHTTP(w, idemReq)
}

func validateRawIdempotencyKey(raw string) (string, bool) {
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

func scopedIdempotencyKey(subject, rawKey string) string {
	sum := sha256.Sum256([]byte("platform\x00" + strings.TrimSpace(subject) + "\x00" + rawKey))
	return hex.EncodeToString(sum[:])
}

func targetDeviceID(r *http.Request) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get(HeaderTargetDevice))
}

func (h *Handler) maybeForwardRead(w http.ResponseWriter, r *http.Request) bool {
	deviceID := targetDeviceID(r)
	if deviceID == "" {
		return false
	}
	if h == nil || h.forwarder == nil {
		h.logOutcome(r.Context(), "bot_offline")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		return true
	}
	if err := h.forwarder.Forward(w, r, deviceID); err != nil {
		h.logOutcome(r.Context(), "forward_error")
		httpx.FromError(w, r, err)
	} else {
		h.logOutcome(r.Context(), "forwarded")
	}
	return true
}

func isValidSyncAccountID(acct string) bool {
	acct = strings.TrimSpace(acct)
	return acct != "" && acct != platformAuditAccountID
}

func canonicalULIDAccountID(raw string) (string, bool) {
	upper := strings.ToUpper(strings.TrimSpace(raw))
	if upper == "" || upper == platformAuditAccountID || !corestore.IsValidULID(upper) {
		return "", false
	}
	return upper, true
}

// resolveDeviceSyncAccount resolves the owning tenant account ID for a
// cloud-to-bot sync command. Precedence:
//  1. Explicit target account from request header/query (X-Hugo-Account /
//     account_id / account), resolving account slugs and case-insensitive ULIDs
//     via AccountLookup when wired (failing closed on unknown accounts), or
//     matching the authenticated principal / canonical Crockford Base32 ULID.
//  2. Owning account_id of deviceID looked up via DeviceAccountLookup (`devices`).
//  3. Authenticated principal.AccountID or non-sentinel account bound to ctx.
//
// Never falls back to platformAuditAccountID so bot commands are never queued
// under the non-existent sentinel account (including under Idempotency-Key).
func (h *Handler) resolveDeviceSyncAccount(r *http.Request, principal authzenforcer.Principal, deviceID string) string {
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}

	if target := targetAccountFromRequest(r); target != "" {
		normalized := strings.TrimSpace(strings.TrimPrefix(target, authzenforcer.AccountDomainPrefix))
		if normalized == "" {
			return ""
		}
		if h != nil && h.accountLookup != nil {
			lookupKey := normalized
			if upper, ok := canonicalULIDAccountID(normalized); ok {
				lookupKey = upper
			}
			if resolved, err := h.accountLookup(ctx, lookupKey); err == nil && isValidSyncAccountID(resolved) {
				if upper, ok := canonicalULIDAccountID(resolved); ok {
					return upper
				}
				return strings.TrimSpace(resolved)
			}
			if principalMatchesAccount(principal, normalized) && isValidSyncAccountID(principal.AccountID) {
				if upper, ok := canonicalULIDAccountID(principal.AccountID); ok {
					return upper
				}
				return strings.TrimSpace(principal.AccountID)
			}
			return ""
		}
		if principalMatchesAccount(principal, normalized) && isValidSyncAccountID(principal.AccountID) {
			if upper, ok := canonicalULIDAccountID(principal.AccountID); ok {
				return upper
			}
			return strings.TrimSpace(principal.AccountID)
		}
		if upper, ok := canonicalULIDAccountID(normalized); ok {
			return upper
		}
		return ""
	}

	if h != nil && h.deviceAccountLookup != nil {
		if ownerAcct, err := h.deviceAccountLookup(ctx, strings.TrimSpace(deviceID)); err == nil && isValidSyncAccountID(ownerAcct) {
			return strings.TrimSpace(ownerAcct)
		}
	}

	if acct := strings.TrimSpace(principal.AccountID); isValidSyncAccountID(acct) {
		return acct
	}
	if acct, err := ports.RequireAccount(ctx); err == nil && isValidSyncAccountID(acct) {
		return strings.TrimSpace(acct)
	}
	return ""
}

// enqueueDeviceSync enqueues an asynchronous cloud-to-bot sync command for
// deviceID after the canonical cloud PostgreSQL mutation and audit row have
// succeeded. Callers always return the OpenAPI-documented 200 typed schema.
func (h *Handler) enqueueDeviceSync(
	r *http.Request,
	principal authzenforcer.Principal,
	deviceID string,
	cmdType string,
	payload any,
) {
	if h == nil || h.commands == nil || strings.TrimSpace(deviceID) == "" {
		return
	}
	if strings.TrimSpace(principal.Subject) == "" {
		return
	}
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	acctID := h.resolveDeviceSyncAccount(r, principal, deviceID)
	if acctID == "" {
		h.logOutcome(ctx, "sync_command_missing_account")
		return
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		h.logOutcome(ctx, "sync_command_marshal_error")
		return
	}
	if _, err := h.commands.Enqueue(ports.WithAccount(ctx, acctID), deviceID, cmdType, encoded); err != nil {
		h.logOutcome(ctx, "sync_command_enqueue_error")
		return
	}
	h.logOutcome(ctx, "sync_command_queued")
}

func (h *Handler) recordAuditWith(
	ctx context.Context,
	auditor AuditAppender,
	principal authzenforcer.Principal,
	action string,
	target string,
	outcome string,
) error {
	if auditor == nil {
		return errors.New("audit log unavailable")
	}
	actor := actorFromPrincipal(principal)
	if actor == "" {
		return errors.New("authenticated actor is required for audit")
	}
	acctID := effectiveAccountID(ctx, principal)

	kind := string(ports.ActionKindAccountSetting)
	tgt := target
	ev := approvals.AuditEvent{
		AccountID: acctID,
		At:        h.clock.Now().UTC(),
		Actor:     actor,
		Action:    action,
		Kind:      &kind,
		Target:    &tgt,
		Outcome:   outcome,
	}
	_, err := auditor.Append(ports.WithAccount(ctx, acctID), ev)
	return err
}

func (h *Handler) logOutcome(ctx context.Context, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	acctID := ""
	if acct, err := ports.RequireAccount(ctx); err == nil {
		acctID = acct
	} else if p, ok := authzenforcer.PrincipalFromContext(ctx); ok {
		acctID = p.AccountID
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", acctID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func actorFromPrincipal(p authzenforcer.Principal) string {
	if s := strings.TrimSpace(p.Subject); s != "" {
		return s
	}
	if s := strings.TrimSpace(p.UserID); s != "" {
		return s
	}
	return ""
}

// --- Validation & mapping helpers ---

func readBodyBytes(r *http.Request) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, errors.New("request body is required")
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxRequestBodyBytes {
		return nil, &http.MaxBytesError{Limit: maxRequestBodyBytes}
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("request body must not be empty")
	}
	return data, nil
}

func decodeStrictJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("malformed JSON body: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

func validatePlanID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" || len(id) > maxPlanIDLen || !planIDPattern.MatchString(id) {
		return "", &httpx.FieldError{
			Field:   "/planId",
			Message: "planId must be 1 to 64 lowercase alphanumeric, underscore, or hyphen characters",
		}
	}
	return id, nil
}

func validatePutPlanRequest(id string, req gen.PutPlanRequest) (computers.Plan, error) {
	if req.Name == nil || strings.TrimSpace(*req.Name) == "" {
		return computers.Plan{}, &httpx.FieldError{
			Field:   "/name",
			Message: "name is required",
		}
	}
	name := strings.TrimSpace(*req.Name)
	if len(name) > maxPlanNameLen {
		return computers.Plan{}, &httpx.FieldError{
			Field:   "/name",
			Message: fmt.Sprintf("name must be at most %d characters", maxPlanNameLen),
		}
	}
	if req.Entitlements == nil {
		return computers.Plan{}, &httpx.FieldError{
			Field:   "/entitlements",
			Message: "entitlements object is required",
		}
	}
	entitlements := *req.Entitlements
	if entitlements == nil {
		entitlements = map[string]any{}
	}
	if corestore.IsBlockedPlanID(id) {
		if err := validateBlockedPutPlanEntitlements(id, entitlements); err != nil {
			return computers.Plan{}, err
		}
		// Stamp top-level keys read by computerPlanToPlatformPlan,
		// lookupPlanCloudInference, and entitlements.parsePlanEntitlements so
		// omitted fields never fall back to permissive defaults.
		entitlements["status"] = string(gen.PlatformPlanStatusActive)
		entitlements["is_public"] = false
		entitlements["is_default"] = false
		entitlements["is_system"] = true
		entitlements["system_protected"] = true
		entitlements["hugo_inference_enabled"] = false
		entitlements["max_bots"] = 0
		entitlements["max_companions"] = 0
		entitlements["max_always_on"] = 0
		entitlements["computer_hours_per_mo"] = 0
		entitlements["max_routines_per_bot"] = 0
		entitlements["storage_gb"] = 0
		entitlements["monthly_token_limit"] = 0
		entitlements["monthly_spend_limit_usd"] = 0
		entitlements["inference_credit_usd"] = 0
		entitlements["allowed_sizes"] = []string{}
		entitlements["allowed_providers"] = []string{}
		entitlements["cloud_inference_models"] = []string{}
		delete(entitlements, "_meta")
	}
	rawEntitlements, err := json.Marshal(entitlements)
	if err != nil {
		return computers.Plan{}, &httpx.FieldError{
			Field:   "/entitlements",
			Message: "entitlements must be a valid JSON object",
		}
	}
	return computers.Plan{
		ID:           id,
		Name:         name,
		Entitlements: computers.JSON(rawEntitlements),
	}, nil
}

func validateBlockedPutPlanEntitlements(id string, entitlements map[string]any) error {
	checkMetaBoolFalse := func(m map[string]any, key, pointer string) error {
		if raw, exists := m[key]; exists {
			if b, ok := raw.(bool); ok && !b {
				return &httpx.FieldError{
					Field:   pointer,
					Message: fmt.Sprintf("system-protected plan %q cannot clear %s", id, key),
				}
			}
		}
		return nil
	}
	checkMetaBoolTrueDisallowed := func(m map[string]any, key, pointer string) error {
		if raw, exists := m[key]; exists {
			if b, ok := raw.(bool); ok && b {
				return &httpx.FieldError{
					Field:   pointer,
					Message: fmt.Sprintf("system-protected plan %q cannot enable %s", id, key),
				}
			}
		}
		return nil
	}
	checkStatus := func(m map[string]any) error {
		if raw, exists := m["status"]; exists {
			if s, ok := raw.(string); ok && strings.EqualFold(strings.TrimSpace(s), string(gen.PlatformPlanStatusArchived)) {
				return fmt.Errorf("%w: system-protected plan %q cannot be archived", ports.ErrConflict, id)
			}
		}
		return nil
	}

	if err := checkStatus(entitlements); err != nil {
		return err
	}
	if err := checkMetaBoolFalse(entitlements, "system_protected", "/entitlements/system_protected"); err != nil {
		return err
	}
	if err := checkMetaBoolFalse(entitlements, "is_system", "/entitlements/is_system"); err != nil {
		return err
	}
	if err := checkMetaBoolTrueDisallowed(entitlements, "is_public", "/entitlements/is_public"); err != nil {
		return err
	}
	if err := checkMetaBoolTrueDisallowed(entitlements, "is_default", "/entitlements/is_default"); err != nil {
		return err
	}
	if err := checkMetaBoolTrueDisallowed(entitlements, "hugo_inference_enabled", "/entitlements/hugo_inference_enabled"); err != nil {
		return err
	}
	if meta, ok := entitlements["_meta"].(map[string]any); ok && meta != nil {
		if err := checkStatus(meta); err != nil {
			return err
		}
		if err := checkMetaBoolFalse(meta, "system_protected", "/entitlements/_meta/system_protected"); err != nil {
			return err
		}
		if err := checkMetaBoolTrueDisallowed(meta, "is_public", "/entitlements/_meta/is_public"); err != nil {
			return err
		}
		if err := checkMetaBoolTrueDisallowed(meta, "is_default", "/entitlements/_meta/is_default"); err != nil {
			return err
		}
	}

	for _, numKey := range []string{
		"max_bots",
		"max_companions",
		"max_always_on",
		"computer_hours_per_mo",
		"max_routines_per_bot",
		"storage_gb",
		"monthly_token_limit",
		"monthly_spend_limit_usd",
		"inference_credit_usd",
	} {
		if raw, exists := entitlements[numKey]; exists {
			if n, ok := raw.(float64); ok && n > 0 {
				return &httpx.FieldError{
					Field:   "/entitlements/" + numKey,
					Message: "system-protected blocked plan must keep compute, bot, companion, routine, storage, and inference quotas disabled",
				}
			}
		}
	}
	for _, listKey := range []string{"allowed_sizes", "allowed_providers", "cloud_inference_models"} {
		if raw, exists := entitlements[listKey]; exists {
			if items, ok := raw.([]any); ok && len(items) > 0 {
				return &httpx.FieldError{
					Field:   "/entitlements/" + listKey,
					Message: "system-protected blocked plan must keep allowed sizes, providers, and inference models empty",
				}
			}
		}
	}
	return nil
}

func validatePutVersionPolicyRequest(
	plat portprodcap.Platform,
	req gen.PutClientVersionPolicyRequest,
	updatedBy string,
	now time.Time,
	allowLoopbackHTTP bool,
) (portprodcap.ClientVersionPolicy, error) {
	if req.MinSupportedVersion == nil || strings.TrimSpace(*req.MinSupportedVersion) == "" {
		return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
			Field:   "/min_supported_version",
			Message: "min_supported_version is required",
		}
	}
	minVer := strings.TrimSpace(*req.MinSupportedVersion)
	if _, err := portprodcap.CompareVersions(minVer, minVer); err != nil {
		return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
			Field:   "/min_supported_version",
			Message: "min_supported_version must be a valid semantic or 4-tuple version",
		}
	}

	if req.RecommendedVersion == nil || strings.TrimSpace(*req.RecommendedVersion) == "" {
		return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
			Field:   "/recommended_version",
			Message: "recommended_version is required",
		}
	}
	recVer := strings.TrimSpace(*req.RecommendedVersion)
	if _, err := portprodcap.CompareVersions(recVer, recVer); err != nil {
		return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
			Field:   "/recommended_version",
			Message: "recommended_version must be a valid semantic or 4-tuple version",
		}
	}

	cmp, err := portprodcap.CompareVersions(minVer, recVer)
	if err != nil || cmp > 0 {
		return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
			Field:   "/min_supported_version",
			Message: "min_supported_version cannot exceed recommended_version",
		}
	}

	if req.UpdateUrl == nil || strings.TrimSpace(*req.UpdateUrl) == "" {
		return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
			Field:   "/update_url",
			Message: "update_url is required",
		}
	}
	updateURL := strings.TrimSpace(*req.UpdateUrl)
	if !isValidVersionPolicyURL(updateURL, allowLoopbackHTTP) {
		return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
			Field:   "/update_url",
			Message: "update_url must be a valid https URL (max 2048 characters, no embedded credentials)",
		}
	}

	releaseNotesURL := ""
	if req.ReleaseNotesUrl != nil && strings.TrimSpace(*req.ReleaseNotesUrl) != "" {
		releaseNotesURL = strings.TrimSpace(*req.ReleaseNotesUrl)
		if !isValidVersionPolicyURL(releaseNotesURL, allowLoopbackHTTP) {
			return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
				Field:   "/release_notes_url",
				Message: "release_notes_url must be a valid https URL (max 2048 characters, no embedded credentials)",
			}
		}
	}

	message := ""
	if req.Message != nil {
		message = strings.TrimSpace(*req.Message)
		if len(message) > maxMessageLen {
			return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
				Field:   "/message",
				Message: fmt.Sprintf("message must be at most %d characters", maxMessageLen),
			}
		}
	}

	forceUpdate := false
	if req.ForceUpdate != nil {
		forceUpdate = *req.ForceUpdate
	}
	actor := strings.TrimSpace(updatedBy)
	if actor == "" {
		return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
			Field:   "/updated_by",
			Message: "updated_by actor is required",
		}
	}

	return portprodcap.ClientVersionPolicy{
		Platform:            plat,
		MinSupportedVersion: minVer,
		RecommendedVersion:  recVer,
		ForceUpdate:         forceUpdate,
		UpdateURL:           updateURL,
		ReleaseNotesURL:     releaseNotesURL,
		Message:             message,
		UpdatedBy:           actor,
		UpdatedAt:           now.UTC(),
	}, nil
}

func validatePutDirectoryEntryRequest(
	id string,
	req gen.PutKnownDirectoryEntryRequest,
	now time.Time,
	allowLoopbackHTTP bool,
) (prodcapstore.KnownConnectorEntry, []string, error) {
	if req.DomainPattern == nil || strings.TrimSpace(*req.DomainPattern) == "" {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/domain_pattern",
			Message: "domain_pattern is required",
		}
	}
	domainPattern := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(*req.DomainPattern), "."))
	if len(domainPattern) > maxShortFieldLen {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/domain_pattern",
			Message: "domain_pattern is too long",
		}
	}

	if req.VendorName == nil || strings.TrimSpace(*req.VendorName) == "" {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/vendor_name",
			Message: "vendor_name is required",
		}
	}
	vendorName := strings.TrimSpace(*req.VendorName)
	if len(vendorName) > maxShortFieldLen {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/vendor_name",
			Message: "vendor_name is too long",
		}
	}

	if req.ConnectorKind == nil || !portprodcap.ConnectorKind(strings.TrimSpace(*req.ConnectorKind)).Valid() {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/connector_kind",
			Message: "connector_kind must be one of mcp, openapi, a2a, top20",
		}
	}
	connectorKind := strings.TrimSpace(*req.ConnectorKind)

	if req.EndpointUrl == nil || strings.TrimSpace(*req.EndpointUrl) == "" {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/endpoint_url",
			Message: "endpoint_url is required",
		}
	}
	endpointURL := strings.TrimSpace(*req.EndpointUrl)
	if !isValidConnectorEndpointURL(endpointURL, allowLoopbackHTTP) {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/endpoint_url",
			Message: "endpoint_url must be a valid https or stdio URI (max 2048 characters, no embedded credentials)",
		}
	}

	if req.Transport == nil || !portprodcap.ConnectorTransport(strings.TrimSpace(*req.Transport)).Valid() {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/transport",
			Message: "transport must be one of streamable_http, sse, stdio",
		}
	}
	transport := strings.TrimSpace(*req.Transport)

	if req.AuthMethod == nil || !portprodcap.ConnectorAuthMethod(strings.TrimSpace(*req.AuthMethod)).Valid() {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/auth_method",
			Message: "auth_method must be one of oauth21, api_key, oidc, none",
		}
	}
	authMethod := strings.TrimSpace(*req.AuthMethod)

	if req.TrustTier == nil || !portprodcap.ConnectorTrustTier(strings.TrimSpace(*req.TrustTier)).Valid() {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/trust_tier",
			Message: "trust_tier must be one of verified_first_party, verified_vendor, community",
		}
	}
	trustTier := strings.TrimSpace(*req.TrustTier)

	if req.Capabilities == nil {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/capabilities",
			Message: "capabilities array is required",
		}
	}
	if len(*req.Capabilities) > maxCapabilitiesLen {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/capabilities",
			Message: fmt.Sprintf("capabilities must contain at most %d items", maxCapabilitiesLen),
		}
	}
	caps := make([]string, 0, len(*req.Capabilities))
	for i, c := range *req.Capabilities {
		trimmed := strings.TrimSpace(c)
		if trimmed == "" {
			return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
				Field:   fmt.Sprintf("/capabilities/%d", i),
				Message: "capability entry must not be empty",
			}
		}
		caps = append(caps, trimmed)
	}
	capsRaw, err := json.Marshal(caps)
	if err != nil {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/capabilities",
			Message: "capabilities must be serializable JSON strings",
		}
	}

	if req.Signature == nil || strings.TrimSpace(*req.Signature) == "" {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/signature",
			Message: "signature is required",
		}
	}
	sig := strings.TrimSpace(*req.Signature)
	if len(sig) > maxSignatureLen {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/signature",
			Message: "signature exceeds maximum length",
		}
	}

	entry := prodcapstore.KnownConnectorEntry{
		ID:            id,
		DomainPattern: domainPattern,
		VendorName:    vendorName,
		ConnectorKind: connectorKind,
		EndpointURL:   endpointURL,
		Transport:     transport,
		AuthMethod:    authMethod,
		TrustTier:     trustTier,
		Capabilities:  prodcapstore.JSONText(capsRaw),
		Signature:     sig,
		UpdatedAt:     now.UTC(),
	}
	return entry, caps, nil
}

func validatePutPriceListRequest(req gen.PutPriceListEntryRequest, now time.Time) (ports.PriceEntry, bool, error) {
	if req.Model == nil || strings.TrimSpace(*req.Model) == "" {
		return ports.PriceEntry{}, false, &httpx.FieldError{
			Field:   "/model",
			Message: "model is required",
		}
	}
	model := strings.TrimSpace(*req.Model)
	if len(model) > maxModelKeyLen || strings.Contains(model, "@") {
		return ports.PriceEntry{}, false, &httpx.FieldError{
			Field:   "/model",
			Message: "model must be 1 to 128 characters and must not contain '@'",
		}
	}

	skuKind := ports.UsageKindLLM
	if req.SkuKind != nil && strings.TrimSpace(*req.SkuKind) != "" {
		skuKind = ports.UsageKind(strings.TrimSpace(*req.SkuKind))
		if !skuKind.Valid() {
			return ports.PriceEntry{}, false, &httpx.FieldError{
				Field:   "/sku_kind",
				Message: fmt.Sprintf("invalid sku_kind %q", *req.SkuKind),
			}
		}
	}

	unitKind := ports.UsageUnitToken
	if req.UnitKind != nil && strings.TrimSpace(*req.UnitKind) != "" {
		unitKind = ports.UsageUnitKind(strings.TrimSpace(*req.UnitKind))
		if !unitKind.Valid() {
			return ports.PriceEntry{}, false, &httpx.FieldError{
				Field:   "/unit_kind",
				Message: fmt.Sprintf("invalid unit_kind %q", *req.UnitKind),
			}
		}
	}

	provider := "hugo-cloud"
	if req.Provider != nil && strings.TrimSpace(*req.Provider) != "" {
		provider = strings.TrimSpace(*req.Provider)
	}
	upstreamModel := model
	if req.UpstreamModel != nil && strings.TrimSpace(*req.UpstreamModel) != "" {
		upstreamModel = strings.TrimSpace(*req.UpstreamModel)
	}

	nonNegFields := []struct {
		ptr     *int64
		pointer string
	}{
		{req.UnitPriceMicros, "/unit_price_micros"},
		{req.InputPerMtokMicros, "/input_per_mtok_micros"},
		{req.OutputPerMtokMicros, "/output_per_mtok_micros"},
		{req.CacheReadPerMtokMicros, "/cache_read_per_mtok_micros"},
		{req.CacheWritePerMtokMicros, "/cache_write_per_mtok_micros"},
		{req.ReasoningPerMtokMicros, "/reasoning_per_mtok_micros"},
		{req.EmbeddingPerMtokMicros, "/embedding_per_mtok_micros"},
		{req.AudioInPerMinMicros, "/audio_in_per_min_micros"},
		{req.AudioOutPerMinMicros, "/audio_out_per_min_micros"},
		{req.ImagePerUnitMicros, "/image_per_unit_micros"},
	}
	for _, f := range nonNegFields {
		if f.ptr != nil && *f.ptr < 0 {
			return ports.PriceEntry{}, false, &httpx.FieldError{
				Field:   f.pointer,
				Message: "rate must be greater than or equal to 0",
			}
		}
	}

	markupBPS := 0
	if req.MarkupBps != nil {
		if *req.MarkupBps < 0 {
			return ports.PriceEntry{}, false, &httpx.FieldError{
				Field:   "/markup_bps",
				Message: "markup_bps must be greater than or equal to 0",
			}
		}
		markupBPS = *req.MarkupBps
	}

	rateCardVersion := ""
	if req.RateCardVersion != nil {
		rateCardVersion = strings.TrimSpace(*req.RateCardVersion)
		if len(rateCardVersion) > maxPlanIDLen {
			return ports.PriceEntry{}, false, &httpx.FieldError{
				Field:   "/rate_card_version",
				Message: "rate_card_version is too long",
			}
		}
	}

	explicitFrom := false
	effectiveFrom := now.UTC()
	if req.EffectiveFrom != nil && !req.EffectiveFrom.IsZero() {
		effectiveFrom = req.EffectiveFrom.UTC()
		explicitFrom = true
	}

	var effectiveTo *time.Time
	if req.EffectiveTo != nil && !req.EffectiveTo.IsZero() {
		t := req.EffectiveTo.UTC()
		if !t.After(effectiveFrom) {
			return ports.PriceEntry{}, false, &httpx.FieldError{
				Field:   "/effective_to",
				Message: "effective_to must be strictly after effective_from",
			}
		}
		effectiveTo = &t
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	entry := ports.PriceEntry{
		Model:                   model,
		SKUKind:                 skuKind,
		Provider:                provider,
		UpstreamModel:           upstreamModel,
		UnitKind:                unitKind,
		UnitPriceMicros:         derefInt64(req.UnitPriceMicros),
		InputPerMTokMicros:      derefInt64(req.InputPerMtokMicros),
		OutputPerMTokMicros:     derefInt64(req.OutputPerMtokMicros),
		CacheReadPerMTokMicros:  derefInt64(req.CacheReadPerMtokMicros),
		CacheWritePerMTokMicros: derefInt64(req.CacheWritePerMtokMicros),
		ReasoningPerMTokMicros:  derefInt64(req.ReasoningPerMtokMicros),
		EmbeddingPerMTokMicros:  derefInt64(req.EmbeddingPerMtokMicros),
		AudioInPerMinMicros:     derefInt64(req.AudioInPerMinMicros),
		AudioOutPerMinMicros:    derefInt64(req.AudioOutPerMinMicros),
		ImagePerUnitMicros:      derefInt64(req.ImagePerUnitMicros),
		MarkupBPS:               markupBPS,
		RateCardVersion:         rateCardVersion,
		EffectiveFrom:           effectiveFrom,
		EffectiveTo:             effectiveTo,
		Enabled:                 enabled,
	}
	return entry, explicitFrom, nil
}

func planToGen(p computers.Plan) gen.Plan {
	entitlements := map[string]any{}
	if len(p.Entitlements) > 0 {
		_ = json.Unmarshal(p.Entitlements, &entitlements)
		if entitlements == nil {
			entitlements = map[string]any{}
		}
	}
	return gen.Plan{
		Id:           p.ID,
		Name:         p.Name,
		Entitlements: entitlements,
	}
}

func versionPolicyToGen(p portprodcap.ClientVersionPolicy) gen.ClientVersionPolicy {
	out := gen.ClientVersionPolicy{
		Platform:            gen.ClientPlatform(p.Platform),
		MinSupportedVersion: p.MinSupportedVersion,
		RecommendedVersion:  p.RecommendedVersion,
		ForceUpdate:         p.ForceUpdate,
		UpdateUrl:           p.UpdateURL,
		UpdatedAt:           p.UpdatedAt.UTC(),
	}
	if strings.TrimSpace(p.ReleaseNotesURL) != "" {
		rn := strings.TrimSpace(p.ReleaseNotesURL)
		out.ReleaseNotesUrl = &rn
	}
	if strings.TrimSpace(p.Message) != "" {
		msg := strings.TrimSpace(p.Message)
		out.Message = &msg
	}
	if strings.TrimSpace(p.UpdatedBy) != "" {
		ub := strings.TrimSpace(p.UpdatedBy)
		out.UpdatedBy = &ub
	}
	return out
}

func directoryEntryToGen(e prodcapstore.KnownConnectorEntry, caps []string) gen.KnownDirectoryEntry {
	if caps == nil {
		caps = []string{}
		if strings.TrimSpace(string(e.Capabilities)) != "" {
			_ = json.Unmarshal([]byte(e.Capabilities), &caps)
			if caps == nil {
				caps = []string{}
			}
		}
	}
	return gen.KnownDirectoryEntry{
		Id:            e.ID,
		DomainPattern: e.DomainPattern,
		VendorName:    e.VendorName,
		ConnectorKind: gen.KnownDirectoryEntryConnectorKind(e.ConnectorKind),
		EndpointUrl:   e.EndpointURL,
		Transport:     gen.KnownDirectoryEntryTransport(e.Transport),
		AuthMethod:    gen.KnownDirectoryEntryAuthMethod(e.AuthMethod),
		TrustTier:     gen.KnownDirectoryEntryTrustTier(e.TrustTier),
		Capabilities:  caps,
		Signature:     e.Signature,
		UpdatedAt:     e.UpdatedAt.UTC(),
	}
}

func priceEntryToGen(p ports.PriceEntry) gen.PriceListEntry {
	return gen.PriceListEntry{
		Model:                   p.Model,
		SkuKind:                 gen.PriceListEntrySkuKind(p.SKUKind),
		Provider:                p.Provider,
		UpstreamModel:           p.UpstreamModel,
		UnitKind:                gen.PriceListEntryUnitKind(p.UnitKind),
		UnitPriceMicros:         p.UnitPriceMicros,
		InputPerMtokMicros:      p.InputPerMTokMicros,
		OutputPerMtokMicros:     p.OutputPerMTokMicros,
		CacheReadPerMtokMicros:  p.CacheReadPerMTokMicros,
		CacheWritePerMtokMicros: p.CacheWritePerMTokMicros,
		ReasoningPerMtokMicros:  p.ReasoningPerMTokMicros,
		EmbeddingPerMtokMicros:  p.EmbeddingPerMTokMicros,
		AudioInPerMinMicros:     p.AudioInPerMinMicros,
		AudioOutPerMinMicros:    p.AudioOutPerMinMicros,
		ImagePerUnitMicros:      p.ImagePerUnitMicros,
		MarkupBps:               p.MarkupBPS,
		RateCardVersion:         p.RateCardVersion,
		EffectiveFrom:           p.EffectiveFrom.UTC(),
		EffectiveTo:             p.EffectiveTo,
		Enabled:                 p.Enabled,
	}
}

func scrubFleetReport(report *gen.FleetReport) {
	if report == nil {
		return
	}
	for i := range report.Services {
		if report.Services[i].Message != nil {
			scrubbed := strings.TrimSpace(app.ScrubText(*report.Services[i].Message))
			if scrubbed == "" {
				report.Services[i].Message = nil
			} else {
				report.Services[i].Message = &scrubbed
			}
		}
	}
	for i := range report.Runnerd {
		if report.Runnerd[i].Message != nil {
			scrubbed := strings.TrimSpace(app.ScrubText(*report.Runnerd[i].Message))
			if scrubbed == "" {
				report.Runnerd[i].Message = nil
			} else {
				report.Runnerd[i].Message = &scrubbed
			}
		}
	}
}

func writeFleetUnavailable(w http.ResponseWriter, r *http.Request) {
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusServiceUnavailable),
		Status:  http.StatusServiceUnavailable,
		Code:    fleet.CodeFleetUnavailable,
		Detail:  "fleet health prober unavailable",
		TraceID: httpx.TraceIDFromContext(r.Context()),
	})
}

func isValidVersionPolicyURL(raw string, allowLoopbackHTTP bool) bool {
	if len(raw) == 0 || len(raw) > maxURLLen || hasControlOrSpace(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		return allowLoopbackHTTP && isLoopbackHost(host)
	default:
		return false
	}
}

func isValidConnectorEndpointURL(raw string, allowLoopbackHTTP bool) bool {
	if len(raw) == 0 || len(raw) > maxURLLen || hasControlOrSpace(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return strings.TrimSpace(u.Hostname()) != ""
	case "http":
		return allowLoopbackHTTP && isLoopbackHost(strings.TrimSpace(u.Hostname()))
	case "stdio":
		return strings.TrimSpace(u.Host) != "" || strings.TrimSpace(u.Path) != ""
	default:
		return false
	}
}

func isLocalDevEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "local", "dev", "test":
		return true
	default:
		return false
	}
}

func isLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"
}

func hasControlOrSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func derefInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func nextRateCardVersion(prev string) string {
	trimmed := strings.TrimSpace(prev)
	if trimmed == "" {
		return "v2"
	}
	if m := trailingDigitsRE.FindStringSubmatch(trimmed); len(m) == 3 {
		if n, err := strconv.Atoi(m[2]); err == nil {
			return fmt.Sprintf("%s%d", m[1], n+1)
		}
	}
	return trimmed + ".2"
}

func sanitizeVersionTag(v string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_':
			return r
		default:
			return '_'
		}
	}, strings.TrimSpace(v))
	if clean == "" {
		return "v1"
	}
	return clean
}

func escapeSQLLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// --- DB-backed atomic plan, price catalog & transactional audit helpers ---

// NewAuditMirrorFunc mirrors metadata-only PlatformAdminAudit rows into the
// cloud `audit_events` hash chain using the active SQL transaction when inside
// platformadmin.Store.InSerializedTx so SQLite single-connection pools never
// deadlock and audit writes stay atomic.
func NewAuditMirrorFunc(paStore *platformadmin.Store, auditor AuditAppender, clk ports.Clock) platformsvc.MirrorAuditFunc {
	if paStore == nil || auditor == nil {
		return nil
	}
	auditDialect := approvals.DialectPostgres
	if paStore.Dialect() == platformadmin.DialectSQLite {
		auditDialect = approvals.DialectSQLite
	}
	return func(ctx context.Context, ev platformadmin.PlatformAdminAudit) error {
		kind := string(ports.ActionKindAccountSetting)
		tgt := ev.ResourceType + ":" + ev.ResourceID
		ae := approvals.AuditEvent{
			AccountID: platformAuditAccountID,
			At:        ev.At,
			Actor:     ev.Actor,
			Action:    ev.Action,
			Kind:      &kind,
			Target:    &tgt,
			Outcome:   ev.Outcome,
		}
		if paStore.InActiveTx(ctx) {
			if !paStore.HasTable(ctx, "audit_events") {
				return nil
			}
			txAud := &txAuditAppender{txDB: paStore.TxDB(ctx), dialect: auditDialect, clock: clk}
			_, err := txAud.Append(ports.WithAccount(ctx, platformAuditAccountID), ae)
			return err
		}
		_, err := auditor.Append(ports.WithAccount(ctx, platformAuditAccountID), ae)
		return err
	}
}

type txAuditAppender struct {
	txDB    *gorm.DB
	dialect approvals.Dialect
	clock   ports.Clock
}

func (a *txAuditAppender) Append(ctx context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return approvals.AuditEvent{}, err
	}
	acct = strings.TrimSpace(acct)
	if ev.AccountID != "" && strings.TrimSpace(ev.AccountID) != acct {
		return approvals.AuditEvent{}, ports.ErrConflict
	}
	if strings.TrimSpace(ev.Actor) == "" || strings.TrimSpace(ev.Action) == "" || strings.TrimSpace(ev.Outcome) == "" {
		return approvals.AuditEvent{}, fmt.Errorf("%w: audit event requires actor, action, and outcome", ports.ErrInvalidInput)
	}

	tx := a.txDB.WithContext(ctx)
	if a.dialect == approvals.DialectPostgres {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+acct).Error; err != nil {
			return approvals.AuditEvent{}, fmt.Errorf("platform: lock audit chain: %w", err)
		}
	}

	var tip struct {
		ID   string `gorm:"column:id"`
		Hash string `gorm:"column:hash"`
	}
	var (
		prevID   string
		hashPrev = approvals.GenesisHash
	)
	tipErr := tx.Table("audit_events").
		Select("id, hash").
		Where("account_id = ?", acct).
		Order("id DESC").
		Limit(1).
		Take(&tip).Error
	switch {
	case errors.Is(tipErr, gorm.ErrRecordNotFound):
	case tipErr != nil:
		return approvals.AuditEvent{}, fmt.Errorf("platform: read audit chain tip: %w", tipErr)
	default:
		prevID = strings.TrimSpace(tip.ID)
		hashPrev = tip.Hash
	}

	at := ev.At
	if at.IsZero() {
		clk := a.clock
		if clk == nil {
			clk = ports.RealClock{}
		}
		at = clk.Now()
	}
	at = at.UTC().Truncate(time.Microsecond)

	id := strings.TrimSpace(ev.ID)
	if id == "" {
		generated, genErr := approvals.NextMonotonicULID(at, prevID)
		if genErr != nil {
			return approvals.AuditEvent{}, genErr
		}
		id = generated
	} else if prevID != "" && id <= prevID {
		return approvals.AuditEvent{}, fmt.Errorf("%w: explicit audit event id %q must sort strictly after previous id %q", ports.ErrInvalidInput, id, prevID)
	}

	row := ev
	row.ID = id
	row.AccountID = acct
	row.At = at
	row.HashPrev = hashPrev
	row.Hash = approvals.ComputeAuditHash(hashPrev, row)

	if err := tx.Create(&row).Error; err != nil {
		return approvals.AuditEvent{}, fmt.Errorf("platform: append audit event: %w", err)
	}
	return row, nil
}

type dbPlanRepo struct {
	ports.PlanRepo[computers.Plan]
	db      *gorm.DB
	dialect computers.Dialect
	clock   ports.Clock
	logger  *slog.Logger
}

// planMutationAdvisoryLockKey is a fixed 64-bit PostgreSQL transaction-scoped
// advisory lock key serializing global subscription plan mutations (duplicate
// slug checks and single-default-per-kind swaps) across API replicas.
const planMutationAdvisoryLockKey int64 = 7384910256418293041

func (r *dbPlanRepo) RunPlanUpdateTx(
	ctx context.Context,
	fn func(txCtx context.Context, txPlans ports.PlanRepo[computers.Plan], txAuditor AuditAppender) error,
) error {
	return r.db.WithContext(ctx).Transaction(func(txDB *gorm.DB) error {
		if r.dialect == computers.DialectPostgres {
			if err := txDB.Exec("SELECT pg_advisory_xact_lock(?)", planMutationAdvisoryLockKey).Error; err != nil {
				return fmt.Errorf("platform: acquire plan mutation lock: %w", err)
			}
		}
		txCompStore, err := computers.NewStore(txDB, r.dialect, computers.WithLogger(r.logger))
		if err != nil {
			return err
		}
		auditDialect := approvals.DialectPostgres
		if r.dialect == computers.DialectSQLite {
			auditDialect = approvals.DialectSQLite
		}
		txAuditor := &txAuditAppender{txDB: txDB, dialect: auditDialect, clock: r.clock}
		return fn(ctx, txCompStore.Plans(), txAuditor)
	})
}

type dbVersionPolicyStore struct {
	portprodcap.VersionPolicyStore
	db      *gorm.DB
	dialect prodcapstore.Dialect
	clock   ports.Clock
	logger  *slog.Logger
}

func (s *dbVersionPolicyStore) RunVersionPolicyUpdateTx(
	ctx context.Context,
	fn func(txCtx context.Context, txPolicies portprodcap.VersionPolicyStore, txAuditor AuditAppender) error,
) error {
	return s.db.WithContext(ctx).Transaction(func(txDB *gorm.DB) error {
		txProdcap, err := prodcapstore.NewFromGORM(txDB, s.dialect, prodcapstore.WithLogger(s.logger), prodcapstore.WithClock(s.clock))
		if err != nil {
			return err
		}
		auditDialect := approvals.DialectPostgres
		if s.dialect == prodcapstore.DialectSQLite {
			auditDialect = approvals.DialectSQLite
		}
		txAuditor := &txAuditAppender{txDB: txDB, dialect: auditDialect, clock: s.clock}
		return fn(ctx, txProdcap.ClientVersionPolicies(), txAuditor)
	})
}

type dbDirectoryRepo struct {
	ports.Repo[prodcapstore.KnownConnectorEntry]
	db      *gorm.DB
	dialect prodcapstore.Dialect
	clock   ports.Clock
	logger  *slog.Logger
}

func (r *dbDirectoryRepo) RunDirectoryUpdateTx(
	ctx context.Context,
	fn func(txCtx context.Context, txDir ports.Repo[prodcapstore.KnownConnectorEntry], txAuditor AuditAppender) error,
) error {
	return r.db.WithContext(ctx).Transaction(func(txDB *gorm.DB) error {
		txProdcap, err := prodcapstore.NewFromGORM(txDB, r.dialect, prodcapstore.WithLogger(r.logger), prodcapstore.WithClock(r.clock))
		if err != nil {
			return err
		}
		auditDialect := approvals.DialectPostgres
		if r.dialect == prodcapstore.DialectSQLite {
			auditDialect = approvals.DialectSQLite
		}
		txAuditor := &txAuditAppender{txDB: txDB, dialect: auditDialect, clock: r.clock}
		return fn(ctx, txProdcap.KnownConnectorDirectory(), txAuditor)
	})
}

type dbPriceCatalog struct {
	ports.PriceCatalog
	db              *gorm.DB
	dialect         storebilling.Dialect
	clock           ports.Clock
	logger          *slog.Logger
	meterOpts       []meter.Option
	useTxAuditChain bool
}

func (c *dbPriceCatalog) nowUTC() time.Time {
	if c.clock != nil {
		return c.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func hasDueStagedWindow(entries []ports.PriceEntry, model string, now time.Time) bool {
	prefix := model + "@"
	var priorFrom time.Time
	hasPrior := false
	for _, e := range entries {
		if e.Model == model {
			priorFrom = e.EffectiveFrom.UTC()
			hasPrior = true
			break
		}
	}
	if !hasPrior {
		return false
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Model, prefix) {
			continue
		}
		rf := e.EffectiveFrom.UTC()
		if !rf.After(priorFrom) || rf.After(now) {
			continue
		}
		// Any staged window whose effective_from <= now is due — including bounded
		// windows whose effective_to already elapsed and scheduled retirements — so
		// prior is archived and never left open indefinitely.
		return true
	}
	return false
}

func lookupPriceWithPromotion(
	ctx context.Context,
	outer ports.PriceCatalog,
	raw ports.PriceCatalog,
	now time.Time,
	skuOrModel string,
	at time.Time,
) (ports.PriceEntry, error) {
	key := strings.TrimSpace(skuOrModel)
	if key != "" && !strings.Contains(key, "@") {
		if entries, err := raw.ListPrices(ctx); err == nil {
			if hasDueStagedWindow(entries, key, now) {
				_ = runSerializedPriceUpdate(ctx, outer, key, func(txCtx context.Context, txCatalog ports.PriceCatalog, _ AuditAppender, deleteModel func(string) error) error {
					_, pErr := promoteDueForModelLocked(txCtx, txCatalog, key, now, deleteModel)
					return pErr
				})
				entries, err = raw.ListPrices(ctx)
			}
			if err == nil && !at.IsZero() && at.UTC().After(now) {
				if matched, covered, active := resolveStagedWindowAt(entries, key, at.UTC()); covered {
					if !active {
						return ports.PriceEntry{}, ports.ErrPriceNotFound
					}
					return matched, nil
				}
			}
		}
	}
	return raw.LookupPrice(ctx, skuOrModel, at)
}

func listPricesWithPromotion(
	ctx context.Context,
	outer ports.PriceCatalog,
	raw ports.PriceCatalog,
	now time.Time,
) ([]ports.PriceEntry, error) {
	entries, err := raw.ListPrices(ctx)
	if err != nil {
		return nil, err
	}
	canonicalModels := make(map[string]struct{})
	for _, e := range entries {
		if idx := strings.IndexByte(e.Model, '@'); idx > 0 {
			canonicalModels[e.Model[:idx]] = struct{}{}
		}
	}
	promoted := false
	for model := range canonicalModels {
		if !hasDueStagedWindow(entries, model, now) {
			continue
		}
		var did bool
		_ = runSerializedPriceUpdate(ctx, outer, model, func(txCtx context.Context, txCatalog ports.PriceCatalog, _ AuditAppender, deleteModel func(string) error) error {
			var pErr error
			did, pErr = promoteDueForModelLocked(txCtx, txCatalog, model, now, deleteModel)
			return pErr
		})
		if did {
			promoted = true
		}
	}
	if promoted {
		return raw.ListPrices(ctx)
	}
	return entries, nil
}

type promotingPriceCatalog struct {
	ports.PriceCatalog
	clock ports.Clock
}

func (c *promotingPriceCatalog) nowUTC() time.Time {
	if c.clock != nil {
		return c.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *promotingPriceCatalog) LookupPrice(ctx context.Context, skuOrModel string, at time.Time) (ports.PriceEntry, error) {
	return lookupPriceWithPromotion(ctx, c, c.PriceCatalog, c.nowUTC(), skuOrModel, at)
}

func (c *promotingPriceCatalog) ListPrices(ctx context.Context) ([]ports.PriceEntry, error) {
	return listPricesWithPromotion(ctx, c, c.PriceCatalog, c.nowUTC())
}

func (c *dbPriceCatalog) LookupPrice(ctx context.Context, skuOrModel string, at time.Time) (ports.PriceEntry, error) {
	return lookupPriceWithPromotion(ctx, c, c.PriceCatalog, c.nowUTC(), skuOrModel, at)
}

func (c *dbPriceCatalog) ListPrices(ctx context.Context) ([]ports.PriceEntry, error) {
	return listPricesWithPromotion(ctx, c, c.PriceCatalog, c.nowUTC())
}

// resolveStagedWindowAt checks whether a staged future window for canonicalModel
// covers timestamp at (prior.EffectiveFrom < staged.EffectiveFrom <= at).
// When covered==true: active==true returns the resolved active PriceEntry,
// while active==false indicates the latest covering staged window is either
// scheduled disabled (retirement) or already expired at timestamp at, so
// callers must return ports.ErrPriceNotFound rather than falling back to prior.
func resolveStagedWindowAt(entries []ports.PriceEntry, canonicalModel string, at time.Time) (entry ports.PriceEntry, covered bool, active bool) {
	prefix := canonicalModel + "@"
	var priorFrom time.Time
	for _, e := range entries {
		if e.Model == canonicalModel {
			priorFrom = e.EffectiveFrom.UTC()
			break
		}
	}
	var best ports.PriceEntry
	for _, e := range entries {
		if !strings.HasPrefix(e.Model, prefix) {
			continue
		}
		rf := e.EffectiveFrom.UTC()
		if !rf.After(priorFrom) || at.Before(rf) {
			continue
		}
		if !covered || rf.After(best.EffectiveFrom.UTC()) {
			best = e
			covered = true
		}
	}
	if !covered {
		return ports.PriceEntry{}, false, false
	}
	if isStagedDisabledKey(best.Model) {
		return ports.PriceEntry{}, true, false
	}
	if best.EffectiveTo != nil && !at.Before(best.EffectiveTo.UTC()) {
		return ports.PriceEntry{}, true, false
	}
	best.Model = canonicalModel
	best.Enabled = true
	return best, true, true
}

func (c *dbPriceCatalog) RunPriceUpdateTx(
	ctx context.Context,
	model string,
	fn func(txCtx context.Context, txCatalog ports.PriceCatalog, txAuditor AuditAppender, deleteModel func(string) error) error,
) error {
	return c.db.WithContext(ctx).Transaction(func(txDB *gorm.DB) error {
		if c.dialect == storebilling.DialectPostgres {
			if err := txDB.Exec(
				`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`,
				"hugo:price_list:"+strings.TrimSpace(model),
			).Error; err != nil {
				return err
			}
			var locked []string
			likePattern := escapeSQLLike(model) + "@%"
			if err := txDB.Raw(
				`SELECT model FROM price_list WHERE model = ? OR model LIKE ? ESCAPE '\' FOR UPDATE`,
				model,
				likePattern,
			).Scan(&locked).Error; err != nil {
				return err
			}
		}

		txBillStore, err := storebilling.New(c.dialect, txDB, storebilling.WithClock(c.clock), storebilling.WithLogger(c.logger))
		if err != nil {
			return err
		}
		txMeter, err := meter.New(txBillStore, c.meterOpts...)
		if err != nil {
			return err
		}

		var txAuditor AuditAppender
		if c.useTxAuditChain {
			auditDialect := approvals.DialectPostgres
			if c.dialect == storebilling.DialectSQLite {
				auditDialect = approvals.DialectSQLite
			}
			txAuditor = &txAuditAppender{txDB: txDB, dialect: auditDialect, clock: c.clock}
		}

		deleteModel := func(m string) error {
			return txDB.WithContext(ctx).Where("model = ?", m).Delete(&meter.PriceListRow{}).Error
		}
		return fn(ctx, txMeter, txAuditor, deleteModel)
	})
}

// --- Server composition & hugo-cloud wire.go integration ---

type platformServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

// WrapServer composes h onto base so the seven platform operations are served
// by h while every other OpenAPI operation delegates to base (or gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newPlatformServer(base, h, nil)
	s.resolve()
	return s
}

func newPlatformServer(base gen.ServerInterface, h *Handler, a *app.App) *platformServer {
	if prev, ok := base.(*platformServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &platformServer{handler: h, base: base, app: a}
}

func (s *platformServer) resolve() {
	s.once.Do(func() {
		if s.handler != nil && s.handler.enforcer == nil && s.app != nil {
			if s.app.Enforcer != nil {
				s.handler.enforcer = s.app.Enforcer
			} else if s.app.Repos != nil {
				if raw, ok := s.app.Repos.Lookup("authz.enforcer"); ok {
					if e, ok := raw.(app.Enforcer); ok {
						s.handler.enforcer = e
					}
				}
			}
		}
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

func (s *platformServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *platformServer) GetFleetDetail(w http.ResponseWriter, r *http.Request) {
	s.handler.GetFleetDetail(w, r)
}

func (s *platformServer) ListPlans(w http.ResponseWriter, r *http.Request, params gen.ListPlansParams) {
	s.handler.ListPlans(w, r, params)
}

func (s *platformServer) PutPlan(w http.ResponseWriter, r *http.Request, planId string, params gen.PutPlanParams) {
	s.handler.PutPlan(w, r, planId, params)
}

func (s *platformServer) ListPlatformPlans(w http.ResponseWriter, r *http.Request, params gen.ListPlatformPlansParams) {
	s.handler.ListPlatformPlans(w, r, params)
}

func (s *platformServer) CreatePlatformPlan(w http.ResponseWriter, r *http.Request, params gen.CreatePlatformPlanParams) {
	s.handler.CreatePlatformPlan(w, r, params)
}

func (s *platformServer) UpdatePlatformPlan(w http.ResponseWriter, r *http.Request, planId string, params gen.UpdatePlatformPlanParams) {
	s.handler.UpdatePlatformPlan(w, r, planId, params)
}

func (s *platformServer) GetClientVersionPolicy(w http.ResponseWriter, r *http.Request, params gen.GetClientVersionPolicyParams) {
	s.handler.GetClientVersionPolicy(w, r, params)
}

func (s *platformServer) PutClientVersionPolicy(w http.ResponseWriter, r *http.Request, platform gen.ClientPlatform, params gen.PutClientVersionPolicyParams) {
	s.handler.PutClientVersionPolicy(w, r, platform, params)
}

func (s *platformServer) PutKnownDirectoryEntry(w http.ResponseWriter, r *http.Request, entryId string, params gen.PutKnownDirectoryEntryParams) {
	s.handler.PutKnownDirectoryEntry(w, r, entryId, params)
}

func (s *platformServer) PutPriceListEntry(w http.ResponseWriter, r *http.Request, params gen.PutPriceListEntryParams) {
	s.handler.PutPriceListEntry(w, r, params)
}

func (s *platformServer) GetPlatformMaintenance(w http.ResponseWriter, r *http.Request) {
	s.handler.GetPlatformMaintenance(w, r)
}

func (s *platformServer) PutPlatformMaintenance(w http.ResponseWriter, r *http.Request, params gen.PutPlatformMaintenanceParams) {
	s.handler.PutPlatformMaintenance(w, r, params)
}

func (s *platformServer) ListPlatformAdmins(w http.ResponseWriter, r *http.Request, params gen.ListPlatformAdminsParams) {
	s.handler.ListPlatformAdmins(w, r, params)
}

func (s *platformServer) CreatePlatformAdmin(w http.ResponseWriter, r *http.Request, params gen.CreatePlatformAdminParams) {
	s.handler.CreatePlatformAdmin(w, r, params)
}

func (s *platformServer) UpdatePlatformAdmin(w http.ResponseWriter, r *http.Request, adminId string, params gen.UpdatePlatformAdminParams) {
	s.handler.UpdatePlatformAdmin(w, r, adminId, params)
}

func (s *platformServer) RemovePlatformAdmin(w http.ResponseWriter, r *http.Request, adminId string, params gen.RemovePlatformAdminParams) {
	s.handler.RemovePlatformAdmin(w, r, adminId, params)
}

func (s *platformServer) ListPlatformSecrets(w http.ResponseWriter, r *http.Request, params gen.ListPlatformSecretsParams) {
	s.handler.ListPlatformSecrets(w, r, params)
}

func (s *platformServer) CreatePlatformSecret(w http.ResponseWriter, r *http.Request, params gen.CreatePlatformSecretParams) {
	s.handler.CreatePlatformSecret(w, r, params)
}

func (s *platformServer) RotatePlatformSecret(w http.ResponseWriter, r *http.Request, secretId string, params gen.RotatePlatformSecretParams) {
	s.handler.RotatePlatformSecret(w, r, secretId, params)
}

func (s *platformServer) RevokePlatformSecret(w http.ResponseWriter, r *http.Request, secretId string, params gen.RevokePlatformSecretParams) {
	s.handler.RevokePlatformSecret(w, r, secretId, params)
}

func (s *platformServer) ListPlatformOrgs(w http.ResponseWriter, r *http.Request, params gen.ListPlatformOrgsParams) {
	s.handler.ListPlatformOrgs(w, r, params)
}

func (s *platformServer) CreatePlatformOrg(w http.ResponseWriter, r *http.Request, params gen.CreatePlatformOrgParams) {
	s.handler.CreatePlatformOrg(w, r, params)
}

func (s *platformServer) UpdatePlatformOrg(w http.ResponseWriter, r *http.Request, accountId string, params gen.UpdatePlatformOrgParams) {
	s.handler.UpdatePlatformOrg(w, r, accountId, params)
}

func (s *platformServer) ListPlatformUsers(w http.ResponseWriter, r *http.Request, params gen.ListPlatformUsersParams) {
	s.handler.ListPlatformUsers(w, r, params)
}

func (s *platformServer) CreatePlatformUser(w http.ResponseWriter, r *http.Request, params gen.CreatePlatformUserParams) {
	s.handler.CreatePlatformUser(w, r, params)
}

func (s *platformServer) UpdatePlatformUser(w http.ResponseWriter, r *http.Request, userId string, params gen.UpdatePlatformUserParams) {
	s.handler.UpdatePlatformUser(w, r, userId, params)
}

func (s *platformServer) AssignPlatformUserMembership(w http.ResponseWriter, r *http.Request, userId string, params gen.AssignPlatformUserMembershipParams) {
	s.handler.AssignPlatformUserMembership(w, r, userId, params)
}

func (s *platformServer) GetPlatformOnboardingSettings(w http.ResponseWriter, r *http.Request) {
	s.handler.GetPlatformOnboardingSettings(w, r)
}

func (s *platformServer) PutPlatformOnboardingSettings(w http.ResponseWriter, r *http.Request, params gen.PutPlatformOnboardingSettingsParams) {
	s.handler.PutPlatformOnboardingSettings(w, r, params)
}

func (s *platformServer) ListPlatformUserInvites(w http.ResponseWriter, r *http.Request, params gen.ListPlatformUserInvitesParams) {
	s.handler.ListPlatformUserInvites(w, r, params)
}

func (s *platformServer) CreatePlatformUserInvite(w http.ResponseWriter, r *http.Request, params gen.CreatePlatformUserInviteParams) {
	s.handler.CreatePlatformUserInvite(w, r, params)
}

func (s *platformServer) UpdatePlatformUserInvite(w http.ResponseWriter, r *http.Request, inviteId string, params gen.UpdatePlatformUserInviteParams) {
	s.handler.UpdatePlatformUserInvite(w, r, inviteId, params)
}

func (s *platformServer) RevokePlatformUserInvite(w http.ResponseWriter, r *http.Request, inviteId string, params gen.RevokePlatformUserInviteParams) {
	s.handler.RevokePlatformUserInvite(w, r, inviteId, params)
}

func (s *platformServer) ListPlatformAuditEvents(w http.ResponseWriter, r *http.Request, params gen.ListPlatformAuditEventsParams) {
	s.handler.ListPlatformAuditEvents(w, r, params)
}

func (s *platformServer) ExportPlatformAuditEvents(w http.ResponseWriter, r *http.Request, params gen.ExportPlatformAuditEventsParams) {
	s.handler.ExportPlatformAuditEvents(w, r, params)
}

func (s *platformServer) GetPlatformBifrostOverview(w http.ResponseWriter, r *http.Request) {
	s.handler.GetPlatformBifrostOverview(w, r)
}

func (s *platformServer) GetPlatformBifrostStatus(w http.ResponseWriter, r *http.Request) {
	s.handler.GetPlatformBifrostStatus(w, r)
}

func (s *platformServer) GetPlatformBifrostConfig(w http.ResponseWriter, r *http.Request) {
	s.handler.GetPlatformBifrostConfig(w, r)
}

func (s *platformServer) PutPlatformBifrostConfig(w http.ResponseWriter, r *http.Request, params gen.PutPlatformBifrostConfigParams) {
	s.handler.PutPlatformBifrostConfig(w, r, params)
}

func (s *platformServer) ValidatePlatformBifrostConfig(w http.ResponseWriter, r *http.Request) {
	s.handler.ValidatePlatformBifrostConfig(w, r)
}

func (s *platformServer) ReloadPlatformBifrostConfig(w http.ResponseWriter, r *http.Request, params gen.ReloadPlatformBifrostConfigParams) {
	s.handler.ReloadPlatformBifrostConfig(w, r, params)
}

func (s *platformServer) RestartPlatformBifrost(w http.ResponseWriter, r *http.Request, params gen.RestartPlatformBifrostParams) {
	s.handler.RestartPlatformBifrost(w, r, params)
}

func (s *platformServer) ListPlatformBifrostProviders(w http.ResponseWriter, r *http.Request) {
	s.handler.ListPlatformBifrostProviders(w, r)
}

func (s *platformServer) PutPlatformBifrostProviderSecret(w http.ResponseWriter, r *http.Request, providerId string, params gen.PutPlatformBifrostProviderSecretParams) {
	s.handler.PutPlatformBifrostProviderSecret(w, r, providerId, params)
}

func (s *platformServer) RevokePlatformBifrostProviderSecret(w http.ResponseWriter, r *http.Request, providerId string, params gen.RevokePlatformBifrostProviderSecretParams) {
	s.handler.RevokePlatformBifrostProviderSecret(w, r, providerId, params)
}

func (s *platformServer) TestPlatformBifrostProvider(w http.ResponseWriter, r *http.Request, providerId string) {
	s.handler.TestPlatformBifrostProvider(w, r, providerId)
}

func (s *platformServer) ListPlatformBifrostModels(w http.ResponseWriter, r *http.Request) {
	s.handler.ListPlatformBifrostModels(w, r)
}

func (s *platformServer) PutPlatformBifrostModels(w http.ResponseWriter, r *http.Request, params gen.PutPlatformBifrostModelsParams) {
	s.handler.PutPlatformBifrostModels(w, r, params)
}

func (s *platformServer) GetPlatformOtelStatus(w http.ResponseWriter, r *http.Request) {
	s.handler.GetPlatformOtelStatus(w, r)
}

func (s *platformServer) GetPlatformOtelConfig(w http.ResponseWriter, r *http.Request) {
	s.handler.GetPlatformOtelConfig(w, r)
}

func (s *platformServer) PutPlatformOtelConfig(w http.ResponseWriter, r *http.Request, params gen.PutPlatformOtelConfigParams) {
	s.handler.PutPlatformOtelConfig(w, r, params)
}

func (s *platformServer) ValidatePlatformOtelConfig(w http.ResponseWriter, r *http.Request) {
	s.handler.ValidatePlatformOtelConfig(w, r)
}

func (s *platformServer) ReloadPlatformOtelConfig(w http.ResponseWriter, r *http.Request, params gen.ReloadPlatformOtelConfigParams) {
	s.handler.ReloadPlatformOtelConfig(w, r, params)
}

func (s *platformServer) RestartPlatformOtel(w http.ResponseWriter, r *http.Request, params gen.RestartPlatformOtelParams) {
	s.handler.RestartPlatformOtel(w, r, params)
}

func (s *platformServer) ListPlatformPipelinePrompts(w http.ResponseWriter, r *http.Request) {
	s.handler.ListPlatformPipelinePrompts(w, r)
}

func (s *platformServer) PublishPlatformPipelinePrompts(w http.ResponseWriter, r *http.Request, params gen.PublishPlatformPipelinePromptsParams) {
	s.handler.PublishPlatformPipelinePrompts(w, r, params)
}

func (s *platformServer) GetPlatformPipelinePromptVersion(w http.ResponseWriter, r *http.Request, version int64) {
	s.handler.GetPlatformPipelinePromptVersion(w, r, version)
}

func (s *platformServer) RestorePlatformPipelinePromptVersion(w http.ResponseWriter, r *http.Request, version int64, params gen.RestorePlatformPipelinePromptVersionParams) {
	s.handler.RestorePlatformPipelinePromptVersion(w, r, version, params)
}

func (s *platformServer) GetLatestRuntimePipelinePrompts(w http.ResponseWriter, r *http.Request, params gen.GetLatestRuntimePipelinePromptsParams) {
	s.handler.GetLatestRuntimePipelinePrompts(w, r, params)
}

// WireApp registers the seven platform API handlers onto a hugo-cloud API App
// from cmd/hugo-cloud/wire.go. Non-API roles are left untouched.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI {
		return
	}

	enf := a.Enforcer
	if enf == nil && a.Repos != nil {
		if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
			if e, ok := raw.(app.Enforcer); ok {
				enf = e
			}
		}
	}

	cfg := Config{
		Enforcer:          enf,
		Commands:          a.Commands,
		Forwarder:         a.Forwarder,
		IdempotencyRepo:   a.Repos.Idempotency,
		AllowLoopbackHTTP: isLocalDevEnv(a.Config.Env),
		Clock:             a.Clock,
		Logger:            a.Logger,
	}

	// 1. Fleet prober: prefer registered prober, else build from App config.
	if raw, ok := a.Repos.Lookup(RepoKeyFleetProber); ok {
		if prober, ok := raw.(FleetProber); ok {
			cfg.Prober = prober
		}
	}
	if cfg.Prober == nil {
		cfg.Prober = buildFleetProber(a)
	}

	// 2. CR-009 prodcap repos already wired by prodcapstore.WireCloud.
	if raw, ok := a.Repos.Lookup(prodcapstore.RepoNameClientVersionPolicies); ok {
		if vp, ok := raw.(portprodcap.VersionPolicyStore); ok {
			cfg.VersionPolicies = vp
		}
	}
	if raw, ok := a.Repos.Lookup(prodcapstore.RepoNameKnownConnectorDirectory); ok {
		if dir, ok := raw.(ports.Repo[prodcapstore.KnownConnectorEntry]); ok {
			cfg.Directory = dir
		}
	}

	// 3. Shared DB-backed repos (plans, price catalog, audit chain) over core.store.
	if raw, ok := a.Repos.Lookup(RepoKeyPlans); ok {
		if plans, ok := raw.(ports.PlanRepo[computers.Plan]); ok {
			cfg.Plans = plans
		}
	}
	if raw, ok := a.Repos.Lookup(RepoKeyPriceCatalog); ok {
		if pc, ok := raw.(ports.PriceCatalog); ok {
			cfg.Prices = pc
		}
	}
	customAuditor := false
	if raw, ok := a.Repos.Lookup(RepoKeyAuditChain); ok {
		if aud, ok := raw.(AuditAppender); ok {
			cfg.Auditor = aud
			customAuditor = true
		}
	}

	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
			if cfg.CoreStore == nil {
				cfg.CoreStore = cs
			}
			cfg.DB = cs.DB()
			if cfg.Auditor == nil {
				if appStore, err := approvals.OpenGORM(cs.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
					cfg.Auditor = appStore.AuditChain()
				}
			}
			shareDBAudit := !customAuditor && cfg.Auditor != nil

			if cfg.DeviceAccountLookup == nil {
				db := cs.DB()
				cfg.DeviceAccountLookup = func(ctx context.Context, deviceID string) (string, error) {
					var row struct {
						AccountID string `gorm:"column:account_id"`
					}
					err := db.WithContext(ctx).
						Table("devices").
						Select("account_id").
						Where("id = ?", strings.TrimSpace(deviceID)).
						Limit(1).
						Take(&row).Error
					if err != nil {
						if errors.Is(err, gorm.ErrRecordNotFound) {
							return "", ports.ErrNotFound
						}
						return "", err
					}
					return strings.TrimSpace(row.AccountID), nil
				}
			}
			if cfg.AccountLookup == nil {
				acctLookup := authzenforcer.NewCoreAccountLookup(cs.Accounts())
				cfg.AccountLookup = func(ctx context.Context, idOrSlug string) (string, error) {
					if id, _, ok := acctLookup.ResolveAccountID(ctx, idOrSlug); ok && strings.TrimSpace(id) != "" {
						return strings.TrimSpace(id), nil
					}
					return "", ports.ErrNotFound
				}
			}
			if cfg.PlanAccountCounts == nil {
				db := cs.DB()
				cfg.PlanAccountCounts = func(ctx context.Context) (map[string]int, error) {
					var rows []struct {
						PlanID string `gorm:"column:plan_id"`
						Count  int    `gorm:"column:cnt"`
					}
					err := db.WithContext(ctx).
						Table("accounts").
						Select("plan_id, COUNT(*) AS cnt").
						Group("plan_id").
						Scan(&rows).Error
					if err != nil {
						return nil, err
					}
					counts := make(map[string]int, len(rows))
					for _, row := range rows {
						id := strings.TrimSpace(row.PlanID)
						if id != "" {
							counts[id] = row.Count
						}
					}
					return counts, nil
				}
			}

			prodcapDialect := prodcapstore.DialectPostgres
			if cs.Dialect() == corestore.DialectSQLite {
				prodcapDialect = prodcapstore.DialectSQLite
			}
			if cfg.VersionPolicies == nil {
				if pcStore, err := prodcapstore.NewFromGORM(cs.DB(), prodcapDialect, prodcapstore.WithLogger(a.Logger), prodcapstore.WithClock(a.Clock)); err == nil {
					if shareDBAudit {
						cfg.VersionPolicies = &dbVersionPolicyStore{
							VersionPolicyStore: pcStore.ClientVersionPolicies(),
							db:                 cs.DB(),
							dialect:            prodcapDialect,
							clock:              a.Clock,
							logger:             a.Logger,
						}
					} else {
						cfg.VersionPolicies = pcStore.ClientVersionPolicies()
					}
				}
			} else if shareDBAudit && cs.Dialect() == corestore.DialectPostgres {
				if _, isDBRepo := cfg.VersionPolicies.(*prodcapstore.ClientVersionPolicyRepo); isDBRepo {
					cfg.VersionPolicies = &dbVersionPolicyStore{
						VersionPolicyStore: cfg.VersionPolicies,
						db:                 cs.DB(),
						dialect:            prodcapDialect,
						clock:              a.Clock,
						logger:             a.Logger,
					}
				}
			}

			if cfg.Directory == nil {
				if pcStore, err := prodcapstore.NewFromGORM(cs.DB(), prodcapDialect, prodcapstore.WithLogger(a.Logger), prodcapstore.WithClock(a.Clock)); err == nil {
					if shareDBAudit {
						cfg.Directory = &dbDirectoryRepo{
							Repo:    pcStore.KnownConnectorDirectory(),
							db:      cs.DB(),
							dialect: prodcapDialect,
							clock:   a.Clock,
							logger:  a.Logger,
						}
					} else {
						cfg.Directory = pcStore.KnownConnectorDirectory()
					}
				}
			} else if shareDBAudit && cs.Dialect() == corestore.DialectPostgres {
				if _, isDBRepo := cfg.Directory.(*prodcapstore.KnownConnectorDirectoryRepo); isDBRepo {
					cfg.Directory = &dbDirectoryRepo{
						Repo:    cfg.Directory,
						db:      cs.DB(),
						dialect: prodcapDialect,
						clock:   a.Clock,
						logger:  a.Logger,
					}
				}
			}

			compDialect := computers.DialectPostgres
			if cs.Dialect() == corestore.DialectSQLite {
				compDialect = computers.DialectSQLite
			}
			// wireCloudPolicy registers *approvals.AuditChain (backed by core.store)
			// before platformapi.WireApp runs, so shareDBAudit is false in production.
			// Wrapping *computers.PlanRepository when cfg.Auditor is backed by the
			// same core.store DB keeps dbPlanRepo.RunPlanUpdateTx (SQL tx +
			// pg_advisory_xact_lock + atomic txAuditAppender) active in production
			// while avoiding non-transactional external auditors inside SQL txes.
			_, isApprovalsAuditChain := cfg.Auditor.(*approvals.AuditChain)
			usePlanTxAudit := shareDBAudit || isApprovalsAuditChain
			if cfg.Plans == nil {
				if compStore, err := computers.NewStore(cs.DB(), compDialect, computers.WithLogger(a.Logger)); err == nil {
					if usePlanTxAudit {
						cfg.Plans = &dbPlanRepo{
							PlanRepo: compStore.Plans(),
							db:       cs.DB(),
							dialect:  compDialect,
							clock:    a.Clock,
							logger:   a.Logger,
						}
					} else {
						cfg.Plans = compStore.Plans()
					}
				}
			} else if usePlanTxAudit {
				if _, isDBRepo := cfg.Plans.(*computers.PlanRepository); isDBRepo {
					cfg.Plans = &dbPlanRepo{
						PlanRepo: cfg.Plans,
						db:       cs.DB(),
						dialect:  compDialect,
						clock:    a.Clock,
						logger:   a.Logger,
					}
				}
			}
			if cfg.Prices == nil {
				billDialect := storebilling.DialectPostgres
				if cs.Dialect() == corestore.DialectSQLite {
					billDialect = storebilling.DialectSQLite
				}
				if billStore, err := storebilling.New(billDialect, cs.DB(), storebilling.WithClock(a.Clock), storebilling.WithLogger(a.Logger)); err == nil {
					var meterOpts []meter.Option
					meterOpts = append(meterOpts, meter.WithClock(a.Clock), meter.WithLogger(a.Logger))
					if a.Telemetry != nil {
						meterOpts = append(meterOpts, meter.WithInstruments(a.Telemetry.Instruments))
					}
					if m, mErr := meter.New(billStore, meterOpts...); mErr == nil {
						if shareDBAudit || cs.Dialect() == corestore.DialectPostgres {
							dbPrices := &dbPriceCatalog{
								PriceCatalog:    m,
								db:              cs.DB(),
								dialect:         billDialect,
								clock:           a.Clock,
								logger:          a.Logger,
								meterOpts:       meterOpts,
								useTxAuditChain: shareDBAudit,
							}
							cfg.Prices = dbPrices
							a.Repos.Register(RepoKeyPriceCatalog, dbPrices)
						} else {
							promotedPrices := &promotingPriceCatalog{PriceCatalog: m, clock: a.Clock}
							cfg.Prices = promotedPrices
							a.Repos.Register(RepoKeyPriceCatalog, promotedPrices)
						}
					}
				}
			}
		}
	}

	if cfg.PlatformAdmin == nil && a.Repos != nil {
		var paStore *platformadmin.Store
		if raw, ok := a.Repos.Lookup(platformadmin.RepoNameStore); ok {
			if st, ok := raw.(*platformadmin.Store); ok && st != nil {
				paStore = st
			}
		}
		if paStore == nil {
			if rawCore, ok := a.Repos.Lookup("core.store"); ok {
				if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
					paDialect := platformadmin.DialectPostgres
					if cs.Dialect() == corestore.DialectSQLite {
						paDialect = platformadmin.DialectSQLite
					}
					if st, err := platformadmin.NewFromGORM(cs.DB(), paDialect, platformadmin.WithLogger(a.Logger), platformadmin.WithClock(a.Clock)); err == nil {
						paStore = st
					}
				}
			}
		}
		if paStore != nil {
			if cfg.PlatformAdminStore == nil {
				cfg.PlatformAdminStore = paStore
			}
			var cipher *vault.EnvelopeCipher
			if a.Secrets != nil {
				kmsCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				wrapper, wErr := vault.NewKeyWrapperFromSecrets(kmsCtx, a.Secrets, vault.DefaultKMSKeySecretRef)
				cancel()
				if wErr == nil {
					if c, cErr := vault.NewEnvelopeCipher(wrapper); cErr == nil {
						cipher = c
					}
				}
			}
			var notifier platformsvc.PolicyNotifier
			if pn, ok := cfg.Enforcer.(platformsvc.PolicyNotifier); ok {
				notifier = pn
			} else if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
				if pn, ok := raw.(platformsvc.PolicyNotifier); ok {
					notifier = pn
				}
			}
			syncer := platformsvc.NewStoreGrantSyncer(paStore, notifier, a.Clock)
			mirrorFn := NewAuditMirrorFunc(paStore, cfg.Auditor, a.Clock)
			secretIDs := platformsvc.ParseSecretIDsJSON(os.Getenv("HUGO_SECRET_IDS_JSON"))
			if svc, err := platformsvc.NewService(platformsvc.Config{
				Store:       paStore,
				Cipher:      cipher,
				Secrets:     a.Secrets,
				SecretIDs:   secretIDs,
				GrantSyncer: syncer,
				MirrorAudit: mirrorFn,
				Clock:       a.Clock,
				Logger:      a.Logger,
			}); err == nil {
				cfg.PlatformAdmin = svc
				a.Repos.Register(RepoKeyPlatformAdminService, svc)
				if rawProv, ok := a.Repos.Lookup(authproviders.RepoKeyProviderStore); ok {
					if provStore, ok := rawProv.(*authproviders.Store); ok && provStore != nil {
						provStore.SetPlatformSecretResolver(svc.ResolveSecretByName)
						svc.SetOnSecretMutated(func(ctx context.Context, sec platformadmin.PlatformSecret) {
							switch sec.Name {
							case authproviders.GoogleOIDCClientIDSecretName, authproviders.GoogleOIDCClientSecretName:
								_ = provStore.ReconcileGoogleOIDC(ctx, authproviders.GoogleOIDCReconcileOptions{
									SecretName: sec.Name,
									Revoked:    sec.Status == platformadmin.SecretStatusRevoked,
									SecretIDs:  secretIDs,
								})
							}
						})
					}
				}
			}

			if rawOtel, ok := a.Repos.Lookup(RepoKeyPlatformOtelService); ok {
				if otelSvc, ok := rawOtel.(*platformotel.Service); ok && otelSvc != nil {
					cfg.PlatformOtel = otelSvc
				}
			}
			if cfg.PlatformOtel == nil {
				otelCfg := platformotel.Config{
					Store:            paStore,
					ConfigPath:       strings.TrimSpace(os.Getenv("OTEL_RUNTIME_CONFIG_PATH")),
					PIDFile:          strings.TrimSpace(os.Getenv("OTEL_PID_FILE")),
					HealthzURL:       strings.TrimSpace(os.Getenv("OTEL_HEALTHZ_URL")),
					ReloadMode:       strings.TrimSpace(os.Getenv("OTEL_CONFIG_RELOAD_MODE")),
					DefaultProjectID: strings.TrimSpace(os.Getenv("OTEL_GCP_PROJECT_ID")),
					Clock:            a.Clock,
					Logger:           a.Logger,
				}
				if mirrorFn != nil {
					otelCfg.MirrorAudit = platformotel.AuditMirrorFunc(mirrorFn)
				}
				otelSvc := platformotel.NewService(otelCfg)
				cfg.PlatformOtel = otelSvc
				a.Repos.Register(RepoKeyPlatformOtelService, otelSvc)
			}
		}
	}

	if cfg.PlatformBifrost == nil && a.Repos != nil {
		if raw, ok := a.Repos.Lookup(platformbifrost.RepoKeyPlatformBifrostService); ok {
			if svc, ok := raw.(*platformbifrost.Service); ok && svc != nil {
				cfg.PlatformBifrost = svc
			}
		}
		if cfg.PlatformBifrost == nil && cfg.PlatformAdmin != nil {
			mirrorFn := NewAuditMirrorFunc(cfg.PlatformAdmin.Store(), cfg.Auditor, a.Clock)
			if svc, err := platformbifrost.NewFromApp(a, cfg.PlatformAdmin, platformbifrost.WithMirrorAudit(mirrorFn)); err == nil {
				cfg.PlatformBifrost = svc
				a.Repos.Register(platformbifrost.RepoKeyPlatformBifrostService, svc)
			}
		}
	}

	if cfg.PipelinePrompts == nil && a.Repos != nil {
		if raw, ok := a.Repos.Lookup(pipelineprompts.RepoKey); ok {
			if ps, ok := raw.(*pipelineprompts.Store); ok && ps != nil {
				cfg.PipelinePrompts = ps
			}
		}
	}
	if cfg.PipelinePrompts == nil {
		cfg.PipelinePrompts = pipelineprompts.New(cfg.DB, a.Clock)
		_ = cfg.PipelinePrompts.EnsureDefaultReleases(context.Background())
		if a.Repos != nil {
			a.Repos.Register(pipelineprompts.RepoKey, cfg.PipelinePrompts)
		}
	}

	h := NewHandler(cfg)
	srv := newPlatformServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

func buildFleetProber(a *app.App) FleetProber {
	reg, err := fleet.NewRegistry(fleet.RegistryConfig{
		Env:          a.Config.Env,
		SelfService:  a.Config.ServiceName,
		BifrostURL:   a.Config.BifrostURL,
		EndpointsRaw: a.Config.FleetEndpointsRaw,
	})
	if err != nil {
		return fleet.NewUnavailableProber(err)
	}
	corpus := fleet.NewManifestCorpusProvider(fleet.CorpusConfig{
		ServiceName: a.Config.ServiceName,
	})
	opts := []fleet.ProberOption{
		fleet.WithClock(a.Clock),
		fleet.WithLogger(a.Logger),
		fleet.WithCorpusProvider(corpus),
		fleet.WithSkillsBundleVersionProvider(corpus.SkillsBundleVersion),
	}
	if a.Telemetry != nil {
		opts = append(opts, fleet.WithVersionMatchGauge(a.Telemetry.Instruments.FleetVersionMatch))
		if a.Telemetry.MeterProvider != nil {
			opts = append(opts, fleet.WithMetricFlusher(a.Telemetry.MeterProvider))
		}
	}
	var lookup *schemaLookup
	if strings.TrimSpace(a.Config.DatabaseURL) != "" {
		lookup = &schemaLookup{
			dsn:         a.Config.DatabaseURL,
			serviceName: a.Config.ServiceName,
			logger:      a.Logger,
		}
		opts = append(opts, fleet.WithSchemaVersionProvider(lookup.Lookup))
	}
	prober := fleet.NewProber(reg, opts...)
	if lookup != nil {
		a.AddCloser(lookup.Close)
	}
	a.AddCloser(prober.Close)
	return prober
}

type schemaLookup struct {
	dsn         string
	serviceName string
	logger      *slog.Logger

	mu     sync.RWMutex
	runner *migrate.Runner
	closed bool
}

func (l *schemaLookup) Lookup(ctx context.Context) (string, error) {
	l.mu.RLock()
	if l.closed {
		l.mu.RUnlock()
		return "", errors.New("schema lookup closed")
	}
	r := l.runner
	if r != nil {
		defer l.mu.RUnlock()
		return fleet.SchemaVersion(ctx, r)
	}
	l.mu.RUnlock()

	opened, err := migrate.OpenCloud(ctx, l.dsn, migrate.WithLogger(l.logger), migrate.WithServiceName(l.serviceName))
	if err != nil {
		return "", err
	}

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = opened.Close()
		return "", errors.New("schema lookup closed")
	}
	if l.runner == nil {
		l.runner = opened
	} else {
		_ = opened.Close()
	}
	l.mu.Unlock()

	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.closed || l.runner == nil {
		return "", errors.New("schema lookup closed")
	}
	return fleet.SchemaVersion(ctx, l.runner)
}

func (l *schemaLookup) Close(context.Context) error {
	l.mu.Lock()
	l.closed = true
	r := l.runner
	l.runner = nil
	l.mu.Unlock()
	if r != nil {
		return r.Close()
	}
	return nil
}

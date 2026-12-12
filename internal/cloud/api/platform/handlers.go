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
// interfaces, enforce authorization strictly via the Casbin enforcer middleware
// (zero role checks in handler code), and write tamper-evident audit_events
// rows on every platform mutation.
package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// LogEvent is the canonical structured log event name for API-PLATFORM.
	LogEvent = "api.api_platform"

	// HeaderTargetDevice optionally identifies a target bot device when
	// forwarding a live request or queuing an offline platform command.
	HeaderTargetDevice = "X-Hugo-Device"

	// DefaultPlatformAccountID is the 26-character fallback account scope used
	// when a global platform operator triggers an audit event without an active
	// tenant account on context.
	DefaultPlatformAccountID = "00000000000000000000000000"

	// Repo registry keys checked by WireApp before falling back to shared stores.
	RepoKeyFleetProber  = "fleet.prober"
	RepoKeyPlans        = "computers.plans"
	RepoKeyPriceCatalog = "billing.price_catalog"
	RepoKeyAuditChain   = "approvals.audit_chain"

	maxPlanIDLen        = 64
	maxPlanNameLen      = 128
	maxDirectoryIDLen   = 128
	maxModelKeyLen      = 128
	maxShortFieldLen    = 256
	maxMessageLen       = 1024
	maxSignatureLen     = 4096
	maxCapabilitiesLen  = 128
	maxRequestBodyBytes = httpx.DefaultMaxBodyBytes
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

// Config configures a platform API Handler.
type Config struct {
	Prober          FleetProber
	Plans           ports.PlanRepo[computers.Plan]
	VersionPolicies portprodcap.VersionPolicyStore
	Directory       ports.Repo[prodcapstore.KnownConnectorEntry]
	Prices          ports.PriceCatalog
	Auditor         AuditAppender
	Commands        ports.Commands
	Forwarder       ports.Forwarder
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	Clock           ports.Clock
	Logger          *slog.Logger
}

// Handler implements the seven Cloud API platform operations on gen.ServerInterface.
type Handler struct {
	prober          FleetProber
	plans           ports.PlanRepo[computers.Plan]
	versionPolicies portprodcap.VersionPolicyStore
	directory       ports.Repo[prodcapstore.KnownConnectorEntry]
	prices          ports.PriceCatalog
	auditor         AuditAppender
	commands        ports.Commands
	forwarder       ports.Forwarder
	idempotency     *httpx.IdempotencyMiddleware
	clock           ports.Clock
	logger          *slog.Logger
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
	return &Handler{
		prober:          cfg.Prober,
		plans:           cfg.Plans,
		versionPolicies: cfg.VersionPolicies,
		directory:       cfg.Directory,
		prices:          cfg.Prices,
		auditor:         cfg.Auditor,
		commands:        cfg.Commands,
		forwarder:       cfg.Forwarder,
		idempotency: httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  idemRepo,
			Clock: clk,
		}),
		clock:  clk,
		logger: logger,
	}
}

// GetFleetDetail handles GET /api/v1/admin/fleet (operationId getFleetDetail).
// Authorization (`platform:read`) is enforced upstream by Casbin middleware.
func (h *Handler) GetFleetDetail(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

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
// Authorization (`platform:read`) is enforced upstream by Casbin middleware.
func (h *Handler) ListPlans(w http.ResponseWriter, r *http.Request, _ gen.ListPlansParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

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
// Authorization (`platform:admin`) is enforced upstream by Casbin middleware.
func (h *Handler) PutPlan(w http.ResponseWriter, r *http.Request, planId string, _ gen.PutPlanParams) {
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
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

		if deviceID := targetDeviceID(r); deviceID != "" {
			if handled := h.handleDeviceMutation(w, r, deviceID, bodyBytes, CommandPutPlan, PutPlanCommand{
				PlanID:  id,
				Request: req,
			}); handled {
				return
			}
		}

		if h == nil || h.plans == nil {
			h.logOutcome(r.Context(), "plans_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("plan store unavailable"))
			return
		}

		if err := h.plans.Put(r.Context(), plan); err != nil {
			h.logOutcome(r.Context(), "put_plan_error")
			httpx.FromError(w, r, err)
			return
		}

		h.recordAudit(r.Context(), "platform.plan.put", "plan:"+id, "allow")
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, planToGen(plan))
	})
}

// GetClientVersionPolicy handles public GET /api/v1/client/version-policy
// (operationId getClientVersionPolicy, CR-009 D-051).
func (h *Handler) GetClientVersionPolicy(w http.ResponseWriter, r *http.Request, params gen.GetClientVersionPolicyParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if handled := h.maybeForwardRead(w, r); handled {
		return
	}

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
// Authorization (`platform:admin`) is enforced upstream by Casbin middleware.
func (h *Handler) PutClientVersionPolicy(w http.ResponseWriter, r *http.Request, platform gen.ClientPlatform, _ gen.PutClientVersionPolicyParams) {
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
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

		actor := auditActorFromContext(r.Context())
		pol, err := validatePutVersionPolicyRequest(plat, req, actor, h.clock.Now().UTC())
		if err != nil {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, err)
			return
		}

		if deviceID := targetDeviceID(r); deviceID != "" {
			if handled := h.handleDeviceMutation(w, r, deviceID, bodyBytes, CommandPutVersionPolicy, PutVersionPolicyCommand{
				Platform:  gen.ClientPlatform(plat),
				UpdatedBy: actor,
				Request:   req,
			}); handled {
				return
			}
		}

		if h == nil || h.versionPolicies == nil {
			h.logOutcome(r.Context(), "version_policy_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("version policy store unavailable"))
			return
		}

		if err := h.versionPolicies.UpsertPolicy(r.Context(), pol); err != nil {
			h.logOutcome(r.Context(), "put_version_policy_error")
			httpx.FromError(w, r, err)
			return
		}

		h.recordAudit(r.Context(), "platform.version_policy.put", "client_version_policy:"+string(plat), "allow")
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, versionPolicyToGen(pol))
	})
}

// PutKnownDirectoryEntry handles PUT /api/v1/admin/integrations/directory/{entryId}
// (operationId putKnownDirectoryEntry, CR-009 D-058).
// Authorization (`platform:admin`) is enforced upstream by Casbin middleware.
func (h *Handler) PutKnownDirectoryEntry(w http.ResponseWriter, r *http.Request, entryId string, _ gen.PutKnownDirectoryEntryParams) {
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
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

		entry, caps, err := validatePutDirectoryEntryRequest(id, req, h.clock.Now().UTC())
		if err != nil {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, err)
			return
		}

		if deviceID := targetDeviceID(r); deviceID != "" {
			if handled := h.handleDeviceMutation(w, r, deviceID, bodyBytes, CommandPutDirectoryEntry, PutDirectoryEntryCommand{
				EntryID: id,
				Request: req,
			}); handled {
				return
			}
		}

		if h == nil || h.directory == nil {
			h.logOutcome(r.Context(), "directory_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("known connector directory store unavailable"))
			return
		}

		if err := h.directory.Put(r.Context(), entry); err != nil {
			h.logOutcome(r.Context(), "put_directory_entry_error")
			httpx.FromError(w, r, err)
			return
		}

		h.recordAudit(r.Context(), "platform.directory_entry.put", "directory_entry:"+id, "allow")
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, directoryEntryToGen(entry, caps))
	})
}

// PutPriceListEntry handles PUT /api/v1/operator/price-list
// (operationId putPriceListEntry, CR-012 D-074).
// Authorization (`platform:admin`) is enforced upstream by Casbin middleware.
//
// Updating an existing SKU closes the prior rate-card window's effective_to
// (persisted under an archived model@version key) and activates a new effective
// window without ever mutating historical usage_ledger rows.
func (h *Handler) PutPriceListEntry(w http.ResponseWriter, r *http.Request, _ gen.PutPriceListEntryParams) {
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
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

		candidate, explicitFrom, err := validatePutPriceListRequest(req, h.clock.Now().UTC())
		if err != nil {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, err)
			return
		}

		if deviceID := targetDeviceID(r); deviceID != "" {
			if handled := h.handleDeviceMutation(w, r, deviceID, bodyBytes, CommandPutPriceListEntry, PutPriceListEntryCommand{
				Request: req,
			}); handled {
				return
			}
		}

		if h == nil || h.prices == nil {
			h.logOutcome(r.Context(), "price_catalog_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("price catalog unavailable"))
			return
		}

		resp, err := applyVersionedPriceUpdate(r.Context(), h.prices, candidate, explicitFrom)
		if err != nil {
			h.logOutcome(r.Context(), "put_price_list_error")
			httpx.FromError(w, r, err)
			return
		}

		h.recordAudit(r.Context(), "platform.price_list.put", "price_list:"+resp.Model+"@"+resp.RateCardVersion, "allow")
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// --- Versioned price_list helper (shared with bot appliers) ---

func applyVersionedPriceUpdate(
	ctx context.Context,
	catalog ports.PriceCatalog,
	candidate ports.PriceEntry,
	explicitFrom bool,
) (gen.PriceListEntry, error) {
	existing, err := catalog.ListPrices(ctx)
	if err != nil {
		return gen.PriceListEntry{}, err
	}

	existingByModel := make(map[string]ports.PriceEntry, len(existing))
	for _, item := range existing {
		existingByModel[item.Model] = item
	}

	var (
		prevVersion *string
		prevEffTo   *time.Time
		archivedKey *string
	)

	if prior, found := existingByModel[candidate.Model]; found {
		priorFrom := prior.EffectiveFrom.UTC()
		if explicitFrom {
			if !priorFrom.IsZero() && !candidate.EffectiveFrom.After(priorFrom) {
				return gen.PriceListEntry{}, &httpx.FieldError{
					Field:   "/effective_from",
					Message: fmt.Sprintf("effective_from must be strictly after prior window effective_from (%s)", priorFrom.Format(time.RFC3339Nano)),
				}
			}
		} else if !priorFrom.IsZero() && !candidate.EffectiveFrom.After(priorFrom) {
			candidate.EffectiveFrom = priorFrom.Add(time.Microsecond)
		}

		if candidate.EffectiveTo != nil && !candidate.EffectiveTo.After(candidate.EffectiveFrom) {
			return gen.PriceListEntry{}, &httpx.FieldError{
				Field:   "/effective_to",
				Message: "effective_to must be strictly after effective_from",
			}
		}

		priorVer := strings.TrimSpace(prior.RateCardVersion)
		if priorVer == "" {
			priorVer = "v1"
		}
		if candidate.RateCardVersion == "" || candidate.RateCardVersion == priorVer {
			candidate.RateCardVersion = nextRateCardVersion(priorVer)
		}

		closedAt := candidate.EffectiveFrom.UTC()
		archived := prior
		archived.RateCardVersion = priorVer
		archived.EffectiveTo = &closedAt

		baseArchiveKey := fmt.Sprintf("%s@%s", prior.Model, sanitizeVersionTag(priorVer))
		key := baseArchiveKey
		if _, exists := existingByModel[key]; exists {
			key = fmt.Sprintf("%s@%d", baseArchiveKey, closedAt.UnixNano())
		}
		archived.Model = key
		if err := catalog.UpsertPrice(ctx, archived); err != nil {
			return gen.PriceListEntry{}, err
		}

		pv := priorVer
		ak := key
		prevVersion = &pv
		prevEffTo = &closedAt
		archivedKey = &ak
	}

	if candidate.RateCardVersion == "" {
		candidate.RateCardVersion = "v1"
	}

	if err := catalog.UpsertPrice(ctx, candidate); err != nil {
		return gen.PriceListEntry{}, err
	}

	out := priceEntryToGen(candidate)
	out.PreviousRateCardVersion = prevVersion
	out.PreviousEffectiveTo = prevEffTo
	out.ArchivedModelKey = archivedKey
	return out, nil
}

// --- Idempotency, forwarding, audit, logging helpers ---

func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	if h == nil || h.idempotency == nil || strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey)) == "" {
		next(w, r)
		return
	}
	req := r
	if _, err := ports.RequireAccount(r.Context()); err != nil {
		acctID := DefaultPlatformAccountID
		if p, ok := authzenforcer.PrincipalFromContext(r.Context()); ok && strings.TrimSpace(p.AccountID) != "" {
			acctID = strings.TrimSpace(p.AccountID)
		}
		req = r.WithContext(ports.WithAccount(r.Context(), acctID))
	}
	h.idempotency.Middleware(next).ServeHTTP(w, req)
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

func (h *Handler) handleDeviceMutation(
	w http.ResponseWriter,
	r *http.Request,
	deviceID string,
	rawBody []byte,
	cmdType string,
	payload any,
) bool {
	if h != nil && h.forwarder != nil {
		// Restore request body so the live tunnel forwarder sees the full payload.
		fwdReq := r.Clone(r.Context())
		fwdReq.Body = io.NopCloser(bytes.NewReader(rawBody))
		fwdReq.ContentLength = int64(len(rawBody))
		err := h.forwarder.Forward(w, fwdReq, deviceID)
		if err == nil {
			h.logOutcome(r.Context(), "forwarded")
			return true
		}
		if !errors.Is(err, ports.ErrBotOffline) {
			h.logOutcome(r.Context(), "forward_error")
			httpx.FromError(w, r, err)
			return true
		}
	}

	if h == nil || h.commands == nil {
		h.logOutcome(r.Context(), "bot_offline")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		return true
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		h.logOutcome(r.Context(), "command_marshal_error")
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, err)
		return true
	}

	cmdCtx := r.Context()
	if _, acctErr := ports.RequireAccount(cmdCtx); acctErr != nil {
		acctID := DefaultPlatformAccountID
		if p, ok := authzenforcer.PrincipalFromContext(cmdCtx); ok && strings.TrimSpace(p.AccountID) != "" {
			acctID = strings.TrimSpace(p.AccountID)
		}
		cmdCtx = ports.WithAccount(cmdCtx, acctID)
	}

	cmd, err := h.commands.Enqueue(cmdCtx, deviceID, cmdType, encoded)
	if err != nil {
		h.logOutcome(r.Context(), "command_enqueue_error")
		httpx.FromError(w, r, err)
		return true
	}

	h.recordAudit(r.Context(), cmdType+".queued", "device:"+deviceID, "queued")
	h.logOutcome(r.Context(), "queued")
	_ = httpx.WriteJSON(w, http.StatusAccepted, map[string]any{
		"status":       "queued",
		"device_id":    cmd.DeviceID,
		"command_type": cmd.Type,
		"cseq":         cmd.CSeq,
	})
	return true
}

func (h *Handler) recordAudit(ctx context.Context, action, target, outcome string) {
	if h == nil || h.auditor == nil {
		return
	}
	acctID := DefaultPlatformAccountID
	if acct, err := ports.RequireAccount(ctx); err == nil && strings.TrimSpace(acct) != "" {
		acctID = strings.TrimSpace(acct)
	} else if p, ok := authzenforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(p.AccountID) != "" {
		acctID = strings.TrimSpace(p.AccountID)
	}

	kind := string(ports.ActionKindAccountSetting)
	tgt := target
	ev := approvals.AuditEvent{
		AccountID: acctID,
		At:        h.clock.Now().UTC(),
		Actor:     auditActorFromContext(ctx),
		Action:    action,
		Kind:      &kind,
		Target:    &tgt,
		Outcome:   outcome,
	}
	_, _ = h.auditor.Append(ports.WithAccount(ctx, acctID), ev)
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

func auditActorFromContext(ctx context.Context) string {
	if p, ok := authzenforcer.PrincipalFromContext(ctx); ok {
		if s := strings.TrimSpace(p.Subject); s != "" {
			return s
		}
		if s := strings.TrimSpace(p.UserID); s != "" {
			return s
		}
	}
	return "system"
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

func validatePutVersionPolicyRequest(
	plat portprodcap.Platform,
	req gen.PutClientVersionPolicyRequest,
	updatedBy string,
	now time.Time,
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
	if !isValidHTTPURL(updateURL) {
		return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
			Field:   "/update_url",
			Message: "update_url must be a valid http or https URL",
		}
	}

	releaseNotesURL := ""
	if req.ReleaseNotesUrl != nil && strings.TrimSpace(*req.ReleaseNotesUrl) != "" {
		releaseNotesURL = strings.TrimSpace(*req.ReleaseNotesUrl)
		if !isValidHTTPURL(releaseNotesURL) {
			return portprodcap.ClientVersionPolicy{}, &httpx.FieldError{
				Field:   "/release_notes_url",
				Message: "release_notes_url must be a valid http or https URL",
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
	if strings.TrimSpace(updatedBy) == "" {
		updatedBy = "system"
	}

	return portprodcap.ClientVersionPolicy{
		Platform:            plat,
		MinSupportedVersion: minVer,
		RecommendedVersion:  recVer,
		ForceUpdate:         forceUpdate,
		UpdateURL:           updateURL,
		ReleaseNotesURL:     releaseNotesURL,
		Message:             message,
		UpdatedBy:           updatedBy,
		UpdatedAt:           now.UTC(),
	}, nil
}

func validatePutDirectoryEntryRequest(
	id string,
	req gen.PutKnownDirectoryEntryRequest,
	now time.Time,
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
	if !isValidConnectorEndpointURL(endpointURL) {
		return prodcapstore.KnownConnectorEntry{}, nil, &httpx.FieldError{
			Field:   "/endpoint_url",
			Message: "endpoint_url must be a valid https, http, or stdio URI",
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

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "https" || scheme == "http") && strings.TrimSpace(u.Host) != ""
}

func isValidConnectorEndpointURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "http":
		return strings.TrimSpace(u.Host) != ""
	case "stdio":
		return strings.TrimSpace(u.Host) != "" || strings.TrimSpace(u.Path) != ""
	default:
		return false
	}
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

// WireApp registers the seven platform API handlers onto a hugo-cloud API App
// from cmd/hugo-cloud/wire.go. Non-API roles are left untouched.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI {
		return
	}

	cfg := Config{
		Commands:        a.Commands,
		Forwarder:       a.Forwarder,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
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
	if raw, ok := a.Repos.Lookup(RepoKeyAuditChain); ok {
		if aud, ok := raw.(AuditAppender); ok {
			cfg.Auditor = aud
		}
	}

	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
			if cfg.Plans == nil {
				compDialect := computers.DialectPostgres
				if cs.Dialect() == corestore.DialectSQLite {
					compDialect = computers.DialectSQLite
				}
				if compStore, err := computers.NewStore(cs.DB(), compDialect, computers.WithLogger(a.Logger)); err == nil {
					cfg.Plans = compStore.Plans()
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
						cfg.Prices = m
					}
				}
			}
			if cfg.Auditor == nil {
				if appStore, err := approvals.OpenGORM(cs.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
					cfg.Auditor = appStore.AuditChain()
				}
			}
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
	opts := []fleet.ProberOption{
		fleet.WithClock(a.Clock),
		fleet.WithLogger(a.Logger),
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

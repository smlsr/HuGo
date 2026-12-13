// Package research implements hugo-cloud's Special Research Mode REST API
// strict-server handlers (`CAP-RESEARCH-API`, `CR-009`, `D-054`):
//
//   - GET    /api/v1/research/bundles             (listResearchBundles)
//   - POST   /api/v1/research/bundles             (createResearchBundle)
//   - GET    /api/v1/research/bundles/{id}        (getResearchBundle)
//   - DELETE /api/v1/research/bundles/{id}        (cancelResearchBundle)
//   - GET    /api/v1/research/bundles/{id}/export (exportResearchArtifact)
package research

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
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/research/gatherer"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebots "github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/devices"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// LogEvent is the canonical structured log event name for CAP-RESEARCH-API.
	LogEvent = "cap.cap_research_api"

	// ServiceName identifies this API module in logs and telemetry.
	ServiceName = "hugo-cloud"

	defaultPageLimit       = 50
	maxPageLimit           = 200
	maxTitleRunes          = 256
	maxQueryRunes          = 4096
	maxSubQuestions        = 8
	maxSubQuestionRunes    = 512
	ulidLen                = 26
	defaultDownloadTTL     = 5 * time.Minute
	maxLedgerItemsPerRead  = 500
	maxTrackedBundleDevs   = 4096
	localDevicePinSentinel = "__local__"
)

var errForbidden = errors.New("forbidden")

// Enforcer evaluates Casbin tenant-scoped authorization decisions.
type Enforcer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// BundleRepo is the tenant-scoped repository contract for `research_bundles`.
type BundleRepo interface {
	ports.Repo[storeprodcap.ResearchBundle]
}

// SourceRepo is the tenant-scoped repository contract for `gatherer_sources`.
type SourceRepo interface {
	ListByBundle(ctx context.Context, bundleID string) ([]storeprodcap.GathererSource, error)
}

// NoteRepo is the tenant-scoped repository contract for `gatherer_notes`.
type NoteRepo interface {
	ListByBundle(ctx context.Context, bundleID string) ([]storeprodcap.GathererNote, error)
}

// BotRepo verifies tenant-scoped bot existence and placement.
type BotRepo interface {
	Get(ctx context.Context, id string) (storebots.Bot, error)
}

// DeviceRepo verifies tenant-scoped device existence, ownership, and revocation.
type DeviceRepo interface {
	Get(ctx context.Context, id string) (devices.Device, error)
}

// BotLeaseRepo looks up the active writer lease for a bot within a tenant.
type BotLeaseRepo interface {
	Get(ctx context.Context, botID string) (devices.BotLease, error)
}

// ComputerRepo resolves a bot's bound companion/cloud computer to its device ID.
type ComputerRepo interface {
	Get(ctx context.Context, id string) (computers.Computer, error)
}

// BlobMetaRepo checks tenant-scoped blob metadata existence in Cloud storage.
type BlobMetaRepo interface {
	Exists(ctx context.Context, sha256 string) (bool, error)
}

// MutationAuditor appends immutable hash-chained audit rows before DB commit.
// Satisfied by *audit.Recorder.
type MutationAuditor interface {
	Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error)
}

// DeviceResolver resolves an active companion device ULID for a bot so
// start/cancel requests can be forwarded over the live tunnel or queued.
type DeviceResolver interface {
	ResolveDevice(ctx context.Context, accountID, botID string) (string, error)
}

// StoreDeviceResolver resolves the bound, non-revoked companion or host device
// for a specific bot using tenant-scoped bots, bot_leases, computers, and
// devices repositories. It never scans or falls back to unrelated tenant devices.
type StoreDeviceResolver struct {
	bots      BotRepo
	devices   DeviceRepo
	leases    BotLeaseRepo
	computers ComputerRepo
	clock     ports.Clock
}

// NewStoreDeviceResolver constructs a default DeviceResolver backed by
// tenant-scoped cloud store repositories.
func NewStoreDeviceResolver(
	botsRepo BotRepo,
	devRepo DeviceRepo,
	leaseRepo BotLeaseRepo,
	compRepo ComputerRepo,
	clk ports.Clock,
) *StoreDeviceResolver {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &StoreDeviceResolver{
		bots:      botsRepo,
		devices:   devRepo,
		leases:    leaseRepo,
		computers: compRepo,
		clock:     clk,
	}
}

// ResolveDevice returns the non-revoked device ULID bound to (accountID, botID)
// enforcing bot.Placement, Device.Kind, and bot.ComputerID compatibility:
//   - cloud: always returns "", nil so CreateResearchBundle runs locally in cloud.
//   - host / local: only accepts a bot_leases row whose Device.Kind is not
//     companion (never routing a host/local bot to a stale companion failover lease).
//   - companion / computer: only accepts a bot_leases row whose Device.Kind is
//     companion (and, when bot.ComputerID is set, matches a live, non-gone,
//     non-host bound companion computer); stale/mismatched leases fall through
//     to bot.ComputerID.
//   - hybrid / host_with_failover: prefers a live (ExpiresAt > now) non-revoked
//     eligible lease (companion leases require a matching bound bot.ComputerID);
//     if expired or absent, resolves bot.ComputerID if bound, else falls back to
//     an eligible non-revoked lease.
func (r *StoreDeviceResolver) ResolveDevice(ctx context.Context, accountID, botID string) (string, error) {
	if r == nil || r.devices == nil {
		return "", nil
	}
	acct := strings.TrimSpace(accountID)
	botID = strings.TrimSpace(botID)
	if acct == "" || botID == "" {
		return "", nil
	}
	acctCtx := ports.WithAccount(ctx, acct)

	if r.bots == nil {
		if leaseDev, _, ok := r.leaseDevice(acctCtx, acct, botID); ok && devices.IsValidDeviceKind(leaseDev.Kind) {
			return leaseDev.ID, nil
		}
		return "", nil
	}

	bot, err := r.bots.Get(acctCtx, botID)
	if err != nil || (bot.AccountID != "" && bot.AccountID != acct) || bot.DeletedAt != nil {
		return "", nil
	}

	placement := strings.ToLower(strings.TrimSpace(bot.Placement))
	switch placement {
	case "cloud":
		return "", nil

	case "host", "local", "":
		leaseDev, _, hasLease := r.leaseDevice(acctCtx, acct, botID)
		if hasLease && devices.IsValidDeviceKind(leaseDev.Kind) &&
			!strings.EqualFold(strings.TrimSpace(leaseDev.Kind), devices.DeviceKindCompanion) {
			return leaseDev.ID, nil
		}
		return "", nil

	case "companion", "computer":
		compDev, hasComp := r.boundComputerDevice(acctCtx, acct, bot)
		leaseDev, _, hasLease := r.leaseDevice(acctCtx, acct, botID)
		if hasLease && r.isCompatibleCompanionLease(bot, leaseDev, compDev, hasComp, false) {
			return leaseDev.ID, nil
		}
		if hasComp {
			return compDev.ID, nil
		}
		return "", nil

	case "hybrid", "host_with_failover":
		compDev, hasComp := r.boundComputerDevice(acctCtx, acct, bot)
		leaseDev, leaseLive, hasLease := r.leaseDevice(acctCtx, acct, botID)
		leaseEligible := false
		if hasLease && devices.IsValidDeviceKind(leaseDev.Kind) {
			if strings.EqualFold(strings.TrimSpace(leaseDev.Kind), devices.DeviceKindCompanion) {
				leaseEligible = r.isCompatibleCompanionLease(bot, leaseDev, compDev, hasComp, true)
			} else {
				leaseEligible = true
			}
		}
		if leaseEligible && leaseLive {
			return leaseDev.ID, nil
		}
		if hasComp {
			return compDev.ID, nil
		}
		if leaseEligible {
			return leaseDev.ID, nil
		}
		return "", nil

	default:
		return "", nil
	}
}

func (r *StoreDeviceResolver) isCompatibleCompanionLease(
	bot storebots.Bot,
	leaseDev devices.Device,
	compDev devices.Device,
	hasComp bool,
	requireBinding bool,
) bool {
	if !strings.EqualFold(strings.TrimSpace(leaseDev.Kind), devices.DeviceKindCompanion) {
		return false
	}
	hasComputerBinding := bot.ComputerID != nil && strings.TrimSpace(*bot.ComputerID) != ""
	if !hasComputerBinding {
		return !requireBinding
	}
	if r.computers == nil {
		return true
	}
	return hasComp && leaseDev.ID == compDev.ID
}

func (r *StoreDeviceResolver) leaseDevice(acctCtx context.Context, acct, botID string) (devices.Device, bool, bool) {
	if r.leases == nil {
		return devices.Device{}, false, false
	}
	leaseRow, err := r.leases.Get(acctCtx, botID)
	if err != nil || strings.TrimSpace(leaseRow.DeviceID) == "" {
		return devices.Device{}, false, false
	}
	if leaseRow.AccountID != "" && leaseRow.AccountID != acct {
		return devices.Device{}, false, false
	}
	dev, ok := r.activeDevice(acctCtx, acct, leaseRow.DeviceID)
	if !ok {
		return devices.Device{}, false, false
	}
	now := r.clock.Now().UTC()
	isLive := !leaseRow.ExpiresAt.IsZero() && leaseRow.ExpiresAt.After(now)
	return dev, isLive, true
}

func (r *StoreDeviceResolver) boundComputerDevice(acctCtx context.Context, acct string, bot storebots.Bot) (devices.Device, bool) {
	if bot.ComputerID == nil || strings.TrimSpace(*bot.ComputerID) == "" || r.computers == nil {
		return devices.Device{}, false
	}
	comp, err := r.computers.Get(acctCtx, strings.TrimSpace(*bot.ComputerID))
	if err != nil {
		return devices.Device{}, false
	}
	if comp.AccountID != "" && comp.AccountID != acct {
		return devices.Device{}, false
	}
	if strings.EqualFold(strings.TrimSpace(comp.State), string(ports.StateGone)) {
		return devices.Device{}, false
	}
	if strings.EqualFold(strings.TrimSpace(comp.Role), "host") {
		return devices.Device{}, false
	}
	if comp.DeviceID == nil || strings.TrimSpace(*comp.DeviceID) == "" {
		return devices.Device{}, false
	}
	dev, ok := r.activeDevice(acctCtx, acct, *comp.DeviceID)
	if !ok {
		return devices.Device{}, false
	}
	if !strings.EqualFold(strings.TrimSpace(dev.Kind), devices.DeviceKindCompanion) {
		return devices.Device{}, false
	}
	return dev, true
}

func (r *StoreDeviceResolver) activeDevice(acctCtx context.Context, acct, rawDeviceID string) (devices.Device, bool) {
	devID := strings.TrimSpace(rawDeviceID)
	if devID == "" || r.devices == nil {
		return devices.Device{}, false
	}
	dev, err := r.devices.Get(acctCtx, devID)
	if err != nil {
		return devices.Device{}, false
	}
	if dev.AccountID != "" && dev.AccountID != acct {
		return devices.Device{}, false
	}
	if dev.RevokedAt != nil {
		return devices.Device{}, false
	}
	return dev, true
}

type downloadURLSigner interface {
	SignedDownloadURL(ctx context.Context, sha256 string, ttl time.Duration) (ports.SignedURL, error)
}

// Config configures the cloud research API Handler.
type Config struct {
	// Bundles is the tenant-scoped research_bundles repository (required).
	Bundles BundleRepo
	// Sources optionally loads gatherer_sources for bundle detail and export compilation.
	Sources SourceRepo
	// Notes optionally loads gatherer_notes for bundle detail and export compilation.
	Notes NoteRepo
	// Bots verifies tenant-scoped bot existence and ownership on bundle creation.
	Bots BotRepo
	// Devices verifies tenant-scoped device ownership and non-revocation before forwarding or queuing.
	Devices DeviceRepo
	// Tx optionally wraps mutating database writes in a tenant-scoped transaction.
	Tx ports.Tx
	// Blobs optionally reads persisted compiled deliverables and signs Cloud export URLs.
	Blobs ports.Blobs
	// BlobMeta optionally verifies tenant-scoped blob metadata existence when Blobs is nil.
	BlobMeta BlobMetaRepo
	// DownloadSigner optionally overrides signed Cloud GET URL issuance.
	DownloadSigner func(ctx context.Context, accountID, sha256 string, ttl time.Duration) (ports.SignedURL, error)
	// DownloadTTL overrides defaultDownloadTTL (5m) when positive.
	DownloadTTL time.Duration
	// Bus optionally publishes research.bundle.updated lifecycle events.
	Bus ports.Bus
	// Gatherer optionally executes/cancels local research bundles when no companion device is targeted.
	Gatherer portprodcap.ResearchGatherer
	// Forwarder optionally proxies start/cancel requests to an active connected companion device.
	Forwarder ports.Forwarder
	// Commands optionally enqueues research.bundle.start / research.bundle.cancel when Forwarder reports ErrBotOffline.
	Commands ports.Commands
	// DeviceResolver optionally resolves the active companion device ULID for a bot.
	DeviceResolver DeviceResolver
	// Enforcer evaluates Casbin research:read / research:write decisions.
	Enforcer Enforcer
	// RefusalAuditor optionally records 403 Casbin refusal audit events.
	RefusalAuditor enforcer.AuditRecorder
	// Policy optionally evaluates ports.Policy.Decide before every mutation (fail-closed on deny/ask/error).
	Policy ports.Policy
	// Audit writes immutable hash-chained audit rows BEFORE every mutating DB commit (fail-closed when nil or failing).
	Audit MutationAuditor
	// IdempotencyRepo stores principal-scoped Idempotency-Key replay records.
	// Defaults to a bounded in-memory tenant-scoped store.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	// IdempotencyTTL overrides defaultIdempotencyTTL (24h) when positive.
	IdempotencyTTL time.Duration
	// IdempotencyMaxEntries bounds the fallback in-memory idempotency store size.
	IdempotencyMaxEntries int
	// Decomposer splits queries into sub-questions when creating a bundle without a local gatherer.
	Decomposer gatherer.Decomposer
	// Clock supplies deterministic UTC timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock
	// Logger receives structured logs (never secrets, tokens, or raw untrusted content).
	Logger *slog.Logger
}

type bundleDeviceKey struct {
	accountID string
	bundleID  string
}

// Handler serves the five CAP-RESEARCH-API strict-server operations using
// generated api/gen types exclusively.
type Handler struct {
	bundles        BundleRepo
	sources        SourceRepo
	notes          NoteRepo
	bots           BotRepo
	devices        DeviceRepo
	tx             ports.Tx
	blobs          ports.Blobs
	blobMeta       BlobMetaRepo
	downloadSigner func(ctx context.Context, accountID, sha256 string, ttl time.Duration) (ports.SignedURL, error)
	downloadTTL    time.Duration
	bus            ports.Bus
	gatherer       portprodcap.ResearchGatherer
	forwarder      ports.Forwarder
	commands       ports.Commands
	deviceResolver DeviceResolver
	enforcer       Enforcer
	refusalAudit   enforcer.AuditRecorder
	policy         ports.Policy
	audit          MutationAuditor
	idempotency    ports.Repo[httpx.IdempotencyRecord]
	idempotencyTTL time.Duration
	decomposer     gatherer.Decomposer
	clock          ports.Clock
	logger         *slog.Logger

	bundleDeviceMu   sync.RWMutex
	bundleDevices    map[string]map[string]string
	bundleDeviceRing []bundleDeviceKey
	bundleDeviceHead int
	eventSeq         atomic.Int64
}

// NewHandler constructs a cloud research API Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Bundles == nil {
		return nil, fmt.Errorf("%w: research bundles repository is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	downloadTTL := cfg.DownloadTTL
	if downloadTTL <= 0 {
		downloadTTL = defaultDownloadTTL
	}
	idemTTL := cfg.IdempotencyTTL
	if idemTTL <= 0 {
		idemTTL = defaultIdempotencyTTL
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = newMemoryIdempotencyRepo(clk, cfg.IdempotencyMaxEntries)
	}
	decomp := cfg.Decomposer
	if decomp == nil {
		decomp = &gatherer.HeuristicDecomposer{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{
		bundles:        cfg.Bundles,
		sources:        cfg.Sources,
		notes:          cfg.Notes,
		bots:           cfg.Bots,
		devices:        cfg.Devices,
		tx:             cfg.Tx,
		blobs:          cfg.Blobs,
		blobMeta:       cfg.BlobMeta,
		downloadSigner: cfg.DownloadSigner,
		downloadTTL:    downloadTTL,
		bus:            cfg.Bus,
		gatherer:       cfg.Gatherer,
		forwarder:      cfg.Forwarder,
		commands:       cfg.Commands,
		deviceResolver: cfg.DeviceResolver,
		enforcer:       cfg.Enforcer,
		refusalAudit:   cfg.RefusalAuditor,
		policy:         cfg.Policy,
		audit:          cfg.Audit,
		idempotency:    idemRepo,
		idempotencyTTL: idemTTL,
		decomposer:     decomp,
		clock:          clk,
		logger:         logger,
		bundleDevices:  make(map[string]map[string]string),
	}, nil
}

// ListResearchBundles handles GET /api/v1/research/bundles (`research:read`).
func (h *Handler) ListResearchBundles(
	ctx context.Context,
	req gen.ListResearchBundlesRequestObject,
) (gen.ListResearchBundlesResponseObject, error) {
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		return gen.ListResearchBundles401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}, nil
	}
	if err := h.authorize(ctx, principal, "research", "read", "listResearchBundles"); err != nil {
		if errors.Is(err, errForbidden) {
			return gen.ListResearchBundles403ApplicationProblemPlusJSONResponse{
				ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusForbidden, httpx.CodeForbidden, "Forbidden", "insufficient permissions for research:read"),
				),
			}, nil
		}
		return gen.ListResearchBundles500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "authorization evaluation failed"),
			),
		}, nil
	}

	limit := defaultPageLimit
	if req.Params.Limit != nil {
		if *req.Params.Limit < 1 || *req.Params.Limit > maxPageLimit {
			return gen.ListResearchBundles422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", "limit must be between 1 and 200"),
				),
			}, nil
		}
		limit = *req.Params.Limit
	}

	filter := make(map[string]string)
	if req.Params.BotId != nil {
		botID := strings.TrimSpace(*req.Params.BotId)
		if botID != "" {
			if !isValidULID(botID) {
				return gen.ListResearchBundles422ApplicationProblemPlusJSONResponse{
					ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
						problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", "bot_id must be a valid 26-character ULID"),
					),
				}, nil
			}
			filter["bot_id"] = botID
		}
	}
	if req.Params.Status != nil {
		st := portprodcap.ResearchStatus(strings.TrimSpace(string(*req.Params.Status)))
		if st != "" {
			if !st.Valid() {
				return gen.ListResearchBundles422ApplicationProblemPlusJSONResponse{
					ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
						problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", "invalid research bundle status filter"),
					),
				}, nil
			}
			filter["status"] = string(st)
		}
	}

	cursor := ""
	if req.Params.Cursor != nil {
		cursor = strings.TrimSpace(*req.Params.Cursor)
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)
	var (
		page  ports.Page[storeprodcap.ResearchBundle]
		items []gen.ResearchBundle
	)
	err := h.inProdcapTx(acctCtx, func(txCtx context.Context) error {
		var listErr error
		page, listErr = h.bundles.List(txCtx, ports.ListOpts{
			Limit:  limit,
			Cursor: cursor,
			Filter: filter,
		})
		if listErr != nil {
			return listErr
		}
		items = make([]gen.ResearchBundle, 0, len(page.Items))
		for _, row := range page.Items {
			items = append(items, h.toResearchBundle(txCtx, row))
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ports.ErrInvalidInput) {
			return gen.ListResearchBundles422ApplicationProblemPlusJSONResponse{
				ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", "invalid pagination cursor or filter"),
				),
			}, nil
		}
		return gen.ListResearchBundles500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to list research bundles"),
			),
		}, nil
	}

	body := gen.ResearchBundleList{
		Items: items,
	}
	var linkHeader *string
	if page.NextCursor != "" {
		next := page.NextCursor
		body.NextCursor = &next
		link := buildNextLink("/api/v1/research/bundles", next, limit, filter)
		linkHeader = &link
	}

	version := buildinfo.FullVersion()
	commit := buildinfo.ShortHash()
	return gen.ListResearchBundles200JSONResponse{
		Body: body,
		Headers: gen.ListResearchBundles200ResponseHeaders{
			Link:         linkHeader,
			XHugoVersion: &version,
			XHugoCommit:  &commit,
		},
	}, nil
}

// CreateResearchBundle handles POST /api/v1/research/bundles (`research:write`).
// Order of checks is strictly enforced:
//  1. Authentication + Casbin `research:write` authorization (403 + refusal audit)
//  2. Request & Idempotency-Key validation (400 / 422)
//  3. Principal-scoped Idempotency-Key replay / payload-mismatch check (409)
//  4. Policy.Decide + immutable hash-chained audit row BEFORE DB commit (fail-closed)
//  5. Tenant-scoped DB commit + companion forward/queue or local gatherer dispatch
func (h *Handler) CreateResearchBundle(
	ctx context.Context,
	req gen.CreateResearchBundleRequestObject,
) (gen.CreateResearchBundleResponseObject, error) {
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		return gen.CreateResearchBundle401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}, nil
	}
	if err := h.authorize(ctx, principal, "research", "write", "createResearchBundle"); err != nil {
		if errors.Is(err, errForbidden) {
			return gen.CreateResearchBundle403ApplicationProblemPlusJSONResponse{
				ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusForbidden, httpx.CodeForbidden, "Forbidden", "insufficient permissions for research:write"),
				),
			}, nil
		}
		return gen.CreateResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "authorization evaluation failed"),
			),
		}, nil
	}

	if req.Body == nil {
		return gen.CreateResearchBundle400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "Bad request", "request body is required"),
			),
		}, nil
	}

	rawIdemKey := ""
	if req.Params.IdempotencyKey != nil {
		rawIdemKey = *req.Params.IdempotencyKey
	}
	idemKey, keyErr := validateIdempotencyKey(rawIdemKey)
	if keyErr != nil {
		return gen.CreateResearchBundle422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", keyErr.Error()),
			),
		}, nil
	}

	normalized, valErr := normalizeCreateRequest(*req.Body)
	if valErr != nil {
		return gen.CreateResearchBundle422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", valErr.Error()),
			),
		}, nil
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)

	// Verify tenant ownership of bot_id and explicit device_id (and non-revocation)
	// strictly before idempotency replay, policy evaluation, audit, DB commit, or dispatch.
	if errResp := h.validateCreateTargets(acctCtx, principal.AccountID, normalized.BotID, normalized.DeviceID); errResp != nil {
		return errResp, nil
	}

	payloadHash, err := hashCanonicalPayload(normalized)
	if err != nil {
		return gen.CreateResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to fingerprint request"),
			),
		}, nil
	}

	const canonicalCreatePath = "/api/v1/research/bundles"
	if idemKey != "" {
		res, lookupErr := h.lookupIdempotency(acctCtx, principal.Subject, http.MethodPost, canonicalCreatePath, idemKey, payloadHash)
		if lookupErr != nil {
			return gen.CreateResearchBundle500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "idempotency lookup failed"),
				),
			}, nil
		}
		if res.conflict {
			return gen.CreateResearchBundle409ApplicationProblemPlusJSONResponse{
				ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusConflict, httpx.CodeIdempotencyKeyReuse, "Conflict", "idempotency_key_reuse: Idempotency-Key reused with different request payload"),
				),
			}, nil
		}
		if res.hit {
			var replayed gen.ResearchBundleDetail
			if uErr := json.Unmarshal(res.record.Body, &replayed); uErr == nil {
				h.refreshSignedExportFields(acctCtx, principal.AccountID, &replayed)
				loc := "/api/v1/research/bundles/" + replayed.Id
				replayedFlag := "true"
				version := buildinfo.FullVersion()
				commit := buildinfo.ShortHash()
				return gen.CreateResearchBundle201JSONResponse{
					Body: replayed,
					Headers: gen.CreateResearchBundle201ResponseHeaders{
						Location:            &loc,
						IdempotencyReplayed: &replayedFlag,
						XHugoVersion:        &version,
						XHugoCommit:         &commit,
					},
				}, nil
			}
		}
	}

	bundleID := storeprodcap.NewULID()

	// Audit-first: Policy.Decide + immutable hash-chained audit row MUST succeed before DB commit.
	polStatus, polCode, polDetail := h.decidePolicyAndAudit(
		acctCtx,
		principal,
		normalized.BotID,
		normalized.RunID,
		"research.bundle.create",
		ports.ActionKindChange,
		"research_bundle:"+bundleID,
	)
	if polStatus != 0 {
		return createErrorResponse(ctx, polStatus, polCode, polDetail), nil
	}

	deviceID := normalized.DeviceID
	if deviceID == "" && h.deviceResolver != nil {
		if resolved, rErr := h.deviceResolver.ResolveDevice(acctCtx, principal.AccountID, normalized.BotID); rErr == nil {
			candidate := strings.TrimSpace(resolved)
			if candidate != "" && h.isActiveTenantDevice(acctCtx, principal.AccountID, candidate) {
				deviceID = candidate
			}
		}
	}

	var detail gen.ResearchBundleDetail
	if deviceID == "" && h.gatherer != nil {
		startReq := portprodcap.StartBundleRequest{
			AccountID:      principal.AccountID,
			BotID:          normalized.BotID,
			ConversationID: normalized.ConversationID,
			RunID:          normalized.RunID,
			Title:          normalized.Title,
			Query:          normalized.Query,
			SubQuestions:   normalized.SubQuestions,
			ArtifactFormat: portprodcap.ArtifactFormat(normalized.ArtifactFormat),
			StorageTier:    portprodcap.StorageTier(normalized.StorageTier),
		}
		view, startErr := h.gatherer.StartBundle(acctCtx, startReq)
		if startErr != nil {
			if errors.Is(startErr, ports.ErrInvalidInput) {
				return gen.CreateResearchBundle422ApplicationProblemPlusJSONResponse{
					ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
						problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", "research bundle request rejected"),
					),
				}, nil
			}
			return gen.CreateResearchBundle500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to execute research gatherer"),
				),
			}, nil
		}
		detail = h.buildDetailFromGathererView(acctCtx, view)
		h.rememberBundleDevice(principal.AccountID, detail.Id, localDevicePinSentinel)
		mode := gen.ResearchBundleDetailDispatchModeLocal
		detail.DispatchMode = &mode
	} else {
		subQuestions, dErr := h.decomposer.Decompose(acctCtx, normalized.Query, normalized.SubQuestions)
		if dErr != nil {
			return gen.CreateResearchBundle500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to decompose research query"),
				),
			}, nil
		}
		subQJSON, _ := json.Marshal(subQuestions)
		now := h.clock.Now().UTC()

		row := storeprodcap.ResearchBundle{
			ID:             bundleID,
			AccountID:      principal.AccountID,
			BotID:          normalized.BotID,
			ConversationID: nonEmptyPtr(normalized.ConversationID),
			RunID:          nonEmptyPtr(normalized.RunID),
			Title:          normalized.Title,
			Query:          normalized.Query,
			Status:         string(portprodcap.ResearchStatusDecomposing),
			SubQuestions:   storeprodcap.JSONText(subQJSON),
			Contradictions: storeprodcap.JSONText("[]"),
			ArtifactFormat: normalized.ArtifactFormat,
			StorageTier:    normalized.StorageTier,
			CreatedAt:      now,
			UpdatedAt:      now,
		}

		err = h.inProdcapTx(acctCtx, func(txCtx context.Context) error {
			return h.bundles.Put(txCtx, row)
		})
		if err != nil {
			if errors.Is(err, ports.ErrInvalidInput) {
				return gen.CreateResearchBundle422ApplicationProblemPlusJSONResponse{
					ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
						problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", "invalid research bundle payload"),
					),
				}, nil
			}
			return gen.CreateResearchBundle500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to persist research bundle"),
				),
			}, nil
		}

		if deviceID != "" {
			h.rememberBundleDevice(principal.AccountID, row.ID, deviceID)
		} else {
			h.rememberBundleDevice(principal.AccountID, row.ID, localDevicePinSentinel)
		}
		dispatchMode := h.dispatchStartToCompanion(acctCtx, deviceID, row, subQuestions)
		h.publishBundleEvent(acctCtx, row, deviceID, 0, 0)
		detail = h.buildDetailFromRow(acctCtx, row, nil, nil)
		detail.DispatchMode = &dispatchMode
	}

	if storeErr := h.storeIdempotency(acctCtx, principal.AccountID, principal.Subject, http.MethodPost, canonicalCreatePath, idemKey, payloadHash, http.StatusCreated, detail); storeErr != nil {
		h.logWarn(ctx, principal.AccountID, detail.BotId, derefStr(detail.RunId), "idempotency_store_failed")
	}

	h.logInfo(ctx, principal.AccountID, detail.BotId, derefStr(detail.RunId), "create_bundle_ok")

	loc := "/api/v1/research/bundles/" + detail.Id
	version := buildinfo.FullVersion()
	commit := buildinfo.ShortHash()
	return gen.CreateResearchBundle201JSONResponse{
		Body: detail,
		Headers: gen.CreateResearchBundle201ResponseHeaders{
			Location:     &loc,
			XHugoVersion: &version,
			XHugoCommit:  &commit,
		},
	}, nil
}

// GetResearchBundle handles GET /api/v1/research/bundles/{id} (`research:read`).
// Cross-tenant or missing bundle IDs always return 404 without leaking existence.
func (h *Handler) GetResearchBundle(
	ctx context.Context,
	req gen.GetResearchBundleRequestObject,
) (gen.GetResearchBundleResponseObject, error) {
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		return gen.GetResearchBundle401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}, nil
	}
	if err := h.authorize(ctx, principal, "research", "read", "getResearchBundle"); err != nil {
		if errors.Is(err, errForbidden) {
			return gen.GetResearchBundle403ApplicationProblemPlusJSONResponse{
				ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusForbidden, httpx.CodeForbidden, "Forbidden", "insufficient permissions for research:read"),
				),
			}, nil
		}
		return gen.GetResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "authorization evaluation failed"),
			),
		}, nil
	}

	id := strings.TrimSpace(req.Id)
	if !isValidULID(id) {
		return gen.GetResearchBundle404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "research bundle not found"),
			),
		}, nil
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)
	var (
		row     storeprodcap.ResearchBundle
		sources []storeprodcap.GathererSource
		notes   []storeprodcap.GathererNote
	)
	err := h.inProdcapTx(acctCtx, func(txCtx context.Context) error {
		var getErr error
		row, getErr = h.bundles.Get(txCtx, id)
		if getErr != nil {
			return getErr
		}
		if row.AccountID != "" && row.AccountID != principal.AccountID {
			return ports.ErrNotFound
		}
		sources, getErr = h.listBundleSources(txCtx, id)
		if getErr != nil {
			return getErr
		}
		notes, getErr = h.listBundleNotes(txCtx, id)
		return getErr
	})
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return gen.GetResearchBundle404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "research bundle not found"),
				),
			}, nil
		}
		return gen.GetResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to load research bundle"),
			),
		}, nil
	}

	detail := h.buildDetailFromRow(acctCtx, row, sources, notes)
	cacheControl := "no-store"
	version := buildinfo.FullVersion()
	commit := buildinfo.ShortHash()
	return gen.GetResearchBundle200JSONResponse{
		Body: detail,
		Headers: gen.GetResearchBundle200ResponseHeaders{
			CacheControl: &cacheControl,
			XHugoVersion: &version,
			XHugoCommit:  &commit,
		},
	}, nil
}

// CancelResearchBundle handles DELETE /api/v1/research/bundles/{id} (`research:write`).
func (h *Handler) CancelResearchBundle(
	ctx context.Context,
	req gen.CancelResearchBundleRequestObject,
) (gen.CancelResearchBundleResponseObject, error) {
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		return gen.CancelResearchBundle401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}, nil
	}
	if err := h.authorize(ctx, principal, "research", "write", "cancelResearchBundle"); err != nil {
		if errors.Is(err, errForbidden) {
			return gen.CancelResearchBundle403ApplicationProblemPlusJSONResponse{
				ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusForbidden, httpx.CodeForbidden, "Forbidden", "insufficient permissions for research:write"),
				),
			}, nil
		}
		return gen.CancelResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "authorization evaluation failed"),
			),
		}, nil
	}

	rawIdemKey := ""
	if req.Params.IdempotencyKey != nil {
		rawIdemKey = *req.Params.IdempotencyKey
	}
	idemKey, keyErr := validateIdempotencyKey(rawIdemKey)
	if keyErr != nil {
		return gen.CancelResearchBundle422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", keyErr.Error()),
			),
		}, nil
	}

	id := strings.TrimSpace(req.Id)
	if !isValidULID(id) {
		return gen.CancelResearchBundle404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "research bundle not found"),
			),
		}, nil
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)
	var row storeprodcap.ResearchBundle
	err := h.inProdcapTx(acctCtx, func(txCtx context.Context) error {
		var getErr error
		row, getErr = h.bundles.Get(txCtx, id)
		return getErr
	})
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return gen.CancelResearchBundle404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "research bundle not found"),
				),
			}, nil
		}
		return gen.CancelResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to load research bundle"),
			),
		}, nil
	}
	if row.AccountID != "" && row.AccountID != principal.AccountID {
		return gen.CancelResearchBundle404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "research bundle not found"),
			),
		}, nil
	}

	canonicalPath := "/api/v1/research/bundles/" + id
	payloadHash, _ := hashCanonicalPayload(map[string]string{"action": "cancel", "id": id})
	if idemKey != "" {
		res, lookupErr := h.lookupIdempotency(acctCtx, principal.Subject, http.MethodDelete, canonicalPath, idemKey, payloadHash)
		if lookupErr != nil {
			return gen.CancelResearchBundle500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "idempotency lookup failed"),
				),
			}, nil
		}
		if res.conflict {
			return gen.CancelResearchBundle409ApplicationProblemPlusJSONResponse{
				ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusConflict, httpx.CodeIdempotencyKeyReuse, "Conflict", "idempotency_key_reuse: Idempotency-Key reused with different request payload"),
				),
			}, nil
		}
		if res.hit {
			var replayed gen.ResearchBundle
			if uErr := json.Unmarshal(res.record.Body, &replayed); uErr == nil {
				replayedFlag := "true"
				version := buildinfo.FullVersion()
				commit := buildinfo.ShortHash()
				return gen.CancelResearchBundle200JSONResponse{
					Body: replayed,
					Headers: gen.CancelResearchBundle200ResponseHeaders{
						IdempotencyReplayed: &replayedFlag,
						XHugoVersion:        &version,
						XHugoCommit:         &commit,
					},
				}, nil
			}
		}
	}

	// Audit-first: Policy.Decide + immutable hash-chained audit row MUST succeed before DB commit.
	polStatus, polCode, polDetail := h.decidePolicyAndAudit(
		acctCtx,
		principal,
		row.BotID,
		derefStr(row.RunID),
		"research.bundle.cancel",
		ports.ActionKindChange,
		"research_bundle:"+row.ID,
	)
	if polStatus != 0 {
		return cancelErrorResponse(ctx, polStatus, polCode, polDetail), nil
	}

	wasAlreadyTerminal := isTerminalResearchStatus(row.Status)
	now := h.clock.Now().UTC()
	row.Status = string(portprodcap.ResearchStatusFailed)
	row.UpdatedAt = now

	var summary gen.ResearchBundle
	err = h.inProdcapTx(acctCtx, func(txCtx context.Context) error {
		if putErr := h.bundles.Put(txCtx, row); putErr != nil {
			return putErr
		}
		summary = h.toResearchBundle(txCtx, row)
		return nil
	})
	if err != nil {
		return gen.CancelResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to cancel research bundle"),
			),
		}, nil
	}

	if h.gatherer != nil {
		_ = h.gatherer.Cancel(acctCtx, row.ID)
	}
	var cancelDeviceID string
	if !wasAlreadyTerminal {
		cancelDeviceID = h.dispatchCancelToCompanion(acctCtx, row)
	}
	h.publishBundleEvent(acctCtx, row, cancelDeviceID, 0, 0)

	if storeErr := h.storeIdempotency(acctCtx, principal.AccountID, principal.Subject, http.MethodDelete, canonicalPath, idemKey, payloadHash, http.StatusOK, summary); storeErr != nil {
		h.logWarn(ctx, principal.AccountID, row.BotID, derefStr(row.RunID), "idempotency_store_failed")
	}

	h.logInfo(ctx, principal.AccountID, row.BotID, derefStr(row.RunID), "cancel_bundle_ok")

	version := buildinfo.FullVersion()
	commit := buildinfo.ShortHash()
	return gen.CancelResearchBundle200JSONResponse{
		Body: summary,
		Headers: gen.CancelResearchBundle200ResponseHeaders{
			XHugoVersion: &version,
			XHugoCommit:  &commit,
		},
	}, nil
}

// ExportResearchArtifact handles GET /api/v1/research/bundles/{id}/export (`research:read`).
func (h *Handler) ExportResearchArtifact(
	ctx context.Context,
	req gen.ExportResearchArtifactRequestObject,
) (gen.ExportResearchArtifactResponseObject, error) {
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		return gen.ExportResearchArtifact401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}, nil
	}
	if err := h.authorize(ctx, principal, "research", "read", "exportResearchArtifact"); err != nil {
		if errors.Is(err, errForbidden) {
			return gen.ExportResearchArtifact403ApplicationProblemPlusJSONResponse{
				ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusForbidden, httpx.CodeForbidden, "Forbidden", "insufficient permissions for research:read"),
				),
			}, nil
		}
		return gen.ExportResearchArtifact500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "authorization evaluation failed"),
			),
		}, nil
	}

	format := portprodcap.ArtifactFormatMD
	if req.Params.Format != nil && strings.TrimSpace(string(*req.Params.Format)) != "" {
		format = portprodcap.ArtifactFormat(strings.TrimSpace(string(*req.Params.Format)))
	}
	if !format.Valid() {
		return gen.ExportResearchArtifact422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", "format must be one of md, html, pdf"),
			),
		}, nil
	}

	id := strings.TrimSpace(req.Id)
	if !isValidULID(id) {
		return gen.ExportResearchArtifact404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "research bundle not found"),
			),
		}, nil
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)
	var row storeprodcap.ResearchBundle
	err := h.inProdcapTx(acctCtx, func(txCtx context.Context) error {
		var getErr error
		row, getErr = h.bundles.Get(txCtx, id)
		return getErr
	})
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return gen.ExportResearchArtifact404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					problemBody(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "research bundle not found"),
				),
			}, nil
		}
		return gen.ExportResearchArtifact500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to load research bundle"),
			),
		}, nil
	}
	if row.AccountID != "" && row.AccountID != principal.AccountID {
		return gen.ExportResearchArtifact404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "research bundle not found"),
			),
		}, nil
	}

	version := buildinfo.FullVersion()
	commit := buildinfo.ShortHash()
	cacheControl := "no-store"

	// Optional 302 redirect to short-lived pre-signed Cloud artifact download URL
	// (only for cloud-tier bundles whose artifact blob is confirmed present).
	if req.Params.Redirect != nil && *req.Params.Redirect &&
		row.ArtifactBlobSHA != nil && strings.TrimSpace(*row.ArtifactBlobSHA) != "" &&
		strings.EqualFold(row.ArtifactFormat, string(format)) {
		if signed, ok := h.trySignArtifactURL(acctCtx, principal.AccountID, row.StorageTier, *row.ArtifactBlobSHA); ok {
			return gen.ExportResearchArtifact302Response{
				Headers: gen.ExportResearchArtifact302ResponseHeaders{
					Location:     signed.URL,
					CacheControl: &cacheControl,
					XHugoVersion: &version,
					XHugoCommit:  &commit,
				},
			}, nil
		}
	}

	data, err := h.loadOrCompileArtifact(acctCtx, row, format)
	if err != nil {
		return gen.ExportResearchArtifact500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to compile research deliverable"),
			),
		}, nil
	}

	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])
	disp := fmt.Sprintf(`attachment; filename="research-%s.%s"`, row.ID, string(format))
	headers := gen.ExportResearchArtifact200ResponseHeaders{
		CacheControl:        &cacheControl,
		ContentDisposition:  &disp,
		XHugoArtifactSha256: &shaHex,
		XHugoVersion:        &version,
		XHugoCommit:         &commit,
	}

	switch format {
	case portprodcap.ArtifactFormatMD:
		return gen.ExportResearchArtifact200TextmarkdownResponse{
			Body:          bytes.NewReader(data),
			Headers:       headers,
			ContentLength: int64(len(data)),
		}, nil
	case portprodcap.ArtifactFormatHTML:
		return gen.ExportResearchArtifact200TexthtmlResponse{
			Body:          bytes.NewReader(data),
			Headers:       headers,
			ContentLength: int64(len(data)),
		}, nil
	case portprodcap.ArtifactFormatPDF:
		return gen.ExportResearchArtifact200ApplicationpdfResponse{
			Body:          bytes.NewReader(data),
			Headers:       headers,
			ContentLength: int64(len(data)),
		}, nil
	default:
		return gen.ExportResearchArtifact422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Validation failed", "unsupported artifact format"),
			),
		}, nil
	}
}

// --- Internal helpers ---

func (h *Handler) inProdcapTx(acctCtx context.Context, fn func(txCtx context.Context) error) error {
	if h.tx != nil {
		return h.tx.InTx(acctCtx, fn)
	}
	return fn(acctCtx)
}

func (h *Handler) authorize(ctx context.Context, p enforcer.Principal, obj, act, operation string) error {
	if h.enforcer == nil {
		return nil
	}
	allowed, err := h.enforcer.Enforce(ctx, p.Subject, p.Domain(), obj, act)
	if err != nil {
		return err
	}
	if !allowed {
		h.recordRefusalAudit(ctx, p, obj, act, operation)
		return errForbidden
	}
	return nil
}

func (h *Handler) recordRefusalAudit(ctx context.Context, p enforcer.Principal, obj, act, operation string) {
	if h.refusalAudit == nil {
		return
	}
	_ = h.refusalAudit.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: p.AccountID,
		Actor:     p.Subject,
		Obj:       obj,
		Act:       act,
		Operation: operation,
		Status:    http.StatusForbidden,
		Target:    obj,
		Reason:    "forbidden",
	})
}

// decidePolicyAndAudit runs ports.Policy.Decide (when configured) and writes an
// immutable hash-chained audit row BEFORE any DB mutation commits. Returns
// (0, "", "") when allowed and audited, or an HTTP error status/code/detail
// when denied or when audit persistence fails (fail-closed).
func (h *Handler) decidePolicyAndAudit(
	acctCtx context.Context,
	p enforcer.Principal,
	botID, runID, action string,
	kind ports.ActionKind,
	target string,
) (int, string, string) {
	outcome := string(ports.PolicyOutcomeAllow)
	ruleID := ""
	deniedStatus := 0
	deniedCode := ""
	deniedDetail := ""

	if h.policy != nil {
		decision, err := h.policy.Decide(acctCtx, ports.PolicyRequest{
			AccountID: p.AccountID,
			BotID:     botID,
			RunID:     runID,
			Origin:    "api",
			Kind:      kind,
			Target:    target,
			Call: ports.ToolCall{
				Name: action,
			},
		})
		if err != nil {
			return http.StatusServiceUnavailable, httpx.CodeUnavailable, "policy evaluation unavailable"
		}
		ruleID = strings.TrimSpace(decision.RuleID)
		switch decision.Outcome {
		case ports.PolicyOutcomeAllow:
			outcome = string(ports.PolicyOutcomeAllow)
		case ports.PolicyOutcomeAsk:
			outcome = string(ports.PolicyOutcomeAsk)
			deniedStatus = http.StatusForbidden
			deniedCode = httpx.CodeForbidden
			deniedDetail = "policy requires explicit human approval"
		default:
			outcome = string(ports.PolicyOutcomeDeny)
			deniedStatus = http.StatusForbidden
			deniedCode = httpx.CodeForbidden
			deniedDetail = "action denied by policy"
		}
	}

	if h.audit == nil {
		return http.StatusServiceUnavailable, audit.ErrCodeAuditUnavailable, "audit recorder unavailable"
	}
	_, err := h.audit.Record(acctCtx, audit.Entry{
		AccountID: p.AccountID,
		At:        h.clock.Now().UTC(),
		Actor:     p.Subject,
		BotID:     botID,
		RunID:     runID,
		Tool:      action,
		Kind:      kind,
		Target:    target,
		RuleID:    ruleID,
		Outcome:   outcome,
	})
	if err != nil {
		return http.StatusServiceUnavailable, audit.ErrCodeAuditUnavailable, "audit persistence failed"
	}

	if deniedStatus != 0 {
		return deniedStatus, deniedCode, deniedDetail
	}
	return 0, "", ""
}

func (h *Handler) dispatchStartToCompanion(
	acctCtx context.Context,
	deviceID string,
	row storeprodcap.ResearchBundle,
	subQuestions []string,
) gen.ResearchBundleDetailDispatchMode {
	if deviceID == "" {
		return gen.ResearchBundleDetailDispatchModeLocal
	}
	payload, _ := json.Marshal(map[string]any{
		"bundle_id":       row.ID,
		"bot_id":          row.BotID,
		"conversation_id": derefStr(row.ConversationID),
		"run_id":          derefStr(row.RunID),
		"title":           row.Title,
		"query":           row.Query,
		"sub_questions":   subQuestions,
		"artifact_format": row.ArtifactFormat,
		"storage_tier":    row.StorageTier,
	})
	if h.forwarder != nil {
		fwdReq, err := http.NewRequestWithContext(acctCtx, http.MethodPost, "/api/v1/research/bundles", bytes.NewReader(payload))
		if err == nil {
			fwdReq.Header.Set("Content-Type", httpx.ContentTypeJSON)
			fwdReq.Header.Set("X-Hugo-Bundle-Id", row.ID)
			rec := httptest.NewRecorder()
			fwdErr := h.forwarder.Forward(rec, fwdReq, deviceID)
			if fwdErr == nil && rec.Code >= 200 && rec.Code < 300 {
				return gen.ResearchBundleDetailDispatchModeForwarded
			}
			if errors.Is(fwdErr, ports.ErrBotOffline) && h.commands != nil {
				if _, qErr := h.commands.Enqueue(acctCtx, deviceID, "research.bundle.start", payload); qErr == nil {
					return gen.ResearchBundleDetailDispatchModeQueued
				}
			}
		}
	}
	if h.commands != nil {
		if _, qErr := h.commands.Enqueue(acctCtx, deviceID, "research.bundle.start", payload); qErr == nil {
			return gen.ResearchBundleDetailDispatchModeQueued
		}
	}
	return gen.ResearchBundleDetailDispatchModeLocal
}

func (h *Handler) validateCreateTargets(
	acctCtx context.Context,
	accountID, botID, deviceID string,
) gen.CreateResearchBundleResponseObject {
	if h.bots != nil {
		bot, err := h.bots.Get(acctCtx, botID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return gen.CreateResearchBundle404ApplicationProblemPlusJSONResponse{
					NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
						problemBody(acctCtx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "bot not found"),
					),
				}
			}
			return gen.CreateResearchBundle500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					problemBody(acctCtx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to verify bot ownership"),
				),
			}
		}
		if (bot.AccountID != "" && bot.AccountID != accountID) || bot.DeletedAt != nil {
			return gen.CreateResearchBundle404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					problemBody(acctCtx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "bot not found"),
				),
			}
		}
	}

	if deviceID != "" {
		if h.devices == nil {
			return gen.CreateResearchBundle503ApplicationProblemPlusJSONResponse{
				UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(
					problemBody(acctCtx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "Service unavailable", "device registry unavailable"),
				),
			}
		}
		dev, err := h.devices.Get(acctCtx, deviceID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return gen.CreateResearchBundle404ApplicationProblemPlusJSONResponse{
					NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
						problemBody(acctCtx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "device not found"),
					),
				}
			}
			return gen.CreateResearchBundle500ApplicationProblemPlusJSONResponse{
				InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
					problemBody(acctCtx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to verify device ownership"),
				),
			}
		}
		if dev.AccountID != "" && dev.AccountID != accountID {
			return gen.CreateResearchBundle404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
					problemBody(acctCtx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "device not found"),
				),
			}
		}
		if dev.RevokedAt != nil {
			return gen.CreateResearchBundle409ApplicationProblemPlusJSONResponse{
				ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
					problemBody(acctCtx, http.StatusConflict, httpx.CodeConflict, "Conflict", "target device has been revoked"),
				),
			}
		}
	}

	return nil
}

func (h *Handler) isActiveTenantDevice(acctCtx context.Context, accountID, deviceID string) bool {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return false
	}
	if h.devices == nil {
		return true
	}
	dev, err := h.devices.Get(acctCtx, id)
	if err != nil {
		return false
	}
	if dev.AccountID != "" && dev.AccountID != accountID {
		return false
	}
	return dev.RevokedAt == nil
}

func isTerminalResearchStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case string(portprodcap.ResearchStatusDone),
		string(portprodcap.ResearchStatusFailed),
		"canceled",
		"cancelled":
		return true
	default:
		return false
	}
}

func (h *Handler) rememberBundleDevice(accountID, bundleID, deviceID string) {
	acct := strings.TrimSpace(accountID)
	bid := strings.TrimSpace(bundleID)
	did := strings.TrimSpace(deviceID)
	if acct == "" || bid == "" || did == "" {
		return
	}
	h.bundleDeviceMu.Lock()
	defer h.bundleDeviceMu.Unlock()
	if h.bundleDevices == nil {
		h.bundleDevices = make(map[string]map[string]string)
	}
	if m := h.bundleDevices[acct]; m != nil {
		if _, exists := m[bid]; exists {
			m[bid] = did
			return
		}
	}
	if len(h.bundleDeviceRing) < maxTrackedBundleDevs {
		if h.bundleDeviceRing == nil {
			h.bundleDeviceRing = make([]bundleDeviceKey, 0, 64)
		}
		h.bundleDeviceRing = append(h.bundleDeviceRing, bundleDeviceKey{accountID: acct, bundleID: bid})
	} else {
		oldest := h.bundleDeviceRing[h.bundleDeviceHead]
		if m := h.bundleDevices[oldest.accountID]; m != nil {
			delete(m, oldest.bundleID)
			if len(m) == 0 {
				delete(h.bundleDevices, oldest.accountID)
			}
		}
		h.bundleDeviceRing[h.bundleDeviceHead] = bundleDeviceKey{accountID: acct, bundleID: bid}
		h.bundleDeviceHead = (h.bundleDeviceHead + 1) % len(h.bundleDeviceRing)
	}
	if h.bundleDevices[acct] == nil {
		h.bundleDevices[acct] = make(map[string]string)
	}
	h.bundleDevices[acct][bid] = did
}

func (h *Handler) lookupBundleDevice(accountID, bundleID string) (string, bool) {
	acct := strings.TrimSpace(accountID)
	bid := strings.TrimSpace(bundleID)
	if acct == "" || bid == "" {
		return "", false
	}
	h.bundleDeviceMu.RLock()
	defer h.bundleDeviceMu.RUnlock()
	m := h.bundleDevices[acct]
	if m == nil {
		return "", false
	}
	devID, ok := m[bid]
	if !ok || strings.TrimSpace(devID) == "" {
		return "", false
	}
	return devID, true
}

func (h *Handler) dispatchCancelToCompanion(acctCtx context.Context, row storeprodcap.ResearchBundle) string {
	var deviceID string
	if pinnedDeviceID, wasPinned := h.lookupBundleDevice(row.AccountID, row.ID); wasPinned {
		if pinnedDeviceID == localDevicePinSentinel || !h.isActiveTenantDevice(acctCtx, row.AccountID, pinnedDeviceID) {
			return ""
		}
		deviceID = pinnedDeviceID
	} else if h.deviceResolver != nil {
		if resolved, err := h.deviceResolver.ResolveDevice(acctCtx, row.AccountID, row.BotID); err == nil {
			candidate := strings.TrimSpace(resolved)
			if candidate != "" && h.isActiveTenantDevice(acctCtx, row.AccountID, candidate) {
				deviceID = candidate
			}
		}
	}
	if deviceID == "" {
		return ""
	}
	payload, _ := json.Marshal(map[string]any{
		"bundle_id": row.ID,
		"bot_id":    row.BotID,
	})
	if h.forwarder != nil {
		fwdReq, reqErr := http.NewRequestWithContext(acctCtx, http.MethodDelete, "/api/v1/research/bundles/"+row.ID, nil)
		if reqErr == nil {
			rec := httptest.NewRecorder()
			fwdErr := h.forwarder.Forward(rec, fwdReq, deviceID)
			if fwdErr == nil && rec.Code >= 200 && rec.Code < 300 {
				return deviceID
			}
			if errors.Is(fwdErr, ports.ErrBotOffline) && h.commands != nil {
				_, _ = h.commands.Enqueue(acctCtx, deviceID, "research.bundle.cancel", payload)
				return deviceID
			}
		}
	}
	if h.commands != nil {
		_, _ = h.commands.Enqueue(acctCtx, deviceID, "research.bundle.cancel", payload)
	}
	return deviceID
}

func (h *Handler) publishBundleEvent(acctCtx context.Context, row storeprodcap.ResearchBundle, deviceID string, sourceCount, noteCount int) {
	if h.bus == nil {
		return
	}
	subQs := decodeSubQuestions(row.SubQuestions)
	contradictions := decodeContradictions(row.Contradictions)
	cCount := int32(len(contradictions))
	ev := gen.ResearchBundleUpdatedEvent{
		BundleID:            row.ID,
		Status:              row.Status,
		SourcesCount:        int32(sourceCount),
		NotesCount:          int32(noteCount),
		SubQuestionsTotal:   int32(len(subQs)),
		ArtifactFormat:      row.ArtifactFormat,
		ArtifactBlobSHA:     derefStr(row.ArtifactBlobSHA),
		ContradictionsCount: &cCount,
		StorageTier:         row.StorageTier,
		Title:               row.Title,
	}
	evDeviceID := strings.TrimSpace(deviceID)
	if evDeviceID == "" {
		evDeviceID = ServiceName
	}
	raw, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
		Type:           string(gen.EventTypeResearchBundleUpdated),
		AccountID:      row.AccountID,
		DeviceID:       evDeviceID,
		Seq:            h.eventSeq.Add(1),
		Fence:          1,
		At:             h.clock.Now().UTC(),
		BotID:          row.BotID,
		ConversationID: derefStr(row.ConversationID),
		RunID:          derefStr(row.RunID),
	}, ev)
	if err != nil {
		return
	}
	_ = h.bus.Publish(acctCtx, gatherer.EventSubjectResearchBundleUpdated, raw)
}

func (h *Handler) loadOrCompileArtifact(
	acctCtx context.Context,
	row storeprodcap.ResearchBundle,
	format portprodcap.ArtifactFormat,
) ([]byte, error) {
	if h.blobs != nil && row.ArtifactBlobSHA != nil &&
		strings.TrimSpace(*row.ArtifactBlobSHA) != "" &&
		strings.EqualFold(row.StorageTier, string(portprodcap.StorageTierCloud)) &&
		strings.EqualFold(row.ArtifactFormat, string(format)) {
		rawSHA := normalizeBlobSHA(*row.ArtifactBlobSHA)
		if rawSHA != "" {
			rc, _, err := h.blobs.Get(acctCtx, rawSHA)
			if err == nil {
				defer rc.Close()
				if data, readErr := io.ReadAll(rc); readErr == nil && len(data) > 0 {
					return data, nil
				}
			}
		}
	}

	var (
		sources []storeprodcap.GathererSource
		notes   []storeprodcap.GathererNote
	)
	if err := h.inProdcapTx(acctCtx, func(txCtx context.Context) error {
		var listErr error
		sources, listErr = h.listBundleSources(txCtx, row.ID)
		if listErr != nil {
			return listErr
		}
		notes, listErr = h.listBundleNotes(txCtx, row.ID)
		return listErr
	}); err != nil {
		return nil, err
	}

	view := rowToBundleView(row, len(sources), len(notes))
	srcRecords := make([]gatherer.SourceRecord, 0, len(sources))
	for _, s := range sources {
		srcRecords = append(srcRecords, gatherer.SourceRecord{
			ID:              s.ID,
			AccountID:       s.AccountID,
			BundleID:        s.BundleID,
			SourceKind:      portprodcap.SourceKind(s.SourceKind),
			URI:             s.URI,
			Title:           derefStr(s.Title),
			SnapshotBlobSHA: derefStr(s.SnapshotBlobSHA),
			ContentHash:     derefStr(s.ContentHash),
			Tainted:         s.Tainted,
			FetchedAt:       s.FetchedAt,
		})
	}
	noteRecords := make([]gatherer.NoteRecord, 0, len(notes))
	for _, n := range notes {
		noteRecords = append(noteRecords, gatherer.NoteRecord{
			ID:             n.ID,
			AccountID:      n.AccountID,
			BundleID:       n.BundleID,
			SourceID:       derefStr(n.SourceID),
			SubQuestionIdx: n.SubQuestionIdx,
			Claim:          n.Claim,
			Excerpt:        n.Excerpt,
			Confidence:     portprodcap.NoteConfidence(n.Confidence),
			CreatedAt:      n.CreatedAt,
		})
	}

	compiled, err := gatherer.Compile(gatherer.CompileInput{
		Bundle:      view,
		Sources:     srcRecords,
		Notes:       noteRecords,
		GeneratedAt: h.clock.Now().UTC(),
	}, format)
	if err != nil {
		return nil, err
	}
	return compiled.Bytes, nil
}

func (h *Handler) blobPresentInCloud(acctCtx context.Context, rawSHA string) bool {
	if h.blobs != nil {
		exists, err := h.blobs.Exists(acctCtx, rawSHA)
		return err == nil && exists
	}
	if h.blobMeta != nil {
		exists, err := h.blobMeta.Exists(acctCtx, rawSHA)
		return err == nil && exists
	}
	return false
}

func (h *Handler) trySignArtifactURL(acctCtx context.Context, accountID, storageTier, artifactSHA string) (ports.SignedURL, bool) {
	if !strings.EqualFold(strings.TrimSpace(storageTier), string(portprodcap.StorageTierCloud)) {
		return ports.SignedURL{}, false
	}
	rawSHA := normalizeBlobSHA(artifactSHA)
	if rawSHA == "" {
		return ports.SignedURL{}, false
	}
	if !h.blobPresentInCloud(acctCtx, rawSHA) {
		return ports.SignedURL{}, false
	}
	if h.downloadSigner != nil {
		signed, err := h.downloadSigner(acctCtx, accountID, rawSHA, h.downloadTTL)
		if err == nil && strings.TrimSpace(signed.URL) != "" {
			return signed, true
		}
		return ports.SignedURL{}, false
	}
	if signer, ok := h.blobs.(downloadURLSigner); ok && signer != nil {
		signed, err := signer.SignedDownloadURL(acctCtx, rawSHA, h.downloadTTL)
		if err == nil && strings.TrimSpace(signed.URL) != "" {
			return signed, true
		}
	}
	return ports.SignedURL{}, false
}

// refreshSignedExportFields clears any cached signed export URL from a replayed
// idempotency payload and freshly re-signs against current storage state so
// retries within the 24h idempotency window never serve expired 5-minute URLs.
func (h *Handler) refreshSignedExportFields(acctCtx context.Context, accountID string, detail *gen.ResearchBundleDetail) {
	if detail == nil {
		return
	}
	detail.ExportUrl = nil
	detail.ExportExpiresAt = nil

	storageTier := string(detail.StorageTier)
	artifactSHA := derefStr(detail.ArtifactBlobSha)
	if detail.Id != "" && h.bundles != nil {
		var row storeprodcap.ResearchBundle
		if err := h.inProdcapTx(acctCtx, func(txCtx context.Context) error {
			var getErr error
			row, getErr = h.bundles.Get(txCtx, detail.Id)
			return getErr
		}); err == nil && (row.AccountID == "" || row.AccountID == accountID) {
			storageTier = row.StorageTier
			artifactSHA = derefStr(row.ArtifactBlobSHA)
		}
	}
	if strings.TrimSpace(artifactSHA) == "" {
		return
	}
	if signed, ok := h.trySignArtifactURL(acctCtx, accountID, storageTier, artifactSHA); ok {
		u := signed.URL
		exp := signed.ExpiresAt.UTC()
		detail.ExportUrl = &u
		detail.ExportExpiresAt = &exp
	}
}

func (h *Handler) listBundleSources(acctCtx context.Context, bundleID string) ([]storeprodcap.GathererSource, error) {
	if h.sources == nil {
		return nil, nil
	}
	return h.sources.ListByBundle(acctCtx, bundleID)
}

func (h *Handler) listBundleNotes(acctCtx context.Context, bundleID string) ([]storeprodcap.GathererNote, error) {
	if h.notes == nil {
		return nil, nil
	}
	return h.notes.ListByBundle(acctCtx, bundleID)
}

func (h *Handler) toResearchBundle(acctCtx context.Context, row storeprodcap.ResearchBundle) gen.ResearchBundle {
	subQs := decodeSubQuestions(row.SubQuestions)
	contradictions := decodeContradictions(row.Contradictions)

	out := gen.ResearchBundle{
		Id:              row.ID,
		BotId:           row.BotID,
		ConversationId:  copyStrPtr(row.ConversationID),
		RunId:           copyStrPtr(row.RunID),
		Title:           row.Title,
		Query:           row.Query,
		Status:          gen.ResearchStatus(row.Status),
		SubQuestions:    subQs,
		Contradictions:  contradictions,
		ArtifactBlobSha: copyStrPtr(row.ArtifactBlobSHA),
		ArtifactFormat:  gen.ResearchArtifactFormat(row.ArtifactFormat),
		StorageTier:     gen.StorageTier(row.StorageTier),
		CreatedAt:       row.CreatedAt.UTC(),
		UpdatedAt:       row.UpdatedAt.UTC(),
	}
	if h.sources != nil {
		if items, err := h.sources.ListByBundle(acctCtx, row.ID); err == nil {
			cnt := len(items)
			out.SourceCount = &cnt
		}
	}
	if h.notes != nil {
		if items, err := h.notes.ListByBundle(acctCtx, row.ID); err == nil {
			cnt := len(items)
			out.NoteCount = &cnt
		}
	}
	return out
}

func (h *Handler) buildDetailFromRow(
	acctCtx context.Context,
	row storeprodcap.ResearchBundle,
	sources []storeprodcap.GathererSource,
	notes []storeprodcap.GathererNote,
) gen.ResearchBundleDetail {
	genSources := make([]gen.GathererSource, 0, len(sources))
	for _, s := range sources {
		genSources = append(genSources, gen.GathererSource{
			Id:              s.ID,
			BundleId:        s.BundleID,
			SourceKind:      gen.ResearchSourceKind(s.SourceKind),
			Uri:             s.URI,
			Title:           copyStrPtr(s.Title),
			SnapshotBlobSha: copyStrPtr(s.SnapshotBlobSHA),
			ContentHash:     copyStrPtr(s.ContentHash),
			Tainted:         s.Tainted,
			FetchedAt:       s.FetchedAt.UTC(),
		})
	}
	genNotes := make([]gen.GathererNote, 0, len(notes))
	for _, n := range notes {
		genNotes = append(genNotes, gen.GathererNote{
			Id:             n.ID,
			BundleId:       n.BundleID,
			SourceId:       copyStrPtr(n.SourceID),
			SubQuestionIdx: n.SubQuestionIdx,
			Claim:          n.Claim,
			Excerpt:        n.Excerpt,
			Confidence:     gen.ResearchNoteConfidence(n.Confidence),
			CreatedAt:      n.CreatedAt.UTC(),
		})
	}

	srcCount := len(genSources)
	noteCount := len(genNotes)
	detail := gen.ResearchBundleDetail{
		Id:              row.ID,
		BotId:           row.BotID,
		ConversationId:  copyStrPtr(row.ConversationID),
		RunId:           copyStrPtr(row.RunID),
		Title:           row.Title,
		Query:           row.Query,
		Status:          gen.ResearchStatus(row.Status),
		SubQuestions:    decodeSubQuestions(row.SubQuestions),
		Contradictions:  decodeContradictions(row.Contradictions),
		ArtifactBlobSha: copyStrPtr(row.ArtifactBlobSHA),
		ArtifactFormat:  gen.ResearchArtifactFormat(row.ArtifactFormat),
		StorageTier:     gen.StorageTier(row.StorageTier),
		SourceCount:     &srcCount,
		NoteCount:       &noteCount,
		Sources:         genSources,
		Notes:           genNotes,
		CreatedAt:       row.CreatedAt.UTC(),
		UpdatedAt:       row.UpdatedAt.UTC(),
	}

	if row.ArtifactBlobSHA != nil && strings.TrimSpace(*row.ArtifactBlobSHA) != "" {
		if signed, ok := h.trySignArtifactURL(acctCtx, row.AccountID, row.StorageTier, *row.ArtifactBlobSHA); ok {
			u := signed.URL
			exp := signed.ExpiresAt.UTC()
			detail.ExportUrl = &u
			detail.ExportExpiresAt = &exp
		}
	}
	return detail
}

func (h *Handler) buildDetailFromGathererView(acctCtx context.Context, view portprodcap.ResearchBundleView) gen.ResearchBundleDetail {
	var (
		row     storeprodcap.ResearchBundle
		sources []storeprodcap.GathererSource
		notes   []storeprodcap.GathererNote
	)
	if err := h.inProdcapTx(acctCtx, func(txCtx context.Context) error {
		var getErr error
		row, getErr = h.bundles.Get(txCtx, view.ID)
		if getErr != nil {
			return getErr
		}
		sources, _ = h.listBundleSources(txCtx, view.ID)
		notes, _ = h.listBundleNotes(txCtx, view.ID)
		return nil
	}); err == nil {
		return h.buildDetailFromRow(acctCtx, row, sources, notes)
	}
	contradictions := make([]gen.ResearchContradiction, 0, len(view.Contradictions))
	for _, c := range view.Contradictions {
		contradictions = append(contradictions, gen.ResearchContradiction{
			Topic:      c.Topic,
			ClaimA:     c.ClaimA,
			SourceA:    c.SourceA,
			ClaimB:     c.ClaimB,
			SourceB:    c.SourceB,
			Resolution: nonEmptyPtr(c.Resolution),
		})
	}
	subQs := view.SubQuestions
	if subQs == nil {
		subQs = []string{}
	}
	srcCount := view.SourceCount
	noteCount := view.NoteCount
	return gen.ResearchBundleDetail{
		Id:              view.ID,
		BotId:           view.BotID,
		ConversationId:  nonEmptyPtr(view.ConversationID),
		RunId:           nonEmptyPtr(view.RunID),
		Title:           view.Title,
		Query:           view.Query,
		Status:          gen.ResearchStatus(view.Status),
		SubQuestions:    subQs,
		Contradictions:  contradictions,
		ArtifactBlobSha: nonEmptyPtr(view.ArtifactBlobSHA),
		ArtifactFormat:  gen.ResearchArtifactFormat(view.ArtifactFormat),
		StorageTier:     gen.StorageTier(view.StorageTier),
		SourceCount:     &srcCount,
		NoteCount:       &noteCount,
		Sources:         []gen.GathererSource{},
		Notes:           []gen.GathererNote{},
		CreatedAt:       view.CreatedAt.UTC(),
		UpdatedAt:       view.UpdatedAt.UTC(),
	}
}

type normalizedCreate struct {
	BotID          string   `json:"bot_id"`
	Title          string   `json:"title"`
	Query          string   `json:"query"`
	ConversationID string   `json:"conversation_id,omitempty"`
	RunID          string   `json:"run_id,omitempty"`
	DeviceID       string   `json:"device_id,omitempty"`
	SubQuestions   []string `json:"sub_questions,omitempty"`
	ArtifactFormat string   `json:"artifact_format"`
	StorageTier    string   `json:"storage_tier"`
}

func normalizeCreateRequest(body gen.CreateResearchBundleRequest) (normalizedCreate, error) {
	botID := strings.TrimSpace(body.BotId)
	if !isValidULID(botID) {
		return normalizedCreate{}, errors.New("bot_id must be a valid 26-character ULID")
	}
	title := strings.TrimSpace(body.Title)
	if title == "" || len([]rune(title)) > maxTitleRunes {
		return normalizedCreate{}, fmt.Errorf("title is required and must be at most %d characters", maxTitleRunes)
	}
	query := strings.TrimSpace(body.Query)
	if query == "" || len([]rune(query)) > maxQueryRunes {
		return normalizedCreate{}, fmt.Errorf("query is required and must be at most %d characters", maxQueryRunes)
	}

	convID := strings.TrimSpace(derefStr(body.ConversationId))
	if convID != "" && !isValidULID(convID) {
		return normalizedCreate{}, errors.New("conversation_id must be a valid 26-character ULID")
	}
	runID := strings.TrimSpace(derefStr(body.RunId))
	if runID != "" && !isValidULID(runID) {
		return normalizedCreate{}, errors.New("run_id must be a valid 26-character ULID")
	}
	deviceID := strings.TrimSpace(derefStr(body.DeviceId))
	if deviceID != "" && !isValidULID(deviceID) {
		return normalizedCreate{}, errors.New("device_id must be a valid 26-character ULID")
	}

	var subQs []string
	if body.SubQuestions != nil {
		if len(*body.SubQuestions) > maxSubQuestions {
			return normalizedCreate{}, fmt.Errorf("sub_questions cannot exceed %d entries", maxSubQuestions)
		}
		for _, q := range *body.SubQuestions {
			trimmed := strings.TrimSpace(q)
			if trimmed == "" || len([]rune(trimmed)) > maxSubQuestionRunes {
				return normalizedCreate{}, fmt.Errorf("each sub_question must be 1..%d characters", maxSubQuestionRunes)
			}
			subQs = append(subQs, trimmed)
		}
	}

	format := portprodcap.ArtifactFormatMD
	if body.ArtifactFormat != nil && strings.TrimSpace(string(*body.ArtifactFormat)) != "" {
		format = portprodcap.ArtifactFormat(strings.TrimSpace(string(*body.ArtifactFormat)))
	}
	if !format.Valid() {
		return normalizedCreate{}, errors.New("artifact_format must be one of md, html, pdf")
	}

	tier := portprodcap.StorageTierCloud
	if body.StorageTier != nil && strings.TrimSpace(string(*body.StorageTier)) != "" {
		tier = portprodcap.StorageTier(strings.TrimSpace(string(*body.StorageTier)))
	}
	if !tier.ValidDefault() {
		return normalizedCreate{}, errors.New("storage_tier must be cloud or host")
	}

	return normalizedCreate{
		BotID:          botID,
		Title:          title,
		Query:          query,
		ConversationID: convID,
		RunID:          runID,
		DeviceID:       deviceID,
		SubQuestions:   subQs,
		ArtifactFormat: string(format),
		StorageTier:    string(tier),
	}, nil
}

func rowToBundleView(row storeprodcap.ResearchBundle, sourceCount, noteCount int) portprodcap.ResearchBundleView {
	var contradictions []portprodcap.Contradiction
	_ = json.Unmarshal([]byte(row.Contradictions), &contradictions)
	if contradictions == nil {
		contradictions = []portprodcap.Contradiction{}
	}
	return portprodcap.ResearchBundleView{
		ID:              row.ID,
		AccountID:       row.AccountID,
		BotID:           row.BotID,
		ConversationID:  derefStr(row.ConversationID),
		RunID:           derefStr(row.RunID),
		Title:           row.Title,
		Query:           row.Query,
		Status:          portprodcap.ResearchStatus(row.Status),
		SubQuestions:    decodeSubQuestions(row.SubQuestions),
		Contradictions:  contradictions,
		ArtifactBlobSHA: derefStr(row.ArtifactBlobSHA),
		ArtifactFormat:  portprodcap.ArtifactFormat(row.ArtifactFormat),
		StorageTier:     portprodcap.StorageTier(row.StorageTier),
		SourceCount:     sourceCount,
		NoteCount:       noteCount,
		CreatedAt:       row.CreatedAt.UTC(),
		UpdatedAt:       row.UpdatedAt.UTC(),
	}
}

func decodeSubQuestions(raw storeprodcap.JSONText) []string {
	var out []string
	if strings.TrimSpace(string(raw)) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		return []string{}
	}
	return out
}

func decodeContradictions(raw storeprodcap.JSONText) []gen.ResearchContradiction {
	var rawList []portprodcap.Contradiction
	if strings.TrimSpace(string(raw)) != "" {
		_ = json.Unmarshal([]byte(raw), &rawList)
	}
	out := make([]gen.ResearchContradiction, 0, len(rawList))
	for _, c := range rawList {
		out = append(out, gen.ResearchContradiction{
			Topic:      c.Topic,
			ClaimA:     c.ClaimA,
			SourceA:    c.SourceA,
			ClaimB:     c.ClaimB,
			SourceB:    c.SourceB,
			Resolution: nonEmptyPtr(c.Resolution),
		})
	}
	return out
}

func problemBody(ctx context.Context, status int, code, title, detail string) gen.Problem {
	p := gen.Problem{
		Type:   "about:blank",
		Title:  title,
		Status: status,
		Code:   code,
	}
	if strings.TrimSpace(detail) != "" {
		d := detail
		p.Detail = &d
	}
	if reqID := httpx.RequestIDFromContext(ctx); reqID != "" {
		p.TraceId = &reqID
	}
	return p
}

func createErrorResponse(ctx context.Context, status int, code, detail string) gen.CreateResearchBundleResponseObject {
	switch status {
	case http.StatusForbidden:
		return gen.CreateResearchBundle403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusForbidden, code, "Forbidden", detail),
			),
		}
	case http.StatusServiceUnavailable:
		return gen.CreateResearchBundle503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusServiceUnavailable, code, "Service unavailable", detail),
			),
		}
	default:
		return gen.CreateResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, code, "Internal error", detail),
			),
		}
	}
}

func cancelErrorResponse(ctx context.Context, status int, code, detail string) gen.CancelResearchBundleResponseObject {
	switch status {
	case http.StatusForbidden:
		return gen.CancelResearchBundle403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusForbidden, code, "Forbidden", detail),
			),
		}
	case http.StatusServiceUnavailable:
		return gen.CancelResearchBundle503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusServiceUnavailable, code, "Service unavailable", detail),
			),
		}
	default:
		return gen.CancelResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, code, "Internal error", detail),
			),
		}
	}
}

func buildNextLink(basePath, nextCursor string, limit int, filter map[string]string) string {
	vals := url.Values{}
	vals.Set("cursor", nextCursor)
	if limit > 0 {
		vals.Set("limit", strconv.Itoa(limit))
	}
	if v := filter["bot_id"]; v != "" {
		vals.Set("bot_id", v)
	}
	if v := filter["status"]; v != "" {
		vals.Set("status", v)
	}
	return fmt.Sprintf("<%s?%s>; rel=\"next\"", basePath, vals.Encode())
}

func isValidULID(s string) bool {
	if len(s) != ulidLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') {
			continue
		}
		return false
	}
	return true
}

func normalizeBlobSHA(raw string) string {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "sha256:"))
	if len(trimmed) != 64 {
		return ""
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	return trimmed
}

func nonEmptyPtr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v := s
	return &v
}

func copyStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (h *Handler) logInfo(ctx context.Context, accountID, botID, runID, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("service", ServiceName),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

func (h *Handler) logWarn(ctx context.Context, accountID, botID, runID, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelWarn, LogEvent,
		slog.String("service", ServiceName),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

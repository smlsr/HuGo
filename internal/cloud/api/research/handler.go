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
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/research/gatherer"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// LogEvent is the canonical structured log event name for CAP-RESEARCH-API.
	LogEvent = "cap.cap_research_api"

	// ServiceName identifies this API module in logs and telemetry.
	ServiceName = "hugo-cloud"

	defaultPageLimit      = 50
	maxPageLimit          = 200
	maxTitleRunes         = 256
	maxQueryRunes         = 4096
	maxSubQuestions       = 8
	maxSubQuestionRunes   = 512
	ulidLen               = 26
	defaultDownloadTTL    = 5 * time.Minute
	maxLedgerItemsPerRead = 500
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
	// Tx optionally wraps mutating database writes in a tenant-scoped transaction.
	Tx ports.Tx
	// Blobs optionally reads persisted compiled deliverables and signs Cloud export URLs.
	Blobs ports.Blobs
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

// Handler serves the five CAP-RESEARCH-API strict-server operations using
// generated api/gen types exclusively.
type Handler struct {
	bundles        BundleRepo
	sources        SourceRepo
	notes          NoteRepo
	tx             ports.Tx
	blobs          ports.Blobs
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
		tx:             cfg.Tx,
		blobs:          cfg.Blobs,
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
	page, err := h.bundles.List(acctCtx, ports.ListOpts{
		Limit:  limit,
		Cursor: cursor,
		Filter: filter,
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

	items := make([]gen.ResearchBundle, 0, len(page.Items))
	for _, row := range page.Items {
		summary := h.toResearchBundle(acctCtx, row)
		items = append(items, summary)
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
					problemBody(ctx, http.StatusConflict, httpx.CodeConflict, "Conflict", "idempotency_key_reuse: Idempotency-Key reused with different request payload"),
				),
			}, nil
		}
		if res.hit {
			var replayed gen.ResearchBundleDetail
			if uErr := json.Unmarshal(res.record.Body, &replayed); uErr == nil {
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
			deviceID = strings.TrimSpace(resolved)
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
		mode := gen.Local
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

		putFn := func(txCtx context.Context) error {
			return h.bundles.Put(txCtx, row)
		}
		if h.tx != nil {
			err = h.tx.InTx(acctCtx, putFn)
		} else {
			err = putFn(acctCtx)
		}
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

		dispatchMode := h.dispatchStartToCompanion(acctCtx, deviceID, row, subQuestions)
		h.publishBundleEvent(acctCtx, row, 0, 0)
		detail = h.buildDetailFromRow(acctCtx, row, nil, nil)
		detail.DispatchMode = &dispatchMode
	}

	h.storeIdempotency(acctCtx, principal.AccountID, principal.Subject, http.MethodPost, canonicalCreatePath, idemKey, payloadHash, http.StatusCreated, detail)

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
	row, err := h.bundles.Get(acctCtx, id)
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
	if row.AccountID != "" && row.AccountID != principal.AccountID {
		return gen.GetResearchBundle404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not found", "research bundle not found"),
			),
		}, nil
	}

	sources, err := h.listBundleSources(acctCtx, id)
	if err != nil {
		return gen.GetResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to load gatherer sources"),
			),
		}, nil
	}
	notes, err := h.listBundleNotes(acctCtx, id)
	if err != nil {
		return gen.GetResearchBundle500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemBody(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal error", "failed to load gatherer notes"),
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
	row, err := h.bundles.Get(acctCtx, id)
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
					problemBody(ctx, http.StatusConflict, httpx.CodeConflict, "Conflict", "idempotency_key_reuse: Idempotency-Key reused with different request payload"),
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

	now := h.clock.Now().UTC()
	row.Status = string(portprodcap.ResearchStatusFailed)
	row.UpdatedAt = now

	putFn := func(txCtx context.Context) error {
		return h.bundles.Put(txCtx, row)
	}
	if h.tx != nil {
		err = h.tx.InTx(acctCtx, putFn)
	} else {
		err = putFn(acctCtx)
	}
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
	h.dispatchCancelToCompanion(acctCtx, row)
	h.publishBundleEvent(acctCtx, row, 0, 0)

	summary := h.toResearchBundle(acctCtx, row)
	h.storeIdempotency(acctCtx, principal.AccountID, principal.Subject, http.MethodDelete, canonicalPath, idemKey, payloadHash, http.StatusOK, summary)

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
	row, err := h.bundles.Get(acctCtx, id)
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

	// Optional 302 redirect to short-lived pre-signed Cloud artifact download URL.
	if req.Params.Redirect != nil && *req.Params.Redirect &&
		row.ArtifactBlobSHA != nil && strings.TrimSpace(*row.ArtifactBlobSHA) != "" &&
		strings.EqualFold(row.ArtifactFormat, string(format)) {
		if signed, ok := h.trySignArtifactURL(acctCtx, principal.AccountID, *row.ArtifactBlobSHA); ok {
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
		return gen.Local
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
				return gen.Forwarded
			}
			if errors.Is(fwdErr, ports.ErrBotOffline) && h.commands != nil {
				if _, qErr := h.commands.Enqueue(acctCtx, deviceID, "research.bundle.start", payload); qErr == nil {
					return gen.Queued
				}
			}
		}
	}
	if h.commands != nil {
		if _, qErr := h.commands.Enqueue(acctCtx, deviceID, "research.bundle.start", payload); qErr == nil {
			return gen.Queued
		}
	}
	return gen.Local
}

func (h *Handler) dispatchCancelToCompanion(acctCtx context.Context, row storeprodcap.ResearchBundle) {
	if h.deviceResolver == nil {
		return
	}
	deviceID, err := h.deviceResolver.ResolveDevice(acctCtx, row.AccountID, row.BotID)
	if err != nil || strings.TrimSpace(deviceID) == "" {
		return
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
				return
			}
			if errors.Is(fwdErr, ports.ErrBotOffline) && h.commands != nil {
				_, _ = h.commands.Enqueue(acctCtx, deviceID, "research.bundle.cancel", payload)
				return
			}
		}
	}
	if h.commands != nil {
		_, _ = h.commands.Enqueue(acctCtx, deviceID, "research.bundle.cancel", payload)
	}
}

func (h *Handler) publishBundleEvent(acctCtx context.Context, row storeprodcap.ResearchBundle, sourceCount, noteCount int) {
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
	raw, err := json.Marshal(ev)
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

	sources, err := h.listBundleSources(acctCtx, row.ID)
	if err != nil {
		return nil, err
	}
	notes, err := h.listBundleNotes(acctCtx, row.ID)
	if err != nil {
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

func (h *Handler) trySignArtifactURL(acctCtx context.Context, accountID, artifactSHA string) (ports.SignedURL, bool) {
	rawSHA := normalizeBlobSHA(artifactSHA)
	if rawSHA == "" {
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
		if signed, ok := h.trySignArtifactURL(acctCtx, row.AccountID, *row.ArtifactBlobSHA); ok {
			u := signed.URL
			exp := signed.ExpiresAt.UTC()
			detail.ExportUrl = &u
			detail.ExportExpiresAt = &exp
		}
	}
	return detail
}

func (h *Handler) buildDetailFromGathererView(acctCtx context.Context, view portprodcap.ResearchBundleView) gen.ResearchBundleDetail {
	if row, err := h.bundles.Get(acctCtx, view.ID); err == nil {
		sources, _ := h.listBundleSources(acctCtx, view.ID)
		notes, _ := h.listBundleNotes(acctCtx, view.ID)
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

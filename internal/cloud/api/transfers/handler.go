// Package transfers implements the 5 CR-018 host <-> companion task transfer
// HTTP endpoints (`api/openapi/paths/transfers.yaml`) over generated OpenAPI
// strict-server types with Casbin authorization, refusal auditing, tenant
// isolation (404 across tenants), and RFC 9457 Problem Details.
package transfers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	xferstore "github.com/hugo-ai/hugo/internal/store/transfers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/transfer"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for CAP-TASK-TRANSFER-ATTACH-02.
	LogEvent = "cap.cap_task_transfer_attach_02"

	objRun              = "run"
	actRead             = "read"
	actTransfer         = "transfer"
	maxIdempotencyCache = 2048
)

// Config configures the cloud/local transfers HTTP handler.
type Config struct {
	Service   *transfer.Service
	Enforcer  *enforcer.Enforcer
	Auditor   enforcer.AuditRecorder
	Clock     ports.Clock
	Telemetry *telemetry.Providers
	Logger    *slog.Logger
	// SkipEnforcer is set only by WireHugod after localapi.Authorize already enforced Casbin.
	SkipEnforcer bool
}

// Handler implements the 5 strict-server OpenAPI transfer operations.
type Handler struct {
	svc          *transfer.Service
	enforcer     *enforcer.Enforcer
	auditor      enforcer.AuditRecorder
	clock        ports.Clock
	telemetry    *telemetry.Providers
	logger       *slog.Logger
	skipEnforcer bool
	unavailable  string

	idemMu sync.Mutex
	idem   map[string]any
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Service == nil {
		return nil, fmt.Errorf("%w: transfer service is required", ports.ErrInvalidInput)
	}
	l := cfg.Logger
	if l == nil {
		l = slog.Default()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &Handler{
		svc:          cfg.Service,
		enforcer:     cfg.Enforcer,
		auditor:      cfg.Auditor,
		clock:        clk,
		telemetry:    cfg.Telemetry,
		logger:       l,
		skipEnforcer: cfg.SkipEnforcer,
		idem:         make(map[string]any),
	}, nil
}

func newUnavailableHandler(reason string, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	if strings.TrimSpace(reason) == "" {
		reason = "transfer service unavailable"
	}
	return &Handler{unavailable: reason, logger: logger, clock: ports.RealClock{}}
}

type authResult struct {
	ctx       context.Context
	accountID string
	actor     transfer.Actor
}

func (h *Handler) now() time.Time {
	if h.clock != nil {
		return h.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (h *Handler) authorize(ctx context.Context, op, act string) (authResult, int, gen.Problem) {
	if h.unavailable != "" {
		return authResult{}, http.StatusServiceUnavailable, newProblem(ctx, http.StatusServiceUnavailable, "service_unavailable", h.unavailable, "")
	}

	if h.skipEnforcer {
		acct, err := ports.RequireAccount(ctx)
		if err != nil {
			return authResult{}, http.StatusUnauthorized, newProblem(ctx, http.StatusUnauthorized, "unauthorized", "authentication required", "")
		}
		actor := transfer.Actor{Kind: xferstore.ActorUser, ID: "local"}
		if p, ok := enforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(p.Subject) != "" {
			actor = principalToActor(p)
		}
		return authResult{ctx: ctx, accountID: acct, actor: actor}, 0, gen.Problem{}
	}

	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.Subject) == "" {
		return authResult{}, http.StatusUnauthorized, newProblem(ctx, http.StatusUnauthorized, "unauthorized", "authentication required", "")
	}
	acctID := strings.TrimSpace(principal.AccountID)
	if acctID == "" {
		if fromCtx, err := ports.RequireAccount(ctx); err == nil {
			acctID = fromCtx
		}
	}
	if acctID == "" {
		return authResult{}, http.StatusUnauthorized, newProblem(ctx, http.StatusUnauthorized, "unauthorized", "tenant account missing", "")
	}
	acctCtx := ports.WithAccount(ctx, acctID)

	if h.enforcer == nil {
		return authResult{}, http.StatusServiceUnavailable, newProblem(ctx, http.StatusServiceUnavailable, "service_unavailable", "authorization enforcer unavailable", "")
	}

	domain := principal.Domain()
	if domain == "" {
		domain = acctID
	}
	allowed, err := h.enforcer.Enforce(acctCtx, principal.Subject, domain, objRun, act)
	if err != nil {
		return authResult{}, http.StatusInternalServerError, newProblem(ctx, http.StatusInternalServerError, "internal_error", "authorization check failed", "")
	}
	if !allowed {
		if h.auditor != nil {
			_ = h.auditor.RecordAuthzRefusal(acctCtx, enforcer.RefusalAuditEvent{
				At:        h.now(),
				AccountID: acctID,
				Actor:     principal.Subject,
				Obj:       objRun,
				Act:       act,
				Operation: op,
				Target:    objRun,
				Outcome:   "deny",
				Reason:    "policy_denied",
				Status:    http.StatusForbidden,
			})
		}
		return authResult{}, http.StatusForbidden, newProblem(ctx, http.StatusForbidden, "forbidden", "permission denied", "")
	}

	return authResult{
		ctx:       acctCtx,
		accountID: acctID,
		actor:     principalToActor(principal),
	}, 0, gen.Problem{}
}

func principalToActor(p enforcer.Principal) transfer.Actor {
	sub := strings.TrimSpace(p.Subject)
	switch {
	case strings.HasPrefix(sub, "bot:"):
		return transfer.Actor{Kind: xferstore.ActorBot, ID: strings.TrimPrefix(sub, "bot:")}
	case strings.HasPrefix(sub, "system:"):
		return transfer.Actor{Kind: xferstore.ActorSystem, ID: strings.TrimPrefix(sub, "system:")}
	case strings.HasPrefix(sub, "user:"):
		return transfer.Actor{Kind: xferstore.ActorUser, ID: strings.TrimPrefix(sub, "user:")}
	default:
		if sub == "" {
			sub = "unknown"
		}
		return transfer.Actor{Kind: xferstore.ActorUser, ID: sub}
	}
}

func newProblem(ctx context.Context, status int, code, detail, pointer string) gen.Problem {
	title := http.StatusText(status)
	if title == "" {
		title = "Error"
	}
	p := gen.Problem{
		Type:   "https://hugo.localtest.me/problems/" + code,
		Title:  title,
		Status: status,
		Code:   code,
	}
	if strings.TrimSpace(detail) != "" {
		d := detail
		p.Detail = &d
	}
	if strings.TrimSpace(pointer) != "" {
		ptr := pointer
		p.Pointer = &ptr
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		tid := sc.TraceID().String()
		p.TraceId = &tid
	}
	return p
}

func badReq(p gen.Problem) gen.BadRequestApplicationProblemPlusJSONResponse {
	return gen.BadRequestApplicationProblemPlusJSONResponse(p)
}
func unauth(p gen.Problem) gen.UnauthorizedApplicationProblemPlusJSONResponse {
	return gen.UnauthorizedApplicationProblemPlusJSONResponse(p)
}
func forbid(p gen.Problem) gen.ForbiddenApplicationProblemPlusJSONResponse {
	return gen.ForbiddenApplicationProblemPlusJSONResponse(p)
}
func notFound(p gen.Problem) gen.NotFoundApplicationProblemPlusJSONResponse {
	return gen.NotFoundApplicationProblemPlusJSONResponse(p)
}
func conflict(p gen.Problem) gen.ConflictApplicationProblemPlusJSONResponse {
	return gen.ConflictApplicationProblemPlusJSONResponse(p)
}
func validation(p gen.Problem) gen.ValidationApplicationProblemPlusJSONResponse {
	return gen.ValidationApplicationProblemPlusJSONResponse(p)
}
func internalErr(p gen.Problem) gen.InternalApplicationProblemPlusJSONResponse {
	return gen.InternalApplicationProblemPlusJSONResponse(p)
}
func unavail(p gen.Problem) gen.UnavailableApplicationProblemPlusJSONResponse {
	return gen.UnavailableApplicationProblemPlusJSONResponse(p)
}

func versionHeader() *string {
	v := buildinfo.FullVersion()
	return &v
}

func rateRemainingHeader() *int {
	r := 100
	return &r
}

func mapServiceError(ctx context.Context, err error) (int, gen.Problem) {
	var ve *transfer.ValidationError
	if errors.As(err, &ve) {
		return http.StatusUnprocessableEntity, newProblem(ctx, http.StatusUnprocessableEntity, "validation_error", ve.Message, ve.Pointer)
	}
	switch {
	case errors.Is(err, transfer.ErrBundleTooLarge):
		return http.StatusUnprocessableEntity, newProblem(ctx, http.StatusUnprocessableEntity, transfer.FailureCodeBundleTooLarge, err.Error(), "/bundle")
	case errors.Is(err, transfer.ErrTargetOffline):
		return http.StatusConflict, newProblem(ctx, http.StatusConflict, transfer.FailureCodeTargetOffline, err.Error(), "")
	case errors.Is(err, transfer.ErrOpenApproval):
		return http.StatusConflict, newProblem(ctx, http.StatusConflict, transfer.FailureCodeOpenApproval, err.Error(), "")
	case errors.Is(err, xferstore.ErrTransferInFlight):
		return http.StatusConflict, newProblem(ctx, http.StatusConflict, "transfer_in_flight", err.Error(), "")
	case errors.Is(err, xferstore.ErrCannotCancel):
		return http.StatusConflict, newProblem(ctx, http.StatusConflict, "cannot_cancel_transfer", err.Error(), "")
	case errors.Is(err, ports.ErrNotFound):
		return http.StatusNotFound, newProblem(ctx, http.StatusNotFound, "not_found", "resource not found", "")
	case errors.Is(err, ports.ErrConflict):
		return http.StatusConflict, newProblem(ctx, http.StatusConflict, "conflict", err.Error(), "")
	case errors.Is(err, ports.ErrInvalidInput):
		return http.StatusUnprocessableEntity, newProblem(ctx, http.StatusUnprocessableEntity, "validation_error", err.Error(), "")
	case errors.Is(err, ports.ErrMissingAccount):
		return http.StatusUnauthorized, newProblem(ctx, http.StatusUnauthorized, "unauthorized", "authentication required", "")
	default:
		return http.StatusInternalServerError, newProblem(ctx, http.StatusInternalServerError, "internal_error", "internal server error", "")
	}
}

func toGenRunTransfer(t xferstore.RunTransfer) gen.RunTransfer {
	acct := t.AccountID
	botID := t.BotID
	srcDev := t.SourceDeviceID
	dstDev := t.TargetDeviceID
	fromFence := t.FromFence
	attCount := t.AttachmentCount
	bytesTotal := t.BytesTotal
	bytesMoved := t.BytesMoved
	reqKind := gen.RunTransferRequestedByKind(t.RequestedByKind)
	reqID := t.RequestedByID
	created := t.CreatedAt.UTC()
	updated := t.UpdatedAt.UTC()
	return gen.RunTransfer{
		Id:                t.ID,
		AccountId:         &acct,
		BotId:             &botID,
		RunId:             t.RunID,
		BatchId:           t.BatchID,
		SourceDeviceId:    &srcDev,
		TargetDeviceId:    &dstDev,
		Mode:              gen.RunTransferMode(t.Mode),
		Status:            gen.RunTransferStatus(t.Status),
		FromFence:         &fromFence,
		ToFence:           t.ToFence,
		SnapshotSha256:    t.SnapshotSHA256,
		ManifestSha256:    t.ManifestSHA256,
		PromptPackSha:     t.PromptPackSHA,
		KvSnapshotVersion: t.KVSnapshotVersion,
		AttachmentCount:   &attCount,
		BytesTotal:        &bytesTotal,
		BytesMoved:        &bytesMoved,
		FailureCode:       t.FailureCode,
		Reason:            t.Reason,
		RequestedByKind:   &reqKind,
		RequestedById:     &reqID,
		CreatedAt:         &created,
		UpdatedAt:         &updated,
		CompletedAt:       t.CompletedAt,
	}
}

func (h *Handler) idemGet(key string) (any, bool) {
	if key == "" {
		return nil, false
	}
	h.idemMu.Lock()
	defer h.idemMu.Unlock()
	v, ok := h.idem[key]
	return v, ok
}

func (h *Handler) idemPut(key string, val any) {
	if key == "" {
		return
	}
	h.idemMu.Lock()
	defer h.idemMu.Unlock()
	if len(h.idem) >= maxIdempotencyCache {
		h.idem = make(map[string]any)
	}
	h.idem[key] = val
}

func idemScopeKey(accountID, op string, key *gen.IdempotencyKey) string {
	if key == nil || strings.TrimSpace(*key) == "" {
		return ""
	}
	return accountID + "|" + op + "|" + strings.TrimSpace(*key)
}

func boolVal(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func strVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// --- 5 OpenAPI StrictServerInterface methods ---

func (h *Handler) CreateRunTransfer(ctx context.Context, req gen.CreateRunTransferRequestObject) (gen.CreateRunTransferResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "createRunTransfer", actTransfer)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.CreateRunTransfer401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.CreateRunTransfer403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.CreateRunTransfer503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.CreateRunTransfer500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}
	if req.Body == nil {
		return gen.CreateRunTransfer400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: badReq(newProblem(auth.ctx, http.StatusBadRequest, "invalid_request", "request body required", "")),
		}, nil
	}

	ikey := idemScopeKey(auth.accountID, "createRunTransfer:"+req.RunId, req.Params.IdempotencyKey)
	if cached, ok := h.idemGet(ikey); ok {
		if resp, ok := cached.(gen.CreateRunTransferResponseObject); ok {
			return resp, nil
		}
	}

	tx, err := h.svc.CreateRunTransfer(auth.ctx, req.RunId, transfer.CreateTransferInput{
		TargetPlacement:  string(req.Body.TargetPlacement),
		TargetDeviceID:   strVal(req.Body.TargetDeviceId),
		Mode:             string(req.Body.Mode),
		Reason:           strVal(req.Body.Reason),
		IncludeWorkspace: boolVal(req.Body.IncludeWorkspace, true),
		IncludeKV:        boolVal(req.Body.IncludeKv, true),
		PinPlacement:     boolVal(req.Body.PinPlacement, false),
	}, auth.actor)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		switch sc {
		case http.StatusNotFound:
			return gen.CreateRunTransfer404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		case http.StatusConflict:
			return gen.CreateRunTransfer409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict(p)}, nil
		case http.StatusUnprocessableEntity:
			return gen.CreateRunTransfer422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: validation(p)}, nil
		default:
			return gen.CreateRunTransfer500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
		}
	}

	resp := gen.CreateRunTransfer202JSONResponse{
		Body: toGenRunTransfer(tx),
		Headers: gen.CreateRunTransfer202ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}
	h.idemPut(ikey, resp)
	return resp, nil
}

func (h *Handler) ListRunTransfers(ctx context.Context, req gen.ListRunTransfersRequestObject) (gen.ListRunTransfersResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "listRunTransfers", actRead)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.ListRunTransfers401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.ListRunTransfers403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.ListRunTransfers503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.ListRunTransfers500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}

	cursor := ""
	if req.Params.Cursor != nil {
		cursor = *req.Params.Cursor
	}
	limit := 0
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}

	page, err := h.svc.ListForRun(auth.ctx, req.RunId, cursor, limit)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		switch sc {
		case http.StatusNotFound:
			return gen.ListRunTransfers404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return gen.ListRunTransfers400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badReq(p)}, nil
		default:
			return gen.ListRunTransfers500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
		}
	}

	items := make([]gen.RunTransfer, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, toGenRunTransfer(row))
	}
	nc := page.NextCursor
	return gen.ListRunTransfers200JSONResponse{
		Body: gen.RunTransferList{
			Items:      items,
			NextCursor: &nc,
		},
		Headers: gen.ListRunTransfers200ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}, nil
}

func (h *Handler) TransferBotTasks(ctx context.Context, req gen.TransferBotTasksRequestObject) (gen.TransferBotTasksResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "transferBotTasks", actTransfer)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.TransferBotTasks401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.TransferBotTasks403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.TransferBotTasks503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.TransferBotTasks500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}
	if req.Body == nil {
		return gen.TransferBotTasks400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: badReq(newProblem(auth.ctx, http.StatusBadRequest, "invalid_request", "request body required", "")),
		}, nil
	}

	ikey := idemScopeKey(auth.accountID, "transferBotTasks:"+req.BotId, req.Params.IdempotencyKey)
	if cached, ok := h.idemGet(ikey); ok {
		if resp, ok := cached.(gen.TransferBotTasksResponseObject); ok {
			return resp, nil
		}
	}

	batch, err := h.svc.TransferBotTasks(auth.ctx, req.BotId, transfer.BatchTransferInput{
		TargetPlacement: string(req.Body.TargetPlacement),
		TargetDeviceID:  strVal(req.Body.TargetDeviceId),
		Mode:            string(req.Body.Mode),
		Reason:          strVal(req.Body.Reason),
		PinPlacement:    boolVal(req.Body.PinPlacement, false),
	}, auth.actor)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		switch sc {
		case http.StatusNotFound:
			return gen.TransferBotTasks404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		case http.StatusConflict:
			return gen.TransferBotTasks409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict(p)}, nil
		case http.StatusUnprocessableEntity:
			return gen.TransferBotTasks422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: validation(p)}, nil
		default:
			return gen.TransferBotTasks500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
		}
	}

	items := make([]gen.RunTransfer, 0, len(batch.Items))
	for _, row := range batch.Items {
		items = append(items, toGenRunTransfer(row))
	}
	botID := batch.BotID
	resp := gen.TransferBotTasks202JSONResponse{
		Body: gen.RunTransferBatch{
			BatchId: batch.BatchID,
			BotId:   &botID,
			Items:   items,
		},
		Headers: gen.TransferBotTasks202ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}
	h.idemPut(ikey, resp)
	return resp, nil
}

func (h *Handler) GetRunTransfer(ctx context.Context, req gen.GetRunTransferRequestObject) (gen.GetRunTransferResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "getRunTransfer", actRead)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.GetRunTransfer401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.GetRunTransfer403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.GetRunTransfer503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.GetRunTransfer500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}

	tx, err := h.svc.Get(auth.ctx, req.TransferId)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		if sc == http.StatusNotFound {
			return gen.GetRunTransfer404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		}
		return gen.GetRunTransfer500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
	}

	return gen.GetRunTransfer200JSONResponse{
		Body: toGenRunTransfer(tx),
		Headers: gen.GetRunTransfer200ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}, nil
}

func (h *Handler) CancelRunTransfer(ctx context.Context, req gen.CancelRunTransferRequestObject) (gen.CancelRunTransferResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "cancelRunTransfer", actTransfer)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.CancelRunTransfer401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.CancelRunTransfer403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.CancelRunTransfer503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.CancelRunTransfer500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}

	ikey := idemScopeKey(auth.accountID, "cancelRunTransfer:"+req.TransferId, req.Params.IdempotencyKey)
	if cached, ok := h.idemGet(ikey); ok {
		if resp, ok := cached.(gen.CancelRunTransferResponseObject); ok {
			return resp, nil
		}
	}

	tx, err := h.svc.CancelTransfer(auth.ctx, req.TransferId, auth.actor)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		switch sc {
		case http.StatusNotFound:
			return gen.CancelRunTransfer404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		case http.StatusConflict:
			return gen.CancelRunTransfer409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict(p)}, nil
		case http.StatusUnprocessableEntity:
			return gen.CancelRunTransfer422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: validation(p)}, nil
		default:
			return gen.CancelRunTransfer500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
		}
	}

	resp := gen.CancelRunTransfer200JSONResponse{
		Body: toGenRunTransfer(tx),
		Headers: gen.CancelRunTransfer200ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}
	h.idemPut(ikey, resp)
	return resp, nil
}

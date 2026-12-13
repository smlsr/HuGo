// Package attachments implements the 10 CR-018 task attachments and routine
// output HTTP endpoints (`api/openapi/paths/attachments.yaml`) over generated
// OpenAPI strict-server types with Casbin authorization, refusal auditing,
// tenant isolation (404 across tenants), and safe forced-download headers.
package attachments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	attpkg "github.com/hugo-ai/hugo/internal/attachments"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	attstore "github.com/hugo-ai/hugo/internal/store/attachments"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for CAP-TASK-TRANSFER-ATTACH-01.
	LogEvent = "cap.cap_task_transfer_attach_01"

	objAttachment = "attachment"
	objRoutine    = "routine"
	actRead       = "read"
	actWrite      = "write"

	maxFallbackIdempotencyEntries = 4096
)

// Config configures the cloud/local attachments HTTP handler.
type Config struct {
	Service         *attpkg.Service
	Enforcer        *enforcer.Enforcer
	Auditor         enforcer.AuditRecorder
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	Clock           ports.Clock
	Telemetry       *telemetry.Providers
	Logger          *slog.Logger
	// SkipEnforcer is set only by WireHugod after localapi.Authorize already enforced Casbin.
	SkipEnforcer bool
}

// Handler implements the 10 strict-server OpenAPI attachment operations.
type Handler struct {
	svc          *attpkg.Service
	enforcer     *enforcer.Enforcer
	auditor      enforcer.AuditRecorder
	idempotency  *httpx.IdempotencyMiddleware
	clock        ports.Clock
	telemetry    *telemetry.Providers
	logger       *slog.Logger
	skipEnforcer bool
	unavailable  string
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Service == nil {
		return nil, fmt.Errorf("%w: attachments service is required", ports.ErrInvalidInput)
	}
	l := cfg.Logger
	if l == nil {
		l = slog.Default()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = newBoundedIdempotencyRepo(maxFallbackIdempotencyEntries, clk)
	}
	return &Handler{
		svc:      cfg.Service,
		enforcer: cfg.Enforcer,
		auditor:  cfg.Auditor,
		idempotency: httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  idemRepo,
			Clock: clk,
		}),
		clock:        clk,
		telemetry:    cfg.Telemetry,
		logger:       l,
		skipEnforcer: cfg.SkipEnforcer,
	}, nil
}

type boundedIdempotencyKey struct {
	accountID string
	id        string
}

type boundedIdempotencyRepo struct {
	mu      sync.Mutex
	maxSize int
	clock   ports.Clock
	entries map[boundedIdempotencyKey]httpx.IdempotencyRecord
	order   []boundedIdempotencyKey
}

func newBoundedIdempotencyRepo(maxSize int, clk ports.Clock) *boundedIdempotencyRepo {
	if maxSize <= 0 {
		maxSize = maxFallbackIdempotencyEntries
	}
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &boundedIdempotencyRepo{
		maxSize: maxSize,
		clock:   clk,
		entries: make(map[boundedIdempotencyKey]httpx.IdempotencyRecord),
	}
}

func (r *boundedIdempotencyRepo) now() time.Time {
	if r.clock != nil {
		return r.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (r *boundedIdempotencyRepo) pruneExpiredLocked(now time.Time) {
	if len(r.order) == 0 {
		return
	}
	kept := r.order[:0]
	for _, k := range r.order {
		rec, ok := r.entries[k]
		if !ok {
			continue
		}
		if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
			delete(r.entries, k)
			continue
		}
		kept = append(kept, k)
	}
	r.order = kept
}

func (r *boundedIdempotencyRepo) removeKeyOrderLocked(target boundedIdempotencyKey) {
	for i, k := range r.order {
		if k == target {
			r.order = append(r.order[:i], r.order[i+1:]...)
			return
		}
	}
}

func (r *boundedIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	k := boundedIdempotencyKey{accountID: acctID, id: id}
	now := r.now()

	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.entries[k]
	if !ok {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
		delete(r.entries, k)
		r.removeKeyOrderLocked(k)
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.CloneIdempotencyRecord(rec), nil
}

func (r *boundedIdempotencyRepo) Put(ctx context.Context, item httpx.IdempotencyRecord) error {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	rec := httpx.CloneIdempotencyRecord(item)
	rec.AccountID = acctID
	k := boundedIdempotencyKey{accountID: acctID, id: rec.ID}
	now := r.now()

	r.mu.Lock()
	defer r.mu.Unlock()

	r.pruneExpiredLocked(now)
	if _, exists := r.entries[k]; exists {
		r.entries[k] = rec
		r.removeKeyOrderLocked(k)
		r.order = append(r.order, k)
		return nil
	}
	for len(r.entries) >= r.maxSize && len(r.order) > 0 {
		oldest := r.order[0]
		r.order = r.order[1:]
		delete(r.entries, oldest)
	}
	r.entries[k] = rec
	r.order = append(r.order, k)
	return nil
}

func (r *boundedIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	k := boundedIdempotencyKey{accountID: acctID, id: id}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.entries[k]; !ok {
		return ports.ErrNotFound
	}
	delete(r.entries, k)
	r.removeKeyOrderLocked(k)
	return nil
}

func (r *boundedIdempotencyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	now := r.now()

	r.mu.Lock()
	defer r.mu.Unlock()

	r.pruneExpiredLocked(now)
	items := make([]httpx.IdempotencyRecord, 0)
	for _, k := range r.order {
		if k.accountID != acctID {
			continue
		}
		if rec, ok := r.entries[k]; ok {
			items = append(items, httpx.CloneIdempotencyRecord(rec))
			if opts.Limit > 0 && len(items) >= opts.Limit {
				break
			}
		}
	}
	return ports.Page[httpx.IdempotencyRecord]{Items: items}, nil
}

func newUnavailableHandler(reason string, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	if strings.TrimSpace(reason) == "" {
		reason = "attachments service unavailable"
	}
	return &Handler{unavailable: reason, logger: logger, clock: ports.RealClock{}}
}

type authResult struct {
	ctx       context.Context
	accountID string
	actor     attpkg.Actor
}

type preAuthorizedKey struct{}

type preAuthorized struct {
	op   string
	act  string
	auth authResult
}

func (h *Handler) now() time.Time {
	if h.clock != nil {
		return h.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (h *Handler) authorize(ctx context.Context, op, act string) (authResult, int, gen.Problem) {
	return h.authorizeObj(ctx, op, objAttachment, act)
}

func (h *Handler) authorizeObj(ctx context.Context, op, obj, act string) (authResult, int, gen.Problem) {
	if pre, ok := ctx.Value(preAuthorizedKey{}).(preAuthorized); ok && pre.op == op && pre.act == act {
		return pre.auth, 0, gen.Problem{}
	}
	if h.unavailable != "" {
		return authResult{}, http.StatusServiceUnavailable, newProblem(ctx, http.StatusServiceUnavailable, "service_unavailable", h.unavailable, "")
	}

	if h.skipEnforcer {
		acct, err := ports.RequireAccount(ctx)
		if err != nil {
			return authResult{}, http.StatusUnauthorized, newProblem(ctx, http.StatusUnauthorized, "unauthorized", "authentication required", "")
		}
		actor := attpkg.Actor{Kind: "user", ID: "local"}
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
		domain = enforcer.DomainForAccount(acctID)
	}
	allowed, err := h.enforcer.Enforce(acctCtx, principal.Subject, domain, obj, act)
	if err != nil {
		return authResult{}, http.StatusInternalServerError, newProblem(ctx, http.StatusInternalServerError, "internal_error", "authorization check failed", "")
	}
	if !allowed {
		if h.auditor != nil {
			_ = h.auditor.RecordAuthzRefusal(acctCtx, enforcer.RefusalAuditEvent{
				At:        h.now(),
				AccountID: acctID,
				Actor:     principal.Subject,
				Obj:       obj,
				Act:       act,
				Operation: op,
				Target:    obj,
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

func principalToActor(p enforcer.Principal) attpkg.Actor {
	sub := strings.TrimSpace(p.Subject)
	switch {
	case strings.HasPrefix(sub, "bot:"):
		return attpkg.Actor{Kind: "bot", ID: strings.TrimPrefix(sub, "bot:")}
	case strings.HasPrefix(sub, "system:"):
		return attpkg.Actor{Kind: "system", ID: strings.TrimPrefix(sub, "system:")}
	case strings.HasPrefix(sub, "user:"):
		return attpkg.Actor{Kind: "user", ID: strings.TrimPrefix(sub, "user:")}
	default:
		if sub == "" {
			sub = "unknown"
		}
		return attpkg.Actor{Kind: "user", ID: sub}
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
	var ve *attpkg.ValidationError
	if errors.As(err, &ve) {
		return http.StatusUnprocessableEntity, newProblem(ctx, http.StatusUnprocessableEntity, "validation_error", ve.Message, ve.Pointer)
	}
	switch {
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

func toGenAttachment(a attstore.TaskAttachment) gen.Attachment {
	acct := a.AccountID
	created := a.CreatedAt.UTC()
	kind := gen.AttachmentCreatedByKind(a.CreatedByKind)
	createdBy := a.CreatedByID
	standing := a.Standing
	tainted := a.Tainted
	return gen.Attachment{
		Id:             a.ID,
		AccountId:      &acct,
		BotId:          a.BotID,
		RunId:          a.RunID,
		ConversationId: a.ConversationID,
		AssignmentId:   a.AssignmentID,
		RoutineId:      a.RoutineID,
		RoutineFireId:  a.RoutineFireID,
		BoardPostId:    a.BoardPostID,
		DmMessageId:    a.DMMessageID,
		TransferId:     a.TransferID,
		Direction:      gen.AttachmentDirection(a.Direction),
		Role:           gen.AttachmentRole(a.Role),
		Source:         gen.AttachmentSource(a.Source),
		Filename:       a.Filename,
		MimeType:       a.MimeType,
		SizeBytes:      a.SizeBytes,
		Sha256:         a.BlobSHA256,
		Label:          a.Label,
		Standing:       &standing,
		Tainted:        &tainted,
		CreatedByKind:  &kind,
		CreatedById:    &createdBy,
		CreatedAt:      &created,
		DeletedAt:      a.DeletedAt,
	}
}

func toGenAttachmentList(page attstore.ListPage) gen.AttachmentList {
	items := make([]gen.Attachment, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, toGenAttachment(row))
	}
	var nextCursor *string
	if page.NextCursor != "" {
		nc := page.NextCursor
		nextCursor = &nc
	}
	return gen.AttachmentList{
		Items:      items,
		NextCursor: nextCursor,
	}
}

// --- 10 OpenAPI StrictServerInterface methods ---

func (h *Handler) ListAttachments(ctx context.Context, req gen.ListAttachmentsRequestObject) (gen.ListAttachmentsResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "listAttachments", actRead)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.ListAttachments401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.ListAttachments403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.ListAttachments503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.ListAttachments500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}

	var f attstore.ListFilter
	if req.Params.BotId != nil {
		f.BotID = *req.Params.BotId
	}
	if req.Params.RunId != nil {
		f.RunID = *req.Params.RunId
	}
	if req.Params.RoutineId != nil {
		f.RoutineID = *req.Params.RoutineId
	}
	if req.Params.RoutineFireId != nil {
		f.RoutineFireID = *req.Params.RoutineFireId
	}
	if req.Params.AssignmentId != nil {
		f.AssignmentID = *req.Params.AssignmentId
	}
	if req.Params.BoardId != nil {
		f.BoardPostID = *req.Params.BoardId
	}
	if req.Params.DmId != nil {
		f.DMMessageID = *req.Params.DmId
	}
	if req.Params.Direction != nil {
		f.Direction = string(*req.Params.Direction)
	}
	if req.Params.Role != nil {
		f.Role = string(*req.Params.Role)
	}
	if req.Params.Source != nil {
		f.Source = string(*req.Params.Source)
	}
	f.Since = req.Params.Since
	if req.Params.Cursor != nil {
		f.Cursor = *req.Params.Cursor
	}
	if req.Params.Limit != nil {
		f.Limit = *req.Params.Limit
	}

	page, err := h.svc.List(auth.ctx, f)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		if sc == http.StatusBadRequest || sc == http.StatusUnprocessableEntity {
			return gen.ListAttachments400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badReq(p)}, nil
		}
		return gen.ListAttachments500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
	}
	return gen.ListAttachments200JSONResponse{
		Body: toGenAttachmentList(page),
		Headers: gen.ListAttachments200ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}, nil
}

func (h *Handler) GetAttachment(ctx context.Context, req gen.GetAttachmentRequestObject) (gen.GetAttachmentResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "getAttachment", actRead)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.GetAttachment401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.GetAttachment403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.GetAttachment503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.GetAttachment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}

	att, err := h.svc.Get(auth.ctx, req.AttachmentId)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		if sc == http.StatusNotFound {
			return gen.GetAttachment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		}
		return gen.GetAttachment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
	}
	return gen.GetAttachment200JSONResponse{
		Body: toGenAttachment(att),
		Headers: gen.GetAttachment200ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}, nil
}

func (h *Handler) DeleteAttachment(ctx context.Context, req gen.DeleteAttachmentRequestObject) (gen.DeleteAttachmentResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "deleteAttachment", actWrite)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.DeleteAttachment401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.DeleteAttachment403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.DeleteAttachment503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.DeleteAttachment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}

	if err := h.svc.Delete(auth.ctx, req.AttachmentId); err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		switch sc {
		case http.StatusNotFound:
			return gen.DeleteAttachment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		case http.StatusConflict:
			return gen.DeleteAttachment409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict(p)}, nil
		case http.StatusUnprocessableEntity:
			return gen.DeleteAttachment422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: validation(p)}, nil
		default:
			return gen.DeleteAttachment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
		}
	}
	return gen.DeleteAttachment204Response{
		Headers: gen.DeleteAttachment204ResponseHeaders{XHugoVersion: versionHeader()},
	}, nil
}

// safeDownload200Response enforces X-Content-Type-Options: nosniff alongside the
// generated application/octet-stream + Content-Disposition: attachment response.
type safeDownload200Response struct {
	inner gen.DownloadAttachment200ApplicationoctetStreamResponse
}

func (r safeDownload200Response) VisitDownloadAttachmentResponse(w http.ResponseWriter) error {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	return r.inner.VisitDownloadAttachmentResponse(w)
}

func (h *Handler) DownloadAttachment(ctx context.Context, req gen.DownloadAttachmentRequestObject) (gen.DownloadAttachmentResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "downloadAttachment", actRead)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.DownloadAttachment401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.DownloadAttachment403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.DownloadAttachment503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.DownloadAttachment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}

	dl, err := h.svc.Download(auth.ctx, req.AttachmentId)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		if sc == http.StatusNotFound {
			return gen.DownloadAttachment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		}
		return gen.DownloadAttachment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
	}
	if dl.RedirectURL != "" {
		loc := dl.RedirectURL
		return gen.DownloadAttachment302Response{
			Headers: gen.DownloadAttachment302ResponseHeaders{Location: &loc},
		}, nil
	}
	disp := dl.ContentDisposition
	var body io.Reader = dl.Body
	return safeDownload200Response{
		inner: gen.DownloadAttachment200ApplicationoctetStreamResponse{
			Body:          body,
			ContentLength: dl.ContentLength,
			Headers: gen.DownloadAttachment200ResponseHeaders{
				ContentDisposition:  &disp,
				XHugoVersion:        versionHeader(),
				XRateLimitRemaining: rateRemainingHeader(),
			},
		},
	}, nil
}

func (h *Handler) ListRunAttachments(ctx context.Context, req gen.ListRunAttachmentsRequestObject) (gen.ListRunAttachmentsResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "listRunAttachments", actRead)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.ListRunAttachments401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.ListRunAttachments403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.ListRunAttachments503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.ListRunAttachments500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}

	dir := ""
	if req.Params.Direction != nil {
		dir = string(*req.Params.Direction)
	}
	cursor := ""
	if req.Params.Cursor != nil {
		cursor = *req.Params.Cursor
	}
	limit := 0
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}

	page, err := h.svc.ListRunAttachments(auth.ctx, req.RunId, dir, cursor, limit)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		switch sc {
		case http.StatusNotFound:
			return gen.ListRunAttachments404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return gen.ListRunAttachments400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badReq(p)}, nil
		default:
			return gen.ListRunAttachments500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
		}
	}
	return gen.ListRunAttachments200JSONResponse{
		Body: toGenAttachmentList(page),
		Headers: gen.ListRunAttachments200ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}, nil
}

func toLinkInput(body *gen.AddAttachmentRequest) attpkg.LinkInput {
	role := ""
	if body.Role != nil {
		role = string(*body.Role)
	}
	return attpkg.LinkInput{
		SHA256:    body.Sha256,
		Filename:  body.Filename,
		MimeType:  body.MimeType,
		SizeBytes: body.SizeBytes,
		Role:      role,
		Label:     body.Label,
	}
}

func (h *Handler) AddRunAttachment(ctx context.Context, req gen.AddRunAttachmentRequestObject) (gen.AddRunAttachmentResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "addRunAttachment", actWrite)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.AddRunAttachment401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.AddRunAttachment403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.AddRunAttachment503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.AddRunAttachment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}
	if req.Body == nil {
		return gen.AddRunAttachment400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: badReq(newProblem(auth.ctx, http.StatusBadRequest, "invalid_request", "request body required", "")),
		}, nil
	}

	att, err := h.svc.AddRunAttachment(auth.ctx, req.RunId, toLinkInput(req.Body), auth.actor)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		switch sc {
		case http.StatusNotFound:
			return gen.AddRunAttachment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		case http.StatusConflict:
			return gen.AddRunAttachment409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict(p)}, nil
		case http.StatusUnprocessableEntity:
			return gen.AddRunAttachment422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: validation(p)}, nil
		default:
			return gen.AddRunAttachment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
		}
	}
	return gen.AddRunAttachment201JSONResponse{
		Body: toGenAttachment(att),
		Headers: gen.AddRunAttachment201ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}, nil
}

func (h *Handler) AddConversationAttachment(ctx context.Context, req gen.AddConversationAttachmentRequestObject) (gen.AddConversationAttachmentResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "addConversationAttachment", actWrite)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.AddConversationAttachment401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.AddConversationAttachment403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.AddConversationAttachment503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.AddConversationAttachment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}
	if req.Body == nil {
		return gen.AddConversationAttachment400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: badReq(newProblem(auth.ctx, http.StatusBadRequest, "invalid_request", "request body required", "")),
		}, nil
	}

	att, err := h.svc.AddConversationAttachment(auth.ctx, req.ConversationId, toLinkInput(req.Body), auth.actor)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		switch sc {
		case http.StatusNotFound:
			return gen.AddConversationAttachment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		case http.StatusConflict:
			return gen.AddConversationAttachment409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict(p)}, nil
		case http.StatusUnprocessableEntity:
			return gen.AddConversationAttachment422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: validation(p)}, nil
		default:
			return gen.AddConversationAttachment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
		}
	}
	return gen.AddConversationAttachment201JSONResponse{
		Body: toGenAttachment(att),
		Headers: gen.AddConversationAttachment201ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}, nil
}

func (h *Handler) ListRoutineAttachments(ctx context.Context, req gen.ListRoutineAttachmentsRequestObject) (gen.ListRoutineAttachmentsResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "listRoutineAttachments", actRead)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.ListRoutineAttachments401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.ListRoutineAttachments403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.ListRoutineAttachments503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.ListRoutineAttachments500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}

	dir := ""
	if req.Params.Direction != nil {
		dir = string(*req.Params.Direction)
	}
	cursor := ""
	if req.Params.Cursor != nil {
		cursor = *req.Params.Cursor
	}
	limit := 0
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}

	page, err := h.svc.ListRoutineAttachments(auth.ctx, req.RoutineId, dir, cursor, limit)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		switch sc {
		case http.StatusNotFound:
			return gen.ListRoutineAttachments404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return gen.ListRoutineAttachments400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: badReq(p)}, nil
		default:
			return gen.ListRoutineAttachments500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
		}
	}
	return gen.ListRoutineAttachments200JSONResponse{
		Body: toGenAttachmentList(page),
		Headers: gen.ListRoutineAttachments200ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}, nil
}

func (h *Handler) PutRoutineAttachments(ctx context.Context, req gen.PutRoutineAttachmentsRequestObject) (gen.PutRoutineAttachmentsResponseObject, error) {
	auth, code, prob := h.authorize(ctx, "putRoutineAttachments", actWrite)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.PutRoutineAttachments401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.PutRoutineAttachments403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.PutRoutineAttachments503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.PutRoutineAttachments500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}
	if req.Body == nil {
		return gen.PutRoutineAttachments400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: badReq(newProblem(auth.ctx, http.StatusBadRequest, "invalid_request", "request body required", "")),
		}, nil
	}

	inputs := make([]attpkg.LinkInput, 0, len(req.Body.Items))
	for i := range req.Body.Items {
		item := req.Body.Items[i]
		inputs = append(inputs, toLinkInput(&item))
	}
	saved, err := h.svc.PutRoutineAttachments(auth.ctx, req.RoutineId, inputs, auth.actor)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		switch sc {
		case http.StatusNotFound:
			return gen.PutRoutineAttachments404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		case http.StatusConflict:
			return gen.PutRoutineAttachments409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: conflict(p)}, nil
		case http.StatusUnprocessableEntity:
			return gen.PutRoutineAttachments422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: validation(p)}, nil
		default:
			return gen.PutRoutineAttachments500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
		}
	}
	return gen.PutRoutineAttachments200JSONResponse{
		Body: toGenAttachmentList(attstore.ListPage{Items: saved}),
		Headers: gen.PutRoutineAttachments200ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}, nil
}

func (h *Handler) GetRoutineRunOutput(ctx context.Context, req gen.GetRoutineRunOutputRequestObject) (gen.GetRoutineRunOutputResponseObject, error) {
	auth, code, prob := h.authorizeObj(ctx, "getRoutineRunOutput", objRoutine, actRead)
	if code != 0 {
		switch code {
		case http.StatusUnauthorized:
			return gen.GetRoutineRunOutput401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: unauth(prob)}, nil
		case http.StatusForbidden:
			return gen.GetRoutineRunOutput403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbid(prob)}, nil
		case http.StatusServiceUnavailable:
			return gen.GetRoutineRunOutput503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: unavail(prob)}, nil
		default:
			return gen.GetRoutineRunOutput500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(prob)}, nil
		}
	}

	out, err := h.svc.GetRoutineRunOutput(auth.ctx, req.RoutineId, req.FireId)
	if err != nil {
		sc, p := mapServiceError(auth.ctx, err)
		if sc == http.StatusNotFound {
			return gen.GetRoutineRunOutput404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: notFound(p)}, nil
		}
		return gen.GetRoutineRunOutput500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: internalErr(p)}, nil
	}

	genTargets := make([]gen.DeliveryTarget, 0, len(out.DeliveredTo))
	for _, t := range out.DeliveredTo {
		dt := gen.DeliveryTarget{Kind: gen.DeliveryTargetKind(t.Kind)}
		if t.ID != "" {
			id := t.ID
			dt.Id = &id
		}
		genTargets = append(genTargets, dt)
	}
	genAtts := make([]gen.Attachment, 0, len(out.Attachments))
	for _, a := range out.Attachments {
		genAtts = append(genAtts, toGenAttachment(a))
	}

	return gen.GetRoutineRunOutput200JSONResponse{
		Body: gen.RoutineRunOutput{
			RoutineId:       out.RoutineID,
			FireId:          out.FireID,
			RunId:           out.RunID,
			Sentinel:        gen.ReplySentinel(out.Sentinel),
			Summary:         out.Summary,
			OutputMessageId: out.OutputMessageID,
			DeliveredTo:     &genTargets,
			Attachments:     &genAtts,
			CompletedAt:     out.CompletedAt,
		},
		Headers: gen.GetRoutineRunOutput200ResponseHeaders{
			XHugoVersion:        versionHeader(),
			XRateLimitRemaining: rateRemainingHeader(),
		},
	}, nil
}

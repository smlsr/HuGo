package cards

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.opentelemetry.io/otel/trace"
)

const (
	// RouteListApprovals matches GET /api/v1/approvals in api/openapi/paths/approvals.yaml.
	RouteListApprovals = "/api/v1/approvals"
	// RouteGetApproval matches GET /api/v1/approvals/{approvalId} in api/openapi/paths/approvals.yaml.
	RouteGetApproval = "/api/v1/approvals/{approvalId}"
	// RouteAnswerApproval matches POST /api/v1/approvals/{approvalId}/answer in api/openapi/paths/approvals.yaml.
	RouteAnswerApproval = "/api/v1/approvals/{approvalId}/answer"
)

// Authorizer optionally enforces Casbin authorization rules (`x-authz: {obj, act}`)
// without any hardcoded role checks in code.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// LocalAPIOption configures LocalAPI.
type LocalAPIOption func(*LocalAPI)

// WithLocalAuthorizer attaches an optional Casbin Authorizer to LocalAPI.
func WithLocalAuthorizer(authz Authorizer) LocalAPIOption {
	return func(api *LocalAPI) { api.authorizer = authz }
}

// WithLocalIdempotency attaches httpx.IdempotencyMiddleware for POST /api/v1/approvals/{approvalId}/answer.
func WithLocalIdempotency(mw *httpx.IdempotencyMiddleware) LocalAPIOption {
	return func(api *LocalAPI) { api.idempotency = mw }
}

// WithLocalLogger attaches a structured logger to LocalAPI.
func WithLocalLogger(logger *slog.Logger) LocalAPIOption {
	return func(api *LocalAPI) { api.logger = logger }
}

// LocalAPI serves local listApprovals, getApproval, and answerApproval
// operations using generated OpenAPI types from api/gen.
type LocalAPI struct {
	svc         *Service
	authorizer  Authorizer
	idempotency *httpx.IdempotencyMiddleware
	logger      *slog.Logger
}

// NewLocalAPI constructs a LocalAPI backed by svc.
func NewLocalAPI(svc *Service, opts ...LocalAPIOption) (*LocalAPI, error) {
	if svc == nil {
		return nil, errors.New("cards: approval service is required")
	}
	api := &LocalAPI{
		svc:    svc,
		logger: svc.logger,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(api)
		}
	}
	return api, nil
}

// ListApprovals handles the generated OpenAPI listApprovals operation
// (GET /api/v1/approvals).
func (a *LocalAPI) ListApprovals(ctx context.Context, request gen.ListApprovalsRequestObject) (gen.ListApprovalsResponseObject, error) {
	return a.listApprovalsWithFilter(ctx, request.Params, nil)
}

func (a *LocalAPI) listApprovalsWithFilter(ctx context.Context, params gen.ListApprovalsParams, filter map[string]string) (gen.ListApprovalsResponseObject, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.ListApprovals401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}, nil
	}
	if denied := a.checkAuthz(ctx, accountID, "approval", "read"); denied != nil {
		return gen.ListApprovals403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: *denied,
		}, nil
	}

	cursor := ""
	if params.Cursor != nil && *params.Cursor != "" {
		if err := httpx.ValidateCursor(*params.Cursor); err != nil {
			return gen.ListApprovals400ApplicationProblemPlusJSONResponse{
				BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
					problemResponse(ctx, http.StatusBadRequest, httpx.CodeInvalidCursor, "Bad Request", "invalid cursor"),
				),
			}, nil
		}
		cursor = *params.Cursor
	}

	limit := httpx.DefaultLimit
	if params.Limit != nil {
		if *params.Limit < 1 {
			return gen.ListApprovals400ApplicationProblemPlusJSONResponse{
				BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
					problemResponse(ctx, http.StatusBadRequest, httpx.CodeInvalidLimit, "Bad Request", "limit must be positive"),
				),
			}, nil
		}
		limit = httpx.NormalizeLimit(*params.Limit)
	}

	page, err := a.svc.List(ctx, ports.ListOpts{
		Cursor: cursor,
		Limit:  limit,
		Filter: filter,
	})
	if err != nil {
		return mapListError(ctx, err), nil
	}

	items := make([]gen.Approval, 0, len(page.Items))
	for _, card := range page.Items {
		items = append(items, toGenApproval(card.Approval))
	}
	var nextCursor *string
	if page.NextCursor != "" {
		nc := page.NextCursor
		nextCursor = &nc
	}

	return gen.ListApprovals200JSONResponse{
		Body: struct {
			Items      []gen.Approval `json:"items"`
			NextCursor *string        `json:"next_cursor,omitempty"`
		}{
			Items:      items,
			NextCursor: nextCursor,
		},
		Headers: gen.ListApprovals200ResponseHeaders{
			XHugoVersion: stringPtr(buildinfo.FullVersion()),
		},
	}, nil
}

// GetApproval handles the generated OpenAPI getApproval operation
// (GET /api/v1/approvals/{approvalId}).
func (a *LocalAPI) GetApproval(ctx context.Context, request gen.GetApprovalRequestObject) (gen.GetApprovalResponseObject, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.GetApproval401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}, nil
	}
	if denied := a.checkAuthz(ctx, accountID, "approval", "read"); denied != nil {
		return gen.GetApproval403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: *denied,
		}, nil
	}

	id := strings.TrimSpace(request.ApprovalId)
	if id == "" {
		return gen.GetApproval400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "Bad Request", "approvalId is required"),
			),
		}, nil
	}

	card, err := a.svc.Get(ctx, id)
	if err != nil {
		return mapGetError(ctx, err), nil
	}

	return gen.GetApproval200JSONResponse{
		Body: toGenApproval(card.Approval),
		Headers: gen.GetApproval200ResponseHeaders{
			XHugoVersion: stringPtr(buildinfo.FullVersion()),
		},
	}, nil
}

// AnswerApproval handles the generated OpenAPI answerApproval operation
// (POST /api/v1/approvals/{approvalId}/answer).
func (a *LocalAPI) AnswerApproval(ctx context.Context, request gen.AnswerApprovalRequestObject) (gen.AnswerApprovalResponseObject, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.AnswerApproval401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}, nil
	}
	if denied := a.checkAuthz(ctx, accountID, "approval", "answer"); denied != nil {
		return gen.AnswerApproval403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: *denied,
		}, nil
	}

	id := strings.TrimSpace(request.ApprovalId)
	if id == "" {
		return gen.AnswerApproval400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "Bad Request", "approvalId is required"),
			),
		}, nil
	}

	input, validationErr := parseAnswerBody(ctx, request.Body, request.Params)
	if validationErr != nil {
		return gen.AnswerApproval422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				problemResponseWithPointer(
					ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Unprocessable Entity", validationErr.Error(), "/answer",
				),
			),
		}, nil
	}

	res, err := a.svc.AnswerCard(ctx, id, input)
	if err != nil {
		return mapAnswerError(ctx, err), nil
	}

	return gen.AnswerApproval200JSONResponse{
		Body: toGenApproval(res.Approval),
		Headers: gen.AnswerApproval200ResponseHeaders{
			XHugoVersion: stringPtr(buildinfo.FullVersion()),
		},
	}, nil
}

// Mount registers the three OpenAPI approval routes on r.
func (a *LocalAPI) Mount(r chi.Router) {
	r.Use(httpx.VersionHeaders)
	r.Get(RouteListApprovals, a.handleListHTTP)
	r.Get(RouteGetApproval, a.handleGetHTTP)

	var answerHandler http.Handler = http.HandlerFunc(a.handleAnswerHTTP)
	if a.idempotency != nil {
		answerHandler = a.idempotency.Middleware(answerHandler)
	}
	answerHandler = httpx.BodyLimit(httpx.DefaultMaxBodyBytes)(answerHandler)
	r.Method(http.MethodPost, RouteAnswerApproval, answerHandler)
}

func stringPtr(s string) *string { return &s }

// Handler returns a standalone Chi router serving the local approvals API.
func (a *LocalAPI) Handler() http.Handler {
	r := chi.NewRouter()
	a.Mount(r)
	return r
}

func (a *LocalAPI) handleListHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	var params gen.ListApprovalsParams
	if pageParams.Cursor != "" {
		c := pageParams.Cursor
		params.Cursor = &c
	}
	l := pageParams.Limit
	params.Limit = &l

	filter := make(map[string]string)
	q := r.URL.Query()
	for _, key := range []string{"status", "kind", "run_id"} {
		if val := strings.TrimSpace(q.Get(key)); val != "" {
			filter[key] = val
		}
	}
	if len(filter) == 0 {
		filter = nil
	}

	resp, err := a.listApprovalsWithFilter(ctx, params, filter)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if okResp, ok := resp.(gen.ListApprovals200JSONResponse); ok && okResp.Body.NextCursor != nil {
		httpx.WriteNextLink(w, r, *okResp.Body.NextCursor)
	}
	if err := resp.VisitListApprovalsResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

func (a *LocalAPI) handleGetHTTP(w http.ResponseWriter, r *http.Request) {
	req := gen.GetApprovalRequestObject{
		ApprovalId: chi.URLParam(r, "approvalId"),
	}
	resp, err := a.GetApproval(r.Context(), req)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitGetApprovalResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

func (a *LocalAPI) handleAnswerHTTP(w http.ResponseWriter, r *http.Request) {
	var body gen.AnswerApprovalJSONRequestBody
	if r.Body != nil {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				resp := gen.AnswerApproval400ApplicationProblemPlusJSONResponse{
					BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
						problemResponse(r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, "Bad Request", "invalid JSON request body"),
					),
				}
				_ = resp.VisitAnswerApprovalResponse(w)
				return
			}
		}
	}

	var params gen.AnswerApprovalParams
	if key := strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey)); key != "" {
		params.IdempotencyKey = &key
	}

	req := gen.AnswerApprovalRequestObject{
		ApprovalId: chi.URLParam(r, "approvalId"),
		Params:     params,
		Body:       &body,
	}
	resp, err := a.AnswerApproval(r.Context(), req)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitAnswerApprovalResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

func (a *LocalAPI) checkAuthz(ctx context.Context, accountID, obj, act string) *gen.ForbiddenApplicationProblemPlusJSONResponse {
	if a.authorizer == nil {
		return nil
	}
	sub := callerSubject(ctx)
	allowed, err := a.authorizer.Enforce(ctx, sub, accountID, obj, act)
	if err != nil || !allowed {
		p := gen.ForbiddenApplicationProblemPlusJSONResponse(
			problemResponse(ctx, http.StatusForbidden, httpx.CodeForbidden, "Forbidden", "insufficient permission"),
		)
		return &p
	}
	return nil
}

func callerSubject(ctx context.Context) string {
	if caller, ok := app.CallerFromContext(ctx); ok && strings.TrimSpace(caller.Actor) != "" {
		return strings.TrimSpace(caller.Actor)
	}
	return "person"
}

func parseAnswerBody(ctx context.Context, body *gen.AnswerApprovalJSONRequestBody, params gen.AnswerApprovalParams) (AnswerInput, error) {
	if body == nil || len(*body) == 0 {
		return AnswerInput{}, errors.New("answer is required")
	}
	m := map[string]any(*body)

	rawAnswer := firstNonEmpty(stringField(m, "answer"), stringField(m, "kind"))
	if rawAnswer == "" {
		return AnswerInput{}, errors.New("answer is required")
	}
	kind := ports.ApprovalAnswerKind(strings.ToLower(strings.TrimSpace(rawAnswer)))
	if !isValidAnswerKind(kind) {
		return AnswerInput{}, errors.New("answer must be one of allow_once, allow_conversation, allow_always, deny")
	}

	bodyActor := stringField(m, "answered_by")
	answeredBy := bodyActor
	untrusted := boolField(m, "untrusted")
	if caller, ok := app.CallerFromContext(ctx); ok && strings.TrimSpace(caller.Actor) != "" {
		ctxActor := strings.TrimSpace(caller.Actor)
		// Authenticated caller identity takes precedence so an untrusted actor
		// cannot spoof a human answered_by in the JSON payload.
		answeredBy = ctxActor
		if bodyActor != "" && isUntrustedActor(bodyActor) {
			untrusted = true
		}
	}

	input := AnswerInput{
		Kind:       kind,
		AnsweredBy: answeredBy,
		Note:       stringField(m, "note"),
		Source:     stringField(m, "source"),
		Untrusted:  untrusted,
		Tainted:    boolField(m, "tainted"),
	}
	if params.IdempotencyKey != nil {
		input.IdempotencyKey = strings.TrimSpace(*params.IdempotencyKey)
	}
	return input, nil
}

func stringField(m map[string]any, key string) string {
	val, ok := m[key]
	if !ok || val == nil {
		return ""
	}
	if s, ok := val.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func boolField(m map[string]any, key string) bool {
	val, ok := m[key]
	if !ok || val == nil {
		return false
	}
	b, ok := val.(bool)
	return ok && b
}

func toGenApproval(row approvals.Approval) gen.Approval {
	id := row.ID
	runID := row.RunID
	toolCallID := row.ToolCallID
	kind := row.Kind
	summary := row.Summary
	status := row.Status
	createdAt := row.CreatedAt.UTC()

	var detail any
	if len(row.Detail) > 0 {
		var parsed any
		if err := json.Unmarshal(row.Detail, &parsed); err == nil {
			detail = parsed
		}
	}

	var answerPtr *string
	if row.Answer != nil {
		v := *row.Answer
		answerPtr = &v
	}
	var answeredByPtr *string
	if row.AnsweredBy != nil {
		v := *row.AnsweredBy
		answeredByPtr = &v
	}
	var answeredAtPtr *time.Time
	if row.AnsweredAt != nil {
		v := row.AnsweredAt.UTC()
		answeredAtPtr = &v
	}

	return gen.Approval{
		Id:         &id,
		RunId:      &runID,
		ToolCallId: &toolCallID,
		Kind:       &kind,
		Summary:    &summary,
		Detail:     detail,
		Status:     &status,
		Answer:     answerPtr,
		AnsweredBy: answeredByPtr,
		AnsweredAt: answeredAtPtr,
		CreatedAt:  &createdAt,
	}
}

func mapListError(ctx context.Context, err error) gen.ListApprovalsResponseObject {
	switch {
	case errors.Is(err, ports.ErrMissingAccount):
		return gen.ListApprovals401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}
	case errors.Is(err, ErrForbidden):
		return gen.ListApprovals403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusForbidden, httpx.CodeForbidden, "Forbidden", "insufficient permission"),
			),
		}
	case errors.Is(err, ports.ErrInvalidInput):
		return gen.ListApprovals400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "Bad Request", err.Error()),
			),
		}
	default:
		return gen.ListApprovals500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "internal error"),
			),
		}
	}
}

func mapGetError(ctx context.Context, err error) gen.GetApprovalResponseObject {
	switch {
	case errors.Is(err, ports.ErrMissingAccount):
		return gen.GetApproval401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}
	case errors.Is(err, ErrForbidden):
		return gen.GetApproval403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusForbidden, httpx.CodeForbidden, "Forbidden", "insufficient permission"),
			),
		}
	case errors.Is(err, ports.ErrNotFound), errors.Is(err, ports.ErrApprovalNotFound):
		return gen.GetApproval404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not Found", "approval not found"),
			),
		}
	case errors.Is(err, ports.ErrInvalidInput):
		return gen.GetApproval400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "Bad Request", err.Error()),
			),
		}
	default:
		return gen.GetApproval500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "internal error"),
			),
		}
	}
}

func mapAnswerError(ctx context.Context, err error) gen.AnswerApprovalResponseObject {
	switch {
	case errors.Is(err, ErrAlreadyAnswered), errors.Is(err, ports.ErrApprovalAlreadyAnswered):
		return gen.AnswerApproval409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusConflict, CodeAlreadyAnswered, "Conflict", "approval card has already been answered"),
			),
		}
	case errors.Is(err, ErrExpired):
		return gen.AnswerApproval409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusConflict, CodeApprovalExpired, "Conflict", "approval card has expired"),
			),
		}
	case errors.Is(err, ErrUntrustedAnswer):
		return gen.AnswerApproval403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusForbidden, CodeUntrustedAnswer, "Forbidden", "untrusted input cannot answer an approval card"),
			),
		}
	case errors.Is(err, ports.ErrMissingAccount):
		return gen.AnswerApproval401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required"),
			),
		}
	case errors.Is(err, ErrForbidden):
		return gen.AnswerApproval403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusForbidden, httpx.CodeForbidden, "Forbidden", "insufficient permission"),
			),
		}
	case errors.Is(err, ports.ErrNotFound), errors.Is(err, ports.ErrApprovalNotFound):
		return gen.AnswerApproval404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not Found", "approval not found"),
			),
		}
	case errors.Is(err, ports.ErrInvalidInput):
		return gen.AnswerApproval422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Unprocessable Entity", err.Error()),
			),
		}
	case errors.Is(err, audit.ErrAuditUnavailable):
		return gen.AnswerApproval503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "Service Unavailable", audit.ErrCodeAuditUnavailable),
			),
		}
	case errors.Is(err, ports.ErrConflict):
		return gen.AnswerApproval409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusConflict, httpx.CodeConflict, "Conflict", err.Error()),
			),
		}
	default:
		return gen.AnswerApproval500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(
				problemResponse(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "internal error"),
			),
		}
	}
}

func problemResponse(ctx context.Context, status int, code, title, detail string) gen.Problem {
	return problemResponseWithPointer(ctx, status, code, title, detail, "")
}

func problemResponseWithPointer(ctx context.Context, status int, code, title, detail, pointer string) gen.Problem {
	p := gen.Problem{
		Type:   httpx.DefaultProblemType,
		Title:  title,
		Status: status,
		Code:   code,
	}
	if detail != "" {
		d := detail
		p.Detail = &d
	}
	if pointer != "" {
		ptr := pointer
		p.Pointer = &ptr
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		tid := sc.TraceID().String()
		p.TraceId = &tid
	}
	return p
}

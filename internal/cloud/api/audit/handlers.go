// Package audit implements the HUGO Cloud API and local hugod handlers for
// hash-chained audit trail queries and exports (`listAuditEvents`,
// `exportAuditEvents`, ticket API-AUDIT).
package audit

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for API-AUDIT.
	LogEvent = "api.api_audit"

	// AuthzObj is the Casbin object resource class for audit operations.
	AuthzObj = "audit"

	// AuthzActRead is the Casbin action verb for reading/exporting audit logs.
	AuthzActRead = "read"

	cacheControlNoStore = "no-store"

	exportFilenameCSV    = `attachment; filename="audit-events.csv"`
	exportFilenameJSON   = `attachment; filename="audit-events.json"`
	exportFilenameNDJSON = `attachment; filename="audit-events.ndjson"`
)

var (
	ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

	csvHeader = []string{
		"id",
		"at",
		"actor",
		"bot_id",
		"run_id",
		"action",
		"kind",
		"target",
		"rule_id",
		"outcome",
		"hash_prev",
		"hash",
	}
)

// ChainVerifier verifies the cryptographic hash chain of an account's audit
// trail. Satisfied by *approvals.AuditChain and test fakes.
type ChainVerifier interface {
	Verify(ctx context.Context, accountID string) error
}

// BotTenantLookup optionally resolves the owning tenant account_id of a bot
// ULID so cross-tenant bot_id filters fail closed with 404 not_found.
type BotTenantLookup func(ctx context.Context, botID string) (accountID string, exists bool, err error)

// Config configures the audit API Handler.
type Config struct {
	// Repo reads tenant-scoped audit events (required).
	Repo ports.AuditEventRepo[approvals.AuditEvent]

	// Chain optionally verifies hash-chain integrity during JSON exports.
	Chain ChainVerifier

	// Enforcer optionally enforces Casbin ("audit", "read") directly in the
	// handler when SkipHandlerEnforce is false.
	Enforcer *enforcer.Enforcer

	// SkipHandlerEnforce avoids redundant Casbin evaluations when
	// enforcer.Middleware is already active on the HTTP router.
	SkipHandlerEnforce bool

	// Auditor optionally records 403/404 authorization refusals.
	Auditor enforcer.AuditRecorder

	// BotTenantLookup optionally checks whether a requested bot_id filter
	// belongs to another tenant account, failing closed with 404 not_found.
	BotTenantLookup BotTenantLookup

	// Clock provides timestamps for export metadata (defaults to RealClock).
	Clock ports.Clock

	// Logger receives structured `api.api_audit` events without secrets,
	// tokens, passwords, message content, or emails on auth refusal.
	Logger *slog.Logger
}

// Handler implements the strict-server operations `ListAuditEvents` and
// `ExportAuditEvents` over a tenant-scoped AuditEventRepo.
type Handler struct {
	repo               ports.AuditEventRepo[approvals.AuditEvent]
	chain              ChainVerifier
	enforcer           *enforcer.Enforcer
	skipHandlerEnforce bool
	auditor            enforcer.AuditRecorder
	botTenantLookup    BotTenantLookup
	clock              ports.Clock
	logger             *slog.Logger
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Repo == nil {
		return nil, errors.New("audit: handler requires a non-nil AuditEventRepo")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Handler{
		repo:               cfg.Repo,
		chain:              cfg.Chain,
		enforcer:           cfg.Enforcer,
		skipHandlerEnforce: cfg.SkipHandlerEnforce,
		auditor:            cfg.Auditor,
		botTenantLookup:    cfg.BotTenantLookup,
		clock:              clk,
		logger:             logger,
	}, nil
}

type requestMeta struct {
	accept string
	url    *url.URL
}

type requestMetaContextKey struct{}

func withRequestMeta(ctx context.Context, meta requestMeta) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestMetaContextKey{}, meta)
}

func requestMetaFromContext(ctx context.Context) requestMeta {
	if ctx == nil {
		return requestMeta{}
	}
	if m, ok := ctx.Value(requestMetaContextKey{}).(requestMeta); ok {
		return m
	}
	return requestMeta{}
}

type auditQuery struct {
	cursor string
	limit  int
	filter map[string]string
	botID  string
	runID  string
}

type rawFilterParams struct {
	Cursor       *gen.Cursor
	Limit        *gen.Limit
	Actor        *string
	BotId        *string
	RunId        *string
	Action       *string
	Kind         *string
	Target       *string
	RuleId       *string
	Outcome      *string
	Since        *string
	Until        *string
	Q            *string
	ResourceType *string
	Order        *string
}

func parseAuditQuery(raw rawFilterParams) (auditQuery, *httpx.Problem) {
	q := auditQuery{
		limit:  httpx.DefaultLimit,
		filter: make(map[string]string),
	}

	if raw.Cursor != nil {
		cur := strings.TrimSpace(*raw.Cursor)
		if cur != "" {
			if err := httpx.ValidateCursor(cur); err != nil {
				p := validationProblem("/query/cursor", "cursor must be a valid opaque base64url pagination token")
				return auditQuery{}, &p
			}
			q.cursor = cur
		}
	}

	if raw.Limit != nil {
		lim := *raw.Limit
		if lim < 1 || lim > httpx.MaxLimit {
			p := validationProblem("/query/limit", fmt.Sprintf("limit must be between 1 and %d", httpx.MaxLimit))
			return auditQuery{}, &p
		}
		q.limit = lim
	}

	setTrimmed := func(key string, val *string) string {
		if val == nil {
			return ""
		}
		s := strings.TrimSpace(*val)
		if s != "" {
			q.filter[key] = s
		}
		return s
	}

	setTrimmed("actor", raw.Actor)

	if botID := setTrimmed("bot_id", raw.BotId); botID != "" {
		if !ulidPattern.MatchString(botID) {
			p := validationProblem("/query/bot_id", "bot_id must be a 26-character Crockford ULID")
			return auditQuery{}, &p
		}
		q.botID = botID
	}

	if runID := setTrimmed("run_id", raw.RunId); runID != "" {
		if !ulidPattern.MatchString(runID) {
			p := validationProblem("/query/run_id", "run_id must be a 26-character Crockford ULID")
			return auditQuery{}, &p
		}
		q.runID = runID
	}

	setTrimmed("action", raw.Action)
	setTrimmed("kind", raw.Kind)
	setTrimmed("target", raw.Target)
	setTrimmed("rule_id", raw.RuleId)
	setTrimmed("outcome", raw.Outcome)
	setTrimmed("q", raw.Q)
	setTrimmed("resource_type", raw.ResourceType)
	if raw.Order != nil && strings.TrimSpace(*raw.Order) != "" {
		ord := strings.ToLower(strings.TrimSpace(*raw.Order))
		if ord != "asc" && ord != "desc" {
			p := validationProblem("/query/order", "order must be asc or desc")
			return auditQuery{}, &p
		}
		q.filter["order"] = ord
	}

	var sinceTime, untilTime time.Time
	var hasSince, hasUntil bool

	if raw.Since != nil && strings.TrimSpace(*raw.Since) != "" {
		parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*raw.Since))
		if err != nil {
			p := validationProblem("/query/since", "since must be a valid RFC 3339 timestamp")
			return auditQuery{}, &p
		}
		sinceTime = parsed.UTC()
		hasSince = true
		q.filter["since"] = sinceTime.Format(time.RFC3339Nano)
	}

	if raw.Until != nil && strings.TrimSpace(*raw.Until) != "" {
		parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*raw.Until))
		if err != nil {
			p := validationProblem("/query/until", "until must be a valid RFC 3339 timestamp")
			return auditQuery{}, &p
		}
		untilTime = parsed.UTC()
		hasUntil = true
		q.filter["until"] = untilTime.Format(time.RFC3339Nano)
	}

	if hasSince && hasUntil && sinceTime.After(untilTime) {
		p := validationProblem("/query/until", "until must be greater than or equal to since")
		return auditQuery{}, &p
	}

	if len(q.filter) == 0 {
		q.filter = nil
	}
	return q, nil
}

func validationProblem(pointer, detail string) httpx.Problem {
	return httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusUnprocessableEntity),
		Status:  http.StatusUnprocessableEntity,
		Code:    httpx.CodeValidationFailed,
		Detail:  detail,
		Pointer: pointer,
	}
}

func toGenProblem(ctx context.Context, p httpx.Problem) gen.Problem {
	traceID := p.TraceID
	if traceID == "" {
		traceID = httpx.TraceIDFromContext(ctx)
	}
	out := gen.Problem{
		Type:   p.Type,
		Title:  p.Title,
		Status: p.Status,
		Code:   p.Code,
	}
	if p.Detail != "" {
		d := p.Detail
		out.Detail = &d
	}
	if p.Pointer != "" {
		ptr := p.Pointer
		out.Pointer = &ptr
	}
	if traceID != "" {
		tid := traceID
		out.TraceId = &tid
	}
	return out
}

func (h *Handler) authorizeAndScope(ctx context.Context, opName, botID, runID string) (string, *httpx.Problem) {
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	accountID := ""
	if hasPrincipal {
		accountID = strings.TrimSpace(principal.AccountID)
	}
	if accountID == "" {
		if acct, ok := ports.AccountFromContext(ctx); ok {
			accountID = strings.TrimSpace(acct)
		}
	}
	if accountID == "" {
		h.logEvent(ctx, slog.LevelWarn, "", botID, runID, "unauthenticated")
		p := httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusUnauthorized),
			Status: http.StatusUnauthorized,
			Code:   httpx.CodeInvalidCredentials,
			Detail: "authentication required",
		}
		return "", &p
	}

	if h.enforcer != nil && !h.skipHandlerEnforce {
		if !hasPrincipal {
			h.logEvent(ctx, slog.LevelWarn, accountID, botID, runID, "unauthenticated")
			p := httpx.Problem{
				Type:   httpx.DefaultProblemType,
				Title:  http.StatusText(http.StatusUnauthorized),
				Status: http.StatusUnauthorized,
				Code:   httpx.CodeInvalidCredentials,
				Detail: "authentication required",
			}
			return "", &p
		}
		allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), AuthzObj, AuthzActRead)
		if err != nil {
			h.logEvent(ctx, slog.LevelError, accountID, botID, runID, "authz_error")
			p := httpx.Problem{
				Type:   httpx.DefaultProblemType,
				Title:  http.StatusText(http.StatusInternalServerError),
				Status: http.StatusInternalServerError,
				Code:   httpx.CodeInternal,
				Detail: "authorization error",
			}
			return "", &p
		}
		if !allowed {
			if h.auditor != nil {
				_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
					At:        h.clock.Now().UTC(),
					AccountID: accountID,
					Actor:     principal.Subject,
					Obj:       AuthzObj,
					Act:       AuthzActRead,
					Operation: opName,
					Target:    AuthzObj,
					Outcome:   "deny",
					Reason:    "forbidden",
					Status:    http.StatusForbidden,
				})
			}
			h.logEvent(ctx, slog.LevelWarn, accountID, botID, runID, "forbidden")
			p := httpx.Problem{
				Type:   httpx.DefaultProblemType,
				Title:  http.StatusText(http.StatusForbidden),
				Status: http.StatusForbidden,
				Code:   httpx.CodeForbidden,
				Detail: "forbidden",
			}
			return "", &p
		}
	}

	if botID != "" && h.botTenantLookup != nil {
		ownerAcct, exists, err := h.botTenantLookup(ctx, botID)
		if err != nil {
			h.logEvent(ctx, slog.LevelError, accountID, botID, runID, "bot_lookup_error")
			p := httpx.Problem{
				Type:   httpx.DefaultProblemType,
				Title:  http.StatusText(http.StatusInternalServerError),
				Status: http.StatusInternalServerError,
				Code:   httpx.CodeInternal,
				Detail: "an internal error occurred",
			}
			return "", &p
		}
		if exists && strings.TrimSpace(ownerAcct) != "" && strings.TrimSpace(ownerAcct) != accountID {
			if h.auditor != nil && hasPrincipal {
				_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
					At:        h.clock.Now().UTC(),
					AccountID: accountID,
					Actor:     principal.Subject,
					Obj:       AuthzObj,
					Act:       AuthzActRead,
					Operation: opName,
					Target:    AuthzObj,
					Outcome:   "deny",
					Reason:    "cross_tenant",
					Status:    http.StatusNotFound,
				})
			}
			h.logEvent(ctx, slog.LevelWarn, accountID, "", runID, "cross_tenant_not_found")
			p := httpx.Problem{
				Type:   httpx.DefaultProblemType,
				Title:  http.StatusText(http.StatusNotFound),
				Status: http.StatusNotFound,
				Code:   httpx.CodeNotFound,
				Detail: "resource not found",
			}
			return "", &p
		}
	}

	return accountID, nil
}

// ListAuditEvents implements `GET /api/v1/audit/events`.
func (h *Handler) ListAuditEvents(ctx context.Context, req gen.ListAuditEventsRequestObject) (gen.ListAuditEventsResponseObject, error) {
	var orderPtr *string
	if req.Params.Order != nil {
		s := string(*req.Params.Order)
		orderPtr = &s
	}
	q, valErr := parseAuditQuery(rawFilterParams{
		Cursor:       req.Params.Cursor,
		Limit:        req.Params.Limit,
		Actor:        req.Params.Actor,
		BotId:        req.Params.BotId,
		RunId:        req.Params.RunId,
		Action:       req.Params.Action,
		Kind:         req.Params.Kind,
		Target:       req.Params.Target,
		RuleId:       req.Params.RuleId,
		Outcome:      req.Params.Outcome,
		Since:        req.Params.Since,
		Until:        req.Params.Until,
		Q:            req.Params.Q,
		ResourceType: req.Params.ResourceType,
		Order:        orderPtr,
	})
	if valErr != nil {
		h.logEvent(ctx, slog.LevelInfo, accountIDForLog(ctx), "", "", "validation_failed")
		return gen.ListAuditEvents422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(toGenProblem(ctx, *valErr)),
		}, nil
	}

	accountID, authErr := h.authorizeAndScope(ctx, "listAuditEvents", q.botID, q.runID)
	if authErr != nil {
		return listProblemResponse(ctx, *authErr), nil
	}

	scopedCtx := ports.WithAccount(ctx, accountID)
	page, err := h.repo.List(scopedCtx, ports.ListOpts{
		Cursor: q.cursor,
		Limit:  q.limit,
		Filter: q.filter,
	})
	if err != nil {
		h.logEvent(ctx, slog.LevelError, accountID, q.botID, q.runID, "list_error")
		return listProblemResponse(ctx, httpx.MapError(err)), nil
	}

	items := make([]gen.AuditEvent, 0, len(page.Items))
	for _, ev := range page.Items {
		items = append(items, mapAuditEvent(ev))
	}

	h.logEvent(ctx, slog.LevelInfo, accountID, q.botID, q.runID, "list_ok")

	resp := gen.ListAuditEvents200JSONResponse{
		Headers: buildListHeaders(ctx, page.NextCursor),
	}
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
	}
	return resp, nil
}

// ExportAuditEvents implements `GET /api/v1/audit/export`.
func (h *Handler) ExportAuditEvents(ctx context.Context, req gen.ExportAuditEventsRequestObject) (gen.ExportAuditEventsResponseObject, error) {
	q, valErr := parseAuditQuery(rawFilterParams{
		Cursor:       req.Params.Cursor,
		Limit:        req.Params.Limit,
		Actor:        req.Params.Actor,
		BotId:        req.Params.BotId,
		RunId:        req.Params.RunId,
		Action:       req.Params.Action,
		Kind:         req.Params.Kind,
		Target:       req.Params.Target,
		RuleId:       req.Params.RuleId,
		Outcome:      req.Params.Outcome,
		Since:        req.Params.Since,
		Until:        req.Params.Until,
		Q:            req.Params.Q,
		ResourceType: req.Params.ResourceType,
	})
	if valErr != nil {
		h.logEvent(ctx, slog.LevelInfo, accountIDForLog(ctx), "", "", "validation_failed")
		return gen.ExportAuditEvents422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(toGenProblem(ctx, *valErr)),
		}, nil
	}

	format, fmtErr := resolveExportFormat(req.Params.Format, requestMetaFromContext(ctx).accept)
	if fmtErr != nil {
		h.logEvent(ctx, slog.LevelInfo, accountIDForLog(ctx), q.botID, q.runID, "validation_failed")
		return gen.ExportAuditEvents422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(toGenProblem(ctx, *fmtErr)),
		}, nil
	}

	accountID, authErr := h.authorizeAndScope(ctx, "exportAuditEvents", q.botID, q.runID)
	if authErr != nil {
		return exportProblemResponse(ctx, *authErr), nil
	}

	scopedCtx := ports.WithAccount(ctx, accountID)
	page, err := h.repo.List(scopedCtx, ports.ListOpts{
		Cursor: q.cursor,
		Limit:  q.limit,
		Filter: q.filter,
	})
	if err != nil {
		h.logEvent(ctx, slog.LevelError, accountID, q.botID, q.runID, "export_error")
		return exportProblemResponse(ctx, httpx.MapError(err)), nil
	}

	items := make([]gen.AuditEvent, 0, len(page.Items))
	for _, ev := range page.Items {
		items = append(items, mapAuditEvent(ev))
	}

	switch format {
	case exportFormatJSON:
		chainValid := true
		if h.chain != nil {
			if err := h.chain.Verify(scopedCtx, accountID); err != nil {
				chainValid = false
			}
		}
		payload := gen.AuditEventExport{
			Items:      items,
			Count:      len(items),
			ExportedAt: h.clock.Now().UTC(),
			ChainValid: chainValid,
		}
		if page.NextCursor != "" {
			next := page.NextCursor
			payload.NextCursor = &next
		}
		h.logEvent(ctx, slog.LevelInfo, accountID, q.botID, q.runID, "export_json_ok")
		return gen.ExportAuditEvents200JSONResponse{
			Body:    payload,
			Headers: buildExportHeaders(ctx, page.NextCursor, exportFilenameJSON),
		}, nil

	case exportFormatNDJSON:
		data, encErr := encodeAuditNDJSON(items)
		if encErr != nil {
			h.logEvent(ctx, slog.LevelError, accountID, q.botID, q.runID, "export_encode_error")
			return exportProblemResponse(ctx, httpx.MapError(encErr)), nil
		}
		h.logEvent(ctx, slog.LevelInfo, accountID, q.botID, q.runID, "export_ndjson_ok")
		return gen.ExportAuditEvents200ApplicationxNdjsonResponse{
			Body:          bytes.NewReader(data),
			Headers:       buildExportHeaders(ctx, page.NextCursor, exportFilenameNDJSON),
			ContentLength: int64(len(data)),
		}, nil

	default: // exportFormatCSV
		data, encErr := encodeAuditCSV(page.Items)
		if encErr != nil {
			h.logEvent(ctx, slog.LevelError, accountID, q.botID, q.runID, "export_encode_error")
			return exportProblemResponse(ctx, httpx.MapError(encErr)), nil
		}
		h.logEvent(ctx, slog.LevelInfo, accountID, q.botID, q.runID, "export_csv_ok")
		return gen.ExportAuditEvents200TextcsvResponse{
			Body:          bytes.NewReader(data),
			Headers:       buildExportHeaders(ctx, page.NextCursor, exportFilenameCSV),
			ContentLength: int64(len(data)),
		}, nil
	}
}

type exportFormat string

const (
	exportFormatCSV    exportFormat = "csv"
	exportFormatJSON   exportFormat = "json"
	exportFormatNDJSON exportFormat = "ndjson"
)

func resolveExportFormat(param *gen.ExportAuditEventsParamsFormat, acceptHeader string) (exportFormat, *httpx.Problem) {
	if param != nil {
		raw := strings.ToLower(strings.TrimSpace(string(*param)))
		if raw != "" {
			switch raw {
			case string(exportFormatCSV):
				return exportFormatCSV, nil
			case string(exportFormatJSON):
				return exportFormatJSON, nil
			case string(exportFormatNDJSON):
				return exportFormatNDJSON, nil
			default:
				p := validationProblem("/query/format", "format must be one of: csv, json, ndjson")
				return "", &p
			}
		}
	}

	accept := strings.ToLower(strings.TrimSpace(acceptHeader))
	if accept == "" || accept == "*/*" {
		return exportFormatCSV, nil
	}
	for _, part := range strings.Split(accept, ",") {
		media := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		switch media {
		case "text/csv":
			return exportFormatCSV, nil
		case "application/x-ndjson", "application/ndjson":
			return exportFormatNDJSON, nil
		case "application/json":
			return exportFormatJSON, nil
		}
	}
	return exportFormatCSV, nil
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func optStrPtr(s string) *string {
	if s == "" {
		return nil
	}
	v := s
	return &v
}

func mapAuditEvent(ev approvals.AuditEvent) gen.AuditEvent {
	id := ev.ID
	at := ev.At.UTC()
	actor := ev.Actor
	action := ev.Action
	outcome := ev.Outcome
	hashPrev := ev.HashPrev
	hash := ev.Hash

	out := gen.AuditEvent{
		Id:       &id,
		At:       &at,
		Actor:    &actor,
		Action:   &action,
		Outcome:  &outcome,
		HashPrev: &hashPrev,
		Hash:     &hash,
	}
	if v := derefStr(ev.BotID); v != "" {
		out.BotId = &v
	}
	if v := derefStr(ev.RunID); v != "" {
		out.RunId = &v
	}
	if v := derefStr(ev.Kind); v != "" {
		out.Kind = &v
	}
	if v := derefStr(ev.Target); v != "" {
		out.Target = &v
	}
	if v := derefStr(ev.RuleID); v != "" {
		out.RuleId = &v
	}
	return out
}

func encodeAuditCSV(events []approvals.AuditEvent) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(csvHeader); err != nil {
		return nil, err
	}
	for _, ev := range events {
		row := []string{
			ev.ID,
			ev.At.UTC().Format(time.RFC3339Nano),
			ev.Actor,
			derefStr(ev.BotID),
			derefStr(ev.RunID),
			ev.Action,
			derefStr(ev.Kind),
			derefStr(ev.Target),
			derefStr(ev.RuleID),
			ev.Outcome,
			ev.HashPrev,
			ev.Hash,
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodeAuditNDJSON(events []gen.AuditEvent) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, ev := range events {
		if err := enc.Encode(ev); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func buildListHeaders(ctx context.Context, nextCursor string) gen.ListAuditEvents200ResponseHeaders {
	cc := cacheControlNoStore
	ver := buildinfo.FullVersion()
	commit := buildinfo.ShortHash()
	headers := gen.ListAuditEvents200ResponseHeaders{
		CacheControl: &cc,
		XHugoVersion: &ver,
		XHugoCommit:  &commit,
	}
	if nextCursor != "" {
		if link := httpx.FormatNextLink(requestMetaFromContext(ctx).url, nextCursor); link != "" {
			headers.Link = &link
		}
	}
	return headers
}

func buildExportHeaders(ctx context.Context, nextCursor, disposition string) gen.ExportAuditEvents200ResponseHeaders {
	cc := cacheControlNoStore
	ver := buildinfo.FullVersion()
	commit := buildinfo.ShortHash()
	disp := disposition
	headers := gen.ExportAuditEvents200ResponseHeaders{
		CacheControl:       &cc,
		ContentDisposition: &disp,
		XHugoVersion:       &ver,
		XHugoCommit:        &commit,
	}
	if nextCursor != "" {
		if link := httpx.FormatNextLink(requestMetaFromContext(ctx).url, nextCursor); link != "" {
			headers.Link = &link
		}
	}
	return headers
}

func listProblemResponse(ctx context.Context, p httpx.Problem) gen.ListAuditEventsResponseObject {
	gp := toGenProblem(ctx, p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.ListAuditEvents400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusUnauthorized:
		return gen.ListAuditEvents401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusForbidden:
		return gen.ListAuditEvents403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusNotFound:
		return gen.ListAuditEvents404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusConflict:
		return gen.ListAuditEvents409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusUnprocessableEntity:
		return gen.ListAuditEvents422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusTooManyRequests:
		return gen.ListAuditEvents429ApplicationProblemPlusJSONResponse{
			RateLimitedApplicationProblemPlusJSONResponse: gen.RateLimitedApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusServiceUnavailable:
		return gen.ListAuditEvents503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp),
		}
	default:
		return gen.ListAuditEvents500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp),
		}
	}
}

func exportProblemResponse(ctx context.Context, p httpx.Problem) gen.ExportAuditEventsResponseObject {
	gp := toGenProblem(ctx, p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.ExportAuditEvents400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusUnauthorized:
		return gen.ExportAuditEvents401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusForbidden:
		return gen.ExportAuditEvents403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusNotFound:
		return gen.ExportAuditEvents404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusConflict:
		return gen.ExportAuditEvents409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusUnprocessableEntity:
		return gen.ExportAuditEvents422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusTooManyRequests:
		return gen.ExportAuditEvents429ApplicationProblemPlusJSONResponse{
			RateLimitedApplicationProblemPlusJSONResponse: gen.RateLimitedApplicationProblemPlusJSONResponse(gp),
		}
	case http.StatusServiceUnavailable:
		return gen.ExportAuditEvents503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp),
		}
	default:
		return gen.ExportAuditEvents500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp),
		}
	}
}

func accountIDForLog(ctx context.Context) string {
	if p, ok := enforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(p.AccountID) != "" {
		return strings.TrimSpace(p.AccountID)
	}
	if acct, ok := ports.AccountFromContext(ctx); ok {
		return strings.TrimSpace(acct)
	}
	return ""
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, level, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

// auditServer wraps a base gen.ServerInterface to serve ListAuditEvents and
// ExportAuditEvents through the strict handler while delegating every other
// operation to base.
type auditServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so ListAuditEvents and ExportAuditEvents are
// served by h while every other operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newAuditServer(base, h, nil)
	s.resolve()
	return s
}

func newAuditServer(base gen.ServerInterface, h *Handler, a *app.App) *auditServer {
	if prev, ok := base.(*auditServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &auditServer{handler: h, base: base, app: a}
}

func (s *auditServer) resolve() {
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

func (s *auditServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *auditServer) ListAuditEvents(w http.ResponseWriter, r *http.Request, params gen.ListAuditEventsParams) {
	ctx := withRequestMeta(r.Context(), requestMeta{
		accept: r.Header.Get("Accept"),
		url:    r.URL,
	})
	resp, err := s.handler.ListAuditEvents(ctx, gen.ListAuditEventsRequestObject{Params: params})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitListAuditEventsResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

func (s *auditServer) ExportAuditEvents(w http.ResponseWriter, r *http.Request, params gen.ExportAuditEventsParams) {
	ctx := withRequestMeta(r.Context(), requestMeta{
		accept: r.Header.Get("Accept"),
		url:    r.URL,
	})
	resp, err := s.handler.ExportAuditEvents(ctx, gen.ExportAuditEventsRequestObject{Params: params})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitExportAuditEventsResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

// WireApp wires the cloud audit API handlers (`listAuditEvents`,
// `exportAuditEvents`) into hugo-cloud's API App from `cmd/hugo-cloud/wire.go`
// whenever `core.store` is registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	store, ok := rawStore.(*corestore.Store)
	if !ok || store == nil || store.DB() == nil {
		return
	}

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock))
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_store_failed"),
			)
		}
		return
	}

	a.Repos.Register("audit.repo", appStore.AuditEvents())
	a.Repos.Register("audit.chain", appStore.AuditChain())

	var enf *enforcer.Enforcer
	if typed, ok := a.Enforcer.(*enforcer.Enforcer); ok && typed != nil {
		enf = typed
	}
	if enf == nil {
		if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
			if typed, ok := rawEnf.(*enforcer.Enforcer); ok {
				enf = typed
			}
		}
	}

	auditor := enforcer.NewAuditChainAdapter(appStore.AuditChain())
	botLookup := makeGORMBotTenantLookup(store)

	handler, err := NewHandler(Config{
		Repo:               appStore.AuditEvents(),
		Chain:              appStore.AuditChain(),
		Enforcer:           enf,
		SkipHandlerEnforce: enf != nil,
		Auditor:            auditor,
		BotTenantLookup:    botLookup,
		Clock:              a.Clock,
		Logger:             a.Logger,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_handler_failed"),
			)
		}
		return
	}

	srv := newAuditServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

func makeGORMBotTenantLookup(store *corestore.Store) BotTenantLookup {
	if store == nil || store.DB() == nil {
		return nil
	}
	db := store.DB()
	return func(ctx context.Context, botID string) (string, bool, error) {
		var row struct {
			AccountID string `gorm:"column:account_id"`
		}
		tx := db.WithContext(ctx).Table("bots").Select("account_id").Where("id = ?", botID).Limit(1).Scan(&row)
		if tx.Error != nil {
			// If the bots table is absent in a minimal unit DB, treat as not found.
			lower := strings.ToLower(tx.Error.Error())
			if strings.Contains(lower, "no such table") || strings.Contains(lower, "does not exist") {
				return "", false, nil
			}
			return "", false, tx.Error
		}
		if tx.RowsAffected == 0 || strings.TrimSpace(row.AccountID) == "" {
			return "", false, nil
		}
		return strings.TrimSpace(row.AccountID), true, nil
	}
}

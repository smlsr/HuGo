// Package notifications implements the Cloud API and Bot API handlers for the
// universal notification endpoints (F33, CAP-NOTIFY-UNIVERSAL):
//
//   - POST /api/v1/notifications/send
//   - GET  /api/v1/notifications
//   - GET  /api/v1/notifications/endpoints
//   - GET  /api/v1/notifications/{notificationId}
//   - POST /api/v1/notifications/{notificationId}/read
//
// All handlers enforce Casbin `notification:read|write`, tenant isolation
// (cross-tenant IDs return 404 + refusal audit event), and the critical
// invariant that headless `companion` devices never receive notifications
// (skipped on `scope: account`; rejected with HTTP 422
// `companion_target_unsupported` on `scope: device`).
package notifications

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/notify"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	notifstore "github.com/hugo-ai/hugo/internal/store/notifications"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// LogEvent is the canonical structured log event name for notification API calls.
	LogEvent = "api.notifications"

	// CodeCompanionTargetUnsupported is the deterministic RFC 9457 error code
	// returned with HTTP 422 when `scope: device` directly targets a companion.
	CodeCompanionTargetUnsupported = "companion_target_unsupported"

	AuthzObj      = "notification"
	AuthzActRead  = "read"
	AuthzActWrite = "write"
)

// CrossTenantLookup checks whether a device or notification ID belongs to a
// different tenant account so a cross-tenant refusal audit row is written on 404.
type CrossTenantLookup = notifstore.CrossTenantLookup

// Config configures the notifications API Handler.
type Config struct {
	Service           *notify.Service
	Enforcer          *enforcer.Enforcer
	Auditor           enforcer.AuditRecorder
	CrossTenantLookup CrossTenantLookup
	IdempotencyRepo   ports.Repo[httpx.IdempotencyRecord]
	Clock             ports.Clock
	Logger            *slog.Logger
	// LocalMode permits requests when Enforcer is nil ONLY for hugod's local
	// router where localapi.Authorize already enforced access. Cloud WireApp
	// MUST NEVER set LocalMode=true so a missing Enforcer fails closed (503).
	LocalMode bool
}

// Handler implements the five universal notification HTTP operations.
type Handler struct {
	svc           *notify.Service
	enforcer      *enforcer.Enforcer
	auditor       enforcer.AuditRecorder
	xTenant       CrossTenantLookup
	idempotencyMW *httpx.IdempotencyMiddleware
	clock         ports.Clock
	logger        *slog.Logger
	localMode     bool
}

// NewHandler constructs a notifications Handler from cfg.
func NewHandler(cfg Config) *Handler {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	var idempMW *httpx.IdempotencyMiddleware
	if cfg.IdempotencyRepo != nil {
		idempMW = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.IdempotencyRepo,
			Clock: clk,
		})
	}
	return &Handler{
		svc:           cfg.Service,
		enforcer:      cfg.Enforcer,
		auditor:       cfg.Auditor,
		xTenant:       cfg.CrossTenantLookup,
		idempotencyMW: idempMW,
		clock:         clk,
		logger:        logger,
		localMode:     cfg.LocalMode,
	}
}

// ServeSendNotification handles `POST /api/v1/notifications/send`.
func (h *Handler) ServeSendNotification(w http.ResponseWriter, r *http.Request, params gen.SendNotificationParams) {
	principal, ok := h.requirePrincipal(w, r, "sendNotification")
	if !ok {
		return
	}
	if !h.authorize(w, r, principal, AuthzActWrite, "sendNotification") {
		return
	}
	if h.svc == nil {
		writeProblem(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, "notification service unavailable", "")
		return
	}

	tenantReq := r.WithContext(ports.WithAccount(r.Context(), principal.AccountID))
	coreHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body gen.SendNotificationRequest
		if err := decodeStrictJSON(r.Body, &body); err != nil {
			writeProblem(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err.Error(), "")
			return
		}

		req := ports.NotificationRequest{
			AccountID:   principal.AccountID,
			Scope:       ports.NotificationScope(strings.ToLower(strings.TrimSpace(string(body.Scope)))),
			UserID:      derefString(body.UserId),
			DeviceID:    derefString(body.DeviceId),
			SenderActor: principal.Subject,
			Title:       body.Title,
			Body:        body.Body,
			IconURL:     derefString(body.IconUrl),
			ImageURL:    derefString(body.ImageUrl),
			ActionURL:   derefString(body.ActionUrl),
			Category:    derefString(body.Category),
		}
		if body.Priority != nil {
			req.Priority = ports.NotificationPriority(strings.ToLower(strings.TrimSpace(string(*body.Priority))))
		}
		if body.Metadata != nil {
			req.Metadata = *body.Metadata
		}
		if params.IdempotencyKey != nil {
			if rawKey := strings.TrimSpace(*params.IdempotencyKey); rawKey != "" {
				req.IdempotencyKey = principalScopedIdempotencyKey(principal, rawKey)
			}
		}

		receipt, err := h.svc.Send(r.Context(), req)
		if err != nil {
			auditDeviceID := ""
			if req.Scope == ports.NotificationScopeDevice {
				auditDeviceID = req.DeviceID
			}
			h.writeSendError(w, r.Context(), principal, auditDeviceID, err)
			return
		}

		ver := buildinfo.FullVersion()
		resp := gen.SendNotification201JSONResponse{
			Body: toGenNotificationMessage(receipt, true),
			Headers: gen.SendNotification201ResponseHeaders{
				XHugoVersion: &ver,
			},
		}
		if err := resp.VisitSendNotificationResponse(w); err != nil {
			httpx.FromError(w, r, err)
		}
	})

	if h.idempotencyMW != nil {
		h.idempotencyMW.Middleware(coreHandler).ServeHTTP(w, withPrincipalScopedIdempotency(tenantReq, principal))
		return
	}
	coreHandler.ServeHTTP(w, tenantReq)
}

// ServeListNotifications handles `GET /api/v1/notifications`.
func (h *Handler) ServeListNotifications(w http.ResponseWriter, r *http.Request, params gen.ListNotificationsParams) {
	principal, ok := h.requirePrincipal(w, r, "listNotifications")
	if !ok {
		return
	}
	if !h.authorize(w, r, principal, AuthzActRead, "listNotifications") {
		return
	}
	if h.svc == nil {
		writeProblem(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, "notification service unavailable", "")
		return
	}

	opts := notifstore.ListNotificationsOpts{
		Viewer: notifstore.Viewer{UserID: strings.TrimSpace(principal.UserID)},
	}
	if params.Cursor != nil {
		opts.Cursor = strings.TrimSpace(*params.Cursor)
	}
	if params.Limit != nil {
		opts.Limit = *params.Limit
	}
	if params.UnreadOnly != nil {
		opts.UnreadOnly = *params.UnreadOnly
	}

	tenantCtx := ports.WithAccount(r.Context(), principal.AccountID)
	page, err := h.svc.List(tenantCtx, opts)
	if err != nil {
		h.writeReadError(w, r.Context(), principal, "", "listNotifications", err)
		return
	}

	items := make([]gen.NotificationMessage, len(page.Items))
	for i, item := range page.Items {
		items[i] = toGenNotificationMessage(item, false)
	}
	var nextCursor *string
	if page.NextCursor != "" {
		c := page.NextCursor
		nextCursor = &c
	}

	ver := buildinfo.FullVersion()
	resp := gen.ListNotifications200JSONResponse{
		Body: gen.NotificationMessageList{
			Items:      items,
			NextCursor: nextCursor,
		},
		Headers: gen.ListNotifications200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}
	if err := resp.VisitListNotificationsResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

// ServeListNotificationEndpoints handles `GET /api/v1/notifications/endpoints`.
func (h *Handler) ServeListNotificationEndpoints(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.requirePrincipal(w, r, "listNotificationEndpoints")
	if !ok {
		return
	}
	if !h.authorize(w, r, principal, AuthzActRead, "listNotificationEndpoints") {
		return
	}
	if h.svc == nil {
		writeProblem(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, "notification service unavailable", "")
		return
	}

	tenantCtx := ports.WithAccount(r.Context(), principal.AccountID)
	endpoints, err := h.svc.ListEndpoints(tenantCtx, "")
	if err != nil {
		h.writeReadError(w, r.Context(), principal, "", "listNotificationEndpoints", err)
		return
	}

	items := make([]gen.NotificationEndpoint, len(endpoints))
	for i, ep := range endpoints {
		items[i] = toGenNotificationEndpoint(ep)
	}

	ver := buildinfo.FullVersion()
	resp := gen.ListNotificationEndpoints200JSONResponse{
		Body: gen.NotificationEndpointList{
			Items: items,
		},
		Headers: gen.ListNotificationEndpoints200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}
	if err := resp.VisitListNotificationEndpointsResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

// ServeGetNotification handles `GET /api/v1/notifications/{notificationId}`.
func (h *Handler) ServeGetNotification(w http.ResponseWriter, r *http.Request, notificationId string) {
	principal, ok := h.requirePrincipal(w, r, "getNotification")
	if !ok {
		return
	}
	if !h.authorize(w, r, principal, AuthzActRead, "getNotification") {
		return
	}
	if h.svc == nil {
		writeProblem(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, "notification service unavailable", "")
		return
	}

	id := strings.TrimSpace(notificationId)
	if id == "" || len(id) > 128 {
		writeProblem(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, "notificationId is required", "/notificationId")
		return
	}

	tenantCtx := ports.WithAccount(r.Context(), principal.AccountID)
	viewer := notifstore.Viewer{UserID: strings.TrimSpace(principal.UserID)}
	receipt, err := h.svc.Get(tenantCtx, id, viewer)
	if err != nil {
		h.writeReadError(w, r.Context(), principal, id, "getNotification", err)
		return
	}

	ver := buildinfo.FullVersion()
	resp := gen.GetNotification200JSONResponse{
		Body: toGenNotificationMessage(receipt, true),
		Headers: gen.GetNotification200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}
	if err := resp.VisitGetNotificationResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

// ServeMarkNotificationRead handles `POST /api/v1/notifications/{notificationId}/read`.
func (h *Handler) ServeMarkNotificationRead(w http.ResponseWriter, r *http.Request, notificationId string, _ gen.MarkNotificationReadParams) {
	principal, ok := h.requirePrincipal(w, r, "markNotificationRead")
	if !ok {
		return
	}
	if !h.authorize(w, r, principal, AuthzActRead, "markNotificationRead") {
		return
	}
	if h.svc == nil {
		writeProblem(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, "notification service unavailable", "")
		return
	}

	tenantReq := r.WithContext(ports.WithAccount(r.Context(), principal.AccountID))
	coreHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(notificationId)
		if id == "" || len(id) > 128 {
			writeProblem(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, "notificationId is required", "/notificationId")
			return
		}

		viewer := notifstore.Viewer{UserID: strings.TrimSpace(principal.UserID)}
		receipt, err := h.svc.MarkRead(r.Context(), id, viewer)
		if err != nil {
			h.writeReadError(w, r.Context(), principal, id, "markNotificationRead", err)
			return
		}

		ver := buildinfo.FullVersion()
		resp := gen.MarkNotificationRead200JSONResponse{
			Body: toGenNotificationMessage(receipt, true),
			Headers: gen.MarkNotificationRead200ResponseHeaders{
				XHugoVersion: &ver,
			},
		}
		if err := resp.VisitMarkNotificationReadResponse(w); err != nil {
			httpx.FromError(w, r, err)
		}
	})

	if h.idempotencyMW != nil {
		h.idempotencyMW.Middleware(coreHandler).ServeHTTP(w, withPrincipalScopedIdempotency(tenantReq, principal))
		return
	}
	coreHandler.ServeHTTP(w, tenantReq)
}

func (h *Handler) requirePrincipal(w http.ResponseWriter, r *http.Request, op string) (enforcer.Principal, bool) {
	p, ok := enforcer.PrincipalFromContext(r.Context())
	if !ok || strings.TrimSpace(p.AccountID) == "" {
		h.logOutcome(r.Context(), "", op, "unauthenticated")
		writeProblem(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", "")
		return enforcer.Principal{}, false
	}
	return p, true
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, principal enforcer.Principal, act, op string) bool {
	if h.enforcer == nil {
		if h.localMode {
			return true
		}
		h.logOutcome(r.Context(), principal.AccountID, op, "authz_unavailable")
		writeProblem(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable", "")
		return false
	}
	allowed, err := h.enforcer.Enforce(r.Context(), principal.Subject, principal.Domain(), AuthzObj, act)
	if err != nil {
		h.logOutcome(r.Context(), principal.AccountID, op, "authz_error")
		writeProblem(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, "authorization check failed", "")
		return false
	}
	if !allowed {
		h.logOutcome(r.Context(), principal.AccountID, op, "forbidden")
		h.recordRefusal(r.Context(), principal, act, op, "policy_deny", http.StatusForbidden)
		writeProblem(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, "forbidden", "")
		return false
	}
	return true
}

func (h *Handler) writeSendError(w http.ResponseWriter, ctx context.Context, principal enforcer.Principal, deviceID string, err error) {
	switch {
	case errors.Is(err, ports.ErrCompanionTargetUnsupported):
		h.logOutcome(ctx, principal.AccountID, "sendNotification", CodeCompanionTargetUnsupported)
		writeProblem(
			w, ctx,
			http.StatusUnprocessableEntity,
			CodeCompanionTargetUnsupported,
			"companion endpoints are headless and cannot receive notifications",
			"/device_id",
		)
	case errors.Is(err, ports.ErrNotFound):
		if h.xTenant != nil && strings.TrimSpace(deviceID) != "" {
			h.auditCrossTenant(ctx, principal, h.xTenant.LookupDeviceAccount, deviceID, AuthzActWrite, "sendNotification")
		}
		h.logOutcome(ctx, principal.AccountID, "sendNotification", "not_found")
		writeProblem(w, ctx, http.StatusNotFound, httpx.CodeNotFound, "resource not found", "")
	case errors.Is(err, ports.ErrInvalidInput):
		pointer := ""
		var fe *httpx.FieldError
		if errors.As(err, &fe) {
			pointer = fe.Pointer()
		}
		h.logOutcome(ctx, principal.AccountID, "sendNotification", "validation_failed")
		writeProblem(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err.Error(), pointer)
	case errors.Is(err, ports.ErrProviderUnavailable):
		h.logOutcome(ctx, principal.AccountID, "sendNotification", "unavailable")
		writeProblem(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "service unavailable", "")
	default:
		h.logOutcome(ctx, principal.AccountID, "sendNotification", "internal_error")
		writeProblem(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, "internal server error", "")
	}
}

func (h *Handler) writeReadError(w http.ResponseWriter, ctx context.Context, principal enforcer.Principal, notifID, op string, err error) {
	switch {
	case errors.Is(err, ports.ErrNotFound):
		if h.xTenant != nil && strings.TrimSpace(notifID) != "" {
			h.auditCrossTenant(ctx, principal, h.xTenant.LookupNotificationAccount, notifID, AuthzActRead, op)
		}
		h.logOutcome(ctx, principal.AccountID, op, "not_found")
		writeProblem(w, ctx, http.StatusNotFound, httpx.CodeNotFound, "resource not found", "")
	case errors.Is(err, ports.ErrInvalidInput):
		h.logOutcome(ctx, principal.AccountID, op, "bad_request")
		writeProblem(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err.Error(), "")
	default:
		h.logOutcome(ctx, principal.AccountID, op, "internal_error")
		writeProblem(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, "internal server error", "")
	}
}

func (h *Handler) auditCrossTenant(
	ctx context.Context,
	principal enforcer.Principal,
	lookup func(context.Context, string) (string, bool, error),
	resourceID, act, op string,
) {
	if lookup == nil || strings.TrimSpace(resourceID) == "" {
		return
	}
	ownerAcct, found, err := lookup(ctx, resourceID)
	if err != nil || !found {
		return
	}
	if strings.TrimSpace(ownerAcct) != "" && !strings.EqualFold(ownerAcct, principal.AccountID) {
		h.recordRefusal(ctx, principal, act, op, "cross_tenant", http.StatusNotFound)
	}
}

func (h *Handler) recordRefusal(ctx context.Context, principal enforcer.Principal, act, op, reason string, status int) {
	if h.auditor == nil {
		return
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: principal.AccountID,
		Actor:     principal.Subject,
		Obj:       AuthzObj,
		Act:       act,
		Operation: op,
		Target:    AuthzObj,
		Outcome:   "deny",
		Reason:    reason,
		Status:    status,
	})
}

func (h *Handler) logOutcome(ctx context.Context, accountID, op, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("operation", op),
		slog.String("outcome", outcome),
	)
}

func toGenNotificationMessage(r ports.NotificationReceipt, includeDeliveries bool) gen.NotificationMessage {
	msg := gen.NotificationMessage{
		Id:                    r.ID,
		Scope:                 gen.NotificationScope(r.Scope),
		Title:                 r.Title,
		Body:                  r.Body,
		Priority:              gen.NotificationPriority(r.Priority),
		DeliveredCount:        r.DeliveredCount,
		SkippedCompanionCount: r.SkippedCompanionCount,
		CreatedAt:             r.CreatedAt.UTC(),
	}
	if r.UserID != "" {
		u := r.UserID
		msg.UserId = &u
	}
	if r.DeviceID != "" {
		d := r.DeviceID
		msg.DeviceId = &d
	}
	if r.IconURL != "" {
		v := r.IconURL
		msg.IconUrl = &v
	}
	if r.ImageURL != "" {
		v := r.ImageURL
		msg.ImageUrl = &v
	}
	if r.ActionURL != "" {
		v := r.ActionURL
		msg.ActionUrl = &v
	}
	if r.Category != "" {
		v := r.Category
		msg.Category = &v
	}
	if len(r.Metadata) > 0 {
		m := make(map[string]any, len(r.Metadata))
		for k, v := range r.Metadata {
			m[k] = v
		}
		msg.Metadata = &m
	}
	if r.ReadAt != nil {
		t := r.ReadAt.UTC()
		msg.ReadAt = &t
	}
	if includeDeliveries && len(r.Deliveries) > 0 {
		delivs := make([]gen.NotificationDelivery, len(r.Deliveries))
		for i, d := range r.Deliveries {
			gd := gen.NotificationDelivery{
				Id:           d.ID,
				EndpointKind: gen.NotificationEndpointKind(d.EndpointKind),
				Status:       gen.NotificationDeliveryStatus(d.Status),
			}
			if d.DeviceID != "" {
				v := d.DeviceID
				gd.DeviceId = &v
			}
			if d.PushTokenID != "" {
				v := d.PushTokenID
				gd.PushTokenId = &v
			}
			if d.ErrorCode != "" {
				v := d.ErrorCode
				gd.ErrorCode = &v
			}
			if d.DeliveredAt != nil {
				t := d.DeliveredAt.UTC()
				gd.DeliveredAt = &t
			}
			if d.ReadAt != nil {
				t := d.ReadAt.UTC()
				gd.ReadAt = &t
			}
			delivs[i] = gd
		}
		msg.Deliveries = &delivs
	}
	return msg
}

func toGenNotificationEndpoint(ep ports.NotificationEndpoint) gen.NotificationEndpoint {
	out := gen.NotificationEndpoint{
		EndpointKind:             gen.NotificationEndpointKind(ep.EndpointKind),
		EligibleForNotifications: ep.EligibleForNotifications,
		PushRegistered:           ep.PushRegistered,
	}
	if ep.DeviceID != "" {
		v := ep.DeviceID
		out.DeviceId = &v
	}
	if ep.PushTokenID != "" {
		v := ep.PushTokenID
		out.PushTokenId = &v
	}
	if ep.DeviceName != "" {
		v := ep.DeviceName
		out.DeviceName = &v
	}
	if ep.AppVersion != "" {
		v := ep.AppVersion
		out.AppVersion = &v
	}
	if ep.LastSeenAt != nil {
		t := ep.LastSeenAt.UTC()
		out.LastSeenAt = &t
	}
	return out
}

func writeProblem(w http.ResponseWriter, _ context.Context, status int, code, detail, pointer string) {
	title := http.StatusText(status)
	if title == "" {
		title = "Error"
	}
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   title,
		Status:  status,
		Detail:  detail,
		Code:    code,
		Pointer: pointer,
	})
}

func decodeStrictJSON(r io.Reader, dst any) error {
	if r == nil {
		return errors.New("request body is required")
	}
	dec := json.NewDecoder(r)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("request body is required")
		}
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing data after JSON body")
	}
	return nil
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func isValidRawIdempotencyKey(raw string) bool {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// principalScopedIdempotencyKey binds a validated Idempotency-Key to the
// authenticated principal (account, user, subject) via a 64-char hex SHA-256
// digest so callers within the same account cannot replay another user's cached
// private notification response or poison another user's retry with a 404.
func principalScopedIdempotencyKey(principal enforcer.Principal, rawKey string) string {
	h := sha256.New()
	_, _ = h.Write([]byte("notif-idem:v1"))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(principal.AccountID)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(principal.UserID)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(principal.Subject)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(rawKey)))
	return hex.EncodeToString(h.Sum(nil))
}

func withPrincipalScopedIdempotency(r *http.Request, principal enforcer.Principal) *http.Request {
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" || !isValidRawIdempotencyKey(rawKey) {
		return r
	}
	cloned := r.Clone(r.Context())
	cloned.Header.Set(httpx.HeaderIdempotencyKey, principalScopedIdempotencyKey(principal, rawKey))
	return cloned
}

// notificationsServer wraps a base gen.ServerInterface to serve the 5 universal
// notification operations while delegating every other OpenAPI operation to base.
type notificationsServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so all five notification operations are served
// by h while every other operation delegates to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newNotificationsServer(base, h, nil)
	s.resolve()
	return s
}

func newNotificationsServer(base gen.ServerInterface, h *Handler, a *app.App) *notificationsServer {
	if prev, ok := base.(*notificationsServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &notificationsServer{handler: h, base: base, app: a}
}

func (s *notificationsServer) resolve() {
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

func (s *notificationsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *notificationsServer) SendNotification(w http.ResponseWriter, r *http.Request, params gen.SendNotificationParams) {
	s.handler.ServeSendNotification(w, r, params)
}

func (s *notificationsServer) ListNotifications(w http.ResponseWriter, r *http.Request, params gen.ListNotificationsParams) {
	s.handler.ServeListNotifications(w, r, params)
}

func (s *notificationsServer) ListNotificationEndpoints(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeListNotificationEndpoints(w, r)
}

func (s *notificationsServer) GetNotification(w http.ResponseWriter, r *http.Request, notificationId string) {
	s.handler.ServeGetNotification(w, r, notificationId)
}

func (s *notificationsServer) MarkNotificationRead(w http.ResponseWriter, r *http.Request, notificationId string, params gen.MarkNotificationReadParams) {
	s.handler.ServeMarkNotificationRead(w, r, notificationId, params)
}

// WireApp wires the Cloud API universal notification service and all five
// endpoints onto hugo-cloud's API App from `cmd/hugo-cloud/wire.go`.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var store notifstore.Store
	if raw, ok := a.Repos.Lookup(notifstore.RepoKeyStore); ok {
		if s, ok := raw.(notifstore.Store); ok && s != nil {
			store = s
		}
	}

	var coreStore *corestore.Store
	if raw, ok := a.Repos.Lookup("core.store"); ok {
		if s, ok := raw.(*corestore.Store); ok && s != nil {
			coreStore = s
		}
	}

	if store == nil && coreStore != nil && coreStore.DB() != nil {
		if s, err := notifstore.OpenGORM(coreStore.DB(), notifstore.WithClock(a.Clock), notifstore.WithLogger(a.Logger)); err == nil {
			store = s
			a.Repos.Register(notifstore.RepoKeyStore, s)
		}
	}
	if store == nil {
		return
	}

	var pushPort ports.Push
	if raw, ok := a.Repos.Lookup("push.provider"); ok {
		if p, ok := raw.(ports.Push); ok {
			pushPort = p
		}
	}

	svc, err := notify.NewService(notify.Config{
		Store:  store,
		Push:   pushPort,
		Bus:    a.Bus,
		Clock:  a.Clock,
		Logger: a.Logger,
	})
	if err != nil {
		return
	}

	var enf *enforcer.Enforcer
	if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if e, ok := raw.(*enforcer.Enforcer); ok {
			enf = e
		}
	}

	var auditor enforcer.AuditRecorder
	var xTenant CrossTenantLookup
	if x, ok := store.(CrossTenantLookup); ok {
		xTenant = x
	}
	if coreStore != nil && coreStore.DB() != nil {
		if appStore, err := approvals.OpenGORM(coreStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
			auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
		}
	}

	idempRepo := a.Repos.Idempotency
	if idempRepo == nil {
		idempRepo = fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	}

	h := NewHandler(Config{
		Service:           svc,
		Enforcer:          enf,
		Auditor:           auditor,
		CrossTenantLookup: xTenant,
		IdempotencyRepo:   idempRepo,
		Clock:             a.Clock,
		Logger:            a.Logger,
	})

	srv := newNotificationsServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register("notify.service", svc)
	a.Repos.Register("api.notifications.handler", h)
}

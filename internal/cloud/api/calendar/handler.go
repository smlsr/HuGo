// Package calendar implements the REST API handlers, Casbin enforcement,
// idempotency wiring, and composition-root registrars for the six native bot
// calendar operations (`getCalendarNow`, `listCalendarEvents`,
// `createCalendarEvent`, `getCalendarEvent`, `updateCalendarEvent`,
// `cancelCalendarEvent`) defined in `api/openapi/paths/calendar.yaml`
// (CR-018 / CAP-MEM-KV-CALENDAR-02, D-079).
package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	domaincal "github.com/hugo-ai/hugo/internal/calendar"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/routines/local"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storecal "github.com/hugo-ai/hugo/internal/store/calendar"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured slog event name for calendar REST API calls.
	LogEvent = "cap.calendar.api"

	// ServiceRegistryKey registers *domaincal.Service (and collab.CalendarWindow)
	// in cloud app.Repos so downstream pipeline hydrate stages can resolve it.
	ServiceRegistryKey = "calendar.service"

	// StoreRegistryKey registers *storecal.Store in cloud app.Repos.
	StoreRegistryKey = "calendar.store"

	maxJSONBodyBytes = 128 * 1024
)

// Enforcer is the subset of *authzenforcer.Enforcer needed by Handler.
type Enforcer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// Config configures the Calendar REST API Handler.
type Config struct {
	Service           *domaincal.Service
	Enforcer          *authzenforcer.Enforcer
	EnforcerInterface Enforcer
	ResolveEnforcer   func() app.Enforcer
	RefusalAuditor    authzenforcer.AuditRecorder
	IdempotencyRepo   ports.Repo[httpx.IdempotencyRecord]
	Clock             ports.Clock
	Logger            *slog.Logger
	Telemetry         *telemetry.Providers
}

// Handler serves the six Calendar REST API operations against generated
// OpenAPI request/response types.
type Handler struct {
	service           *domaincal.Service
	enforcer          *authzenforcer.Enforcer
	enforcerInterface Enforcer
	resolveEnfFn      func() app.Enforcer
	refusalAuditor    authzenforcer.AuditRecorder
	idempotency       *httpx.IdempotencyMiddleware
	clock             ports.Clock
	logger            *slog.Logger
}

// NewHandler builds a Calendar REST API Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Service == nil {
		return nil, fmt.Errorf("%w: calendar handler requires non-nil Service", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		if cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
			logger = cfg.Telemetry.Logger
		} else {
			logger = slog.New(slog.DiscardHandler)
		}
	}
	var idem *httpx.IdempotencyMiddleware
	if cfg.IdempotencyRepo != nil {
		idem = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.IdempotencyRepo,
			Clock: clk,
		})
	}
	return &Handler{
		service:           cfg.Service,
		enforcer:          cfg.Enforcer,
		enforcerInterface: cfg.EnforcerInterface,
		resolveEnfFn:      cfg.ResolveEnforcer,
		refusalAuditor:    cfg.RefusalAuditor,
		idempotency:       idem,
		clock:             clk,
		logger:            logger,
	}, nil
}

// LocalOperationKeys returns the six calendar operations mounted by this handler.
func LocalOperationKeys() map[gen.OperationKey]struct{} {
	return map[gen.OperationKey]struct{}{
		{Method: http.MethodGet, Path: "/api/v1/calendar/now"}:                      {},
		{Method: http.MethodGet, Path: "/api/v1/calendar/events"}:                   {},
		{Method: http.MethodPost, Path: "/api/v1/calendar/events"}:                  {},
		{Method: http.MethodGet, Path: "/api/v1/calendar/events/{eventId}"}:         {},
		{Method: http.MethodPatch, Path: "/api/v1/calendar/events/{eventId}"}:       {},
		{Method: http.MethodPost, Path: "/api/v1/calendar/events/{eventId}/cancel"}: {},
	}
}

// GetCalendarNow handles GET /api/v1/calendar/now.
func (h *Handler) GetCalendarNow(w http.ResponseWriter, r *http.Request, params gen.GetCalendarNowParams) {
	ctx, principal, accountID, ok := h.authorize(w, r, "getCalendarNow")
	if !ok {
		return
	}

	q := domaincal.NowQuery{
		UserID: strings.TrimPrefix(principal.Subject, "user:"),
	}
	if params.Tz != nil {
		q.TZOverride = *params.Tz
	}
	if params.BotId != nil {
		q.BotID = *params.BotId
	}
	if params.WindowHours != nil {
		q.WindowHours = *params.WindowHours
	}

	snap, err := h.service.Now(ctx, q)
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, "getCalendarNow", true, err)
		return
	}

	resp := toGenCalendarNow(snap)
	h.writeJSON(w, http.StatusOK, resp)
}

// ListCalendarEvents handles GET /api/v1/calendar/events.
func (h *Handler) ListCalendarEvents(w http.ResponseWriter, r *http.Request, params gen.ListCalendarEventsParams) {
	ctx, _, accountID, ok := h.authorize(w, r, "listCalendarEvents")
	if !ok {
		return
	}

	includeProj := true
	if params.IncludeProjected != nil {
		includeProj = *params.IncludeProjected
	}
	q := domaincal.ListEventsQuery{
		From:             params.From,
		To:               params.To,
		IncludeProjected: includeProj,
	}
	if params.BotId != nil {
		q.BotID = *params.BotId
	}
	if params.Kind != nil {
		q.Kind = string(*params.Kind)
	}
	if params.Cursor != nil {
		q.Cursor = string(*params.Cursor)
	}
	if params.Limit != nil {
		q.Limit = int(*params.Limit)
	}

	page, err := h.service.ListEvents(ctx, q)
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, "listCalendarEvents", true, err)
		return
	}

	items := make([]gen.CalendarEvent, len(page.Items))
	for i, it := range page.Items {
		items[i] = toGenCalendarEvent(it)
	}
	nextCur := page.NextCursor
	h.writeJSON(w, http.StatusOK, gen.CalendarEventList{
		Items:      items,
		NextCursor: &nextCur,
	})
}

// CreateCalendarEvent handles POST /api/v1/calendar/events.
func (h *Handler) CreateCalendarEvent(w http.ResponseWriter, r *http.Request, _ gen.CreateCalendarEventParams) {
	ctx, principal, accountID, ok := h.authorize(w, r, "createCalendarEvent")
	if !ok {
		return
	}
	r = r.WithContext(ctx)
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		var body gen.CalendarEventCreateRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		allDay := false
		if body.AllDay != nil {
			allDay = *body.AllDay
		}
		wake := false
		if body.Wake != nil {
			wake = *body.Wake
		}
		var reminds []int
		if body.RemindBeforeMinutes != nil {
			reminds = *body.RemindBeforeMinutes
		}
		var attendees []string
		if body.Attendees != nil {
			attendees = *body.Attendees
		}

		actorKind, actorID := actorFromPrincipal(principal)
		created, err := h.service.CreateEvent(r.Context(), domaincal.CreateEventInput{
			Kind:                 string(body.Kind),
			Title:                body.Title,
			Notes:                body.Notes,
			BotID:                body.BotId,
			StartsAt:             body.StartsAt,
			EndsAt:               body.EndsAt,
			AllDay:               allDay,
			Timezone:             body.Timezone,
			RRule:                body.Rrule,
			Wake:                 wake,
			RemindBeforeMinutes:  reminds,
			Attendees:            attendees,
			LinkedConversationID: body.LinkedConversationId,
			LinkedAssignmentID:   body.LinkedAssignmentId,
			CreatedByKind:        actorKind,
			CreatedByID:          actorID,
		})
		if err != nil {
			h.writeError(w, r, accountID, "createCalendarEvent", false, err)
			return
		}
		h.writeJSON(w, http.StatusCreated, toGenCalendarEvent(created))
	})
}

// GetCalendarEvent handles GET /api/v1/calendar/events/{eventId}.
func (h *Handler) GetCalendarEvent(w http.ResponseWriter, r *http.Request, eventId string) {
	ctx, _, accountID, ok := h.authorize(w, r, "getCalendarEvent")
	if !ok {
		return
	}
	item, err := h.service.GetEvent(ctx, eventId)
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, "getCalendarEvent", true, err)
		return
	}
	h.writeJSON(w, http.StatusOK, toGenCalendarEvent(item))
}

// UpdateCalendarEvent handles PATCH /api/v1/calendar/events/{eventId}.
func (h *Handler) UpdateCalendarEvent(w http.ResponseWriter, r *http.Request, eventId string, _ gen.UpdateCalendarEventParams) {
	ctx, _, accountID, ok := h.authorize(w, r, "updateCalendarEvent")
	if !ok {
		return
	}
	r = r.WithContext(ctx)
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		var body gen.CalendarEventUpdateRequest
		if err := decodeJSONBody(r, &body); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		var statusPtr *string
		if body.Status != nil {
			s := string(*body.Status)
			statusPtr = &s
		}
		updated, err := h.service.UpdateEvent(r.Context(), domaincal.UpdateEventInput{
			ID:                  eventId,
			ExpectedVersion:     body.ExpectedVersion,
			Title:               body.Title,
			Notes:               body.Notes,
			StartsAt:            body.StartsAt,
			EndsAt:              body.EndsAt,
			AllDay:              body.AllDay,
			Timezone:            body.Timezone,
			RRule:               body.Rrule,
			Wake:                body.Wake,
			RemindBeforeMinutes: body.RemindBeforeMinutes,
			Attendees:           body.Attendees,
			Status:              statusPtr,
		})
		if err != nil {
			h.writeError(w, r, accountID, "updateCalendarEvent", false, err)
			return
		}
		h.writeJSON(w, http.StatusOK, toGenCalendarEvent(updated))
	})
}

// CancelCalendarEvent handles POST /api/v1/calendar/events/{eventId}/cancel.
func (h *Handler) CancelCalendarEvent(w http.ResponseWriter, r *http.Request, eventId string, _ gen.CancelCalendarEventParams) {
	ctx, _, accountID, ok := h.authorize(w, r, "cancelCalendarEvent")
	if !ok {
		return
	}
	r = r.WithContext(ctx)
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		var body gen.CalendarCancelRequest
		if r.Body != nil {
			if err := decodeOptionalJSONBody(r, &body); err != nil {
				httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				return
			}
		}
		reason := ""
		if body.Reason != nil {
			reason = *body.Reason
		}
		cancelled, err := h.service.CancelEvent(r.Context(), domaincal.CancelEventInput{
			ID:              eventId,
			ExpectedVersion: body.ExpectedVersion,
			Reason:          reason,
		})
		if err != nil {
			h.writeError(w, r, accountID, "cancelCalendarEvent", false, err)
			return
		}
		h.writeJSON(w, http.StatusOK, toGenCalendarEvent(cancelled))
	})
}

// --- Authorization, validation, and encoding helpers ---

func (h *Handler) authorize(
	w http.ResponseWriter,
	r *http.Request,
	operation string,
) (context.Context, authzenforcer.Principal, string, bool) {
	ctx := r.Context()
	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.Subject) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return nil, authzenforcer.Principal{}, "", false
	}

	accountID := strings.TrimSpace(principal.AccountID)
	if accountID == "" {
		if ctxAcct, hasAcct := ports.AccountFromContext(ctx); hasAcct {
			accountID = strings.TrimSpace(ctxAcct)
		}
	}
	if accountID == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("account context required"))
		return nil, authzenforcer.Principal{}, "", false
	}
	principal.AccountID = accountID

	entry, hasEntry := gen.OperationAuthzTable[operation]
	if !hasEntry {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("operation missing authz metadata"))
		return nil, authzenforcer.Principal{}, "", false
	}

	enf := h.resolveEnforcer()
	if enf == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return nil, authzenforcer.Principal{}, "", false
	}

	allowed, err := enf.Enforce(ctx, principal.Subject, principal.Domain(), entry.Obj, entry.Act)
	if err != nil {
		h.logger.ErrorContext(ctx, LogEvent,
			slog.String("account_id", accountID),
			slog.String("operation", operation),
			slog.String("outcome", "authz_error"),
		)
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return nil, authzenforcer.Principal{}, "", false
	}
	if !allowed {
		h.recordForbiddenRefusal(ctx, principal, operation, entry.Obj, entry.Act)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return nil, authzenforcer.Principal{}, "", false
	}

	return ports.WithAccount(ctx, accountID), principal, accountID, true
}

func (h *Handler) resolveEnforcer() Enforcer {
	if h == nil {
		return nil
	}
	if h.enforcer != nil {
		return h.enforcer
	}
	if !isNilEnforcer(h.enforcerInterface) {
		return h.enforcerInterface
	}
	if h.resolveEnfFn != nil {
		if enf := h.resolveEnfFn(); !isNilEnforcer(enf) {
			return enf
		}
	}
	return nil
}

func (h *Handler) recordForbiddenRefusal(ctx context.Context, p authzenforcer.Principal, op, obj, act string) {
	if h.refusalAuditor == nil {
		return
	}
	_ = h.refusalAuditor.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: p.AccountID,
		Actor:     p.Subject,
		Obj:       obj,
		Act:       act,
		Outcome:   "deny",
	})
}

func (h *Handler) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", httpx.ContentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	if h.idempotency == nil {
		next(w, r)
		return
	}
	h.idempotency.Middleware(next).ServeHTTP(w, r)
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, accountID, op string, isQuery bool, err error) {
	ctx := r.Context()
	var conflictErr *storecal.ConflictError
	var readOnlyErr *storecal.ReadOnlyError
	switch {
	case errors.Is(err, ports.ErrNotFound):
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("not found"))
	case errors.As(err, &conflictErr) || errors.As(err, &readOnlyErr) || errors.Is(err, ports.ErrConflict):
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
	case errors.Is(err, ports.ErrInvalidInput):
		if isQuery {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		} else {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err)
		}
	default:
		h.logger.ErrorContext(ctx, LogEvent,
			slog.String("account_id", accountID),
			slog.String("operation", op),
			slog.String("outcome", "error"),
		)
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("internal server error"))
	}
}

func decodeJSONBody(r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("request body is required")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes+1))
	if err != nil {
		return errors.New("failed to read request body")
	}
	if len(raw) > maxJSONBodyBytes {
		return errors.New("request body exceeds maximum size")
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return errors.New("request body must not be empty")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func decodeOptionalJSONBody(r *http.Request, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes+1))
	if err != nil {
		return errors.New("failed to read request body")
	}
	if len(raw) > maxJSONBodyBytes {
		return errors.New("request body exceeds maximum size")
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func actorFromPrincipal(p authzenforcer.Principal) (string, string) {
	sub := strings.TrimSpace(p.Subject)
	switch {
	case strings.HasPrefix(sub, "bot:"):
		return storecal.ActorBot, strings.TrimPrefix(sub, "bot:")
	case strings.HasPrefix(sub, "user:"):
		return storecal.ActorUser, strings.TrimPrefix(sub, "user:")
	case sub == "":
		return storecal.ActorSystem, "system"
	default:
		return storecal.ActorUser, sub
	}
}

func toGenCalendarNow(snap domaincal.NowSnapshot) gen.CalendarNow {
	c := snap.Clock
	localDate, _ := time.Parse("2006-01-02", c.LocalDate)
	nextBizDate, _ := time.Parse("2006-01-02", c.NextBusinessDay)
	localTime := c.LocalTime
	isoWeek := c.ISOWeek
	isBiz := c.IsBusinessDay
	tzSrc := gen.CalendarNowTimezoneSource(c.APISource)
	ws := snap.WindowStart.UTC()
	we := snap.WindowEnd.UTC()
	upcoming := make([]gen.CalendarEvent, len(snap.Upcoming))
	for i, it := range snap.Upcoming {
		upcoming[i] = toGenCalendarEvent(it)
	}
	return gen.CalendarNow{
		Now:             c.Now.UTC(),
		Timezone:        c.Timezone,
		TimezoneSource:  &tzSrc,
		UtcOffset:       c.UTCOffset,
		LocalDate:       openapi_types.Date{Time: localDate},
		LocalTime:       &localTime,
		DayOfWeek:       c.DayOfWeek,
		IsoWeek:         &isoWeek,
		IsBusinessDay:   &isBiz,
		NextBusinessDay: &openapi_types.Date{Time: nextBizDate},
		WindowStart:     &ws,
		WindowEnd:       &we,
		Upcoming:        &upcoming,
	}
}

func toGenCalendarEvent(it domaincal.TimelineItem) gen.CalendarEvent {
	acct := it.AccountID
	allDay := it.AllDay
	projected := it.Projected
	wake := it.Wake
	ver := it.Version
	src := gen.CalendarEventSource(it.Source)
	trust := gen.PromptVarTrust(it.Trust)

	var reminds *[]int
	if it.RemindBeforeMinutes != nil {
		cp := append([]int(nil), it.RemindBeforeMinutes...)
		reminds = &cp
	} else {
		empty := []int{}
		reminds = &empty
	}
	var attendees *[]string
	if it.Attendees != nil {
		cp := append([]string(nil), it.Attendees...)
		attendees = &cp
	} else {
		empty := []string{}
		attendees = &empty
	}
	var createdByKind *gen.CalendarEventCreatedByKind
	if it.CreatedByKind != "" {
		k := gen.CalendarEventCreatedByKind(it.CreatedByKind)
		createdByKind = &k
	}
	var createdByID *string
	if it.CreatedByID != "" {
		s := it.CreatedByID
		createdByID = &s
	}
	var createdAt *time.Time
	if !it.CreatedAt.IsZero() {
		t := it.CreatedAt.UTC()
		createdAt = &t
	}
	var updatedAt *time.Time
	if !it.UpdatedAt.IsZero() {
		t := it.UpdatedAt.UTC()
		updatedAt = &t
	}

	return gen.CalendarEvent{
		Id:                   it.ID,
		AccountId:            &acct,
		BotId:                it.BotID,
		RoutineId:            it.RoutineID,
		Kind:                 gen.CalendarEventKind(it.Kind),
		Projected:            &projected,
		Title:                it.Title,
		Notes:                it.Notes,
		StartsAt:             it.StartsAt.UTC(),
		EndsAt:               it.EndsAt,
		AllDay:               &allDay,
		Timezone:             it.Timezone,
		Rrule:                it.RRule,
		Wake:                 &wake,
		RemindBeforeMinutes:  reminds,
		Attendees:            attendees,
		Status:               gen.CalendarEventStatus(it.Status),
		Source:               &src,
		Trust:                &trust,
		ExternalRef:          it.ExternalRef,
		LinkedConversationId: it.LinkedConversationID,
		LinkedAssignmentId:   it.LinkedAssignmentID,
		CreatedByKind:        createdByKind,
		CreatedById:          createdByID,
		Version:              &ver,
		CreatedAt:            createdAt,
		UpdatedAt:            updatedAt,
		NextOccurrenceAt:     it.NextOccurrenceAt,
	}
}

// --- ServerInterface decorator & cloud/hugod composition-root wiring ---

type calendarServer struct {
	gen.ServerInterface
	handler *Handler
	app     *app.App
}

// WrapServer wraps base so the six Calendar operations are handled by h.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	return newCalendarServer(base, h, nil)
}

func newCalendarServer(base gen.ServerInterface, h *Handler, a *app.App) *calendarServer {
	if base == nil {
		base = gen.Unimplemented{}
	}
	return &calendarServer{
		ServerInterface: base,
		handler:         h,
		app:             a,
	}
}

func (s *calendarServer) GetCalendarNow(w http.ResponseWriter, r *http.Request, params gen.GetCalendarNowParams) {
	s.handler.GetCalendarNow(w, r, params)
}

func (s *calendarServer) ListCalendarEvents(w http.ResponseWriter, r *http.Request, params gen.ListCalendarEventsParams) {
	s.handler.ListCalendarEvents(w, r, params)
}

func (s *calendarServer) CreateCalendarEvent(w http.ResponseWriter, r *http.Request, params gen.CreateCalendarEventParams) {
	s.handler.CreateCalendarEvent(w, r, params)
}

func (s *calendarServer) GetCalendarEvent(w http.ResponseWriter, r *http.Request, eventId string) {
	s.handler.GetCalendarEvent(w, r, eventId)
}

func (s *calendarServer) UpdateCalendarEvent(w http.ResponseWriter, r *http.Request, eventId string, params gen.UpdateCalendarEventParams) {
	s.handler.UpdateCalendarEvent(w, r, eventId, params)
}

func (s *calendarServer) CancelCalendarEvent(w http.ResponseWriter, r *http.Request, eventId string, params gen.CancelCalendarEventParams) {
	s.handler.CancelCalendarEvent(w, r, eventId, params)
}

func (s *calendarServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
	})
}

func isNilEnforcer(e any) bool {
	if e == nil {
		return true
	}
	rv := reflect.ValueOf(e)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return rv.IsNil()
	}
	return false
}

// WireApp attaches the Calendar store, service (`collab.CalendarWindow`), and
// six REST handlers to hugo-cloud's composition root (`cmd/hugo-cloud/wire_calendar.go`).
func WireApp(a *app.App) {
	if a == nil {
		return
	}
	var (
		calStore       *storecal.Store
		refusalAuditor authzenforcer.AuditRecorder
	)

	if raw, ok := a.Repos.Lookup(StoreRegistryKey); ok && raw != nil {
		if st, ok := raw.(*storecal.Store); ok {
			calStore = st
		}
	}

	if rawCore, ok := a.Repos.Lookup("core.store"); ok && rawCore != nil {
		if cStore, ok := rawCore.(*corestore.Store); ok && cStore != nil && cStore.DB() != nil {
			if calStore == nil {
				dialect := storecal.DialectPostgres
				if cStore.Dialect() == corestore.DialectSQLite {
					dialect = storecal.DialectSQLite
				}
				if st, err := storecal.NewFromGORM(cStore.DB(), dialect, storecal.WithClock(a.Clock), storecal.WithLogger(a.Logger)); err == nil {
					calStore = st
				}
			}
			if appStore, appErr := approvals.OpenGORM(cStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
				refusalAuditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
			}
		}
	}

	if calStore == nil {
		return
	}

	svc, err := domaincal.New(domaincal.Config{
		Store:     calStore,
		Clock:     a.Clock,
		Bus:       a.Bus,
		Logger:    a.Logger,
		Telemetry: a.Telemetry,
	})
	if err != nil {
		return
	}

	a.Repos.Register(StoreRegistryKey, calStore)
	a.Repos.Register(ServiceRegistryKey, svc)

	resolveEnf := func() app.Enforcer {
		if !isNilEnforcer(a.Enforcer) {
			return a.Enforcer
		}
		if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok && rawEnf != nil {
			if e, ok := rawEnf.(app.Enforcer); ok && !isNilEnforcer(e) {
				return e
			}
		}
		return nil
	}

	h, err := NewHandler(Config{
		Service:         svc,
		ResolveEnforcer: resolveEnf,
		RefusalAuditor:  refusalAuditor,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
		Telemetry:       a.Telemetry,
	})
	if err != nil {
		return
	}

	srv := newCalendarServer(a.Server, h, a)
	a.Server = srv
	a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
}

// WireHugod initializes the local SQLite calendar store/service on hugod,
// attaches it as ReminderTicker on hugod's local routine scheduler, and mounts
// the six Calendar API routes behind hugod's local auth middleware.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	st, err := storecal.New(storecal.DialectSQLite, a.Store.DB(), storecal.WithClock(a.Clock), storecal.WithLogger(a.Logger))
	if err != nil {
		return fmt.Errorf("calendar wire hugod: init store: %w", err)
	}
	svc, err := domaincal.New(domaincal.Config{
		Store:     st,
		Clock:     a.Clock,
		Bus:       a.Bus,
		Logger:    a.Logger,
		Telemetry: a.Telemetry,
	})
	if err != nil {
		return fmt.Errorf("calendar wire hugod: init service: %w", err)
	}

	// Hook reminder wake ticking into hugod's local routine scheduler when wired.
	if sched := local.FromApp(a); sched != nil {
		sched.SetReminderTicker(svc)
	}

	h, err := NewHandler(Config{
		Service:           svc,
		EnforcerInterface: hugodEnforcer{app: a},
		Clock:             a.Clock,
		Logger:            a.Logger,
		Telemetry:         a.Telemetry,
	})
	if err != nil {
		return fmt.Errorf("calendar wire hugod: init handler: %w", err)
	}

	implemented := LocalOperationKeys()
	if a.Config.OpenAPISpec != nil {
		planned := gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
		for k := range planned {
			delete(implemented, k)
		}
	}
	if len(implemented) == 0 {
		return nil
	}

	sub := chi.NewRouter()
	wrapper := &gen.ServerInterfaceWrapper{
		Handler: WrapServer(gen.Unimplemented{}, h),
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	}
	sub.Get("/api/v1/calendar/now", wrapper.GetCalendarNow)
	sub.Get("/api/v1/calendar/events", wrapper.ListCalendarEvents)
	sub.Post("/api/v1/calendar/events", wrapper.CreateCalendarEvent)
	sub.Get("/api/v1/calendar/events/{eventId}", wrapper.GetCalendarEvent)
	sub.Patch("/api/v1/calendar/events/{eventId}", wrapper.UpdateCalendarEvent)
	sub.Post("/api/v1/calendar/events/{eventId}/cancel", wrapper.CancelCalendarEvent)

	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx == nil {
				next.ServeHTTP(w, r)
				return
			}
			key := gen.OperationKey{
				Method: strings.ToUpper(r.Method),
				Path:   rctx.RoutePattern(),
			}
			if _, ok := implemented[key]; !ok {
				next.ServeHTTP(w, r)
				return
			}

			var (
				authzEntry gen.OperationAuthz
				hasAuthz   bool
			)
			for _, e := range gen.OperationAuthzTable {
				if strings.EqualFold(e.Method, key.Method) && e.Path == key.Path {
					authzEntry = e
					hasAuthz = true
					break
				}
			}
			if !hasAuthz {
				httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("operation missing authz metadata"))
				return
			}

			dispatch := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ls := localapi.FromApp(a)
				var ident localapi.Identity
				if ls != nil {
					var authErr error
					ident, authErr = ls.Authorize(r.Context(), authzEntry.Obj, authzEntry.Act)
					if authErr != nil {
						writeHugodAuthError(w, r, authErr)
						return
					}
				} else {
					if botapp.TransportFromContext(r.Context()) == botapp.TransportTunnel {
						writeHugodAuthError(w, r, localapi.ErrUnauthenticated)
						return
					}
					var hasIdent bool
					ident, hasIdent = localapi.IdentityFromContext(r.Context())
					if !hasIdent || ident.Transport == botapp.TransportTunnel {
						writeHugodAuthError(w, r, localapi.ErrUnauthenticated)
						return
					}
					if !ident.IsOwner {
						writeHugodAuthError(w, r, localapi.ErrForbidden)
						return
					}
				}
				acct := strings.TrimSpace(ident.AccountID)
				subID := strings.TrimSpace(ident.Actor)
				if acct == "" || subID == "" {
					writeHugodAuthError(w, r, localapi.ErrUnauthenticated)
					return
				}
				p := authzenforcer.Principal{
					Subject:   subID,
					AccountID: acct,
				}
				ctx := authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acct), p)
				sub.ServeHTTP(w, r.WithContext(ctx))
			})

			if _, hasIdent := localapi.IdentityFromContext(r.Context()); hasIdent {
				dispatch.ServeHTTP(w, r)
				return
			}
			if ls := localapi.FromApp(a); ls != nil {
				ls.IdentityMiddleware()(dispatch).ServeHTTP(w, r)
				return
			}
			dispatch.ServeHTTP(w, r)
		})
	})

	return nil
}

type hugodEnforcer struct {
	app *botapp.App
}

func (e hugodEnforcer) Enforce(ctx context.Context, _sub, _dom, obj, act string) (bool, error) {
	if ls := localapi.FromApp(e.app); ls != nil {
		_, err := ls.Authorize(ctx, obj, act)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, localapi.ErrForbidden) || errors.Is(err, localapi.ErrUnauthenticated) {
			return false, nil
		}
		return false, err
	}
	if botapp.TransportFromContext(ctx) == botapp.TransportTunnel {
		return false, nil
	}
	ident, ok := localapi.IdentityFromContext(ctx)
	if !ok || !ident.IsOwner || ident.Transport == botapp.TransportTunnel {
		return false, nil
	}
	return true, nil
}

func writeHugodAuthError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, localapi.ErrUnauthenticated):
		w.Header().Set("WWW-Authenticate", `Bearer realm="hugod"`)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnauthorized),
			Status:  http.StatusUnauthorized,
			Code:    httpx.CodeInvalidCredentials,
			Detail:  "authentication required",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
	case errors.Is(err, localapi.ErrForbidden):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusForbidden),
			Status:  http.StatusForbidden,
			Code:    httpx.CodeForbidden,
			Detail:  "insufficient permissions",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
	default:
		httpx.FromError(w, r, err)
	}
}

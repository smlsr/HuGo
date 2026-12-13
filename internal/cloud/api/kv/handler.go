// Package kv implements the 8 HUGO Cloud & local KV REST API operations
// (`listBotKV`, `getBotKV`, `putBotKV`, `deleteBotKV`, `listAccountKV`,
// `getAccountKV`, `putAccountKV`, `deleteAccountKV`) defined in
// api/openapi/paths/kv.yaml for CAP-MEM-KV-CALENDAR-01 (D-082).
package kv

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
	"reflect"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	domainkv "github.com/hugo-ai/hugo/internal/kv"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storekv "github.com/hugo-ai/hugo/internal/store/kv"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// EventAPIKV is the structured log event name for KV HTTP handlers.
	EventAPIKV = "api.api_kv"

	// ServiceRegistryKey registers the collab.KVSnapshot / *domainkv.Service on App.Repos.
	ServiceRegistryKey = "kv.service"

	// DefaultMaxBodyBytes allows slightly more than 64 KiB JSON body so the
	// handler returns 422 validation_failed for 65537-byte values rather than 413.
	DefaultMaxBodyBytes = 1 << 20
)

var errMalformedJSON = errors.New("malformed json")

// BotChecker verifies that a bot ULID belongs to the caller's tenant account.
type BotChecker interface {
	BotExists(ctx context.Context, botID string) (bool, error)
}

// Config configures a KV HTTP Handler.
type Config struct {
	Service           *domainkv.Service
	Repo              *storekv.Repo
	BotChecker        BotChecker
	Enforcer          *authzenforcer.Enforcer
	EnforcerInterface app.Enforcer
	ResolveEnforcer   func() app.Enforcer
	RefusalAuditor    authzenforcer.AuditRecorder
	IdempotencyRepo   ports.Repo[httpx.IdempotencyRecord]
	Clock             ports.Clock
	Logger            *slog.Logger
	Telemetry         *telemetry.Providers
	MaxBodyBytes      int64
}

// Handler serves the 8 OpenAPI KV operations on gen.ServerInterface.
type Handler struct {
	service           *domainkv.Service
	botChecker        BotChecker
	enforcer          *authzenforcer.Enforcer
	enforcerInterface app.Enforcer
	resolveEnforcerFn func() app.Enforcer
	refusalAuditor    authzenforcer.AuditRecorder
	idempotency       *httpx.IdempotencyMiddleware
	clock             ports.Clock
	logger            *slog.Logger
	maxBodyBytes      int64
}

// NewHandler builds a KV HTTP Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Service == nil {
		if cfg.Repo == nil {
			return nil, fmt.Errorf("%w: kv service or repo is required", ports.ErrInvalidInput)
		}
		svc, err := domainkv.NewService(domainkv.Config{
			Repo:      cfg.Repo,
			Clock:     cfg.Clock,
			Logger:    cfg.Logger,
			Telemetry: cfg.Telemetry,
		})
		if err != nil {
			return nil, err
		}
		cfg.Service = svc
	}
	checker := cfg.BotChecker
	if checker == nil && cfg.Repo != nil {
		checker = cfg.Repo
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	lgr := cfg.Logger
	if lgr == nil {
		lgr = slog.New(slog.DiscardHandler)
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = fakes.NewMemoryRepo[httpx.IdempotencyRecord](func(r httpx.IdempotencyRecord) string { return r.ID })
	}
	return &Handler{
		service:           cfg.Service,
		botChecker:        checker,
		enforcer:          cfg.Enforcer,
		enforcerInterface: cfg.EnforcerInterface,
		resolveEnforcerFn: cfg.ResolveEnforcer,
		refusalAuditor:    cfg.RefusalAuditor,
		idempotency:       httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{Repo: idemRepo, Clock: clk}),
		clock:             clk,
		logger:            lgr,
		maxBodyBytes:      maxBody,
	}, nil
}

// Service returns the backing *domainkv.Service (which implements collab.KVSnapshot).
func (h *Handler) Service() *domainkv.Service { return h.service }

// LocalOperationKeys returns the OpenAPI operation keys implemented by this package.
func LocalOperationKeys() map[gen.OperationKey]struct{} {
	return map[gen.OperationKey]struct{}{
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/kv"}:          {},
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/kv/{key}"}:    {},
		{Method: http.MethodPut, Path: "/api/v1/bots/{botId}/kv/{key}"}:    {},
		{Method: http.MethodDelete, Path: "/api/v1/bots/{botId}/kv/{key}"}: {},
		{Method: http.MethodGet, Path: "/api/v1/kv"}:                       {},
		{Method: http.MethodGet, Path: "/api/v1/kv/{key}"}:                 {},
		{Method: http.MethodPut, Path: "/api/v1/kv/{key}"}:                 {},
		{Method: http.MethodDelete, Path: "/api/v1/kv/{key}"}:              {},
	}
}

// --- Bot-scoped KV endpoints ---

// ListBotKV implements GET /api/v1/bots/{botId}/kv.
func (h *Handler) ListBotKV(w http.ResponseWriter, r *http.Request, botId string, params gen.ListBotKVParams) {
	ctx, principal, accountID, ok := h.authorize(w, r, "listBotKV", http.MethodGet, "/api/v1/bots/{botId}/kv")
	if !ok {
		return
	}
	if !h.ensureBotOwned(w, r.WithContext(ctx), principal, accountID, botId, "kv", "read", "listBotKV") {
		return
	}

	ns, taskSlug, ok := h.parseBotScope(w, r.WithContext(ctx), params.Namespace, params.TaskSlug)
	if !ok {
		return
	}
	limit, err := parseLimitParam(params.Limit)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeInvalidLimit, err)
		return
	}

	page, err := h.service.List(ctx, storekv.ListFilter{
		Namespace:      ns,
		BotID:          botId,
		TaskSlug:       taskSlug,
		Prefix:         derefString(params.Prefix),
		Pinned:         params.Pinned,
		IncludeExpired: derefBool(params.IncludeExpired),
		Cursor:         derefString(params.Cursor),
		Limit:          limit,
	})
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, botId, "listBotKV", err)
		return
	}
	h.writeJSON(w, http.StatusOK, toEntryList(page))
}

// GetBotKV implements GET /api/v1/bots/{botId}/kv/{key}.
func (h *Handler) GetBotKV(w http.ResponseWriter, r *http.Request, botId string, key string, params gen.GetBotKVParams) {
	ctx, principal, accountID, ok := h.authorize(w, r, "getBotKV", http.MethodGet, "/api/v1/bots/{botId}/kv/{key}")
	if !ok {
		return
	}
	if !h.ensureBotOwned(w, r.WithContext(ctx), principal, accountID, botId, "kv", "read", "getBotKV") {
		return
	}
	if !storekv.KeyRegex.MatchString(key) {
		httpx.FromError(w, r.WithContext(ctx), &httpx.FieldError{Field: "/key", Message: "invalid KV key format"})
		return
	}
	ns, taskSlug, ok := h.parseBotScope(w, r.WithContext(ctx), params.Namespace, params.TaskSlug)
	if !ok {
		return
	}

	entry, err := h.service.Get(ctx, storekv.EntryKey{
		Namespace: ns,
		BotID:     botId,
		TaskSlug:  taskSlug,
		Key:       key,
	})
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, botId, "getBotKV", err)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%d"`, entry.Version))
	h.writeJSON(w, http.StatusOK, toGenEntry(entry))
}

// PutBotKV implements PUT /api/v1/bots/{botId}/kv/{key}.
func (h *Handler) PutBotKV(w http.ResponseWriter, r *http.Request, botId string, key string, params gen.PutBotKVParams) {
	ctx, principal, accountID, ok := h.authorize(w, r, "putBotKV", http.MethodPut, "/api/v1/bots/{botId}/kv/{key}")
	if !ok {
		return
	}
	r = r.WithContext(ctx)
	h.runWithIdempotency(w, r, accountID, principal, func(w http.ResponseWriter, r *http.Request) {
		if !h.ensureBotOwned(w, r, principal, accountID, botId, "kv", "write", "putBotKV") {
			return
		}
		if !storekv.KeyRegex.MatchString(key) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/key", Message: "invalid KV key format"})
			return
		}
		ns, taskSlug, ok := h.parseBotScope(w, r, params.Namespace, params.TaskSlug)
		if !ok {
			return
		}

		var body gen.KVPutRequest
		if err := h.decodeStrictJSON(w, r, &body, "value", "value_type"); err != nil {
			h.writeDecodeError(w, r, accountID, botId, "putBotKV", err)
			return
		}

		actorKind, actorID, provenance := actorFromPrincipal(principal)
		entry, err := h.service.Set(r.Context(), domainkv.SetRequest{
			Namespace:       ns,
			BotID:           botId,
			TaskSlug:        taskSlug,
			Key:             key,
			Value:           body.Value,
			ValueType:       string(body.ValueType),
			ExpectedVersion: body.ExpectedVersion,
			Pinned:          derefBool(body.Pinned),
			Provenance:      provenance,
			Tags:            derefStrings(body.Tags),
			TTLSeconds:      body.TtlSeconds,
			ActorKind:       actorKind,
			ActorID:         actorID,
		})
		if err != nil {
			h.writeError(w, r, accountID, botId, "putBotKV", err)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, entry.Version))
		h.writeJSON(w, http.StatusOK, toGenEntry(entry))
	})
}

// DeleteBotKV implements DELETE /api/v1/bots/{botId}/kv/{key}.
func (h *Handler) DeleteBotKV(w http.ResponseWriter, r *http.Request, botId string, key string, params gen.DeleteBotKVParams) {
	ctx, principal, accountID, ok := h.authorize(w, r, "deleteBotKV", http.MethodDelete, "/api/v1/bots/{botId}/kv/{key}")
	if !ok {
		return
	}
	r = r.WithContext(ctx)
	h.runWithIdempotency(w, r, accountID, principal, func(w http.ResponseWriter, r *http.Request) {
		if !h.ensureBotOwned(w, r, principal, accountID, botId, "kv", "write", "deleteBotKV") {
			return
		}
		if !storekv.KeyRegex.MatchString(key) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/key", Message: "invalid KV key format"})
			return
		}
		ns, taskSlug, ok := h.parseBotScope(w, r, params.Namespace, params.TaskSlug)
		if !ok {
			return
		}
		if _, err := h.service.Delete(r.Context(), storekv.EntryKey{
			Namespace: ns,
			BotID:     botId,
			TaskSlug:  taskSlug,
			Key:       key,
		}, nil); err != nil {
			h.writeError(w, r, accountID, botId, "deleteBotKV", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// --- Account-scoped KV endpoints ---

// ListAccountKV implements GET /api/v1/kv.
func (h *Handler) ListAccountKV(w http.ResponseWriter, r *http.Request, params gen.ListAccountKVParams) {
	ctx, _, accountID, ok := h.authorize(w, r, "listAccountKV", http.MethodGet, "/api/v1/kv")
	if !ok {
		return
	}
	limit, err := parseLimitParam(params.Limit)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeInvalidLimit, err)
		return
	}

	page, err := h.service.List(ctx, storekv.ListFilter{
		Namespace:      storekv.NamespaceAccount,
		Prefix:         derefString(params.Prefix),
		Pinned:         params.Pinned,
		IncludeExpired: derefBool(params.IncludeExpired),
		Cursor:         derefString(params.Cursor),
		Limit:          limit,
	})
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, "", "listAccountKV", err)
		return
	}
	h.writeJSON(w, http.StatusOK, toEntryList(page))
}

// GetAccountKV implements GET /api/v1/kv/{key}.
func (h *Handler) GetAccountKV(w http.ResponseWriter, r *http.Request, key string) {
	ctx, _, accountID, ok := h.authorize(w, r, "getAccountKV", http.MethodGet, "/api/v1/kv/{key}")
	if !ok {
		return
	}
	if !storekv.KeyRegex.MatchString(key) {
		httpx.FromError(w, r.WithContext(ctx), &httpx.FieldError{Field: "/key", Message: "invalid KV key format"})
		return
	}
	entry, err := h.service.Get(ctx, storekv.EntryKey{
		Namespace: storekv.NamespaceAccount,
		Key:       key,
	})
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, "", "getAccountKV", err)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%d"`, entry.Version))
	h.writeJSON(w, http.StatusOK, toGenEntry(entry))
}

// PutAccountKV implements PUT /api/v1/kv/{key}.
func (h *Handler) PutAccountKV(w http.ResponseWriter, r *http.Request, key string, _ gen.PutAccountKVParams) {
	ctx, principal, accountID, ok := h.authorize(w, r, "putAccountKV", http.MethodPut, "/api/v1/kv/{key}")
	if !ok {
		return
	}
	r = r.WithContext(ctx)
	h.runWithIdempotency(w, r, accountID, principal, func(w http.ResponseWriter, r *http.Request) {
		if !storekv.KeyRegex.MatchString(key) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/key", Message: "invalid KV key format"})
			return
		}
		var body gen.KVPutRequest
		if err := h.decodeStrictJSON(w, r, &body, "value", "value_type"); err != nil {
			h.writeDecodeError(w, r, accountID, "", "putAccountKV", err)
			return
		}
		actorKind, actorID, provenance := actorFromPrincipal(principal)
		entry, err := h.service.Set(r.Context(), domainkv.SetRequest{
			Namespace:       storekv.NamespaceAccount,
			Key:             key,
			Value:           body.Value,
			ValueType:       string(body.ValueType),
			ExpectedVersion: body.ExpectedVersion,
			Pinned:          derefBool(body.Pinned),
			Provenance:      provenance,
			Tags:            derefStrings(body.Tags),
			TTLSeconds:      body.TtlSeconds,
			ActorKind:       actorKind,
			ActorID:         actorID,
		})
		if err != nil {
			h.writeError(w, r, accountID, "", "putAccountKV", err)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, entry.Version))
		h.writeJSON(w, http.StatusOK, toGenEntry(entry))
	})
}

// DeleteAccountKV implements DELETE /api/v1/kv/{key}.
func (h *Handler) DeleteAccountKV(w http.ResponseWriter, r *http.Request, key string, _ gen.DeleteAccountKVParams) {
	ctx, principal, accountID, ok := h.authorize(w, r, "deleteAccountKV", http.MethodDelete, "/api/v1/kv/{key}")
	if !ok {
		return
	}
	r = r.WithContext(ctx)
	h.runWithIdempotency(w, r, accountID, principal, func(w http.ResponseWriter, r *http.Request) {
		if !storekv.KeyRegex.MatchString(key) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/key", Message: "invalid KV key format"})
			return
		}
		if _, err := h.service.Delete(r.Context(), storekv.EntryKey{
			Namespace: storekv.NamespaceAccount,
			Key:       key,
		}, nil); err != nil {
			h.writeError(w, r, accountID, "", "deleteAccountKV", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// --- Authorization, validation, and encoding helpers ---

func (h *Handler) authorize(
	w http.ResponseWriter,
	r *http.Request,
	operation, method, pathTemplate string,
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

	domain := principal.Domain()
	allowed, err := enf.Enforce(ctx, principal.Subject, domain, entry.Obj, entry.Act)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, accountID, "", operation, "authz_error")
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

func (h *Handler) ensureBotOwned(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID, botID, obj, act, operation string,
) bool {
	if strings.TrimSpace(botID) == "" {
		h.rejectNotFound(w, r, principal, accountID, obj, act, operation)
		return false
	}
	if h.botChecker == nil {
		return true
	}
	exists, err := h.botChecker.BotExists(r.Context(), botID)
	if err != nil {
		h.writeError(w, r, accountID, botID, operation, err)
		return false
	}
	if !exists {
		h.rejectNotFound(w, r, principal, accountID, obj, act, operation)
		return false
	}
	return true
}

func (h *Handler) rejectNotFound(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID, obj, act, operation string,
) {
	if strings.TrimSpace(principal.Subject) != "" {
		authzenforcer.RejectCrossTenant(w, r, principal, obj, act, h.refusalAuditor, h.concreteEnforcer(h.resolveEnforcer()), h.logger)
		return
	}
	h.logEvent(r.Context(), slog.LevelInfo, accountID, "", operation, "not_found")
	httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
}

func (h *Handler) parseBotScope(w http.ResponseWriter, r *http.Request, rawNS *gen.KVBotNamespace, rawTask *string) (string, string, bool) {
	ns := storekv.NamespaceBot
	if rawNS != nil && strings.TrimSpace(string(*rawNS)) != "" {
		ns = strings.TrimSpace(string(*rawNS))
	}
	taskSlug := strings.TrimSpace(derefString(rawTask))
	switch ns {
	case storekv.NamespaceBot:
		if taskSlug != "" {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/task_slug", Message: "task_slug is only valid when namespace=task"})
			return "", "", false
		}
		return ns, "", true
	case storekv.NamespaceTask:
		if !storekv.TaskSlugRegex.MatchString(taskSlug) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/task_slug", Message: "task_slug is required when namespace=task"})
			return "", "", false
		}
		return ns, taskSlug, true
	default:
		httpx.FromError(w, r, &httpx.FieldError{Field: "/namespace", Message: "namespace must be bot or task"})
		return "", "", false
	}
}

func actorFromPrincipal(p authzenforcer.Principal) (kind, id, provenance string) {
	sub := strings.TrimSpace(p.Subject)
	if strings.HasPrefix(sub, "bot:") {
		return storekv.ActorBot, strings.TrimPrefix(sub, "bot:"), storekv.ProvenanceBot
	}
	if strings.HasPrefix(sub, "system:") {
		return storekv.ActorSystem, strings.TrimPrefix(sub, "system:"), storekv.ProvenanceBot
	}
	id = strings.TrimPrefix(sub, "user:")
	if id == "" {
		id = sub
	}
	return storekv.ActorUser, id, storekv.ProvenancePerson
}

func (h *Handler) decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any, requiredKeys ...string) error {
	if r == nil || r.Body == nil {
		return &httpx.FieldError{Field: "", Message: "request body is required"}
	}
	limited := http.MaxBytesReader(w, r.Body, h.maxBodyBytes)
	raw, err := io.ReadAll(limited)
	if err != nil {
		if httpx.IsBodyTooLarge(err) {
			return err
		}
		return fmt.Errorf("%w: %v", errMalformedJSON, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return &httpx.FieldError{Field: "", Message: "request body is required"}
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("%w: %v", errMalformedJSON, err)
	}
	if obj == nil {
		return &httpx.FieldError{Field: "", Message: "request body must be a JSON object"}
	}
	for _, k := range requiredKeys {
		v, ok := obj[k]
		if !ok || len(v) == 0 || strings.TrimSpace(string(v)) == "null" {
			return &httpx.FieldError{Field: "/" + k, Message: k + " is required"}
		}
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", errMalformedJSON, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: unexpected trailing JSON data", errMalformedJSON)
	}
	return nil
}

func (h *Handler) writeDecodeError(w http.ResponseWriter, r *http.Request, accountID, botID, op string, err error) {
	if httpx.IsBodyTooLarge(err) {
		h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, op, "payload_too_large")
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body too large"))
		return
	}
	if errors.Is(err, errMalformedJSON) {
		h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, op, "invalid_json")
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}
	h.writeError(w, r, accountID, botID, op, err)
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, accountID, botID, op string, err error) {
	ctx := r.Context()

	var fve *domainkv.FieldValidationError
	if errors.As(err, &fve) {
		code := fve.Code
		if code == "" {
			code = httpx.CodeValidationFailed
		}
		h.logEvent(ctx, slog.LevelInfo, accountID, botID, op, code)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    code,
			Detail:  fve.Error(),
			Pointer: fve.Field,
			TraceID: httpx.TraceIDFromContext(ctx),
		})
		return
	}

	var ce *storekv.ConflictError
	if errors.As(err, &ce) {
		h.logEvent(ctx, slog.LevelInfo, accountID, botID, op, httpx.CodeConflict)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    httpx.CodeConflict,
			Detail:  ce.Error(),
			Pointer: "/expected_version",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
		return
	}

	switch {
	case errors.Is(err, domainkv.ErrSecretValueRejected):
		h.logEvent(ctx, slog.LevelInfo, accountID, botID, op, domainkv.CodeSecretValueRejected)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    domainkv.CodeSecretValueRejected,
			Detail:  "value appears to contain a secret or credential and was rejected",
			Pointer: "/value",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, storekv.ErrTooLarge):
		h.logEvent(ctx, slog.LevelInfo, accountID, botID, op, httpx.CodeValidationFailed)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "value exceeds maximum encoded size",
			Pointer: "/value",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, storekv.ErrKeyLimitExceeded):
		h.logEvent(ctx, slog.LevelInfo, accountID, botID, op, httpx.CodeConflict)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    httpx.CodeConflict,
			Detail:  "bot KV key limit exceeded",
			Pointer: "/key",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, ports.ErrNotFound):
		h.logEvent(ctx, slog.LevelInfo, accountID, botID, op, httpx.CodeNotFound)
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("kv entry not found"))
	case errors.Is(err, ports.ErrInvalidInput):
		h.logEvent(ctx, slog.LevelInfo, accountID, botID, op, httpx.CodeValidationFailed)
		httpx.FromError(w, r, err)
	default:
		h.logEvent(ctx, slog.LevelError, accountID, botID, op, "internal_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("internal error"))
	}
}

func (h *Handler) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", httpx.ContentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (h *Handler) runWithIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	accountID string,
	principal authzenforcer.Principal,
	fn func(http.ResponseWriter, *http.Request),
) {
	if h.idempotency == nil {
		fn(w, r)
		return
	}
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" {
		fn(w, r)
		return
	}
	if len(rawKey) > httpx.MaxIdempotencyKeyLength {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("Idempotency-Key too long"))
		return
	}
	sum := sha256.New()
	_, _ = fmt.Fprintf(sum, "%s|%s|%s|%s|%s", accountID, principal.Subject, r.Method, r.URL.Path, rawKey)
	scoped := hex.EncodeToString(sum.Sum(nil))
	cloned := r.Clone(r.Context())
	cloned.Header = r.Header.Clone()
	cloned.Header.Set(httpx.HeaderIdempotencyKey, scoped)
	h.idempotency.Middleware(http.HandlerFunc(fn)).ServeHTTP(w, cloned)
}

func (h *Handler) recordForbiddenRefusal(ctx context.Context, principal authzenforcer.Principal, operation, obj, act string) {
	h.logEvent(ctx, slog.LevelWarn, principal.AccountID, "", operation, "forbidden")
	if h.refusalAuditor == nil {
		return
	}
	_ = h.refusalAuditor.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: principal.AccountID,
		Actor:     principal.Subject,
		Obj:       obj,
		Act:       act,
		Operation: operation,
		Target:    obj,
		Outcome:   "deny",
		Reason:    "forbidden",
		Status:    http.StatusForbidden,
	})
}

func (h *Handler) resolveEnforcer() app.Enforcer {
	if h.resolveEnforcerFn != nil {
		if e := h.resolveEnforcerFn(); !isNilEnforcer(e) {
			return e
		}
	}
	if !isNilEnforcer(h.enforcerInterface) {
		return h.enforcerInterface
	}
	if h.enforcer != nil {
		return h.enforcer
	}
	return nil
}

func (h *Handler) concreteEnforcer(e app.Enforcer) *authzenforcer.Enforcer {
	if ce, ok := e.(*authzenforcer.Enforcer); ok {
		return ce
	}
	return h.enforcer
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, botID, op, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, level, EventAPIKV,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("operation", op),
		slog.String("outcome", outcome),
	)
}

func toGenEntry(e storekv.Entry) gen.KVEntry {
	var val any
	dec := json.NewDecoder(strings.NewReader(string(e.Value)))
	dec.UseNumber()
	_ = dec.Decode(&val)

	pinned := e.Pinned
	tainted := e.Tainted
	size := e.SizeBytes
	prov := gen.KVProvenance(e.Provenance)
	actorKind := gen.KVEntryUpdatedByKind(e.UpdatedByKind)
	actorID := e.UpdatedByID
	createdAt := e.CreatedAt.UTC()
	updatedAt := e.UpdatedAt.UTC()
	tags := e.TagList()
	if tags == nil {
		tags = []string{}
	}

	out := gen.KVEntry{
		Namespace:     gen.KVNamespace(e.Namespace),
		Key:           e.Key,
		Value:         val,
		ValueType:     gen.KVValueType(e.ValueType),
		Version:       e.Version,
		Pinned:        &pinned,
		Provenance:    &prov,
		Tainted:       &tainted,
		Tags:          &tags,
		SizeBytes:     &size,
		TtlSeconds:    e.TTLSeconds,
		ExpiresAt:     e.ExpiresAt,
		UpdatedByKind: &actorKind,
		UpdatedById:   &actorID,
		CreatedAt:     &createdAt,
		UpdatedAt:     &updatedAt,
	}
	if e.BotID != "" {
		b := e.BotID
		out.BotId = &b
	}
	if e.TaskSlug != "" {
		ts := e.TaskSlug
		out.TaskSlug = &ts
	}
	return out
}

func toEntryList(page storekv.ListPage) gen.KVEntryList {
	items := make([]gen.KVEntry, 0, len(page.Items))
	for _, e := range page.Items {
		items = append(items, toGenEntry(e))
	}
	next := page.NextCursor
	return gen.KVEntryList{
		Items:      items,
		NextCursor: &next,
	}
}

func parseLimitParam(lim *gen.Limit) (int, error) {
	if lim == nil {
		return storekv.DefaultPageLimit, nil
	}
	v := int(*lim)
	if v < 1 || v > storekv.MaxPageLimit {
		return 0, fmt.Errorf("limit must be between 1 and %d", storekv.MaxPageLimit)
	}
	return v, nil
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefBool(p *bool) bool {
	if p == nil {
		return false
	}
	return *p
}

func derefStrings(p *[]string) []string {
	if p == nil {
		return nil
	}
	return *p
}

func isNilEnforcer(e app.Enforcer) bool {
	if e == nil {
		return true
	}
	rv := reflect.ValueOf(e)
	return rv.Kind() == reflect.Ptr && rv.IsNil()
}

// --- gen.ServerInterface composition wrapper & WireApp / WireHugod ---

type kvServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

// WrapServer wraps base with the 8 KV OpenAPI operations served by h.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newKVServer(base, h, nil)
	s.resolve()
	return s
}

func newKVServer(base gen.ServerInterface, h *Handler, a *app.App) *kvServer {
	if prev, ok := base.(*kvServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &kvServer{handler: h, base: base, app: a}
}

func (s *kvServer) resolve() {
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

func (s *kvServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *kvServer) ListBotKV(w http.ResponseWriter, r *http.Request, botId string, params gen.ListBotKVParams) {
	s.handler.ListBotKV(w, r, botId, params)
}

func (s *kvServer) GetBotKV(w http.ResponseWriter, r *http.Request, botId string, key string, params gen.GetBotKVParams) {
	s.handler.GetBotKV(w, r, botId, key, params)
}

func (s *kvServer) PutBotKV(w http.ResponseWriter, r *http.Request, botId string, key string, params gen.PutBotKVParams) {
	s.handler.PutBotKV(w, r, botId, key, params)
}

func (s *kvServer) DeleteBotKV(w http.ResponseWriter, r *http.Request, botId string, key string, params gen.DeleteBotKVParams) {
	s.handler.DeleteBotKV(w, r, botId, key, params)
}

func (s *kvServer) ListAccountKV(w http.ResponseWriter, r *http.Request, params gen.ListAccountKVParams) {
	s.handler.ListAccountKV(w, r, params)
}

func (s *kvServer) GetAccountKV(w http.ResponseWriter, r *http.Request, key string) {
	s.handler.GetAccountKV(w, r, key)
}

func (s *kvServer) PutAccountKV(w http.ResponseWriter, r *http.Request, key string, params gen.PutAccountKVParams) {
	s.handler.PutAccountKV(w, r, key, params)
}

func (s *kvServer) DeleteAccountKV(w http.ResponseWriter, r *http.Request, key string, params gen.DeleteAccountKVParams) {
	s.handler.DeleteAccountKV(w, r, key, params)
}

// WireApp registers the KV store, collab.KVSnapshot service, and 8 KV REST API
// handlers on hugo-cloud's API App.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var (
		kvStore        *storekv.Store
		refusalAuditor authzenforcer.AuditRecorder
	)

	if raw, ok := a.Repos.Lookup(storekv.RepoNameStore); ok && raw != nil {
		if st, ok := raw.(*storekv.Store); ok {
			kvStore = st
		}
	}

	if rawCore, ok := a.Repos.Lookup("core.store"); ok && rawCore != nil {
		if cStore, ok := rawCore.(*corestore.Store); ok && cStore != nil && cStore.DB() != nil {
			if kvStore == nil {
				dialect := storekv.DialectPostgres
				if cStore.Dialect() == corestore.DialectSQLite {
					dialect = storekv.DialectSQLite
				}
				if st, err := storekv.NewFromGORM(cStore.DB(), dialect, storekv.WithClock(a.Clock), storekv.WithLogger(a.Logger)); err == nil {
					kvStore = st
				}
			}
			if appStore, appErr := approvals.OpenGORM(cStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
				refusalAuditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
			}
		}
	}

	if kvStore == nil {
		return
	}

	svc, err := domainkv.NewService(domainkv.Config{
		Repo:      kvStore.Entries(),
		Clock:     a.Clock,
		Bus:       a.Bus,
		Logger:    a.Logger,
		Telemetry: a.Telemetry,
		DeviceID:  "cloud",
	})
	if err != nil {
		return
	}

	a.Repos.Register(storekv.RepoNameStore, kvStore)
	a.Repos.Register(storekv.RepoNameEntries, kvStore.Entries())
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
		Repo:            kvStore.Entries(),
		BotChecker:      kvStore.Entries(),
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

	srv := newKVServer(a.Server, h, a)
	a.Server = srv
	a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
}

// WireHugod initializes the local SQLite KV store/service on hugod and mounts
// the 8 KV API routes behind hugod's local auth middleware.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	st, err := storekv.New(storekv.DialectSQLite, a.Store.DB(), storekv.WithClock(a.Clock), storekv.WithLogger(a.Logger))
	if err != nil {
		return fmt.Errorf("kv wire hugod: init store: %w", err)
	}
	svc, err := domainkv.NewService(domainkv.Config{
		Repo:      st.Entries(),
		Clock:     a.Clock,
		Bus:       a.Bus,
		Logger:    a.Logger,
		Telemetry: a.Telemetry,
		DeviceID:  "hugod",
	})
	if err != nil {
		return fmt.Errorf("kv wire hugod: init service: %w", err)
	}

	h, err := NewHandler(Config{
		Service:           svc,
		Repo:              st.Entries(),
		BotChecker:        st.Entries(),
		EnforcerInterface: hugodEnforcer{app: a},
		Clock:             a.Clock,
		Logger:            a.Logger,
		Telemetry:         a.Telemetry,
	})
	if err != nil {
		return fmt.Errorf("kv wire hugod: init handler: %w", err)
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
			httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/query",
				Message: err.Error(),
			})
		},
	}
	sub.Get("/api/v1/bots/{botId}/kv", wrapper.ListBotKV)
	sub.Get("/api/v1/bots/{botId}/kv/{key}", wrapper.GetBotKV)
	sub.Put("/api/v1/bots/{botId}/kv/{key}", wrapper.PutBotKV)
	sub.Delete("/api/v1/bots/{botId}/kv/{key}", wrapper.DeleteBotKV)
	sub.Get("/api/v1/kv", wrapper.ListAccountKV)
	sub.Get("/api/v1/kv/{key}", wrapper.GetAccountKV)
	sub.Put("/api/v1/kv/{key}", wrapper.PutAccountKV)
	sub.Delete("/api/v1/kv/{key}", wrapper.DeleteAccountKV)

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

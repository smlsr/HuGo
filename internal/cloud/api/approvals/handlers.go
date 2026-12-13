// Package approvals implements the HUGO Cloud API and bot-side command appliers
// for the three approval operations defined in api/openapi/paths/approvals.yaml:
//   - GET  /api/v1/approvals                   (listApprovals)
//   - GET  /api/v1/approvals/{approvalId}      (getApproval)
//   - POST /api/v1/approvals/{approvalId}/answer (answerApproval)
//
// Reads are served from the cloud PostgreSQL copy scoped by account so they
// continue to work while a bot device is offline. Writes enforce Casbin
// authorization, DOMAIN-FLOWS.md F2 human-only approval answers, and F4
// live-forward with offline command queueing (202 Accepted) or 503 bot_offline.
package approvals

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for API-APPROVALS.
	LogEvent = "api.api_approvals"

	// CmdApprovalAnswer is the per-device command type enqueued when answering
	// an approval card while the target bot device is offline (DOMAIN-FLOWS.md F4).
	CmdApprovalAnswer = "approval.answer"

	// HeaderCommandCSeq carries the monotonic per-device command sequence number
	// on 202 Accepted queued responses.
	HeaderCommandCSeq = "X-Hugo-Command-CSeq"

	// HeaderActor is forwarded over tunnel streams with the authenticated human subject.
	HeaderActor = "X-Hugo-Actor"

	// HeaderAccount is forwarded over tunnel streams with the authenticated account ID.
	HeaderAccount = "X-Hugo-Account"

	// HeaderScopes is forwarded over tunnel streams with the granted approval scope.
	HeaderScopes = "X-Hugo-Scopes"

	// DefaultServiceName is the default service label for cloud approval handlers.
	DefaultServiceName = "hugo-cloud"

	maxApprovalIDLen      = 26
	maxNoteLen            = 1000
	maxForwardBody        = 1 << 20
	defaultMaxIdemEntries = 4096
)

// Authorizer evaluates a Casbin authorization tuple (sub, dom, obj, act).
// Satisfied by *enforcer.Enforcer, app.Enforcer, and test fakes.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// AuditEntry describes a pre-effect or refusal audit row written to the
// account's hash-chained audit log.
type AuditEntry struct {
	Actor   string
	BotID   string
	RunID   string
	Action  string
	Kind    string
	Target  string
	RuleID  string
	Outcome string
}

// AuditRecorder appends fail-closed audit rows to the account's hash-chained log.
type AuditRecorder interface {
	Record(ctx context.Context, entry AuditEntry) error
}

// AuditChainRecorder adapts *approvalsstore.AuditChain to AuditRecorder.
type AuditChainRecorder struct {
	chain *approvalsstore.AuditChain
}

// NewAuditChainRecorder wraps chain as an AuditRecorder.
func NewAuditChainRecorder(chain *approvalsstore.AuditChain) *AuditChainRecorder {
	if chain == nil {
		return nil
	}
	return &AuditChainRecorder{chain: chain}
}

// Record appends entry to the underlying hash-chained audit log.
func (r *AuditChainRecorder) Record(ctx context.Context, entry AuditEntry) error {
	if r == nil || r.chain == nil {
		return nil
	}
	ev := approvalsstore.AuditEvent{
		Actor:   entry.Actor,
		Action:  entry.Action,
		Outcome: entry.Outcome,
	}
	if s := strings.TrimSpace(entry.BotID); s != "" {
		ev.BotID = &s
	}
	if s := strings.TrimSpace(entry.RunID); s != "" {
		ev.RunID = &s
	}
	if s := strings.TrimSpace(entry.Kind); s != "" {
		ev.Kind = &s
	}
	if s := strings.TrimSpace(entry.Target); s != "" {
		ev.Target = &s
	}
	if s := strings.TrimSpace(entry.RuleID); s != "" {
		ev.RuleID = &s
	}
	_, err := r.chain.Append(ctx, ev)
	return err
}

// DeviceTarget identifies the bot and active device owning an approval card.
type DeviceTarget struct {
	BotID    string
	DeviceID string
}

// DeviceResolver resolves the target bot and device ID for an approval card.
type DeviceResolver func(ctx context.Context, approval approvalsstore.Approval) (DeviceTarget, error)

// Config configures the cloud approvals HTTP / strict-server Handler.
type Config struct {
	// Repo reads account-scoped approvals from the cloud database copy.
	Repo ports.ApprovalRepo[approvalsstore.Approval]

	// Enforcer evaluates Casbin policies (approval:read / approval:answer).
	// Required in cloud mode (!LocalMode); when nil in cloud mode requests fail
	// closed with 503 Service Unavailable.
	Enforcer Authorizer

	// LocalMode enables hugod local-owner loopback authorization fallback when
	// Enforcer is nil and the request carries a verified local-owner Identity.
	// Cloud handlers MUST leave LocalMode false (default).
	LocalMode bool

	// Audit records fail-closed audit rows for untrusted/bot refusals,
	// cross-tenant denials, and queued approval answers.
	Audit AuditRecorder

	// Forwarder proxies live answerApproval requests to a connected bot device.
	Forwarder ports.Forwarder

	// Commands enqueues ordered per-device commands when the bot is offline.
	Commands ports.Commands

	// Bus optionally publishes cross-replica wake notifications when cloud-hosted
	// approval cards are answered.
	Bus ports.Bus

	// Runs optionally resolves approval.RunID -> bot_id when detail omits bot_id.
	Runs ports.RunRepo[botsstore.Run]

	// Leases optionally resolves bot_id -> active device_id for forwarding/queueing.
	Leases ports.BotLeaseRepo[devicesstore.BotLease]

	// DeviceResolver overrides the default detail/run/lease target resolution.
	DeviceResolver DeviceResolver

	// Clock provides deterministic UTC timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger emits structured api.api_approvals logs. Defaults to discard.
	Logger *slog.Logger

	// Tracer emits OpenTelemetry spans. Defaults to the global tracer.
	Tracer trace.Tracer

	// ApprovalsCounter records the catalog hugo.approvals counter (kind, answer).
	ApprovalsCounter telemetry.Int64Counter

	// ServiceName names the emitting service in structured logs. Defaults to hugo-cloud.
	ServiceName string

	// IdempotencyTTL bounds cached Idempotency-Key responses. Defaults to 24h.
	IdempotencyTTL time.Duration

	// IdempotencyMaxEntries bounds the in-memory idempotency cache size.
	// Defaults to 4096.
	IdempotencyMaxEntries int
}

type idemAcquireState int

const (
	idemLeader idemAcquireState = iota
	idemHit
	idemConflict
)

type idemSlot[T any] struct {
	bodyHash  string
	done      chan struct{}
	completed bool
	resp      T
	expires   time.Time
}

type idemLease[T any] struct {
	store *idempotencyStore[T]
	key   string
	slot  *idemSlot[T]
	done  bool
}

func (l *idemLease[T]) commit(resp T) {
	if l == nil || l.done {
		return
	}
	l.done = true
	l.store.commit(l.key, l.slot, resp)
}

func (l *idemLease[T]) abort() {
	if l == nil || l.done {
		return
	}
	l.done = true
	l.store.abort(l.key, l.slot)
}

// idempotencyStore coordinates concurrent in-flight requests per cache key
// and stores completed responses with TTL expiration and a hard entry cap.
type idempotencyStore[T any] struct {
	mu         sync.Mutex
	clock      ports.Clock
	ttl        time.Duration
	maxEntries int
	entries    map[string]*idemSlot[T]
}

func newIdempotencyStore[T any](clock ports.Clock, ttl time.Duration, maxEntries int) *idempotencyStore[T] {
	if clock == nil {
		clock = ports.RealClock{}
	}
	if ttl <= 0 {
		ttl = httpx.DefaultIdempotencyTTL
	}
	if maxEntries <= 0 {
		maxEntries = defaultMaxIdemEntries
	}
	return &idempotencyStore[T]{
		clock:      clock,
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[string]*idemSlot[T]),
	}
}

func (s *idempotencyStore[T]) acquire(ctx context.Context, cacheKey, bodyHash string) (T, idemAcquireState, *idemLease[T], error) {
	var zero T
	for {
		now := s.clock.Now().UTC()
		s.mu.Lock()
		s.evictExpiredLocked(now)

		if existing, ok := s.entries[cacheKey]; ok {
			if existing.completed {
				if existing.bodyHash != bodyHash {
					s.mu.Unlock()
					return zero, idemConflict, nil, nil
				}
				resp := existing.resp
				s.mu.Unlock()
				return resp, idemHit, nil, nil
			}
			// Another goroutine is executing this exact key right now.
			if existing.bodyHash != bodyHash {
				s.mu.Unlock()
				return zero, idemConflict, nil, nil
			}
			waitCh := existing.done
			s.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return zero, idemLeader, nil, ctx.Err()
			}
		}

		s.enforceCapLocked(s.maxEntries - 1)
		slot := &idemSlot[T]{
			bodyHash: bodyHash,
			done:     make(chan struct{}),
		}
		s.entries[cacheKey] = slot
		s.mu.Unlock()
		return zero, idemLeader, &idemLease[T]{store: s, key: cacheKey, slot: slot}, nil
	}
}

func (s *idempotencyStore[T]) commit(cacheKey string, slot *idemSlot[T], resp T) {
	now := s.clock.Now().UTC()
	s.mu.Lock()
	if cur, ok := s.entries[cacheKey]; ok && cur == slot {
		slot.resp = resp
		slot.completed = true
		slot.expires = now.Add(s.ttl)
	}
	s.evictExpiredLocked(now)
	s.enforceCapLocked(s.maxEntries)
	s.mu.Unlock()
	close(slot.done)
}

func (s *idempotencyStore[T]) abort(cacheKey string, slot *idemSlot[T]) {
	s.mu.Lock()
	if cur, ok := s.entries[cacheKey]; ok && cur == slot {
		delete(s.entries, cacheKey)
	}
	s.mu.Unlock()
	close(slot.done)
}

func (s *idempotencyStore[T]) evictExpiredLocked(now time.Time) {
	for k, slot := range s.entries {
		if slot.completed && !slot.expires.IsZero() && now.After(slot.expires) {
			delete(s.entries, k)
		}
	}
}

func (s *idempotencyStore[T]) enforceCapLocked(limit int) {
	if limit < 0 {
		limit = 0
	}
	for len(s.entries) > limit {
		var oldestKey string
		var oldestExp time.Time
		found := false
		for k, slot := range s.entries {
			if !slot.completed {
				continue
			}
			if !found || slot.expires.Before(oldestExp) {
				oldestKey = k
				oldestExp = slot.expires
				found = true
			}
		}
		if !found {
			break
		}
		delete(s.entries, oldestKey)
	}
}

func (s *idempotencyStore[T]) size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func buildIdemCacheKey(accountID, principalScope, method, path, key string) string {
	return accountID + "\x00" + principalScope + "\x00" + method + "\x00" + path + "\x00" + key
}

func principalIdemScope(p enforcer.Principal) string {
	if uid := strings.TrimSpace(p.UserID); uid != "" {
		return "user:" + uid
	}
	if sub := strings.TrimSpace(p.Subject); sub != "" {
		return sub
	}
	return "anonymous"
}

// Handler implements the strict-server and net/http handlers for listApprovals,
// getApproval, and answerApproval.
type Handler struct {
	repo             ports.ApprovalRepo[approvalsstore.Approval]
	enforcer         Authorizer
	localMode        bool
	audit            AuditRecorder
	forwarder        ports.Forwarder
	commands         ports.Commands
	bus              ports.Bus
	runs             ports.RunRepo[botsstore.Run]
	leases           ports.BotLeaseRepo[devicesstore.BotLease]
	deviceResolver   DeviceResolver
	clock            ports.Clock
	logger           *slog.Logger
	tracer           trace.Tracer
	approvalsCounter telemetry.Int64Counter
	serviceName      string
	idemStore        *idempotencyStore[gen.AnswerApprovalResponseObject]
}

// NewHandler constructs a cloud approvals Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Repo == nil {
		return nil, fmt.Errorf("%w: approvals repo must not be nil", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer("github.com/hugo-ai/hugo/internal/cloud/api/approvals")
	}
	svc := strings.TrimSpace(cfg.ServiceName)
	if svc == "" {
		svc = DefaultServiceName
	}
	return &Handler{
		repo:             cfg.Repo,
		enforcer:         cfg.Enforcer,
		localMode:        cfg.LocalMode,
		audit:            cfg.Audit,
		forwarder:        cfg.Forwarder,
		commands:         cfg.Commands,
		bus:              cfg.Bus,
		runs:             cfg.Runs,
		leases:           cfg.Leases,
		deviceResolver:   cfg.DeviceResolver,
		clock:            clk,
		logger:           logger,
		tracer:           tracer,
		approvalsCounter: cfg.ApprovalsCounter,
		serviceName:      svc,
		idemStore:        newIdempotencyStore[gen.AnswerApprovalResponseObject](clk, cfg.IdempotencyTTL, cfg.IdempotencyMaxEntries),
	}, nil
}

type requestURLContextKey struct{}

func withRequestURL(ctx context.Context, u *url.URL) context.Context {
	if u == nil {
		return ctx
	}
	cp := *u
	return context.WithValue(ctx, requestURLContextKey{}, &cp)
}

func requestURLFromContext(ctx context.Context) *url.URL {
	if ctx == nil {
		return nil
	}
	u, _ := ctx.Value(requestURLContextKey{}).(*url.URL)
	return u
}

// ListApprovals implements GET /api/v1/approvals using generated OpenAPI types.
func (h *Handler) ListApprovals(ctx context.Context, req gen.ListApprovalsRequestObject) (gen.ListApprovalsResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "api.approvals.list")
	defer span.End()

	principal, acctID, authResp := h.authorizeList(ctx)
	if authResp != nil {
		return authResp, nil
	}

	opts := ports.ListOpts{
		Limit:  httpx.DefaultLimit,
		Filter: map[string]string{},
	}
	if req.Params.Limit != nil {
		lim := int(*req.Params.Limit)
		if lim < 1 || lim > httpx.MaxLimit {
			h.log(ctx, slog.LevelInfo, acctID, "", "", "validation_failed")
			return listProblemResp(http.StatusUnprocessableEntity,
				validationProblem(ctx, "/limit", fmt.Sprintf("limit must be between 1 and %d", httpx.MaxLimit)),
			), nil
		}
		opts.Limit = lim
	}
	if req.Params.Cursor != nil {
		cur := strings.TrimSpace(string(*req.Params.Cursor))
		if cur != "" {
			if _, err := base64.RawURLEncoding.DecodeString(cur); err != nil {
				h.log(ctx, slog.LevelInfo, acctID, "", "", "validation_failed")
				return listProblemResp(http.StatusUnprocessableEntity,
					validationProblem(ctx, "/cursor", "cursor is malformed"),
				), nil
			}
			opts.Cursor = cur
		}
	}
	if req.Params.Status != nil {
		st := strings.TrimSpace(string(*req.Params.Status))
		if st != "" {
			if !isValidApprovalStatus(st) {
				h.log(ctx, slog.LevelInfo, acctID, "", "", "validation_failed")
				return listProblemResp(http.StatusUnprocessableEntity,
					validationProblem(ctx, "/status", "status must be one of open, answered, expired, cancelled"),
				), nil
			}
			opts.Filter["status"] = st
		}
	}
	if req.Params.Kind != nil {
		k := strings.TrimSpace(string(*req.Params.Kind))
		if k != "" {
			if !isValidActionKind(k) {
				h.log(ctx, slog.LevelInfo, acctID, "", "", "validation_failed")
				return listProblemResp(http.StatusUnprocessableEntity,
					validationProblem(ctx, "/kind", "kind is not a valid policy action kind"),
				), nil
			}
			opts.Filter["kind"] = k
		}
	}
	if req.Params.RunId != nil {
		rid := strings.TrimSpace(*req.Params.RunId)
		if rid != "" {
			if len(rid) > maxApprovalIDLen {
				h.log(ctx, slog.LevelInfo, acctID, "", "", "validation_failed")
				return listProblemResp(http.StatusUnprocessableEntity,
					validationProblem(ctx, "/run_id", "run_id exceeds maximum length of 26 characters"),
				), nil
			}
			opts.Filter["run_id"] = rid
		}
	}

	acctCtx := ports.WithAccount(ctx, acctID)
	page, err := h.repo.List(acctCtx, opts)
	if err != nil {
		if errors.Is(err, ports.ErrInvalidInput) {
			h.log(ctx, slog.LevelInfo, acctID, "", "", "validation_failed")
			return listProblemResp(http.StatusUnprocessableEntity,
				validationProblem(ctx, "/cursor", "invalid list parameter"),
			), nil
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_approvals_failed")
		h.log(ctx, slog.LevelError, acctID, "", "", "store_error")
		return listProblemResp(http.StatusInternalServerError,
			problemResp(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to list approvals"),
		), nil
	}

	items := make([]gen.Approval, 0, len(page.Items))
	for _, rec := range page.Items {
		items = append(items, toGenApproval(rec))
	}

	resp := gen.ListApprovals200JSONResponse{
		Headers: gen.ListApprovals200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
		if link := buildNextLinkHeader(requestURLFromContext(ctx), next); link != "" {
			resp.Headers.Link = &link
		}
	}

	_ = principal
	h.log(ctx, slog.LevelInfo, acctID, "", "", "listed")
	return resp, nil
}

// GetApproval implements GET /api/v1/approvals/{approvalId} using generated OpenAPI types.
func (h *Handler) GetApproval(ctx context.Context, req gen.GetApprovalRequestObject) (gen.GetApprovalResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "api.approvals.get")
	defer span.End()

	principal, acctID, authResp := h.authorizeGet(ctx)
	if authResp != nil {
		return authResp, nil
	}

	id := strings.TrimSpace(req.ApprovalId)
	if id == "" || len(id) > maxApprovalIDLen || strings.ContainsAny(id, " \t\r\n") {
		h.log(ctx, slog.LevelInfo, acctID, "", "", "validation_failed")
		return getProblemResp(http.StatusUnprocessableEntity,
			validationProblem(ctx, "/approvalId", "approvalId must be a non-empty identifier of at most 26 characters"),
		), nil
	}

	acctCtx := ports.WithAccount(ctx, acctID)
	rec, err := h.repo.Get(acctCtx, id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.recordRefusalAudit(acctCtx, principal, "", "", "approval.read", "not_found")
			h.log(ctx, slog.LevelInfo, acctID, "", "", "not_found")
			return getProblemResp(http.StatusNotFound,
				problemResp(ctx, http.StatusNotFound, httpx.CodeNotFound, "approval not found"),
			), nil
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "get_approval_failed")
		h.log(ctx, slog.LevelError, acctID, "", "", "store_error")
		return getProblemResp(http.StatusInternalServerError,
			problemResp(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load approval"),
		), nil
	}

	botID, _ := extractDetailBotAndDevice(rec.Detail)
	h.log(ctx, slog.LevelInfo, acctID, botID, rec.RunID, "fetched")
	return gen.GetApproval200JSONResponse{
		Body: toGenApproval(rec),
		Headers: gen.GetApproval200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}, nil
}

// AnswerApproval implements POST /api/v1/approvals/{approvalId}/answer using
// generated OpenAPI types.
func (h *Handler) AnswerApproval(ctx context.Context, req gen.AnswerApprovalRequestObject) (gen.AnswerApprovalResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "api.approvals.answer")
	defer span.End()

	principal, acctID, authResp := h.authorizeAnswer(ctx)
	if authResp != nil {
		return authResp, nil
	}

	id := strings.TrimSpace(req.ApprovalId)
	if id == "" || len(id) > maxApprovalIDLen || strings.ContainsAny(id, " \t\r\n") {
		h.log(ctx, slog.LevelInfo, acctID, "", "", "validation_failed")
		return answerProblemResp(http.StatusUnprocessableEntity,
			validationProblem(ctx, "/approvalId", "approvalId must be a non-empty identifier of at most 26 characters"),
		), nil
	}

	acctCtx := ports.WithAccount(ctx, acctID)

	// Enforce DOMAIN-FLOWS.md F2 human-only approval answer invariant BEFORE
	// forwarding or queueing. Untrusted/bot/tainted actors or payload markers
	// are always rejected fail-closed with an audit row.
	if untrusted, reason := isUntrustedPrincipalOrBody(principal, req.Body); untrusted {
		if auditErr := h.recordAuditFailClosed(acctCtx, AuditEntry{
			Actor:   safeActorID(principal),
			Action:  "approval.answer",
			Target:  id,
			Outcome: "denied_untrusted",
		}); auditErr != nil {
			h.log(ctx, slog.LevelError, acctID, "", "", "audit_unavailable")
			return answerProblemResp(http.StatusServiceUnavailable,
				problemResp(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "audit log unavailable"),
			), nil
		}
		h.log(ctx, slog.LevelWarn, acctID, "", "", "denied_untrusted")
		_ = reason
		return answerProblemResp(http.StatusForbidden,
			problemResp(ctx, http.StatusForbidden, httpx.CodeForbidden, "only a human may answer an approval card"),
		), nil
	}

	parsed, valErr := parseAndValidateAnswerBody(req.Body)
	if valErr != nil {
		h.log(ctx, slog.LevelInfo, acctID, "", "", "validation_failed")
		return answerProblemResp(http.StatusUnprocessableEntity,
			validationProblem(ctx, valErr.pointer, valErr.message),
		), nil
	}

	idemKey := ""
	if req.Params.IdempotencyKey != nil {
		idemKey = strings.TrimSpace(string(*req.Params.IdempotencyKey))
		if len(idemKey) > httpx.MaxIdempotencyKeyLength {
			h.log(ctx, slog.LevelInfo, acctID, "", "", "validation_failed")
			return answerProblemResp(http.StatusUnprocessableEntity,
				validationProblem(ctx, "/Idempotency-Key", fmt.Sprintf("Idempotency-Key exceeds maximum length of %d bytes", httpx.MaxIdempotencyKeyLength)),
			), nil
		}
	}

	bodyHash := hashAnswerRequest(id, parsed.answer, parsed.note)
	var lease *idemLease[gen.AnswerApprovalResponseObject]
	if idemKey != "" {
		cacheKey := buildIdemCacheKey(acctID, principalIdemScope(principal), http.MethodPost, "/api/v1/approvals/"+id+"/answer", idemKey)
		cached, state, acquired, waitErr := h.idemStore.acquire(ctx, cacheKey, bodyHash)
		if waitErr != nil {
			h.log(ctx, slog.LevelWarn, acctID, "", "", "idempotency_wait_cancelled")
			return answerProblemResp(http.StatusServiceUnavailable,
				problemResp(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "request cancelled while waiting for idempotent request"),
			), nil
		}
		switch state {
		case idemConflict:
			h.log(ctx, slog.LevelInfo, acctID, "", "", "idempotency_conflict")
			return answerProblemResp(http.StatusConflict,
				problemResp(ctx, http.StatusConflict, httpx.CodeIdempotencyKeyReuse, "Idempotency-Key was previously used with a different request payload"),
			), nil
		case idemHit:
			h.log(ctx, slog.LevelInfo, acctID, "", "", "idempotent_replay")
			return cached, nil
		case idemLeader:
			lease = acquired
			defer lease.abort()
		}
	}

	rec, err := h.repo.Get(acctCtx, id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.recordRefusalAudit(acctCtx, principal, "", "", "approval.answer", "not_found")
			h.log(ctx, slog.LevelInfo, acctID, "", "", "not_found")
			return answerProblemResp(http.StatusNotFound,
				problemResp(ctx, http.StatusNotFound, httpx.CodeNotFound, "approval not found"),
			), nil
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "get_approval_for_answer_failed")
		h.log(ctx, slog.LevelError, acctID, "", "", "store_error")
		return answerProblemResp(http.StatusInternalServerError,
			problemResp(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load approval"),
		), nil
	}

	target, resolveErr := h.resolveDeviceTarget(acctCtx, rec)
	if resolveErr != nil {
		h.log(ctx, slog.LevelWarn, acctID, target.BotID, rec.RunID, "target_resolve_error")
	}

	if rec.Status != approvalsstore.ApprovalStatusOpen {
		h.log(ctx, slog.LevelInfo, acctID, target.BotID, rec.RunID, "already_answered")
		code := httpx.CodeApprovalAlreadyAnswered
		detail := "approval card is already answered"
		if rec.Status != approvalsstore.ApprovalStatusAnswered {
			code = httpx.CodeConflict
			detail = fmt.Sprintf("approval card is %s and can no longer be answered", rec.Status)
		}
		return answerProblemResp(http.StatusConflict,
			problemResp(ctx, http.StatusConflict, code, detail),
		), nil
	}

	// CAP-BOT-ROOMS-02: peer_request approvals are resolved directly in-cloud by the peer gate.
	if peerResp, handled := h.tryAnswerPeerRequestApproval(acctCtx, principal, acctID, rec, parsed); handled {
		if _, ok := peerResp.(gen.AnswerApproval200JSONResponse); ok {
			h.recordApprovalMetric(ctx, rec.Kind, parsed.answer)
			lease.commit(peerResp)
		}
		return peerResp, nil
	}

	// CR-024 (H2): approval cards created by the server-side cloud run executor
	// are persisted directly to the shared approvals store and woken across
	// replicas via ports.Bus / DB polling rather than forwarded to a local device.
	if isCloudApprovalCard(rec.Detail) {
		cloudResp := h.answerCloudApproval(acctCtx, principal, acctID, rec, target, parsed)
		if _, ok := cloudResp.(gen.AnswerApproval200JSONResponse); ok {
			h.recordApprovalMetric(ctx, rec.Kind, parsed.answer)
			lease.commit(cloudResp)
		}
		return cloudResp, nil
	}

	// Step 1 (DOMAIN-FLOWS.md F4): Attempt live forward to the bot's active device.
	if h.forwarder != nil && target.DeviceID != "" {
		fwdResp, offline, fwdErr := h.forwardLiveAnswer(acctCtx, principal, rec, target, parsed, idemKey)
		if !offline {
			if fwdErr != nil {
				span.RecordError(fwdErr)
				span.SetStatus(codes.Error, "forward_answer_failed")
				h.log(ctx, slog.LevelError, acctID, target.BotID, rec.RunID, "forward_error")
				return answerProblemResp(http.StatusServiceUnavailable,
					problemResp(ctx, http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, "failed to forward approval answer to bot"),
				), nil
			}
			if _, ok := fwdResp.(gen.AnswerApproval200JSONResponse); ok {
				h.recordApprovalMetric(ctx, rec.Kind, parsed.answer)
				h.log(ctx, slog.LevelInfo, acctID, target.BotID, rec.RunID, "answered_live")
				lease.commit(fwdResp)
			}
			return fwdResp, nil
		}
	}

	// Step 2 (DOMAIN-FLOWS.md F4): Bot is offline; enqueue ordered device command
	// and respond 202 Accepted when a command queue and target device exist.
	if h.commands != nil && target.DeviceID != "" {
		answeredByULID := canonicalAnsweredByULID(principal)
		if auditErr := h.recordAuditFailClosed(acctCtx, AuditEntry{
			Actor:   safeActorID(principal),
			BotID:   target.BotID,
			RunID:   rec.RunID,
			Action:  "approval.answer",
			Kind:    rec.Kind,
			Target:  rec.ID,
			Outcome: "queued_offline",
		}); auditErr != nil {
			h.log(ctx, slog.LevelError, acctID, target.BotID, rec.RunID, "audit_unavailable")
			return answerProblemResp(http.StatusServiceUnavailable,
				problemResp(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "audit log unavailable"),
			), nil
		}

		cmdPayload, err := json.Marshal(AnswerCommand{
			ApprovalID:     rec.ID,
			Answer:         parsed.answer,
			AnsweredBy:     answeredByULID,
			Note:           parsed.note,
			IdempotencyKey: idemKey,
			Source:         "human",
		})
		if err != nil {
			h.log(ctx, slog.LevelError, acctID, target.BotID, rec.RunID, "marshal_command_error")
			return answerProblemResp(http.StatusInternalServerError,
				problemResp(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to encode approval answer command"),
			), nil
		}

		cmd, err := h.commands.Enqueue(acctCtx, target.DeviceID, CmdApprovalAnswer, cmdPayload)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "enqueue_command_failed")
			h.log(ctx, slog.LevelError, acctID, target.BotID, rec.RunID, "enqueue_error")
			return answerProblemResp(http.StatusServiceUnavailable,
				problemResp(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "failed to queue approval answer command"),
			), nil
		}

		cseq := strconv.FormatInt(cmd.CSeq, 10)
		queuedBody := toGenApproval(rec)
		ans := parsed.answer
		queuedBody.Answer = &ans
		if answeredByULID != "" {
			by := answeredByULID
			queuedBody.AnsweredBy = &by
		} else {
			queuedBody.AnsweredBy = nil
		}
		detailMap := cloneOrNewDetailMap(queuedBody.Detail)
		detailMap["queued_command_cseq"] = cmd.CSeq
		detailMap["queued_device_id"] = target.DeviceID
		queuedBody.Detail = detailMap

		resp := gen.AnswerApproval202JSONResponse{
			Body: queuedBody,
			Headers: gen.AnswerApproval202ResponseHeaders{
				XHugoVersion:     strPtr(buildinfo.FullVersion()),
				XHugoCommit:      strPtr(buildinfo.ShortHash()),
				XHugoCommandCSeq: &cseq,
			},
		}
		h.recordApprovalMetric(ctx, rec.Kind, parsed.answer)
		h.log(ctx, slog.LevelInfo, acctID, target.BotID, rec.RunID, "queued_offline")
		lease.commit(resp)
		return resp, nil
	}

	// Step 3: Neither a connected bot tunnel nor an offline command queue/device is available.
	h.log(ctx, slog.LevelWarn, acctID, target.BotID, rec.RunID, "bot_offline")
	return answerProblemResp(http.StatusServiceUnavailable,
		problemResp(ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "bot device is offline and no command queue target is available"),
	), nil
}

// CloudApprovalAnswerTopic returns the ports.Bus topic used to wake a
// cloud-hosted run waiting on approvalID on any replica.
func CloudApprovalAnswerTopic(accountID, approvalID string) string {
	return "cloud.approvals.answered." + strings.TrimSpace(accountID) + "." + strings.TrimSpace(approvalID)
}

func isCloudApprovalCard(detail approvalsstore.JSONBytes) bool {
	if len(detail) == 0 {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(detail, &m); err != nil {
		return false
	}
	if v, ok := m["executor"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "cloud") {
		return true
	}
	if meta, ok := m["metadata"].(map[string]any); ok {
		if v, ok := meta["executor"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "cloud") {
			return true
		}
	}
	return false
}

func approvalDetailExpiresAt(detail approvalsstore.JSONBytes) (time.Time, bool) {
	if len(detail) == 0 {
		return time.Time{}, false
	}
	var m map[string]any
	if err := json.Unmarshal(detail, &m); err != nil {
		return time.Time{}, false
	}
	raw, _ := m["expires_at"].(string)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

type atomicApprovalAnswerer interface {
	Answer(ctx context.Context, id, answer, answeredBy string, answeredAt time.Time) (approvalsstore.Approval, error)
}

func (h *Handler) answerCloudApproval(
	acctCtx context.Context,
	principal enforcer.Principal,
	acctID string,
	rec approvalsstore.Approval,
	target DeviceTarget,
	parsed parsedAnswer,
) gen.AnswerApprovalResponseObject {
	now := h.clock.Now().UTC()
	if expAt, hasExp := approvalDetailExpiresAt(rec.Detail); hasExp && !now.Before(expAt) {
		return answerProblemResp(http.StatusConflict,
			problemResp(acctCtx, http.StatusConflict, httpx.CodeConflict, "approval card has expired and can no longer be answered"),
		)
	}

	if auditErr := h.recordAuditFailClosed(acctCtx, AuditEntry{
		Actor:   safeActorID(principal),
		BotID:   target.BotID,
		RunID:   rec.RunID,
		Action:  "approval.answer",
		Kind:    rec.Kind,
		Target:  rec.ID,
		Outcome: "answered_cloud",
	}); auditErr != nil {
		h.log(acctCtx, slog.LevelError, acctID, target.BotID, rec.RunID, "audit_unavailable")
		return answerProblemResp(http.StatusServiceUnavailable,
			problemResp(acctCtx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "audit log unavailable"),
		)
	}

	answeredByULID := canonicalAnsweredByULID(principal)
	var updated approvalsstore.Approval
	var err error
	if answerer, ok := h.repo.(atomicApprovalAnswerer); ok {
		updated, err = answerer.Answer(acctCtx, rec.ID, parsed.answer, answeredByULID, now)
	} else {
		updated = rec
		updated.Status = approvalsstore.ApprovalStatusAnswered
		ans := parsed.answer
		updated.Answer = &ans
		if answeredByULID != "" {
			by := answeredByULID
			updated.AnsweredBy = &by
		} else {
			updated.AnsweredBy = nil
		}
		updated.AnsweredAt = &now
		if parsed.note != "" {
			detailMap := cloneOrNewDetailMap(toGenApproval(updated).Detail)
			detailMap["answer_note"] = parsed.note
			if raw, mErr := json.Marshal(detailMap); mErr == nil {
				updated.Detail = approvalsstore.JSONBytes(raw)
			}
		}
		err = h.repo.Put(acctCtx, updated)
	}
	if err != nil {
		if errors.Is(err, ports.ErrConflict) {
			return answerProblemResp(http.StatusConflict,
				problemResp(acctCtx, http.StatusConflict, httpx.CodeApprovalAlreadyAnswered, "approval card is already answered"),
			)
		}
		if errors.Is(err, ports.ErrNotFound) {
			return answerProblemResp(http.StatusNotFound,
				problemResp(acctCtx, http.StatusNotFound, httpx.CodeNotFound, "approval not found"),
			)
		}
		h.log(acctCtx, slog.LevelError, acctID, target.BotID, rec.RunID, "cloud_answer_store_error")
		return answerProblemResp(http.StatusInternalServerError,
			problemResp(acctCtx, http.StatusInternalServerError, httpx.CodeInternal, "failed to persist approval answer"),
		)
	}

	if parsed.note != "" {
		// Best-effort attach note into detail when atomic Answer path was used.
		detailMap := cloneOrNewDetailMap(toGenApproval(updated).Detail)
		if _, exists := detailMap["answer_note"]; !exists {
			detailMap["answer_note"] = parsed.note
			if raw, mErr := json.Marshal(detailMap); mErr == nil {
				updated.Detail = approvalsstore.JSONBytes(raw)
				_ = h.repo.Put(acctCtx, updated)
			}
		}
	}

	if h.bus != nil {
		payload, _ := json.Marshal(map[string]any{
			"approval_id": rec.ID,
			"account_id":  acctID,
			"answer":      parsed.answer,
			"answered_by": answeredByULID,
			"note":        parsed.note,
			"answered_at": now.Format(time.RFC3339Nano),
		})
		_ = h.bus.Publish(acctCtx, CloudApprovalAnswerTopic(acctID, rec.ID), payload)
	}

	h.log(acctCtx, slog.LevelInfo, acctID, target.BotID, rec.RunID, "answered_cloud")
	return gen.AnswerApproval200JSONResponse{
		Body: toGenApproval(updated),
		Headers: gen.AnswerApproval200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
}

func (h *Handler) forwardLiveAnswer(
	ctx context.Context,
	principal enforcer.Principal,
	rec approvalsstore.Approval,
	target DeviceTarget,
	parsed parsedAnswer,
	idemKey string,
) (gen.AnswerApprovalResponseObject, bool, error) {
	payloadMap := map[string]any{
		"answer": parsed.answer,
	}
	if parsed.note != "" {
		payloadMap["note"] = parsed.note
	}
	rawBody, err := json.Marshal(payloadMap)
	if err != nil {
		return nil, false, err
	}

	path := "/api/v1/approvals/" + url.PathEscape(rec.ID) + "/answer"
	fwdReq, err := http.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(rawBody))
	if err != nil {
		return nil, false, err
	}
	fwdReq.Header.Set("Content-Type", "application/json")
	fwdReq.Header.Set(HeaderActor, safeActorID(principal))
	fwdReq.Header.Set(HeaderAccount, rec.AccountID)
	fwdReq.Header.Set(HeaderScopes, "approval:answer")
	if idemKey != "" {
		fwdReq.Header.Set(httpx.HeaderIdempotencyKey, idemKey)
	}

	recW := httptest.NewRecorder()
	if err := h.forwarder.Forward(recW, fwdReq, target.DeviceID); err != nil {
		if errors.Is(err, ports.ErrBotOffline) {
			return nil, true, nil
		}
		return nil, false, err
	}

	status := recW.Code
	if status == 0 {
		status = http.StatusOK
	}
	bodyBytes := recW.Body.Bytes()
	if len(bodyBytes) > maxForwardBody {
		bodyBytes = bodyBytes[:maxForwardBody]
	}

	if status >= 200 && status < 300 {
		var out gen.Approval
		if len(bytes.TrimSpace(bodyBytes)) > 0 {
			if err := json.Unmarshal(bodyBytes, &out); err != nil {
				return nil, false, fmt.Errorf("decode forwarded approval response: %w", err)
			}
			sanitizeGenApproval(&out)
		} else {
			out = toGenApproval(rec)
			st := approvalsstore.ApprovalStatusAnswered
			ans := parsed.answer
			now := h.clock.Now().UTC()
			out.Status = &st
			out.Answer = &ans
			out.AnsweredAt = &now
			if by := canonicalAnsweredByULID(principal); by != "" {
				out.AnsweredBy = &by
			} else {
				out.AnsweredBy = nil
			}
		}
		return gen.AnswerApproval200JSONResponse{
			Body: out,
			Headers: gen.AnswerApproval200ResponseHeaders{
				XHugoVersion: strPtr(buildinfo.FullVersion()),
				XHugoCommit:  strPtr(buildinfo.ShortHash()),
			},
		}, false, nil
	}

	prob := decodeForwardedProblem(ctx, status, bodyBytes)
	return answerProblemResp(status, prob), false, nil
}

func (h *Handler) resolveDeviceTarget(ctx context.Context, rec approvalsstore.Approval) (DeviceTarget, error) {
	if h.deviceResolver != nil {
		return h.deviceResolver(ctx, rec)
	}
	botID, detailDeviceID := extractDetailBotAndDevice(rec.Detail)
	if botID == "" && h.runs != nil && rec.RunID != "" {
		if run, err := h.runs.Get(ctx, rec.RunID); err == nil {
			botID = strings.TrimSpace(run.BotID)
		}
	}
	if h.leases != nil && botID != "" {
		leaseRec, err := h.leases.Get(ctx, botID)
		if err == nil {
			now := h.clock.Now().UTC()
			leaseDevice := strings.TrimSpace(leaseRec.DeviceID)
			// Prefer the active unexpired lease holder over a stale originating
			// detail.device_id (failover / pin). Treat expired or voluntarily
			// released leases (ExpiresAt <= now, including Unix-epoch release
			// sentinel) as offline rather than queueing to a released device.
			if leaseRec.Fence >= 1 && leaseDevice != "" && leaseRec.ExpiresAt.After(now) {
				return DeviceTarget{BotID: botID, DeviceID: leaseDevice}, nil
			}
			return DeviceTarget{BotID: botID, DeviceID: ""}, nil
		}
		if !errors.Is(err, ports.ErrNotFound) {
			return DeviceTarget{BotID: botID, DeviceID: ""}, err
		}
	}
	return DeviceTarget{BotID: botID, DeviceID: detailDeviceID}, nil
}

func (h *Handler) authorizeList(ctx context.Context) (enforcer.Principal, string, gen.ListApprovalsResponseObject) {
	principal, acctID, status, code, detail := h.authorize(ctx, "read")
	if status == 0 {
		return principal, acctID, nil
	}
	return principal, acctID, listProblemResp(status, problemResp(ctx, status, code, detail))
}

func (h *Handler) authorizeGet(ctx context.Context) (enforcer.Principal, string, gen.GetApprovalResponseObject) {
	principal, acctID, status, code, detail := h.authorize(ctx, "read")
	if status == 0 {
		return principal, acctID, nil
	}
	return principal, acctID, getProblemResp(status, problemResp(ctx, status, code, detail))
}

func (h *Handler) authorizeAnswer(ctx context.Context) (enforcer.Principal, string, gen.AnswerApprovalResponseObject) {
	principal, acctID, status, code, detail := h.authorize(ctx, "answer")
	if status == 0 {
		return principal, acctID, nil
	}
	return principal, acctID, answerProblemResp(status, problemResp(ctx, status, code, detail))
}

func (h *Handler) authorize(ctx context.Context, act string) (enforcer.Principal, string, int, string, string) {
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	acctID := strings.TrimSpace(principal.AccountID)
	if acctID == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			acctID = strings.TrimSpace(ctxAcct)
		}
	}
	if !hasPrincipal || acctID == "" {
		h.log(ctx, slog.LevelInfo, acctID, "", "", "unauthenticated")
		return enforcer.Principal{}, "", http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required"
	}

	if h.enforcer == nil {
		if h.localMode && isVerifiedLocalOwner(ctx, principal) {
			return principal, acctID, 0, "", ""
		}
		h.log(ctx, slog.LevelError, acctID, "", "", "authz_unconfigured")
		return principal, acctID, http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable"
	}

	sub := strings.TrimSpace(principal.Subject)
	if sub == "" && strings.TrimSpace(principal.UserID) != "" {
		sub = "user:" + strings.TrimSpace(principal.UserID)
	}
	if sub == "" {
		h.log(ctx, slog.LevelInfo, acctID, "", "", "unauthenticated")
		return enforcer.Principal{}, "", http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required"
	}
	dom := principal.Domain()
	if dom == "" {
		dom = "acct:" + acctID
	}
	allowed, err := h.enforcer.Enforce(ctx, sub, dom, "approval", act)
	if err != nil {
		h.log(ctx, slog.LevelError, acctID, "", "", "authz_error")
		return principal, acctID, http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable"
	}
	if !allowed {
		h.recordRefusalAudit(ports.WithAccount(ctx, acctID), principal, "", "", "approval."+act, "forbidden")
		h.log(ctx, slog.LevelInfo, acctID, "", "", "forbidden")
		return principal, acctID, http.StatusForbidden, httpx.CodeForbidden, "forbidden"
	}
	return principal, acctID, 0, "", ""
}

func (h *Handler) recordAuditFailClosed(ctx context.Context, entry AuditEntry) error {
	if h.audit == nil {
		return nil
	}
	return h.audit.Record(ctx, entry)
}

func (h *Handler) recordRefusalAudit(ctx context.Context, principal enforcer.Principal, botID, runID, action, outcome string) {
	if h.audit == nil {
		return
	}
	_ = h.audit.Record(ctx, AuditEntry{
		Actor:   safeActorID(principal),
		BotID:   botID,
		RunID:   runID,
		Action:  action,
		Outcome: outcome,
	})
}

func (h *Handler) recordApprovalMetric(ctx context.Context, kind, answer string) {
	k := strings.TrimSpace(kind)
	if k == "" {
		k = "unknown"
	}
	h.approvalsCounter.Add(ctx, 1,
		attribute.String("kind", k),
		attribute.String("answer", strings.TrimSpace(answer)),
	)
}

func (h *Handler) log(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string) {
	if h.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("service", h.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	}
	if sc := trace.SpanFromContext(ctx).SpanContext(); sc.IsValid() {
		attrs = append(attrs,
			slog.String("trace_id", sc.TraceID().String()),
			slog.String("span_id", sc.SpanID().String()),
		)
	}
	h.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

// --- net/http ServerInterface wrapper & hugo-cloud composition wiring ---

// ServeListApprovals handles HTTP GET /api/v1/approvals through Handler.ListApprovals.
func (h *Handler) ServeListApprovals(w http.ResponseWriter, r *http.Request, params gen.ListApprovalsParams) {
	ctx := withRequestURL(r.Context(), r.URL)
	resp, err := h.ListApprovals(ctx, gen.ListApprovalsRequestObject{Params: params})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitListApprovalsResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

// ServeGetApproval handles HTTP GET /api/v1/approvals/{approvalId} through Handler.GetApproval.
func (h *Handler) ServeGetApproval(w http.ResponseWriter, r *http.Request, approvalId string) {
	resp, err := h.GetApproval(r.Context(), gen.GetApprovalRequestObject{ApprovalId: approvalId})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitGetApprovalResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

// ServeAnswerApproval handles HTTP POST /api/v1/approvals/{approvalId}/answer
// through Handler.AnswerApproval.
func (h *Handler) ServeAnswerApproval(w http.ResponseWriter, r *http.Request, approvalId string, params gen.AnswerApprovalParams) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, httpx.DefaultMaxBodyBytes+1))
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}
	if int64(len(raw)) > httpx.DefaultMaxBodyBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body too large"))
		return
	}

	var body gen.AnswerApprovalJSONRequestBody
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&body); err != nil {
			var typeErr *json.UnmarshalTypeError
			if errors.As(err, &typeErr) {
				resp := answerProblemResp(http.StatusUnprocessableEntity,
					validationProblem(r.Context(), "/", "request body must be a JSON object"),
				)
				_ = resp.VisitAnswerApprovalResponse(w)
				return
			}
			resp := answerProblemResp(http.StatusBadRequest,
				problemResp(r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, "malformed JSON request body"),
			)
			_ = resp.VisitAnswerApprovalResponse(w)
			return
		}
		var trailing any
		if err := dec.Decode(&trailing); err != io.EOF {
			resp := answerProblemResp(http.StatusBadRequest,
				problemResp(r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, "malformed JSON request body"),
			)
			_ = resp.VisitAnswerApprovalResponse(w)
			return
		}
	}

	reqObj := gen.AnswerApprovalRequestObject{
		ApprovalId: approvalId,
		Params:     params,
		Body:       &body,
	}
	resp, err := h.AnswerApproval(r.Context(), reqObj)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitAnswerApprovalResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

type approvalsServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so listApprovals, getApproval, and
// answerApproval are served by h while all other operations delegate to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newApprovalsServer(base, h, nil)
	s.resolve()
	return s
}

func newApprovalsServer(base gen.ServerInterface, h *Handler, a *app.App) *approvalsServer {
	if prev, ok := base.(*approvalsServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &approvalsServer{handler: h, base: base, app: a}
}

func (s *approvalsServer) resolve() {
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

func (s *approvalsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *approvalsServer) ListApprovals(w http.ResponseWriter, r *http.Request, params gen.ListApprovalsParams) {
	s.handler.ServeListApprovals(w, r, params)
}

func (s *approvalsServer) GetApproval(w http.ResponseWriter, r *http.Request, approvalId string) {
	s.handler.ServeGetApproval(w, r, approvalId)
}

func (s *approvalsServer) AnswerApproval(w http.ResponseWriter, r *http.Request, approvalId string, params gen.AnswerApprovalParams) {
	s.handler.ServeAnswerApproval(w, r, approvalId, params)
}

var errEnforcerUnavailable = errors.New("approvals: authorization enforcer not configured")

type dynamicAppAuthorizer struct {
	app *app.App
}

func (d *dynamicAppAuthorizer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if d == nil || d.app == nil {
		return false, errEnforcerUnavailable
	}
	if d.app.Enforcer != nil {
		return d.app.Enforcer.Enforce(ctx, sub, dom, obj, act)
	}
	if d.app.Repos != nil {
		if rawEnf, ok := d.app.Repos.Lookup("authz.enforcer"); ok {
			if enf, ok := rawEnf.(Authorizer); ok && enf != nil {
				return enf.Enforce(ctx, sub, dom, obj, act)
			}
		}
	}
	return false, errEnforcerUnavailable
}

// WireApp wires the cloud approvals API handlers into hugo-cloud's API App from
// cmd/hugo-cloud/wire.go whenever core.store (or approvals.store) is registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var appStore *approvalsstore.Store
	if raw, ok := a.Repos.Lookup("approvals.store"); ok {
		if existing, ok := raw.(*approvalsstore.Store); ok && existing != nil {
			appStore = existing
		}
	}

	var (
		runsRepo   ports.RunRepo[botsstore.Run]
		leasesRepo ports.BotLeaseRepo[devicesstore.BotLease]
		commands   = a.Commands
	)

	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
			if appStore == nil {
				opened, err := approvalsstore.OpenGORM(cs.DB(),
					approvalsstore.WithLogger(a.Logger),
					approvalsstore.WithClock(a.Clock),
				)
				if err != nil {
					if a.Logger != nil {
						a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
							slog.String("account_id", ""),
							slog.String("bot_id", ""),
							slog.String("run_id", ""),
							slog.String("outcome", "wire_approvals_store_failed"),
						)
					}
					return
				}
				appStore = opened
				a.Repos.Register("approvals.store", appStore)
			}

			botsDialect := botsstore.DialectPostgres
			devDialect := devicesstore.DialectPostgres
			if cs.Dialect() == corestore.DialectSQLite {
				botsDialect = botsstore.DialectSQLite
				devDialect = devicesstore.DialectSQLite
			}
			if bs, err := botsstore.New(cs.DB(), botsDialect, botsstore.WithLogger(a.Logger), botsstore.WithClock(a.Clock)); err == nil {
				runsRepo = bs.Runs()
			}
			if ds, err := devicesstore.NewStore(cs.DB(), devDialect, devicesstore.WithLogger(a.Logger), devicesstore.WithClock(a.Clock)); err == nil {
				leasesRepo = ds.BotLeases
				if commands == nil {
					commands = lease.NewCommandAdapter(ds.Commands)
				}
			}
		}
	}

	if appStore == nil {
		return
	}

	authz := &dynamicAppAuthorizer{app: a}

	var approvalsCounter telemetry.Int64Counter
	if a.Telemetry != nil && a.Telemetry.Instruments != nil {
		approvalsCounter = a.Telemetry.Instruments.Approvals
	}

	h, err := NewHandler(Config{
		Repo:             appStore.Approvals(),
		Enforcer:         authz,
		Audit:            NewAuditChainRecorder(appStore.AuditChain()),
		Forwarder:        a.Forwarder,
		Commands:         commands,
		Bus:              a.Bus,
		Runs:             runsRepo,
		Leases:           leasesRepo,
		Clock:            a.Clock,
		Logger:           a.Logger,
		ApprovalsCounter: approvalsCounter,
		ServiceName:      DefaultServiceName,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_approvals_handler_failed"),
			)
		}
		return
	}

	srv := newApprovalsServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

// --- Validation, F2 untrusted-actor detection, and OpenAPI conversion helpers ---

type validationFailure struct {
	pointer string
	message string
}

type parsedAnswer struct {
	answer string
	note   string
}

func parseAndValidateAnswerBody(body *gen.AnswerApprovalJSONRequestBody) (parsedAnswer, *validationFailure) {
	if body == nil || len(*body) == 0 {
		return parsedAnswer{}, &validationFailure{
			pointer: "/answer",
			message: "answer is required (one of allow_once, allow_conversation, allow_always, deny)",
		}
	}
	m := map[string]any(*body)

	rawAnswer, hasAnswer := m["answer"]
	rawKind, hasKind := m["kind"]

	var answerStr string
	if hasAnswer && rawAnswer != nil {
		s, ok := rawAnswer.(string)
		if !ok {
			return parsedAnswer{}, &validationFailure{
				pointer: "/answer",
				message: "answer must be a string (one of allow_once, allow_conversation, allow_always, deny)",
			}
		}
		answerStr = strings.TrimSpace(s)
	}

	var kindStr string
	if hasKind && rawKind != nil {
		s, ok := rawKind.(string)
		if !ok {
			return parsedAnswer{}, &validationFailure{
				pointer: "/kind",
				message: "kind must be a string (one of allow_once, allow_conversation, allow_always, deny)",
			}
		}
		kindStr = strings.TrimSpace(s)
	}

	if answerStr != "" && kindStr != "" && answerStr != kindStr {
		return parsedAnswer{}, &validationFailure{
			pointer: "/kind",
			message: "kind conflicts with answer",
		}
	}
	if answerStr == "" {
		answerStr = kindStr
	}
	if answerStr == "" {
		return parsedAnswer{}, &validationFailure{
			pointer: "/answer",
			message: "answer is required (one of allow_once, allow_conversation, allow_always, deny)",
		}
	}
	if !isValidAnswerKind(answerStr) {
		ptr := "/answer"
		if !hasAnswer && hasKind {
			ptr = "/kind"
		}
		return parsedAnswer{}, &validationFailure{
			pointer: ptr,
			message: "answer must be one of allow_once, allow_conversation, allow_always, deny",
		}
	}

	var note string
	if rawNote, ok := m["note"]; ok && rawNote != nil {
		s, ok := rawNote.(string)
		if !ok {
			return parsedAnswer{}, &validationFailure{
				pointer: "/note",
				message: "note must be a string",
			}
		}
		note = strings.TrimSpace(s)
		if len(note) > maxNoteLen {
			return parsedAnswer{}, &validationFailure{
				pointer: "/note",
				message: fmt.Sprintf("note exceeds maximum length of %d characters", maxNoteLen),
			}
		}
	}

	return parsedAnswer{answer: answerStr, note: note}, nil
}

func isValidAnswerKind(v string) bool {
	switch ports.ApprovalAnswerKind(v) {
	case ports.ApprovalAllowOnce,
		ports.ApprovalAllowConversation,
		ports.ApprovalAllowAlways,
		ports.ApprovalDeny:
		return true
	default:
		return false
	}
}

func isValidApprovalStatus(v string) bool {
	switch v {
	case approvalsstore.ApprovalStatusOpen,
		approvalsstore.ApprovalStatusAnswered,
		approvalsstore.ApprovalStatusExpired,
		approvalsstore.ApprovalStatusCancelled:
		return true
	default:
		return false
	}
}

func isValidActionKind(v string) bool {
	switch ports.ActionKind(v) {
	case ports.ActionKindRead,
		ports.ActionKindChange,
		ports.ActionKindSend,
		ports.ActionKindPublish,
		ports.ActionKindDelete,
		ports.ActionKindShare,
		ports.ActionKindPay,
		ports.ActionKindCredentialChange,
		ports.ActionKindAccountSetting,
		ports.ActionKindExec:
		return true
	default:
		return false
	}
}

var untrustedActorPrefixes = []string{
	"bot:",
	"mcp:",
	"page:",
	"email:",
	"mail:",
	"file:",
	"routine:",
	"webhook:",
	"agent:",
	"model:",
	"tool:",
	"untrusted:",
	"plugin:",
	"system:",
	"device:",
	"skill:",
	"browser:",
	"companion:",
	"service:",
	"daemon:",
}

var untrustedBareActors = map[string]struct{}{
	"bot":       {},
	"mcp":       {},
	"page":      {},
	"email":     {},
	"mail":      {},
	"file":      {},
	"routine":   {},
	"webhook":   {},
	"agent":     {},
	"model":     {},
	"tool":      {},
	"untrusted": {},
	"plugin":    {},
	"system":    {},
	"device":    {},
	"skill":     {},
	"browser":   {},
	"companion": {},
	"service":   {},
	"daemon":    {},
}

func isUntrustedActorString(actor string) bool {
	low := strings.ToLower(strings.TrimSpace(actor))
	if low == "" {
		return false
	}
	candidates := []string{low}
	if after, ok := strings.CutPrefix(low, "user:"); ok {
		if trimmed := strings.TrimSpace(after); trimmed != "" {
			candidates = append(candidates, trimmed)
		}
	}
	for _, c := range candidates {
		if _, bare := untrustedBareActors[c]; bare {
			return true
		}
		for _, pfx := range untrustedActorPrefixes {
			if strings.HasPrefix(c, pfx) {
				return true
			}
		}
	}
	return false
}

func isAllowedHumanSource(source string) bool {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "", "human", "user", "person", "ui", "local_ui", "web", "web_ui", "mobile", "mobile_ui", "cli":
		return true
	default:
		return false
	}
}

func isAllowedAuthMethod(method string) bool {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "", "session", "test_session", "sso", "cookie", "bearer", "api_key", "apikey", "jwt", "local":
		return true
	default:
		return false
	}
}

// isUntrustedPrincipalOrBody enforces DOMAIN-FLOWS.md F2: only a human actor
// may answer an approval card; text or calls from bots, pages, emails, files,
// MCP results, routines, webhooks, devices, skills, or tainted contexts are refused.
func isUntrustedPrincipalOrBody(p enforcer.Principal, body *gen.AnswerApprovalJSONRequestBody) (bool, string) {
	if isUntrustedActorString(p.Subject) || isUntrustedActorString(p.UserID) {
		return true, "untrusted_actor"
	}
	if !isAllowedAuthMethod(p.AuthMethod) {
		return true, "untrusted_auth_method"
	}
	if body == nil {
		return false, ""
	}
	m := map[string]any(*body)
	if isTruthyFlag(m["untrusted"]) || isTruthyFlag(m["tainted"]) {
		return true, "tainted_payload"
	}
	for _, key := range []string{"source", "origin", "actor_kind", "actor_type"} {
		if raw, ok := m[key]; ok && raw != nil {
			s, ok := raw.(string)
			if !ok || !isAllowedHumanSource(s) {
				return true, "untrusted_source"
			}
		}
	}
	for _, key := range []string{"answered_by", "actor"} {
		if raw, ok := m[key]; ok && raw != nil {
			s, ok := raw.(string)
			if !ok {
				return true, "invalid_actor_field"
			}
			trimmed := strings.TrimSpace(s)
			if isUntrustedActorString(trimmed) {
				return true, "untrusted_actor_field"
			}
			// Prevent spoofing a different actor than the authenticated caller,
			// even when p.UserID is empty (compare against p.UserID, stripped
			// user: subject, and p.Subject; fail closed if none match).
			callerID := strings.TrimSpace(p.UserID)
			callerSub := strings.TrimSpace(p.Subject)
			if callerID == "" {
				if after, ok := strings.CutPrefix(callerSub, "user:"); ok {
					callerID = strings.TrimSpace(after)
				}
			}
			if trimmed != "" {
				matchesCaller := (callerID != "" && trimmed == callerID) || (callerSub != "" && trimmed == callerSub)
				if !matchesCaller {
					return true, "actor_mismatch"
				}
			}
		}
	}
	return false, ""
}

func isTruthyFlag(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		low := strings.ToLower(strings.TrimSpace(x))
		return low == "true" || low == "1" || low == "yes"
	case json.Number:
		return strings.TrimSpace(x.String()) == "1"
	case float64:
		return x == 1
	case int:
		return x == 1
	default:
		return false
	}
}

func safeActorID(p enforcer.Principal) string {
	if uid := strings.TrimSpace(p.UserID); isValidULID(uid) {
		return "user:" + uid
	}
	if sub := strings.TrimSpace(p.Subject); sub != "" && !strings.Contains(sub, "@") {
		return sub
	}
	if uid := strings.TrimSpace(p.UserID); uid != "" && !strings.Contains(uid, "@") {
		return "user:" + uid
	}
	if strings.Contains(p.Subject, "@") || strings.Contains(p.UserID, "@") {
		return "user:redacted"
	}
	return "unknown"
}

func humanActorID(p enforcer.Principal) string {
	if uid := strings.TrimSpace(p.UserID); uid != "" {
		return uid
	}
	sub := strings.TrimSpace(p.Subject)
	if after, ok := strings.CutPrefix(sub, "user:"); ok {
		return strings.TrimSpace(after)
	}
	return sub
}

// canonicalAnsweredByULID returns the caller's canonical 26-char Crockford
// Base32 ULID user ID, or "" if the principal does not carry a valid ULID
// (preventing raw emails or non-ULID strings from leaking into OpenAPI
// Approval.answered_by or breaking ApprovalRepo.Answer fixed-ID validation).
func canonicalAnsweredByULID(p enforcer.Principal) string {
	return canonicalULID(humanActorID(p))
}

func canonicalULID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if after, ok := strings.CutPrefix(trimmed, "user:"); ok {
		trimmed = strings.TrimSpace(after)
	}
	if isValidULID(trimmed) {
		return trimmed
	}
	return ""
}

func untrustedAuditActor(actor, source, origin string) string {
	for _, cand := range []string{actor, source, origin} {
		trimmed := strings.TrimSpace(cand)
		if trimmed == "" || strings.Contains(trimmed, "@") {
			continue
		}
		return trimmed
	}
	return "untrusted"
}

func validAuditActor(actor string) string {
	trimmed := strings.TrimSpace(actor)
	if trimmed == "" || strings.Contains(trimmed, "@") {
		return "human"
	}
	if isValidULID(trimmed) {
		return "user:" + trimmed
	}
	return trimmed
}

func hashAnswerRequest(approvalID, answer, note string) string {
	h := sha256.New()
	_, _ = io.WriteString(h, approvalID)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, answer)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, note)
	return hex.EncodeToString(h.Sum(nil))
}

func toGenApproval(rec approvalsstore.Approval) gen.Approval {
	id := rec.ID
	runID := rec.RunID
	tcID := rec.ToolCallID
	kind := rec.Kind
	summary := rec.Summary
	status := rec.Status
	created := rec.CreatedAt.UTC()

	out := gen.Approval{
		Id:         &id,
		RunId:      &runID,
		ToolCallId: &tcID,
		Kind:       &kind,
		Summary:    &summary,
		Status:     &status,
		CreatedAt:  &created,
	}
	if rec.Answer != nil && *rec.Answer != "" {
		a := *rec.Answer
		out.Answer = &a
	}
	if rec.AnsweredBy != nil && isValidULID(*rec.AnsweredBy) {
		b := strings.TrimSpace(*rec.AnsweredBy)
		out.AnsweredBy = &b
	}
	if rec.AnsweredAt != nil && !rec.AnsweredAt.IsZero() {
		t := rec.AnsweredAt.UTC()
		out.AnsweredAt = &t
	}
	if len(rec.Detail) > 0 {
		var detail any
		if err := json.Unmarshal(rec.Detail, &detail); err == nil {
			out.Detail = sanitizeDetailValue(detail)
		}
	}
	return out
}

func sanitizeGenApproval(a *gen.Approval) {
	if a == nil {
		return
	}
	if a.AnsweredBy != nil && !isValidULID(*a.AnsweredBy) {
		a.AnsweredBy = nil
	}
	if a.Detail != nil {
		a.Detail = sanitizeDetailValue(a.Detail)
	}
}

func sanitizeDetailValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		clean := make(map[string]any, len(x))
		for k, val := range x {
			if isForbiddenDetailKey(k) {
				continue
			}
			clean[k] = sanitizeDetailValue(val)
		}
		return clean
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = sanitizeDetailValue(item)
		}
		return out
	default:
		return v
	}
}

func isForbiddenDetailKey(k string) bool {
	low := strings.ToLower(strings.TrimSpace(k))
	switch low {
	case "account_id", "password", "secret", "token", "api_key", "apikey",
		"authorization", "cookie", "x-bf-vk", "private_key", "totp_seed":
		return true
	default:
		return false
	}
}

func cloneOrNewDetailMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return maps.Clone(m)
	}
	return map[string]any{}
}

func extractDetailBotAndDevice(raw approvalsstore.JSONBytes) (string, string) {
	if len(raw) == 0 {
		return "", ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", ""
	}
	botID, _ := m["bot_id"].(string)
	deviceID, _ := m["device_id"].(string)
	return strings.TrimSpace(botID), strings.TrimSpace(deviceID)
}

func buildNextLinkHeader(u *url.URL, nextCursor string) string {
	if u == nil || nextCursor == "" {
		return ""
	}
	cp := *u
	q := cp.Query()
	q.Set("cursor", nextCursor)
	cp.RawQuery = q.Encode()
	return fmt.Sprintf("<%s>; rel=\"next\"", cp.RequestURI())
}

func problemResp(ctx context.Context, status int, code, detail string) gen.Problem {
	p := gen.Problem{
		Type:   httpx.DefaultProblemType,
		Title:  http.StatusText(status),
		Status: status,
		Code:   code,
	}
	if detail != "" {
		d := detail
		p.Detail = &d
	}
	if sc := trace.SpanFromContext(ctx).SpanContext(); sc.IsValid() {
		tid := sc.TraceID().String()
		p.TraceId = &tid
	}
	return p
}

func validationProblem(ctx context.Context, pointer, detail string) gen.Problem {
	p := problemResp(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, detail)
	if pointer != "" {
		ptr := pointer
		p.Pointer = &ptr
	}
	return p
}

func decodeForwardedProblem(ctx context.Context, status int, body []byte) gen.Problem {
	var prob gen.Problem
	if len(bytes.TrimSpace(body)) > 0 && json.Unmarshal(body, &prob) == nil && prob.Code != "" {
		if prob.Status == 0 {
			prob.Status = status
		}
		if prob.Type == "" {
			prob.Type = httpx.DefaultProblemType
		}
		if prob.Title == "" {
			prob.Title = http.StatusText(status)
		}
		if prob.TraceId == nil {
			if sc := trace.SpanFromContext(ctx).SpanContext(); sc.IsValid() {
				tid := sc.TraceID().String()
				prob.TraceId = &tid
			}
		}
		return prob
	}
	code := httpx.CodeInternal
	switch status {
	case http.StatusBadRequest:
		code = httpx.CodeInvalidRequest
	case http.StatusUnauthorized:
		code = httpx.CodeInvalidCredentials
	case http.StatusForbidden:
		code = httpx.CodeForbidden
	case http.StatusNotFound:
		code = httpx.CodeNotFound
	case http.StatusConflict:
		code = httpx.CodeConflict
	case http.StatusUnprocessableEntity:
		code = httpx.CodeValidationFailed
	case http.StatusTooManyRequests:
		code = httpx.CodeRateLimited
	case http.StatusServiceUnavailable:
		code = httpx.CodeUnavailable
	}
	return problemResp(ctx, status, code, http.StatusText(status))
}

func strPtr(s string) *string { return &s }

func isValidULID(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) != 26 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isCrockfordUpper := (c >= 'A' && c <= 'H') || (c >= 'J' && c <= 'K') || (c >= 'M' && c <= 'N') || (c >= 'P' && c <= 'T') || (c >= 'V' && c <= 'Z')
		if !isDigit && !isCrockfordUpper {
			return false
		}
	}
	return true
}

func listProblemResp(status int, p gen.Problem) gen.ListApprovalsResponseObject {
	switch status {
	case http.StatusBadRequest:
		return gen.ListApprovals400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(p)}
	case http.StatusUnauthorized:
		return gen.ListApprovals401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(p)}
	case http.StatusForbidden:
		return gen.ListApprovals403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(p)}
	case http.StatusNotFound:
		return gen.ListApprovals404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(p)}
	case http.StatusConflict:
		return gen.ListApprovals409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(p)}
	case http.StatusUnprocessableEntity:
		return gen.ListApprovals422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(p)}
	case http.StatusTooManyRequests:
		return gen.ListApprovals429ApplicationProblemPlusJSONResponse{RateLimitedApplicationProblemPlusJSONResponse: gen.RateLimitedApplicationProblemPlusJSONResponse(p)}
	case http.StatusServiceUnavailable:
		return gen.ListApprovals503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(p)}
	default:
		return gen.ListApprovals500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(p)}
	}
}

func getProblemResp(status int, p gen.Problem) gen.GetApprovalResponseObject {
	switch status {
	case http.StatusBadRequest:
		return gen.GetApproval400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(p)}
	case http.StatusUnauthorized:
		return gen.GetApproval401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(p)}
	case http.StatusForbidden:
		return gen.GetApproval403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(p)}
	case http.StatusNotFound:
		return gen.GetApproval404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(p)}
	case http.StatusConflict:
		return gen.GetApproval409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(p)}
	case http.StatusUnprocessableEntity:
		return gen.GetApproval422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(p)}
	case http.StatusTooManyRequests:
		return gen.GetApproval429ApplicationProblemPlusJSONResponse{RateLimitedApplicationProblemPlusJSONResponse: gen.RateLimitedApplicationProblemPlusJSONResponse(p)}
	case http.StatusServiceUnavailable:
		return gen.GetApproval503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(p)}
	default:
		return gen.GetApproval500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(p)}
	}
}

func answerProblemResp(status int, p gen.Problem) gen.AnswerApprovalResponseObject {
	switch status {
	case http.StatusBadRequest:
		return gen.AnswerApproval400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(p)}
	case http.StatusUnauthorized:
		return gen.AnswerApproval401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(p)}
	case http.StatusForbidden:
		return gen.AnswerApproval403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(p)}
	case http.StatusNotFound:
		return gen.AnswerApproval404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(p)}
	case http.StatusConflict:
		return gen.AnswerApproval409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(p)}
	case http.StatusUnprocessableEntity:
		return gen.AnswerApproval422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(p)}
	case http.StatusTooManyRequests:
		return gen.AnswerApproval429ApplicationProblemPlusJSONResponse{RateLimitedApplicationProblemPlusJSONResponse: gen.RateLimitedApplicationProblemPlusJSONResponse(p)}
	case http.StatusServiceUnavailable:
		return gen.AnswerApproval503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(p)}
	default:
		return gen.AnswerApproval500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(p)}
	}
}

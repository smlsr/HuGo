package approvals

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
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	botapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// AnswerCommand is the JSON payload for CmdApprovalAnswer ("approval.answer")
// enqueued on the cloud-to-bot command log when a bot device is offline.
type AnswerCommand struct {
	ApprovalID     string `json:"approval_id"`
	Answer         string `json:"answer"`
	AnsweredBy     string `json:"answered_by"`
	Note           string `json:"note,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	Source         string `json:"source,omitempty"`
	Origin         string `json:"origin,omitempty"`
	Untrusted      bool   `json:"untrusted,omitempty"`
	Tainted        bool   `json:"tainted,omitempty"`
}

// AnswerCommandAck is the JSON acknowledgement written into CommandResult.Data
// when CmdApprovalAnswer succeeds on the bot.
type AnswerCommandAck struct {
	ApprovalID string `json:"approval_id"`
	Status     string `json:"status"`
	Answer     string `json:"answer"`
	AnsweredBy string `json:"answered_by,omitempty"`
	Idempotent bool   `json:"idempotent,omitempty"`
}

// BotAnswerer applies an approval answer on the bot side (hugod).
type BotAnswerer interface {
	ApplyAnswer(ctx context.Context, cmd AnswerCommand) (approvalsstore.Approval, error)
}

// CardsAnswerer adapts *cards.Service to BotAnswerer so queued approval.answer
// commands execute through the full POL-CARDS pipeline (audit-first, F2 taint/
// untrusted refusal, conversation grants, allow_always CEL rules, event log,
// and parked-run resume).
type CardsAnswerer struct {
	svc *cards.Service
}

// NewCardsAnswerer wraps svc as a BotAnswerer.
func NewCardsAnswerer(svc *cards.Service) *CardsAnswerer {
	return &CardsAnswerer{svc: svc}
}

// ApplyAnswer delivers cmd to the underlying *cards.Service.
func (a *CardsAnswerer) ApplyAnswer(ctx context.Context, cmd AnswerCommand) (approvalsstore.Approval, error) {
	if a == nil || a.svc == nil {
		return approvalsstore.Approval{}, fmt.Errorf("%w: cards service unavailable", ports.ErrInvalidInput)
	}
	src := strings.TrimSpace(cmd.Source)
	if src == "" {
		src = strings.TrimSpace(cmd.Origin)
	}
	res, err := a.svc.AnswerCard(ctx, cmd.ApprovalID, cards.AnswerInput{
		Kind:           ports.ApprovalAnswerKind(cmd.Answer),
		AnsweredBy:     cmd.AnsweredBy,
		Note:           cmd.Note,
		Source:         src,
		Untrusted:      cmd.Untrusted,
		Tainted:        cmd.Tainted,
		IdempotencyKey: cmd.IdempotencyKey,
	})
	if err != nil {
		return approvalsstore.Approval{}, err
	}
	return res.Approval, nil
}

// RepoAnswerer applies approval answers directly against a bot-local
// ApprovalRepo with optional fail-closed audit recording (used when a full
// cards.Service is not mounted).
type RepoAnswerer struct {
	repo  ports.ApprovalRepo[approvalsstore.Approval]
	audit AuditRecorder
	clock ports.Clock
}

// NewRepoAnswerer constructs a RepoAnswerer over repo.
func NewRepoAnswerer(repo ports.ApprovalRepo[approvalsstore.Approval], audit AuditRecorder, clock ports.Clock) *RepoAnswerer {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &RepoAnswerer{
		repo:  repo,
		audit: audit,
		clock: clock,
	}
}

// ApplyAnswer enforces F2 untrusted refusal, writes the audit row first when
// configured, and transitions the local approval row from open to answered.
func (a *RepoAnswerer) ApplyAnswer(ctx context.Context, cmd AnswerCommand) (approvalsstore.Approval, error) {
	if a == nil || a.repo == nil {
		return approvalsstore.Approval{}, fmt.Errorf("%w: approval repo unavailable", ports.ErrInvalidInput)
	}
	if cmd.Untrusted || cmd.Tainted || !isAllowedHumanSource(cmd.Source) || !isAllowedHumanSource(cmd.Origin) || isUntrustedActorString(cmd.AnsweredBy) {
		if a.audit != nil {
			if err := a.audit.Record(ctx, AuditEntry{
				Actor:   cmd.AnsweredBy,
				Action:  "approval.answer",
				Target:  cmd.ApprovalID,
				Outcome: "denied_untrusted",
			}); err != nil {
				return approvalsstore.Approval{}, err
			}
		}
		return approvalsstore.Approval{}, cards.ErrUntrustedAnswer
	}
	if !isValidAnswerKind(cmd.Answer) {
		return approvalsstore.Approval{}, fmt.Errorf("%w: invalid answer kind", ports.ErrInvalidInput)
	}
	existing, err := a.repo.Get(ctx, cmd.ApprovalID)
	if err != nil {
		return approvalsstore.Approval{}, err
	}
	if existing.Status != approvalsstore.ApprovalStatusOpen {
		if existing.Status == approvalsstore.ApprovalStatusExpired {
			return approvalsstore.Approval{}, cards.ErrExpired
		}
		return approvalsstore.Approval{}, cards.ErrAlreadyAnswered
	}
	if a.audit != nil {
		botID, _ := extractDetailBotAndDevice(existing.Detail)
		if err := a.audit.Record(ctx, AuditEntry{
			Actor:   cmd.AnsweredBy,
			BotID:   botID,
			RunID:   existing.RunID,
			Action:  "approval.answer",
			Kind:    existing.Kind,
			Target:  existing.ID,
			Outcome: cmd.Answer,
		}); err != nil {
			return approvalsstore.Approval{}, err
		}
	}
	now := a.clock.Now().UTC()
	type atomicAnswerRepo interface {
		Answer(ctx context.Context, id, answer, answeredBy string, answeredAt time.Time) (approvalsstore.Approval, error)
	}
	if ar, ok := a.repo.(atomicAnswerRepo); ok {
		return ar.Answer(ctx, cmd.ApprovalID, cmd.Answer, cmd.AnsweredBy, now)
	}
	ans := cmd.Answer
	existing.Status = approvalsstore.ApprovalStatusAnswered
	existing.Answer = &ans
	if by := strings.TrimSpace(cmd.AnsweredBy); by != "" {
		existing.AnsweredBy = &by
	}
	existing.AnsweredAt = &now
	if err := a.repo.Put(ctx, existing); err != nil {
		return approvalsstore.Approval{}, err
	}
	return existing, nil
}

// ApplierOption configures RegisterAppliers.
type ApplierOption func(*answerApplier)

// WithApplierLogger attaches a structured logger to the command applier.
func WithApplierLogger(logger *slog.Logger) ApplierOption {
	return func(a *answerApplier) {
		if logger != nil {
			a.logger = logger
		}
	}
}

// WithApplierTracer attaches an OpenTelemetry tracer to the command applier.
func WithApplierTracer(tracer trace.Tracer) ApplierOption {
	return func(a *answerApplier) {
		if tracer != nil {
			a.tracer = tracer
		}
	}
}

type applierIdemKey struct {
	accountID string
	key       string
}

type applierIdemEntry struct {
	payloadHash string
	result      ports.CommandResult
}

type answerApplier struct {
	answerer BotAnswerer
	logger   *slog.Logger
	tracer   trace.Tracer

	mu        sync.RWMutex
	idemCache map[applierIdemKey]applierIdemEntry
}

// RegisterAppliers registers the bot-side CmdApprovalAnswer ("approval.answer")
// CommandApplier onto appliers.
func RegisterAppliers(appliers ports.Appliers, answerer BotAnswerer, opts ...ApplierOption) error {
	if appliers == nil {
		return fmt.Errorf("%w: appliers registry must not be nil", ports.ErrInvalidInput)
	}
	if answerer == nil {
		return fmt.Errorf("%w: answerer must not be nil", ports.ErrInvalidInput)
	}
	a := &answerApplier{
		answerer:  answerer,
		logger:    slog.New(slog.DiscardHandler),
		tracer:    otel.Tracer("github.com/hugo-ai/hugo/internal/cloud/api/approvals"),
		idemCache: make(map[applierIdemKey]applierIdemEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(a)
		}
	}
	if err := appliers.Register(CmdApprovalAnswer, a.Apply); err != nil {
		return fmt.Errorf("approvals: register applier %q: %w", CmdApprovalAnswer, err)
	}
	return nil
}

// Apply executes one queued CmdApprovalAnswer command on the bot side.
// Permanent validation, policy, missing-target, and already-answered errors
// return CommandResult{Rejected: true, Reason: ...} with a nil error so the
// inbox never retries them; transient storage/audit errors return err for retry.
func (a *answerApplier) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := a.tracer.Start(ctx, "api.approvals.apply_command",
		trace.WithAttributes(attribute.String("approvals.command_type", CmdApprovalAnswer)))
	defer span.End()

	var payload AnswerCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		a.log(ctx, slog.LevelWarn, acct, "", "", "applier_invalid_payload")
		return rejectCommand("invalid_payload", nil), nil
	}
	payload.ApprovalID = strings.TrimSpace(payload.ApprovalID)
	payload.Answer = strings.TrimSpace(payload.Answer)
	payload.AnsweredBy = strings.TrimSpace(payload.AnsweredBy)
	payload.Note = strings.TrimSpace(payload.Note)
	payload.IdempotencyKey = strings.TrimSpace(payload.IdempotencyKey)

	if payload.ApprovalID == "" || len(payload.ApprovalID) > maxApprovalIDLen {
		return rejectCommand("invalid_payload", nil), nil
	}
	if !isValidAnswerKind(payload.Answer) {
		return rejectCommand("invalid_payload", nil), nil
	}
	if len(payload.Note) > maxNoteLen {
		return rejectCommand("invalid_payload", nil), nil
	}
	// F2 human-only enforcement on bot-side command application as well.
	if payload.Untrusted || payload.Tainted || !isAllowedHumanSource(payload.Source) || !isAllowedHumanSource(payload.Origin) || isUntrustedActorString(payload.AnsweredBy) {
		a.log(ctx, slog.LevelWarn, acct, "", "", "applier_denied_untrusted")
		return rejectCommand("untrusted_actor", nil), nil
	}

	if res, hit, conflict := a.checkIdempotency(acct, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectCommand("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	updated, err := a.answerer.ApplyAnswer(ctx, payload)
	if err != nil {
		return a.classifyError(ctx, acct, err)
	}

	ans := payload.Answer
	if updated.Answer != nil && *updated.Answer != "" {
		ans = *updated.Answer
	}
	by := payload.AnsweredBy
	if updated.AnsweredBy != nil && *updated.AnsweredBy != "" {
		by = *updated.AnsweredBy
	}
	res := okCommand(AnswerCommandAck{
		ApprovalID: updated.ID,
		Status:     updated.Status,
		Answer:     ans,
		AnsweredBy: by,
	})
	a.recordIdempotency(acct, payload.IdempotencyKey, cmd.Payload, res)
	botID, _ := extractDetailBotAndDevice(updated.Detail)
	a.log(ctx, slog.LevelInfo, acct, botID, updated.RunID, "applier_applied")
	return res, nil
}

func (a *answerApplier) classifyError(ctx context.Context, acct string, err error) (ports.CommandResult, error) {
	switch {
	case errors.Is(err, cards.ErrUntrustedAnswer):
		a.log(ctx, slog.LevelWarn, acct, "", "", "applier_denied_untrusted")
		return rejectCommand("untrusted_actor", nil), nil
	case errors.Is(err, ports.ErrNotFound), errors.Is(err, cards.ErrNotFound), errors.Is(err, ports.ErrApprovalNotFound):
		a.log(ctx, slog.LevelInfo, acct, "", "", "applier_not_found")
		return rejectCommand("not_found", nil), nil
	case errors.Is(err, ports.ErrConflict), errors.Is(err, cards.ErrAlreadyAnswered), errors.Is(err, ports.ErrApprovalAlreadyAnswered):
		a.log(ctx, slog.LevelInfo, acct, "", "", "applier_already_answered")
		return rejectCommand("already_answered", nil), nil
	case errors.Is(err, cards.ErrExpired):
		a.log(ctx, slog.LevelInfo, acct, "", "", "applier_expired")
		return rejectCommand("expired", nil), nil
	case errors.Is(err, ports.ErrInvalidInput):
		a.log(ctx, slog.LevelInfo, acct, "", "", "applier_invalid_input")
		return rejectCommand("invalid_input", nil), nil
	case errors.Is(err, ports.ErrMissingAccount):
		return rejectCommand("missing_account", nil), nil
	default:
		// Transient database, audit, or runtime errors are returned so the
		// bot command inbox retries with backoff.
		a.log(ctx, slog.LevelError, acct, "", "", "applier_transient_error")
		return ports.CommandResult{}, err
	}
}

func (a *answerApplier) checkIdempotency(acct, key string, rawPayload []byte) (ports.CommandResult, bool, bool) {
	if key == "" {
		return ports.CommandResult{}, false, false
	}
	sum := sha256.Sum256(rawPayload)
	hash := hex.EncodeToString(sum[:])

	a.mu.RLock()
	entry, ok := a.idemCache[applierIdemKey{accountID: acct, key: key}]
	a.mu.RUnlock()
	if !ok {
		return ports.CommandResult{}, false, false
	}
	if entry.payloadHash != hash {
		return ports.CommandResult{}, false, true
	}
	res := entry.result
	var ack AnswerCommandAck
	if len(res.Data) > 0 && json.Unmarshal(res.Data, &ack) == nil {
		ack.Idempotent = true
		if b, err := json.Marshal(ack); err == nil {
			res.Data = b
		}
	}
	return res, true, false
}

func (a *answerApplier) recordIdempotency(acct, key string, rawPayload []byte, res ports.CommandResult) {
	if key == "" {
		return
	}
	sum := sha256.Sum256(rawPayload)
	entry := applierIdemEntry{
		payloadHash: hex.EncodeToString(sum[:]),
		result:      res,
	}
	a.mu.Lock()
	a.idemCache[applierIdemKey{accountID: acct, key: key}] = entry
	a.mu.Unlock()
}

func (a *answerApplier) log(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string) {
	if a.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("service", "hugod"),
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
	a.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

func prepareCommandContext(ctx context.Context, cmd ports.Command) (context.Context, string, ports.CommandResult, bool) {
	cmdAcct := strings.TrimSpace(cmd.AccountID)
	ctxAcct, hasCtxAcct := ports.AccountFromContext(ctx)
	if cmdAcct == "" {
		cmdAcct = strings.TrimSpace(ctxAcct)
	}
	if cmdAcct == "" {
		return ctx, "", rejectCommand("missing_account", nil), false
	}
	if hasCtxAcct && strings.TrimSpace(ctxAcct) != "" && strings.TrimSpace(ctxAcct) != cmdAcct {
		return ctx, "", rejectCommand("account_mismatch", nil), false
	}
	return ports.WithAccount(ctx, cmdAcct), cmdAcct, ports.CommandResult{}, true
}

func okCommand(data any) ports.CommandResult {
	var raw json.RawMessage
	if data != nil {
		if b, err := json.Marshal(data); err == nil {
			raw = b
		}
	}
	return ports.CommandResult{
		Rejected: false,
		Data:     raw,
	}
}

func rejectCommand(reason string, data any) ports.CommandResult {
	var raw json.RawMessage
	if data != nil {
		if b, err := json.Marshal(data); err == nil {
			raw = b
		}
	}
	return ports.CommandResult{
		Rejected: true,
		Reason:   reason,
		Data:     raw,
	}
}

// --- Bot-local HTTP handlers for hugod ---

// LocalConfig configures LocalHandler so hugod serves the exact same three
// OpenAPI approval operations locally and over forwarded yamux tunnel streams.
type LocalConfig struct {
	// Repo reads local SQLite approvals scoped by account.
	Repo ports.ApprovalRepo[approvalsstore.Approval]

	// Answerer executes approval answers locally (e.g. NewCardsAnswerer or NewRepoAnswerer).
	Answerer BotAnswerer

	// Enforcer optionally enforces Casbin authorization for tunnel callers.
	Enforcer Authorizer

	// Audit records fail-closed refusal audit events when configured.
	Audit AuditRecorder

	// Clock supplies deterministic UTC timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger emits structured api.api_approvals logs.
	Logger *slog.Logger

	// Tracer emits OTel spans.
	Tracer trace.Tracer

	// ApprovalsCounter optionally records the catalog hugo.approvals counter.
	ApprovalsCounter telemetry.Int64Counter
}

// LocalHandler implements listApprovals, getApproval, and answerApproval for
// hugod over local SQLite / cards.Service using generated api/gen types.
type LocalHandler struct {
	repo             ports.ApprovalRepo[approvalsstore.Approval]
	answerer         BotAnswerer
	enforcer         Authorizer
	audit            AuditRecorder
	clock            ports.Clock
	logger           *slog.Logger
	tracer           trace.Tracer
	approvalsCounter telemetry.Int64Counter

	idemMu sync.Mutex
	idem   map[string]cachedAnswer
}

// NewLocalHandler constructs a bot-local approvals handler for hugod.
func NewLocalHandler(cfg LocalConfig) (*LocalHandler, error) {
	if cfg.Repo == nil {
		return nil, fmt.Errorf("%w: local approvals repo must not be nil", ports.ErrInvalidInput)
	}
	if cfg.Answerer == nil {
		cfg.Answerer = NewRepoAnswerer(cfg.Repo, cfg.Audit, cfg.Clock)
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
	return &LocalHandler{
		repo:             cfg.Repo,
		answerer:         cfg.Answerer,
		enforcer:         cfg.Enforcer,
		audit:            cfg.Audit,
		clock:            clk,
		logger:           logger,
		tracer:           tracer,
		approvalsCounter: cfg.ApprovalsCounter,
		idem:             make(map[string]cachedAnswer),
	}, nil
}

// ListApprovals handles GET /api/v1/approvals on hugod.
func (h *LocalHandler) ListApprovals(ctx context.Context, req gen.ListApprovalsRequestObject) (gen.ListApprovalsResponseObject, error) {
	cloudLike, err := NewHandler(Config{
		Repo:        h.repo,
		Enforcer:    h.enforcer,
		Audit:       h.audit,
		Clock:       h.clock,
		Logger:      h.logger,
		Tracer:      h.tracer,
		ServiceName: "hugod",
	})
	if err != nil {
		return nil, err
	}
	return cloudLike.ListApprovals(enrichLocalContext(ctx), req)
}

// GetApproval handles GET /api/v1/approvals/{approvalId} on hugod.
func (h *LocalHandler) GetApproval(ctx context.Context, req gen.GetApprovalRequestObject) (gen.GetApprovalResponseObject, error) {
	cloudLike, err := NewHandler(Config{
		Repo:        h.repo,
		Enforcer:    h.enforcer,
		Audit:       h.audit,
		Clock:       h.clock,
		Logger:      h.logger,
		Tracer:      h.tracer,
		ServiceName: "hugod",
	})
	if err != nil {
		return nil, err
	}
	return cloudLike.GetApproval(enrichLocalContext(ctx), req)
}

// AnswerApproval handles POST /api/v1/approvals/{approvalId}/answer on hugod,
// applying the answer locally via BotAnswerer (e.g. cards.Service) and
// returning 200 OK with the generated gen.Approval response.
func (h *LocalHandler) AnswerApproval(ctx context.Context, req gen.AnswerApprovalRequestObject) (gen.AnswerApprovalResponseObject, error) {
	ctx = enrichLocalContext(ctx)
	ctx, span := h.tracer.Start(ctx, "api.approvals.local.answer")
	defer span.End()

	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	acctID := strings.TrimSpace(principal.AccountID)
	if acctID == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			acctID = strings.TrimSpace(ctxAcct)
		}
	}
	if acctID == "" || (!hasPrincipal && h.enforcer != nil) {
		return answerProblemResp(http.StatusUnauthorized,
			problemResp(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required"),
		), nil
	}

	if h.enforcer != nil {
		sub := safeActorID(principal)
		dom := "acct:" + acctID
		allowed, err := h.enforcer.Enforce(ctx, sub, dom, "approval", "answer")
		if err != nil {
			return answerProblemResp(http.StatusServiceUnavailable,
				problemResp(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable"),
			), nil
		}
		if !allowed {
			return answerProblemResp(http.StatusForbidden,
				problemResp(ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden"),
			), nil
		}
	}

	id := strings.TrimSpace(req.ApprovalId)
	if id == "" || len(id) > maxApprovalIDLen || strings.ContainsAny(id, " \t\r\n") {
		return answerProblemResp(http.StatusUnprocessableEntity,
			validationProblem(ctx, "/approvalId", "approvalId must be a non-empty identifier of at most 26 characters"),
		), nil
	}

	acctCtx := ports.WithAccount(ctx, acctID)
	if untrusted, _ := isUntrustedPrincipalOrBody(principal, req.Body); untrusted {
		if h.audit != nil {
			if err := h.audit.Record(acctCtx, AuditEntry{
				Actor:   safeActorID(principal),
				Action:  "approval.answer",
				Target:  id,
				Outcome: "denied_untrusted",
			}); err != nil {
				return answerProblemResp(http.StatusServiceUnavailable,
					problemResp(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "audit log unavailable"),
				), nil
			}
		}
		return answerProblemResp(http.StatusForbidden,
			problemResp(ctx, http.StatusForbidden, httpx.CodeForbidden, "only a human may answer an approval card"),
		), nil
	}

	parsed, valErr := parseAndValidateAnswerBody(req.Body)
	if valErr != nil {
		return answerProblemResp(http.StatusUnprocessableEntity,
			validationProblem(ctx, valErr.pointer, valErr.message),
		), nil
	}

	idemKey := ""
	if req.Params.IdempotencyKey != nil {
		idemKey = strings.TrimSpace(string(*req.Params.IdempotencyKey))
		if len(idemKey) > httpx.MaxIdempotencyKeyLength {
			return answerProblemResp(http.StatusUnprocessableEntity,
				validationProblem(ctx, "/Idempotency-Key", fmt.Sprintf("Idempotency-Key exceeds maximum length of %d bytes", httpx.MaxIdempotencyKeyLength)),
			), nil
		}
	}

	bodyHash := hashAnswerRequest(id, parsed.answer, parsed.note)
	if idemKey != "" {
		now := h.clock.Now().UTC()
		h.idemMu.Lock()
		entry, ok := h.idem[acctID+"\x00"+idemKey]
		if ok && !entry.expires.IsZero() && now.After(entry.expires) {
			delete(h.idem, acctID+"\x00"+idemKey)
			ok = false
		}
		h.idemMu.Unlock()
		if ok {
			if entry.bodyHash != bodyHash {
				return answerProblemResp(http.StatusConflict,
					problemResp(ctx, http.StatusConflict, httpx.CodeIdempotencyKeyReuse, "Idempotency-Key was previously used with a different request payload"),
				), nil
			}
			return entry.resp, nil
		}
	}

	updated, err := h.answerer.ApplyAnswer(acctCtx, AnswerCommand{
		ApprovalID:     id,
		Answer:         parsed.answer,
		AnsweredBy:     humanActorID(principal),
		Note:           parsed.note,
		IdempotencyKey: idemKey,
		Source:         "human",
	})
	if err != nil {
		switch {
		case errors.Is(err, cards.ErrUntrustedAnswer):
			return answerProblemResp(http.StatusForbidden,
				problemResp(ctx, http.StatusForbidden, httpx.CodeForbidden, "only a human may answer an approval card"),
			), nil
		case errors.Is(err, ports.ErrNotFound), errors.Is(err, cards.ErrNotFound), errors.Is(err, ports.ErrApprovalNotFound):
			return answerProblemResp(http.StatusNotFound,
				problemResp(ctx, http.StatusNotFound, httpx.CodeNotFound, "approval not found"),
			), nil
		case errors.Is(err, ports.ErrConflict), errors.Is(err, cards.ErrAlreadyAnswered), errors.Is(err, ports.ErrApprovalAlreadyAnswered):
			return answerProblemResp(http.StatusConflict,
				problemResp(ctx, http.StatusConflict, httpx.CodeApprovalAlreadyAnswered, "approval card is already answered"),
			), nil
		case errors.Is(err, cards.ErrExpired):
			return answerProblemResp(http.StatusConflict,
				problemResp(ctx, http.StatusConflict, httpx.CodeConflict, "approval card has expired"),
			), nil
		case errors.Is(err, ports.ErrInvalidInput):
			return answerProblemResp(http.StatusUnprocessableEntity,
				validationProblem(ctx, "/answer", "invalid approval answer"),
			), nil
		default:
			return answerProblemResp(http.StatusServiceUnavailable,
				problemResp(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "failed to record approval answer"),
			), nil
		}
	}

	resp := gen.AnswerApproval200JSONResponse{
		Body: toGenApproval(updated),
		Headers: gen.AnswerApproval200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
	if idemKey != "" {
		h.idemMu.Lock()
		h.idem[acctID+"\x00"+idemKey] = cachedAnswer{
			bodyHash: bodyHash,
			resp:     resp,
			expires:  h.clock.Now().UTC().Add(httpx.DefaultIdempotencyTTL),
		}
		h.idemMu.Unlock()
	}
	k := strings.TrimSpace(updated.Kind)
	if k == "" {
		k = "unknown"
	}
	h.approvalsCounter.Add(ctx, 1,
		attribute.String("kind", k),
		attribute.String("answer", parsed.answer),
	)
	return resp, nil
}

// WrapLocalServer composes h onto base so hugod serves listApprovals,
// getApproval, and answerApproval via h while delegating other routes to base.
func WrapLocalServer(base gen.ServerInterface, h *LocalHandler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	return &localApprovalsServer{
		ServerInterface: base,
		handler:         h,
	}
}

type localApprovalsServer struct {
	gen.ServerInterface
	handler *LocalHandler
}

func (s *localApprovalsServer) ListApprovals(w http.ResponseWriter, r *http.Request, params gen.ListApprovalsParams) {
	ctx := withRequestURL(r.Context(), r.URL)
	resp, err := s.handler.ListApprovals(ctx, gen.ListApprovalsRequestObject{Params: params})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitListApprovalsResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

func (s *localApprovalsServer) GetApproval(w http.ResponseWriter, r *http.Request, approvalId string) {
	resp, err := s.handler.GetApproval(r.Context(), gen.GetApprovalRequestObject{ApprovalId: approvalId})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitGetApprovalResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

func (s *localApprovalsServer) AnswerApproval(w http.ResponseWriter, r *http.Request, approvalId string, params gen.AnswerApprovalParams) {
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

	resp, err := s.handler.AnswerApproval(r.Context(), gen.AnswerApprovalRequestObject{
		ApprovalId: approvalId,
		Params:     params,
		Body:       &body,
	})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitAnswerApprovalResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

// enrichLocalContext bridges hugod's internal/bot/api.Identity into
// enforcer.Principal and ports.Account so local handlers share the exact same
// authorization and F2 untrusted-actor checks as hugo-cloud.
func enrichLocalContext(ctx context.Context) context.Context {
	if _, ok := enforcer.PrincipalFromContext(ctx); ok {
		return ctx
	}
	if id, ok := botapi.IdentityFromContext(ctx); ok {
		acct := strings.TrimSpace(id.AccountID)
		actor := strings.TrimSpace(id.Actor)
		uid := actor
		if after, found := strings.CutPrefix(actor, "user:"); found {
			uid = after
		}
		p := enforcer.Principal{
			Subject:    actor,
			UserID:     uid,
			AccountID:  acct,
			AuthMethod: "local",
		}
		if id.IsOwner && (p.Subject == "" || p.Subject == botapi.LocalOwnerActor) {
			p.Subject = "role:owner"
		}
		ctx = enforcer.WithPrincipal(ctx, p)
		if acct != "" {
			ctx = ports.WithAccount(ctx, acct)
		}
	}
	return ctx
}

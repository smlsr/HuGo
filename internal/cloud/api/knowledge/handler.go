// Package knowledge implements the 9 HUGO Cloud layered knowledge and learning
// proposal HTTP API operations (listKnowledgeEntries, getKnowledgeEntry,
// putKnowledgeEntry, deleteKnowledgeEntry, listKnowledgeRevisions,
// undoKnowledgeEntry, approveKnowledgeProposal, rejectKnowledgeProposal,
// promoteKnowledgeEntry) with Casbin RBAC, optimistic concurrency, hash-chained
// audit logging, and AsyncAPI event emission per docs/spec/DOMAIN-FLOWS.md F13,
// docs/spec/DECISIONS.md D-043, and ticket CAP-KNOWLEDGE-API.
package knowledge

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
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	kcore "github.com/hugo-ai/hugo/internal/knowledge"
	policyaudit "github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// EventCapKnowledgeAPI is the canonical structured log event name for CAP-KNOWLEDGE-API.
	EventCapKnowledgeAPI = "cap.cap_knowledge_api"

	maxIdentifierLen = 26
	maxScopeLen      = 128
	maxKeyLen        = 256
	maxTitleLen      = 256
	maxSummaryLen    = 1024
)

var (
	reULID           = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	errMalformedJSON = errors.New("malformed json")
)

// AuditSink records hash-chained audit rows for privileged knowledge mutations
// (approvals, rejections, promotions, deletions, and global_knowledge writes).
type AuditSink interface {
	Record(ctx context.Context, entry policyaudit.Entry) (approvals.AuditEvent, error)
}

var _ AuditSink = (*policyaudit.Recorder)(nil)

// Config configures a Handler serving the 9 OpenAPI knowledge operations.
type Config struct {
	// Repo is the tenant-scoped layered knowledge repository (required).
	Repo ports.KnowledgeRepo

	// Service optionally supplies a pre-configured core knowledge engine. When
	// nil, NewHandler constructs one over Repo with Bus disabled so Handler
	// emits canonical typed gen.EventEnvelope messages without duplicates.
	Service *kcore.Service

	// Tx optionally supplies transaction support for the core knowledge service.
	Tx ports.Tx

	// Bus optionally publishes canonical typed gen.EventEnvelope messages for
	// knowledge.updated, knowledge.proposed, and knowledge.approved.
	Bus ports.Bus

	// Audit optionally records hash-chained audit rows before governance
	// mutations (approve, reject, promote, delete, global_knowledge writes).
	// When configured, persistence failures fail closed with 503.
	Audit AuditSink

	// IdempotencyRepo stores principal-scoped Idempotency-Key responses for
	// mutation retries. Defaults to a concurrency-safe in-memory repository.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// Enforcer, EnforcerInterface, and ResolveEnforcer supply the Casbin
	// enforcer invoked fail-closed on every operation. If none resolves to a
	// non-nil enforcer, Handler fails closed with 503.
	Enforcer          *authzenforcer.Enforcer
	EnforcerInterface app.Enforcer
	ResolveEnforcer   func() app.Enforcer
	RefusalAuditor    authzenforcer.AuditRecorder

	// Secrets supplies additional runtime secret strings scrubbed from inputs/outputs.
	Secrets []contextasm.NamedSecret

	// MaxBodyBytes bounds JSON request body decoding (defaults to httpx.DefaultMaxBodyBytes).
	MaxBodyBytes int64

	// MaxContentBytes bounds entry content length (defaults to kcore.DefaultMaxContentBytes).
	MaxContentBytes int

	// Clock supplies wall timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured cap.cap_knowledge_api events without secrets or content.
	Logger *slog.Logger

	// Telemetry supplies OTel tracers and loggers.
	Telemetry *telemetry.Providers
}

// Handler implements the 9 OpenAPI knowledge operations on gen.ServerInterface.
type Handler struct {
	repo            ports.KnowledgeRepo
	service         *kcore.Service
	bus             ports.Bus
	audit           AuditSink
	idempotency     *httpx.IdempotencyMiddleware
	enforcer        *authzenforcer.Enforcer
	enforcerIface   app.Enforcer
	resolveEnf      func() app.Enforcer
	refusalAuditor  authzenforcer.AuditRecorder
	maxBodyBytes    int64
	maxContentBytes int
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
	eventSeq        atomic.Int64
}

// NewHandler validates cfg and constructs a knowledge API Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Repo == nil {
		return nil, fmt.Errorf("%w: knowledge handler requires Repo", ports.ErrInvalidInput)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = httpx.DefaultMaxBodyBytes
	}
	maxContent := cfg.MaxContentBytes
	if maxContent <= 0 {
		maxContent = kcore.DefaultMaxContentBytes
	}

	var (
		logger *slog.Logger
		tracer trace.Tracer
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.cloud.api.knowledge")
		}
		logger = cfg.Telemetry.Logger
	}
	if cfg.Logger != nil {
		logger = cfg.Logger
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.cloud.api.knowledge")
	}

	svc := cfg.Service
	if svc == nil {
		var err error
		svc, err = kcore.NewService(kcore.Config{
			Repo:            cfg.Repo,
			Tx:              cfg.Tx,
			Secrets:         cfg.Secrets,
			MaxContentBytes: maxContent,
			Clock:           clk,
			Telemetry:       cfg.Telemetry,
		})
		if err != nil {
			return nil, fmt.Errorf("api/knowledge: init service: %w", err)
		}
	}

	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = fakes.NewMemoryRepo[httpx.IdempotencyRecord](
			httpx.IdempotencyRecordID,
			fakes.WithClone(httpx.CloneIdempotencyRecord),
		)
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:         idemRepo,
		Clock:        clk,
		MaxBodyBytes: maxBody,
	})

	return &Handler{
		repo:            cfg.Repo,
		service:         svc,
		bus:             cfg.Bus,
		audit:           cfg.Audit,
		idempotency:     idemMW,
		enforcer:        cfg.Enforcer,
		enforcerIface:   cfg.EnforcerInterface,
		resolveEnf:      cfg.ResolveEnforcer,
		refusalAuditor:  cfg.RefusalAuditor,
		maxBodyBytes:    maxBody,
		maxContentBytes: maxContent,
		clock:           clk,
		logger:          logger,
		tracer:          tracer,
	}, nil
}

// ListKnowledgeEntries handles GET /api/v1/knowledge (`listKnowledgeEntries`).
func (h *Handler) ListKnowledgeEntries(w http.ResponseWriter, r *http.Request, params gen.ListKnowledgeEntriesParams) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.knowledge.list")
	defer span.End()

	ctx, _, accountID, _, ok := h.authorizeOperation(w, r.WithContext(ctx), "listKnowledgeEntries")
	if !ok {
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_page_params")
		h.writeError(w, r.WithContext(ctx), accountID, "", "", "listKnowledgeEntries", "invalid_page_params", err)
		return
	}

	var layer ports.KnowledgeLayer
	if params.Layer != nil && strings.TrimSpace(string(*params.Layer)) != "" {
		rawLayer := gen.KnowledgeLayer(strings.TrimSpace(string(*params.Layer)))
		if !rawLayer.Valid() {
			h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "listKnowledgeEntries", "/query/layer", "invalid knowledge layer")
			return
		}
		layer = ports.KnowledgeLayer(rawLayer)
	}

	var status ports.KnowledgeStatus
	if params.Status != nil && strings.TrimSpace(string(*params.Status)) != "" {
		rawStatus := gen.KnowledgeStatus(strings.TrimSpace(string(*params.Status)))
		if !rawStatus.Valid() {
			h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "listKnowledgeEntries", "/query/status", "invalid knowledge status")
			return
		}
		status = ports.KnowledgeStatus(rawStatus)
	}

	scopeID := ""
	if params.ScopeId != nil {
		scopeID = strings.TrimSpace(*params.ScopeId)
	}
	if len(scopeID) > maxScopeLen {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "listKnowledgeEntries", "/query/scope_id", "scope_id exceeds maximum length")
		return
	}

	keyFilter := ""
	if params.Key != nil {
		keyFilter = strings.TrimSpace(*params.Key)
	}
	if len(keyFilter) > maxKeyLen {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "listKnowledgeEntries", "/query/key", "key exceeds maximum length")
		return
	}

	searchQuery := ""
	if params.Q != nil {
		searchQuery = strings.TrimSpace(*params.Q)
	}
	if len(searchQuery) > maxKeyLen {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "listKnowledgeEntries", "/query/q", "q exceeds maximum length")
		return
	}

	page, err := h.service.List(ctx, kcore.ListRequest{
		Layer:   layer,
		ScopeID: scopeID,
		Status:  status,
		Key:     keyFilter,
		Query:   searchQuery,
		Cursor:  pageParams.Cursor,
		Limit:   pageParams.Limit,
	})
	if err != nil {
		if pageParams.Cursor != "" && errors.Is(err, ports.ErrInvalidInput) {
			err = httpx.ErrInvalidCursor
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, "", "", "listKnowledgeEntries", err)
		return
	}

	items := make([]gen.KnowledgeEntry, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, toGenKnowledgeEntry(row, h.service.Scrub))
	}

	resp := gen.KnowledgeEntryList{Items: items}
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.NextCursor = &next
		httpx.WriteNextLink(w, r, next)
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(attribute.Int("item_count", len(items)))
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, "", "", "listKnowledgeEntries", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// GetKnowledgeEntry handles GET /api/v1/knowledge/{entryId} (`getKnowledgeEntry`).
func (h *Handler) GetKnowledgeEntry(w http.ResponseWriter, r *http.Request, entryID string) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.knowledge.get")
	defer span.End()

	ctx, principal, accountID, _, ok := h.authorizeOperation(w, r.WithContext(ctx), "getKnowledgeEntry")
	if !ok {
		return
	}

	id, ok := h.validateEntryIDOrNotFound(w, r.WithContext(ctx), principal, accountID, entryID, "knowledge", "read", "getKnowledgeEntry")
	if !ok {
		return
	}

	entry, err := h.service.Get(ctx, id)
	if errors.Is(err, ports.ErrNotFound) {
		h.rejectEntryNotFound(w, r.WithContext(ctx), principal, accountID, "knowledge", "read", "getKnowledgeEntry")
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "get_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, "", "", "getKnowledgeEntry", err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, derefString(entry.SourceBotID), derefString(entry.SourceRunID), "getKnowledgeEntry", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenKnowledgeEntry(entry, h.service.Scrub))
}

// PutKnowledgeEntry handles PUT /api/v1/knowledge (`putKnowledgeEntry`).
func (h *Handler) PutKnowledgeEntry(w http.ResponseWriter, r *http.Request, _ gen.PutKnowledgeEntryParams) {
	ctx, principal, accountID, platformAuthz, ok := h.authorizeOperation(w, r, "putKnowledgeEntry")
	if !ok {
		return
	}
	h.runWithIdempotency(w, r.WithContext(ctx), accountID, principal, func(rw http.ResponseWriter, req *http.Request) {
		h.handlePutKnowledgeEntry(rw, req, principal, accountID, platformAuthz)
	})
}

func (h *Handler) handlePutKnowledgeEntry(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID string,
	platformAuthz bool,
) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.knowledge.put")
	defer span.End()

	var body gen.PutKnowledgeEntryJSONRequestBody
	if err := h.decodeStrictJSONWithRequired(w, r, &body, "layer", "key", "content", "base_rev"); err != nil {
		h.writeDecodeError(w, r.WithContext(ctx), accountID, "", "", "putKnowledgeEntry", err)
		return
	}

	if !body.Layer.Valid() {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "putKnowledgeEntry", "/layer", "invalid knowledge layer")
		return
	}
	layer := ports.KnowledgeLayer(body.Layer)

	key := strings.TrimSpace(body.Key)
	if key == "" || len(key) > maxKeyLen {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "putKnowledgeEntry", "/key", "key must be 1 to 256 characters")
		return
	}
	if !utf8.ValidString(body.Content) {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "putKnowledgeEntry", "/content", "content must be valid UTF-8")
		return
	}
	if len(body.Content) > h.maxContentBytes {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "putKnowledgeEntry", "/content", fmt.Sprintf("content exceeds max size of %d bytes", h.maxContentBytes))
		return
	}
	if body.BaseRev < 0 {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "putKnowledgeEntry", "/base_rev", "base_rev must be a non-negative integer")
		return
	}

	var status ports.KnowledgeStatus
	if body.Status != nil && strings.TrimSpace(string(*body.Status)) != "" {
		if !body.Status.Valid() {
			h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "putKnowledgeEntry", "/status", "invalid knowledge status")
			return
		}
		status = ports.KnowledgeStatus(*body.Status)
	}

	entryID := ""
	if body.EntryId != nil && strings.TrimSpace(*body.EntryId) != "" {
		var idErr error
		entryID, idErr = validateULID(*body.EntryId, "/entry_id")
		if idErr != nil {
			h.writeError(w, r.WithContext(ctx), accountID, "", "", "putKnowledgeEntry", "validation_failed", idErr)
			return
		}
	}

	botID := ""
	if body.BotId != nil && strings.TrimSpace(*body.BotId) != "" {
		var idErr error
		botID, idErr = validateULID(*body.BotId, "/bot_id")
		if idErr != nil {
			h.writeError(w, r.WithContext(ctx), accountID, "", "", "putKnowledgeEntry", "validation_failed", idErr)
			return
		}
	}

	runID := ""
	if body.RunId != nil && strings.TrimSpace(*body.RunId) != "" {
		var idErr error
		runID, idErr = validateULID(*body.RunId, "/run_id")
		if idErr != nil {
			h.writeError(w, r.WithContext(ctx), accountID, botID, "", "putKnowledgeEntry", "validation_failed", idErr)
			return
		}
	}

	scopeID := ""
	if body.ScopeId != nil {
		scopeID = strings.TrimSpace(*body.ScopeId)
	}
	if layer == ports.KnowledgeLayerGlobal && scopeID == "" {
		scopeID = accountID
	} else if layer == ports.KnowledgeLayerAgent && scopeID == "" && botID != "" {
		scopeID = botID
	}
	if len(scopeID) > maxScopeLen {
		h.writeValidationError(w, r.WithContext(ctx), accountID, botID, runID, "putKnowledgeEntry", "/scope_id", "scope_id exceeds maximum length")
		return
	}

	title := ""
	if body.Title != nil {
		title = strings.TrimSpace(*body.Title)
		if len(title) > maxTitleLen {
			h.writeValidationError(w, r.WithContext(ctx), accountID, botID, runID, "putKnowledgeEntry", "/title", "title exceeds maximum length")
			return
		}
	}
	summary := ""
	if body.Summary != nil {
		summary = strings.TrimSpace(*body.Summary)
		if len(summary) > maxSummaryLen {
			h.writeValidationError(w, r.WithContext(ctx), accountID, botID, runID, "putKnowledgeEntry", "/summary", "summary exceeds maximum length")
			return
		}
	}

	// Enforce Casbin `knowledge:admin` for any direct write to `global_knowledge`
	// (no hand-written role checks; AC-3).
	if layer == ports.KnowledgeLayerGlobal {
		if !h.enforceSecondaryAction(w, r.WithContext(ctx), principal, accountID, platformAuthz, "putKnowledgeEntry", "knowledge", "admin") {
			return
		}
	}

	if entryID != "" {
		existing, getErr := h.repo.Get(ctx, entryID)
		if errors.Is(getErr, ports.ErrNotFound) {
			if body.BaseRev > 0 {
				h.rejectEntryNotFound(w, r.WithContext(ctx), principal, accountID, "knowledge", "write", "putKnowledgeEntry")
				return
			}
		} else if getErr != nil {
			h.writeDomainError(w, r.WithContext(ctx), accountID, botID, runID, "putKnowledgeEntry", getErr)
			return
		} else {
			if existing.Layer == ports.KnowledgeLayerGlobal && layer != ports.KnowledgeLayerGlobal {
				if !h.enforceSecondaryAction(w, r.WithContext(ctx), principal, accountID, platformAuthz, "putKnowledgeEntry", "knowledge", "admin") {
					return
				}
			}
			if existing.Layer != layer {
				h.writeValidationError(w, r.WithContext(ctx), accountID, botID, runID, "putKnowledgeEntry", "/layer", "entry layer cannot be changed via putKnowledgeEntry; use promoteKnowledgeEntry")
				return
			}
		}
	}

	if layer == ports.KnowledgeLayerGlobal {
		if !h.recordGovernanceAudit(w, r.WithContext(ctx), principal, accountID, botID, runID, "putKnowledgeEntry", "knowledge.write_global", fmt.Sprintf("knowledge:%s/%s/%s", layer, scopeID, key), "allowed") {
			return
		}
	}

	actor := actorFromPrincipal(principal, runID)
	res, err := h.service.Write(ctx, kcore.WriteRequest{
		EntryID:     entryID,
		Layer:       layer,
		ScopeID:     scopeID,
		Key:         key,
		Title:       title,
		Content:     body.Content,
		Summary:     summary,
		BaseRev:     body.BaseRev,
		Status:      status,
		SourceBotID: botID,
		Actor:       actor,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "write_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, botID, runID, "putKnowledgeEntry", err)
		return
	}

	if res.Entry.Status == ports.KnowledgeStatusProposed {
		h.publishProposed(ctx, accountID, res.Entry, res.RevisionID, res.LearningUpdate.Summary, res.Entry.UpdatedBy)
	} else {
		h.publishUpdated(ctx, accountID, res.Entry, res.RevisionID, res.LearningUpdate.Summary, res.Entry.UpdatedBy)
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(
		attribute.String("layer", string(res.Entry.Layer)),
		attribute.String("status", string(res.Entry.Status)),
		attribute.Int64("rev", res.Entry.Rev),
	)
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, derefString(res.Entry.SourceBotID), derefString(res.Entry.SourceRunID), "putKnowledgeEntry", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenKnowledgeEntry(res.Entry, h.service.Scrub))
}

// DeleteKnowledgeEntry handles DELETE /api/v1/knowledge/{entryId} (`deleteKnowledgeEntry`).
func (h *Handler) DeleteKnowledgeEntry(w http.ResponseWriter, r *http.Request, entryID string, _ gen.DeleteKnowledgeEntryParams) {
	ctx, principal, accountID, _, ok := h.authorizeOperation(w, r, "deleteKnowledgeEntry")
	if !ok {
		return
	}
	h.runWithIdempotency(w, r.WithContext(ctx), accountID, principal, func(rw http.ResponseWriter, req *http.Request) {
		h.handleDeleteKnowledgeEntry(rw, req, principal, accountID, entryID)
	})
}

func (h *Handler) handleDeleteKnowledgeEntry(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID, entryID string,
) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.knowledge.delete")
	defer span.End()

	id, ok := h.validateEntryIDOrNotFound(w, r.WithContext(ctx), principal, accountID, entryID, "knowledge", "admin", "deleteKnowledgeEntry")
	if !ok {
		return
	}

	existing, err := h.repo.Get(ctx, id)
	if errors.Is(err, ports.ErrNotFound) {
		h.rejectEntryNotFound(w, r.WithContext(ctx), principal, accountID, "knowledge", "admin", "deleteKnowledgeEntry")
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "lookup_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, "", "", "deleteKnowledgeEntry", err)
		return
	}

	botID := derefString(existing.SourceBotID)
	runID := derefString(existing.SourceRunID)
	target := fmt.Sprintf("knowledge:%s/%s/%s#%s", existing.Layer, existing.ScopeID, existing.Key, existing.ID)
	if !h.recordGovernanceAudit(w, r.WithContext(ctx), principal, accountID, botID, runID, "deleteKnowledgeEntry", "knowledge.delete", target, "allowed") {
		return
	}

	if err := h.repo.Delete(ctx, existing.ID); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.rejectEntryNotFound(w, r.WithContext(ctx), principal, accountID, "knowledge", "admin", "deleteKnowledgeEntry")
			return
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "delete_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, botID, runID, "deleteKnowledgeEntry", err)
		return
	}

	deleted := existing
	deleted.Status = ports.KnowledgeStatusArchived
	h.publishUpdated(ctx, accountID, deleted, "", "knowledge entry deleted", actorLabelFromPrincipal(principal))

	w.Header().Set("Cache-Control", "no-store")
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, botID, runID, "deleteKnowledgeEntry", "ok")
	w.WriteHeader(http.StatusNoContent)
}

// ListKnowledgeRevisions handles GET /api/v1/knowledge/{entryId}/revisions (`listKnowledgeRevisions`).
func (h *Handler) ListKnowledgeRevisions(w http.ResponseWriter, r *http.Request, entryID string, _ gen.ListKnowledgeRevisionsParams) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.knowledge.list_revisions")
	defer span.End()

	ctx, principal, accountID, _, ok := h.authorizeOperation(w, r.WithContext(ctx), "listKnowledgeRevisions")
	if !ok {
		return
	}

	id, ok := h.validateEntryIDOrNotFound(w, r.WithContext(ctx), principal, accountID, entryID, "knowledge", "read", "listKnowledgeRevisions")
	if !ok {
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_page_params")
		h.writeError(w, r.WithContext(ctx), accountID, "", "", "listKnowledgeRevisions", "invalid_page_params", err)
		return
	}

	page, err := h.service.ListRevisions(ctx, id, pageParams.ListOpts(nil))
	if errors.Is(err, ports.ErrNotFound) {
		h.rejectEntryNotFound(w, r.WithContext(ctx), principal, accountID, "knowledge", "read", "listKnowledgeRevisions")
		return
	}
	if err != nil {
		if pageParams.Cursor != "" && errors.Is(err, ports.ErrInvalidInput) {
			err = httpx.ErrInvalidCursor
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_revisions_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, "", "", "listKnowledgeRevisions", err)
		return
	}

	items := make([]gen.KnowledgeRevision, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, toGenKnowledgeRevision(row, h.service.Scrub))
	}

	resp := gen.KnowledgeRevisionList{Items: items}
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.NextCursor = &next
		httpx.WriteNextLink(w, r, next)
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(attribute.Int("item_count", len(items)))
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, "", "", "listKnowledgeRevisions", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// UndoKnowledgeEntry handles POST /api/v1/knowledge/{entryId}/undo (`undoKnowledgeEntry`).
func (h *Handler) UndoKnowledgeEntry(w http.ResponseWriter, r *http.Request, entryID string, _ gen.UndoKnowledgeEntryParams) {
	ctx, principal, accountID, platformAuthz, ok := h.authorizeOperation(w, r, "undoKnowledgeEntry")
	if !ok {
		return
	}
	h.runWithIdempotency(w, r.WithContext(ctx), accountID, principal, func(rw http.ResponseWriter, req *http.Request) {
		h.handleUndoKnowledgeEntry(rw, req, principal, accountID, platformAuthz, entryID)
	})
}

func (h *Handler) handleUndoKnowledgeEntry(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID string,
	platformAuthz bool,
	entryID string,
) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.knowledge.undo")
	defer span.End()

	id, ok := h.validateEntryIDOrNotFound(w, r.WithContext(ctx), principal, accountID, entryID, "knowledge", "write", "undoKnowledgeEntry")
	if !ok {
		return
	}

	var body gen.UndoKnowledgeEntryJSONRequestBody
	if err := h.decodeStrictJSON(w, r, &body); err != nil {
		h.writeDecodeError(w, r.WithContext(ctx), accountID, "", "", "undoKnowledgeEntry", err)
		return
	}

	var targetRev int64
	if body.TargetRev != nil {
		if *body.TargetRev < 0 {
			h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "undoKnowledgeEntry", "/target_rev", "target_rev must be >= 0")
			return
		}
		targetRev = *body.TargetRev
	}

	var expectedRev int64
	if body.ExpectedRev != nil {
		if *body.ExpectedRev < 1 {
			h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "undoKnowledgeEntry", "/expected_rev", "expected_rev must be >= 1")
			return
		}
		expectedRev = *body.ExpectedRev
	}

	revisionID := ""
	if body.RevisionId != nil && strings.TrimSpace(*body.RevisionId) != "" {
		var idErr error
		revisionID, idErr = validateULID(*body.RevisionId, "/revision_id")
		if idErr != nil {
			h.writeError(w, r.WithContext(ctx), accountID, "", "", "undoKnowledgeEntry", "validation_failed", idErr)
			return
		}
	}

	archiveOnRev1 := body.ArchiveOnRev1 != nil && *body.ArchiveOnRev1
	if targetRev == 0 && revisionID == "" && !archiveOnRev1 {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "undoKnowledgeEntry", "/target_rev", "target_rev >= 1, revision_id, or archive_on_rev1 is required")
		return
	}

	existing, err := h.repo.Get(ctx, id)
	if errors.Is(err, ports.ErrNotFound) {
		h.rejectEntryNotFound(w, r.WithContext(ctx), principal, accountID, "knowledge", "write", "undoKnowledgeEntry")
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "lookup_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, "", "", "undoKnowledgeEntry", err)
		return
	}

	botID := derefString(existing.SourceBotID)
	runID := derefString(existing.SourceRunID)

	if existing.Layer == ports.KnowledgeLayerGlobal {
		if !h.enforceSecondaryAction(w, r.WithContext(ctx), principal, accountID, platformAuthz, "undoKnowledgeEntry", "knowledge", "admin") {
			return
		}
		target := fmt.Sprintf("knowledge:%s/%s/%s#%s", existing.Layer, existing.ScopeID, existing.Key, existing.ID)
		if !h.recordGovernanceAudit(w, r.WithContext(ctx), principal, accountID, botID, runID, "undoKnowledgeEntry", "knowledge.undo_global", target, "allowed") {
			return
		}
	}

	res, err := h.service.Undo(ctx, kcore.UndoRequest{
		EntryID:        existing.ID,
		TargetRev:      targetRev,
		UndoRevisionID: revisionID,
		ExpectedRev:    expectedRev,
		ArchiveOnRev1:  archiveOnRev1,
		Actor:          actorFromPrincipal(principal, ""),
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "undo_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, botID, runID, "undoKnowledgeEntry", err)
		return
	}

	h.publishUpdated(ctx, accountID, res.Entry, res.RevisionID, res.LearningUpdate.Summary, res.Entry.UpdatedBy)

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(attribute.Int64("rev", res.Entry.Rev))
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, botID, runID, "undoKnowledgeEntry", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenKnowledgeEntry(res.Entry, h.service.Scrub))
}

// ApproveKnowledgeProposal handles POST /api/v1/knowledge/{entryId}/approve (`approveKnowledgeProposal`).
func (h *Handler) ApproveKnowledgeProposal(w http.ResponseWriter, r *http.Request, entryID string, _ gen.ApproveKnowledgeProposalParams) {
	ctx, principal, accountID, _, ok := h.authorizeOperation(w, r, "approveKnowledgeProposal")
	if !ok {
		return
	}
	h.runWithIdempotency(w, r.WithContext(ctx), accountID, principal, func(rw http.ResponseWriter, req *http.Request) {
		h.handleApproveKnowledgeProposal(rw, req, principal, accountID, entryID)
	})
}

func (h *Handler) handleApproveKnowledgeProposal(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID, entryID string,
) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.knowledge.approve")
	defer span.End()

	id, ok := h.validateEntryIDOrNotFound(w, r.WithContext(ctx), principal, accountID, entryID, "knowledge", "admin", "approveKnowledgeProposal")
	if !ok {
		return
	}

	var body gen.ApproveKnowledgeProposalJSONRequestBody
	if err := h.decodeStrictJSONWithRequired(w, r, &body, "expected_rev"); err != nil {
		h.writeDecodeError(w, r.WithContext(ctx), accountID, "", "", "approveKnowledgeProposal", err)
		return
	}
	if body.ExpectedRev < 1 {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "approveKnowledgeProposal", "/expected_rev", "expected_rev must be >= 1")
		return
	}

	cur, err := h.repo.Get(ctx, id)
	if errors.Is(err, ports.ErrNotFound) {
		h.rejectEntryNotFound(w, r.WithContext(ctx), principal, accountID, "knowledge", "admin", "approveKnowledgeProposal")
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "lookup_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, "", "", "approveKnowledgeProposal", err)
		return
	}

	botID := derefString(cur.SourceBotID)
	runID := derefString(cur.SourceRunID)

	if cur.Status != ports.KnowledgeStatusProposed {
		h.writeStatusConflict(w, r.WithContext(ctx), accountID, botID, runID, "approveKnowledgeProposal", cur.Status, ports.KnowledgeStatusProposed)
		return
	}
	if cur.Rev != body.ExpectedRev {
		h.writeDomainError(w, r.WithContext(ctx), accountID, botID, runID, "approveKnowledgeProposal", &kcore.ConflictError{
			EntryID:    cur.ID,
			Layer:      cur.Layer,
			ScopeID:    cur.ScopeID,
			Key:        cur.Key,
			BaseRev:    body.ExpectedRev,
			CurrentRev: cur.Rev,
		})
		return
	}

	target := fmt.Sprintf("knowledge:%s/%s/%s#%s", cur.Layer, cur.ScopeID, cur.Key, cur.ID)
	if !h.recordGovernanceAudit(w, r.WithContext(ctx), principal, accountID, botID, runID, "approveKnowledgeProposal", "knowledge.approve", target, "allowed") {
		return
	}

	var res kcore.WriteResult
	approverULID := userULIDFromPrincipal(principal)
	actorLabel := approverULID
	if approverULID != "" {
		res, err = h.service.ApproveProposal(ctx, kcore.ApproveRequest{
			EntryID:     cur.ID,
			ApproverID:  approverULID,
			ExpectedRev: body.ExpectedRev,
			Actor: kcore.Actor{
				Kind: kcore.ActorPerson,
				ID:   approverULID,
			},
		})
	} else {
		actor := actorFromPrincipal(principal, runID)
		actorLabel = actor.Label()
		res, err = h.service.Write(ctx, kcore.WriteRequest{
			EntryID:     cur.ID,
			Layer:       cur.Layer,
			ScopeID:     cur.ScopeID,
			Key:         cur.Key,
			Title:       cur.Title,
			Content:     cur.Content,
			Summary:     "proposal approved",
			BaseRev:     body.ExpectedRev,
			Status:      ports.KnowledgeStatusActive,
			SourceBotID: botID,
			Actor:       actor,
		})
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "approve_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, botID, runID, "approveKnowledgeProposal", err)
		return
	}

	h.publishApproved(ctx, accountID, res.Entry, res.RevisionID, res.LearningUpdate.Summary, actorLabel, approverULID)

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(attribute.Int64("rev", res.Entry.Rev))
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, botID, runID, "approveKnowledgeProposal", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenKnowledgeEntry(res.Entry, h.service.Scrub))
}

// RejectKnowledgeProposal handles POST /api/v1/knowledge/{entryId}/reject (`rejectKnowledgeProposal`).
func (h *Handler) RejectKnowledgeProposal(w http.ResponseWriter, r *http.Request, entryID string, _ gen.RejectKnowledgeProposalParams) {
	ctx, principal, accountID, _, ok := h.authorizeOperation(w, r, "rejectKnowledgeProposal")
	if !ok {
		return
	}
	h.runWithIdempotency(w, r.WithContext(ctx), accountID, principal, func(rw http.ResponseWriter, req *http.Request) {
		h.handleRejectKnowledgeProposal(rw, req, principal, accountID, entryID)
	})
}

func (h *Handler) handleRejectKnowledgeProposal(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID, entryID string,
) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.knowledge.reject")
	defer span.End()

	id, ok := h.validateEntryIDOrNotFound(w, r.WithContext(ctx), principal, accountID, entryID, "knowledge", "admin", "rejectKnowledgeProposal")
	if !ok {
		return
	}

	var body gen.RejectKnowledgeProposalJSONRequestBody
	if err := h.decodeStrictJSONWithRequired(w, r, &body, "expected_rev"); err != nil {
		h.writeDecodeError(w, r.WithContext(ctx), accountID, "", "", "rejectKnowledgeProposal", err)
		return
	}
	if body.ExpectedRev < 1 {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "rejectKnowledgeProposal", "/expected_rev", "expected_rev must be >= 1")
		return
	}

	reason := ""
	if body.Reason != nil {
		reason = strings.TrimSpace(*body.Reason)
		if len(reason) > maxSummaryLen {
			h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "rejectKnowledgeProposal", "/reason", "reason exceeds maximum length")
			return
		}
	}

	cur, err := h.repo.Get(ctx, id)
	if errors.Is(err, ports.ErrNotFound) {
		h.rejectEntryNotFound(w, r.WithContext(ctx), principal, accountID, "knowledge", "admin", "rejectKnowledgeProposal")
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "lookup_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, "", "", "rejectKnowledgeProposal", err)
		return
	}

	botID := derefString(cur.SourceBotID)
	runID := derefString(cur.SourceRunID)

	if cur.Status != ports.KnowledgeStatusProposed {
		h.writeStatusConflict(w, r.WithContext(ctx), accountID, botID, runID, "rejectKnowledgeProposal", cur.Status, ports.KnowledgeStatusProposed)
		return
	}
	if cur.Rev != body.ExpectedRev {
		h.writeDomainError(w, r.WithContext(ctx), accountID, botID, runID, "rejectKnowledgeProposal", &kcore.ConflictError{
			EntryID:    cur.ID,
			Layer:      cur.Layer,
			ScopeID:    cur.ScopeID,
			Key:        cur.Key,
			BaseRev:    body.ExpectedRev,
			CurrentRev: cur.Rev,
		})
		return
	}

	target := fmt.Sprintf("knowledge:%s/%s/%s#%s", cur.Layer, cur.ScopeID, cur.Key, cur.ID)
	if !h.recordGovernanceAudit(w, r.WithContext(ctx), principal, accountID, botID, runID, "rejectKnowledgeProposal", "knowledge.reject", target, "rejected") {
		return
	}

	var res kcore.WriteResult
	reviewerULID := userULIDFromPrincipal(principal)
	actorLabel := reviewerULID
	if reviewerULID != "" {
		res, err = h.service.RejectProposal(ctx, kcore.RejectRequest{
			EntryID:     cur.ID,
			ReviewerID:  reviewerULID,
			ExpectedRev: body.ExpectedRev,
			Reason:      reason,
			Actor: kcore.Actor{
				Kind: kcore.ActorPerson,
				ID:   reviewerULID,
			},
		})
	} else {
		actor := actorFromPrincipal(principal, runID)
		actorLabel = actor.Label()
		summary := "proposal rejected"
		if reason != "" {
			summary = "proposal rejected: " + reason
		}
		res, err = h.service.Write(ctx, kcore.WriteRequest{
			EntryID:     cur.ID,
			Layer:       cur.Layer,
			ScopeID:     cur.ScopeID,
			Key:         cur.Key,
			Title:       cur.Title,
			Content:     cur.Content,
			Summary:     summary,
			BaseRev:     body.ExpectedRev,
			Status:      ports.KnowledgeStatusRejected,
			SourceBotID: botID,
			Actor:       actor,
		})
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "reject_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, botID, runID, "rejectKnowledgeProposal", err)
		return
	}

	h.publishUpdated(ctx, accountID, res.Entry, res.RevisionID, res.LearningUpdate.Summary, actorLabel)

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(attribute.Int64("rev", res.Entry.Rev))
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, botID, runID, "rejectKnowledgeProposal", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenKnowledgeEntry(res.Entry, h.service.Scrub))
}

// PromoteKnowledgeEntry handles POST /api/v1/knowledge/{entryId}/promote (`promoteKnowledgeEntry`).
func (h *Handler) PromoteKnowledgeEntry(w http.ResponseWriter, r *http.Request, entryID string, _ gen.PromoteKnowledgeEntryParams) {
	ctx, principal, accountID, _, ok := h.authorizeOperation(w, r, "promoteKnowledgeEntry")
	if !ok {
		return
	}
	h.runWithIdempotency(w, r.WithContext(ctx), accountID, principal, func(rw http.ResponseWriter, req *http.Request) {
		h.handlePromoteKnowledgeEntry(rw, req, principal, accountID, entryID)
	})
}

func (h *Handler) handlePromoteKnowledgeEntry(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID, entryID string,
) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.knowledge.promote")
	defer span.End()

	id, ok := h.validateEntryIDOrNotFound(w, r.WithContext(ctx), principal, accountID, entryID, "knowledge", "admin", "promoteKnowledgeEntry")
	if !ok {
		return
	}

	var body gen.PromoteKnowledgeEntryJSONRequestBody
	if err := h.decodeOptionalJSON(w, r, &body); err != nil {
		h.writeDecodeError(w, r.WithContext(ctx), accountID, "", "", "promoteKnowledgeEntry", err)
		return
	}

	targetLayer := ports.KnowledgeLayerGlobal
	if body.TargetLayer != nil && strings.TrimSpace(string(*body.TargetLayer)) != "" {
		if !body.TargetLayer.Valid() {
			h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "promoteKnowledgeEntry", "/target_layer", "invalid target knowledge layer")
			return
		}
		targetLayer = ports.KnowledgeLayer(*body.TargetLayer)
	}

	targetScopeID := ""
	if body.TargetScopeId != nil {
		targetScopeID = strings.TrimSpace(*body.TargetScopeId)
	}
	if targetLayer == ports.KnowledgeLayerGlobal && targetScopeID == "" {
		targetScopeID = accountID
	}
	if len(targetScopeID) > maxScopeLen {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "promoteKnowledgeEntry", "/target_scope_id", "target_scope_id exceeds maximum length")
		return
	}

	src, err := h.repo.Get(ctx, id)
	if errors.Is(err, ports.ErrNotFound) {
		h.rejectEntryNotFound(w, r.WithContext(ctx), principal, accountID, "knowledge", "admin", "promoteKnowledgeEntry")
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "lookup_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, "", "", "promoteKnowledgeEntry", err)
		return
	}

	botID := derefString(src.SourceBotID)
	runID := derefString(src.SourceRunID)

	if src.Layer == ports.KnowledgeLayerGlobal {
		h.writeValidationError(w, r.WithContext(ctx), accountID, botID, runID, "promoteKnowledgeEntry", "/target_layer", "global_knowledge entries cannot be promoted further")
		return
	}
	if src.Layer == targetLayer && src.ScopeID == targetScopeID {
		h.writeValidationError(w, r.WithContext(ctx), accountID, botID, runID, "promoteKnowledgeEntry", "/target_layer", "target layer and scope must differ from source")
		return
	}

	target := fmt.Sprintf("knowledge:%s/%s/%s->%s/%s", src.Layer, src.ScopeID, src.Key, targetLayer, targetScopeID)
	if !h.recordGovernanceAudit(w, r.WithContext(ctx), principal, accountID, botID, runID, "promoteKnowledgeEntry", "knowledge.promote", target, "allowed") {
		return
	}

	res, err := h.service.Promote(ctx, kcore.PromoteRequest{
		SourceID:      src.ID,
		TargetLayer:   targetLayer,
		TargetScopeID: targetScopeID,
		Actor:         actorFromPrincipal(principal, ""),
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "promote_error")
		h.writeDomainError(w, r.WithContext(ctx), accountID, botID, runID, "promoteKnowledgeEntry", err)
		return
	}

	if res.Entry.Status == ports.KnowledgeStatusProposed {
		h.publishProposed(ctx, accountID, res.Entry, res.RevisionID, res.LearningUpdate.Summary, res.Entry.UpdatedBy)
	} else {
		h.publishUpdated(ctx, accountID, res.Entry, res.RevisionID, res.LearningUpdate.Summary, res.Entry.UpdatedBy)
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(
		attribute.String("target_layer", string(res.Entry.Layer)),
		attribute.String("status", string(res.Entry.Status)),
		attribute.Int64("rev", res.Entry.Rev),
	)
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, botID, runID, "promoteKnowledgeEntry", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenKnowledgeEntry(res.Entry, h.service.Scrub))
}

// --- Fail-closed Casbin authorization & principal-scoped idempotency ---

func isNilEnforcer(e app.Enforcer) bool {
	if e == nil {
		return true
	}
	if concrete, ok := e.(*authzenforcer.Enforcer); ok && concrete == nil {
		return true
	}
	return false
}

func (h *Handler) resolveEnforcer() app.Enforcer {
	if h == nil {
		return nil
	}
	if !isNilEnforcer(h.enforcer) {
		return h.enforcer
	}
	if !isNilEnforcer(h.enforcerIface) {
		return h.enforcerIface
	}
	if h.resolveEnf != nil {
		if e := h.resolveEnf(); !isNilEnforcer(e) {
			return e
		}
	}
	return nil
}

func (h *Handler) concreteEnforcer(e app.Enforcer) *authzenforcer.Enforcer {
	if concrete, ok := e.(*authzenforcer.Enforcer); ok && concrete != nil {
		return concrete
	}
	if h != nil && h.enforcer != nil {
		return h.enforcer
	}
	return nil
}

func (h *Handler) authorizeOperation(
	w http.ResponseWriter,
	r *http.Request,
	operation string,
) (context.Context, authzenforcer.Principal, string, bool, bool) {
	ctx := r.Context()
	enf := h.resolveEnforcer()
	if enf == nil {
		h.logEvent(ctx, slog.LevelError, "", "", "", operation, "enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return nil, authzenforcer.Principal{}, "", false, false
	}

	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		h.logEvent(ctx, slog.LevelWarn, "", "", "", operation, "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return nil, authzenforcer.Principal{}, "", false, false
	}

	entry, found := gen.LookupOperationAuthz(operation)
	if !found || entry.Obj == "" || entry.Act == "" {
		h.recordForbiddenRefusal(ctx, principal, operation, entry.Obj, entry.Act)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return nil, authzenforcer.Principal{}, "", false, false
	}

	accountID := strings.TrimSpace(principal.AccountID)
	platformAuthorized := false

	var targetCandidates []string
	if ctxAcct, hasCtx := ports.AccountFromContext(ctx); hasCtx && strings.TrimSpace(ctxAcct) != "" {
		targetCandidates = append(targetCandidates, strings.TrimSpace(ctxAcct))
	}
	if r != nil {
		if hdrAcct := strings.TrimSpace(r.Header.Get(authzenforcer.HeaderTargetAccount)); hdrAcct != "" {
			targetCandidates = append(targetCandidates, hdrAcct)
		}
		if r.URL != nil {
			q := r.URL.Query()
			if qAcct := strings.TrimSpace(q.Get("account_id")); qAcct != "" {
				targetCandidates = append(targetCandidates, qAcct)
			} else if qAcct := strings.TrimSpace(q.Get("account")); qAcct != "" {
				targetCandidates = append(targetCandidates, qAcct)
			}
		}
	}

	for _, candidate := range targetCandidates {
		if matchesPrincipalAccount(principal, candidate) {
			continue
		}
		allowed, err := enf.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, entry.Obj, entry.Act)
		if err != nil {
			h.logEvent(ctx, slog.LevelError, accountID, "", "", operation, "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return nil, authzenforcer.Principal{}, "", false, false
		}
		if !allowed {
			authzenforcer.RejectCrossTenant(w, r, principal, entry.Obj, entry.Act, h.refusalAuditor, h.concreteEnforcer(enf), h.logger)
			return nil, authzenforcer.Principal{}, "", false, false
		}
		platformAuthorized = true
		normalized := strings.TrimPrefix(candidate, authzenforcer.AccountDomainPrefix)
		if normalized != "" {
			accountID = normalized
		}
	}

	ctx = ports.WithAccount(ctx, accountID)
	if !platformAuthorized {
		allowed, err := enf.Enforce(ctx, principal.Subject, principal.Domain(), entry.Obj, entry.Act)
		if err != nil {
			h.logEvent(ctx, slog.LevelError, accountID, "", "", operation, "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return nil, authzenforcer.Principal{}, "", false, false
		}
		if !allowed {
			h.recordForbiddenRefusal(ctx, principal, operation, entry.Obj, entry.Act)
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return nil, authzenforcer.Principal{}, "", false, false
		}
	}

	return ctx, principal, accountID, platformAuthorized, true
}

func (h *Handler) enforceSecondaryAction(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID string,
	platformAuthz bool,
	operation, obj, act string,
) bool {
	ctx := r.Context()
	enf := h.resolveEnforcer()
	if enf == nil {
		h.logEvent(ctx, slog.LevelError, accountID, "", "", operation, "enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return false
	}

	domain := principal.Domain()
	if platformAuthz {
		domain = authzenforcer.PlatformDomain
	}
	allowed, err := enf.Enforce(ctx, principal.Subject, domain, obj, act)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, accountID, "", "", operation, "authz_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return false
	}
	if !allowed {
		h.recordForbiddenRefusal(ctx, principal, operation, obj, act)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return false
	}
	return true
}

func matchesPrincipalAccount(p authzenforcer.Principal, raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	trimmed = strings.TrimPrefix(trimmed, authzenforcer.AccountDomainPrefix)
	if strings.EqualFold(trimmed, strings.TrimSpace(p.AccountID)) {
		return true
	}
	if slug := strings.TrimSpace(p.AccountSlug); slug != "" && strings.EqualFold(trimmed, slug) {
		return true
	}
	return false
}

func (h *Handler) recordForbiddenRefusal(ctx context.Context, principal authzenforcer.Principal, operation, obj, act string) {
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, "", "", operation, "forbidden")
	if h.refusalAuditor == nil {
		return
	}
	target := obj
	if target == "" {
		target = "knowledge"
	}
	_ = h.refusalAuditor.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
		At:        h.nowUTC(),
		AccountID: principal.AccountID,
		Actor:     sanitizeAuditActor(principal),
		Obj:       obj,
		Act:       act,
		Operation: operation,
		Target:    target,
		Outcome:   "deny",
		Reason:    "forbidden",
		Status:    http.StatusForbidden,
	})
}

func (h *Handler) validateEntryIDOrNotFound(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID, rawID, obj, act, operation string,
) (string, bool) {
	id := strings.TrimSpace(rawID)
	if id == "" || len(id) > maxIdentifierLen || strings.ContainsAny(id, " \t\r\n") {
		h.rejectEntryNotFound(w, r, principal, accountID, obj, act, operation)
		return "", false
	}
	return id, true
}

func (h *Handler) rejectEntryNotFound(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID, obj, act, operation string,
) {
	// Never reveal whether an entry ID exists in another tenant's account.
	if strings.TrimSpace(principal.Subject) != "" {
		authzenforcer.RejectCrossTenant(w, r, principal, obj, act, h.refusalAuditor, h.concreteEnforcer(h.resolveEnforcer()), h.logger)
		return
	}
	h.logEvent(r.Context(), slog.LevelInfo, accountID, "", "", operation, "not_found")
	httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
}

func (h *Handler) recordGovernanceAudit(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	accountID, botID, runID, operation, tool, target, outcome string,
) bool {
	if h.audit == nil {
		return true
	}
	kind := ports.ActionKindChange
	if tool == "knowledge.delete" {
		kind = ports.ActionKindDelete
	}
	_, err := h.audit.Record(r.Context(), policyaudit.Entry{
		AccountID: accountID,
		At:        h.nowUTC(),
		Actor:     sanitizeAuditActor(principal),
		BotID:     botID,
		RunID:     runID,
		Tool:      tool,
		Kind:      kind,
		Target:    target,
		Outcome:   outcome,
	})
	if err != nil {
		h.logEvent(r.Context(), slog.LevelError, accountID, botID, runID, operation, policyaudit.ErrCodeAuditUnavailable)
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("audit trail unavailable"))
		return false
	}
	return true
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
	if err := validateRawIdempotencyKey(rawKey); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}
	path := ""
	if r.URL != nil {
		path = r.URL.Path
	}
	scopedKey := scopedIdempotencyKey(accountID, principal.Subject, r.Method, path, rawKey)
	cloned := r.Clone(r.Context())
	cloned.Header = r.Header.Clone()
	cloned.Header.Set(httpx.HeaderIdempotencyKey, scopedKey)
	h.idempotency.Middleware(http.HandlerFunc(fn)).ServeHTTP(w, cloned)
}

func validateRawIdempotencyKey(key string) error {
	if len(key) > httpx.MaxIdempotencyKeyLength {
		return &httpx.FieldError{
			Field:   "/header/" + httpx.HeaderIdempotencyKey,
			Message: fmt.Sprintf("must be at most %d characters", httpx.MaxIdempotencyKeyLength),
		}
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return &httpx.FieldError{
				Field:   "/header/" + httpx.HeaderIdempotencyKey,
				Message: "must contain printable ASCII characters without whitespace",
			}
		}
	}
	return nil
}

func scopedIdempotencyKey(accountID, subject, method, path, rawKey string) string {
	sum := sha256.New()
	writeLenPrefixed(sum, strings.TrimSpace(accountID))
	writeLenPrefixed(sum, strings.TrimSpace(subject))
	writeLenPrefixed(sum, strings.ToUpper(strings.TrimSpace(method)))
	writeLenPrefixed(sum, strings.TrimSpace(path))
	writeLenPrefixed(sum, rawKey)
	return hex.EncodeToString(sum.Sum(nil))
}

func writeLenPrefixed(w io.Writer, s string) {
	_, _ = fmt.Fprintf(w, "%d:%s|", len(s), s)
}

// --- Typed AsyncAPI event publication ---

func (h *Handler) publishUpdated(ctx context.Context, accountID string, entry ports.KnowledgeEntry, revisionID, summary, actor string) {
	now := h.nowUTC()
	ev := gen.KnowledgeUpdatedEvent{
		EntryID:    entry.ID,
		Layer:      string(entry.Layer),
		ScopeID:    entry.ScopeID,
		Key:        entry.Key,
		Rev:        entry.Rev,
		Status:     string(entry.Status),
		Summary:    h.service.Scrub(strings.TrimSpace(summary)),
		Actor:      sanitizeActorString(actor),
		BotID:      derefString(entry.SourceBotID),
		RevisionID: revisionID,
		RunID:      derefString(entry.SourceRunID),
		UpdatedAt:  now.Format(time.RFC3339Nano),
	}
	if ev.Summary == "" {
		ev.Summary = "knowledge entry updated"
	}
	h.publishEnvelope(ctx, accountID, ev.BotID, ev.RunID, now, ev)
}

func (h *Handler) publishProposed(ctx context.Context, accountID string, entry ports.KnowledgeEntry, revisionID, summary, actor string) {
	now := h.nowUTC()
	ev := gen.KnowledgeProposedEvent{
		EntryID:    entry.ID,
		Layer:      string(entry.Layer),
		ScopeID:    entry.ScopeID,
		Key:        entry.Key,
		Rev:        entry.Rev,
		Status:     string(entry.Status),
		Summary:    h.service.Scrub(strings.TrimSpace(summary)),
		Actor:      sanitizeActorString(actor),
		BotID:      derefString(entry.SourceBotID),
		RevisionID: revisionID,
		RunID:      derefString(entry.SourceRunID),
		ProposedAt: now.Format(time.RFC3339Nano),
	}
	if ev.Summary == "" {
		ev.Summary = "knowledge update proposed"
	}
	h.publishEnvelope(ctx, accountID, ev.BotID, ev.RunID, now, ev)
}

func (h *Handler) publishApproved(ctx context.Context, accountID string, entry ports.KnowledgeEntry, revisionID, summary, actor, approverULID string) {
	now := h.nowUTC()
	approvedBy := ""
	if entry.ApprovedBy != nil {
		if v := strings.TrimSpace(*entry.ApprovedBy); reULID.MatchString(v) {
			approvedBy = v
		}
	}
	if approvedBy == "" {
		if v := strings.TrimSpace(approverULID); reULID.MatchString(v) {
			approvedBy = v
		}
	}
	ev := gen.KnowledgeApprovedEvent{
		EntryID:    entry.ID,
		Layer:      string(entry.Layer),
		ScopeID:    entry.ScopeID,
		Key:        entry.Key,
		Rev:        entry.Rev,
		Status:     string(entry.Status),
		Summary:    h.service.Scrub(strings.TrimSpace(summary)),
		Actor:      sanitizeActorString(actor),
		ApprovedAt: now.Format(time.RFC3339Nano),
		ApprovedBy: approvedBy,
		BotID:      derefString(entry.SourceBotID),
		RevisionID: revisionID,
		RunID:      derefString(entry.SourceRunID),
	}
	if ev.Summary == "" {
		ev.Summary = "proposal approved"
	}
	h.publishEnvelope(ctx, accountID, ev.BotID, ev.RunID, now, ev)
}

func (h *Handler) publishEnvelope(ctx context.Context, accountID, botID, runID string, at time.Time, ev gen.HugoEvent) {
	if h.bus == nil {
		return
	}
	env := gen.EventEnvelope{
		Type:      ev.Type(),
		AccountID: accountID,
		DeviceID:  "cloud",
		Seq:       h.eventSeq.Add(1),
		Fence:     0,
		At:        at,
		BotID:     botID,
		RunID:     runID,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, accountID, botID, runID, ev.Type(), "event_encode_error")
		return
	}
	topic := ev.Type() + "." + accountID
	if err := h.bus.Publish(ctx, topic, payload); err != nil {
		h.logEvent(ctx, slog.LevelWarn, accountID, botID, runID, ev.Type(), "event_publish_error")
	}
}

// --- JSON decoding, validation, error mapping, and projections ---

func (h *Handler) decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	return h.decodeStrictJSONWithRequired(w, r, dst)
}

func (h *Handler) decodeStrictJSONWithRequired(w http.ResponseWriter, r *http.Request, dst any, requiredKeys ...string) error {
	if r == nil || r.Body == nil {
		return &httpx.FieldError{Field: "", Message: "request body is required"}
	}
	limited := http.MaxBytesReader(w, r.Body, h.maxBodyBytes)
	rawBytes, err := io.ReadAll(limited)
	if err != nil {
		if httpx.IsBodyTooLarge(err) {
			return err
		}
		return fmt.Errorf("%w: %v", errMalformedJSON, err)
	}
	if len(strings.TrimSpace(string(rawBytes))) == 0 {
		return &httpx.FieldError{Field: "", Message: "request body is required"}
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(rawBytes, &obj); err != nil {
		return fmt.Errorf("%w: %v", errMalformedJSON, err)
	}
	if obj == nil {
		return &httpx.FieldError{Field: "", Message: "request body must be a JSON object"}
	}
	for _, key := range requiredKeys {
		raw, exists := obj[key]
		if !exists || len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
			return &httpx.FieldError{Field: "/" + key, Message: key + " is required"}
		}
	}

	dec := json.NewDecoder(strings.NewReader(string(rawBytes)))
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

func (h *Handler) decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r == nil || r.Body == nil {
		return nil
	}
	limited := http.MaxBytesReader(w, r.Body, h.maxBodyBytes)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		if httpx.IsBodyTooLarge(err) {
			return err
		}
		return fmt.Errorf("%w: %v", errMalformedJSON, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: unexpected trailing JSON data", errMalformedJSON)
	}
	return nil
}

func (h *Handler) writeDecodeError(w http.ResponseWriter, r *http.Request, accountID, botID, runID, operation string, err error) {
	if httpx.IsBodyTooLarge(err) {
		h.writeError(w, r, accountID, botID, runID, operation, "payload_too_large", err)
		return
	}
	if errors.Is(err, errMalformedJSON) {
		h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, runID, operation, "invalid_json")
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}
	h.writeError(w, r, accountID, botID, runID, operation, "validation_failed", err)
}

func (h *Handler) writeValidationError(w http.ResponseWriter, r *http.Request, accountID, botID, runID, operation, pointer, msg string) {
	h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, runID, operation, "validation_failed")
	httpx.FromError(w, r, &httpx.FieldError{
		Field:   pointer,
		Message: msg,
	})
}

func conflictPointerForOperation(operation string) string {
	switch operation {
	case "approveKnowledgeProposal", "rejectKnowledgeProposal", "undoKnowledgeEntry":
		return "/expected_rev"
	case "putKnowledgeEntry":
		return "/base_rev"
	default:
		return ""
	}
}

func (h *Handler) writeStatusConflict(
	w http.ResponseWriter,
	r *http.Request,
	accountID, botID, runID, operation string,
	currentStatus, requiredStatus ports.KnowledgeStatus,
) {
	h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, runID, operation, "conflict")
	httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, httpx.Problem{
		Status:  http.StatusConflict,
		Code:    httpx.CodeConflict,
		Detail:  fmt.Sprintf("knowledge status conflict: entry status is %q, expected %q", currentStatus, requiredStatus),
		Pointer: "/status",
	})
}

func (h *Handler) writeDomainError(w http.ResponseWriter, r *http.Request, accountID, botID, runID, operation string, err error) {
	var ce *kcore.ConflictError
	if errors.As(err, &ce) && ce != nil {
		h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, runID, operation, "conflict")
		pointer := conflictPointerForOperation(operation)
		detail := fmt.Sprintf("knowledge revision conflict: expected rev %d, current rev is %d", ce.BaseRev, ce.CurrentRev)
		if (operation == "approveKnowledgeProposal" || operation == "rejectKnowledgeProposal") && ce.BaseRev == ce.CurrentRev {
			pointer = "/status"
			detail = fmt.Sprintf("knowledge status conflict: entry is not in %q status", ports.KnowledgeStatusProposed)
		}
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, httpx.Problem{
			Status:  http.StatusConflict,
			Code:    httpx.CodeConflict,
			Detail:  detail,
			Pointer: pointer,
		})
		return
	}
	switch {
	case errors.Is(err, kcore.ErrPolicyDenied), errors.Is(err, kcore.ErrReadOnlyGuestTurn), errors.Is(err, kcore.ErrTaintedRequiresPolicy):
		h.logEvent(r.Context(), slog.LevelWarn, accountID, botID, runID, operation, "policy_denied")
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
	case errors.Is(err, kcore.ErrConflict), errors.Is(err, ports.ErrConflict):
		h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, runID, operation, "conflict")
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, httpx.Problem{
			Status:  http.StatusConflict,
			Code:    httpx.CodeConflict,
			Detail:  "knowledge revision conflict",
			Pointer: conflictPointerForOperation(operation),
		})
	case errors.Is(err, kcore.ErrNotFound), errors.Is(err, ports.ErrNotFound):
		h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, runID, operation, "not_found")
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
	case errors.Is(err, kcore.ErrScopeViolation), errors.Is(err, kcore.ErrContentTooLarge), errors.Is(err, kcore.ErrInvalidInput), errors.Is(err, ports.ErrInvalidInput):
		h.writeError(w, r, accountID, botID, runID, operation, "validation_failed", err)
	default:
		h.writeError(w, r, accountID, botID, runID, operation, "internal_error", err)
	}
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, accountID, botID, runID, operation, outcome string, err error) {
	level := slog.LevelInfo
	p := httpx.MapError(err)
	if p.Status >= http.StatusInternalServerError {
		level = slog.LevelError
	}
	h.logEvent(r.Context(), level, accountID, botID, runID, operation, outcome)
	httpx.FromError(w, r, err)
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, operation, outcome string) {
	if h.logger == nil {
		return
	}
	// Never log tokens, secrets, passwords, knowledge content, or email on auth refusal.
	h.logger.LogAttrs(ctx, level, EventCapKnowledgeAPI,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("operation", operation),
		slog.String("outcome", outcome),
	)
}

func (h *Handler) nowUTC() time.Time {
	if h.clock != nil {
		return h.clock.Now().UTC().Truncate(time.Microsecond)
	}
	return time.Now().UTC().Truncate(time.Microsecond)
}

func validateULID(raw, pointer string) (string, error) {
	id := strings.TrimSpace(raw)
	if !reULID.MatchString(id) {
		return "", &httpx.FieldError{Field: pointer, Message: "must be a valid 26-character Crockford ULID"}
	}
	return id, nil
}

func sanitizeAuditActor(p authzenforcer.Principal) string {
	for _, candidate := range []string{p.UserID, p.Subject} {
		c := strings.TrimSpace(candidate)
		if c != "" && !strings.Contains(c, "@") {
			return c
		}
	}
	return "unknown"
}

func sanitizeActorString(raw string) string {
	c := strings.TrimSpace(raw)
	if c == "" || strings.Contains(c, "@") {
		return "unknown"
	}
	return c
}

func userULIDFromPrincipal(p authzenforcer.Principal) string {
	candidates := []string{strings.TrimSpace(p.UserID)}
	sub := strings.TrimSpace(p.Subject)
	if strings.HasPrefix(sub, authzenforcer.UserSubjectPrefix) {
		candidates = append(candidates, strings.TrimSpace(strings.TrimPrefix(sub, authzenforcer.UserSubjectPrefix)))
	}
	candidates = append(candidates, sub)
	for _, c := range candidates {
		if reULID.MatchString(c) {
			return c
		}
	}
	return ""
}

func actorIDFromPrincipal(p authzenforcer.Principal) string {
	if uid := userULIDFromPrincipal(p); uid != "" {
		return uid
	}
	for _, candidate := range []string{strings.TrimSpace(p.UserID), strings.TrimSpace(p.Subject)} {
		if candidate != "" && !strings.Contains(candidate, "@") {
			return candidate
		}
	}
	return "unknown"
}

func actorFromPrincipal(p authzenforcer.Principal, runID string) kcore.Actor {
	if uid := userULIDFromPrincipal(p); uid != "" {
		return kcore.Actor{
			Kind:  kcore.ActorPerson,
			ID:    uid,
			RunID: runID,
		}
	}
	// Non-ULID principals (e.g. org API keys `key:...` without a user ULID) use
	// ActorSystem so kcore.Service.Write leaves `approved_by` nil instead of
	// persisting a non-ULID string into the ULID-constrained column/schema.
	return kcore.Actor{
		Kind:  kcore.ActorSystem,
		ID:    actorIDFromPrincipal(p),
		RunID: runID,
	}
}

func actorLabelFromPrincipal(p authzenforcer.Principal) string {
	return actorFromPrincipal(p, "").Label()
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func toGenKnowledgeEntry(e ports.KnowledgeEntry, scrub func(string) string) gen.KnowledgeEntry {
	out := gen.KnowledgeEntry{
		Id:        e.ID,
		Layer:     gen.KnowledgeLayer(e.Layer),
		ScopeId:   e.ScopeID,
		Key:       e.Key,
		Title:     scrub(e.Title),
		Content:   scrub(e.Content),
		Status:    gen.KnowledgeStatus(e.Status),
		Rev:       e.Rev,
		UpdatedBy: sanitizeActorString(e.UpdatedBy),
		CreatedAt: e.CreatedAt.UTC().Truncate(time.Microsecond),
		UpdatedAt: e.UpdatedAt.UTC().Truncate(time.Microsecond),
	}
	if e.SourceRunID != nil && strings.TrimSpace(*e.SourceRunID) != "" {
		v := strings.TrimSpace(*e.SourceRunID)
		out.SourceRunId = &v
	}
	if e.SourceBotID != nil && strings.TrimSpace(*e.SourceBotID) != "" {
		v := strings.TrimSpace(*e.SourceBotID)
		out.SourceBotId = &v
	}
	if e.ApprovedBy != nil {
		if v := strings.TrimSpace(*e.ApprovedBy); reULID.MatchString(v) {
			out.ApprovedBy = &v
		}
	}
	return out
}

func toGenKnowledgeRevision(r ports.KnowledgeRevision, scrub func(string) string) gen.KnowledgeRevision {
	out := gen.KnowledgeRevision{
		Id:        r.ID,
		EntryId:   r.EntryID,
		Layer:     gen.KnowledgeLayer(r.Layer),
		ScopeId:   r.ScopeID,
		Key:       r.Key,
		Rev:       r.Rev,
		After:     scrub(r.After),
		Summary:   scrub(r.Summary),
		Actor:     sanitizeActorString(r.Actor),
		CreatedAt: r.CreatedAt.UTC().Truncate(time.Microsecond),
	}
	if r.Before != nil {
		b := scrub(*r.Before)
		out.Before = &b
	}
	if r.RunID != nil && strings.TrimSpace(*r.RunID) != "" {
		v := strings.TrimSpace(*r.RunID)
		out.RunId = &v
	}
	return out
}

// --- Cloud server delegation & hugo-cloud WireApp ---

// knowledgeServer wraps a base gen.ServerInterface to serve the 9 knowledge
// operations while delegating every other OpenAPI operation to base.
type knowledgeServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so all 9 knowledge operations are served by h
// while every other operation delegates to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newKnowledgeServer(base, h, nil)
	s.resolve()
	return s
}

func newKnowledgeServer(base gen.ServerInterface, h *Handler, a *app.App) *knowledgeServer {
	if prev, ok := base.(*knowledgeServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &knowledgeServer{handler: h, base: base, app: a}
}

func (s *knowledgeServer) resolve() {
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

func (s *knowledgeServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *knowledgeServer) ListKnowledgeEntries(w http.ResponseWriter, r *http.Request, params gen.ListKnowledgeEntriesParams) {
	s.handler.ListKnowledgeEntries(w, r, params)
}

func (s *knowledgeServer) GetKnowledgeEntry(w http.ResponseWriter, r *http.Request, entryID string) {
	s.handler.GetKnowledgeEntry(w, r, entryID)
}

func (s *knowledgeServer) PutKnowledgeEntry(w http.ResponseWriter, r *http.Request, params gen.PutKnowledgeEntryParams) {
	s.handler.PutKnowledgeEntry(w, r, params)
}

func (s *knowledgeServer) DeleteKnowledgeEntry(w http.ResponseWriter, r *http.Request, entryID string, params gen.DeleteKnowledgeEntryParams) {
	s.handler.DeleteKnowledgeEntry(w, r, entryID, params)
}

func (s *knowledgeServer) ListKnowledgeRevisions(w http.ResponseWriter, r *http.Request, entryID string, params gen.ListKnowledgeRevisionsParams) {
	s.handler.ListKnowledgeRevisions(w, r, entryID, params)
}

func (s *knowledgeServer) UndoKnowledgeEntry(w http.ResponseWriter, r *http.Request, entryID string, params gen.UndoKnowledgeEntryParams) {
	s.handler.UndoKnowledgeEntry(w, r, entryID, params)
}

func (s *knowledgeServer) ApproveKnowledgeProposal(w http.ResponseWriter, r *http.Request, entryID string, params gen.ApproveKnowledgeProposalParams) {
	s.handler.ApproveKnowledgeProposal(w, r, entryID, params)
}

func (s *knowledgeServer) RejectKnowledgeProposal(w http.ResponseWriter, r *http.Request, entryID string, params gen.RejectKnowledgeProposalParams) {
	s.handler.RejectKnowledgeProposal(w, r, entryID, params)
}

func (s *knowledgeServer) PromoteKnowledgeEntry(w http.ResponseWriter, r *http.Request, entryID string, params gen.PromoteKnowledgeEntryParams) {
	s.handler.PromoteKnowledgeEntry(w, r, entryID, params)
}

// WireApp wires the 9 knowledge API operations onto hugo-cloud's API App from
// cmd/hugo-cloud/wire.go whenever knowledge_entries or core.store is registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var (
		repo              ports.KnowledgeRepo
		tx                ports.Tx
		registeredCapRepo *capabilities.KnowledgeRepo
		auditSink         AuditSink
		refusalAuditor    authzenforcer.AuditRecorder
	)

	if rawRepo, ok := a.Repos.Lookup(capabilities.RepoNameKnowledgeEntries); ok && rawRepo != nil {
		if kr, ok := rawRepo.(ports.KnowledgeRepo); ok {
			repo = kr
			if capRepo, ok := kr.(*capabilities.KnowledgeRepo); ok {
				registeredCapRepo = capRepo
				if capStore, ok := a.Tx.(*capabilities.Store); ok && capStore != nil && capStore.Knowledge() == capRepo {
					tx = capStore
				}
			} else if repoTx, ok := kr.(ports.Tx); ok {
				tx = repoTx
			}
		}
	}

	if rawCore, ok := a.Repos.Lookup("core.store"); ok && rawCore != nil {
		if cStore, ok := rawCore.(*corestore.Store); ok && cStore != nil && cStore.DB() != nil {
			// Always pair capabilities.KnowledgeRepo with its own *capabilities.Store
			// transaction runner (matching its internal tx context key) rather than
			// binding an unrelated store's a.Tx (e.g. mcpskills or corestore).
			if repo == nil || (registeredCapRepo != nil && tx == nil) {
				dialect := capabilities.DialectPostgres
				if cStore.Dialect() == corestore.DialectSQLite {
					dialect = capabilities.DialectSQLite
				}
				if capStore, err := capabilities.NewFromGORM(cStore.DB(), dialect, capabilities.WithClock(a.Clock), capabilities.WithLogger(a.Logger)); err == nil {
					repo = capStore.Knowledge()
					tx = capStore
				} else {
					logWireError(a.Logger, "wire_capabilities_store_failed")
					if repo == nil {
						return
					}
				}
			}
			if appStore, appErr := approvals.OpenGORM(cStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
				auditSink = policyaudit.New(
					appStore.AuditChain(),
					policyaudit.WithClock(a.Clock),
					policyaudit.WithTelemetry(a.Telemetry),
				)
				refusalAuditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
			}
		}
	}

	if repo == nil {
		return
	}

	resolveEnf := func() app.Enforcer {
		if !isNilEnforcer(a.Enforcer) {
			return a.Enforcer
		}
		if a.Repos != nil {
			if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok && rawEnf != nil {
				if e, ok := rawEnf.(app.Enforcer); ok && !isNilEnforcer(e) {
					return e
				}
			}
		}
		return nil
	}

	handler, err := NewHandler(Config{
		Repo:            repo,
		Tx:              tx,
		Bus:             a.Bus,
		Audit:           auditSink,
		IdempotencyRepo: a.Repos.Idempotency,
		ResolveEnforcer: resolveEnf,
		RefusalAuditor:  refusalAuditor,
		MaxBodyBytes:    a.Config.MaxBodyBytes,
		Clock:           a.Clock,
		Logger:          a.Logger,
		Telemetry:       a.Telemetry,
	})
	if err != nil {
		logWireError(a.Logger, "wire_handler_failed")
		return
	}

	srv := newKnowledgeServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register("api.knowledge", handler)
}

func logWireError(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelError, EventCapKnowledgeAPI,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("operation", "wire"),
		slog.String("outcome", outcome),
	)
}

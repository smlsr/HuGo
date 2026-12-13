// Package prompts implements the 12 HUGO Cloud Prompt Registry HTTP API
// operations (listPromptSlots, getEffectivePromptSlot, listPromptOverrides,
// createPromptOverride, getPromptOverride, updatePromptOverride,
// archivePromptOverride, activatePromptOverride, listPromptOverrideRevisions,
// revertPromptOverride, listPlatformPromptOverrides, putPlatformPromptOverride)
// per docs/spec/PROMPTS.md, docs/spec/AUTH-TENANCY.md §10, and
// CAP-AGENT-PIPELINE-02.
package prompts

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
	"strconv"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/prompts/catalog"
	promptreg "github.com/hugo-ai/hugo/internal/agent/prompts/registry"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	policyaudit "github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	promptstore "github.com/hugo-ai/hugo/internal/store/prompts"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const (
	// LogEvent is the structured slog event name for prompt registry operations.
	LogEvent = "prompt.override.activated"

	// TopicPromptOverrideChanged is the bus topic published on every override lifecycle change.
	TopicPromptOverrideChanged = "prompt.override.changed"

	// RepoNamePromptStore is the App.Repos key for *promptstore.Store.
	RepoNamePromptStore = "store.prompts"

	// RepoNamePromptResolver is the App.Repos key for *promptreg.Resolver.
	RepoNamePromptResolver = "prompts.resolver"

	maxTemplateBytes = 16384
	maxNoteRunes     = 500
)

// AuditSink persists hash-chained audit rows BEFORE committing mutations.
type AuditSink interface {
	Record(ctx context.Context, entry policyaudit.Entry) (approvals.AuditEvent, error)
}

var _ AuditSink = (*policyaudit.Recorder)(nil)

// Config supplies the dependencies for the prompt registry HTTP Handler.
type Config struct {
	Store             *promptstore.Store
	Resolver          *promptreg.Resolver
	Bus               ports.Bus
	Audit             AuditSink
	IdempotencyRepo   ports.Repo[httpx.IdempotencyRecord]
	Enforcer          *authzenforcer.Enforcer
	EnforcerInterface app.Enforcer
	ResolveEnforcer   func() app.Enforcer
	RefusalAuditor    authzenforcer.AuditRecorder
	MaxBodyBytes      int64
	Clock             ports.Clock
	Logger            *slog.Logger
	Telemetry         *telemetry.Providers
}

// Handler serves the 12 prompt registry OpenAPI operations.
type Handler struct {
	store           *promptstore.Store
	resolver        *promptreg.Resolver
	bus             ports.Bus
	audit           AuditSink
	idempotency     *httpx.IdempotencyMiddleware
	enforcer        *authzenforcer.Enforcer
	enforcerIface   app.Enforcer
	resolveEnfFn    func() app.Enforcer
	refusalAuditor  authzenforcer.AuditRecorder
	maxBodyBytes    int64
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
	overridesActive telemetry.Int64Gauge
}

// NewHandler constructs a prompt registry Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, errors.New("api/prompts: store is required")
	}
	res := cfg.Resolver
	if res == nil {
		res = promptreg.New(cfg.Store)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = httpx.DefaultMaxBodyBytes
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = fakes.NewMemoryRepo[httpx.IdempotencyRecord](
			httpx.IdempotencyRecordID,
			fakes.WithClone(httpx.CloneIdempotencyRecord),
		)
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  idemRepo,
		Clock: clk,
	})

	var tr trace.Tracer = tracenoop.NewTracerProvider().Tracer("api/prompts")
	var activeGauge telemetry.Int64Gauge
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tr = cfg.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
		if cfg.Telemetry.MeterProvider != nil {
			if g, err := telemetry.NewPromptOverridesActive(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)); err == nil {
				activeGauge = g
			}
		}
	}

	return &Handler{
		store:           cfg.Store,
		resolver:        res,
		bus:             cfg.Bus,
		audit:           cfg.Audit,
		idempotency:     idemMW,
		enforcer:        cfg.Enforcer,
		enforcerIface:   cfg.EnforcerInterface,
		resolveEnfFn:    cfg.ResolveEnforcer,
		refusalAuditor:  cfg.RefusalAuditor,
		maxBodyBytes:    maxBody,
		clock:           clk,
		logger:          logger,
		tracer:          tr,
		overridesActive: activeGauge,
	}, nil
}

// Resolver returns the Handler's DB-backed prompt resolver.
func (h *Handler) Resolver() *promptreg.Resolver { return h.resolver }

// Store returns the Handler's prompt store.
func (h *Handler) Store() *promptstore.Store { return h.store }

// ListPromptSlots implements GET /api/v1/prompt-slots.
func (h *Handler) ListPromptSlots(w http.ResponseWriter, r *http.Request, params gen.ListPromptSlotsParams) {
	ctx, _, _, _, ok := h.authorizeOperation(w, r, "listPromptSlots")
	if !ok {
		return
	}
	var stage catalog.Stage
	if params.Stage != nil {
		stage = catalog.Stage(strings.TrimSpace(string(*params.Stage)))
	}
	var group catalog.Group
	if params.Group != nil {
		group = catalog.Group(strings.TrimSpace(string(*params.Group)))
	}
	filtered := catalog.Filter(stage, group)
	items := make([]gen.PromptSlot, 0, len(filtered))
	for _, s := range filtered {
		items = append(items, slotToGen(s))
	}
	_ = httpx.WriteJSON(w, http.StatusOK, gen.PromptSlotList{Items: items})
	h.logOp(ctx, "listPromptSlots", "ok", "", "", "")
}

// GetEffectivePromptSlot implements GET /api/v1/prompt-slots/{slotId}/effective.
func (h *Handler) GetEffectivePromptSlot(w http.ResponseWriter, r *http.Request, slotId string, params gen.GetEffectivePromptSlotParams) {
	ctx, _, _, _, ok := h.authorizeOperation(w, r, "getEffectivePromptSlot")
	if !ok {
		return
	}
	scope := collab.PromptScope{
		BotID:     derefStr(params.BotId),
		ChannelID: derefStr(params.ChannelId),
		BoardID:   derefStr(params.BoardId),
		RoutineID: derefStr(params.RoutineId),
		TaskSlug:  derefStr(params.TaskSlug),
	}
	eff, err := h.resolver.ResolveEffective(ctx, scope, strings.TrimSpace(slotId))
	if err != nil {
		if errors.Is(err, collab.ErrUnknownSlot) {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, err)
			return
		}
		httpx.FromError(w, r, err)
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, effectiveToGen(eff))
	h.logOp(ctx, "getEffectivePromptSlot", "ok", "", eff.Slot.ID, "")
}

// ListPromptOverrides implements GET /api/v1/prompt-overrides.
func (h *Handler) ListPromptOverrides(w http.ResponseWriter, r *http.Request, params gen.ListPromptOverridesParams) {
	ctx, _, _, _, ok := h.authorizeOperation(w, r, "listPromptOverrides")
	if !ok {
		return
	}
	limit := 50
	if params.Limit != nil && *params.Limit > 0 {
		limit = *params.Limit
	}
	filter := promptstore.ListFilter{
		ScopeID: derefStr(params.ScopeId),
		SlotID:  derefStr(params.SlotId),
		Cursor:  derefStr(params.Cursor),
		Limit:   limit,
	}
	if params.ScopeKind != nil {
		filter.ScopeKind = strings.TrimSpace(string(*params.ScopeKind))
	}
	if params.Status != nil {
		filter.Status = strings.TrimSpace(string(*params.Status))
	}

	page, err := h.store.List(ctx, filter)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	items := make([]gen.PromptOverride, 0, len(page.Items))
	for _, ov := range page.Items {
		items = append(items, overrideToGen(ov))
	}
	resp := gen.PromptOverrideList{Items: items}
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.NextCursor = &next
		httpx.WriteNextLink(w, r, next)
	}
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// CreatePromptOverride implements POST /api/v1/prompt-overrides.
func (h *Handler) CreatePromptOverride(w http.ResponseWriter, r *http.Request, _ gen.CreatePromptOverrideParams) {
	ctx, principal, accountID, platformAuthz, ok := h.authorizeOperation(w, r, "createPromptOverride")
	if !ok {
		return
	}
	h.withIdempotency(w, r.WithContext(ctx), accountID, principal.Subject, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var req gen.PromptOverrideCreateRequest
		if !h.decodeJSON(w, r, &req) {
			return
		}

		slotID := strings.TrimSpace(req.SlotId)
		scopeKind := catalog.ScopeKind(strings.TrimSpace(string(req.ScopeKind)))
		mode := strings.TrimSpace(string(req.Mode))

		slot, exists := catalog.Lookup(slotID)
		if !exists {
			writeValidation(w, r, "/slot_id", fmt.Sprintf("unknown prompt slot %q", slotID))
			return
		}
		if scopeKind == catalog.ScopePlatform {
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("platform overrides require /api/v1/platform/prompt-overrides"))
			return
		}
		if !catalog.ValidScopeKind(scopeKind) {
			writeValidation(w, r, "/scope_kind", fmt.Sprintf("unsupported scope_kind %q", scopeKind))
			return
		}
		if scopeKind != catalog.ScopeAccount && strings.TrimSpace(req.ScopeId) == "" {
			writeValidation(w, r, "/scope_id", "scope_id is required for non-account scopes")
			return
		}

		// Second Casbin enforcer check: account scope and any locked slot require prompt:admin.
		if scopeKind == catalog.ScopeAccount || slot.Locked {
			if !h.enforceSecondaryAction(w, r, principal, accountID, platformAuthz, "createPromptOverride", "prompt", "admin") {
				return
			}
		}

		if err := h.validateOverrideInput(slot, scopeKind, mode, req.Template, derefStr(req.Note)); err != nil {
			writeValidationFromErr(w, r, err)
			return
		}

		if !h.recordAudit(w, r, accountID, principal.Subject, "prompt.override.create", slotID, string(scopeKind), req.ScopeId, "", 1, render.Checksum(req.Template)) {
			return
		}

		var varsDef map[string]any
		if req.VarsDefault != nil {
			varsDef = *req.VarsDefault
		}
		ov, err := h.store.CreateDraft(ctx, promptstore.CreateDraftInput{
			ScopeKind:   string(scopeKind),
			ScopeID:     strings.TrimSpace(req.ScopeId),
			SlotID:      slotID,
			Mode:        mode,
			Template:    req.Template,
			VarsDefault: varsDef,
			Note:        derefStr(req.Note),
			Actor:       actorID(principal),
		})
		if err != nil {
			h.mapStoreErr(w, r, err)
			return
		}
		h.publishChanged(ctx, accountID, ov, actorID(principal))
		_ = httpx.WriteJSON(w, http.StatusCreated, overrideToGen(ov))
		h.logOp(ctx, "createPromptOverride", "ok", ov.ID, ov.SlotID, ov.ScopeKind)
	})
}

// GetPromptOverride implements GET /api/v1/prompt-overrides/{overrideId}.
func (h *Handler) GetPromptOverride(w http.ResponseWriter, r *http.Request, overrideId string) {
	ctx, _, _, _, ok := h.authorizeOperation(w, r, "getPromptOverride")
	if !ok {
		return
	}
	ov, err := h.store.Get(ctx, overrideId)
	if err != nil {
		h.mapStoreErr(w, r, err)
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, overrideToGen(ov))
}

// UpdatePromptOverride implements PATCH /api/v1/prompt-overrides/{overrideId}.
func (h *Handler) UpdatePromptOverride(w http.ResponseWriter, r *http.Request, overrideId string, _ gen.UpdatePromptOverrideParams) {
	ctx, principal, accountID, platformAuthz, ok := h.authorizeOperation(w, r, "updatePromptOverride")
	if !ok {
		return
	}
	h.withIdempotency(w, r.WithContext(ctx), accountID, principal.Subject, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		cur, err := h.store.Get(ctx, overrideId)
		if err != nil {
			h.mapStoreErr(w, r, err)
			return
		}
		slot, exists := catalog.Lookup(cur.SlotID)
		if !exists {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, collab.ErrUnknownSlot)
			return
		}
		scopeKind := catalog.ScopeKind(cur.ScopeKind)
		if scopeKind == catalog.ScopeAccount || slot.Locked {
			if !h.enforceSecondaryAction(w, r, principal, accountID, platformAuthz, "updatePromptOverride", "prompt", "admin") {
				return
			}
		}

		var req gen.PromptOverrideUpdateRequest
		if !h.decodeJSON(w, r, &req) {
			return
		}

		nextMode := cur.Mode
		if req.Mode != nil && strings.TrimSpace(string(*req.Mode)) != "" {
			nextMode = strings.TrimSpace(string(*req.Mode))
		}
		if err := h.validateOverrideInput(slot, scopeKind, nextMode, req.Template, derefStr(req.Note)); err != nil {
			writeValidationFromErr(w, r, err)
			return
		}

		expectedVer, err := resolveExpectedVersion(req.ExpectedVersion, r.Header.Get("If-Match"))
		if err != nil {
			writeValidation(w, r, "/header/If-Match", err.Error())
			return
		}

		if !h.recordAudit(w, r, accountID, principal.Subject, "prompt.override.update", cur.SlotID, cur.ScopeKind, cur.ScopeID, cur.ID, cur.Version+1, render.Checksum(req.Template)) {
			return
		}

		updateIn := promptstore.UpdateDraftInput{
			Mode:            nextMode,
			Template:        req.Template,
			Note:            req.Note,
			ExpectedVersion: expectedVer,
			Actor:           actorID(principal),
		}
		if req.VarsDefault != nil {
			updateIn.VarsDefault = *req.VarsDefault
			updateIn.HasVarsDefault = true
		}

		updated, err := h.store.UpdateDraft(ctx, cur.ID, updateIn)
		if err != nil {
			h.mapStoreErr(w, r, err)
			return
		}
		h.publishChanged(ctx, accountID, updated, actorID(principal))
		_ = httpx.WriteJSON(w, http.StatusOK, overrideToGen(updated))
		h.logOp(ctx, "updatePromptOverride", "ok", updated.ID, updated.SlotID, updated.ScopeKind)
	})
}

// ArchivePromptOverride implements DELETE /api/v1/prompt-overrides/{overrideId}.
func (h *Handler) ArchivePromptOverride(w http.ResponseWriter, r *http.Request, overrideId string, _ gen.ArchivePromptOverrideParams) {
	ctx, principal, accountID, platformAuthz, ok := h.authorizeOperation(w, r, "archivePromptOverride")
	if !ok {
		return
	}
	h.withIdempotency(w, r.WithContext(ctx), accountID, principal.Subject, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		cur, err := h.store.Get(ctx, overrideId)
		if err != nil {
			h.mapStoreErr(w, r, err)
			return
		}
		slot, _ := catalog.Lookup(cur.SlotID)
		if catalog.ScopeKind(cur.ScopeKind) == catalog.ScopeAccount || slot.Locked {
			if !h.enforceSecondaryAction(w, r, principal, accountID, platformAuthz, "archivePromptOverride", "prompt", "admin") {
				return
			}
		}
		expectedVer, err := resolveExpectedVersion(nil, r.Header.Get("If-Match"))
		if err != nil {
			writeValidation(w, r, "/header/If-Match", err.Error())
			return
		}

		if !h.recordAudit(w, r, accountID, principal.Subject, "prompt.override.archive", cur.SlotID, cur.ScopeKind, cur.ScopeID, cur.ID, cur.Version+1, cur.Checksum) {
			return
		}

		archived, err := h.store.Archive(ctx, cur.ID, expectedVer, actorID(principal))
		if err != nil {
			h.mapStoreErr(w, r, err)
			return
		}
		h.resolver.Invalidate(accountID, archived.SlotID)
		h.recordActiveGauge(ctx)
		h.publishChanged(ctx, accountID, archived, actorID(principal))
		w.WriteHeader(http.StatusNoContent)
		h.logOp(ctx, "archivePromptOverride", "ok", archived.ID, archived.SlotID, archived.ScopeKind)
	})
}

// ActivatePromptOverride implements POST /api/v1/prompt-overrides/{overrideId}/activate.
func (h *Handler) ActivatePromptOverride(w http.ResponseWriter, r *http.Request, overrideId string, _ gen.ActivatePromptOverrideParams) {
	ctx, principal, accountID, platformAuthz, ok := h.authorizeOperation(w, r, "activatePromptOverride")
	if !ok {
		return
	}
	h.withIdempotency(w, r.WithContext(ctx), accountID, principal.Subject, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		cur, err := h.store.Get(ctx, overrideId)
		if err != nil {
			h.mapStoreErr(w, r, err)
			return
		}
		slot, exists := catalog.Lookup(cur.SlotID)
		if !exists {
			writeValidation(w, r, "/slot_id", fmt.Sprintf("unknown prompt slot %q", cur.SlotID))
			return
		}
		scopeKind := catalog.ScopeKind(cur.ScopeKind)
		if scopeKind == catalog.ScopeAccount || slot.Locked {
			if !h.enforceSecondaryAction(w, r, principal, accountID, platformAuthz, "activatePromptOverride", "prompt", "admin") {
				return
			}
		}
		// Re-validate before activation.
		if err := h.validateOverrideInput(slot, scopeKind, cur.Mode, cur.Template, cur.NoteValue()); err != nil {
			writeValidationFromErr(w, r, err)
			return
		}
		expectedVer, err := resolveExpectedVersion(nil, r.Header.Get("If-Match"))
		if err != nil {
			writeValidation(w, r, "/header/If-Match", err.Error())
			return
		}

		// Audit-first before activating.
		if !h.recordAudit(w, r, accountID, principal.Subject, "prompt.override.activate", cur.SlotID, cur.ScopeKind, cur.ScopeID, cur.ID, cur.Version+1, cur.Checksum) {
			return
		}

		activated, err := h.store.Activate(ctx, cur.ID, expectedVer, actorID(principal))
		if err != nil {
			h.mapStoreErr(w, r, err)
			return
		}
		h.resolver.Invalidate(accountID, activated.SlotID)
		h.recordActiveGauge(ctx)
		h.publishChanged(ctx, accountID, activated, actorID(principal))
		_ = httpx.WriteJSON(w, http.StatusOK, overrideToGen(activated))
		h.logOp(ctx, "activatePromptOverride", "ok", activated.ID, activated.SlotID, activated.ScopeKind)
	})
}

// ListPromptOverrideRevisions implements GET /api/v1/prompt-overrides/{overrideId}/revisions.
func (h *Handler) ListPromptOverrideRevisions(w http.ResponseWriter, r *http.Request, overrideId string, params gen.ListPromptOverrideRevisionsParams) {
	ctx, _, _, _, ok := h.authorizeOperation(w, r, "listPromptOverrideRevisions")
	if !ok {
		return
	}
	limit := 50
	if params.Limit != nil && *params.Limit > 0 {
		limit = *params.Limit
	}
	page, err := h.store.ListRevisions(ctx, overrideId, derefStr(params.Cursor), limit)
	if err != nil {
		h.mapStoreErr(w, r, err)
		return
	}
	items := make([]gen.PromptOverrideRevision, 0, len(page.Items))
	for _, rev := range page.Items {
		items = append(items, revisionToGen(rev))
	}
	resp := gen.PromptOverrideRevisionList{Items: items}
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.NextCursor = &next
		httpx.WriteNextLink(w, r, next)
	}
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// RevertPromptOverride implements POST /api/v1/prompt-overrides/{overrideId}/revert.
func (h *Handler) RevertPromptOverride(w http.ResponseWriter, r *http.Request, overrideId string, _ gen.RevertPromptOverrideParams) {
	ctx, principal, accountID, platformAuthz, ok := h.authorizeOperation(w, r, "revertPromptOverride")
	if !ok {
		return
	}
	h.withIdempotency(w, r.WithContext(ctx), accountID, principal.Subject, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		cur, err := h.store.Get(ctx, overrideId)
		if err != nil {
			h.mapStoreErr(w, r, err)
			return
		}
		slot, _ := catalog.Lookup(cur.SlotID)
		if catalog.ScopeKind(cur.ScopeKind) == catalog.ScopeAccount || slot.Locked {
			if !h.enforceSecondaryAction(w, r, principal, accountID, platformAuthz, "revertPromptOverride", "prompt", "admin") {
				return
			}
		}
		var req gen.PromptOverrideRevertRequest
		if !h.decodeJSON(w, r, &req) {
			return
		}
		if req.Version <= 0 {
			writeValidation(w, r, "/version", "version must be >= 1")
			return
		}

		if !h.recordAudit(w, r, accountID, principal.Subject, "prompt.override.revert", cur.SlotID, cur.ScopeKind, cur.ScopeID, cur.ID, cur.Version+1, cur.Checksum) {
			return
		}

		reverted, err := h.store.Revert(ctx, cur.ID, req.Version, derefStr(req.Note), actorID(principal))
		if err != nil {
			h.mapStoreErr(w, r, err)
			return
		}
		h.resolver.Invalidate(accountID, reverted.SlotID)
		h.recordActiveGauge(ctx)
		h.publishChanged(ctx, accountID, reverted, actorID(principal))
		_ = httpx.WriteJSON(w, http.StatusOK, overrideToGen(reverted))
		h.logOp(ctx, "revertPromptOverride", "ok", reverted.ID, reverted.SlotID, reverted.ScopeKind)
	})
}

// ListPlatformPromptOverrides implements GET /api/v1/platform/prompt-overrides.
func (h *Handler) ListPlatformPromptOverrides(w http.ResponseWriter, r *http.Request, params gen.ListPlatformPromptOverridesParams) {
	ctx, _, ok := h.authorizePlatformOperation(w, r, "listPlatformPromptOverrides")
	if !ok {
		return
	}
	status := ""
	if params.Status != nil {
		status = strings.TrimSpace(string(*params.Status))
	}
	rows, err := h.store.ListPlatform(ctx, derefStr(params.SlotId), status)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	items := make([]gen.PromptOverride, 0, len(rows))
	for _, ov := range rows {
		items = append(items, overrideToGen(ov))
	}
	_ = httpx.WriteJSON(w, http.StatusOK, gen.PromptOverrideList{Items: items})
}

// PutPlatformPromptOverride implements PUT /api/v1/platform/prompt-overrides/{slotId}.
func (h *Handler) PutPlatformPromptOverride(w http.ResponseWriter, r *http.Request, slotId string, _ gen.PutPlatformPromptOverrideParams) {
	ctx, principal, ok := h.authorizePlatformOperation(w, r, "putPlatformPromptOverride")
	if !ok {
		return
	}
	acct := strings.TrimPrefix(strings.TrimSpace(principal.AccountID), authzenforcer.AccountDomainPrefix)
	if acct == "" || acct == "*" {
		acct = "platform"
	}
	ctx = ports.WithAccount(ctx, acct)
	h.withIdempotency(w, r.WithContext(ctx), acct, principal.Subject, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		slot, exists := catalog.Lookup(strings.TrimSpace(slotId))
		if !exists {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, collab.ErrUnknownSlot)
			return
		}
		var req gen.PromptOverrideUpdateRequest
		if !h.decodeJSON(w, r, &req) {
			return
		}
		mode := "replace"
		if req.Mode != nil && strings.TrimSpace(string(*req.Mode)) != "" {
			mode = strings.TrimSpace(string(*req.Mode))
		}
		if err := h.validateOverrideInput(slot, catalog.ScopePlatform, mode, req.Template, derefStr(req.Note)); err != nil {
			writeValidationFromErr(w, r, err)
			return
		}
		expectedVer, err := resolveExpectedVersion(req.ExpectedVersion, r.Header.Get("If-Match"))
		if err != nil {
			writeValidation(w, r, "/header/If-Match", err.Error())
			return
		}

		if !h.recordAudit(w, r, acct, principal.Subject, "prompt.platform.put", slot.ID, "platform", "", "", 0, render.Checksum(req.Template)) {
			return
		}

		var varsDef map[string]any
		if req.VarsDefault != nil {
			varsDef = *req.VarsDefault
		}
		ov, err := h.store.PutPlatform(ctx, promptstore.PutPlatformInput{
			SlotID:          slot.ID,
			Mode:            mode,
			Template:        req.Template,
			VarsDefault:     varsDef,
			Note:            derefStr(req.Note),
			ExpectedVersion: expectedVer,
			Actor:           actorID(principal),
		})
		if err != nil {
			h.mapStoreErr(w, r, err)
			return
		}
		h.resolver.Invalidate("", ov.SlotID)
		h.recordActiveGauge(ctx)
		h.publishChanged(ctx, "", ov, actorID(principal))
		_ = httpx.WriteJSON(w, http.StatusOK, overrideToGen(ov))
		h.logOp(ctx, "putPlatformPromptOverride", "ok", ov.ID, ov.SlotID, ov.ScopeKind)
	})
}

func (h *Handler) validateOverrideInput(slot catalog.Slot, scopeKind catalog.ScopeKind, mode, tmplStr, note string) error {
	switch mode {
	case "replace", "append", "prepend", "disable":
	default:
		return &httpx.FieldError{Field: "/mode", Message: fmt.Sprintf("unsupported merge mode %q", mode)}
	}
	if err := catalog.CheckOverrideAllowed(slot, scopeKind, mode); err != nil {
		return &httpx.FieldError{Field: "/mode", Message: err.Error()}
	}
	if len(tmplStr) > maxTemplateBytes {
		return &httpx.FieldError{Field: "/template", Message: fmt.Sprintf("template exceeds %d bytes", maxTemplateBytes)}
	}
	if len([]rune(note)) > maxNoteRunes {
		return &httpx.FieldError{Field: "/note", Message: fmt.Sprintf("note exceeds %d characters", maxNoteRunes)}
	}
	if mode != "disable" {
		if err := render.ValidateForSave(slot, tmplStr); err != nil {
			return err
		}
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
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return nil, authzenforcer.Principal{}, "", false, false
	}
	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return nil, authzenforcer.Principal{}, "", false, false
	}
	entry, found := gen.LookupOperationAuthz(operation)
	if !found || entry.Obj == "" || entry.Act == "" {
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return nil, authzenforcer.Principal{}, "", false, false
	}
	accountID := strings.TrimSpace(principal.AccountID)
	platformAuthorized := false

	if ctxAcct, hasCtx := ports.AccountFromContext(ctx); hasCtx && strings.TrimSpace(ctxAcct) != "" && !matchesAccount(principal, ctxAcct) {
		allowed, err := enf.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, entry.Obj, entry.Act)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return nil, authzenforcer.Principal{}, "", false, false
		}
		if !allowed {
			authzenforcer.RejectCrossTenant(w, r, principal, entry.Obj, entry.Act, h.refusalAuditor, h.concreteEnforcer(enf), h.logger)
			return nil, authzenforcer.Principal{}, "", false, false
		}
		platformAuthorized = true
		accountID = strings.TrimPrefix(strings.TrimSpace(ctxAcct), authzenforcer.AccountDomainPrefix)
	}

	ctx = ports.WithAccount(ctx, accountID)
	if !platformAuthorized {
		allowed, err := enf.Enforce(ctx, principal.Subject, principal.Domain(), entry.Obj, entry.Act)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return nil, authzenforcer.Principal{}, "", false, false
		}
		if !allowed {
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return nil, authzenforcer.Principal{}, "", false, false
		}
	}
	return ctx, principal, accountID, platformAuthorized, true
}

func (h *Handler) authorizePlatformOperation(
	w http.ResponseWriter,
	r *http.Request,
	operation string,
) (context.Context, authzenforcer.Principal, bool) {
	ctx := r.Context()
	enf := h.resolveEnforcer()
	if enf == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return nil, authzenforcer.Principal{}, false
	}
	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.Subject) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return nil, authzenforcer.Principal{}, false
	}
	entry, found := gen.LookupOperationAuthz(operation)
	if !found || entry.Obj == "" || entry.Act == "" {
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return nil, authzenforcer.Principal{}, false
	}
	allowed, err := enf.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, entry.Obj, entry.Act)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return nil, authzenforcer.Principal{}, false
	}
	if !allowed && principal.Domain() != "" && principal.Domain() != authzenforcer.PlatformDomain {
		allowed, err = enf.Enforce(ctx, principal.Subject, principal.Domain(), entry.Obj, entry.Act)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return nil, authzenforcer.Principal{}, false
		}
	}
	if !allowed {
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return nil, authzenforcer.Principal{}, false
	}
	return ctx, principal, true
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
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return false
	}
	domain := principal.Domain()
	if platformAuthz {
		domain = authzenforcer.PlatformDomain
	}
	allowed, err := enf.Enforce(ctx, principal.Subject, domain, obj, act)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return false
	}
	if !allowed {
		h.logOp(ctx, operation, "forbidden_secondary", "", "", obj+":"+act)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return false
	}
	return true
}

func (h *Handler) recordAudit(
	w http.ResponseWriter,
	r *http.Request,
	accountID, subject, action, slotID, scopeKind, scopeID, overrideID string,
	version int64,
	checksum string,
) bool {
	if h.audit == nil {
		return true
	}
	acct := strings.TrimSpace(accountID)
	if acct == "" {
		acct = "platform"
	}
	target := fmt.Sprintf("%s:%s:%s@v%d#%s", scopeKind, scopeID, slotID, version, checksum)
	if overrideID != "" {
		target = overrideID + ":" + target
	}
	_, err := h.audit.Record(r.Context(), policyaudit.Entry{
		AccountID: acct,
		Actor:     subject,
		Tool:      action,
		Kind:      ports.ActionKind("prompt_override"),
		Target:    target,
		Outcome:   "allowed",
	})
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("audit trail unavailable"))
		return false
	}
	return true
}

func (h *Handler) publishChanged(ctx context.Context, accountID string, ov promptstore.PromptOverride, actor string) {
	if h.bus == nil {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"type":        TopicPromptOverrideChanged,
		"override_id": ov.ID,
		"account_id":  accountID,
		"slot_id":     ov.SlotID,
		"scope_kind":  ov.ScopeKind,
		"scope_id":    ov.ScopeID,
		"version":     ov.Version,
		"status":      ov.Status,
		"checksum":    ov.Checksum,
		"actor":       actor,
	})
	if err != nil {
		return
	}
	_ = h.bus.Publish(ctx, TopicPromptOverrideChanged, payload)
}

func (h *Handler) recordActiveGauge(ctx context.Context) {
	counts, err := h.store.CountActiveByScopeKind(ctx)
	if err != nil {
		return
	}
	for scopeKind, count := range counts {
		h.overridesActive.Record(ctx, count, attribute.String("scope_kind", scopeKind))
	}
}

func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, accountID, subject string, fn http.HandlerFunc) {
	raw := r.Header.Get(httpx.HeaderIdempotencyKey)
	if raw == "" || h.idempotency == nil {
		fn(w, r)
		return
	}
	trimmed := strings.TrimSpace(raw)
	invalid := trimmed == "" || len(trimmed) > httpx.MaxIdempotencyKeyLength
	if !invalid {
		for i := 0; i < len(trimmed); i++ {
			if trimmed[i] < 0x21 || trimmed[i] > 0x7e {
				invalid = true
				break
			}
		}
	}
	if invalid {
		h.idempotency.Middleware(fn).ServeHTTP(w, r)
		return
	}
	sum := sha256.Sum256([]byte(accountID + "\x00" + subject + "\x00" + trimmed))
	cloned := r.Clone(r.Context())
	cloned.Header = r.Header.Clone()
	cloned.Header.Set(httpx.HeaderIdempotencyKey, hex.EncodeToString(sum[:]))
	h.idempotency.Middleware(fn).ServeHTTP(w, cloned)
}

func (h *Handler) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return false
	}
	limited := io.LimitReader(r.Body, h.maxBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unable to read request body"))
		return false
	}
	if int64(len(raw)) > h.maxBodyBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodeInvalidRequest, errors.New("request body too large"))
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return false
	}
	return true
}

func (h *Handler) mapStoreErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ports.ErrNotFound):
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("prompt override not found"))
	case errors.Is(err, promptstore.ErrVersionMismatch), errors.Is(err, promptstore.ErrNotDraft), errors.Is(err, ports.ErrConflict):
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, err)
	case errors.Is(err, ports.ErrInvalidInput):
		writeValidation(w, r, "", err.Error())
	default:
		httpx.FromError(w, r, err)
	}
}

func (h *Handler) resolveEnforcer() app.Enforcer {
	if h.resolveEnfFn != nil {
		if e := h.resolveEnfFn(); !isNilEnforcer(e) {
			return e
		}
	}
	if !isNilEnforcer(h.enforcerIface) {
		return h.enforcerIface
	}
	if h.enforcer != nil {
		return h.enforcer
	}
	return nil
}

func (h *Handler) concreteEnforcer(e app.Enforcer) *authzenforcer.Enforcer {
	if h.enforcer != nil {
		return h.enforcer
	}
	if ce, ok := e.(*authzenforcer.Enforcer); ok {
		return ce
	}
	return nil
}

func (h *Handler) logOp(ctx context.Context, op, outcome, overrideID, slotID, scopeKind string) {
	if h.logger == nil {
		return
	}
	acct, _ := ports.AccountFromContext(ctx)
	_, span := h.tracer.Start(ctx, "prompt."+op)
	span.SetStatus(codes.Ok, outcome)
	span.End()
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", acct),
		slog.String("operation", op),
		slog.String("outcome", outcome),
		slog.String("override_id", overrideID),
		slog.String("slot_id", slotID),
		slog.String("scope_kind", scopeKind),
	)
}

func writeValidation(w http.ResponseWriter, r *http.Request, field, msg string) {
	httpx.FromError(w, r, &httpx.FieldError{Field: field, Message: msg})
}

func writeValidationFromErr(w http.ResponseWriter, r *http.Request, err error) {
	var fe *httpx.FieldError
	if errors.As(err, &fe) {
		httpx.FromError(w, r, fe)
		return
	}
	if ve, ok := render.IsValidationError(err); ok {
		field := "/template"
		if ve.Variable != "" {
			field = "/template"
		}
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   field,
			Message: ve.Error(),
		})
		return
	}
	writeValidation(w, r, "/template", err.Error())
}

func resolveExpectedVersion(bodyVer *int64, ifMatch string) (*int64, error) {
	if bodyVer != nil {
		return bodyVer, nil
	}
	trimmed := strings.TrimSpace(ifMatch)
	if trimmed == "" || trimmed == "*" {
		return nil, nil
	}
	trimmed = strings.TrimPrefix(trimmed, "W/")
	trimmed = strings.Trim(trimmed, `"`)
	trimmed = strings.TrimPrefix(trimmed, "v")
	parsed, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || parsed < 0 {
		return nil, fmt.Errorf("invalid If-Match version %q", ifMatch)
	}
	return &parsed, nil
}

func matchesAccount(p authzenforcer.Principal, raw string) bool {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), authzenforcer.AccountDomainPrefix)
	if trimmed == "" || strings.EqualFold(trimmed, strings.TrimSpace(p.AccountID)) {
		return true
	}
	return p.AccountSlug != "" && strings.EqualFold(trimmed, strings.TrimSpace(p.AccountSlug))
}

func actorID(p authzenforcer.Principal) string {
	if id := strings.TrimSpace(p.UserID); id != "" {
		return id
	}
	return strings.TrimPrefix(strings.TrimSpace(p.Subject), "user:")
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func isNilEnforcer(e app.Enforcer) bool {
	if e == nil {
		return true
	}
	rv := reflect.ValueOf(e)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Slice, reflect.Map, reflect.Chan, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

func slotToGen(s catalog.Slot) gen.PromptSlot {
	levels := make([]gen.PromptScopeKind, len(s.Levels))
	for i, l := range s.Levels {
		levels[i] = gen.PromptScopeKind(l)
	}
	order := s.Order
	maxBytes := s.MaxBytes
	role := gen.PromptModelRole(s.ModelRole)
	defTmpl := s.DefaultTemplate
	vars := make([]gen.PromptSlotVar, len(s.Vars))
	for i, v := range s.Vars {
		req := v.Required
		ex := v.Example
		vars[i] = gen.PromptSlotVar{
			Name:     v.Name,
			Type:     gen.PromptSlotVarType(v.Type),
			Trust:    gen.PromptVarTrust(v.Trust),
			Required: &req,
			Example:  &ex,
		}
	}
	out := gen.PromptSlot{
		Id:              s.ID,
		Stage:           gen.PromptStage(s.Stage),
		Group:           gen.PromptSlotGroup(s.Group),
		Placement:       gen.PromptPlacement(s.Placement),
		Order:           &order,
		ModelRole:       &role,
		Levels:          levels,
		Locked:          s.Locked,
		MaxBytes:        &maxBytes,
		DefaultTemplate: &defTmpl,
		Vars:            &vars,
	}
	if s.OutputSchema != nil {
		schema := s.OutputSchema
		out.OutputSchema = &schema
	}
	return out
}

func effectiveToGen(eff promptreg.EffectiveSlot) gen.PromptEffectiveSlot {
	layers := make([]gen.PromptLayer, len(eff.Layers))
	for i, l := range eff.Layers {
		ver := l.Version
		cs := l.Checksum
		layers[i] = gen.PromptLayer{
			Level:      gen.PromptScopeKind(l.Level),
			OverrideId: l.OverrideID,
			Version:    &ver,
			Mode:       gen.PromptMergeMode(l.Mode),
			Checksum:   &cs,
		}
	}
	locked := eff.Slot.Locked
	placement := gen.PromptPlacement(eff.Slot.Placement)
	tmpl := eff.Template
	cs := eff.Checksum
	return gen.PromptEffectiveSlot{
		SlotId:    eff.Slot.ID,
		Placement: &placement,
		Locked:    &locked,
		Layers:    layers,
		Template:  &tmpl,
		Checksum:  &cs,
	}
}

func overrideToGen(ov promptstore.PromptOverride) gen.PromptOverride {
	cs := ov.Checksum
	tmpl := ov.Template
	createdBy := ov.CreatedBy
	createdAt := ov.CreatedAt
	updatedAt := ov.UpdatedAt
	out := gen.PromptOverride{
		Id:        ov.ID,
		AccountId: ov.AccountID,
		ScopeKind: gen.PromptScopeKind(ov.ScopeKind),
		ScopeId:   ov.ScopeID,
		SlotId:    ov.SlotID,
		Mode:      gen.PromptMergeMode(ov.Mode),
		Status:    gen.PromptOverrideStatus(ov.Status),
		Template:  &tmpl,
		Version:   ov.Version,
		Checksum:  &cs,
		Note:      ov.Note,
		CreatedBy: &createdBy,
		CreatedAt: &createdAt,
		UpdatedAt: &updatedAt,
	}
	if m := ov.VarsDefaultMap(); len(m) > 0 {
		out.VarsDefault = &m
	}
	return out
}

func revisionToGen(rev promptstore.PromptOverrideRevision) gen.PromptOverrideRevision {
	mode := gen.PromptMergeMode(rev.Mode)
	status := gen.PromptOverrideStatus(rev.Status)
	tmpl := rev.Template
	cs := rev.Checksum
	actor := rev.Actor
	createdAt := rev.CreatedAt
	return gen.PromptOverrideRevision{
		Id:         rev.ID,
		OverrideId: rev.OverrideID,
		Version:    rev.Version,
		Mode:       &mode,
		Status:     &status,
		Template:   &tmpl,
		Checksum:   &cs,
		Actor:      &actor,
		CreatedAt:  &createdAt,
	}
}

// --- Cloud server wrapper & composition-root wiring ---

type promptServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

// WrapServer composes h onto base so all 12 prompt registry operations are served
// by h while every other operation delegates to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newPromptServer(base, h, nil)
	s.resolve()
	return s
}

func newPromptServer(base gen.ServerInterface, h *Handler, a *app.App) *promptServer {
	if prev, ok := base.(*promptServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &promptServer{handler: h, base: base, app: a}
}

func (s *promptServer) resolve() {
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

func (s *promptServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *promptServer) ListPromptSlots(w http.ResponseWriter, r *http.Request, params gen.ListPromptSlotsParams) {
	s.handler.ListPromptSlots(w, r, params)
}

func (s *promptServer) GetEffectivePromptSlot(w http.ResponseWriter, r *http.Request, slotId string, params gen.GetEffectivePromptSlotParams) {
	s.handler.GetEffectivePromptSlot(w, r, slotId, params)
}

func (s *promptServer) ListPromptOverrides(w http.ResponseWriter, r *http.Request, params gen.ListPromptOverridesParams) {
	s.handler.ListPromptOverrides(w, r, params)
}

func (s *promptServer) CreatePromptOverride(w http.ResponseWriter, r *http.Request, params gen.CreatePromptOverrideParams) {
	s.handler.CreatePromptOverride(w, r, params)
}

func (s *promptServer) GetPromptOverride(w http.ResponseWriter, r *http.Request, overrideId string) {
	s.handler.GetPromptOverride(w, r, overrideId)
}

func (s *promptServer) UpdatePromptOverride(w http.ResponseWriter, r *http.Request, overrideId string, params gen.UpdatePromptOverrideParams) {
	s.handler.UpdatePromptOverride(w, r, overrideId, params)
}

func (s *promptServer) ArchivePromptOverride(w http.ResponseWriter, r *http.Request, overrideId string, params gen.ArchivePromptOverrideParams) {
	s.handler.ArchivePromptOverride(w, r, overrideId, params)
}

func (s *promptServer) ActivatePromptOverride(w http.ResponseWriter, r *http.Request, overrideId string, params gen.ActivatePromptOverrideParams) {
	s.handler.ActivatePromptOverride(w, r, overrideId, params)
}

func (s *promptServer) ListPromptOverrideRevisions(w http.ResponseWriter, r *http.Request, overrideId string, params gen.ListPromptOverrideRevisionsParams) {
	s.handler.ListPromptOverrideRevisions(w, r, overrideId, params)
}

func (s *promptServer) RevertPromptOverride(w http.ResponseWriter, r *http.Request, overrideId string, params gen.RevertPromptOverrideParams) {
	s.handler.RevertPromptOverride(w, r, overrideId, params)
}

func (s *promptServer) ListPlatformPromptOverrides(w http.ResponseWriter, r *http.Request, params gen.ListPlatformPromptOverridesParams) {
	s.handler.ListPlatformPromptOverrides(w, r, params)
}

func (s *promptServer) PutPlatformPromptOverride(w http.ResponseWriter, r *http.Request, slotId string, params gen.PutPlatformPromptOverrideParams) {
	s.handler.PutPlatformPromptOverride(w, r, slotId, params)
}

// WireApp wires the 12 prompt registry API operations and DB-backed resolver
// onto hugo-cloud's API App from cmd/hugo-cloud/wire.go.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var (
		store          *promptstore.Store
		auditSink      AuditSink
		refusalAuditor authzenforcer.AuditRecorder
	)

	if rawStore, ok := a.Repos.Lookup(RepoNamePromptStore); ok && rawStore != nil {
		if ps, ok := rawStore.(*promptstore.Store); ok {
			store = ps
		}
	}

	if rawCore, ok := a.Repos.Lookup("core.store"); ok && rawCore != nil {
		if cStore, ok := rawCore.(*corestore.Store); ok && cStore != nil && cStore.DB() != nil {
			if store == nil {
				dialect := promptstore.DialectPostgres
				if cStore.Dialect() == corestore.DialectSQLite {
					dialect = promptstore.DialectSQLite
				}
				if ps, err := promptstore.NewFromGORM(cStore.DB(), dialect, promptstore.WithClock(a.Clock), promptstore.WithLogger(a.Logger)); err == nil {
					store = ps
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

	if store == nil {
		return
	}

	resolver := promptreg.New(store)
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

	handler, err := NewHandler(Config{
		Store:           store,
		Resolver:        resolver,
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
		return
	}

	srv := newPromptServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register(RepoNamePromptStore, store)
	a.Repos.Register(RepoNamePromptResolver, resolver)
	a.Repos.Register("api.prompts", handler)
}

// HugodBundle retains the local prompt store and DB-backed resolver wired onto a hugod App.
type HugodBundle struct {
	Store    *promptstore.Store
	Resolver *promptreg.Resolver
}

var (
	hugodMu      sync.RWMutex
	hugodBundles = map[*botapp.App]*HugodBundle{}
)

// ForHugodApp returns the HugodBundle wired onto a, or nil if WireHugod has not been called.
func ForHugodApp(a *botapp.App) *HugodBundle {
	if a == nil {
		return nil
	}
	hugodMu.RLock()
	defer hugodMu.RUnlock()
	return hugodBundles[a]
}

// WireHugod initializes the local SQLite prompt override store and
// collab.PromptResolver on hugod, registers the HugodBundle for runtime lookup,
// and invalidates its cache whenever prompt.override.changed arrives on the
// local event bus.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	gdb, err := gorm.Open(corestore.NewSQLiteDialectorWithConn(a.Store.DB()), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		return fmt.Errorf("prompts: open hugod gorm sqlite: %w", err)
	}
	store, err := promptstore.NewFromGORM(gdb, promptstore.DialectSQLite, promptstore.WithClock(a.Clock), promptstore.WithLogger(a.Logger))
	if err != nil {
		return err
	}
	resolver := promptreg.New(store)

	hugodMu.Lock()
	hugodBundles[a] = &HugodBundle{
		Store:    store,
		Resolver: resolver,
	}
	hugodMu.Unlock()

	var (
		subCancel context.CancelFunc
		subHandle ports.Subscription
	)
	if a.Bus != nil {
		subCtx, cancel := context.WithCancel(context.Background())
		sub, subErr := a.Bus.Subscribe(subCtx, TopicPromptOverrideChanged)
		if subErr == nil && sub != nil {
			subCancel = cancel
			subHandle = sub
			go func() {
				for msg := range sub.Messages() {
					var ev struct {
						AccountID string `json:"account_id"`
						SlotID    string `json:"slot_id"`
					}
					if jsonErr := json.Unmarshal(msg.Payload, &ev); jsonErr == nil {
						resolver.Invalidate(ev.AccountID, ev.SlotID)
					} else {
						resolver.Invalidate("", "")
					}
				}
			}()
		} else {
			cancel()
		}
	}

	a.AddCloseHook(func(_ context.Context) error {
		hugodMu.Lock()
		delete(hugodBundles, a)
		hugodMu.Unlock()
		if subCancel != nil {
			subCancel()
		}
		if subHandle != nil {
			return subHandle.Unsubscribe()
		}
		return nil
	})
	return nil
}

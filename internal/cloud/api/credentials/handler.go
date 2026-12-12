// Package credentials implements the 7 metadata-only Cloud API operations for
// HUGO's encrypted Login & Credential Vault (CAP-VAULT-API, D-044):
//
//   - GET    /api/v1/credentials
//   - POST   /api/v1/credentials
//   - GET    /api/v1/credentials/{credentialId}
//   - PATCH  /api/v1/credentials/{credentialId}
//   - DELETE /api/v1/credentials/{credentialId}
//   - POST   /api/v1/credentials/{credentialId}/rotate
//   - PUT    /api/v1/credentials/{credentialId}/grants
//
// Secret payloads are write-only on create and rotate, sealed with a per-record
// AES-256-GCM DEK in internal/vault, and never returned in HTTP responses,
// error details, structured logs, traces, audit entries, or emitted events.
package credentials

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for CAP-VAULT-API.
	LogEvent = "cap.cap_vault_api"

	// ServiceName identifies this component in structured logs.
	ServiceName = "credentials_api"

	// DefaultDeviceID stamps server-originated cloud vault lifecycle events.
	DefaultDeviceID = "cloud"

	maxCredentialNameLen = 128
	maxUsernameHintLen   = 256
	maxListLimit         = 200
)

var ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// Enforcer evaluates tenant-scoped Casbin RBAC decisions.
type Enforcer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// MetadataUpdate describes a metadata-only PATCH update to a vault credential.
// Secret payloads, ciphertext, wrapped DEK, key_version, and rotated_at are
// intentionally excluded.
type MetadataUpdate struct {
	ID              string
	ExpectedVersion int64
	Name            *string
	SitePatterns    *[]string
	UsernameHint    *string
	AllowedTools    *[]string
}

// MetadataUpdater applies optimistic metadata-only updates without touching
// encrypted envelope material or bumping rotated_at.
type MetadataUpdater interface {
	UpdateMetadata(ctx context.Context, upd MetadataUpdate) (ports.CredentialMeta, error)
}

// EventPublisher emits metadata-only HUGO domain events (`credential.rotated`,
// `credential.revoked`) with zero secret material.
type EventPublisher interface {
	PublishEvent(ctx context.Context, env gen.EventEnvelope, ev gen.HugoEvent) error
}

// BusEventPublisher adapts ports.Bus into EventPublisher by encoding typed
// AsyncAPI envelopes via gen.EncodeEventEnvelope.
type BusEventPublisher struct {
	bus      ports.Bus
	clock    ports.Clock
	deviceID string
	seq      atomic.Int64
}

// NewBusEventPublisher constructs an EventPublisher backed by bus. Returns nil
// when bus is nil.
func NewBusEventPublisher(bus ports.Bus, clock ports.Clock) *BusEventPublisher {
	if bus == nil {
		return nil
	}
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &BusEventPublisher{
		bus:      bus,
		clock:    clock,
		deviceID: DefaultDeviceID,
	}
}

// PublishEvent encodes env + ev and publishes to `events.<account_id>` on bus.
func (p *BusEventPublisher) PublishEvent(ctx context.Context, env gen.EventEnvelope, ev gen.HugoEvent) error {
	if p == nil || p.bus == nil {
		return nil
	}
	if env.DeviceID == "" {
		env.DeviceID = p.deviceID
	}
	if env.Seq == 0 {
		env.Seq = p.seq.Add(1)
	}
	if env.At.IsZero() {
		env.At = p.clock.Now().UTC()
	}
	wire, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return err
	}
	topic := "events." + env.AccountID
	return p.bus.Publish(ctx, topic, wire)
}

// Config configures a credentials HTTP Handler.
type Config struct {
	// Vault performs tenant-scoped credential lifecycle operations. Required.
	Vault ports.CredentialVault

	// MetadataUpdater optionally applies metadata-only PATCH mutations without
	// mutating ciphertext or rotated_at (backed by *capabilities.CredentialRepo).
	MetadataUpdater MetadataUpdater

	// Enforcer evaluates Casbin RBAC rules (`credential:read`, `credential:write`,
	// `credential:admin`) for every operation. Required; fails closed if nil.
	Enforcer Enforcer

	// AuditSink records secret-free pre-mutation audit rows before every write
	// (create, update, rotate, grants, revoke). Required; fails closed if nil or
	// if recording returns an error.
	AuditSink vault.AuditSink

	// RefusalAuditor optionally persists authorization refusal rows (403) without
	// target names, secrets, or caller emails.
	RefusalAuditor enforcer.AuditRecorder

	// Events optionally publishes `credential.rotated` and `credential.revoked`
	// metadata-only domain events.
	Events EventPublisher

	// IdempotencyRepo optionally enables Idempotency-Key replay and 409 conflict
	// detection across the 5 mutation operations.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// Tx optionally wraps compound mutations (e.g. create + initial bot grants)
	// in a single transaction.
	Tx ports.Tx

	// Clock supplies deterministic timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured `cap.cap_vault_api` events without secrets.
	Logger *slog.Logger

	// Tracer emits OpenTelemetry spans for vault HTTP operations.
	Tracer trace.Tracer
}

// Handler implements the 7 OpenAPI credential vault endpoints on hugo-cloud.
type Handler struct {
	vault          ports.CredentialVault
	metaUpdater    MetadataUpdater
	enforcer       Enforcer
	auditSink      vault.AuditSink
	refusalAuditor enforcer.AuditRecorder
	events         EventPublisher
	idempotency    *httpx.IdempotencyMiddleware
	tx             ports.Tx
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg Config) *Handler {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	var idem *httpx.IdempotencyMiddleware
	if cfg.IdempotencyRepo != nil {
		idem = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.IdempotencyRepo,
			Clock: clk,
		})
	}
	return &Handler{
		vault:          cfg.Vault,
		metaUpdater:    cfg.MetadataUpdater,
		enforcer:       cfg.Enforcer,
		auditSink:      cfg.AuditSink,
		refusalAuditor: cfg.RefusalAuditor,
		events:         cfg.Events,
		idempotency:    idem,
		tx:             cfg.Tx,
		clock:          clk,
		logger:         logger,
		tracer:         cfg.Tracer,
	}
}

func (h *Handler) withIdempotency(fn http.HandlerFunc) http.HandlerFunc {
	if h == nil || h.idempotency == nil {
		return fn
	}
	wrapped := h.idempotency.Middleware(fn)
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if _, err := ports.RequireAccount(ctx); err != nil {
			if p, ok := enforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(p.AccountID) != "" {
				r = r.WithContext(ports.WithAccount(ctx, p.AccountID))
			}
		}
		wrapped.ServeHTTP(w, r)
	}
}

// ListCredentials handles `GET /api/v1/credentials` (`listCredentials`).
func (h *Handler) ListCredentials(w http.ResponseWriter, r *http.Request, params gen.ListCredentialsParams) {
	ctx, span := h.startSpan(r.Context(), "credentials.list")
	defer span.End()

	principal, ctx, ok := h.requirePrincipal(w, r.WithContext(ctx), "listCredentials")
	if !ok {
		return
	}
	if !h.requireVaultAndEnforcer(w, ctx, principal, "listCredentials") {
		return
	}
	if !h.enforce(w, ctx, principal, "listCredentials", "read") {
		return
	}

	opts := ports.ListOpts{
		Filter: make(map[string]string),
	}
	if params.Cursor != nil {
		opts.Cursor = strings.TrimSpace(*params.Cursor)
	}
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > maxListLimit {
			h.writeValidationError(w, ctx, http.StatusBadRequest, httpx.CodeInvalidLimit, "/query/limit", fmt.Sprintf("limit must be between 1 and %d", maxListLimit))
			return
		}
		opts.Limit = *params.Limit
	}
	if params.Scope != nil {
		sc := ports.CredentialScope(strings.TrimSpace(string(*params.Scope)))
		if !sc.Valid() {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/query/scope", "scope must be one of user, bot, account")
			return
		}
		opts.Filter["scope"] = string(sc)
	}
	if params.Kind != nil {
		kd := ports.CredentialKind(strings.TrimSpace(string(*params.Kind)))
		if !kd.Valid() {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/query/kind", "kind must be one of login, password, api_token, totp_seed, header_bundle")
			return
		}
		opts.Filter["kind"] = string(kd)
	}
	if params.Name != nil {
		name := strings.TrimSpace(*params.Name)
		if len(name) > maxCredentialNameLen {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/query/name", "name exceeds maximum length")
			return
		}
		if name != "" {
			opts.Filter["name"] = name
		}
	}
	if params.IncludeRevoked != nil && *params.IncludeRevoked {
		opts.Filter["include_revoked"] = "true"
	}

	isAdmin, err := h.hasAdminPermission(ctx, principal)
	if err != nil {
		h.finishSpanErr(span, err)
		h.logEvent(ctx, principal.AccountID, "", "listCredentials", "", "authz_error")
		h.writeError(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization check unavailable")
		return
	}

	page, err := h.vault.ListMeta(ctx, opts)
	if err != nil {
		h.finishSpanErr(span, err)
		h.mapVaultError(w, ctx, principal, "listCredentials", "", err)
		return
	}

	items := make([]gen.Credential, 0, len(page.Items))
	for _, meta := range page.Items {
		if !isAdmin && meta.Scope == ports.CredentialScopeUser && meta.OwnerUserID != nil && *meta.OwnerUserID != principal.UserID {
			continue
		}
		items = append(items, metaToAPI(meta))
	}

	resp := gen.CredentialList{Items: items}
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.NextCursor = &next
	}

	h.logEvent(ctx, principal.AccountID, "", "listCredentials", "", "ok")
	writeJSONNoStore(w, http.StatusOK, resp)
}

// CreateCredential handles `POST /api/v1/credentials` (`createCredential`).
func (h *Handler) CreateCredential(w http.ResponseWriter, r *http.Request, _ gen.CreateCredentialParams) {
	h.withIdempotency(h.createCredential)(w, r)
}

func (h *Handler) createCredential(w http.ResponseWriter, r *http.Request) {
	ctx, span := h.startSpan(r.Context(), "credentials.create")
	defer span.End()

	principal, ctx, ok := h.requirePrincipal(w, r.WithContext(ctx), "createCredential")
	if !ok {
		return
	}
	if !h.requireVaultAndEnforcer(w, ctx, principal, "createCredential") {
		return
	}
	if !h.enforce(w, ctx, principal, "createCredential", "write") {
		return
	}

	var req gen.CreateCredentialRequest
	if !h.decodeStrictJSON(w, ctx, r, &req) {
		return
	}
	// Clear caller secret references before returning so plaintext does not linger
	// in local request structs beyond vault sealing.
	defer clearStringMap(req.Payload)

	name, ok := validateCredentialName(req.Name)
	if !ok {
		h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/name", "name must be 1 to 128 printable characters")
		return
	}
	kind := ports.CredentialKind(strings.TrimSpace(string(req.Kind)))
	if !kind.Valid() {
		h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/kind", "kind must be one of login, password, api_token, totp_seed, header_bundle")
		return
	}
	scope := ports.CredentialScopeUser
	if req.Scope != nil && strings.TrimSpace(string(*req.Scope)) != "" {
		scope = ports.CredentialScope(strings.TrimSpace(string(*req.Scope)))
	}
	if !scope.Valid() {
		h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/scope", "scope must be one of user, bot, account")
		return
	}
	if !validatePayloadMap(req.Payload) {
		h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/payload", "payload must contain at least one non-empty secret entry")
		return
	}

	var patterns []string
	if req.SitePatterns != nil {
		var err error
		patterns, err = validateSitePatterns(*req.SitePatterns)
		if err != nil {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/site_patterns", "site_patterns contains an invalid origin pattern")
			return
		}
	}

	var allowedTools []string
	if req.AllowedTools != nil {
		var err error
		allowedTools, err = validateAllowedTools(*req.AllowedTools)
		if err != nil {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/allowed_tools", "allowed_tools entries must be non-empty without surrounding whitespace")
			return
		}
	}

	var usernameHint *string
	if req.UsernameHint != nil {
		if len(*req.UsernameHint) > maxUsernameHintLen {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/username_hint", "username_hint exceeds maximum length")
			return
		}
		if trimmed := strings.TrimSpace(*req.UsernameHint); trimmed != "" {
			usernameHint = &trimmed
		}
	}

	var initialBots []string
	if req.AllowedBotIds != nil {
		var err error
		initialBots, err = validateULIDSlice(*req.AllowedBotIds)
		if err != nil {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/allowed_bot_ids", "allowed_bot_ids must contain valid 26-character ULIDs")
			return
		}
	}

	if scope == ports.CredentialScopeAccount {
		if !h.enforce(w, ctx, principal, "createCredential", "admin") {
			return
		}
	}

	var ownerUserID *string
	if scope == ports.CredentialScopeUser {
		uid := principal.UserID
		ownerUserID = &uid
	}

	credID := capabilities.NewULID()
	if !h.recordPreMutationAudit(w, ctx, principal, "createCredential", "credential.create", credID) {
		return
	}

	createReq := ports.CredentialCreateRequest{
		ID:           credID,
		Scope:        scope,
		OwnerUserID:  ownerUserID,
		Name:         name,
		Kind:         kind,
		SitePatterns: patterns,
		UsernameHint: usernameHint,
		AllowedTools: allowedTools,
		CreatedBy:    principal.UserID,
		Payload:      req.Payload,
		CreatedAt:    h.now(),
	}

	var meta ports.CredentialMeta
	runCreate := func(opCtx context.Context) error {
		created, err := h.vault.Create(opCtx, createReq)
		if err != nil {
			return err
		}
		meta = created
		if len(initialBots) > 0 {
			if err := h.vault.SetBotGrants(opCtx, created.ID, initialBots, principal.UserID); err != nil {
				if h.tx == nil {
					_ = h.vault.Revoke(opCtx, created.ID, h.now())
				}
				return err
			}
			updated, err := h.vault.GetMeta(opCtx, created.ID)
			if err != nil {
				return err
			}
			meta = updated
		}
		return nil
	}

	var err error
	if len(initialBots) > 0 && h.tx != nil {
		err = h.tx.InTx(ctx, runCreate)
	} else {
		err = runCreate(ctx)
	}
	if err != nil {
		h.finishSpanErr(span, err)
		h.mapVaultError(w, ctx, principal, "createCredential", credID, err)
		return
	}

	span.SetAttributes(
		attribute.String("credential.scope", string(meta.Scope)),
		attribute.String("credential.kind", string(meta.Kind)),
	)
	h.logEvent(ctx, principal.AccountID, "", "createCredential", meta.ID, "ok")
	writeJSONNoStore(w, http.StatusCreated, metaToAPI(meta))
}

// GetCredential handles `GET /api/v1/credentials/{credentialId}` (`getCredential`).
func (h *Handler) GetCredential(w http.ResponseWriter, r *http.Request, credentialId string) {
	ctx, span := h.startSpan(r.Context(), "credentials.get")
	defer span.End()

	principal, ctx, ok := h.requirePrincipal(w, r.WithContext(ctx), "getCredential")
	if !ok {
		return
	}
	if !h.requireVaultAndEnforcer(w, ctx, principal, "getCredential") {
		return
	}
	if !h.enforce(w, ctx, principal, "getCredential", "read") {
		return
	}
	if !isValidULID(credentialId) {
		h.writeError(w, ctx, http.StatusNotFound, httpx.CodeNotFound, "credential not found")
		return
	}

	meta, err := h.vault.GetMeta(ctx, credentialId)
	if err != nil {
		h.finishSpanErr(span, err)
		h.mapVaultError(w, ctx, principal, "getCredential", credentialId, err)
		return
	}

	if meta.Scope == ports.CredentialScopeUser && meta.OwnerUserID != nil && *meta.OwnerUserID != principal.UserID {
		if !h.enforce(w, ctx, principal, "getCredential", "admin") {
			return
		}
	}

	h.logEvent(ctx, principal.AccountID, "", "getCredential", meta.ID, "ok")
	writeJSONNoStore(w, http.StatusOK, metaToAPI(meta))
}

// UpdateCredential handles `PATCH /api/v1/credentials/{credentialId}` (`updateCredential`).
func (h *Handler) UpdateCredential(w http.ResponseWriter, r *http.Request, credentialId string, _ gen.UpdateCredentialParams) {
	h.withIdempotency(func(rw http.ResponseWriter, req *http.Request) {
		h.updateCredential(rw, req, credentialId)
	})(w, r)
}

func (h *Handler) updateCredential(w http.ResponseWriter, r *http.Request, credentialId string) {
	ctx, span := h.startSpan(r.Context(), "credentials.update")
	defer span.End()

	principal, ctx, ok := h.requirePrincipal(w, r.WithContext(ctx), "updateCredential")
	if !ok {
		return
	}
	if !h.requireVaultAndEnforcer(w, ctx, principal, "updateCredential") {
		return
	}
	if !h.enforce(w, ctx, principal, "updateCredential", "write") {
		return
	}
	if !isValidULID(credentialId) {
		h.writeError(w, ctx, http.StatusNotFound, httpx.CodeNotFound, "credential not found")
		return
	}

	var req gen.UpdateCredentialRequest
	if !h.decodeStrictJSON(w, ctx, r, &req) {
		return
	}
	if req.ExpectedVersion < 1 {
		h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/expected_version", "expected_version must be >= 1")
		return
	}
	if req.Name == nil && req.SitePatterns == nil && req.UsernameHint == nil && req.AllowedTools == nil {
		h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "", "at least one metadata field must be provided")
		return
	}

	upd := MetadataUpdate{
		ID:              credentialId,
		ExpectedVersion: req.ExpectedVersion,
	}
	if req.Name != nil {
		name, valid := validateCredentialName(*req.Name)
		if !valid {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/name", "name must be 1 to 128 printable characters")
			return
		}
		upd.Name = &name
	}
	if req.SitePatterns != nil {
		patterns, err := validateSitePatterns(*req.SitePatterns)
		if err != nil {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/site_patterns", "site_patterns contains an invalid origin pattern")
			return
		}
		upd.SitePatterns = &patterns
	}
	if req.UsernameHint != nil {
		if len(*req.UsernameHint) > maxUsernameHintLen {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/username_hint", "username_hint exceeds maximum length")
			return
		}
		trimmed := strings.TrimSpace(*req.UsernameHint)
		upd.UsernameHint = &trimmed
	}
	if req.AllowedTools != nil {
		tools, err := validateAllowedTools(*req.AllowedTools)
		if err != nil {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/allowed_tools", "allowed_tools entries must be non-empty without surrounding whitespace")
			return
		}
		upd.AllowedTools = &tools
	}

	existing, ok := h.loadAndAuthorizeMutationTarget(w, ctx, principal, "updateCredential", credentialId)
	if !ok {
		return
	}
	if existing.RevokedAt != nil {
		h.writeError(w, ctx, http.StatusConflict, httpx.CodeConflict, "credential is revoked")
		return
	}

	if !h.recordPreMutationAudit(w, ctx, principal, "updateCredential", "credential.update", credentialId) {
		return
	}

	var updated ports.CredentialMeta
	var err error
	if h.metaUpdater != nil {
		updated, err = h.metaUpdater.UpdateMetadata(ctx, upd)
	} else {
		if upd.Name != nil && *upd.Name != existing.Name {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/name", "credential rename requires metadata updater")
			return
		}
		rotReq := ports.CredentialRotateRequest{
			ID:              credentialId,
			ExpectedVersion: upd.ExpectedVersion,
		}
		if upd.SitePatterns != nil {
			rotReq.SitePatterns = *upd.SitePatterns
		}
		if upd.AllowedTools != nil {
			rotReq.AllowedTools = *upd.AllowedTools
		}
		if upd.UsernameHint != nil {
			if *upd.UsernameHint == "" {
				empty := ""
				rotReq.UsernameHint = &empty
			} else {
				rotReq.UsernameHint = upd.UsernameHint
			}
		}
		updated, err = h.vault.Rotate(ctx, rotReq)
	}
	if err != nil {
		h.finishSpanErr(span, err)
		h.mapVaultError(w, ctx, principal, "updateCredential", credentialId, err)
		return
	}

	h.logEvent(ctx, principal.AccountID, "", "updateCredential", updated.ID, "ok")
	writeJSONNoStore(w, http.StatusOK, metaToAPI(updated))
}

// RotateCredential handles `POST /api/v1/credentials/{credentialId}/rotate` (`rotateCredential`).
func (h *Handler) RotateCredential(w http.ResponseWriter, r *http.Request, credentialId string, _ gen.RotateCredentialParams) {
	h.withIdempotency(func(rw http.ResponseWriter, req *http.Request) {
		h.rotateCredential(rw, req, credentialId)
	})(w, r)
}

func (h *Handler) rotateCredential(w http.ResponseWriter, r *http.Request, credentialId string) {
	ctx, span := h.startSpan(r.Context(), "credentials.rotate")
	defer span.End()

	principal, ctx, ok := h.requirePrincipal(w, r.WithContext(ctx), "rotateCredential")
	if !ok {
		return
	}
	if !h.requireVaultAndEnforcer(w, ctx, principal, "rotateCredential") {
		return
	}
	if !h.enforce(w, ctx, principal, "rotateCredential", "write") {
		return
	}
	if !isValidULID(credentialId) {
		h.writeError(w, ctx, http.StatusNotFound, httpx.CodeNotFound, "credential not found")
		return
	}

	var req gen.RotateCredentialRequest
	if !h.decodeStrictJSON(w, ctx, r, &req) {
		return
	}
	if req.Payload != nil {
		defer clearStringMap(*req.Payload)
	}

	if req.ExpectedVersion < 1 {
		h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/expected_version", "expected_version must be >= 1")
		return
	}

	var payload map[string]string
	rotateAction := "rewrap"
	if req.Payload != nil {
		if !validatePayloadMap(*req.Payload) {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/payload", "payload must contain at least one non-empty secret entry")
			return
		}
		payload = *req.Payload
		rotateAction = "rotate"
	}

	var patterns []string
	if req.SitePatterns != nil {
		var err error
		patterns, err = validateSitePatterns(*req.SitePatterns)
		if err != nil {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/site_patterns", "site_patterns contains an invalid origin pattern")
			return
		}
	}

	var allowedTools []string
	if req.AllowedTools != nil {
		var err error
		allowedTools, err = validateAllowedTools(*req.AllowedTools)
		if err != nil {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/allowed_tools", "allowed_tools entries must be non-empty without surrounding whitespace")
			return
		}
	}

	var usernameHint *string
	if req.UsernameHint != nil {
		if len(*req.UsernameHint) > maxUsernameHintLen {
			h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/username_hint", "username_hint exceeds maximum length")
			return
		}
		trimmed := strings.TrimSpace(*req.UsernameHint)
		if trimmed != "" {
			usernameHint = &trimmed
		}
	}

	existing, ok := h.loadAndAuthorizeMutationTarget(w, ctx, principal, "rotateCredential", credentialId)
	if !ok {
		return
	}
	if existing.RevokedAt != nil {
		h.writeError(w, ctx, http.StatusConflict, httpx.CodeConflict, "credential is revoked")
		return
	}

	if !h.recordPreMutationAudit(w, ctx, principal, "rotateCredential", "credential.rotate", credentialId) {
		return
	}

	rotReq := ports.CredentialRotateRequest{
		ID:              credentialId,
		ExpectedVersion: req.ExpectedVersion,
		UsernameHint:    usernameHint,
		Payload:         payload,
		RotatedAt:       h.now(),
	}
	if req.SitePatterns != nil {
		rotReq.SitePatterns = patterns
	}
	if req.AllowedTools != nil {
		rotReq.AllowedTools = allowedTools
	}

	rotated, err := h.vault.Rotate(ctx, rotReq)
	if err != nil {
		h.finishSpanErr(span, err)
		h.mapVaultError(w, ctx, principal, "rotateCredential", credentialId, err)
		return
	}

	h.emitCredentialRotated(ctx, principal, rotated, rotateAction)
	h.logEvent(ctx, principal.AccountID, "", "rotateCredential", rotated.ID, "ok")
	writeJSONNoStore(w, http.StatusOK, metaToAPI(rotated))
}

// PutCredentialGrants handles `PUT /api/v1/credentials/{credentialId}/grants` (`putCredentialGrants`).
func (h *Handler) PutCredentialGrants(w http.ResponseWriter, r *http.Request, credentialId string, _ gen.PutCredentialGrantsParams) {
	h.withIdempotency(func(rw http.ResponseWriter, req *http.Request) {
		h.putCredentialGrants(rw, req, credentialId)
	})(w, r)
}

func (h *Handler) putCredentialGrants(w http.ResponseWriter, r *http.Request, credentialId string) {
	ctx, span := h.startSpan(r.Context(), "credentials.put_grants")
	defer span.End()

	principal, ctx, ok := h.requirePrincipal(w, r.WithContext(ctx), "putCredentialGrants")
	if !ok {
		return
	}
	if !h.requireVaultAndEnforcer(w, ctx, principal, "putCredentialGrants") {
		return
	}
	if !h.enforce(w, ctx, principal, "putCredentialGrants", "write") {
		return
	}
	if !isValidULID(credentialId) {
		h.writeError(w, ctx, http.StatusNotFound, httpx.CodeNotFound, "credential not found")
		return
	}

	var req gen.PutCredentialGrantsRequest
	if !h.decodeStrictJSON(w, ctx, r, &req) {
		return
	}
	if req.AllowedBotIds == nil {
		h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/allowed_bot_ids", "allowed_bot_ids is required")
		return
	}
	botIDs, err := validateULIDSlice(req.AllowedBotIds)
	if err != nil {
		h.writeValidationError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "/allowed_bot_ids", "allowed_bot_ids must contain valid 26-character ULIDs")
		return
	}

	existing, ok := h.loadAndAuthorizeMutationTarget(w, ctx, principal, "putCredentialGrants", credentialId)
	if !ok {
		return
	}
	if existing.RevokedAt != nil {
		h.writeError(w, ctx, http.StatusConflict, httpx.CodeConflict, "credential is revoked")
		return
	}

	if !h.recordPreMutationAudit(w, ctx, principal, "putCredentialGrants", "credential.grants", credentialId) {
		return
	}

	if err := h.vault.SetBotGrants(ctx, credentialId, botIDs, principal.UserID); err != nil {
		h.finishSpanErr(span, err)
		h.mapVaultError(w, ctx, principal, "putCredentialGrants", credentialId, err)
		return
	}

	meta, err := h.vault.GetMeta(ctx, credentialId)
	if err != nil {
		h.finishSpanErr(span, err)
		h.mapVaultError(w, ctx, principal, "putCredentialGrants", credentialId, err)
		return
	}

	h.logEvent(ctx, principal.AccountID, "", "putCredentialGrants", meta.ID, "ok")
	writeJSONNoStore(w, http.StatusOK, metaToAPI(meta))
}

// DeleteCredential handles `DELETE /api/v1/credentials/{credentialId}` (`deleteCredential`).
func (h *Handler) DeleteCredential(w http.ResponseWriter, r *http.Request, credentialId string, _ gen.DeleteCredentialParams) {
	h.withIdempotency(func(rw http.ResponseWriter, req *http.Request) {
		h.deleteCredential(rw, req, credentialId)
	})(w, r)
}

func (h *Handler) deleteCredential(w http.ResponseWriter, r *http.Request, credentialId string) {
	ctx, span := h.startSpan(r.Context(), "credentials.delete")
	defer span.End()

	principal, ctx, ok := h.requirePrincipal(w, r.WithContext(ctx), "deleteCredential")
	if !ok {
		return
	}
	if !h.requireVaultAndEnforcer(w, ctx, principal, "deleteCredential") {
		return
	}
	if !h.enforce(w, ctx, principal, "deleteCredential", "write") {
		return
	}
	if !isValidULID(credentialId) {
		h.writeError(w, ctx, http.StatusNotFound, httpx.CodeNotFound, "credential not found")
		return
	}

	existing, ok := h.loadAndAuthorizeMutationTarget(w, ctx, principal, "deleteCredential", credentialId)
	if !ok {
		return
	}
	if existing.RevokedAt != nil {
		h.logEvent(ctx, principal.AccountID, "", "deleteCredential", credentialId, "already_revoked")
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if !h.recordPreMutationAudit(w, ctx, principal, "deleteCredential", "credential.revoke", credentialId) {
		return
	}

	revokedAt := h.now()
	if err := h.vault.Revoke(ctx, credentialId, revokedAt); err != nil {
		h.finishSpanErr(span, err)
		h.mapVaultError(w, ctx, principal, "deleteCredential", credentialId, err)
		return
	}

	h.emitCredentialRevoked(ctx, principal, existing, revokedAt)
	h.logEvent(ctx, principal.AccountID, "", "deleteCredential", credentialId, "ok")
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// --- Helpers ---

func (h *Handler) requirePrincipal(w http.ResponseWriter, r *http.Request, op string) (enforcer.Principal, context.Context, bool) {
	principal, ok := enforcer.PrincipalFromContext(r.Context())
	if !ok || strings.TrimSpace(principal.AccountID) == "" || strings.TrimSpace(principal.UserID) == "" {
		h.logEvent(r.Context(), "", "", op, "", "unauthenticated")
		h.writeError(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required")
		return enforcer.Principal{}, r.Context(), false
	}
	ctx := ports.WithAccount(r.Context(), principal.AccountID)
	ctx = vault.WithActor(ctx, principal.Subject)
	return principal, ctx, true
}

func (h *Handler) requireVaultAndEnforcer(w http.ResponseWriter, ctx context.Context, principal enforcer.Principal, op string) bool {
	if h == nil || h.vault == nil || h.enforcer == nil {
		h.logEvent(ctx, principal.AccountID, "", op, "", "service_unavailable")
		h.writeError(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "credential vault service unavailable")
		return false
	}
	return true
}

func (h *Handler) enforce(w http.ResponseWriter, ctx context.Context, principal enforcer.Principal, op, act string) bool {
	allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), "credential", act)
	if err != nil {
		h.logEvent(ctx, principal.AccountID, "", op, "", "authz_error")
		h.writeError(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization check unavailable")
		return false
	}
	if !allowed {
		if h.refusalAuditor != nil {
			_ = h.refusalAuditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
				At:        h.now(),
				AccountID: principal.AccountID,
				Actor:     principal.Subject,
				Obj:       "credential",
				Act:       act,
				Operation: op,
				Target:    "credential",
				Outcome:   "deny",
				Reason:    "casbin_denied",
				Status:    http.StatusForbidden,
			})
		}
		h.logEvent(ctx, principal.AccountID, "", op, "", "forbidden")
		h.writeError(w, ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden")
		return false
	}
	return true
}

func (h *Handler) hasAdminPermission(ctx context.Context, principal enforcer.Principal) (bool, error) {
	return h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), "credential", "admin")
}

func (h *Handler) loadAndAuthorizeMutationTarget(
	w http.ResponseWriter,
	ctx context.Context,
	principal enforcer.Principal,
	op, credentialID string,
) (ports.CredentialMeta, bool) {
	meta, err := h.vault.GetMeta(ctx, credentialID)
	if err != nil {
		h.mapVaultError(w, ctx, principal, op, credentialID, err)
		return ports.CredentialMeta{}, false
	}
	requiresAdmin := meta.Scope == ports.CredentialScopeAccount ||
		(meta.Scope == ports.CredentialScopeUser && meta.OwnerUserID != nil && *meta.OwnerUserID != principal.UserID)
	if requiresAdmin {
		if !h.enforce(w, ctx, principal, op, "admin") {
			return ports.CredentialMeta{}, false
		}
	}
	return meta, true
}

func (h *Handler) recordPreMutationAudit(
	w http.ResponseWriter,
	ctx context.Context,
	principal enforcer.Principal,
	op, action, credentialID string,
) bool {
	if h.auditSink == nil {
		h.logEvent(ctx, principal.AccountID, "", op, credentialID, "audit_unavailable")
		h.writeError(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "audit logging unavailable")
		return false
	}
	err := h.auditSink.Record(ctx, vault.AuditRecord{
		AccountID:    principal.AccountID,
		Actor:        principal.Subject,
		Action:       action,
		CredentialID: credentialID,
		Outcome:      "allow",
		Timestamp:    h.now(),
	})
	if err != nil {
		h.logEvent(ctx, principal.AccountID, "", op, credentialID, "audit_failed")
		h.writeError(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "audit logging unavailable")
		return false
	}
	return true
}

func (h *Handler) emitCredentialRotated(ctx context.Context, principal enforcer.Principal, meta ports.CredentialMeta, action string) {
	if h.events == nil {
		return
	}
	ev := &gen.CredentialRotatedEvent{
		CredentialID: meta.ID,
		Name:         meta.Name,
		Kind:         string(meta.Kind),
		Action:       action,
		Version:      meta.Version,
		KeyVersion:   meta.KeyVersion,
		Actor:        principal.Subject,
	}
	if len(meta.SitePatterns) > 0 {
		ev.TargetOrigin = meta.SitePatterns[0]
	}
	if meta.RotatedAt != nil {
		ev.RotatedAt = meta.RotatedAt.UTC().Format(time.RFC3339)
	}
	env := gen.EventEnvelope{
		Type:      ev.Type(),
		AccountID: principal.AccountID,
		DeviceID:  DefaultDeviceID,
		At:        h.now(),
	}
	if err := h.events.PublishEvent(ctx, env, ev); err != nil {
		h.logEvent(ctx, principal.AccountID, "", "rotateCredential", meta.ID, "event_publish_error")
	}
}

func (h *Handler) emitCredentialRevoked(ctx context.Context, principal enforcer.Principal, meta ports.CredentialMeta, revokedAt time.Time) {
	if h.events == nil {
		return
	}
	ev := &gen.CredentialRevokedEvent{
		CredentialID: meta.ID,
		Name:         meta.Name,
		Kind:         string(meta.Kind),
		Action:       "revoke",
		Actor:        principal.Subject,
		RevokedAt:    revokedAt.UTC().Format(time.RFC3339),
	}
	if len(meta.SitePatterns) > 0 {
		ev.TargetOrigin = meta.SitePatterns[0]
	}
	env := gen.EventEnvelope{
		Type:      ev.Type(),
		AccountID: principal.AccountID,
		DeviceID:  DefaultDeviceID,
		At:        revokedAt.UTC(),
	}
	if err := h.events.PublishEvent(ctx, env, ev); err != nil {
		h.logEvent(ctx, principal.AccountID, "", "deleteCredential", meta.ID, "event_publish_error")
	}
}

func (h *Handler) decodeStrictJSON(w http.ResponseWriter, ctx context.Context, r *http.Request, dst any) bool {
	if r.Body == nil {
		h.writeError(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "request body is required")
		return false
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			h.writeError(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, "request payload exceeds maximum size")
			return false
		}
		h.writeError(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "unable to read request body")
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		h.writeError(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "request body is required")
		return false
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	// Never echo decoder error text to HTTP responses: malformed bodies may contain secret payloads.
	if err := dec.Decode(dst); err != nil {
		h.writeError(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "request body must be valid JSON matching the schema")
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		h.writeError(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "request body must contain a single JSON object")
		return false
	}
	return true
}

func (h *Handler) mapVaultError(w http.ResponseWriter, ctx context.Context, principal enforcer.Principal, op, credID string, err error) {
	switch {
	case errors.Is(err, ports.ErrNotFound):
		h.logEvent(ctx, principal.AccountID, "", op, credID, "not_found")
		h.writeError(w, ctx, http.StatusNotFound, httpx.CodeNotFound, "credential not found")
	case errors.Is(err, ports.ErrCredentialRevoked):
		h.logEvent(ctx, principal.AccountID, "", op, credID, "revoked")
		h.writeError(w, ctx, http.StatusConflict, httpx.CodeConflict, "credential is revoked")
	case errors.Is(err, ports.ErrConflict):
		h.logEvent(ctx, principal.AccountID, "", op, credID, "conflict")
		h.writeError(w, ctx, http.StatusConflict, httpx.CodeConflict, "credential conflict or stale version")
	case errors.Is(err, ports.ErrInvalidInput):
		h.logEvent(ctx, principal.AccountID, "", op, credID, "validation_failed")
		h.writeError(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "invalid credential input")
	case errors.Is(err, enforcer.ErrUnauthenticated), errors.Is(err, ports.ErrMissingAccount):
		h.logEvent(ctx, principal.AccountID, "", op, credID, "unauthenticated")
		h.writeError(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required")
	case errors.Is(err, ports.ErrCredentialGrantDenied), errors.Is(err, ports.ErrOriginNotAllowed):
		h.logEvent(ctx, principal.AccountID, "", op, credID, "forbidden")
		h.writeError(w, ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden")
	case errors.Is(err, audit.ErrAuditUnavailable), errors.Is(err, vault.ErrAuditFailed):
		h.logEvent(ctx, principal.AccountID, "", op, credID, "audit_unavailable")
		h.writeError(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "audit logging unavailable")
	default:
		h.logEvent(ctx, principal.AccountID, "", op, credID, "internal_error")
		h.writeError(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, "internal credential vault error")
	}
}

func (h *Handler) writeValidationError(w http.ResponseWriter, ctx context.Context, status int, code, pointer, detail string) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.ErrorContext(w, ctx, status, code, httpx.Problem{
		Status:  status,
		Code:    code,
		Detail:  detail,
		Pointer: pointer,
	})
}

func (h *Handler) writeError(w http.ResponseWriter, ctx context.Context, status int, code, detail string) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.ErrorContext(w, ctx, status, code, httpx.Problem{
		Status: status,
		Code:   code,
		Detail: detail,
	})
}

func writeJSONNoStore(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, status, payload)
}

func (h *Handler) now() time.Time {
	if h == nil || h.clock == nil {
		return time.Now().UTC()
	}
	return h.clock.Now().UTC()
}

func (h *Handler) startSpan(ctx context.Context, name string) (context.Context, trace.Span) {
	if h == nil || h.tracer == nil {
		return ctx, trace.SpanFromContext(ctx)
	}
	return h.tracer.Start(ctx, name)
}

func (h *Handler) finishSpanErr(span trace.Span, err error) {
	if span == nil || err == nil {
		return
	}
	span.SetStatus(codes.Error, "credential_operation_failed")
}

func (h *Handler) logEvent(ctx context.Context, accountID, botID, op, credID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("service", ServiceName),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("operation", op),
		slog.String("credential_id", credID),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

// metaToAPI projects ports.CredentialMeta onto the generated metadata-only
// gen.Credential response schema. Secret material is statically absent.
func metaToAPI(m ports.CredentialMeta) gen.Credential {
	sitePatterns := make([]string, len(m.SitePatterns))
	copy(sitePatterns, m.SitePatterns)

	allowedTools := make([]string, len(m.AllowedTools))
	copy(allowedTools, m.AllowedTools)

	allowedBotIDs := make([]string, len(m.AllowedBotIDs))
	copy(allowedBotIDs, m.AllowedBotIDs)

	out := gen.Credential{
		Id:            m.ID,
		Scope:         gen.CredentialScope(m.Scope),
		Name:          m.Name,
		Kind:          gen.CredentialKind(m.Kind),
		SitePatterns:  sitePatterns,
		KeyVersion:    m.KeyVersion,
		AllowedTools:  allowedTools,
		AllowedBotIds: allowedBotIDs,
		CreatedBy:     m.CreatedBy,
		Version:       m.Version,
		CreatedAt:     m.CreatedAt.UTC(),
	}
	if m.OwnerUserID != nil && *m.OwnerUserID != "" {
		v := *m.OwnerUserID
		out.OwnerUserId = &v
	}
	if m.UsernameHint != nil && *m.UsernameHint != "" {
		v := *m.UsernameHint
		out.UsernameHint = &v
	}
	if m.RotatedAt != nil {
		t := m.RotatedAt.UTC()
		out.RotatedAt = &t
	}
	if m.LastUsedAt != nil {
		t := m.LastUsedAt.UTC()
		out.LastUsedAt = &t
	}
	if m.RevokedAt != nil {
		t := m.RevokedAt.UTC()
		out.RevokedAt = &t
	}
	return out
}

func isValidULID(s string) bool {
	return ulidPattern.MatchString(s)
}

func validateCredentialName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" || len(name) > maxCredentialNameLen {
		return "", false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return name, true
}

func validatePayloadMap(m map[string]string) bool {
	if len(m) == 0 {
		return false
	}
	hasValue := false
	for k, v := range m {
		if strings.TrimSpace(k) == "" {
			return false
		}
		if v != "" {
			hasValue = true
		}
	}
	return hasValue
}

func validateSitePatterns(in []string) ([]string, error) {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		if err := vault.ValidateSitePattern(raw); err != nil {
			return nil, err
		}
		if _, dup := seen[raw]; !dup {
			seen[raw] = struct{}{}
			out = append(out, raw)
		}
	}
	return out, nil
}

func validateAllowedTools(in []string) ([]string, error) {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		t := strings.TrimSpace(raw)
		if t == "" || t != raw {
			return nil, ports.ErrInvalidInput
		}
		if _, dup := seen[t]; !dup {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	return out, nil
}

func validateULIDSlice(in []string) ([]string, error) {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, id := range in {
		if !isValidULID(id) {
			return nil, ports.ErrInvalidInput
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out, nil
}

func clearStringMap(m map[string]string) {
	for k := range m {
		m[k] = ""
		delete(m, k)
	}
}

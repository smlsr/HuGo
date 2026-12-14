package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for CAP-VAULT-CORE.
	LogEvent = "cap.cap_vault_core"

	// ServiceName is the canonical component identifier for vault logs.
	ServiceName = "vault"

	// CloudRepoKeyCredentialVault is the Repos registry key used by WireCloud.
	CloudRepoKeyCredentialVault = "credential_vault"

	// CloudRepoKeySecretScrubber is the Repos registry key used by WireCloud.
	CloudRepoKeySecretScrubber = "secret_scrubber"

	// CloudRepoKeyAuditSink is the Repos registry key consulted by WireCloud for
	// a pre-dispatch AuditSink. WireCloud also accepts a policy *audit.Recorder
	// under "policy.audit_recorder" or an audit.Chain under "approvals.audit_chain".
	CloudRepoKeyAuditSink = "vault.audit_sink"
)

var (
	// ErrOriginMismatch indicates the active target origin or redirect chain
	// does not strictly match the credential's site_patterns (AC-2). Wraps
	// ports.ErrOriginNotAllowed so callers checking either sentinel succeed.
	ErrOriginMismatch = fmt.Errorf("%w: origin mismatch", ports.ErrOriginNotAllowed)

	// ErrNotAuthorized indicates the requesting bot does not hold an active
	// credential_grants row for the credential (AC-2). Wraps
	// ports.ErrCredentialGrantDenied so callers checking either sentinel succeed.
	ErrNotAuthorized = fmt.Errorf("%w: not authorized", ports.ErrCredentialGrantDenied)

	// ErrToolNotAllowed indicates req.Tool is not listed in the credential's
	// allowed_tools allowlist.
	ErrToolNotAllowed = fmt.Errorf("%w: tool not allowed for credential", ports.ErrInvalidInput)

	// ErrPolicyDenied indicates ports.Policy.Decide did not return allow for
	// credential resolution.
	ErrPolicyDenied = errors.New("vault: policy denied credential resolution")

	// ErrAuditFailed indicates pre-dispatch audit persistence failed (fail closed).
	// Wraps audit.ErrAuditUnavailable.
	ErrAuditFailed = fmt.Errorf("%w: vault audit write failed", audit.ErrAuditUnavailable)
)

// Repository is the persistence contract required by Service.
// *capabilities.CredentialRepo satisfies this interface directly.
type Repository interface {
	Create(ctx context.Context, c capabilities.Credential) (capabilities.Credential, error)
	Rotate(ctx context.Context, id string, expectedVersion int64, ciphertext, dekWrapped []byte, keyVersion string) (capabilities.Credential, error)
	Revoke(ctx context.Context, id string, revokedAt time.Time) error
	TouchLastUsed(ctx context.Context, id string, usedAt time.Time) error
	SetBotGrants(ctx context.Context, credentialID string, botIDs []string, grantedBy string) error
	ListGrants(ctx context.Context, credentialID string) ([]ports.CredentialGrant, error)
	GetMeta(ctx context.Context, id string) (ports.CredentialMeta, error)
	ListMeta(ctx context.Context, opts ports.ListOpts) (ports.Page[ports.CredentialMeta], error)
	GetRecordForBot(ctx context.Context, credentialID, botID string) (ports.CredentialRecord, error)
	Get(ctx context.Context, id string) (capabilities.Credential, error)
	Put(ctx context.Context, v capabilities.Credential) error
}

// Compile-time check that *capabilities.CredentialRepo satisfies Repository.
var _ Repository = (*capabilities.CredentialRepo)(nil)

// AuditRecord captures a secret-free audit entry for credential lifecycle and
// resolution attempts (both allow and deny).
type AuditRecord struct {
	AccountID    string
	BotID        string
	RunID        string
	Actor        string
	Action       string
	CredentialID string
	Tool         string
	Origin       string
	Outcome      string
	Reason       string
	Timestamp    time.Time
}

// AuditSink persists pre-dispatch vault audit rows. Any non-nil error causes
// ResolveForAction to fail closed without returning plaintext credentials.
type AuditSink interface {
	Record(ctx context.Context, rec AuditRecord) error
}

// MemoryAuditSink is a concurrency-safe in-memory AuditSink for unit tests and
// local daemon harnesses.
type MemoryAuditSink struct {
	mu      sync.Mutex
	records []AuditRecord
	failErr error
}

// NewMemoryAuditSink constructs an empty MemoryAuditSink.
func NewMemoryAuditSink() *MemoryAuditSink {
	return &MemoryAuditSink{}
}

// SetError injects a failure returned by subsequent Record calls (fail-closed testing).
func (m *MemoryAuditSink) SetError(err error) {
	m.mu.Lock()
	m.failErr = err
	m.mu.Unlock()
}

// Record appends rec to the in-memory log unless an error is injected.
func (m *MemoryAuditSink) Record(_ context.Context, rec AuditRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failErr != nil {
		return m.failErr
	}
	m.records = append(m.records, rec)
	return nil
}

// Records returns a copy of all recorded audit entries.
func (m *MemoryAuditSink) Records() []AuditRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AuditRecord, len(m.records))
	copy(out, m.records)
	return out
}

// PolicyAuditSink adapts internal/policy/audit.Recorder to AuditSink so every
// vault action and refusal appends to the tenant's tamper-evident hash chain.
type PolicyAuditSink struct {
	recorder *audit.Recorder
}

// NewPolicyAuditSink wraps rec as an AuditSink.
func NewPolicyAuditSink(rec *audit.Recorder) *PolicyAuditSink {
	return &PolicyAuditSink{recorder: rec}
}

// Record writes a redacted, hash-chained audit row through internal/policy/audit.
func (p *PolicyAuditSink) Record(ctx context.Context, rec AuditRecord) error {
	if p == nil || p.recorder == nil {
		return ErrAuditFailed
	}
	target := rec.CredentialID
	if rec.Origin != "" {
		if target != "" {
			target = target + " " + rec.Origin
		} else {
			target = rec.Origin
		}
	}
	actor := rec.Actor
	if actor == "" {
		if rec.BotID != "" {
			actor = "bot:" + rec.BotID
		} else {
			actor = "vault"
		}
	}
	tool := rec.Action
	if rec.Tool != "" {
		tool = rec.Action + ":" + rec.Tool
	}
	_, err := p.recorder.Record(ctx, audit.Entry{
		AccountID: rec.AccountID,
		BotID:     rec.BotID,
		RunID:     rec.RunID,
		Actor:     actor,
		Tool:      tool,
		Kind:      ports.ActionKindCredentialChange,
		Target:    target,
		Outcome:   rec.Outcome,
		At:        rec.Timestamp,
	})
	return err
}

// contextKey carries optional run/policy metadata into ResolveForAction without
// altering the canonical ports.CredentialVault method signature.
type contextKey int

const (
	ctxKeyRunID contextKey = iota + 1
	ctxKeyActor
	ctxKeyPolicyContext
)

// PolicyContext supplies optional run-level attributes for ports.Policy.Decide
// when a Policy engine is configured on Service.
type PolicyContext struct {
	ConversationID string
	RunID          string
	Origin         string
	Mode           ports.PolicyMode
	Tainted        bool
	Kind           ports.ActionKind
}

// WithRunID attaches a run_id to ctx for structured vault logs and audit rows.
func WithRunID(ctx context.Context, runID string) context.Context {
	return context.WithValue(ctx, ctxKeyRunID, strings.TrimSpace(runID))
}

// WithActor attaches an actor identifier (e.g. "user:<id>") to ctx for audit rows.
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, ctxKeyActor, strings.TrimSpace(actor))
}

// WithPolicyContext attaches run policy metadata to ctx for Policy.Decide evaluation.
func WithPolicyContext(ctx context.Context, pc PolicyContext) context.Context {
	return context.WithValue(ctx, ctxKeyPolicyContext, pc)
}

func runIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(ctxKeyRunID).(string); ok && v != "" {
		return v
	}
	if pc, ok := ctx.Value(ctxKeyPolicyContext).(PolicyContext); ok && pc.RunID != "" {
		return pc.RunID
	}
	return ""
}

func actorFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(ctxKeyActor).(string); ok {
		return v
	}
	return ""
}

func policyContextFromContext(ctx context.Context) (PolicyContext, bool) {
	if ctx == nil {
		return PolicyContext{}, false
	}
	pc, ok := ctx.Value(ctxKeyPolicyContext).(PolicyContext)
	return pc, ok
}

// ServiceOption configures Service construction.
type ServiceOption func(*Service)

// WithTx supplies a ports.Tx implementation (e.g. *capabilities.Store) so
// metadata-updating Rotate operations execute atomically inside one transaction.
func WithTx(tx ports.Tx) ServiceOption {
	return func(s *Service) { s.tx = tx }
}

// WithScrubber attaches a live ports.SecretScrubber that receives every
// resolved secret immediately before ResolveForAction returns.
func WithScrubber(sc ports.SecretScrubber) ServiceOption {
	return func(s *Service) { s.scrubber = sc }
}

// WithAuditSink attaches a pre-dispatch AuditSink. Every ResolveForAction,
// EscrowDEKForCompanion, and credential mutation fails closed with
// ErrAuditFailed when no AuditSink is configured or when recording fails.
func WithAuditSink(sink AuditSink) ServiceOption {
	return func(s *Service) { s.audit = sink }
}

// WithPolicy attaches a ports.Policy engine enforced before decrypting or
// escrowing any credential. ResolveForAction and EscrowDEKForCompanion fail
// closed with ErrPolicyDenied when no Policy is configured.
func WithPolicy(p ports.Policy) ServiceOption {
	return func(s *Service) { s.policy = p }
}

// WithClock overrides the Service clock (defaults to ports.RealClock{}).
func WithClock(clock ports.Clock) ServiceOption {
	return func(s *Service) {
		if clock != nil {
			s.clock = clock
		}
	}
}

// WithLogger attaches a structured logger for `cap.cap_vault_core` events.
func WithLogger(logger *slog.Logger) ServiceOption {
	return func(s *Service) { s.logger = logger }
}

// WithTracer attaches an OpenTelemetry tracer for vault operations.
func WithTracer(tracer trace.Tracer) ServiceOption {
	return func(s *Service) { s.tracer = tracer }
}

// Service implements ports.CredentialVault with tenant isolation, per-record
// AES-256-GCM envelope encryption, strict site_patterns origin binding,
// allowed_tools + credential_grants enforcement, pre-dispatch audit logging,
// optional policy.Decide enforcement, and live SecretScrubber registration.
type Service struct {
	repo     Repository
	cipher   *EnvelopeCipher
	tx       ports.Tx
	scrubber ports.SecretScrubber
	audit    AuditSink
	policy   ports.Policy
	clock    ports.Clock
	logger   *slog.Logger
	tracer   trace.Tracer
}

var _ ports.CredentialVault = (*Service)(nil)

// NewService constructs a CredentialVault Service backed by repo and cipher.
func NewService(repo Repository, cipher *EnvelopeCipher, opts ...ServiceOption) (*Service, error) {
	if repo == nil {
		return nil, fmt.Errorf("%w: credential repository is required", ports.ErrInvalidInput)
	}
	if cipher == nil {
		return nil, fmt.Errorf("%w: envelope cipher is required", ports.ErrInvalidInput)
	}
	s := &Service{
		repo:   repo,
		cipher: cipher,
		clock:  ports.RealClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// Scrubber returns the configured ports.SecretScrubber (may be nil).
func (s *Service) Scrubber() ports.SecretScrubber {
	if s == nil {
		return nil
	}
	return s.scrubber
}

// ListMeta returns safe credential metadata pages for the caller's tenant.
// Never returns ciphertext, wrapped DEK, or plaintext secret material.
func (s *Service) ListMeta(ctx context.Context, opts ports.ListOpts) (ports.Page[ports.CredentialMeta], error) {
	ctx, span := s.startSpan(ctx, "vault.list_meta")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		s.finishSpan(span, err)
		return ports.Page[ports.CredentialMeta]{}, err
	}
	page, err := s.repo.ListMeta(ctx, opts)
	if err != nil {
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "list_error")
		s.finishSpan(span, err)
		return ports.Page[ports.CredentialMeta]{}, err
	}
	s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "ok")
	return page, nil
}

// GetMeta returns safe credential metadata for a single credential inside the
// caller's tenant. Cross-tenant IDs return ports.ErrNotFound.
func (s *Service) GetMeta(ctx context.Context, id string) (ports.CredentialMeta, error) {
	ctx, span := s.startSpan(ctx, "vault.get_meta")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}
	meta, err := s.repo.GetMeta(ctx, id)
	if err != nil {
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "get_error")
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}
	s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "ok")
	return meta, nil
}

// Create envelope-encrypts req.Payload with a fresh per-record AES-256-GCM DEK
// bound to `(account_id, credential_id)` AAD and persists only ciphertext and
// wrapped DEK. Returns safe CredentialMeta without secret material.
func (s *Service) Create(ctx context.Context, req ports.CredentialCreateRequest) (ports.CredentialMeta, error) {
	ctx, span := s.startSpan(ctx, "vault.create")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}
	if s.audit == nil {
		auditErr := fmt.Errorf("%w: audit sink is not configured", ErrAuditFailed)
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "audit_unavailable")
		s.finishSpan(span, auditErr)
		return ports.CredentialMeta{}, auditErr
	}
	if !req.Scope.Valid() {
		err = fmt.Errorf("%w: invalid credential scope %q", ports.ErrInvalidInput, req.Scope)
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}
	if !req.Kind.Valid() {
		err = fmt.Errorf("%w: invalid credential kind %q", ports.ErrInvalidInput, req.Kind)
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		err = fmt.Errorf("%w: credential name is required", ports.ErrInvalidInput)
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}

	patterns, err := validateAndNormalizePatterns(req.SitePatterns)
	if err != nil {
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}
	tools, err := normalizeAllowedTools(req.AllowedTools)
	if err != nil {
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}

	credID := strings.TrimSpace(req.ID)
	if credID == "" {
		credID = capabilities.NewULID()
	}

	var ciphertext, dekWrapped []byte
	var keyVersion string
	switch {
	case len(req.Payload) > 0:
		sealed, sealErr := s.cipher.Seal(ctx, accountID, credID, req.Payload)
		if sealErr != nil {
			s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "seal_error")
			s.finishSpan(span, sealErr)
			return ports.CredentialMeta{}, sealErr
		}
		ciphertext = sealed.Ciphertext
		dekWrapped = sealed.DEKWrapped
		keyVersion = sealed.KeyVersion
	case len(req.Ciphertext) > 0 && len(req.DEKWrapped) > 0 && strings.TrimSpace(req.KeyVersion) != "":
		ciphertext = append([]byte(nil), req.Ciphertext...)
		dekWrapped = append([]byte(nil), req.DEKWrapped...)
		keyVersion = strings.TrimSpace(req.KeyVersion)
	default:
		err = fmt.Errorf("%w: payload or pre-encrypted envelope material is required", ports.ErrInvalidInput)
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}

	patternsJSON, err := json.Marshal(patterns)
	if err != nil {
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}
	toolsJSON, err := json.Marshal(tools)
	if err != nil {
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}

	now := s.now()
	createdAt := req.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}

	row := capabilities.Credential{
		ID:           credID,
		AccountID:    accountID,
		Scope:        string(req.Scope),
		OwnerUserID:  req.OwnerUserID,
		Name:         name,
		Kind:         string(req.Kind),
		SitePatterns: capabilities.JSONRaw(patternsJSON),
		UsernameHint: req.UsernameHint,
		Ciphertext:   ciphertext,
		DEKWrapped:   dekWrapped,
		KeyVersion:   keyVersion,
		AllowedTools: capabilities.JSONRaw(toolsJSON),
		CreatedBy:    req.CreatedBy,
		Version:      1,
		CreatedAt:    createdAt,
	}

	created, err := s.repo.Create(ctx, row)
	if err != nil {
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "create_error")
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}

	if auditErr := s.recordAudit(ctx, AuditRecord{
		AccountID:    accountID,
		RunID:        runIDFromContext(ctx),
		Actor:        firstNonEmpty(actorFromContext(ctx), req.CreatedBy),
		Action:       "vault.create",
		CredentialID: created.ID,
		Outcome:      "ok",
		Timestamp:    now,
	}); auditErr != nil {
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "audit_error")
		s.finishSpan(span, auditErr)
		return ports.CredentialMeta{}, auditErr
	}

	meta, err := s.repo.GetMeta(ctx, created.ID)
	if err != nil {
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}
	s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "ok")
	return meta, nil
}

// Rotate updates a credential's encrypted material and/or metadata under
// optimistic version CAS.
//   - If req.Payload is non-empty, seals a brand-new DEK + ciphertext under the
//     active primary key version.
//   - If req.Ciphertext and req.DEKWrapped are supplied, stores them directly.
//   - If both Payload and Ciphertext are empty, performs a zero-downtime KEK
//     rotation by re-wrapping the existing DEK under the active primary key
//     version without re-encrypting the payload ciphertext.
func (s *Service) Rotate(ctx context.Context, req ports.CredentialRotateRequest) (ports.CredentialMeta, error) {
	ctx, span := s.startSpan(ctx, "vault.rotate")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}
	if s.audit == nil {
		auditErr := fmt.Errorf("%w: audit sink is not configured", ErrAuditFailed)
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "audit_unavailable")
		s.finishSpan(span, auditErr)
		return ports.CredentialMeta{}, auditErr
	}
	if strings.TrimSpace(req.ID) == "" || req.ExpectedVersion <= 0 {
		err = fmt.Errorf("%w: id and positive expected_version are required", ports.ErrInvalidInput)
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}

	var normalizedPatterns []string
	hasPatternUpdate := req.SitePatterns != nil
	if hasPatternUpdate {
		normalizedPatterns, err = validateAndNormalizePatterns(req.SitePatterns)
		if err != nil {
			s.finishSpan(span, err)
			return ports.CredentialMeta{}, err
		}
	}
	var normalizedTools []string
	hasToolUpdate := req.AllowedTools != nil
	if hasToolUpdate {
		normalizedTools, err = normalizeAllowedTools(req.AllowedTools)
		if err != nil {
			s.finishSpan(span, err)
			return ports.CredentialMeta{}, err
		}
	}
	hasMetaUpdate := hasPatternUpdate || hasToolUpdate || req.UsernameHint != nil

	var ciphertext, dekWrapped []byte
	var keyVersion string
	switch {
	case len(req.Payload) > 0:
		sealed, sealErr := s.cipher.Seal(ctx, accountID, req.ID, req.Payload)
		if sealErr != nil {
			s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "rotate_seal_error")
			s.finishSpan(span, sealErr)
			return ports.CredentialMeta{}, sealErr
		}
		ciphertext = sealed.Ciphertext
		dekWrapped = sealed.DEKWrapped
		keyVersion = sealed.KeyVersion
	case len(req.Ciphertext) > 0 && len(req.DEKWrapped) > 0 && strings.TrimSpace(req.KeyVersion) != "":
		ciphertext = append([]byte(nil), req.Ciphertext...)
		dekWrapped = append([]byte(nil), req.DEKWrapped...)
		keyVersion = strings.TrimSpace(req.KeyVersion)
	case len(req.Ciphertext) == 0 && len(req.DEKWrapped) == 0:
		// Zero-downtime DEK rewrap under the active primary KEK version.
		existing, getErr := s.repo.Get(ctx, req.ID)
		if getErr != nil {
			s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "rotate_get_error")
			s.finishSpan(span, getErr)
			return ports.CredentialMeta{}, getErr
		}
		if existing.RevokedAt != nil {
			s.finishSpan(span, ports.ErrCredentialRevoked)
			return ports.CredentialMeta{}, ports.ErrCredentialRevoked
		}
		if existing.Version != req.ExpectedVersion {
			s.finishSpan(span, ports.ErrConflict)
			return ports.CredentialMeta{}, ports.ErrConflict
		}
		newWrapped, newVer, rewrapErr := s.cipher.RewrapDEK(ctx, accountID, req.ID, existing.KeyVersion, existing.DEKWrapped)
		if rewrapErr != nil {
			s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "rewrap_error")
			s.finishSpan(span, rewrapErr)
			return ports.CredentialMeta{}, rewrapErr
		}
		ciphertext = existing.Ciphertext
		dekWrapped = newWrapped
		keyVersion = newVer
	default:
		err = fmt.Errorf("%w: incomplete pre-encrypted rotate request", ports.ErrInvalidInput)
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}

	applyRotate := func(opCtx context.Context) error {
		rotated, rotErr := s.repo.Rotate(opCtx, req.ID, req.ExpectedVersion, ciphertext, dekWrapped, keyVersion)
		if rotErr != nil {
			return rotErr
		}
		if !hasMetaUpdate {
			return nil
		}
		if hasPatternUpdate {
			b, mErr := json.Marshal(normalizedPatterns)
			if mErr != nil {
				return mErr
			}
			rotated.SitePatterns = capabilities.JSONRaw(b)
		}
		if hasToolUpdate {
			b, mErr := json.Marshal(normalizedTools)
			if mErr != nil {
				return mErr
			}
			rotated.AllowedTools = capabilities.JSONRaw(b)
		}
		if req.UsernameHint != nil {
			rotated.UsernameHint = req.UsernameHint
		}
		return s.repo.Put(opCtx, rotated)
	}

	if hasMetaUpdate && s.tx != nil {
		err = s.tx.InTx(ctx, applyRotate)
	} else {
		err = applyRotate(ctx)
	}
	if err != nil {
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "rotate_error")
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}

	if auditErr := s.recordAudit(ctx, AuditRecord{
		AccountID:    accountID,
		RunID:        runIDFromContext(ctx),
		Actor:        actorFromContext(ctx),
		Action:       "vault.rotate",
		CredentialID: req.ID,
		Outcome:      "ok",
		Timestamp:    s.now(),
	}); auditErr != nil {
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "audit_error")
		s.finishSpan(span, auditErr)
		return ports.CredentialMeta{}, auditErr
	}

	meta, err := s.repo.GetMeta(ctx, req.ID)
	if err != nil {
		s.finishSpan(span, err)
		return ports.CredentialMeta{}, err
	}
	s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "ok")
	return meta, nil
}

// Rewrap performs a zero-downtime KEK rotation for one credential row by
// re-wrapping its existing DEK under the active primary KEK version.
func (s *Service) Rewrap(ctx context.Context, id string, expectedVersion int64) (ports.CredentialMeta, error) {
	return s.Rotate(ctx, ports.CredentialRotateRequest{
		ID:              id,
		ExpectedVersion: expectedVersion,
	})
}

// Revoke marks a credential revoked in the caller's tenant so subsequent
// ResolveForAction calls fail closed with ports.ErrCredentialRevoked.
func (s *Service) Revoke(ctx context.Context, id string, revokedAt time.Time) error {
	ctx, span := s.startSpan(ctx, "vault.revoke")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		s.finishSpan(span, err)
		return err
	}
	if s.audit == nil {
		auditErr := fmt.Errorf("%w: audit sink is not configured", ErrAuditFailed)
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "audit_unavailable")
		s.finishSpan(span, auditErr)
		return auditErr
	}
	if revokedAt.IsZero() {
		revokedAt = s.now()
	}
	if err := s.repo.Revoke(ctx, id, revokedAt); err != nil {
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "revoke_error")
		s.finishSpan(span, err)
		return err
	}
	if auditErr := s.recordAudit(ctx, AuditRecord{
		AccountID:    accountID,
		RunID:        runIDFromContext(ctx),
		Actor:        actorFromContext(ctx),
		Action:       "vault.revoke",
		CredentialID: id,
		Outcome:      "ok",
		Timestamp:    s.now(),
	}); auditErr != nil {
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "audit_error")
		s.finishSpan(span, auditErr)
		return auditErr
	}
	s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "ok")
	return nil
}

// SetBotGrants atomically replaces the per-bot credential_grants for a
// credential inside the caller's tenant.
func (s *Service) SetBotGrants(ctx context.Context, credentialID string, botIDs []string, grantedBy string) error {
	ctx, span := s.startSpan(ctx, "vault.set_bot_grants")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		s.finishSpan(span, err)
		return err
	}
	if s.audit == nil {
		auditErr := fmt.Errorf("%w: audit sink is not configured", ErrAuditFailed)
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "audit_unavailable")
		s.finishSpan(span, auditErr)
		return auditErr
	}
	if err := s.repo.SetBotGrants(ctx, credentialID, botIDs, grantedBy); err != nil {
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "grant_error")
		s.finishSpan(span, err)
		return err
	}
	if auditErr := s.recordAudit(ctx, AuditRecord{
		AccountID:    accountID,
		RunID:        runIDFromContext(ctx),
		Actor:        firstNonEmpty(actorFromContext(ctx), grantedBy),
		Action:       "vault.set_bot_grants",
		CredentialID: credentialID,
		Outcome:      "ok",
		Timestamp:    s.now(),
	}); auditErr != nil {
		s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "audit_error")
		s.finishSpan(span, auditErr)
		return auditErr
	}
	s.logEvent(ctx, accountID, "", runIDFromContext(ctx), "ok")
	return nil
}

// ResolveForAction enforces tenant isolation, explicit credential_grants,
// allowed_tools, strict site_patterns origin matching, optional policy.Decide,
// and audit-first recording before decrypting a credential and registering
// every secret value in the live SecretScrubber.
func (s *Service) ResolveForAction(ctx context.Context, req ports.ResolveCredentialRequest) (ports.ResolvedCredential, error) {
	return s.resolve(ctx, req, nil)
}

// ResolveForRedirectChain performs ResolveForAction while also verifying that
// every hop in redirectChain shares the exact same effective origin (no
// cross-origin redirect or HTTPS -> HTTP downgrade) and satisfies site_patterns.
func (s *Service) ResolveForRedirectChain(ctx context.Context, req ports.ResolveCredentialRequest, redirectChain []string) (ports.ResolvedCredential, error) {
	return s.resolve(ctx, req, redirectChain)
}

func (s *Service) resolve(ctx context.Context, req ports.ResolveCredentialRequest, redirectChain []string) (ports.ResolvedCredential, error) {
	ctx, span := s.startSpan(ctx, "vault.resolve_for_action")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		s.finishSpan(span, err)
		return ports.ResolvedCredential{}, err
	}
	runID := runIDFromContext(ctx)
	safeOrigin := SanitizeOriginForAudit(req.Origin)
	if safeOrigin == "" && len(redirectChain) > 0 {
		safeOrigin = SanitizeOriginForAudit(redirectChain[len(redirectChain)-1])
	}

	failWithAudit := func(credID, outcome, reason string, retErr error) (ports.ResolvedCredential, error) {
		auditErr := s.recordAudit(ctx, AuditRecord{
			AccountID:    accountID,
			BotID:        req.BotID,
			RunID:        runID,
			Actor:        firstNonEmpty(actorFromContext(ctx), "bot:"+req.BotID),
			Action:       "vault.resolve",
			CredentialID: credID,
			Tool:         req.Tool,
			Origin:       safeOrigin,
			Outcome:      outcome,
			Reason:       reason,
			Timestamp:    s.now(),
		})
		s.logEvent(ctx, accountID, req.BotID, runID, outcome)
		if auditErr != nil {
			s.finishSpan(span, auditErr)
			return ports.ResolvedCredential{}, errors.Join(retErr, auditErr)
		}
		s.finishSpan(span, retErr)
		return ports.ResolvedCredential{}, retErr
	}

	if strings.TrimSpace(req.BotID) == "" {
		return failWithAudit(req.CredentialID, "deny_not_authorized", "missing bot_id", ErrNotAuthorized)
	}

	credID, resolveIDErr := s.resolveCredentialID(ctx, req.CredentialID, req.CredentialName)
	if resolveIDErr != nil {
		switch {
		case errors.Is(resolveIDErr, ports.ErrCredentialRevoked):
			return failWithAudit(req.CredentialID, "deny_revoked", "credential revoked", ports.ErrCredentialRevoked)
		case errors.Is(resolveIDErr, ports.ErrNotFound):
			return failWithAudit(req.CredentialID, "deny_not_found", "credential not found in tenant", ports.ErrNotFound)
		default:
			return failWithAudit(req.CredentialID, "deny_invalid_input", "invalid credential identifier", resolveIDErr)
		}
	}

	rec, err := s.repo.GetRecordForBot(ctx, credID, req.BotID)
	if err != nil {
		switch {
		case errors.Is(err, ports.ErrCredentialGrantDenied):
			return failWithAudit(credID, "deny_not_authorized", "bot lacks credential grant", ErrNotAuthorized)
		case errors.Is(err, ports.ErrCredentialRevoked):
			return failWithAudit(credID, "deny_revoked", "credential revoked", ports.ErrCredentialRevoked)
		case errors.Is(err, ports.ErrNotFound):
			return failWithAudit(credID, "deny_not_found", "credential not found in tenant", ports.ErrNotFound)
		default:
			return failWithAudit(credID, "deny_store_error", "credential lookup failed", err)
		}
	}

	// Defense-in-depth tenant assertion even if a custom Repository fake forgot to filter.
	if rec.Meta.AccountID != accountID {
		return failWithAudit(credID, "deny_not_found", "cross-tenant credential access refused", ports.ErrNotFound)
	}
	if rec.Meta.RevokedAt != nil {
		return failWithAudit(credID, "deny_revoked", "credential revoked", ports.ErrCredentialRevoked)
	}

	// Enforce allowed_tools allowlist when configured on the credential.
	if len(rec.Meta.AllowedTools) > 0 {
		tool := strings.TrimSpace(req.Tool)
		if tool == "" || !slices.Contains(rec.Meta.AllowedTools, tool) {
			return failWithAudit(credID, "deny_tool_not_allowed", "tool not in allowed_tools", ErrToolNotAllowed)
		}
	}

	// Enforce strict origin binding (exact scheme + host + effective port) and
	// redirect-chain safety (no cross-origin redirects or HTTP downgrades).
	if len(redirectChain) > 0 {
		if chainErr := VerifyOriginChain(redirectChain, rec.Meta.SitePatterns); chainErr != nil {
			return failWithAudit(credID, "deny_origin_mismatch", "redirect chain violated origin binding", chainErr)
		}
		if strings.TrimSpace(req.Origin) != "" {
			if redirErr := VerifyRedirect(redirectChain[0], req.Origin, rec.Meta.SitePatterns); redirErr != nil {
				return failWithAudit(credID, "deny_origin_mismatch", "target origin diverged from initial origin", redirErr)
			}
		}
	} else if len(rec.Meta.SitePatterns) > 0 {
		if strings.TrimSpace(req.Origin) == "" || !MatchAnyOriginStrict(req.Origin, rec.Meta.SitePatterns) {
			return failWithAudit(credID, "deny_origin_mismatch", "origin not matched by site_patterns", ErrOriginMismatch)
		}
	}

	// Mandatory policy.Decide gate (DOMAIN-FLOWS.md F2 / F14; fail closed when nil).
	if s.policy == nil {
		return failWithAudit(credID, "deny_policy", "policy engine is not configured", fmt.Errorf("%w: policy engine is not configured", ErrPolicyDenied))
	}
	polReq := buildPolicyRequest(ctx, accountID, req, safeOrigin)
	decision, polErr := s.policy.Decide(ctx, polReq)
	if polErr != nil {
		return failWithAudit(credID, "deny_policy", "policy evaluation failed", fmt.Errorf("%w: %v", ErrPolicyDenied, polErr))
	}
	if decision.Outcome != ports.PolicyOutcomeAllow {
		reason := strings.TrimSpace(decision.Reason)
		if reason == "" {
			reason = "policy outcome " + string(decision.Outcome)
		}
		return failWithAudit(credID, "deny_policy", reason, ErrPolicyDenied)
	}

	// Audit-first before decrypting or returning plaintext (fail closed on audit error).
	if auditErr := s.recordAudit(ctx, AuditRecord{
		AccountID:    accountID,
		BotID:        req.BotID,
		RunID:        runID,
		Actor:        firstNonEmpty(actorFromContext(ctx), "bot:"+req.BotID),
		Action:       "vault.resolve",
		CredentialID: rec.Meta.ID,
		Tool:         req.Tool,
		Origin:       safeOrigin,
		Outcome:      "allow",
		Timestamp:    s.now(),
	}); auditErr != nil {
		s.logEvent(ctx, accountID, req.BotID, runID, "audit_unavailable")
		s.finishSpan(span, auditErr)
		return ports.ResolvedCredential{}, auditErr
	}

	payload, err := s.cipher.Open(ctx, accountID, rec.Meta.ID, rec.Meta.KeyVersion, rec.Ciphertext, rec.DEKWrapped)
	if err != nil {
		s.logEvent(ctx, accountID, req.BotID, runID, "decrypt_error")
		s.finishSpan(span, err)
		return ports.ResolvedCredential{}, err
	}

	// Register every resolved secret in the live SecretScrubber BEFORE returning.
	s.registerSecrets(rec.Meta, payload)

	// Best-effort last_used_at update; do not discard an already-authorized resolution.
	if touchErr := s.repo.TouchLastUsed(ctx, rec.Meta.ID, s.now()); touchErr != nil {
		s.logEvent(ctx, accountID, req.BotID, runID, "touch_last_used_error")
	}

	s.logEvent(ctx, accountID, req.BotID, runID, "ok")
	return ports.ResolvedCredential{
		Meta:    rec.Meta,
		Payload: payload,
	}, nil
}

// EscrowDEKForCompanion verifies tenant ownership and an active bot grant,
// writes a pre-dispatch audit row, unwraps the credential's DEK, and seals it
// to an authorized companion device's X25519 public key for `key_escrow` (D-044).
func (s *Service) EscrowDEKForCompanion(ctx context.Context, credentialID, botID, deviceID string, devicePubKey []byte) ([]byte, error) {
	ctx, span := s.startSpan(ctx, "vault.escrow_dek")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		s.finishSpan(span, err)
		return nil, err
	}
	runID := runIDFromContext(ctx)
	if strings.TrimSpace(deviceID) == "" || len(devicePubKey) != escrowPubKeyBytes {
		err = fmt.Errorf("%w: device_id and 32-byte x25519 public key are required", ports.ErrInvalidInput)
		s.finishSpan(span, err)
		return nil, err
	}

	rec, err := s.repo.GetRecordForBot(ctx, credentialID, botID)
	if err != nil {
		if errors.Is(err, ports.ErrCredentialGrantDenied) {
			err = ErrNotAuthorized
		}
		auditErr := s.recordAudit(ctx, AuditRecord{
			AccountID:    accountID,
			BotID:        botID,
			RunID:        runID,
			Actor:        firstNonEmpty(actorFromContext(ctx), "bot:"+botID),
			Action:       "vault.escrow",
			CredentialID: credentialID,
			Outcome:      "deny",
			Timestamp:    s.now(),
		})
		s.logEvent(ctx, accountID, botID, runID, "escrow_denied")
		if auditErr != nil {
			s.finishSpan(span, auditErr)
			return nil, errors.Join(err, auditErr)
		}
		s.finishSpan(span, err)
		return nil, err
	}

	// Enforce policy.Decide before unwrapping/escrowing a DEK (DOMAIN-FLOWS.md F2 / F14).
	if s.policy == nil {
		polErr := fmt.Errorf("%w: policy engine is not configured", ErrPolicyDenied)
		auditErr := s.recordAudit(ctx, AuditRecord{
			AccountID:    accountID,
			BotID:        botID,
			RunID:        runID,
			Actor:        firstNonEmpty(actorFromContext(ctx), "bot:"+botID),
			Action:       "vault.escrow",
			CredentialID: rec.Meta.ID,
			Outcome:      "deny_policy",
			Reason:       "policy engine is not configured",
			Timestamp:    s.now(),
		})
		s.logEvent(ctx, accountID, botID, runID, "deny_policy")
		if auditErr != nil {
			s.finishSpan(span, auditErr)
			return nil, errors.Join(polErr, auditErr)
		}
		s.finishSpan(span, polErr)
		return nil, polErr
	}
	polReq := buildPolicyRequest(ctx, accountID, ports.ResolveCredentialRequest{
		CredentialID: rec.Meta.ID,
		BotID:        botID,
		Tool:         "vault_escrow_dek",
	}, "")
	polReq.Kind = ports.ActionKindCredentialChange
	polReq.Target = deviceID
	decision, polErr := s.policy.Decide(ctx, polReq)
	if polErr != nil || decision.Outcome != ports.PolicyOutcomeAllow {
		denyErr := ErrPolicyDenied
		reason := "policy outcome " + string(decision.Outcome)
		if polErr != nil {
			denyErr = fmt.Errorf("%w: %v", ErrPolicyDenied, polErr)
			reason = "policy evaluation failed"
		} else if trimmed := strings.TrimSpace(decision.Reason); trimmed != "" {
			reason = trimmed
		}
		auditErr := s.recordAudit(ctx, AuditRecord{
			AccountID:    accountID,
			BotID:        botID,
			RunID:        runID,
			Actor:        firstNonEmpty(actorFromContext(ctx), "bot:"+botID),
			Action:       "vault.escrow",
			CredentialID: rec.Meta.ID,
			Outcome:      "deny_policy",
			Reason:       reason,
			Timestamp:    s.now(),
		})
		s.logEvent(ctx, accountID, botID, runID, "deny_policy")
		if auditErr != nil {
			s.finishSpan(span, auditErr)
			return nil, errors.Join(denyErr, auditErr)
		}
		s.finishSpan(span, denyErr)
		return nil, denyErr
	}

	if auditErr := s.recordAudit(ctx, AuditRecord{
		AccountID:    accountID,
		BotID:        botID,
		RunID:        runID,
		Actor:        firstNonEmpty(actorFromContext(ctx), "bot:"+botID),
		Action:       "vault.escrow",
		CredentialID: rec.Meta.ID,
		Outcome:      "allow",
		Timestamp:    s.now(),
	}); auditErr != nil {
		s.logEvent(ctx, accountID, botID, runID, "audit_unavailable")
		s.finishSpan(span, auditErr)
		return nil, auditErr
	}

	dek, err := s.cipher.UnwrapRecordDEK(ctx, accountID, rec.Meta.ID, rec.Meta.KeyVersion, rec.DEKWrapped)
	if err != nil {
		s.logEvent(ctx, accountID, botID, runID, "escrow_unwrap_error")
		s.finishSpan(span, err)
		return nil, err
	}
	defer zeroBytes(dek)

	escrowed, err := SealDEKForEscrow(dek, devicePubKey, accountID, deviceID, rec.Meta.ID)
	if err != nil {
		s.finishSpan(span, err)
		return nil, err
	}
	s.logEvent(ctx, accountID, botID, runID, "ok")
	return escrowed, nil
}

func (s *Service) resolveCredentialID(ctx context.Context, id, name string) (string, error) {
	if trimmed := strings.TrimSpace(id); trimmed != "" {
		return trimmed, nil
	}
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return "", fmt.Errorf("%w: credential_id or credential_name is required", ports.ErrInvalidInput)
	}
	page, err := s.repo.ListMeta(ctx, ports.ListOpts{
		Limit:  2,
		Filter: map[string]string{"name": trimmedName},
	})
	if err != nil {
		return "", err
	}
	if len(page.Items) > 0 {
		return page.Items[0].ID, nil
	}
	// Check whether a revoked credential exists with that name so callers receive ErrCredentialRevoked.
	revokedPage, err := s.repo.ListMeta(ctx, ports.ListOpts{
		Limit:  2,
		Filter: map[string]string{"name": trimmedName, "include_revoked": "true"},
	})
	if err != nil {
		return "", err
	}
	if len(revokedPage.Items) > 0 && revokedPage.Items[0].RevokedAt != nil {
		return "", ports.ErrCredentialRevoked
	}
	return "", ports.ErrNotFound
}

func (s *Service) registerSecrets(meta ports.CredentialMeta, payload map[string]string) {
	if s.scrubber == nil || len(payload) == 0 {
		return
	}
	if sc, ok := s.scrubber.(*Scrubber); ok {
		sc.RegisterPayload(meta.Name, payload, meta.UsernameHint)
		return
	}
	named, hasNamed := s.scrubber.(NamedSecretScrubber)
	fields := make([]string, 0, len(payload))
	for field, val := range payload {
		if val == "" {
			continue
		}
		if field == "username" && meta.UsernameHint != nil && val == *meta.UsernameHint {
			continue
		}
		fields = append(fields, field)
	}
	sort.Strings(fields)
	single := len(fields) == 1
	for _, field := range fields {
		if hasNamed {
			label := meta.Name
			if !single {
				label = meta.Name + "." + field
			}
			named.RegisterNamed(label, payload[field])
		} else {
			s.scrubber.Register(payload[field])
		}
	}
}

func (s *Service) recordAudit(ctx context.Context, rec AuditRecord) error {
	if s.audit == nil {
		return fmt.Errorf("%w: audit sink is not configured", ErrAuditFailed)
	}
	if err := s.audit.Record(ctx, rec); err != nil {
		return fmt.Errorf("%w: %v", ErrAuditFailed, err)
	}
	return nil
}

func (s *Service) now() time.Time {
	if s.clock != nil {
		return s.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) startSpan(ctx context.Context, name string) (context.Context, trace.Span) {
	if s.tracer == nil {
		return ctx, trace.SpanFromContext(ctx)
	}
	return s.tracer.Start(ctx, name, trace.WithAttributes(
		attribute.String("service", ServiceName),
	))
}

func (s *Service) finishSpan(span trace.Span, err error) {
	if span == nil || err == nil {
		return
	}
	span.SetStatus(codes.Error, "vault_error")
}

// logEvent emits the canonical `cap.cap_vault_core` structured log line with
// only safe correlation fields (never tokens, secrets, passwords, or emails).
func (s *Service) logEvent(ctx context.Context, accountID, botID, runID, outcome string) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("service", ServiceName),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

func buildPolicyRequest(ctx context.Context, accountID string, req ports.ResolveCredentialRequest, safeOrigin string) ports.PolicyRequest {
	pc, _ := policyContextFromContext(ctx)
	toolName := strings.TrimSpace(req.Tool)
	if toolName == "" {
		toolName = "credential_use"
	}
	kind := pc.Kind
	if kind == "" {
		kind = ports.ActionKindChange
	}
	site := ""
	if safeOrigin != "" {
		if u, err := url.Parse(safeOrigin); err == nil {
			site = strings.ToLower(u.Hostname())
		}
	}
	return ports.PolicyRequest{
		AccountID:      accountID,
		BotID:          req.BotID,
		ConversationID: pc.ConversationID,
		RunID:          firstNonEmpty(pc.RunID, runIDFromContext(ctx)),
		Origin:         pc.Origin,
		Mode:           pc.Mode,
		Tainted:        pc.Tainted,
		Call: ports.ToolCall{
			Name: toolName,
		},
		Kind:   kind,
		Site:   site,
		Target: safeOrigin,
	}
}

func validateAndNormalizePatterns(patterns []string) ([]string, error) {
	if len(patterns) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(patterns))
	out := make([]string, 0, len(patterns))
	for _, raw := range patterns {
		if err := ValidateSitePattern(raw); err != nil {
			return nil, err
		}
		if _, dup := seen[raw]; !dup {
			seen[raw] = struct{}{}
			out = append(out, raw)
		}
	}
	return out, nil
}

func normalizeAllowedTools(tools []string) ([]string, error) {
	if len(tools) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(tools))
	out := make([]string, 0, len(tools))
	for _, raw := range tools {
		t := strings.TrimSpace(raw)
		if t == "" || t != raw {
			return nil, fmt.Errorf("%w: allowed_tools entries must be non-empty without surrounding whitespace", ports.ErrInvalidInput)
		}
		if _, dup := seen[t]; !dup {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	return out, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// WireCloud registers the encrypted CredentialVault service and live
// SecretScrubber onto hugo-cloud's App container when the capabilities
// CredentialRepo, KMS_KEY_DATA secret, a real pre-dispatch AuditSink, and
// a.Policy are configured. If either AuditSink or a.Policy is missing,
// WireCloud logs a structured warning and skips registration (fail closed).
func WireCloud(a *app.App) {
	if a == nil || a.Repos == nil || a.Secrets == nil {
		return
	}
	if a.Config.Role == app.RoleHub || a.Config.Role == app.RoleScheduler {
		return
	}
	rawRepo, ok := a.Repos.Lookup(capabilities.RepoNameCredentials)
	if !ok {
		return
	}
	repo, ok := rawRepo.(Repository)
	if !ok || repo == nil {
		return
	}

	auditSink := lookupCloudAuditSink(a)
	if auditSink == nil || a.Policy == nil {
		if a.Logger != nil {
			a.Logger.Warn(
				LogEvent,
				slog.String("service", ServiceName),
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_skipped_missing_audit_or_policy"),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wrapper, err := NewKeyWrapperFromSecrets(ctx, a.Secrets, DefaultKMSKeySecretRef)
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error(
				LogEvent,
				slog.String("service", ServiceName),
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "kms_init_failed"),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		return
	}
	cipher, err := NewEnvelopeCipher(wrapper)
	if err != nil {
		if ring, ok := wrapper.(*LocalKeyRing); ok {
			ring.Close()
		}
		return
	}
	scrubber := NewScrubber()

	opts := []ServiceOption{
		WithTx(a.Tx),
		WithScrubber(scrubber),
		WithAuditSink(auditSink),
		WithPolicy(a.Policy),
		WithClock(a.Clock),
		WithLogger(a.Logger),
	}
	if a.Telemetry != nil && a.Telemetry.TracerProvider != nil {
		opts = append(opts, WithTracer(a.Telemetry.TracerProvider.Tracer("github.com/hugo-ai/hugo/internal/vault")))
	}
	svc, err := NewService(repo, cipher, opts...)
	if err != nil {
		if ring, ok := wrapper.(*LocalKeyRing); ok {
			ring.Close()
		}
		return
	}
	if ring, ok := wrapper.(*LocalKeyRing); ok {
		a.AddCloser(func(context.Context) error {
			ring.Close()
			return nil
		})
	}
	a.Repos.Register(CloudRepoKeyCredentialVault, svc)
	a.Repos.Register(CloudRepoKeySecretScrubber, scrubber)
}

func lookupCloudAuditSink(a *app.App) AuditSink {
	if a == nil || a.Repos == nil {
		return nil
	}
	for _, key := range []string{CloudRepoKeyAuditSink, "policy.audit_recorder", "approvals.audit_chain"} {
		raw, ok := a.Repos.Lookup(key)
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case AuditSink:
			return v
		case *audit.Recorder:
			if v != nil {
				return NewPolicyAuditSink(v)
			}
		case audit.Chain:
			var recOpts []audit.Option
			if a.Clock != nil {
				recOpts = append(recOpts, audit.WithClock(a.Clock))
			}
			if a.Logger != nil {
				recOpts = append(recOpts, audit.WithLogger(a.Logger))
			}
			return NewPolicyAuditSink(audit.New(v, recOpts...))
		}
	}
	return nil
}

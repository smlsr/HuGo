// Package knowledge implements HUGO's multi-layer agent self-learning engine
// (`agent_knowledge`, `task_knowledge`, `global_knowledge`), optimistic
// revision concurrency, proposal governance, promotion, one-click rollback,
// policy/taint enforcement, guest-turn isolation, idempotent secret scrubbing,
// agent tools (`knowledge_read`, `knowledge_write`, `knowledge_propose`), and
// structured Learning Update chat report-back per docs/spec/DOMAIN-FLOWS.md F13
// and docs/spec/DECISIONS.md D-043 (CAP-KNOWLEDGE-CORE / CR-003).
package knowledge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// EventCapKnowledgeCore is the canonical structured log event name for CAP-KNOWLEDGE-CORE.
	EventCapKnowledgeCore = "cap.cap_knowledge_core"

	// DefaultMaxContentBytes caps any single knowledge entry body (1 MiB).
	DefaultMaxContentBytes = 1 << 20
	// DefaultContextBudgetBytes is the default total byte cap for LoadContext assembly (8 KiB).
	DefaultContextBudgetBytes = 8 * 1024

	// AudienceKeyPrefix namespaces guest-turn audience entries under agent_knowledge.
	AudienceKeyPrefix = "audience/"

	// EventTypeUpdated is emitted when an active knowledge entry is created or updated.
	EventTypeUpdated = "knowledge.updated"
	// EventTypeProposed is emitted when a knowledge entry is created or updated in proposed status.
	EventTypeProposed = "knowledge.proposed"
	// EventTypeApproved is emitted when a proposed knowledge entry is approved into active status.
	EventTypeApproved = "knowledge.approved"
	// EventTypeRejected is emitted when a proposed knowledge entry is rejected.
	EventTypeRejected = "knowledge.rejected"
	// EventTypeRolledBack is emitted when a knowledge entry is rolled back via Undo.
	EventTypeRolledBack = "knowledge.rolled_back"

	maxKeyBytes           = 256
	maxScopeBytes         = 128
	maxTitleBytes         = 256
	maxSummaryBytes       = 1024
	maxChar26Len          = 26
	maxIdempotencyEntries = 1024
)

var (
	// ErrConflict indicates an optimistic concurrency mismatch on baseRev or idempotency conflict.
	ErrConflict = fmt.Errorf("%w: knowledge revision conflict", ports.ErrConflict)
	// ErrNotFound indicates a missing or cross-tenant knowledge entry or revision.
	ErrNotFound = ports.ErrNotFound
	// ErrInvalidInput indicates malformed layer, scope, key, or content input.
	ErrInvalidInput = ports.ErrInvalidInput
	// ErrScopeViolation indicates an invalid or cross-scope/cross-tenant knowledge target.
	ErrScopeViolation = fmt.Errorf("%w: knowledge scope violation", ports.ErrInvalidInput)
	// ErrReadOnlyGuestTurn indicates a guest turn attempted to mutate private, task, or global knowledge.
	ErrReadOnlyGuestTurn = errors.New("knowledge: non-audience knowledge is read-only on guest turns")
	// ErrPolicyDenied indicates the policy engine or human approval refused a knowledge mutation.
	ErrPolicyDenied = errors.New("knowledge: mutation denied by policy")
	// ErrTaintedRequiresPolicy indicates a tainted write escalated to ask without human approval.
	ErrTaintedRequiresPolicy = errors.New("knowledge: tainted write requires policy gate approval")
	// ErrContentTooLarge indicates content exceeds MaxContentBytes.
	ErrContentTooLarge = fmt.Errorf("%w: knowledge content exceeds max size", ports.ErrInvalidInput)
)

var (
	reHeaderSecret      = regexp.MustCompile(`(?i)\b(cookie|set-cookie|x-bf-vk|x-api-key|x-hugo-token|x-auth-token|proxy-authorization)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\r\n;,"'}\]]+))`)
	reSecretPlaceholder = regexp.MustCompile(`\[secret:[A-Za-z0-9._-]+\]`)
)

// ConflictError is returned when baseRev does not match the current revision.
// Error() omits CurrentContent so sensitive or bulky bodies never leak to logs.
type ConflictError struct {
	EntryID        string
	Layer          ports.KnowledgeLayer
	ScopeID        string
	Key            string
	BaseRev        int64
	CurrentRev     int64
	CurrentContent string
}

// Error implements error without exposing entry content.
func (e *ConflictError) Error() string {
	return fmt.Sprintf("knowledge conflict on %s/%s/%s: expected rev %d, current rev %d", e.Layer, e.ScopeID, e.Key, e.BaseRev, e.CurrentRev)
}

// Unwrap lets errors.Is match both ErrConflict and ports.ErrConflict.
func (e *ConflictError) Unwrap() error {
	return ErrConflict
}

// ApprovalRequiredError is returned when policy.Decide escalates to ask and no
// human approval was obtained, refusing silent persistence.
type ApprovalRequiredError struct {
	Tool     string
	Target   string
	Decision ports.PolicyDecision
}

// Error implements error with non-secret metadata only.
func (e *ApprovalRequiredError) Error() string {
	reason := strings.TrimSpace(e.Decision.Reason)
	if reason == "" {
		reason = "approval_required"
	}
	return fmt.Sprintf("knowledge: %s on %q requires human approval (%s)", e.Tool, e.Target, reason)
}

// Unwrap allows errors.Is to match ErrTaintedRequiresPolicy on taint escalations
// and ErrPolicyDenied on general ask refusals.
func (e *ApprovalRequiredError) Unwrap() error {
	if e.Decision.Step == "taint" || e.Decision.Reason == "untrusted_context_escalation" {
		return ErrTaintedRequiresPolicy
	}
	return ErrPolicyDenied
}

// ActorKind identifies who initiated a knowledge mutation.
type ActorKind string

const (
	ActorPerson ActorKind = "person"
	ActorBot    ActorKind = "bot"
	ActorSystem ActorKind = "system"
)

// Actor identifies the initiator and safety context of a knowledge operation.
type Actor struct {
	Kind           ActorKind        `json:"kind"`
	ID             string           `json:"id,omitempty"`
	RunID          string           `json:"run_id,omitempty"`
	ConversationID string           `json:"conversation_id,omitempty"`
	Origin         string           `json:"origin,omitempty"`
	PolicyMode     ports.PolicyMode `json:"-"`
	Tainted        bool             `json:"tainted,omitempty"`
	GuestTurn      bool             `json:"guest_turn,omitempty"`
	AudienceID     string           `json:"audience_id,omitempty"`
	// PolicyApproved marks a mutation whose policy decision and any required
	// human approval already completed upstream (for example in loop.Runner).
	PolicyApproved bool `json:"-"`
}

// Label returns a canonical non-empty actor label persisted on knowledge_entries
// and knowledge_revisions.
func (a Actor) Label() string {
	kind := strings.TrimSpace(string(a.Kind))
	if kind == "" {
		kind = string(ActorSystem)
	}
	id := strings.TrimSpace(a.ID)
	if id == "" {
		return kind
	}
	return kind + ":" + id
}

// Config configures a Service instance.
type Config struct {
	// Repo is the tenant-scoped knowledge repository (required).
	Repo ports.KnowledgeRepo
	// Tx optionally wraps multi-step repository calls in a transaction.
	Tx ports.Tx
	// Policy optionally enforces policy.Decide on mutations and tainted writes.
	Policy ports.Policy
	// Approvals optionally awaits human confirmation when Policy returns ask.
	Approvals ports.Approvals
	// TaintChecker optionally resolves sticky per-run taint state.
	TaintChecker engine.TaintChecker
	// AuditWriter optionally records policy decisions before dispatch when Policy
	// does not already wrap an internal audit writer.
	AuditWriter engine.AuditWriter
	// Bus optionally publishes knowledge.* events on account-scoped topics.
	Bus ports.Bus
	// Events optionally receives typed LearningEvent notifications.
	Events EventSink
	// Collector optionally collects LearningUpdate cards keyed by (account_id, run_id).
	// When nil, Service initializes an internal ReportCollector accessible via Reports().
	Collector *ReportCollector
	// Secrets registers concrete secret values scrubbed idempotently before persistence.
	Secrets []contextasm.NamedSecret
	// SecretScrubber optionally applies a dynamic ports.SecretScrubber before persistence.
	SecretScrubber ports.SecretScrubber
	// Scrub optionally applies an extra redaction transform before persistence.
	Scrub func(string) string
	// DefaultAccountID provides a fallback account ID for single-tenant local hugod
	// callers when ctx omits an account ID. Leave empty in multi-tenant cloud services.
	DefaultAccountID string
	// MaxContentBytes overrides DefaultMaxContentBytes (1 MiB).
	MaxContentBytes int
	// DefaultContextBudgetBytes overrides DefaultContextBudgetBytes (8 KiB).
	DefaultContextBudgetBytes int
	// Clock overrides wall time for deterministic tests.
	Clock ports.Clock
	// Telemetry wires optional OTel tracer and structured logger.
	Telemetry *telemetry.Providers
}

// ListRequest filters layered knowledge queries within the caller's tenant.
type ListRequest struct {
	Layer      ports.KnowledgeLayer
	ScopeID    string
	Status     ports.KnowledgeStatus
	Key        string
	Query      string
	Cursor     string
	Limit      int
	GuestTurn  bool
	AudienceID string
}

// ReadActiveRequest queries active entries for agent context or knowledge_read.
type ReadActiveRequest struct {
	Layer      ports.KnowledgeLayer
	ScopeID    string
	Key        string
	Query      string
	Limit      int
	GuestTurn  bool
	AudienceID string
}

// ContextRequest specifies the layers to assemble into a bot run's context.
type ContextRequest struct {
	BotID       string
	TaskScopes  []string
	BudgetBytes int
	GuestTurn   bool
	AudienceID  string
}

// ContextBundle holds active knowledge entries assembled within budget across
// global_knowledge, agent_knowledge, and matching task_knowledge layers.
type ContextBundle struct {
	Global      []ports.KnowledgeEntry
	Agent       []ports.KnowledgeEntry
	Task        []ports.KnowledgeEntry
	TotalBytes  int
	BudgetBytes int
	Truncated   bool
}

// WriteRequest creates or updates a knowledge entry with optimistic concurrency.
type WriteRequest struct {
	EntryID       string
	Layer         ports.KnowledgeLayer
	ScopeID       string
	Key           string
	Title         string
	Content       string
	Summary       string
	BaseRev       int64
	Status        ports.KnowledgeStatus
	SourceBotID   string
	ForceProposed bool
	// AllowDirectGlobal permits an untainted bot write to global_knowledge to
	// activate directly only when explicitly authorized by an org CEL rule.
	AllowDirectGlobal bool
	Actor             Actor
	IdempotencyKey    string
}

// ProposeRequest creates or updates a knowledge entry in `proposed` status.
type ProposeRequest struct {
	EntryID        string
	Layer          ports.KnowledgeLayer
	ScopeID        string
	Key            string
	Title          string
	Content        string
	Rationale      string
	BaseRev        int64
	Actor          Actor
	IdempotencyKey string
}

// ApproveRequest approves a `proposed` knowledge entry into `active` status.
type ApproveRequest struct {
	EntryID        string
	ApproverID     string
	ExpectedRev    int64
	Actor          Actor
	IdempotencyKey string
}

// RejectRequest rejects a `proposed` knowledge entry into `rejected` status.
type RejectRequest struct {
	EntryID        string
	ReviewerID     string
	ExpectedRev    int64
	Reason         string
	Actor          Actor
	IdempotencyKey string
}

// PromoteRequest promotes an active or proposed entry from agent_knowledge or
// task_knowledge into a higher layer (typically global_knowledge, which defaults
// to proposed awaiting approval).
type PromoteRequest struct {
	SourceID       string
	TargetLayer    ports.KnowledgeLayer
	TargetScopeID  string
	Actor          Actor
	IdempotencyKey string
}

// UndoRequest rolls back an entry to a prior revision or archives a rev-1 creation.
type UndoRequest struct {
	EntryID        string
	TargetRev      int64
	UndoRevisionID string
	ExpectedRev    int64
	ArchiveOnRev1  bool
	Actor          Actor
	IdempotencyKey string
}

// WriteResult pairs the persisted entry with its newly recorded revision ID and
// structured Learning Update report-back block.
type WriteResult struct {
	Entry          ports.KnowledgeEntry `json:"entry"`
	RevisionID     string               `json:"revision_id"`
	LearningUpdate LearningUpdate       `json:"learning_update"`
}

type idempotencyCacheKey struct {
	accountID string
	op        string
	key       string
}

type idempotencyRecord struct {
	fingerprint string
	result      WriteResult
}

// Service implements layered knowledge CRUD, governance, promotion, rollback,
// secret scrubbing, and Learning Update emission over ports.KnowledgeRepo.
type Service struct {
	repo             ports.KnowledgeRepo
	tx               ports.Tx
	policy           ports.Policy
	approvals        ports.Approvals
	taintChecker     engine.TaintChecker
	auditWriter      engine.AuditWriter
	bus              ports.Bus
	events           EventSink
	collector        *ReportCollector
	scrubFn          func(string) string
	defaultAccountID string
	maxContentBytes  int
	defaultBudget    int
	clock            ports.Clock
	tracer           trace.Tracer
	logger           *slog.Logger

	idemMu    sync.Mutex
	idemOrder []idempotencyCacheKey
	idemCache map[idempotencyCacheKey]idempotencyRecord
}

// NewService constructs a validated Service from cfg.
func NewService(cfg Config) (*Service, error) {
	if cfg.Repo == nil {
		return nil, fmt.Errorf("%w: knowledge repository is required", ports.ErrInvalidInput)
	}
	maxContent := cfg.MaxContentBytes
	if maxContent <= 0 {
		maxContent = DefaultMaxContentBytes
	}
	budget := cfg.DefaultContextBudgetBytes
	if budget <= 0 {
		budget = DefaultContextBudgetBytes
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	collector := cfg.Collector
	if collector == nil {
		collector = NewReportCollector()
	}

	var (
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.knowledge.service")
		}
		logger = cfg.Telemetry.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.knowledge.service")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	return &Service{
		repo:             cfg.Repo,
		tx:               cfg.Tx,
		policy:           cfg.Policy,
		approvals:        cfg.Approvals,
		taintChecker:     cfg.TaintChecker,
		auditWriter:      cfg.AuditWriter,
		bus:              cfg.Bus,
		events:           cfg.Events,
		collector:        collector,
		scrubFn:          buildSecretScrubber(cfg.Secrets, cfg.SecretScrubber, cfg.Scrub),
		defaultAccountID: strings.TrimSpace(cfg.DefaultAccountID),
		maxContentBytes:  maxContent,
		defaultBudget:    budget,
		clock:            clk,
		tracer:           tracer,
		logger:           logger,
		idemCache:        make(map[idempotencyCacheKey]idempotencyRecord),
	}, nil
}

// Reports returns the tenant-scoped ReportCollector attached to Service.
func (s *Service) Reports() *ReportCollector {
	return s.collector
}

// Scrub applies idempotent secret redaction to text.
func (s *Service) Scrub(text string) string {
	if text == "" {
		return ""
	}
	return s.scrubFn(text)
}

// Get retrieves a tenant-scoped knowledge entry by ID.
func (s *Service) Get(ctx context.Context, id string) (ports.KnowledgeEntry, error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.get")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return ports.KnowledgeEntry{}, err
	}
	ctx, _, err := s.resolveAccount(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	entry, err := s.repo.Get(ctx, strings.TrimSpace(id))
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	entry = s.scrubEntry(entry)
	span.SetStatus(codes.Ok, "ok")
	return entry, nil
}

// GetByKey retrieves a tenant-scoped knowledge entry by (layer, scopeID, key).
func (s *Service) GetByKey(ctx context.Context, layer ports.KnowledgeLayer, scopeID, key string) (ports.KnowledgeEntry, error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.get_by_key")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if !layer.Valid() {
		return ports.KnowledgeEntry{}, fmt.Errorf("%w: invalid layer %q", ErrInvalidInput, layer)
	}
	normScope, err := normalizeScope(acct, layer, scopeID)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	normKey, err := validateKey(key)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	entry, err := s.repo.GetByKey(ctx, layer, normScope, normKey)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	entry = s.scrubEntry(entry)
	span.SetStatus(codes.Ok, "ok")
	return entry, nil
}

// List returns a cursor-paginated slice of knowledge entries within the caller's
// tenant matching req.
func (s *Service) List(ctx context.Context, req ListRequest) (ports.Page[ports.KnowledgeEntry], error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.list")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return ports.Page[ports.KnowledgeEntry]{}, err
	}
	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return ports.Page[ports.KnowledgeEntry]{}, err
	}
	if req.Layer != "" && !req.Layer.Valid() {
		return ports.Page[ports.KnowledgeEntry]{}, fmt.Errorf("%w: invalid layer %q", ErrInvalidInput, req.Layer)
	}

	normScope := strings.TrimSpace(req.ScopeID)
	if req.Layer == ports.KnowledgeLayerGlobal {
		normScope, err = normalizeScope(acct, ports.KnowledgeLayerGlobal, req.ScopeID)
		if err != nil {
			return ports.Page[ports.KnowledgeEntry]{}, err
		}
	} else if normScope != "" && req.Layer != "" {
		normScope, err = normalizeScope(acct, req.Layer, normScope)
		if err != nil {
			return ports.Page[ports.KnowledgeEntry]{}, err
		}
	}

	if req.Status != "" && !req.Status.Valid() {
		return ports.Page[ports.KnowledgeEntry]{}, fmt.Errorf("%w: invalid status %q", ErrInvalidInput, req.Status)
	}

	filter := make(map[string]string)
	if req.Status != "" {
		filter["status"] = string(req.Status)
	}
	if k := strings.TrimSpace(req.Key); k != "" {
		filter["key"] = k
	}
	if q := strings.TrimSpace(req.Query); q != "" {
		filter["q"] = q
	}

	page, err := s.repo.ListByLayer(ctx, req.Layer, normScope, ports.ListOpts{
		Cursor: req.Cursor,
		Limit:  req.Limit,
		Filter: filter,
	})
	if err != nil {
		return ports.Page[ports.KnowledgeEntry]{}, err
	}

	items := make([]ports.KnowledgeEntry, 0, len(page.Items))
	for _, item := range page.Items {
		if item.AccountID != acct {
			continue
		}
		if req.Key != "" && item.Key != strings.TrimSpace(req.Key) {
			continue
		}
		if !visibleOnGuestTurn(item, req.GuestTurn, req.AudienceID) {
			continue
		}
		items = append(items, s.scrubEntry(item))
	}
	page.Items = items
	span.SetStatus(codes.Ok, "ok")
	return page, nil
}

// ReadActive returns ONLY `active` entries matching req, ensuring `proposed`,
// `rejected`, and `archived` entries never leak into active bot contexts.
func (s *Service) ReadActive(ctx context.Context, req ReadActiveRequest) ([]ports.KnowledgeEntry, error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.read_active")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}
	if req.Layer != "" && !req.Layer.Valid() {
		return nil, fmt.Errorf("%w: invalid layer %q", ErrInvalidInput, req.Layer)
	}

	limit := req.Limit
	if limit <= 0 || limit > ports.MaxPageLimit {
		limit = ports.DefaultPageLimit
	}

	if k := strings.TrimSpace(req.Key); k != "" && req.Layer != "" && (req.ScopeID != "" || req.Layer == ports.KnowledgeLayerGlobal) {
		normScope, scopeErr := normalizeScope(acct, req.Layer, req.ScopeID)
		if scopeErr != nil {
			return nil, scopeErr
		}
		normKey, keyErr := validateKey(k)
		if keyErr != nil {
			return nil, keyErr
		}
		entry, getErr := s.repo.GetByKey(ctx, req.Layer, normScope, normKey)
		if errors.Is(getErr, ports.ErrNotFound) {
			return nil, nil
		}
		if getErr != nil {
			return nil, getErr
		}
		if entry.Status != ports.KnowledgeStatusActive || entry.AccountID != acct {
			return nil, nil
		}
		if !visibleOnGuestTurn(entry, req.GuestTurn, req.AudienceID) {
			return nil, nil
		}
		if q := strings.ToLower(strings.TrimSpace(req.Query)); q != "" {
			if !entryMatchesQuery(entry, q) {
				return nil, nil
			}
		}
		return []ports.KnowledgeEntry{s.scrubEntry(entry)}, nil
	}

	var (
		out    []ports.KnowledgeEntry
		cursor string
	)
	for len(out) < limit {
		page, err := s.List(ctx, ListRequest{
			Layer:      req.Layer,
			ScopeID:    req.ScopeID,
			Status:     ports.KnowledgeStatusActive,
			Key:        req.Key,
			Query:      req.Query,
			Cursor:     cursor,
			Limit:      ports.MaxPageLimit,
			GuestTurn:  req.GuestTurn,
			AudienceID: req.AudienceID,
		})
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			if item.Status != ports.KnowledgeStatusActive {
				continue
			}
			out = append(out, item)
			if len(out) >= limit {
				break
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	span.SetStatus(codes.Ok, "ok")
	return out, nil
}

// LoadContext loads active knowledge from global_knowledge, agent_knowledge, and
// matching task_knowledge layers within BudgetBytes for run context assembly (F13).
func (s *Service) LoadContext(ctx context.Context, req ContextRequest) (ContextBundle, error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.load_context")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return ContextBundle{}, err
	}
	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return ContextBundle{}, err
	}
	botID, err := normalizeScope(acct, ports.KnowledgeLayerAgent, req.BotID)
	if err != nil {
		return ContextBundle{}, err
	}
	budget := req.BudgetBytes
	if budget <= 0 {
		budget = s.defaultBudget
	}

	globalEntries, err := s.ReadActive(ctx, ReadActiveRequest{
		Layer:      ports.KnowledgeLayerGlobal,
		ScopeID:    acct,
		Limit:      ports.MaxPageLimit,
		GuestTurn:  req.GuestTurn,
		AudienceID: req.AudienceID,
	})
	if err != nil {
		return ContextBundle{}, err
	}
	agentEntries, err := s.ReadActive(ctx, ReadActiveRequest{
		Layer:      ports.KnowledgeLayerAgent,
		ScopeID:    botID,
		Limit:      ports.MaxPageLimit,
		GuestTurn:  req.GuestTurn,
		AudienceID: req.AudienceID,
	})
	if err != nil {
		return ContextBundle{}, err
	}

	seenTaskScopes := make(map[string]struct{}, len(req.TaskScopes))
	var taskEntries []ports.KnowledgeEntry
	for _, rawScope := range req.TaskScopes {
		ts, scopeErr := normalizeScope(acct, ports.KnowledgeLayerTask, rawScope)
		if scopeErr != nil {
			return ContextBundle{}, scopeErr
		}
		if _, dup := seenTaskScopes[ts]; dup {
			continue
		}
		seenTaskScopes[ts] = struct{}{}
		entries, listErr := s.ReadActive(ctx, ReadActiveRequest{
			Layer:      ports.KnowledgeLayerTask,
			ScopeID:    ts,
			Limit:      ports.MaxPageLimit,
			GuestTurn:  req.GuestTurn,
			AudienceID: req.AudienceID,
		})
		if listErr != nil {
			return ContextBundle{}, listErr
		}
		taskEntries = append(taskEntries, entries...)
	}

	sortEntriesDeterministic(globalEntries)
	sortEntriesDeterministic(agentEntries)
	sortEntriesDeterministic(taskEntries)

	bundle := ContextBundle{BudgetBytes: budget}
	appendWithinBudget := func(dst *[]ports.KnowledgeEntry, src []ports.KnowledgeEntry) {
		for _, e := range src {
			size := len(e.Title) + len(e.Key) + len(e.Content)
			if bundle.TotalBytes+size > budget {
				bundle.Truncated = true
				continue
			}
			*dst = append(*dst, e)
			bundle.TotalBytes += size
		}
	}

	appendWithinBudget(&bundle.Global, globalEntries)
	appendWithinBudget(&bundle.Agent, agentEntries)
	appendWithinBudget(&bundle.Task, taskEntries)

	span.SetStatus(codes.Ok, "ok")
	return bundle, nil
}

// Write creates or updates a layered knowledge entry using optimistic baseRev
// concurrency, enforcing tenant scoping, guest-turn isolation, tainted-write
// policy/approval gating, global_knowledge proposal defaults, idempotent secret
// scrubbing, revision journaling, and Learning Update report-back emission.
func (s *Service) Write(ctx context.Context, req WriteRequest) (WriteResult, error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.write")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return WriteResult{}, err
	}
	if req.BaseRev < 0 {
		return WriteResult{}, fmt.Errorf("%w: baseRev must be non-negative", ErrInvalidInput)
	}
	if len(req.Content) > s.maxContentBytes {
		return WriteResult{}, ErrContentTooLarge
	}

	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return WriteResult{}, err
	}
	if !req.Layer.Valid() {
		return WriteResult{}, fmt.Errorf("%w: invalid layer %q", ErrInvalidInput, req.Layer)
	}
	normScope, err := normalizeScope(acct, req.Layer, req.ScopeID)
	if err != nil {
		return WriteResult{}, err
	}
	normKey, err := validateKey(req.Key)
	if err != nil {
		return WriteResult{}, err
	}
	if err := validateOptionalChar26("entry_id", req.EntryID); err != nil {
		return WriteResult{}, err
	}
	if err := validateOptionalChar26("source_bot_id", req.SourceBotID); err != nil {
		return WriteResult{}, err
	}
	botID := firstNonEmpty(strings.TrimSpace(req.SourceBotID), actorBotID(req.Actor, req.Layer, normScope))

	if err := enforceGuestWrite(req.Layer, normKey, req.Actor); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "guest_read_only")
		s.logEvent(ctx, acct, botID, req.Actor.RunID, "guest_denied")
		return WriteResult{}, err
	}

	tainted := s.resolveTainted(ctx, req.Actor)
	toolName := ToolKnowledgeWrite
	if req.ForceProposed {
		toolName = ToolKnowledgePropose
	}
	if tainted && !req.Actor.PolicyApproved {
		if err := s.enforceTaintedPolicy(ctx, acct, req.Layer, normScope, normKey, toolName, req.Actor); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "policy_denied")
			s.logEvent(ctx, acct, botID, req.Actor.RunID, "taint_escalated_denied")
			return WriteResult{}, err
		}
	}

	scrubbedContent := s.Scrub(req.Content)
	scrubbedTitle := strings.TrimSpace(s.Scrub(req.Title))
	if scrubbedTitle == "" {
		scrubbedTitle = normKey
	}
	if len(scrubbedTitle) > maxTitleBytes {
		scrubbedTitle = sliceUTF8Bytes(scrubbedTitle, maxTitleBytes)
	}
	scrubbedSummary := strings.TrimSpace(s.Scrub(req.Summary))
	if scrubbedSummary == "" {
		if req.ForceProposed {
			scrubbedSummary = "proposed knowledge update"
		} else {
			scrubbedSummary = "updated knowledge entry"
		}
	}
	if len(scrubbedSummary) > maxSummaryBytes {
		scrubbedSummary = sliceUTF8Bytes(scrubbedSummary, maxSummaryBytes)
	}

	status, err := resolveWriteStatus(req, tainted)
	if err != nil {
		return WriteResult{}, err
	}

	idemOp := "write"
	if req.ForceProposed {
		idemOp = "propose"
	}
	fp := requestFingerprint(idemOp, acct, string(req.Layer), normScope, normKey, scrubbedTitle, scrubbedContent, scrubbedSummary, string(status), botID, fmt.Sprintf("%d", req.BaseRev))
	if cached, hit, idemErr := s.checkIdempotency(acct, idemOp, req.IdempotencyKey, fp); idemErr != nil {
		return WriteResult{}, idemErr
	} else if hit {
		return cached, nil
	}

	var (
		saved      ports.KnowledgeEntry
		beforePtr  *string
		revisionID = newULID(s.clock)
		actorLabel = req.Actor.Label()
		runIDPtr   = optionalChar26Ptr(req.Actor.RunID)
		botIDPtr   = optionalChar26Ptr(botID)
	)

	execFn := func(txCtx context.Context) error {
		var (
			existing   ports.KnowledgeEntry
			hasCurrent bool
		)
		if req.EntryID != "" {
			e, getErr := s.repo.Get(txCtx, req.EntryID)
			if getErr == nil {
				existing = e
				hasCurrent = true
			} else if !errors.Is(getErr, ports.ErrNotFound) {
				return getErr
			}
		} else {
			e, getErr := s.repo.GetByKey(txCtx, req.Layer, normScope, normKey)
			if getErr == nil {
				existing = e
				hasCurrent = true
			} else if !errors.Is(getErr, ports.ErrNotFound) {
				return getErr
			}
		}

		if req.BaseRev == 0 {
			if hasCurrent {
				return &ConflictError{
					EntryID:        existing.ID,
					Layer:          req.Layer,
					ScopeID:        normScope,
					Key:            normKey,
					BaseRev:        0,
					CurrentRev:     existing.Rev,
					CurrentContent: s.Scrub(existing.Content),
				}
			}
		} else {
			if !hasCurrent {
				return &ConflictError{
					EntryID:    req.EntryID,
					Layer:      req.Layer,
					ScopeID:    normScope,
					Key:        normKey,
					BaseRev:    req.BaseRev,
					CurrentRev: 0,
				}
			}
			if existing.Rev != req.BaseRev {
				return &ConflictError{
					EntryID:        existing.ID,
					Layer:          req.Layer,
					ScopeID:        normScope,
					Key:            normKey,
					BaseRev:        req.BaseRev,
					CurrentRev:     existing.Rev,
					CurrentContent: s.Scrub(existing.Content),
				}
			}
			b := s.Scrub(existing.Content)
			beforePtr = &b
		}

		entry := ports.KnowledgeEntry{
			ID:          existing.ID,
			AccountID:   acct,
			Layer:       req.Layer,
			ScopeID:     normScope,
			Key:         normKey,
			Title:       scrubbedTitle,
			Content:     scrubbedContent,
			Status:      status,
			SourceRunID: runIDPtr,
			SourceBotID: botIDPtr,
			UpdatedBy:   actorLabel,
		}
		if req.BaseRev == 0 && req.EntryID != "" {
			entry.ID = req.EntryID
		}
		if status == ports.KnowledgeStatusActive && req.Actor.Kind == ActorPerson {
			entry.ApprovedBy = optionalChar26Ptr(req.Actor.ID)
		}

		revMeta := ports.KnowledgeRevision{
			ID:      revisionID,
			Summary: scrubbedSummary,
			RunID:   runIDPtr,
			Actor:   actorLabel,
		}

		updated, putErr := s.repo.PutIfRev(txCtx, entry, req.BaseRev, revMeta)
		if putErr != nil {
			if errors.Is(putErr, ports.ErrConflict) {
				if latest, gErr := s.repo.GetByKey(txCtx, req.Layer, normScope, normKey); gErr == nil {
					return &ConflictError{
						EntryID:        latest.ID,
						Layer:          req.Layer,
						ScopeID:        normScope,
						Key:            normKey,
						BaseRev:        req.BaseRev,
						CurrentRev:     latest.Rev,
						CurrentContent: s.Scrub(latest.Content),
					}
				}
				return &ConflictError{
					EntryID: entry.ID,
					Layer:   req.Layer,
					ScopeID: normScope,
					Key:     normKey,
					BaseRev: req.BaseRev,
				}
			}
			return putErr
		}
		saved = s.scrubEntry(updated)
		return nil
	}

	if err := s.runInTx(ctx, execFn); err != nil {
		outcome := "write_error"
		if errors.Is(err, ErrConflict) {
			outcome = "write_conflict"
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		s.logEvent(ctx, acct, botID, req.Actor.RunID, outcome)
		return WriteResult{}, err
	}

	evType := EventTypeUpdated
	if saved.Status == ports.KnowledgeStatusProposed {
		evType = EventTypeProposed
	}
	update := BuildLearningUpdate(LearningUpdateInput{
		EventType:  evType,
		Entry:      saved,
		RevisionID: revisionID,
		Before:     beforePtr,
		Summary:    scrubbedSummary,
		RunID:      strings.TrimSpace(req.Actor.RunID),
		BotID:      botID,
		Actor:      actorLabel,
		Scrub:      s.Scrub,
		CreatedAt:  s.nowUTC(),
	})

	s.emitUpdate(ctx, update)
	res := WriteResult{
		Entry:          saved,
		RevisionID:     revisionID,
		LearningUpdate: update,
	}
	s.storeIdempotency(acct, idemOp, req.IdempotencyKey, fp, res)

	span.SetAttributes(
		attribute.String("layer", string(saved.Layer)),
		attribute.String("status", string(saved.Status)),
		attribute.Int64("rev", saved.Rev),
	)
	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, acct, botID, req.Actor.RunID, string(evType))
	return res, nil
}

// Propose creates or updates a knowledge entry strictly in `proposed` status
// awaiting admin/owner approval.
func (s *Service) Propose(ctx context.Context, req ProposeRequest) (WriteResult, error) {
	summary := strings.TrimSpace(req.Rationale)
	if summary == "" {
		summary = "proposed learning update"
	} else {
		summary = "proposal: " + summary
	}
	return s.Write(ctx, WriteRequest{
		EntryID:           req.EntryID,
		Layer:             req.Layer,
		ScopeID:           req.ScopeID,
		Key:               req.Key,
		Title:             req.Title,
		Content:           req.Content,
		Summary:           summary,
		BaseRev:           req.BaseRev,
		Status:            ports.KnowledgeStatusProposed,
		ForceProposed:     true,
		AllowDirectGlobal: false,
		Actor:             req.Actor,
		IdempotencyKey:    req.IdempotencyKey,
	})
}

// ApproveProposal transitions a `proposed` entry to `active` under optimistic
// concurrency on ExpectedRev, recording ApprovedBy and emitting a Learning Update.
func (s *Service) ApproveProposal(ctx context.Context, req ApproveRequest) (WriteResult, error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.approve_proposal")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return WriteResult{}, err
	}
	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return WriteResult{}, err
	}
	if req.Actor.GuestTurn {
		return WriteResult{}, ErrReadOnlyGuestTurn
	}
	if s.resolveTainted(ctx, req.Actor) {
		s.logEvent(ctx, acct, req.Actor.ID, req.Actor.RunID, "tainted_approval_denied")
		return WriteResult{}, fmt.Errorf("%w: untrusted run cannot approve knowledge proposals", ErrPolicyDenied)
	}
	entryID := strings.TrimSpace(req.EntryID)
	approverID := strings.TrimSpace(req.ApproverID)
	if approverID == "" {
		approverID = strings.TrimSpace(req.Actor.ID)
	}
	if entryID == "" || approverID == "" || req.ExpectedRev < 1 {
		return WriteResult{}, fmt.Errorf("%w: entry_id, approver_id, and expected_rev >= 1 are required", ErrInvalidInput)
	}
	if err := validateOptionalChar26("approver_id", approverID); err != nil {
		return WriteResult{}, err
	}

	fp := requestFingerprint("approve", acct, entryID, approverID, fmt.Sprintf("%d", req.ExpectedRev))
	if cached, hit, idemErr := s.checkIdempotency(acct, "approve", req.IdempotencyKey, fp); idemErr != nil {
		return WriteResult{}, idemErr
	} else if hit {
		return cached, nil
	}

	var (
		beforeContent string
		approved      ports.KnowledgeEntry
		revisionID    string
	)
	err = s.runInTx(ctx, func(txCtx context.Context) error {
		cur, getErr := s.repo.Get(txCtx, entryID)
		if getErr != nil {
			return getErr
		}
		beforeContent = s.Scrub(cur.Content)
		if cur.Status != ports.KnowledgeStatusProposed || cur.Rev != req.ExpectedRev {
			return &ConflictError{
				EntryID:        cur.ID,
				Layer:          cur.Layer,
				ScopeID:        cur.ScopeID,
				Key:            cur.Key,
				BaseRev:        req.ExpectedRev,
				CurrentRev:     cur.Rev,
				CurrentContent: beforeContent,
			}
		}
		updated, appErr := s.repo.ApproveProposal(txCtx, entryID, approverID, req.ExpectedRev)
		if appErr != nil {
			if errors.Is(appErr, ports.ErrConflict) {
				return &ConflictError{
					EntryID:        cur.ID,
					Layer:          cur.Layer,
					ScopeID:        cur.ScopeID,
					Key:            cur.Key,
					BaseRev:        req.ExpectedRev,
					CurrentRev:     cur.Rev,
					CurrentContent: beforeContent,
				}
			}
			return appErr
		}
		approved = s.scrubEntry(updated)
		revisionID = s.findRevisionID(txCtx, approved.ID, approved.Rev)
		return nil
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "approve_error")
		s.logEvent(ctx, acct, "", req.Actor.RunID, "approve_error")
		return WriteResult{}, err
	}

	update := BuildLearningUpdate(LearningUpdateInput{
		EventType:  EventTypeApproved,
		Entry:      approved,
		RevisionID: revisionID,
		Before:     &beforeContent,
		Summary:    "proposal approved",
		RunID:      derefString(approved.SourceRunID),
		BotID:      derefString(approved.SourceBotID),
		Actor:      approverID,
		Scrub:      s.Scrub,
		CreatedAt:  s.nowUTC(),
	})
	s.emitUpdate(ctx, update)

	res := WriteResult{
		Entry:          approved,
		RevisionID:     revisionID,
		LearningUpdate: update,
	}
	s.storeIdempotency(acct, "approve", req.IdempotencyKey, fp, res)
	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, acct, derefString(approved.SourceBotID), derefString(approved.SourceRunID), EventTypeApproved)
	return res, nil
}

// RejectProposal transitions a `proposed` entry to `rejected` under optimistic
// concurrency on ExpectedRev, scrubbing reason before persistence.
func (s *Service) RejectProposal(ctx context.Context, req RejectRequest) (WriteResult, error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.reject_proposal")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return WriteResult{}, err
	}
	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return WriteResult{}, err
	}
	if req.Actor.GuestTurn {
		return WriteResult{}, ErrReadOnlyGuestTurn
	}
	if s.resolveTainted(ctx, req.Actor) {
		return WriteResult{}, fmt.Errorf("%w: untrusted run cannot reject knowledge proposals", ErrPolicyDenied)
	}
	entryID := strings.TrimSpace(req.EntryID)
	reviewerID := strings.TrimSpace(req.ReviewerID)
	if reviewerID == "" {
		reviewerID = strings.TrimSpace(req.Actor.ID)
	}
	if entryID == "" || reviewerID == "" || req.ExpectedRev < 1 {
		return WriteResult{}, fmt.Errorf("%w: entry_id, reviewer_id, and expected_rev >= 1 are required", ErrInvalidInput)
	}
	if err := validateOptionalChar26("reviewer_id", reviewerID); err != nil {
		return WriteResult{}, err
	}

	scrubbedReason := strings.TrimSpace(s.Scrub(req.Reason))
	if len(scrubbedReason) > maxSummaryBytes {
		scrubbedReason = sliceUTF8Bytes(scrubbedReason, maxSummaryBytes)
	}

	fp := requestFingerprint("reject", acct, entryID, reviewerID, scrubbedReason, fmt.Sprintf("%d", req.ExpectedRev))
	if cached, hit, idemErr := s.checkIdempotency(acct, "reject", req.IdempotencyKey, fp); idemErr != nil {
		return WriteResult{}, idemErr
	} else if hit {
		return cached, nil
	}

	var (
		beforeContent string
		rejected      ports.KnowledgeEntry
		revisionID    string
	)
	err = s.runInTx(ctx, func(txCtx context.Context) error {
		cur, getErr := s.repo.Get(txCtx, entryID)
		if getErr != nil {
			return getErr
		}
		beforeContent = s.Scrub(cur.Content)
		if cur.Status != ports.KnowledgeStatusProposed || cur.Rev != req.ExpectedRev {
			return &ConflictError{
				EntryID:        cur.ID,
				Layer:          cur.Layer,
				ScopeID:        cur.ScopeID,
				Key:            cur.Key,
				BaseRev:        req.ExpectedRev,
				CurrentRev:     cur.Rev,
				CurrentContent: beforeContent,
			}
		}
		updated, rejErr := s.repo.RejectProposal(txCtx, entryID, reviewerID, req.ExpectedRev, scrubbedReason)
		if rejErr != nil {
			if errors.Is(rejErr, ports.ErrConflict) {
				return &ConflictError{
					EntryID:        cur.ID,
					Layer:          cur.Layer,
					ScopeID:        cur.ScopeID,
					Key:            cur.Key,
					BaseRev:        req.ExpectedRev,
					CurrentRev:     cur.Rev,
					CurrentContent: beforeContent,
				}
			}
			return rejErr
		}
		rejected = s.scrubEntry(updated)
		revisionID = s.findRevisionID(txCtx, rejected.ID, rejected.Rev)
		return nil
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "reject_error")
		s.logEvent(ctx, acct, "", req.Actor.RunID, "reject_error")
		return WriteResult{}, err
	}

	summary := "proposal rejected"
	if scrubbedReason != "" {
		summary = "proposal rejected: " + scrubbedReason
	}
	update := BuildLearningUpdate(LearningUpdateInput{
		EventType:  EventTypeRejected,
		Entry:      rejected,
		RevisionID: revisionID,
		Before:     &beforeContent,
		Summary:    summary,
		RunID:      derefString(rejected.SourceRunID),
		BotID:      derefString(rejected.SourceBotID),
		Actor:      reviewerID,
		Scrub:      s.Scrub,
		CreatedAt:  s.nowUTC(),
	})
	s.emitUpdate(ctx, update)

	res := WriteResult{
		Entry:          rejected,
		RevisionID:     revisionID,
		LearningUpdate: update,
	}
	s.storeIdempotency(acct, "reject", req.IdempotencyKey, fp, res)
	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, acct, derefString(rejected.SourceBotID), derefString(rejected.SourceRunID), EventTypeRejected)
	return res, nil
}

// Promote copies a validated knowledge entry from agent_knowledge or
// task_knowledge into targetLayer (typically global_knowledge, where it enters
// `proposed` status awaiting admin/owner approval).
func (s *Service) Promote(ctx context.Context, req PromoteRequest) (WriteResult, error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.promote")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return WriteResult{}, err
	}
	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return WriteResult{}, err
	}
	if req.Actor.GuestTurn {
		return WriteResult{}, ErrReadOnlyGuestTurn
	}
	sourceID := strings.TrimSpace(req.SourceID)
	if sourceID == "" {
		return WriteResult{}, fmt.Errorf("%w: source_id is required", ErrInvalidInput)
	}
	if !req.TargetLayer.Valid() {
		return WriteResult{}, fmt.Errorf("%w: invalid target layer %q", ErrInvalidInput, req.TargetLayer)
	}
	normTargetScope, err := normalizeScope(acct, req.TargetLayer, req.TargetScopeID)
	if err != nil {
		return WriteResult{}, err
	}

	tainted := s.resolveTainted(ctx, req.Actor)
	if tainted && !req.Actor.PolicyApproved {
		if err := s.enforceTaintedPolicy(ctx, acct, req.TargetLayer, normTargetScope, sourceID, "knowledge_promote", req.Actor); err != nil {
			return WriteResult{}, err
		}
	}

	actorLabel := req.Actor.Label()
	fp := requestFingerprint("promote", acct, sourceID, string(req.TargetLayer), normTargetScope, actorLabel)
	if cached, hit, idemErr := s.checkIdempotency(acct, "promote", req.IdempotencyKey, fp); idemErr != nil {
		return WriteResult{}, idemErr
	} else if hit {
		return cached, nil
	}

	var (
		src        ports.KnowledgeEntry
		promoted   ports.KnowledgeEntry
		beforePtr  *string
		revisionID string
	)
	err = s.runInTx(ctx, func(txCtx context.Context) error {
		var getErr error
		src, getErr = s.repo.Get(txCtx, sourceID)
		if getErr != nil {
			return getErr
		}
		if src.Status == ports.KnowledgeStatusRejected || src.Status == ports.KnowledgeStatusArchived {
			return fmt.Errorf("%w: cannot promote %s entry", ErrInvalidInput, src.Status)
		}
		if src.Layer == req.TargetLayer && src.ScopeID == normTargetScope {
			return fmt.Errorf("%w: source and target layer/scope are identical", ErrInvalidInput)
		}
		if existingTarget, tgtErr := s.repo.GetByKey(txCtx, req.TargetLayer, normTargetScope, src.Key); tgtErr == nil {
			b := s.Scrub(existingTarget.Content)
			beforePtr = &b
		} else if !errors.Is(tgtErr, ports.ErrNotFound) {
			return tgtErr
		}

		resEntry, promErr := s.repo.Promote(txCtx, sourceID, req.TargetLayer, normTargetScope, actorLabel)
		if promErr != nil {
			return promErr
		}
		promoted = s.scrubEntry(resEntry)
		revisionID = s.findRevisionID(txCtx, promoted.ID, promoted.Rev)
		return nil
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "promote_error")
		s.logEvent(ctx, acct, req.Actor.ID, req.Actor.RunID, "promote_error")
		return WriteResult{}, err
	}

	evType := EventTypeUpdated
	if promoted.Status == ports.KnowledgeStatusProposed {
		evType = EventTypeProposed
	}
	summary := fmt.Sprintf("promoted from %s:%s", src.Layer, src.ID)
	update := BuildLearningUpdate(LearningUpdateInput{
		EventType:  evType,
		Entry:      promoted,
		RevisionID: revisionID,
		Before:     beforePtr,
		Summary:    summary,
		RunID:      firstNonEmpty(strings.TrimSpace(req.Actor.RunID), derefString(promoted.SourceRunID)),
		BotID:      firstNonEmpty(actorBotID(req.Actor, promoted.Layer, promoted.ScopeID), derefString(promoted.SourceBotID)),
		Actor:      actorLabel,
		Scrub:      s.Scrub,
		CreatedAt:  s.nowUTC(),
	})
	s.emitUpdate(ctx, update)

	res := WriteResult{
		Entry:          promoted,
		RevisionID:     revisionID,
		LearningUpdate: update,
	}
	s.storeIdempotency(acct, "promote", req.IdempotencyKey, fp, res)
	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, acct, update.BotID, update.RunID, "promote_"+string(promoted.Status))
	return res, nil
}

// ListRevisions returns revision history for entryID within the caller's tenant.
func (s *Service) ListRevisions(ctx context.Context, entryID string, opts ports.ListOpts) (ports.Page[ports.KnowledgeRevision], error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.list_revisions")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return ports.Page[ports.KnowledgeRevision]{}, err
	}
	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return ports.Page[ports.KnowledgeRevision]{}, err
	}
	id := strings.TrimSpace(entryID)
	if id == "" {
		return ports.Page[ports.KnowledgeRevision]{}, ErrNotFound
	}
	// Verify entry exists in caller's tenant so cross-tenant queries always return ErrNotFound.
	if _, err := s.repo.Get(ctx, id); err != nil {
		return ports.Page[ports.KnowledgeRevision]{}, err
	}
	page, err := s.repo.ListRevisions(ctx, id, opts)
	if err != nil {
		return ports.Page[ports.KnowledgeRevision]{}, err
	}
	items := make([]ports.KnowledgeRevision, 0, len(page.Items))
	for _, r := range page.Items {
		if r.AccountID != acct {
			continue
		}
		if r.Before != nil {
			b := s.Scrub(*r.Before)
			r.Before = &b
		}
		r.After = s.Scrub(r.After)
		r.Summary = s.Scrub(r.Summary)
		items = append(items, r)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Rev != items[j].Rev {
			return items[i].Rev > items[j].Rev
		}
		return items[i].ID > items[j].ID
	})
	page.Items = items
	span.SetStatus(codes.Ok, "ok")
	return page, nil
}

// Undo rolls back an entry to req.TargetRev (or undoes req.UndoRevisionID /
// archives a rev-1 creation when TargetRev == 0), preserving full revision
// history and emitting a Learning Update card.
func (s *Service) Undo(ctx context.Context, req UndoRequest) (WriteResult, error) {
	ctx, span := s.tracer.Start(ctx, "knowledge.undo")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return WriteResult{}, err
	}
	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return WriteResult{}, err
	}
	if req.Actor.GuestTurn {
		return WriteResult{}, ErrReadOnlyGuestTurn
	}
	entryID := strings.TrimSpace(req.EntryID)
	if entryID == "" {
		return WriteResult{}, ErrNotFound
	}
	if req.TargetRev < 0 {
		return WriteResult{}, fmt.Errorf("%w: target_rev must be >= 0", ErrInvalidInput)
	}

	tainted := s.resolveTainted(ctx, req.Actor)
	if tainted && !req.Actor.PolicyApproved {
		if err := s.enforceTaintedPolicy(ctx, acct, "", "", entryID, "knowledge_undo", req.Actor); err != nil {
			return WriteResult{}, err
		}
	}

	actorLabel := req.Actor.Label()
	fp := requestFingerprint("undo", acct, entryID, fmt.Sprintf("%d", req.TargetRev), req.UndoRevisionID, fmt.Sprintf("%d", req.ExpectedRev), actorLabel)
	if cached, hit, idemErr := s.checkIdempotency(acct, "undo", req.IdempotencyKey, fp); idemErr != nil {
		return WriteResult{}, idemErr
	} else if hit {
		return cached, nil
	}

	var (
		beforeContent string
		restored      ports.KnowledgeEntry
		revisionID    string
		summary       string
	)
	err = s.runInTx(ctx, func(txCtx context.Context) error {
		cur, getErr := s.repo.Get(txCtx, entryID)
		if getErr != nil {
			return getErr
		}
		beforeContent = s.Scrub(cur.Content)
		if req.ExpectedRev > 0 && cur.Rev != req.ExpectedRev {
			return &ConflictError{
				EntryID:        cur.ID,
				Layer:          cur.Layer,
				ScopeID:        cur.ScopeID,
				Key:            cur.Key,
				BaseRev:        req.ExpectedRev,
				CurrentRev:     cur.Rev,
				CurrentContent: beforeContent,
			}
		}

		targetRev := req.TargetRev
		archiveCreation := req.ArchiveOnRev1 && targetRev == 0
		if targetRev == 0 && strings.TrimSpace(req.UndoRevisionID) != "" {
			revRow, found, revErr := s.findRevisionByID(txCtx, entryID, strings.TrimSpace(req.UndoRevisionID))
			if revErr != nil {
				return revErr
			}
			if !found {
				return ErrNotFound
			}
			if revRow.Before == nil || revRow.Rev <= 1 {
				archiveCreation = true
			} else {
				targetRev = revRow.Rev - 1
			}
		}

		if archiveCreation {
			revID := newULID(s.clock)
			summary = "undo creation (archived)"
			cur.Content = ""
			cur.Status = ports.KnowledgeStatusArchived
			cur.UpdatedBy = actorLabel
			updated, putErr := s.repo.PutIfRev(txCtx, cur, cur.Rev, ports.KnowledgeRevision{
				ID:      revID,
				Summary: summary,
				RunID:   optionalChar26Ptr(req.Actor.RunID),
				Actor:   actorLabel,
			})
			if putErr != nil {
				return putErr
			}
			restored = s.scrubEntry(updated)
			revisionID = revID
			return nil
		}

		if targetRev < 1 {
			return fmt.Errorf("%w: target_rev >= 1 or undo_revision_id is required", ErrInvalidInput)
		}

		updated, undoErr := s.repo.Undo(txCtx, entryID, targetRev, actorLabel)
		if undoErr != nil {
			return undoErr
		}
		restored = s.scrubEntry(updated)
		revisionID = s.findRevisionID(txCtx, restored.ID, restored.Rev)
		summary = fmt.Sprintf("undo to rev %d", targetRev)
		return nil
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "undo_error")
		s.logEvent(ctx, acct, req.Actor.ID, req.Actor.RunID, "undo_error")
		return WriteResult{}, err
	}

	update := BuildLearningUpdate(LearningUpdateInput{
		EventType:  EventTypeRolledBack,
		Entry:      restored,
		RevisionID: revisionID,
		Before:     &beforeContent,
		Summary:    summary,
		RunID:      strings.TrimSpace(req.Actor.RunID),
		BotID:      derefString(restored.SourceBotID),
		Actor:      actorLabel,
		Scrub:      s.Scrub,
		CreatedAt:  s.nowUTC(),
	})
	s.emitUpdate(ctx, update)

	res := WriteResult{
		Entry:          restored,
		RevisionID:     revisionID,
		LearningUpdate: update,
	}
	s.storeIdempotency(acct, "undo", req.IdempotencyKey, fp, res)
	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, acct, update.BotID, update.RunID, EventTypeRolledBack)
	return res, nil
}

// UndoFromHandle executes one-click rollback directly from a LearningUpdate's
// UndoHandle (restoring TargetRev when >= 1, or archiving a rev-1 creation).
func (s *Service) UndoFromHandle(ctx context.Context, handle UndoHandle, actor Actor) (WriteResult, error) {
	return s.Undo(ctx, UndoRequest{
		EntryID:        handle.EntryID,
		TargetRev:      handle.TargetRev,
		UndoRevisionID: handle.RevisionID,
		ArchiveOnRev1:  handle.TargetRev == 0,
		Actor:          actor,
	})
}

// Delete removes a tenant-scoped knowledge entry (refused on guest turns or tainted runs).
func (s *Service) Delete(ctx context.Context, id string, actor Actor) error {
	ctx, span := s.tracer.Start(ctx, "knowledge.delete")
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return err
	}
	ctx, acct, err := s.resolveAccount(ctx)
	if err != nil {
		return err
	}
	if actor.GuestTurn {
		return ErrReadOnlyGuestTurn
	}
	if s.resolveTainted(ctx, actor) && !actor.PolicyApproved {
		if err := s.enforceTaintedPolicy(ctx, acct, "", "", strings.TrimSpace(id), "knowledge_delete", actor); err != nil {
			return err
		}
	}
	if err := s.repo.Delete(ctx, strings.TrimSpace(id)); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "delete_error")
		return err
	}
	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, acct, actor.ID, actor.RunID, "delete_ok")
	return nil
}

// --- Internal helpers ---

func (s *Service) runInTx(ctx context.Context, fn func(context.Context) error) error {
	if s.tx != nil {
		return s.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (s *Service) resolveAccount(ctx context.Context) (context.Context, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if id, ok := ports.AccountFromContext(ctx); ok {
		return ctx, id, nil
	}
	if s.defaultAccountID != "" {
		return ports.WithAccount(ctx, s.defaultAccountID), s.defaultAccountID, nil
	}
	return ctx, "", ports.ErrMissingAccount
}

func (s *Service) resolveTainted(ctx context.Context, actor Actor) bool {
	if actor.Tainted {
		return true
	}
	if s.taintChecker == nil || strings.TrimSpace(actor.RunID) == "" {
		return false
	}
	tainted, err := s.taintChecker.Tainted(ctx, actor.RunID)
	if err != nil {
		// Fail closed on taint lookup errors.
		return true
	}
	return tainted
}

func (s *Service) enforceTaintedPolicy(
	ctx context.Context,
	accountID string,
	layer ports.KnowledgeLayer,
	scopeID, key, toolName string,
	actor Actor,
) error {
	target := strings.Trim(fmt.Sprintf("%s/%s/%s", layer, scopeID, key), "/")
	if s.policy == nil {
		return &ApprovalRequiredError{
			Tool:   toolName,
			Target: target,
			Decision: ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    ports.ActionKindChange,
				Step:    "taint",
				Reason:  "untrusted_context_escalation",
			},
		}
	}

	rawArgs, _ := json.Marshal(map[string]any{
		"layer": string(layer),
		"scope": scopeID,
		"key":   key,
	})
	mode := actor.PolicyMode
	if mode == "" {
		mode = ports.PolicyModeAsk
	}
	origin := strings.TrimSpace(actor.Origin)
	if origin == "" {
		origin = "user"
	}
	botID := actorBotID(actor, layer, scopeID)
	call := ports.ToolCall{
		ID:        "kn_" + newULID(s.clock),
		Name:      toolName,
		Arguments: rawArgs,
	}
	req := ports.PolicyRequest{
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: actor.ConversationID,
		RunID:          actor.RunID,
		Origin:         origin,
		Mode:           mode,
		Tainted:        true,
		Target:         target,
		Kind:           ports.ActionKindChange,
		Call:           call,
	}

	dec, err := s.policy.Decide(ctx, req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPolicyDenied, err)
	}
	// Defense in depth: tainted knowledge writes must NEVER silently auto-allow.
	if dec.Outcome == ports.PolicyOutcomeAllow {
		dec = ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindChange,
			Step:    "taint",
			Reason:  "untrusted_context_escalation",
		}
	}
	if s.auditWriter != nil {
		if auditErr := s.auditWriter.RecordDecision(ctx, req, dec); auditErr != nil {
			return fmt.Errorf("%w: audit write failed: %v", ErrPolicyDenied, auditErr)
		}
	}

	switch dec.Outcome {
	case ports.PolicyOutcomeDeny:
		return fmt.Errorf("%w: %s", ErrPolicyDenied, dec.Reason)
	case ports.PolicyOutcomeAsk:
		if s.approvals == nil {
			return &ApprovalRequiredError{
				Tool:     toolName,
				Target:   target,
				Decision: dec,
			}
		}
		ans, awaitErr := s.approvals.Await(ctx, ports.ApprovalRequest{
			ID:             "appr_kn_" + newULID(s.clock),
			AccountID:      accountID,
			BotID:          botID,
			ConversationID: actor.ConversationID,
			RunID:          actor.RunID,
			Call:           call,
			Decision:       dec,
			Summary:        fmt.Sprintf("Approve tainted %s on %s", toolName, target),
		})
		if awaitErr != nil {
			return fmt.Errorf("%w: %v", ErrPolicyDenied, awaitErr)
		}
		if !ans.Allowed || (ans.Kind != "" && !ans.Kind.Allowed()) {
			return fmt.Errorf("%w: approval denied", ErrPolicyDenied)
		}
		return nil
	default:
		return ErrPolicyDenied
	}
}

func (s *Service) emitUpdate(ctx context.Context, update LearningUpdate) {
	if s.collector != nil {
		s.collector.Record(update)
	}
	ev := LearningEvent{
		Type:       update.EventType,
		AccountID:  update.AccountID,
		EntryID:    update.EntryID,
		Layer:      update.Layer,
		ScopeID:    update.ScopeID,
		Key:        update.Key,
		Rev:        update.Rev,
		Status:     update.Status,
		Summary:    update.Summary,
		RunID:      update.RunID,
		BotID:      update.BotID,
		Actor:      update.Actor,
		RevisionID: update.RevisionID,
		Update:     update,
		At:         update.CreatedAt,
	}
	if s.events != nil {
		_ = s.events.Emit(ctx, ev)
	}
	if s.bus != nil {
		if payload, err := json.Marshal(ev); err == nil {
			topic := ev.Type + "." + ev.AccountID
			_ = s.bus.Publish(ctx, topic, payload)
		}
	}
}

func (s *Service) findRevisionID(ctx context.Context, entryID string, rev int64) string {
	cursor := ""
	for {
		page, err := s.repo.ListRevisions(ctx, entryID, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return ""
		}
		for _, r := range page.Items {
			if r.Rev == rev {
				return r.ID
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return ""
}

func (s *Service) findRevisionByID(ctx context.Context, entryID, revID string) (ports.KnowledgeRevision, bool, error) {
	cursor := ""
	for {
		page, err := s.repo.ListRevisions(ctx, entryID, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return ports.KnowledgeRevision{}, false, err
		}
		for _, r := range page.Items {
			if r.ID == revID {
				return r, true, nil
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return ports.KnowledgeRevision{}, false, nil
}

func (s *Service) checkIdempotency(acct, op, key, fingerprint string) (WriteResult, bool, error) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return WriteResult{}, false, nil
	}
	ck := idempotencyCacheKey{accountID: acct, op: op, key: trimmed}
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	rec, ok := s.idemCache[ck]
	if !ok {
		return WriteResult{}, false, nil
	}
	if rec.fingerprint != fingerprint {
		return WriteResult{}, false, fmt.Errorf("%w: idempotency key reused with different payload", ErrConflict)
	}
	return rec.result, true, nil
}

func (s *Service) storeIdempotency(acct, op, key, fingerprint string, res WriteResult) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return
	}
	ck := idempotencyCacheKey{accountID: acct, op: op, key: trimmed}
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	if _, exists := s.idemCache[ck]; !exists {
		if len(s.idemOrder) >= maxIdempotencyEntries {
			evict := s.idemOrder[0]
			s.idemOrder = s.idemOrder[1:]
			delete(s.idemCache, evict)
		}
		s.idemOrder = append(s.idemOrder, ck)
	}
	s.idemCache[ck] = idempotencyRecord{
		fingerprint: fingerprint,
		result:      res,
	}
}

func (s *Service) scrubEntry(e ports.KnowledgeEntry) ports.KnowledgeEntry {
	e.Title = s.Scrub(e.Title)
	e.Content = s.Scrub(e.Content)
	return e
}

func (s *Service) nowUTC() time.Time {
	return s.clock.Now().UTC().Truncate(time.Microsecond)
}

func (s *Service) logEvent(ctx context.Context, accountID, botID, runID, outcome string) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, EventCapKnowledgeCore,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

// --- Validation, Scoping, Status, and Scrubbing Helpers ---

func resolveWriteStatus(req WriteRequest, tainted bool) (ports.KnowledgeStatus, error) {
	if req.ForceProposed {
		return ports.KnowledgeStatusProposed, nil
	}
	if req.Layer == ports.KnowledgeLayerGlobal {
		if req.Actor.Kind == ActorBot {
			if req.AllowDirectGlobal && !tainted {
				return ports.KnowledgeStatusActive, nil
			}
			// D-043 / AC-2: global_knowledge writes from agents default to proposed.
			return ports.KnowledgeStatusProposed, nil
		}
	}
	if req.Status != "" {
		if !req.Status.Valid() {
			return "", fmt.Errorf("%w: invalid status %q", ErrInvalidInput, req.Status)
		}
		return req.Status, nil
	}
	return ports.KnowledgeStatusActive, nil
}

func normalizeScope(accountID string, layer ports.KnowledgeLayer, raw string) (string, error) {
	if strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", ErrScopeViolation
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", ErrScopeViolation
		}
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > maxScopeBytes {
		return "", fmt.Errorf("%w: scope exceeds %d bytes", ErrScopeViolation, maxScopeBytes)
	}

	switch layer {
	case ports.KnowledgeLayerGlobal:
		if trimmed == "" || trimmed == accountID || strings.EqualFold(trimmed, "global") || strings.EqualFold(trimmed, "org") {
			return accountID, nil
		}
		return "", fmt.Errorf("%w: global_knowledge scope must match caller account", ErrScopeViolation)

	case ports.KnowledgeLayerAgent:
		if trimmed == "" || len(trimmed) > maxChar26Len {
			return "", fmt.Errorf("%w: agent_knowledge scope must be a valid bot_id", ErrScopeViolation)
		}
		for _, r := range trimmed {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
				continue
			}
			return "", fmt.Errorf("%w: invalid bot_id character in agent_knowledge scope", ErrScopeViolation)
		}
		return trimmed, nil

	case ports.KnowledgeLayerTask:
		if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") || strings.Contains(trimmed, "..") {
			return "", fmt.Errorf("%w: invalid task_knowledge scope", ErrScopeViolation)
		}
		for _, r := range trimmed {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == ':' || r == '/' {
				continue
			}
			return "", fmt.Errorf("%w: invalid character in task_knowledge scope", ErrScopeViolation)
		}
		return trimmed, nil

	default:
		return "", fmt.Errorf("%w: unsupported layer %q", ErrInvalidInput, layer)
	}
}

func validateKey(raw string) (string, error) {
	if strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: invalid key", ErrInvalidInput)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: key contains control characters", ErrInvalidInput)
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxKeyBytes {
		return "", fmt.Errorf("%w: key must be 1..%d bytes", ErrInvalidInput, maxKeyBytes)
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return "", fmt.Errorf("%w: key must not start or end with '/'", ErrInvalidInput)
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: invalid path segment in key", ErrInvalidInput)
		}
	}
	return trimmed, nil
}

func isAudienceKey(key string) bool {
	return strings.HasPrefix(key, AudienceKeyPrefix)
}

func extractAudienceSegment(key string) (string, bool) {
	if !isAudienceKey(key) {
		return "", false
	}
	rest := strings.TrimPrefix(key, AudienceKeyPrefix)
	seg, _, _ := strings.Cut(rest, "/")
	if seg == "" || seg == "." || seg == ".." {
		return "", false
	}
	for _, r := range seg {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			continue
		}
		return "", false
	}
	return seg, true
}

func enforceGuestWrite(layer ports.KnowledgeLayer, key string, actor Actor) error {
	if !actor.GuestTurn {
		return nil
	}
	if layer != ports.KnowledgeLayerAgent {
		return ErrReadOnlyGuestTurn
	}
	seg, ok := extractAudienceSegment(key)
	if !ok {
		return ErrReadOnlyGuestTurn
	}
	aud := strings.TrimSpace(actor.AudienceID)
	if aud == "" || seg != aud {
		return ErrReadOnlyGuestTurn
	}
	return nil
}

func visibleOnGuestTurn(entry ports.KnowledgeEntry, guestTurn bool, audienceID string) bool {
	if !guestTurn {
		return true
	}
	aud := strings.TrimSpace(audienceID)
	if entry.Layer == ports.KnowledgeLayerAgent {
		// Private agent_knowledge is hidden on guest turns; guests may only read
		// their own audience/<audience_id>/... partition.
		seg, ok := extractAudienceSegment(entry.Key)
		return ok && aud != "" && seg == aud
	}
	if isAudienceKey(entry.Key) {
		seg, ok := extractAudienceSegment(entry.Key)
		return ok && aud != "" && seg == aud
	}
	return true
}

func entryMatchesQuery(e ports.KnowledgeEntry, lowerQuery string) bool {
	return strings.Contains(strings.ToLower(e.Title), lowerQuery) ||
		strings.Contains(strings.ToLower(e.Key), lowerQuery) ||
		strings.Contains(strings.ToLower(e.Content), lowerQuery)
}

func sortEntriesDeterministic(entries []ports.KnowledgeEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ScopeID != entries[j].ScopeID {
			return entries[i].ScopeID < entries[j].ScopeID
		}
		if entries[i].Key != entries[j].Key {
			return entries[i].Key < entries[j].Key
		}
		return entries[i].ID < entries[j].ID
	})
}

func validateOptionalChar26(field, value string) error {
	if value == "" {
		return nil
	}
	if strings.TrimSpace(value) == "" || value != strings.TrimSpace(value) {
		return fmt.Errorf("%w: %s must not contain leading or trailing whitespace", ErrInvalidInput, field)
	}
	if len(value) > maxChar26Len {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidInput, field, maxChar26Len)
	}
	return nil
}

func optionalChar26Ptr(raw string) *string {
	v := strings.TrimSpace(raw)
	if v == "" || len(v) > maxChar26Len {
		return nil
	}
	return &v
}

func actorBotID(actor Actor, layer ports.KnowledgeLayer, scopeID string) string {
	if actor.Kind == ActorBot && strings.TrimSpace(actor.ID) != "" {
		return strings.TrimSpace(actor.ID)
	}
	if layer == ports.KnowledgeLayerAgent {
		return scopeID
	}
	return ""
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func checkCtx(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func requestFingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = io.WriteString(h, p)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sliceUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRightFunc(s[:cut], unicode.IsSpace)
}

// buildSecretScrubber builds a strictly idempotent secret redactor covering
// concrete named secrets (raw, URL-encoded, standard/URL base64), dynamic
// ports.SecretScrubber, telemetry.ScrubString patterns (PEM, Bearer, Basic,
// JWT, sk-, hugo_, ghp_, xox*, AIza, URL userinfo, inline KEY=value/KEY:value
// with escaped quotes), and sensitive HTTP headers while preserving existing
// [secret:<name>] and [REDACTED] placeholders across repeated passes.
func buildSecretScrubber(
	secrets []contextasm.NamedSecret,
	dynamic ports.SecretScrubber,
	custom func(string) string,
) func(string) string {
	type replacement struct {
		needle   string
		sentinel string
		label    string
	}
	var reps []replacement
	for idx, sec := range secrets {
		if sec.Value == "" {
			continue
		}
		name := strings.TrimSpace(sec.Name)
		if name == "" {
			name = "redacted"
		}
		label := "[secret:" + name + "]"
		sentinel := fmt.Sprintf("\x00HUGOKNSEC%d\x00", idx)
		reps = append(reps, replacement{needle: sec.Value, sentinel: sentinel, label: label})
		if len(sec.Value) >= 6 {
			if enc := url.QueryEscape(sec.Value); enc != sec.Value {
				reps = append(reps, replacement{needle: enc, sentinel: sentinel, label: label})
			}
			if b64 := base64.StdEncoding.EncodeToString([]byte(sec.Value)); b64 != sec.Value {
				reps = append(reps, replacement{needle: b64, sentinel: sentinel, label: label})
			}
			if b64url := base64.RawURLEncoding.EncodeToString([]byte(sec.Value)); b64url != sec.Value {
				reps = append(reps, replacement{needle: b64url, sentinel: sentinel, label: label})
			}
		}
	}
	slices.SortFunc(reps, func(a, b replacement) int {
		if len(a.needle) != len(b.needle) {
			return len(b.needle) - len(a.needle)
		}
		return strings.Compare(a.needle, b.needle)
	})

	var (
		hideReplacer    *strings.Replacer
		restoreReplacer *strings.Replacer
	)
	if len(reps) > 0 {
		hidePairs := make([]string, 0, len(reps)*2)
		restorePairs := make([]string, 0, len(reps)*2)
		seenSentinels := make(map[string]struct{}, len(reps))
		for _, r := range reps {
			hidePairs = append(hidePairs, r.needle, r.sentinel)
			if _, ok := seenSentinels[r.sentinel]; !ok {
				seenSentinels[r.sentinel] = struct{}{}
				restorePairs = append(restorePairs, r.sentinel, r.label)
			}
		}
		hideReplacer = strings.NewReplacer(hidePairs...)
		restoreReplacer = strings.NewReplacer(restorePairs...)
	}

	const redactedSentinel = "\x00HUGOKNRED\x00"

	return func(in string) string {
		if in == "" {
			return ""
		}
		out := in

		// Preserve existing [secret:<name>] and [REDACTED] tokens so repeated
		// scrub passes are strictly idempotent (never mutating [REDACTED] -> [REDACTED]]).
		var preserved []string
		out = reSecretPlaceholder.ReplaceAllStringFunc(out, func(m string) string {
			tok := fmt.Sprintf("\x00HUGOKNPRES%d\x00", len(preserved))
			preserved = append(preserved, m)
			return tok
		})
		out = strings.ReplaceAll(out, telemetry.RedactedPlaceholder, redactedSentinel)

		if hideReplacer != nil {
			out = hideReplacer.Replace(out)
		}
		if dynamic != nil {
			out = dynamic.ScrubString(out)
			out = strings.ReplaceAll(out, telemetry.RedactedPlaceholder, redactedSentinel)
		}
		if custom != nil {
			out = custom(out)
			out = strings.ReplaceAll(out, telemetry.RedactedPlaceholder, redactedSentinel)
		}

		out = telemetry.ScrubString(out, false)
		out = reHeaderSecret.ReplaceAllStringFunc(out, func(match string) string {
			parts := reHeaderSecret.FindStringSubmatch(match)
			if len(parts) < 6 {
				return telemetry.RedactedPlaceholder
			}
			prefix := parts[1] + parts[2]
			switch {
			case parts[3] != "":
				if parts[3] == `"`+redactedSentinel+`"` || parts[3] == `"`+telemetry.RedactedPlaceholder+`"` {
					return prefix + `"` + telemetry.RedactedPlaceholder + `"`
				}
				return prefix + `"` + telemetry.RedactedPlaceholder + `"`
			case parts[4] != "":
				return prefix + `'` + telemetry.RedactedPlaceholder + `'`
			default:
				val := strings.TrimSpace(parts[5])
				if val == redactedSentinel || val == telemetry.RedactedPlaceholder {
					return prefix + telemetry.RedactedPlaceholder
				}
				return prefix + telemetry.RedactedPlaceholder
			}
		})

		out = strings.ReplaceAll(out, redactedSentinel, telemetry.RedactedPlaceholder)
		if restoreReplacer != nil {
			out = restoreReplacer.Replace(out)
		}
		for i, orig := range preserved {
			out = strings.ReplaceAll(out, fmt.Sprintf("\x00HUGOKNPRES%d\x00", i), orig)
		}
		return out
	}
}

// --- Monotonic Crockford Base32 ULID generator (zero external deps) ---

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	ulidMu      sync.Mutex
	ulidLastMS  uint64
	ulidLastRnd [10]byte
)

func newULID(clk ports.Clock) string {
	ulidMu.Lock()
	defer ulidMu.Unlock()

	now := time.Now().UTC()
	if clk != nil {
		now = clk.Now().UTC()
	}
	nowMS := uint64(now.UnixMilli())
	var rnd [10]byte
	if nowMS <= ulidLastMS {
		nowMS = ulidLastMS
		rnd = ulidLastRnd
		carry := true
		for i := len(rnd) - 1; i >= 0 && carry; i-- {
			rnd[i]++
			carry = rnd[i] == 0
		}
		if carry {
			nowMS++
			if _, err := rand.Read(rnd[:]); err != nil {
				panic("knowledge: crypto/rand read failed: " + err.Error())
			}
		}
	} else {
		if _, err := rand.Read(rnd[:]); err != nil {
			panic("knowledge: crypto/rand read failed: " + err.Error())
		}
	}
	ulidLastMS = nowMS
	ulidLastRnd = rnd

	var b [16]byte
	b[0] = byte(nowMS >> 40)
	b[1] = byte(nowMS >> 32)
	b[2] = byte(nowMS >> 24)
	b[3] = byte(nowMS >> 16)
	b[4] = byte(nowMS >> 8)
	b[5] = byte(nowMS)
	copy(b[6:], rnd[:])

	var out [26]byte
	out[0] = crockfordAlphabet[(b[0]&224)>>5]
	out[1] = crockfordAlphabet[b[0]&31]
	out[2] = crockfordAlphabet[(b[1]&248)>>3]
	out[3] = crockfordAlphabet[((b[1]&7)<<2)|((b[2]&192)>>6)]
	out[4] = crockfordAlphabet[(b[2]&62)>>1]
	out[5] = crockfordAlphabet[((b[2]&1)<<4)|((b[3]&240)>>4)]
	out[6] = crockfordAlphabet[((b[3]&15)<<1)|((b[4]&128)>>7)]
	out[7] = crockfordAlphabet[(b[4]&124)>>2]
	out[8] = crockfordAlphabet[((b[4]&3)<<3)|((b[5]&224)>>5)]
	out[9] = crockfordAlphabet[b[5]&31]
	out[10] = crockfordAlphabet[(b[6]&248)>>3]
	out[11] = crockfordAlphabet[((b[6]&7)<<2)|((b[7]&192)>>6)]
	out[12] = crockfordAlphabet[(b[7]&62)>>1]
	out[13] = crockfordAlphabet[((b[7]&1)<<4)|((b[8]&240)>>4)]
	out[14] = crockfordAlphabet[((b[8]&15)<<1)|((b[9]&128)>>7)]
	out[15] = crockfordAlphabet[(b[9]&124)>>2]
	out[16] = crockfordAlphabet[((b[9]&3)<<3)|((b[10]&224)>>5)]
	out[17] = crockfordAlphabet[b[10]&31]
	out[18] = crockfordAlphabet[(b[11]&248)>>3]
	out[19] = crockfordAlphabet[((b[11]&7)<<2)|((b[12]&192)>>6)]
	out[20] = crockfordAlphabet[(b[12]&62)>>1]
	out[21] = crockfordAlphabet[((b[12]&1)<<4)|((b[13]&240)>>4)]
	out[22] = crockfordAlphabet[((b[13]&15)<<1)|((b[14]&128)>>7)]
	out[23] = crockfordAlphabet[(b[14]&124)>>2]
	out[24] = crockfordAlphabet[((b[14]&3)<<3)|((b[15]&224)>>5)]
	out[25] = crockfordAlphabet[b[15]&31]
	return string(out[:])
}

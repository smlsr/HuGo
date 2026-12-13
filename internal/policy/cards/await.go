// Package cards implements HUGO's approval card lifecycle: creating
// plain-language approval cards, parking runs while awaiting a person's answer,
// recording answers and conversation/always grants, enforcing untrusted-input
// rejection and expiry, and serving the local approvals API (ticket POL-CARDS,
// docs/spec/DOMAIN-FLOWS.md F2, docs/spec/DESIGN.md §15).
package cards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

const (
	// CodeAlreadyAnswered is the canonical machine-readable error code returned
	// when an already-answered approval card is answered a second time (AC-2).
	CodeAlreadyAnswered = "already_answered"

	// CodeApprovalExpired is returned when an approval card expires before being answered.
	CodeApprovalExpired = "approval_expired"

	// CodeUntrustedAnswer is returned when untrusted content attempts to answer an approval.
	CodeUntrustedAnswer = "untrusted_answer"

	// DefaultCardTTL is the default expiry window applied to open approval cards
	// when a caller does not supply an explicit TTL or expires_at timestamp.
	DefaultCardTTL = 24 * time.Hour

	logEventPolCards = "pol.pol_cards"
	maxSummaryWords  = 160
	maxFieldRunes    = 256
)

// CodedError carries a stable machine-readable error code alongside an underlying sentinel.
type CodedError struct {
	code   string
	msg    string
	causes []error
}

// Code returns the stable error code.
func (e *CodedError) Code() string {
	if e == nil {
		return ""
	}
	return e.code
}

// Error implements error.
func (e *CodedError) Error() string {
	if e == nil {
		return ""
	}
	if e.msg != "" {
		return e.code + ": " + e.msg
	}
	return e.code
}

// Unwrap returns the wrapped sentinel errors.
func (e *CodedError) Unwrap() []error {
	if e == nil {
		return nil
	}
	return e.causes
}

var (
	// ErrAlreadyAnswered indicates an approval card was already answered and the first answer stands.
	ErrAlreadyAnswered = &CodedError{
		code:   CodeAlreadyAnswered,
		msg:    "approval card has already been answered",
		causes: []error{ports.ErrApprovalAlreadyAnswered, ports.ErrConflict},
	}

	// ErrExpired indicates an approval card expired before a person answered it.
	ErrExpired = &CodedError{
		code:   CodeApprovalExpired,
		msg:    "approval card has expired",
		causes: []error{ports.ErrConflict},
	}

	// ErrUntrustedAnswer indicates untrusted content (page, email, file, MCP, bot, routine)
	// attempted to answer an approval card (docs/spec/DOMAIN-FLOWS.md F2).
	ErrUntrustedAnswer = &CodedError{
		code: CodeUntrustedAnswer,
		msg:  "untrusted input cannot answer an approval card",
	}

	// ErrForbidden indicates the caller is not permitted to perform the action.
	ErrForbidden = errors.New("cards: forbidden")

	// ErrNotFound indicates the approval card does not exist within the caller's tenant.
	ErrNotFound = fmt.Errorf("%w: %w", ports.ErrApprovalNotFound, ports.ErrNotFound)
)

// EventSink appends generated AsyncAPI events (satisfied by *eventlog.Log and test doubles).
type EventSink interface {
	Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error)
}

// AuditRecorder persists hash-chained audit rows before side effects or grants
// (satisfied by *audit.Recorder and test doubles).
type AuditRecorder interface {
	Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error)
}

// RunParker persists parked run checkpoints and resumes them upon approval
// (satisfied by *park.Manager and test doubles).
type RunParker interface {
	Park(ctx context.Context, cp park.Checkpoint) error
	Resume(ctx context.Context, req park.ResumeRequest) (*park.Result, error)
}

// PushNotifier notifies waiting users when an approval card opens (for example
// on routine or unattended runs that must park and wait rather than auto-approve).
type PushNotifier interface {
	NotifyApprovalRequested(ctx context.Context, card Card) error
}

// CheckpointBuilder builds a durable park.Checkpoint for a newly opened approval card.
type CheckpointBuilder func(ctx context.Context, req ports.ApprovalRequest, card Card) (*park.Checkpoint, error)

// atomicAnswerer is optionally implemented by *approvals.ApprovalRepo to perform
// conditional open -> answered updates atomically in SQL.
type atomicAnswerer interface {
	Answer(ctx context.Context, id, answer, answeredBy string, answeredAt time.Time) (approvals.Approval, error)
}

// CardDetail holds structured, secret-scrubbed details stored in approvals.detail
// and carried on approval.requested events.
type CardDetail struct {
	BotID          string   `json:"bot_id,omitempty"`
	ConversationID string   `json:"conversation_id,omitempty"`
	Origin         string   `json:"origin,omitempty"`
	Tool           string   `json:"tool,omitempty"`
	Target         string   `json:"target,omitempty"`
	Site           string   `json:"site,omitempty"`
	Recipients     []string `json:"recipients,omitempty"`
	Subject        string   `json:"subject,omitempty"`
	Words          string   `json:"words,omitempty"`
	Account        string   `json:"account,omitempty"`
	AmountUSD      *float64 `json:"amount_usd,omitempty"`
	Currency       string   `json:"currency,omitempty"`
	RuleID         string   `json:"rule_id,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	KindCard       bool     `json:"kind_card"`
	ExpiresAt      string   `json:"expires_at,omitempty"`
	Note           string   `json:"note,omitempty"`
	Executor       string   `json:"executor,omitempty"`
}

// ToMap converts d into a JSON-compatible map for gen.ApprovalRequestedEvent.Detail.
func (d CardDetail) ToMap() map[string]any {
	raw, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// Card pairs the persisted approvals.Approval row with its decoded CardDetail.
type Card struct {
	Approval  approvals.Approval
	Detail    CardDetail
	ExpiresAt *time.Time
}

// Config configures a Service.
type Config struct {
	Approvals                 ports.ApprovalRepo[approvals.Approval]
	PolicyRules               ports.PolicyRuleRepo[approvals.PolicyRule]
	Tx                        ports.Tx
	Events                    EventSink
	Audit                     AuditRecorder
	Parker                    RunParker
	CheckpointBuilder         CheckpointBuilder
	PushNotifier              PushNotifier
	Clock                     ports.Clock
	DefaultTTL                time.Duration
	Telemetry                 *telemetry.Providers
	Logger                    *slog.Logger
	Tracer                    trace.Tracer
	Meter                     metric.Meter
	Instruments               *telemetry.Instruments
	KnownSecrets              []string
	DurableConversationGrants bool
}

// Option configures a Service.
type Option func(*Config)

// WithDurableConversationGrants enables RulesFor to hydrate answered
// allow_conversation approval rows from ApprovalRepo so conversation grants
// survive across multi-replica cloud executions.
func WithDurableConversationGrants() Option {
	return func(c *Config) { c.DurableConversationGrants = true }
}

// WithPolicyRules attaches the durable PolicyRuleRepo used by allow_always grants
// and RulesFor evaluation.
func WithPolicyRules(repo ports.PolicyRuleRepo[approvals.PolicyRule]) Option {
	return func(c *Config) { c.PolicyRules = repo }
}

// WithTx attaches a ports.Tx boundary for atomic approval + rule persistence.
func WithTx(tx ports.Tx) Option {
	return func(c *Config) { c.Tx = tx }
}

// WithEvents attaches the AsyncAPI EventSink for approval.requested and approval.answered events.
func WithEvents(sink EventSink) Option {
	return func(c *Config) { c.Events = sink }
}

// WithAudit attaches the fail-closed AuditRecorder invoked before every grant and resume.
func WithAudit(rec AuditRecorder) Option {
	return func(c *Config) { c.Audit = rec }
}

// WithParker attaches the RunParker used to park runs on open cards and resume them on answer.
func WithParker(p RunParker) Option {
	return func(c *Config) { c.Parker = p }
}

// WithCheckpointBuilder supplies a builder used by Await/CreateCard to persist a
// durable park.Checkpoint via RunParker.Park.
func WithCheckpointBuilder(fn CheckpointBuilder) Option {
	return func(c *Config) { c.CheckpointBuilder = fn }
}

// WithPushNotifier attaches an optional notifier called when an approval card opens.
func WithPushNotifier(n PushNotifier) Option {
	return func(c *Config) { c.PushNotifier = n }
}

// WithClock overrides the wall clock used for timestamps and expiry timers.
func WithClock(clock ports.Clock) Option {
	return func(c *Config) {
		if clock != nil {
			c.Clock = clock
		}
	}
}

// WithDefaultTTL overrides the default expiry duration for newly created cards.
// A negative duration disables default expiry unless specified per request.
func WithDefaultTTL(ttl time.Duration) Option {
	return func(c *Config) { c.DefaultTTL = ttl }
}

// WithTelemetry wires logger, tracer, and meter instruments from telemetry.Providers.
func WithTelemetry(p *telemetry.Providers) Option {
	return func(c *Config) { c.Telemetry = p }
}

// WithLogger attaches a structured slog.Logger for pol.pol_cards log events.
func WithLogger(logger *slog.Logger) Option {
	return func(c *Config) { c.Logger = logger }
}

// WithTracer attaches an OpenTelemetry Tracer.
func WithTracer(tracer trace.Tracer) Option {
	return func(c *Config) { c.Tracer = tracer }
}

// WithInstruments attaches pre-built catalog telemetry instruments.
func WithInstruments(inst *telemetry.Instruments) Option {
	return func(c *Config) { c.Instruments = inst }
}

// WithKnownSecrets registers additional runtime secret values to scrub from
// card summaries, detail payloads, and logs.
func WithKnownSecrets(secrets ...string) Option {
	return func(c *Config) {
		c.KnownSecrets = append(c.KnownSecrets, secrets...)
	}
}

type waiterOutcome struct {
	answer ports.ApprovalAnswer
	err    error
}

type cardWaiter struct {
	accountID string
	ch        chan waiterOutcome
}

type conversationKey struct {
	accountID      string
	botID          string
	conversationID string
}

// Service manages the full approval card lifecycle and implements both
// ports.Approvals and engine.RuleProvider.
type Service struct {
	repo              ports.ApprovalRepo[approvals.Approval]
	rules             ports.PolicyRuleRepo[approvals.PolicyRule]
	tx                ports.Tx
	events            EventSink
	audit             AuditRecorder
	parker            RunParker
	checkpointBuilder CheckpointBuilder
	notifier          PushNotifier
	clock             ports.Clock
	defaultTTL        time.Duration
	logger            *slog.Logger
	tracer            trace.Tracer
	approvalsCounter  telemetry.Int64Counter
	waitHistogram     telemetry.Float64Histogram
	knownSecrets      []string
	durableConvGrants bool

	mu        sync.Mutex
	waiters   map[string][]cardWaiter
	cardLocks map[string]*sync.Mutex
	grants    map[conversationKey][]ConversationGrant
}

// NewService constructs a Service backed by repo and optional dependencies.
func NewService(repo ports.ApprovalRepo[approvals.Approval], opts ...Option) (*Service, error) {
	if repo == nil {
		return nil, fmt.Errorf("%w: approval repository is required", ports.ErrInvalidInput)
	}
	cfg := Config{
		Approvals:  repo,
		Clock:      ports.RealClock{},
		DefaultTTL: DefaultCardTTL,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	if cfg.Telemetry != nil {
		if cfg.Logger == nil && cfg.Telemetry.Logger != nil {
			cfg.Logger = cfg.Telemetry.Logger
		}
		if cfg.Tracer == nil && cfg.Telemetry.TracerProvider != nil {
			cfg.Tracer = cfg.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
		if cfg.Meter == nil && cfg.Telemetry.MeterProvider != nil {
			cfg.Meter = cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)
		}
	}
	if cfg.Tracer == nil {
		cfg.Tracer = tracenoop.NewTracerProvider().Tracer(telemetry.InstrumentationName)
	}

	var (
		approvalsCounter telemetry.Int64Counter
		waitHistogram    telemetry.Float64Histogram
		err              error
	)
	if cfg.Instruments != nil {
		approvalsCounter = cfg.Instruments.Approvals
		waitHistogram = cfg.Instruments.ApprovalWait
	} else {
		meter := cfg.Meter
		if meter == nil {
			meter = metricnoop.NewMeterProvider().Meter(telemetry.InstrumentationName)
		}
		approvalsCounter, err = telemetry.NewApprovals(meter)
		if err != nil {
			return nil, fmt.Errorf("cards: init %s counter: %w", telemetry.MetricApprovals, err)
		}
		waitHistogram, err = telemetry.NewApprovalWait(meter)
		if err != nil {
			return nil, fmt.Errorf("cards: init %s histogram: %w", telemetry.MetricApprovalWait, err)
		}
	}

	return &Service{
		repo:              cfg.Approvals,
		rules:             cfg.PolicyRules,
		tx:                cfg.Tx,
		events:            cfg.Events,
		audit:             cfg.Audit,
		parker:            cfg.Parker,
		checkpointBuilder: cfg.CheckpointBuilder,
		notifier:          cfg.PushNotifier,
		clock:             cfg.Clock,
		defaultTTL:        cfg.DefaultTTL,
		logger:            cfg.Logger,
		tracer:            cfg.Tracer,
		approvalsCounter:  approvalsCounter,
		waitHistogram:     waitHistogram,
		knownSecrets:      slices.Clone(cfg.KnownSecrets),
		durableConvGrants: cfg.DurableConversationGrants,
		waiters:           make(map[string][]cardWaiter),
		cardLocks:         make(map[string]*sync.Mutex),
		grants:            make(map[conversationKey][]ConversationGrant),
	}, nil
}

// CreateCard creates and persists an open approval card with a plain-language
// summary, emits the approval.requested event, and optionally parks the run and
// dispatches a push notification.
func (s *Service) CreateCard(ctx context.Context, req ports.ApprovalRequest) (Card, error) {
	ctx, span := s.tracer.Start(ctx, "policy.cards.create")
	defer span.End()

	accountID, ctx, err := resolveAccount(ctx, req.AccountID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return Card{}, err
	}

	now := s.clock.Now().UTC()
	cardID := strings.TrimSpace(req.ID)
	if cardID == "" {
		cardID, err = approvals.NewULID(now)
		if err != nil {
			return Card{}, fmt.Errorf("cards: generate approval id: %w", err)
		}
	}
	if len(cardID) > 26 {
		return Card{}, fmt.Errorf("%w: approval id exceeds 26 characters", ports.ErrInvalidInput)
	}
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		return Card{}, fmt.Errorf("%w: run_id is required", ports.ErrInvalidInput)
	}
	if len(runID) > 26 {
		return Card{}, fmt.Errorf("%w: run_id exceeds 26 characters", ports.ErrInvalidInput)
	}
	toolCallID := strings.TrimSpace(req.Call.ID)
	if toolCallID == "" {
		toolCallID, err = approvals.NewULID(now)
		if err != nil {
			return Card{}, fmt.Errorf("cards: generate tool_call_id: %w", err)
		}
	}
	if len(toolCallID) > 26 {
		return Card{}, fmt.Errorf("%w: tool_call_id exceeds 26 characters", ports.ErrInvalidInput)
	}

	kind := req.Decision.Kind
	if kind == "" {
		kind = kinds.Classify(kinds.FromToolCall(req.Call, nil), nil)
	}

	detail, summary := s.buildCardDetailAndSummary(req, kind, now)
	var expiresAt *time.Time
	if detail.ExpiresAt != "" {
		if parsed, parseErr := time.Parse(time.RFC3339Nano, detail.ExpiresAt); parseErr == nil {
			expiresAt = &parsed
		}
	}

	detailBytes, err := json.Marshal(detail)
	if err != nil {
		return Card{}, fmt.Errorf("cards: marshal detail: %w", err)
	}

	lock := s.lockForCard(accountID, cardID)
	lock.Lock()
	existing, getErr := s.repo.Get(ctx, cardID)
	if getErr == nil {
		lock.Unlock()
		if existing.Status == approvals.ApprovalStatusAnswered {
			return Card{}, ErrAlreadyAnswered
		}
		return Card{}, fmt.Errorf("%w: approval %q already exists", ports.ErrApprovalDuplicateID, cardID)
	}
	if !errors.Is(getErr, ports.ErrNotFound) && !errors.Is(getErr, ports.ErrApprovalNotFound) {
		lock.Unlock()
		return Card{}, getErr
	}

	row := approvals.Approval{
		ID:         cardID,
		AccountID:  accountID,
		RunID:      runID,
		ToolCallID: toolCallID,
		Kind:       string(kind),
		Summary:    summary,
		Detail:     approvals.JSONBytes(detailBytes),
		Status:     approvals.ApprovalStatusOpen,
		CreatedAt:  now,
	}
	if err := s.repo.Put(ctx, row); err != nil {
		lock.Unlock()
		span.RecordError(err)
		span.SetStatus(codes.Error, "put_failed")
		return Card{}, err
	}
	lock.Unlock()

	card := Card{
		Approval:  row,
		Detail:    detail,
		ExpiresAt: expiresAt,
	}

	if s.events != nil {
		var expPtr *string
		if detail.ExpiresAt != "" {
			exp := detail.ExpiresAt
			expPtr = &exp
		}
		ev := gen.ApprovalRequestedEvent{
			ID:         row.ID,
			Kind:       row.Kind,
			Summary:    row.Summary,
			Detail:     detail.ToMap(),
			ExpiresAt:  expPtr,
			ToolCallID: row.ToolCallID,
		}
		if _, err := s.events.Append(ctx, eventlog.AppendRequest{
			Event:          ev,
			BotID:          detail.BotID,
			ConversationID: detail.ConversationID,
			RunID:          row.RunID,
		}); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "event_append_failed")
			return Card{}, fmt.Errorf("cards: emit approval.requested: %w", err)
		}
	}

	if s.parker != nil && s.checkpointBuilder != nil {
		cp, err := s.checkpointBuilder(ctx, req, card)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "checkpoint_build_failed")
			return Card{}, fmt.Errorf("cards: build park checkpoint: %w", err)
		}
		if cp != nil {
			if err := s.parker.Park(ctx, *cp); err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, "park_failed")
				return Card{}, fmt.Errorf("cards: park run: %w", err)
			}
		}
	}

	if s.notifier != nil {
		if err := s.notifier.NotifyApprovalRequested(ctx, card); err != nil {
			s.logEvent(ctx, accountID, detail.BotID, row.RunID, "notify_failed")
		}
	}

	span.SetAttributes(
		attribute.String("policy.kind", row.Kind),
		attribute.Bool("policy.kind_card", detail.KindCard),
	)
	s.logEvent(ctx, accountID, detail.BotID, row.RunID, "requested")
	return card, nil
}

// Await implements ports.Approvals. It creates the approval card, emits the
// approval.requested event, parks the run, and blocks until a person answers
// the card, the card expires, or ctx is cancelled. Routine and unattended runs
// always park and wait; they never auto-answer or auto-approve.
func (s *Service) Await(ctx context.Context, req ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	ctx, span := s.tracer.Start(ctx, "policy.cards.await")
	defer span.End()

	card, err := s.CreateCard(ctx, req)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "create_failed")
		return ports.ApprovalAnswer{}, err
	}

	accountID := card.Approval.AccountID
	ch := s.registerWaiter(accountID, card.Approval.ID)
	defer s.unregisterWaiter(card.Approval.ID, ch)

	// Re-check persisted state after registering the waiter so an answer that
	// raced between CreateCard and registerWaiter is never missed.
	if current, getErr := s.repo.Get(ports.WithAccount(ctx, accountID), card.Approval.ID); getErr == nil {
		if current.Status == approvals.ApprovalStatusAnswered && current.Answer != nil {
			return approvalToAnswer(current, card.Detail), nil
		}
		if current.Status == approvals.ApprovalStatusExpired {
			return ports.ApprovalAnswer{ApprovalID: card.Approval.ID, Allowed: false}, ErrExpired
		}
	}

	var expiryCh <-chan time.Time
	if card.ExpiresAt != nil {
		remaining := card.ExpiresAt.Sub(s.clock.Now().UTC())
		if remaining <= 0 {
			if _, expErr := s.expireCard(ports.WithAccount(ctx, accountID), card.Approval.ID); expErr != nil && !errors.Is(expErr, ErrAlreadyAnswered) {
				span.RecordError(expErr)
			}
			return ports.ApprovalAnswer{ApprovalID: card.Approval.ID, Allowed: false}, ErrExpired
		}
		expiryCh = s.clock.After(remaining)
	}

	select {
	case outcome := <-ch:
		if outcome.err != nil {
			span.RecordError(outcome.err)
			span.SetStatus(codes.Error, "await_error")
			return outcome.answer, outcome.err
		}
		span.SetAttributes(attribute.String("policy.answer", string(outcome.answer.Kind)))
		return outcome.answer, nil
	case <-expiryCh:
		current, expErr := s.expireCard(ports.WithAccount(ctx, accountID), card.Approval.ID)
		if expErr != nil {
			if errors.Is(expErr, ErrAlreadyAnswered) && current.Status == approvals.ApprovalStatusAnswered && current.Answer != nil {
				return approvalToAnswer(current, card.Detail), nil
			}
			return ports.ApprovalAnswer{ApprovalID: card.Approval.ID, Allowed: false}, expErr
		}
		return ports.ApprovalAnswer{ApprovalID: card.Approval.ID, Allowed: false}, ErrExpired
	case <-ctx.Done():
		// Detach the in-process waiter without modifying the open card so a
		// human can still answer it later and resume the parked run.
		span.SetStatus(codes.Error, "context_done")
		return ports.ApprovalAnswer{}, ctx.Err()
	}
}

// Get fetches an approval card within the caller's tenant and lazily transitions
// it to expired if its expiry time has elapsed while still open.
func (s *Service) Get(ctx context.Context, approvalID string) (Card, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Card{}, err
	}
	approvalID = strings.TrimSpace(approvalID)
	if approvalID == "" {
		return Card{}, fmt.Errorf("%w: approval_id is required", ports.ErrInvalidInput)
	}
	row, err := s.repo.Get(ctx, approvalID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) || errors.Is(err, ports.ErrApprovalNotFound) {
			return Card{}, ErrNotFound
		}
		return Card{}, err
	}
	if row.AccountID != accountID {
		return Card{}, ErrNotFound
	}
	row = s.maybeExpireRow(ctx, row)
	return decodeCard(row), nil
}

// List returns tenant-scoped approval cards using opaque cursor pagination,
// lazily expiring any open card whose expiry timestamp has elapsed.
func (s *Service) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Card], error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[Card]{}, err
	}
	page, err := s.repo.List(ctx, opts)
	if err != nil {
		return ports.Page[Card]{}, err
	}
	items := make([]Card, 0, len(page.Items))
	for _, row := range page.Items {
		if row.AccountID != accountID {
			continue
		}
		row = s.maybeExpireRow(ctx, row)
		if opts.Filter != nil {
			if st := strings.TrimSpace(opts.Filter["status"]); st != "" && row.Status != st {
				continue
			}
			if k := strings.TrimSpace(opts.Filter["kind"]); k != "" && row.Kind != k {
				continue
			}
			if rid := strings.TrimSpace(opts.Filter["run_id"]); rid != "" && row.RunID != rid {
				continue
			}
		}
		items = append(items, decodeCard(row))
	}
	return ports.Page[Card]{
		Items:      items,
		NextCursor: page.NextCursor,
	}, nil
}

// ExpirePending sweeps open approval cards in the caller's tenant and transitions
// every card with expires_at <= clock.Now() to expired.
func (s *Service) ExpirePending(ctx context.Context) (int, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	now := s.clock.Now().UTC()
	expiredCount := 0
	cursor := ""
	seenCursors := make(map[string]struct{})
	for {
		page, err := s.repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"status": approvals.ApprovalStatusOpen},
		})
		if err != nil {
			return expiredCount, err
		}
		for _, row := range page.Items {
			if row.AccountID != accountID || row.Status != approvals.ApprovalStatusOpen {
				continue
			}
			card := decodeCard(row)
			if card.ExpiresAt == nil || now.Before(*card.ExpiresAt) {
				continue
			}
			updated, expErr := s.expireCard(ctx, row.ID)
			if expErr == nil && updated.Status == approvals.ApprovalStatusExpired {
				expiredCount++
			}
		}
		if page.NextCursor == "" {
			break
		}
		if _, dup := seenCursors[page.NextCursor]; dup {
			break
		}
		seenCursors[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
	return expiredCount, nil
}

func (s *Service) maybeExpireRow(ctx context.Context, row approvals.Approval) approvals.Approval {
	if row.Status != approvals.ApprovalStatusOpen {
		return row
	}
	card := decodeCard(row)
	if card.ExpiresAt == nil || s.clock.Now().UTC().Before(*card.ExpiresAt) {
		return row
	}
	updated, err := s.expireCard(ctx, row.ID)
	if err != nil {
		return row
	}
	return updated
}

func (s *Service) expireCard(ctx context.Context, approvalID string) (approvals.Approval, error) {
	ctx, span := s.tracer.Start(ctx, "policy.cards.expire")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return approvals.Approval{}, err
	}

	lock := s.lockForCard(accountID, approvalID)
	lock.Lock()
	defer lock.Unlock()

	row, err := s.repo.Get(ctx, approvalID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) || errors.Is(err, ports.ErrApprovalNotFound) {
			return approvals.Approval{}, ErrNotFound
		}
		return approvals.Approval{}, err
	}
	if row.AccountID != accountID {
		return approvals.Approval{}, ErrNotFound
	}
	if row.Status == approvals.ApprovalStatusAnswered {
		return row, ErrAlreadyAnswered
	}
	if row.Status == approvals.ApprovalStatusExpired {
		return row, nil
	}
	if row.Status != approvals.ApprovalStatusOpen {
		return row, ErrAlreadyAnswered
	}

	detail := decodeDetail(row.Detail)
	now := s.clock.Now().UTC()

	if s.audit != nil {
		if _, err := s.audit.Record(ctx, audit.Entry{
			AccountID: accountID,
			Actor:     "system:expiry",
			BotID:     detail.BotID,
			RunID:     row.RunID,
			Tool:      nonEmpty(detail.Tool, "approval_card"),
			Kind:      ports.ActionKind(row.Kind),
			Target:    detail.Target,
			RuleID:    detail.RuleID,
			Outcome:   "approval_expired",
			Secrets:   s.knownSecrets,
		}); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "audit_unavailable")
			return row, err
		}
	}

	row.Status = approvals.ApprovalStatusExpired
	if err := s.repo.Put(ctx, row); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "expire_put_failed")
		return row, err
	}

	s.recordMetrics(ctx, row.Kind, approvals.ApprovalStatusExpired, waitSeconds(row.CreatedAt, now))
	s.logEvent(ctx, accountID, detail.BotID, row.RunID, "expired")
	s.notifyWaiters(row.ID, waiterOutcome{
		answer: ports.ApprovalAnswer{ApprovalID: row.ID, Allowed: false},
		err:    ErrExpired,
	})
	return row, nil
}

// BuildSummary formats a plain-language summary for an approval card from the
// tool call, metadata, and classified action kind. It includes recipients,
// target, words, account, and amount when present, avoids raw JSON, and scrubs
// all known and pattern-matched secrets.
func BuildSummary(req ports.ApprovalRequest, knownSecrets ...string) string {
	kind := req.Decision.Kind
	if kind == "" {
		kind = kinds.Classify(kinds.FromToolCall(req.Call, nil), nil)
	}
	_, summary := buildCardDetailAndSummary(req, kind, time.Time{}, 0, knownSecrets)
	return summary
}

func (s *Service) buildCardDetailAndSummary(req ports.ApprovalRequest, kind ports.ActionKind, now time.Time) (CardDetail, string) {
	return buildCardDetailAndSummary(req, kind, now, s.defaultTTL, s.knownSecrets)
}

func buildCardDetailAndSummary(
	req ports.ApprovalRequest,
	kind ports.ActionKind,
	now time.Time,
	defaultTTL time.Duration,
	knownSecrets []string,
) (CardDetail, string) {
	args := decodeArgsMap(req.Call.Arguments)
	meta := req.Metadata

	botID := firstNonEmpty(req.BotID, metaString(meta, "bot_id"))
	conversationID := firstNonEmpty(req.ConversationID, metaString(meta, "conversation_id"))
	origin := normalizeOrigin(metaString(meta, "origin"))
	site := normalizeSite(firstNonEmpty(
		metaString(meta, "site"),
		argString(args, "site", "domain", "host"),
		hostFromURL(firstNonEmpty(argString(args, "url", "page_url", "href", "endpoint"), metaString(meta, "url"))),
	))
	recipients := extractRecipients(args, meta)
	target := CanonicalTarget(req.Call.Name, site, recipients, args, meta)
	subject := scrubAndTruncate(firstNonEmpty(
		argString(args, "subject", "title"),
		metaString(meta, "subject", "title"),
	), maxFieldRunes, knownSecrets)
	words := scrubAndTruncate(firstNonEmpty(
		argString(args, "words", "body", "text", "message", "content", "command"),
		metaString(meta, "words", "body", "text", "message"),
	), maxSummaryWords, knownSecrets)
	accountLabel := scrubAndTruncate(firstNonEmpty(
		argString(args, "account", "from", "sender", "billing_account", "email_account"),
		metaString(meta, "account", "from", "sender", "billing_account", "email_account"),
	), maxFieldRunes, knownSecrets)
	amountUSD, hasAmount := extractAmountUSD(args, meta)
	currency := strings.ToUpper(firstNonEmpty(argString(args, "currency"), metaString(meta, "currency")))
	if hasAmount && currency == "" {
		currency = "USD"
	}

	expiresAt := resolveExpiryString(meta, now, defaultTTL)

	detail := CardDetail{
		BotID:          botID,
		ConversationID: conversationID,
		Origin:         origin,
		Tool:           strings.TrimSpace(req.Call.Name),
		Target:         scrubAndTruncate(target, maxFieldRunes, knownSecrets),
		Site:           scrubAndTruncate(site, maxFieldRunes, knownSecrets),
		Recipients:     scrubSlice(recipients, knownSecrets),
		Subject:        subject,
		Words:          words,
		Account:        accountLabel,
		Currency:       currency,
		RuleID:         strings.TrimSpace(req.Decision.RuleID),
		Reason:         scrubAndTruncate(req.Decision.Reason, maxFieldRunes, knownSecrets),
		KindCard:       kind.AlwaysAsks(),
		ExpiresAt:      expiresAt,
		Executor:       strings.TrimSpace(metaString(meta, "executor")),
	}
	if hasAmount {
		amt := amountUSD
		detail.AmountUSD = &amt
	}

	summary := strings.TrimSpace(req.Summary)
	if summary == "" || looksLikeJSON(summary) {
		summary = formatPlainLanguageSummary(kind, detail)
	} else {
		summary = scrubText(summary, knownSecrets)
	}
	return detail, summary
}

func formatPlainLanguageSummary(kind ports.ActionKind, d CardDetail) string {
	verb := humanActionVerb(kind, d.Tool)
	parts := []string{verb}

	if d.AmountUSD != nil {
		if d.Currency == "" || d.Currency == "USD" {
			parts = append(parts, fmt.Sprintf("$%.2f", *d.AmountUSD))
		} else {
			parts = append(parts, fmt.Sprintf("%.2f %s", *d.AmountUSD, d.Currency))
		}
	}
	if len(d.Recipients) > 0 {
		parts = append(parts, "to "+strings.Join(d.Recipients, ", "))
	}
	if d.Target != "" && !targetCoveredByRecipients(d.Target, d.Recipients) {
		parts = append(parts, "on "+d.Target)
	}
	if d.Account != "" {
		parts = append(parts, "using account "+d.Account)
	}
	if d.Subject != "" {
		parts = append(parts, fmt.Sprintf("titled %q", d.Subject))
	}
	if d.Words != "" {
		parts = append(parts, fmt.Sprintf("saying %q", d.Words))
	}

	sentence := strings.Join(parts, " ")
	if !strings.HasSuffix(sentence, ".") {
		sentence += "."
	}
	return sentence
}

func humanActionVerb(kind ports.ActionKind, tool string) string {
	switch kind {
	case ports.ActionKindPay:
		return "Pay"
	case ports.ActionKindSend:
		return "Send message"
	case ports.ActionKindPublish:
		return "Publish"
	case ports.ActionKindDelete:
		return "Delete"
	case ports.ActionKindShare:
		return "Share"
	case ports.ActionKindCredentialChange:
		return "Change credentials"
	case ports.ActionKindAccountSetting:
		return "Change account setting"
	case ports.ActionKindChange:
		if label := humanToolName(tool); label != "" {
			return "Run " + label
		}
		return "Make change"
	case ports.ActionKindRead:
		if label := humanToolName(tool); label != "" {
			return "Read via " + label
		}
		return "Read"
	default:
		if label := humanToolName(tool); label != "" {
			return "Run " + label
		}
		return "Run action"
	}
}

func humanToolName(tool string) string {
	tool = strings.TrimSpace(tool)
	if tool == "" {
		return ""
	}
	replaced := strings.NewReplacer("__", " ", "_", " ", ".", " ").Replace(tool)
	return strings.Join(strings.Fields(replaced), " ")
}

func targetCoveredByRecipients(target string, recipients []string) bool {
	if len(recipients) == 0 {
		return false
	}
	normTarget := strings.ToLower(strings.TrimSpace(target))
	joined := strings.ToLower(strings.Join(recipients, ","))
	if normTarget == joined {
		return true
	}
	return len(recipients) == 1 && normTarget == strings.ToLower(strings.TrimSpace(recipients[0]))
}

// CanonicalTarget computes a normalized target string used both on approval
// cards and when matching conversation grants against policy requests.
func CanonicalTarget(tool, site string, recipients []string, args map[string]any, meta map[string]string) string {
	if t := firstNonEmpty(
		metaString(meta, "target"),
		argString(args, "target", "channel", "recipient", "to", "path", "file", "file_path", "repo", "resource", "page_url", "url", "href", "endpoint", "site", "domain", "host"),
	); t != "" {
		return normalizeTarget(t)
	}
	if len(recipients) > 0 {
		norm := normalizeRecipients(recipients)
		return strings.Join(norm, ",")
	}
	if site != "" {
		return normalizeSite(site)
	}
	return strings.ToLower(strings.TrimSpace(tool))
}

func canonicalTargetFromPolicyRequest(req ports.PolicyRequest) string {
	if t := strings.TrimSpace(req.Target); t != "" {
		return normalizeTarget(t)
	}
	args := decodeArgsMap(req.Call.Arguments)
	return CanonicalTarget(req.Call.Name, req.Site, req.Recipients, args, nil)
}

func normalizeTarget(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
		host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
		path := strings.TrimRight(parsed.EscapedPath(), "/")
		if path != "" {
			return host + path
		}
		return host
	}
	return strings.ToLower(raw)
}

func normalizeSite(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			raw = u.Hostname()
		}
	} else if idx := strings.IndexAny(raw, "/?#"); idx >= 0 {
		raw = raw[:idx]
	}
	if colon := strings.LastIndex(raw, ":"); colon > 0 && !strings.Contains(raw, "]") {
		raw = raw[:colon]
	}
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
}

func normalizeOrigin(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "user", "human", "person":
		return "user"
	case "routine":
		return "routine"
	case "webhook":
		return "webhook"
	case "bot":
		return "bot"
	case "api":
		return "api"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func resolveExpiryString(meta map[string]string, now time.Time, defaultTTL time.Duration) string {
	if raw := metaString(meta, "expires_at"); raw != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return parsed.UTC().Format(time.RFC3339Nano)
		}
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			return parsed.UTC().Format(time.RFC3339Nano)
		}
	}
	if rawTTL := metaString(meta, "ttl"); rawTTL != "" {
		if d, err := time.ParseDuration(rawTTL); err == nil && d > 0 && !now.IsZero() {
			return now.UTC().Add(d).Format(time.RFC3339Nano)
		}
	}
	if defaultTTL > 0 && !now.IsZero() {
		return now.UTC().Add(defaultTTL).Format(time.RFC3339Nano)
	}
	return ""
}

func decodeCard(row approvals.Approval) Card {
	detail := decodeDetail(row.Detail)
	var exp *time.Time
	if detail.ExpiresAt != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, detail.ExpiresAt); err == nil {
			exp = &parsed
		} else if parsed, err := time.Parse(time.RFC3339, detail.ExpiresAt); err == nil {
			exp = &parsed
		}
	}
	return Card{
		Approval:  row,
		Detail:    detail,
		ExpiresAt: exp,
	}
}

func decodeDetail(raw approvals.JSONBytes) CardDetail {
	if len(raw) == 0 {
		return CardDetail{}
	}
	var d CardDetail
	_ = json.Unmarshal(raw, &d)
	return d
}

func decodeArgsMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func argString(args map[string]any, keys ...string) string {
	for _, k := range keys {
		val, ok := args[k]
		if !ok || val == nil {
			continue
		}
		switch v := val.(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case fmt.Stringer:
			if s := strings.TrimSpace(v.String()); s != "" {
				return s
			}
		}
	}
	return ""
}

func metaString(meta map[string]string, keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(meta[k]); s != "" {
			return s
		}
	}
	return ""
}

func extractRecipients(args map[string]any, meta map[string]string) []string {
	var out []string
	add := func(v string) {
		for _, part := range strings.Split(v, ",") {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
	}
	for _, k := range []string{"recipients", "to", "recipient", "cc"} {
		val, ok := args[k]
		if !ok || val == nil {
			continue
		}
		switch typed := val.(type) {
		case string:
			add(typed)
		case []any:
			for _, elem := range typed {
				if s, ok := elem.(string); ok {
					add(s)
				}
			}
		case []string:
			for _, s := range typed {
				add(s)
			}
		}
	}
	for _, k := range []string{"recipients", "to", "recipient"} {
		if s := metaString(meta, k); s != "" {
			add(s)
		}
	}
	return normalizeRecipients(out)
}

func normalizeRecipients(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, r := range in {
		r = strings.ToLower(strings.TrimSpace(r))
		if r == "" {
			continue
		}
		if _, dup := seen[r]; dup {
			continue
		}
		seen[r] = struct{}{}
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

func extractAmountUSD(args map[string]any, meta map[string]string) (float64, bool) {
	for _, k := range []string{"amount_usd", "amount", "price", "total"} {
		if val, ok := args[k]; ok && val != nil {
			if f, ok := parseFiniteAmount(val); ok {
				return f, true
			}
		}
		if raw := metaString(meta, k); raw != "" {
			if f, ok := parseFiniteAmount(raw); ok {
				return f, true
			}
		}
	}
	return 0, false
}

func parseFiniteAmount(v any) (float64, bool) {
	var f float64
	switch typed := v.(type) {
	case float64:
		f = typed
	case int:
		f = float64(typed)
	case int64:
		f = float64(typed)
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		f = parsed
	case string:
		cleaned := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(typed), "$"))
		parsed, err := strconv.ParseFloat(cleaned, 64)
		if err != nil {
			return 0, false
		}
		f = parsed
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, false
	}
	return f, true
}

func hostFromURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

func looksLikeJSON(s string) bool {
	s = strings.TrimSpace(s)
	return (strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) ||
		(strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]"))
}

func scrubText(s string, knownSecrets []string) string {
	if s == "" {
		return ""
	}
	s = telemetry.ScrubString(audit.RedactString(s), false)
	for _, secret := range knownSecrets {
		if len(secret) >= 4 {
			s = strings.ReplaceAll(s, secret, "[REDACTED]")
		}
	}
	return s
}

func scrubAndTruncate(s string, maxRunes int, knownSecrets []string) string {
	s = scrubText(s, knownSecrets)
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func scrubSlice(in []string, knownSecrets []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if scrubbed := scrubAndTruncate(s, maxFieldRunes, knownSecrets); scrubbed != "" {
			out = append(out, scrubbed)
		}
	}
	return out
}

func resolveAccount(ctx context.Context, explicit string) (string, context.Context, error) {
	explicit = strings.TrimSpace(explicit)
	ctxAcct, hasCtx := ports.AccountFromContext(ctx)
	if explicit != "" && hasCtx && explicit != ctxAcct {
		return "", ctx, fmt.Errorf("%w: account mismatch", ErrForbidden)
	}
	if hasCtx {
		return ctxAcct, ctx, nil
	}
	if explicit != "" {
		return explicit, ports.WithAccount(ctx, explicit), nil
	}
	return "", ctx, ports.ErrMissingAccount
}

func (s *Service) lockForCard(accountID, cardID string) *sync.Mutex {
	key := accountID + ":" + cardID
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.cardLocks[key]
	if !ok {
		m = &sync.Mutex{}
		s.cardLocks[key] = m
	}
	return m
}

func (s *Service) registerWaiter(accountID, cardID string) chan waiterOutcome {
	ch := make(chan waiterOutcome, 1)
	s.mu.Lock()
	s.waiters[cardID] = append(s.waiters[cardID], cardWaiter{
		accountID: accountID,
		ch:        ch,
	})
	s.mu.Unlock()
	return ch
}

func (s *Service) unregisterWaiter(cardID string, ch chan waiterOutcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.waiters[cardID]
	for i, w := range list {
		if w.ch == ch {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(s.waiters, cardID)
	} else {
		s.waiters[cardID] = list
	}
}

func (s *Service) notifyWaiters(cardID string, outcome waiterOutcome) bool {
	s.mu.Lock()
	list := s.waiters[cardID]
	delete(s.waiters, cardID)
	s.mu.Unlock()

	notified := false
	for _, w := range list {
		select {
		case w.ch <- outcome:
			notified = true
		default:
		}
	}
	return notified
}

func (s *Service) recordMetrics(ctx context.Context, kind, answer string, waitSec float64) {
	s.approvalsCounter.Add(ctx, 1,
		attribute.String("kind", nonEmpty(kind, "unknown")),
		attribute.String("answer", nonEmpty(answer, "unknown")),
	)
	if waitSec < 0 || math.IsNaN(waitSec) || math.IsInf(waitSec, 0) {
		waitSec = 0
	}
	s.waitHistogram.Record(ctx, waitSec,
		attribute.String("kind", nonEmpty(kind, "unknown")),
	)
}

func (s *Service) logEvent(ctx context.Context, accountID, botID, runID, outcome string) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, logEventPolCards,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func waitSeconds(createdAt, completedAt time.Time) float64 {
	if createdAt.IsZero() || completedAt.IsZero() {
		return 0
	}
	sec := completedAt.Sub(createdAt).Seconds()
	if sec < 0 {
		return 0
	}
	return sec
}

func approvalToAnswer(row approvals.Approval, detail CardDetail) ports.ApprovalAnswer {
	kind := ports.ApprovalAnswerKind("")
	if row.Answer != nil {
		kind = ports.ApprovalAnswerKind(*row.Answer)
	}
	answeredBy := ""
	if row.AnsweredBy != nil {
		answeredBy = *row.AnsweredBy
	}
	answeredAt := time.Time{}
	if row.AnsweredAt != nil {
		answeredAt = row.AnsweredAt.UTC()
	}
	return ports.ApprovalAnswer{
		ApprovalID: row.ID,
		Allowed:    kind.Allowed(),
		Kind:       kind,
		AnsweredBy: answeredBy,
		AnsweredAt: answeredAt,
		Note:       detail.Note,
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func nonEmpty(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	return maps.Clone(in)
}

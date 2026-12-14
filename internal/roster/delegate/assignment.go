package delegate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// MaxDelegationDepth is the hard limit on nested delegation hops from a root run.
	MaxDelegationDepth = 3

	// maxIdempotencyEntries bounds the in-memory idempotency cache so memory cannot grow unboundedly.
	maxIdempotencyEntries = 4096

	// ToolDelegate is the tool name for assigning work or consulting another bot.
	ToolDelegate = "delegate"

	// ToolMessageBot is the tool name for sending a one-way notice to another bot.
	ToolMessageBot = "message_bot"

	// ToolSpawnSubagents is the tool name for spawning parallel short-lived copies of the same bot.
	ToolSpawnSubagents = "spawn_subagents"
)

var (
	// ErrDepthLimitExceeded is returned when a delegation or subagent spawn would exceed MaxDelegationDepth (3).
	ErrDepthLimitExceeded = errors.New("delegation depth limit exceeded")

	// ErrForbidden is returned when a same-tenant caller lacks Casbin authorization.
	ErrForbidden = errors.New("delegation forbidden")

	// ErrDelegationNotGranted is returned when a requester bot lacks a delegate grant or shared channel with the assignee.
	ErrDelegationNotGranted = fmt.Errorf("%w: delegation grant required", ErrForbidden)

	// ErrPolicyDenied is returned when policy.Decide denies a delegation, message, or subagent spawn.
	ErrPolicyDenied = errors.New("delegation denied by policy")

	// ErrApprovalRequired is returned when policy.Decide asks for human approval and no approval was granted.
	ErrApprovalRequired = errors.New("delegation requires human approval")

	// ErrAuditFailed is returned when the pre-dispatch audit row cannot be persisted.
	ErrAuditFailed = errors.New("delegation audit failed")

	// ErrInvalidTransition is returned when an assignment status transition is not permitted.
	ErrInvalidTransition = fmt.Errorf("%w: invalid assignment status transition", ports.ErrConflict)

	// ErrTooManySubagents is returned when spawn_subagents requests more than MaxSubagents (5) parallel tasks.
	ErrTooManySubagents = fmt.Errorf("%w: subagent count exceeds maximum of %d", ports.ErrInvalidInput, MaxSubagents)

	// ErrToolWideningNotAllowed is returned when spawn_subagents requests a tool outside the parent's narrowed allowlist.
	ErrToolWideningNotAllowed = fmt.Errorf("%w: subagent cannot widen tool permissions", ErrForbidden)
)

// PartyKind classifies the requester or assignee side of an assignment.
type PartyKind string

const (
	PartyKindPerson  PartyKind = "person"
	PartyKindBot     PartyKind = "bot"
	PartyKindRoutine PartyKind = "routine"
)

// AssignmentMode describes the interaction contract between requester and assignee.
type AssignmentMode string

const (
	// ModeWork asks the assignee to do work and report back (wakes requester).
	ModeWork AssignmentMode = "work"

	// ModeConsult asks the assignee a question and report back (wakes requester).
	ModeConsult AssignmentMode = "consult"

	// ModeNotify sends a one-way notice (message_bot); no reply is expected.
	ModeNotify AssignmentMode = "notify"
)

// Valid reports whether m is a supported assignment mode.
func (m AssignmentMode) Valid() bool {
	switch m {
	case ModeWork, ModeConsult, ModeNotify:
		return true
	default:
		return false
	}
}

// ExpectsReply reports whether completing the assignment wakes the requester.
func (m AssignmentMode) ExpectsReply() bool {
	return m == ModeWork || m == ModeConsult
}

// AssignmentStatus tracks the lifecycle state of a delegation assignment.
type AssignmentStatus string

const (
	StatusOpen      AssignmentStatus = "open"
	StatusWorking   AssignmentStatus = "working"
	StatusWaiting   AssignmentStatus = "waiting"
	StatusDone      AssignmentStatus = "done"
	StatusFailed    AssignmentStatus = "failed"
	StatusCancelled AssignmentStatus = "cancelled"
)

// Valid reports whether st is a valid assignment lifecycle status.
func (st AssignmentStatus) Valid() bool {
	switch st {
	case StatusOpen, StatusWorking, StatusWaiting, StatusDone, StatusFailed, StatusCancelled:
		return true
	default:
		return false
	}
}

// IsOpen reports whether st represents an active assignment shown on the default kanban board.
func (st AssignmentStatus) IsOpen() bool {
	return st == StatusOpen || st == StatusWorking || st == StatusWaiting
}

// IsTerminal reports whether st is a final assignment status.
func (st AssignmentStatus) IsTerminal() bool {
	return st == StatusDone || st == StatusFailed || st == StatusCancelled
}

// canTransition reports whether moving from cur to next is a valid assignment lifecycle transition.
func canTransition(cur, next AssignmentStatus) bool {
	if cur == next {
		return true
	}
	if cur.IsTerminal() {
		return false
	}
	switch cur {
	case StatusOpen:
		return next == StatusWorking || next == StatusWaiting || next == StatusDone || next == StatusFailed || next == StatusCancelled
	case StatusWorking:
		return next == StatusWaiting || next == StatusDone || next == StatusFailed || next == StatusCancelled
	case StatusWaiting:
		return next == StatusWorking || next == StatusDone || next == StatusFailed || next == StatusCancelled
	default:
		return false
	}
}

// Party captures the requester or assignee identity and structured A2A metadata
// persisted inside the assignment's requester/assignee JSON columns.
type Party struct {
	Kind            PartyKind        `json:"kind"`
	ID              string           `json:"id"`
	BotID           string           `json:"bot_id,omitempty"`
	ConversationID  string           `json:"conversation_id,omitempty"`
	RunID           string           `json:"run_id,omitempty"`
	WaitID          string           `json:"wait_id,omitempty"`
	ApprovalMode    ports.PolicyMode `json:"approval_mode,omitempty"`
	DelegatedByUser string           `json:"delegated_by_user_id,omitempty"`
	SubagentTaskID  string           `json:"subagent_task_id,omitempty"`
	NarrowedTools   []string         `json:"narrowed_tools,omitempty"`
	Payload         json.RawMessage  `json:"payload,omitempty"`
	ArtifactRefs    []ArtifactRef    `json:"artifact_refs,omitempty"`
	ResultData      json.RawMessage  `json:"result_data,omitempty"`
	ResultArtifacts []ArtifactRef    `json:"result_artifacts,omitempty"`
	Usage           *UsageRecord     `json:"usage,omitempty"`
}

// Assignment is the domain representation of a delegated unit of work, consultation,
// one-way notice, or subagent task.
type Assignment struct {
	ID         string           `json:"id"`
	AccountID  string           `json:"account_id"`
	RootID     string           `json:"root_id"`
	ParentID   string           `json:"parent_id,omitempty"`
	Depth      int              `json:"depth"`
	Origin     Origin           `json:"origin"`
	Requester  Party            `json:"requester"`
	Assignee   Party            `json:"assignee"`
	Brief      string           `json:"brief"`
	Mode       AssignmentMode   `json:"mode"`
	Status     AssignmentStatus `json:"status"`
	Result     string           `json:"result,omitempty"`
	Deadline   *time.Time       `json:"deadline,omitempty"`
	Tainted    bool             `json:"tainted"`
	RootRunID  string           `json:"root_run_id,omitempty"`
	PolicyMode ports.PolicyMode `json:"policy_mode"`
}

// UsageRecord records token and cost usage for one assignment or run, attributed
// back to its root run.
type UsageRecord struct {
	AccountID    string           `json:"account_id"`
	RootID       string           `json:"root_id"`
	RootRunID    string           `json:"root_run_id"`
	AssignmentID string           `json:"assignment_id,omitempty"`
	RunID        string           `json:"run_id,omitempty"`
	BotID        string           `json:"bot_id"`
	Depth        int              `json:"depth"`
	Model        string           `json:"model,omitempty"`
	Tokens       ports.TokenUsage `json:"tokens"`
	CostMicros   int64            `json:"cost_micros,omitempty"`
	RecordedAt   time.Time        `json:"recorded_at"`
}

// BotUsageBreakdown aggregates token and cost usage for a single bot within one root tree.
type BotUsageBreakdown struct {
	BotID      string           `json:"bot_id"`
	Runs       int              `json:"runs"`
	Tokens     ports.TokenUsage `json:"tokens"`
	CostMicros int64            `json:"cost_micros"`
}

// RootUsageSummary aggregates all token and cost usage attributed to a root run
// across the root and every delegated bot or subagent, broken down per bot.
type RootUsageSummary struct {
	AccountID       string              `json:"account_id"`
	RootID          string              `json:"root_id"`
	RootRunID       string              `json:"root_run_id"`
	TotalTokens     ports.TokenUsage    `json:"total_tokens"`
	TotalCostMicros int64               `json:"total_cost_micros"`
	ByBot           []BotUsageBreakdown `json:"by_bot"`
	Entries         []UsageRecord       `json:"entries"`
}

// UsageSink optionally receives every attributed usage record (for example, to
// feed a billing ledger or telemetry pipeline).
type UsageSink interface {
	RecordDelegatedUsage(ctx context.Context, rec UsageRecord) error
}

// WakeEvent carries the completed or failed assignment outcome delivered to wake
// the requester's run. Inter-agent results are always flagged Untrusted.
type WakeEvent struct {
	AccountID       string           `json:"account_id"`
	AssignmentID    string           `json:"assignment_id"`
	RootID          string           `json:"root_id"`
	RootRunID       string           `json:"root_run_id"`
	RequesterBotID  string           `json:"requester_bot_id"`
	RequesterConvID string           `json:"requester_conversation_id,omitempty"`
	RequesterRunID  string           `json:"requester_run_id"`
	RequesterWaitID string           `json:"requester_wait_id,omitempty"`
	AssigneeBotID   string           `json:"assignee_bot_id"`
	AssigneeRunID   string           `json:"assignee_run_id,omitempty"`
	Mode            AssignmentMode   `json:"mode"`
	Status          AssignmentStatus `json:"status"`
	Result          string           `json:"result"`
	ResultData      json.RawMessage  `json:"result_data,omitempty"`
	ResultArtifacts []ArtifactRef    `json:"result_artifacts,omitempty"`
	Usage           *UsageRecord     `json:"usage,omitempty"`
	Untrusted       bool             `json:"untrusted"`
	Source          string           `json:"source"`
	IdempotencyKey  string           `json:"idempotency_key,omitempty"`
	CompletedAt     time.Time        `json:"completed_at"`
}

// RequesterWaker wakes a requester's run when an assignee finishes or fails a
// work or consult assignment.
type RequesterWaker interface {
	WakeRequester(ctx context.Context, ev WakeEvent) error
}

// RequesterWakerFunc adapts a function to RequesterWaker.
type RequesterWakerFunc func(ctx context.Context, ev WakeEvent) error

// WakeRequester calls f(ctx, ev).
func (f RequesterWakerFunc) WakeRequester(ctx context.Context, ev WakeEvent) error {
	return f(ctx, ev)
}

// BotNotice is a one-way message delivered to a target bot by message_bot.
type BotNotice struct {
	AccountID      string          `json:"account_id"`
	AssignmentID   string          `json:"assignment_id"`
	RootID         string          `json:"root_id"`
	RootRunID      string          `json:"root_run_id"`
	Depth          int             `json:"depth"`
	Origin         Origin          `json:"origin"`
	FromBotID      string          `json:"from_bot_id"`
	ToBotID        string          `json:"to_bot_id"`
	Text           string          `json:"text"`
	WrappedText    string          `json:"wrapped_text"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	ArtifactRefs   []ArtifactRef   `json:"artifact_refs,omitempty"`
	Untrusted      bool            `json:"untrusted"`
	Source         string          `json:"source"`
	SentAt         time.Time       `json:"sent_at"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
}

// BotMessenger delivers one-way message_bot notices to the target bot.
type BotMessenger interface {
	DeliverNotice(ctx context.Context, notice BotNotice) error
}

// BotMessengerFunc adapts a function to BotMessenger.
type BotMessengerFunc func(ctx context.Context, notice BotNotice) error

// DeliverNotice calls f(ctx, notice).
func (f BotMessengerFunc) DeliverNotice(ctx context.Context, notice BotNotice) error {
	return f(ctx, notice)
}

// AssigneeTurnInput carries the authority-clamped, secret-scrubbed, untrusted-framed
// execution request for an assignee bot or short-lived subagent copy.
type AssigneeTurnInput struct {
	AccountID      string
	Assignment     Assignment
	Bot            bots.Bot
	RunID          string
	ConversationID string
	RootID         string
	RootRunID      string
	ParentRunID    string
	Origin         Origin
	PolicyMode     ports.PolicyMode
	Tainted        bool
	Brief          string
	Payload        json.RawMessage
	ArtifactRefs   []ArtifactRef
	History        []ports.Message
	AllowedTools   []string
	Metadata       map[string]string
}

// AssigneeTurnOutput captures an assignee or subagent turn outcome and token/cost usage.
type AssigneeTurnOutput struct {
	RunID           string
	Status          loop.RunStatus
	WaitID          string
	Result          string
	ResultData      json.RawMessage
	ResultArtifacts []ArtifactRef
	Usage           ports.TokenUsage
	CostMicros      int64
	Model           string
}

// AssigneeRunner executes an assigned bot's turn or a subagent's turn.
type AssigneeRunner interface {
	RunAssignment(ctx context.Context, in AssigneeTurnInput) (AssigneeTurnOutput, error)
}

// AssigneeRunnerFunc adapts a function to AssigneeRunner.
type AssigneeRunnerFunc func(ctx context.Context, in AssigneeTurnInput) (AssigneeTurnOutput, error)

// RunAssignment calls f(ctx, in).
func (f AssigneeRunnerFunc) RunAssignment(ctx context.Context, in AssigneeTurnInput) (AssigneeTurnOutput, error) {
	return f(ctx, in)
}

// Config configures a delegation Service.
type Config struct {
	Assignments    ports.AssignmentRepo[bots.Assignment]
	Bots           ports.BotRepo[bots.Bot]
	Runs           ports.RunRepo[bots.Run]
	BotGrants      ports.Repo[bots.BotGrant]
	ChannelMembers ports.Repo[bots.ChannelMember]
	Tx             ports.Tx
	Clock          ports.Clock
	Bus            ports.Bus
	Policy         ports.Policy
	Approvals      ApprovalGate
	Audit          loop.AuditRecorder
	Authorizer     Authorizer
	Runner         AssigneeRunner
	Waker          RequesterWaker
	Messenger      BotMessenger
	UsageSink      UsageSink
	Telemetry      *telemetry.Providers
	Logger         *slog.Logger
	KnownSecrets   func() []string
}

// Service manages delegation assignments, one-way bot messages, short-lived
// parallel subagents, authority clamping, requester wakeups, root cost
// attribution, and the team kanban board.
type Service struct {
	assignments    ports.AssignmentRepo[bots.Assignment]
	bots           ports.BotRepo[bots.Bot]
	runs           ports.RunRepo[bots.Run]
	botGrants      ports.Repo[bots.BotGrant]
	channelMembers ports.Repo[bots.ChannelMember]
	tx             ports.Tx
	clock          ports.Clock
	bus            ports.Bus
	policy         ports.Policy
	approvals      ApprovalGate
	audit          loop.AuditRecorder
	authz          Authorizer
	runner         AssigneeRunner
	waker          RequesterWaker
	messenger      BotMessenger
	usageSink      UsageSink
	tracer         trace.Tracer
	logger         *slog.Logger
	knownSecrets   func() []string

	idemMu sync.Mutex
	idem   map[string]idemEntry

	rootRunUsageMu sync.Mutex

	rootUsageMu sync.RWMutex
	rootUsage   map[string][]UsageRecord
}

type idemEntry struct {
	hash     string
	response any
}

// NewService constructs a validated delegation Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Assignments == nil {
		return nil, fmt.Errorf("%w: assignments repo is required", ports.ErrInvalidInput)
	}
	if cfg.Bots == nil {
		return nil, fmt.Errorf("%w: bots repo is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = realClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	var tracer trace.Tracer = tracenoop.NewTracerProvider().Tracer("hugo.roster.delegate")
	if cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil {
		tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.roster.delegate")
	}
	return &Service{
		assignments:    cfg.Assignments,
		bots:           cfg.Bots,
		runs:           cfg.Runs,
		botGrants:      cfg.BotGrants,
		channelMembers: cfg.ChannelMembers,
		tx:             cfg.Tx,
		clock:          clk,
		bus:            cfg.Bus,
		policy:         cfg.Policy,
		approvals:      cfg.Approvals,
		audit:          cfg.Audit,
		authz:          cfg.Authorizer,
		runner:         cfg.Runner,
		waker:          cfg.Waker,
		messenger:      cfg.Messenger,
		usageSink:      cfg.UsageSink,
		tracer:         tracer,
		logger:         logger,
		knownSecrets:   cfg.KnownSecrets,
		idem:           make(map[string]idemEntry),
		rootUsage:      make(map[string][]UsageRecord),
	}, nil
}

// DelegateRequest creates a new delegation assignment from a requester to a target bot.
type DelegateRequest struct {
	// ID optionally overrides the ULID for deterministic tests.
	ID string

	// ParentAssignmentID links a nested delegation to its parent assignment.
	// When set, RootID, Origin, Depth (+1), and ApprovalMode ceiling are derived
	// automatically from the parent assignment.
	ParentAssignmentID string

	// RootID identifies the root work item when delegating at depth 1 (defaults to RequesterRunID or new ID).
	RootID string

	// RootRunID identifies the root run to which all delegated usage/cost is attributed.
	RootRunID string

	// Origin is the root origin (person | routine | outside). Ignored when ParentAssignmentID is set (copied from root).
	Origin Origin

	// StartingApprovalMode is the approval mode of the starting conversation (ask | auto | full).
	// Delegated runs NEVER become more permissive than this mode.
	StartingApprovalMode ports.PolicyMode

	// Requester describes who is asking (usually a bot with RunID / WaitID / ConversationID).
	Requester Party

	// AssigneeBotID is the target bot ID within the caller's tenant.
	AssigneeBotID string

	// Brief is the human-readable instructions for the assignee.
	Brief string

	// Payload is an optional structured JSON payload passed to the assignee.
	Payload json.RawMessage

	// ArtifactRefs are optional content-addressed blob references passed to the assignee.
	ArtifactRefs []ArtifactRef

	// Mode is work or consult (defaults to ModeWork). Use MessageBot for ModeNotify.
	Mode AssignmentMode

	// Deadline optionally sets a due timestamp for the assignment.
	Deadline *time.Time

	// ActorSubject is the Casbin subject (e.g. "user:<id>") when Authorizer is configured.
	ActorSubject string

	// RequesterTainted marks whether the requester's run is already tainted.
	RequesterTainted bool

	// ExecuteNow immediately dispatches AssigneeRunner (if configured) and completes/parks the assignment.
	ExecuteNow bool

	// IdempotencyKey makes retries safe and duplicate-free.
	IdempotencyKey string
}

// DelegateResult is returned by Delegate.
type DelegateResult struct {
	Assignment    Assignment          `json:"assignment"`
	Authority     EffectiveAuthority  `json:"authority"`
	TurnOutput    *AssigneeTurnOutput `json:"turn_output,omitempty"`
	WokeRequester bool                `json:"woke_requester"`
}

// Delegate creates a depth-bounded, authority-clamped assignment from a requester
// to an assignee bot, enforcing tenant isolation, dual authorization, secret
// scrubbing, policy.Decide, and audit-before-dispatch.
func (s *Service) Delegate(ctx context.Context, req DelegateRequest) (*DelegateResult, error) {
	return s.delegateInternal(ctx, req, false)
}

func (s *Service) delegateInternal(ctx context.Context, req DelegateRequest, preApproved bool) (*DelegateResult, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	ctx, span := s.tracer.Start(ctx, "roster.delegate")
	defer span.End()

	mode := req.Mode
	if mode == "" {
		mode = ModeWork
	}
	if mode != ModeWork && mode != ModeConsult {
		return nil, fmt.Errorf("%w: delegate mode must be work or consult, got %q", ports.ErrInvalidInput, mode)
	}
	if strings.TrimSpace(req.Brief) == "" {
		return nil, fmt.Errorf("%w: brief is required", ports.ErrInvalidInput)
	}
	if err := ValidateArtifactRefs(req.ArtifactRefs); err != nil {
		return nil, err
	}
	if len(req.Payload) > 0 && !json.Valid(req.Payload) {
		return nil, fmt.Errorf("%w: payload must be valid json", ports.ErrInvalidInput)
	}

	idemKey, idemHash, cached, err := s.checkIdempotency(accountID, "delegate", req.IdempotencyKey, req)
	if err != nil {
		return nil, err
	}
	if cached != nil {
		res := cached.(*DelegateResult)
		return res, nil
	}

	// 1. Tenant isolation first: verify assignee (and requester bot if any) exist in accountID (404 on mismatch).
	assigneeBot, err := s.loadTenantBot(ctx, accountID, req.AssigneeBotID)
	if err != nil {
		s.logOutcome(ctx, accountID, req.Requester.BotID, req.Requester.RunID, "not_found")
		return nil, err
	}
	requesterBotID := req.Requester.BotID
	if requesterBotID == "" && req.Requester.Kind == PartyKindBot {
		requesterBotID = req.Requester.ID
	}
	var requesterBot *bots.Bot
	if requesterBotID != "" {
		rb, err := s.loadTenantBot(ctx, accountID, requesterBotID)
		if err != nil {
			s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "not_found")
			return nil, err
		}
		requesterBot = &rb
	}

	// 2. Resolve root, parent, depth, sticky origin, and clamped approval ceiling.
	authority, parentID, err := s.resolveChildAuthority(ctx, accountID, req.ParentAssignmentID, req.RootID, req.RootRunID, req.Origin, req.StartingApprovalMode, req.Requester, requesterBot, assigneeBot)
	if err != nil {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, outcomeTag(err))
		return nil, err
	}
	if authority.Depth > MaxDelegationDepth {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "depth_limit_exceeded")
		return nil, fmt.Errorf("%w: depth %d exceeds max %d", ErrDepthLimitExceeded, authority.Depth, MaxDelegationDepth)
	}

	// 3. Dual authorization: Casbin (bot:delegate & assignment:write) + bot_grants/shared channel.
	actorSub := resolveActorSubject(req.ActorSubject, authority.DelegatedByUserID, req.Requester)
	if err := s.authorizeCasbin(ctx, accountID, actorSub, "bot", "delegate"); err != nil {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "authz_denied")
		return nil, err
	}
	if err := s.authorizeCasbin(ctx, accountID, actorSub, "assignment", "write"); err != nil {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "authz_denied")
		return nil, err
	}
	if err := s.verifyBotDelegationGrant(ctx, accountID, requesterBotID, assigneeBot.ID); err != nil {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "grant_denied")
		return nil, err
	}

	// 4. Scrub secrets before any policy check, audit record, persistence, or dispatch.
	secrets := s.secrets()
	cleanBrief := ScrubText(req.Brief, secrets)
	cleanPayload, err := ScrubJSON(req.Payload, secrets)
	if err != nil {
		return nil, err
	}

	// 5. Policy gate (ActionKindShare) + pre-dispatch audit row.
	assignmentID := strings.TrimSpace(req.ID)
	if assignmentID == "" {
		assignmentID = bots.NewULID(s.clock)
	}
	if authority.RootID == "" {
		authority.RootID = assignmentID
	}

	if err := s.enforcePolicyAndAudit(ctx, policyGateInput{
		AccountID:      accountID,
		BotID:          requesterBotID,
		ConversationID: req.Requester.ConversationID,
		RunID:          req.Requester.RunID,
		ToolName:       ToolDelegate,
		CallID:         assignmentID,
		Target:         "bot:" + assigneeBot.ID,
		TargetBotID:    assigneeBot.ID,
		Origin:         authority.Origin,
		ApprovalMode:   authority.ApprovalMode,
		Tainted:        req.RequesterTainted || authority.Depth > 1,
		Depth:          authority.Depth,
		Mode:           mode,
		PreApproved:    preApproved,
	}); err != nil {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, outcomeTag(err))
		return nil, err
	}

	// 6. Build and persist assignment.
	requester := req.Requester
	if requester.Kind == "" {
		if requesterBotID != "" {
			requester.Kind = PartyKindBot
		} else {
			requester.Kind = PartyKindPerson
		}
	}
	if requester.BotID == "" && requesterBotID != "" {
		requester.BotID = requesterBotID
	}
	if requester.ID == "" {
		requester.ID = requester.BotID
	}
	if requester.WaitID == "" {
		requester.WaitID = assignmentID
	}
	requester.ApprovalMode = authority.ApprovalMode
	requester.DelegatedByUser = authority.DelegatedByUserID
	requester.Payload = cleanPayload
	requester.ArtifactRefs = cloneArtifactRefs(req.ArtifactRefs)

	assignee := Party{
		Kind:            PartyKindBot,
		ID:              assigneeBot.ID,
		BotID:           assigneeBot.ID,
		ApprovalMode:    authority.ApprovalMode,
		DelegatedByUser: authority.DelegatedByUserID,
	}

	assignment := Assignment{
		ID:         assignmentID,
		AccountID:  accountID,
		RootID:     authority.RootID,
		ParentID:   parentID,
		Depth:      authority.Depth,
		Origin:     authority.Origin,
		Requester:  requester,
		Assignee:   assignee,
		Brief:      cleanBrief,
		Mode:       mode,
		Status:     StatusOpen,
		Deadline:   cloneTimePtr(req.Deadline),
		Tainted:    true,
		RootRunID:  authority.RootRunID,
		PolicyMode: authority.ApprovalMode,
	}

	model, err := assignmentToModel(assignment)
	if err != nil {
		return nil, err
	}
	if err := s.inTx(ctx, func(txCtx context.Context) error {
		return s.assignments.Put(txCtx, model)
	}); err != nil {
		return nil, fmt.Errorf("create assignment: %w", err)
	}

	s.publishLifecycleEvent(ctx, "assignment.created", assignment)

	res := &DelegateResult{
		Assignment: assignment,
		Authority:  authority,
	}

	// 7. Optional immediate execution of the assignee run.
	if req.ExecuteNow && s.runner != nil {
		execRes, err := s.executeAssignedTurn(ctx, accountID, assignment, assigneeBot, authority)
		if err != nil {
			return nil, err
		}
		res = execRes
	}

	s.storeIdempotency(idemKey, idemHash, res)
	span.SetAttributes(
		attribute.String("delegation.mode", string(mode)),
		attribute.Int("delegation.depth", authority.Depth),
		attribute.String("delegation.origin", string(authority.Origin)),
		attribute.String("delegation.policy_mode", string(authority.ApprovalMode)),
		attribute.String("delegation.status", string(res.Assignment.Status)),
	)
	span.SetStatus(codes.Ok, "")
	s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "delegated")
	return res, nil
}

// MessageBotRequest sends a one-way notice from a requester to another bot.
type MessageBotRequest struct {
	ID                   string
	ParentAssignmentID   string
	RootID               string
	RootRunID            string
	Origin               Origin
	StartingApprovalMode ports.PolicyMode
	Requester            Party
	TargetBotID          string
	Text                 string
	Payload              json.RawMessage
	ArtifactRefs         []ArtifactRef
	ActorSubject         string
	RequesterTainted     bool
	IdempotencyKey       string
}

// MessageBotResult is returned by MessageBot.
type MessageBotResult struct {
	Assignment Assignment `json:"assignment"`
	Notice     BotNotice  `json:"notice"`
}

// MessageBot delivers a one-way notice (mode=notify) to another bot without
// expecting a reply or waking the requester. It still enforces tenant isolation,
// depth limit 3, Casbin + grant/shared-channel checks, secret scrubbing,
// untrusted wrapping, policy.Decide, and pre-dispatch audit.
func (s *Service) MessageBot(ctx context.Context, req MessageBotRequest) (*MessageBotResult, error) {
	return s.messageBotInternal(ctx, req, false)
}

func (s *Service) messageBotInternal(ctx context.Context, req MessageBotRequest, preApproved bool) (*MessageBotResult, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	ctx, span := s.tracer.Start(ctx, "roster.message_bot")
	defer span.End()

	if strings.TrimSpace(req.Text) == "" {
		return nil, fmt.Errorf("%w: message text is required", ports.ErrInvalidInput)
	}
	if err := ValidateArtifactRefs(req.ArtifactRefs); err != nil {
		return nil, err
	}
	if len(req.Payload) > 0 && !json.Valid(req.Payload) {
		return nil, fmt.Errorf("%w: payload must be valid json", ports.ErrInvalidInput)
	}

	idemKey, idemHash, cached, err := s.checkIdempotency(accountID, "message_bot", req.IdempotencyKey, req)
	if err != nil {
		return nil, err
	}
	if cached != nil {
		return cached.(*MessageBotResult), nil
	}

	targetBot, err := s.loadTenantBot(ctx, accountID, req.TargetBotID)
	if err != nil {
		s.logOutcome(ctx, accountID, req.Requester.BotID, req.Requester.RunID, "not_found")
		return nil, err
	}
	requesterBotID := req.Requester.BotID
	if requesterBotID == "" && req.Requester.Kind == PartyKindBot {
		requesterBotID = req.Requester.ID
	}
	var requesterBot *bots.Bot
	if requesterBotID != "" {
		rb, err := s.loadTenantBot(ctx, accountID, requesterBotID)
		if err != nil {
			s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "not_found")
			return nil, err
		}
		requesterBot = &rb
	}

	authority, parentID, err := s.resolveChildAuthority(ctx, accountID, req.ParentAssignmentID, req.RootID, req.RootRunID, req.Origin, req.StartingApprovalMode, req.Requester, requesterBot, targetBot)
	if err != nil {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, outcomeTag(err))
		return nil, err
	}
	if authority.Depth > MaxDelegationDepth {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "depth_limit_exceeded")
		return nil, fmt.Errorf("%w: depth %d exceeds max %d", ErrDepthLimitExceeded, authority.Depth, MaxDelegationDepth)
	}

	actorSub := resolveActorSubject(req.ActorSubject, authority.DelegatedByUserID, req.Requester)
	if err := s.authorizeCasbin(ctx, accountID, actorSub, "bot", "delegate"); err != nil {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "authz_denied")
		return nil, err
	}
	if err := s.authorizeCasbin(ctx, accountID, actorSub, "assignment", "write"); err != nil {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "authz_denied")
		return nil, err
	}
	if err := s.verifyBotDelegationGrant(ctx, accountID, requesterBotID, targetBot.ID); err != nil {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "grant_denied")
		return nil, err
	}

	secrets := s.secrets()
	cleanText := ScrubText(req.Text, secrets)
	cleanPayload, err := ScrubJSON(req.Payload, secrets)
	if err != nil {
		return nil, err
	}

	assignmentID := strings.TrimSpace(req.ID)
	if assignmentID == "" {
		assignmentID = bots.NewULID(s.clock)
	}
	if authority.RootID == "" {
		authority.RootID = assignmentID
	}

	if err := s.enforcePolicyAndAudit(ctx, policyGateInput{
		AccountID:      accountID,
		BotID:          requesterBotID,
		ConversationID: req.Requester.ConversationID,
		RunID:          req.Requester.RunID,
		ToolName:       ToolMessageBot,
		CallID:         assignmentID,
		Target:         "bot:" + targetBot.ID,
		TargetBotID:    targetBot.ID,
		Origin:         authority.Origin,
		ApprovalMode:   authority.ApprovalMode,
		Tainted:        req.RequesterTainted || authority.Depth > 1,
		Depth:          authority.Depth,
		Mode:           ModeNotify,
		PreApproved:    preApproved,
	}); err != nil {
		s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, outcomeTag(err))
		return nil, err
	}

	source := "inter_agent"
	if requesterBotID != "" {
		source = "bot:" + requesterBotID
	}
	now := s.clock.Now().UTC()
	notice := BotNotice{
		AccountID:      accountID,
		AssignmentID:   assignmentID,
		RootID:         authority.RootID,
		RootRunID:      authority.RootRunID,
		Depth:          authority.Depth,
		Origin:         authority.Origin,
		FromBotID:      requesterBotID,
		ToBotID:        targetBot.ID,
		Text:           cleanText,
		WrappedText:    WrapInterAgentText(source, cleanText),
		Payload:        cleanPayload,
		ArtifactRefs:   cloneArtifactRefs(req.ArtifactRefs),
		Untrusted:      true,
		Source:         source,
		SentAt:         now,
		IdempotencyKey: req.IdempotencyKey,
	}

	requester := req.Requester
	if requester.Kind == "" {
		if requesterBotID != "" {
			requester.Kind = PartyKindBot
		} else {
			requester.Kind = PartyKindPerson
		}
	}
	if requester.BotID == "" {
		requester.BotID = requesterBotID
	}
	if requester.ID == "" {
		requester.ID = requester.BotID
	}
	requester.ApprovalMode = authority.ApprovalMode
	requester.DelegatedByUser = authority.DelegatedByUserID
	requester.Payload = cleanPayload
	requester.ArtifactRefs = cloneArtifactRefs(req.ArtifactRefs)

	assignment := Assignment{
		ID:        assignmentID,
		AccountID: accountID,
		RootID:    authority.RootID,
		ParentID:  parentID,
		Depth:     authority.Depth,
		Origin:    authority.Origin,
		Requester: requester,
		Assignee: Party{
			Kind:            PartyKindBot,
			ID:              targetBot.ID,
			BotID:           targetBot.ID,
			ApprovalMode:    authority.ApprovalMode,
			DelegatedByUser: authority.DelegatedByUserID,
		},
		Brief:      cleanText,
		Mode:       ModeNotify,
		Status:     StatusDone,
		Result:     "delivered",
		Tainted:    true,
		RootRunID:  authority.RootRunID,
		PolicyMode: authority.ApprovalMode,
	}

	if s.messenger != nil {
		if err := s.messenger.DeliverNotice(ctx, notice); err != nil {
			assignment.Status = StatusFailed
			assignment.Result = ScrubText(err.Error(), secrets)
			model, mErr := assignmentToModel(assignment)
			if mErr == nil {
				_ = s.inTx(ctx, func(txCtx context.Context) error {
					return s.assignments.Put(txCtx, model)
				})
			}
			s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "message_failed")
			return nil, fmt.Errorf("deliver bot notice: %w", err)
		}
	}

	model, err := assignmentToModel(assignment)
	if err != nil {
		return nil, err
	}
	if err := s.inTx(ctx, func(txCtx context.Context) error {
		return s.assignments.Put(txCtx, model)
	}); err != nil {
		return nil, fmt.Errorf("persist message_bot assignment: %w", err)
	}

	s.publishLifecycleEvent(ctx, "assignment.message", assignment)

	res := &MessageBotResult{
		Assignment: assignment,
		Notice:     notice,
	}
	s.storeIdempotency(idemKey, idemHash, res)
	span.SetStatus(codes.Ok, "")
	s.logOutcome(ctx, accountID, requesterBotID, req.Requester.RunID, "message_sent")
	return res, nil
}

// StartAssignment transitions an open or waiting assignment to StatusWorking
// and records the assignee's run ID.
func (s *Service) StartAssignment(ctx context.Context, assignmentID, assigneeRunID string) (Assignment, error) {
	return s.transitionStatus(ctx, assignmentID, StatusWorking, assigneeRunID, "")
}

// WaitAssignment transitions an open or working assignment to StatusWaiting
// (for example, while the assignee is parked waiting for human approval or a child delegation).
func (s *Service) WaitAssignment(ctx context.Context, assignmentID, waitID string) (Assignment, error) {
	return s.transitionStatus(ctx, assignmentID, StatusWaiting, "", waitID)
}

// CancelAssignment transitions an open, working, or waiting assignment to StatusCancelled.
func (s *Service) CancelAssignment(ctx context.Context, assignmentID, reason string) (Assignment, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Assignment{}, err
	}
	cur, err := s.GetAssignment(ctx, assignmentID)
	if err != nil {
		return Assignment{}, err
	}
	if cur.Status == StatusCancelled {
		return cur, nil
	}
	if !canTransition(cur.Status, StatusCancelled) {
		return Assignment{}, fmt.Errorf("%w: cannot cancel assignment in status %s", ErrInvalidTransition, cur.Status)
	}
	cur.Status = StatusCancelled
	if strings.TrimSpace(reason) != "" {
		cur.Result = ScrubText(reason, s.secrets())
	}
	model, err := assignmentToModel(cur)
	if err != nil {
		return Assignment{}, err
	}
	if err := s.inTx(ctx, func(txCtx context.Context) error {
		return s.assignments.Put(txCtx, model)
	}); err != nil {
		return Assignment{}, err
	}
	s.publishLifecycleEvent(ctx, "assignment.cancelled", cur)
	s.logOutcome(ctx, accountID, cur.Assignee.BotID, cur.Assignee.RunID, "cancelled")
	return cur, nil
}

// CompleteAssignmentRequest finalizes an assignment when the assignee finishes.
type CompleteAssignmentRequest struct {
	AssignmentID    string
	AssigneeRunID   string
	Result          string
	ResultData      json.RawMessage
	ResultArtifacts []ArtifactRef
	Usage           ports.TokenUsage
	CostMicros      int64
	Model           string
	IdempotencyKey  string
}

// CompleteAssignmentResult reports the updated assignment, attributed usage,
// and whether the requester was woken.
type CompleteAssignmentResult struct {
	Assignment    Assignment   `json:"assignment"`
	Usage         *UsageRecord `json:"usage,omitempty"`
	WokeRequester bool         `json:"woke_requester"`
}

// CompleteAssignment marks an assignment done, scrubs secrets from the result,
// attributes the assignee's token and cost usage to the root run, and wakes
// the requester's run with the untrusted-tagged result (for work/consult modes).
func (s *Service) CompleteAssignment(ctx context.Context, req CompleteAssignmentRequest) (*CompleteAssignmentResult, error) {
	return s.finalizeAssignment(ctx, req, StatusDone)
}

// FailAssignment marks an assignment failed, attributes any consumed usage to
// the root run, and wakes the requester with the failure summary (for work/consult modes).
func (s *Service) FailAssignment(ctx context.Context, req CompleteAssignmentRequest) (*CompleteAssignmentResult, error) {
	return s.finalizeAssignment(ctx, req, StatusFailed)
}

func (s *Service) finalizeAssignment(ctx context.Context, req CompleteAssignmentRequest, targetStatus AssignmentStatus) (*CompleteAssignmentResult, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	ctx, span := s.tracer.Start(ctx, "roster.assignment.complete")
	defer span.End()

	if err := ValidateArtifactRefs(req.ResultArtifacts); err != nil {
		return nil, err
	}
	if len(req.ResultData) > 0 && !json.Valid(req.ResultData) {
		return nil, fmt.Errorf("%w: result_data must be valid json", ports.ErrInvalidInput)
	}

	op := "complete:" + req.AssignmentID
	if targetStatus == StatusFailed {
		op = "fail:" + req.AssignmentID
	}
	idemKey, idemHash, cached, err := s.checkIdempotency(accountID, op, req.IdempotencyKey, req)
	if err != nil {
		return nil, err
	}
	if cached != nil {
		return cached.(*CompleteAssignmentResult), nil
	}

	cur, err := s.GetAssignment(ctx, req.AssignmentID)
	if err != nil {
		return nil, err
	}
	if !canTransition(cur.Status, targetStatus) {
		return nil, fmt.Errorf("%w: cannot move assignment from %s to %s", ErrInvalidTransition, cur.Status, targetStatus)
	}
	if cur.Status == targetStatus {
		return &CompleteAssignmentResult{
			Assignment:    cur,
			Usage:         cur.Assignee.Usage,
			WokeRequester: false,
		}, nil
	}

	secrets := s.secrets()
	cleanResult := ScrubText(req.Result, secrets)
	cleanData, err := ScrubJSON(req.ResultData, secrets)
	if err != nil {
		return nil, err
	}

	now := s.clock.Now().UTC()
	if req.AssigneeRunID != "" {
		cur.Assignee.RunID = req.AssigneeRunID
	}
	cur.Status = targetStatus
	cur.Result = cleanResult
	cur.Assignee.ResultData = cleanData
	cur.Assignee.ResultArtifacts = cloneArtifactRefs(req.ResultArtifacts)

	rootRunID := cur.RootRunID
	if rootRunID == "" {
		rootRunID = cur.RootID
	}

	var usageRec *UsageRecord
	if hasUsage(req.Usage, req.CostMicros) {
		norm := normalizeTokenUsage(req.Usage)
		usageRec = &UsageRecord{
			AccountID:    accountID,
			RootID:       cur.RootID,
			RootRunID:    rootRunID,
			AssignmentID: cur.ID,
			RunID:        cur.Assignee.RunID,
			BotID:        cur.Assignee.BotID,
			Depth:        cur.Depth,
			Model:        req.Model,
			Tokens:       norm,
			CostMicros:   req.CostMicros,
			RecordedAt:   now,
		}
		cur.Assignee.Usage = usageRec
	}

	model, err := assignmentToModel(cur)
	if err != nil {
		return nil, err
	}
	if err := s.inTx(ctx, func(txCtx context.Context) error {
		if err := s.assignments.Put(txCtx, model); err != nil {
			return err
		}
		if usageRec != nil {
			return s.attributeUsageToRootRunTx(txCtx, *usageRec)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("finalize assignment: %w", err)
	}

	if usageRec != nil && s.usageSink != nil {
		if err := s.usageSink.RecordDelegatedUsage(ctx, *usageRec); err != nil {
			return nil, fmt.Errorf("record delegated usage: %w", err)
		}
	}

	eventName := "assignment.completed"
	if targetStatus == StatusFailed {
		eventName = "assignment.failed"
	}
	s.publishLifecycleEvent(ctx, eventName, cur)

	woke := false
	if cur.Mode.ExpectsReply() && s.waker != nil {
		source := "inter_agent"
		if cur.Assignee.BotID != "" {
			source = "bot:" + cur.Assignee.BotID
		}
		wakeEv := WakeEvent{
			AccountID:       accountID,
			AssignmentID:    cur.ID,
			RootID:          cur.RootID,
			RootRunID:       rootRunID,
			RequesterBotID:  cur.Requester.BotID,
			RequesterConvID: cur.Requester.ConversationID,
			RequesterRunID:  cur.Requester.RunID,
			RequesterWaitID: cur.Requester.WaitID,
			AssigneeBotID:   cur.Assignee.BotID,
			AssigneeRunID:   cur.Assignee.RunID,
			Mode:            cur.Mode,
			Status:          cur.Status,
			Result:          cleanResult,
			ResultData:      cleanData,
			ResultArtifacts: cloneArtifactRefs(req.ResultArtifacts),
			Usage:           usageRec,
			Untrusted:       true,
			Source:          source,
			IdempotencyKey:  firstNonEmpty(req.IdempotencyKey, "wake:"+cur.ID+":"+string(cur.Status)),
			CompletedAt:     now,
		}
		if err := s.waker.WakeRequester(ctx, wakeEv); err != nil {
			s.logOutcome(ctx, accountID, cur.Assignee.BotID, cur.Assignee.RunID, "wake_failed")
			return nil, fmt.Errorf("wake requester: %w", err)
		}
		woke = true
	}

	res := &CompleteAssignmentResult{
		Assignment:    cur,
		Usage:         usageRec,
		WokeRequester: woke,
	}
	s.storeIdempotency(idemKey, idemHash, res)
	span.SetAttributes(
		attribute.String("delegation.status", string(cur.Status)),
		attribute.Bool("delegation.woke_requester", woke),
	)
	span.SetStatus(codes.Ok, "")
	s.logOutcome(ctx, accountID, cur.Assignee.BotID, cur.Assignee.RunID, string(cur.Status))
	return res, nil
}

// RecordRootUsage records direct token and cost usage incurred by the root run
// itself so UsageByRoot reflects the complete root + delegated + subagent total.
func (s *Service) RecordRootUsage(ctx context.Context, rootID, rootRunID, botID, model string, tokens ports.TokenUsage, costMicros int64) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(rootID) == "" {
		return fmt.Errorf("%w: root_id is required", ports.ErrInvalidInput)
	}
	if rootRunID == "" {
		rootRunID = rootID
	}
	rec := UsageRecord{
		AccountID:  accountID,
		RootID:     rootID,
		RootRunID:  rootRunID,
		RunID:      rootRunID,
		BotID:      botID,
		Depth:      0,
		Model:      model,
		Tokens:     normalizeTokenUsage(tokens),
		CostMicros: costMicros,
		RecordedAt: s.clock.Now().UTC(),
	}
	if err := s.inTx(ctx, func(txCtx context.Context) error {
		return s.attributeUsageToRootRunTx(txCtx, rec)
	}); err != nil {
		return err
	}
	s.rootUsageMu.Lock()
	key := accountID + "|" + rootID
	s.rootUsage[key] = append(s.rootUsage[key], rec)
	s.rootUsageMu.Unlock()
	if s.usageSink != nil {
		if err := s.usageSink.RecordDelegatedUsage(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

// UsageByRoot returns the complete token and cost usage attributed to a root
// delegation tree (root run + every delegated assignment + every subagent),
// with a deterministic per-bot breakdown.
func (s *Service) UsageByRoot(ctx context.Context, rootID string) (*RootUsageSummary, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rootID) == "" {
		return nil, fmt.Errorf("%w: root_id is required", ports.ErrInvalidInput)
	}

	assignments, err := s.ListTree(ctx, rootID)
	if err != nil {
		return nil, err
	}

	summary := &RootUsageSummary{
		AccountID: accountID,
		RootID:    rootID,
		RootRunID: rootID,
	}

	byBot := make(map[string]*BotUsageBreakdown)
	addEntry := func(rec UsageRecord) {
		if rec.RootRunID != "" && summary.RootRunID == rootID {
			summary.RootRunID = rec.RootRunID
		}
		summary.Entries = append(summary.Entries, rec)
		summary.TotalTokens = addTokenUsage(summary.TotalTokens, rec.Tokens)
		summary.TotalCostMicros += rec.CostMicros
		b, ok := byBot[rec.BotID]
		if !ok {
			b = &BotUsageBreakdown{BotID: rec.BotID}
			byBot[rec.BotID] = b
		}
		b.Runs++
		b.Tokens = addTokenUsage(b.Tokens, rec.Tokens)
		b.CostMicros += rec.CostMicros
	}

	s.rootUsageMu.RLock()
	rootEntries := append([]UsageRecord(nil), s.rootUsage[accountID+"|"+rootID]...)
	s.rootUsageMu.RUnlock()
	for _, rec := range rootEntries {
		addEntry(rec)
	}

	for _, a := range assignments {
		if a.RootRunID != "" && summary.RootRunID == rootID {
			summary.RootRunID = a.RootRunID
		}
		if a.Assignee.Usage != nil {
			addEntry(*a.Assignee.Usage)
		}
	}

	summary.ByBot = make([]BotUsageBreakdown, 0, len(byBot))
	for _, b := range byBot {
		summary.ByBot = append(summary.ByBot, *b)
	}
	sort.Slice(summary.ByBot, func(i, j int) bool {
		return summary.ByBot[i].BotID < summary.ByBot[j].BotID
	})

	return summary, nil
}

// GetAssignment loads a single assignment enforcing strict tenant isolation.
func (s *Service) GetAssignment(ctx context.Context, assignmentID string) (Assignment, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Assignment{}, err
	}
	if strings.TrimSpace(assignmentID) == "" {
		return Assignment{}, fmt.Errorf("%w: assignment_id is required", ports.ErrInvalidInput)
	}
	m, err := s.assignments.Get(ctx, assignmentID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return Assignment{}, ports.ErrNotFound
		}
		return Assignment{}, err
	}
	if m.AccountID != accountID {
		return Assignment{}, ports.ErrNotFound
	}
	return modelToAssignment(m)
}

// ListTree returns all assignments belonging to rootID within the caller's
// tenant, ordered by depth ascending then assignment ID ascending.
func (s *Service) ListTree(ctx context.Context, rootID string) ([]Assignment, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rootID) == "" {
		return nil, fmt.Errorf("%w: root_id is required", ports.ErrInvalidInput)
	}
	models, err := s.listAllAssignments(ctx, map[string]string{"root_id": rootID})
	if err != nil {
		return nil, err
	}
	out := make([]Assignment, 0, len(models))
	for _, m := range models {
		if m.AccountID != accountID {
			continue
		}
		a, err := modelToAssignment(m)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Depth != out[j].Depth {
			return out[i].Depth < out[j].Depth
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// executeAssignedTurn runs the assignee via s.runner using clamped authority,
// sticky origin, and an untrusted-tagged initial message, then transitions the
// assignment to waiting, done, or failed.
func (s *Service) executeAssignedTurn(
	ctx context.Context,
	accountID string,
	assignment Assignment,
	assigneeBot bots.Bot,
	authority EffectiveAuthority,
) (*DelegateResult, error) {
	assigneeRunID := bots.NewULID(s.clock)
	started, err := s.StartAssignment(ctx, assignment.ID, assigneeRunID)
	if err != nil {
		return nil, err
	}

	source := "inter_agent"
	if started.Requester.BotID != "" {
		source = "bot:" + started.Requester.BotID
	}
	briefText := formatDelegatedBrief(started)
	turnIn := AssigneeTurnInput{
		AccountID:      accountID,
		Assignment:     started,
		Bot:            assigneeBot,
		RunID:          assigneeRunID,
		ConversationID: firstNonEmpty(started.Assignee.ConversationID, "assign:"+started.ID),
		RootID:         started.RootID,
		RootRunID:      started.RootRunID,
		ParentRunID:    started.Requester.RunID,
		Origin:         authority.Origin,
		PolicyMode:     authority.ApprovalMode,
		Tainted:        true,
		Brief:          started.Brief,
		Payload:        started.Requester.Payload,
		ArtifactRefs:   cloneArtifactRefs(started.Requester.ArtifactRefs),
		History: []ports.Message{
			{
				Role: ports.RoleUser,
				Blocks: []ports.ContentBlock{
					{
						Kind:      ports.BlockKindText,
						Text:      briefText,
						Untrusted: true,
						Source:    source,
					},
				},
			},
		},
		Metadata: map[string]string{
			"assignment_id":    started.ID,
			"root_id":          started.RootID,
			"root_run_id":      started.RootRunID,
			"delegation_depth": strconv.Itoa(started.Depth),
			"origin":           string(authority.Origin),
			"policy_mode":      string(authority.ApprovalMode),
		},
	}

	out, runErr := s.runner.RunAssignment(ctx, turnIn)
	if runErr != nil {
		failRes, fErr := s.FailAssignment(ctx, CompleteAssignmentRequest{
			AssignmentID:  started.ID,
			AssigneeRunID: firstNonEmpty(out.RunID, assigneeRunID),
			Result:        runErr.Error(),
			Usage:         out.Usage,
			CostMicros:    out.CostMicros,
			Model:         out.Model,
		})
		if fErr != nil {
			return nil, fmt.Errorf("assignee run failed (%v) and fail transition failed: %w", runErr, fErr)
		}
		return &DelegateResult{
			Assignment:    failRes.Assignment,
			Authority:     authority,
			TurnOutput:    &out,
			WokeRequester: failRes.WokeRequester,
		}, nil
	}

	// If the assignee parked (e.g., waiting for human approval because the starting
	// conversation was in ask mode), keep the assignment in StatusWaiting.
	if out.Status == loop.StatusWaitingApproval || out.Status == loop.StatusWaitingUser {
		waiting, wErr := s.WaitAssignment(ctx, started.ID, out.WaitID)
		if wErr != nil {
			return nil, wErr
		}
		if hasUsage(out.Usage, out.CostMicros) {
			rec := UsageRecord{
				AccountID:    accountID,
				RootID:       waiting.RootID,
				RootRunID:    firstNonEmpty(waiting.RootRunID, waiting.RootID),
				AssignmentID: waiting.ID,
				RunID:        firstNonEmpty(out.RunID, assigneeRunID),
				BotID:        assigneeBot.ID,
				Depth:        waiting.Depth,
				Model:        out.Model,
				Tokens:       normalizeTokenUsage(out.Usage),
				CostMicros:   out.CostMicros,
				RecordedAt:   s.clock.Now().UTC(),
			}
			_ = s.inTx(ctx, func(txCtx context.Context) error {
				return s.attributeUsageToRootRunTx(txCtx, rec)
			})
		}
		return &DelegateResult{
			Assignment:    waiting,
			Authority:     authority,
			TurnOutput:    &out,
			WokeRequester: false,
		}, nil
	}

	if out.Status == loop.StatusFailed || out.Status == loop.StatusCancelled {
		failRes, fErr := s.FailAssignment(ctx, CompleteAssignmentRequest{
			AssignmentID:    started.ID,
			AssigneeRunID:   firstNonEmpty(out.RunID, assigneeRunID),
			Result:          firstNonEmpty(out.Result, string(out.Status)),
			ResultData:      out.ResultData,
			ResultArtifacts: out.ResultArtifacts,
			Usage:           out.Usage,
			CostMicros:      out.CostMicros,
			Model:           out.Model,
		})
		if fErr != nil {
			return nil, fErr
		}
		return &DelegateResult{
			Assignment:    failRes.Assignment,
			Authority:     authority,
			TurnOutput:    &out,
			WokeRequester: failRes.WokeRequester,
		}, nil
	}

	compRes, cErr := s.CompleteAssignment(ctx, CompleteAssignmentRequest{
		AssignmentID:    started.ID,
		AssigneeRunID:   firstNonEmpty(out.RunID, assigneeRunID),
		Result:          out.Result,
		ResultData:      out.ResultData,
		ResultArtifacts: out.ResultArtifacts,
		Usage:           out.Usage,
		CostMicros:      out.CostMicros,
		Model:           out.Model,
	})
	if cErr != nil {
		return nil, cErr
	}
	return &DelegateResult{
		Assignment:    compRes.Assignment,
		Authority:     authority,
		TurnOutput:    &out,
		WokeRequester: compRes.WokeRequester,
	}, nil
}

// ParkRequesterWaker adapts *park.Manager to RequesterWaker so completing a
// delegated assignment resumes the requester's parked run with the assignee's
// result marked untrusted.
type ParkRequesterWaker struct {
	Manager *park.Manager
}

// WakeRequester resumes the requester's parked run in park.Manager.
func (w *ParkRequesterWaker) WakeRequester(ctx context.Context, ev WakeEvent) error {
	if w == nil || w.Manager == nil {
		return fmt.Errorf("%w: park manager is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(ev.RequesterRunID) == "" {
		return fmt.Errorf("%w: requester run_id is required to wake parked run", ports.ErrInvalidInput)
	}
	waitID := firstNonEmpty(ev.RequesterWaitID, ev.AssignmentID)
	payload, err := json.Marshal(map[string]any{
		"assignment_id": ev.AssignmentID,
		"assignee_bot":  ev.AssigneeBotID,
		"status":        ev.Status,
		"result":        ev.Result,
		"result_data":   ev.ResultData,
	})
	if err != nil {
		return fmt.Errorf("marshal wake payload: %w", err)
	}
	_, err = w.Manager.Resume(ctx, park.ResumeRequest{
		RunID:          ev.RequesterRunID,
		WaitID:         waitID,
		AccountID:      ev.AccountID,
		IdempotencyKey: ev.IdempotencyKey,
		User: &park.UserAnswer{
			Text: ev.Result,
			ToolOutput: &ports.ToolOutput{
				Content: string(payload),
				IsError: ev.Status == StatusFailed || ev.Status == StatusCancelled,
			},
			Untrusted:  true,
			Source:     firstNonEmpty(ev.Source, "inter_agent"),
			AnsweredBy: firstNonEmpty(ev.Source, "inter_agent"),
			AnsweredAt: ev.CompletedAt,
		},
	})
	return err
}

// LoopAssigneeRunner adapts a loop.Executor (e.g. *loop.Runner) to AssigneeRunner,
// strictly enforcing the clamped PolicyMode, sticky Origin, and untrusted brief.
type LoopAssigneeRunner struct {
	Executor      loop.Executor
	DefaultModels registry.ModelRoles
	Tools         []ports.ToolSpec
}

// RunAssignment executes the assignee turn on loop.Executor.
func (r *LoopAssigneeRunner) RunAssignment(ctx context.Context, in AssigneeTurnInput) (AssigneeTurnOutput, error) {
	if r == nil || r.Executor == nil {
		return AssigneeTurnOutput{}, fmt.Errorf("%w: loop executor is required", ports.ErrInvalidInput)
	}
	models := resolveBotModelRoles(in.Bot.Models, r.DefaultModels)
	effectiveMode := EffectiveApprovalMode(in.PolicyMode, ParsePolicyMode(in.Bot.ApprovalMode))
	delIdentity := interpolate.Identity{
		BotID:        in.Bot.ID,
		Name:         strings.TrimSpace(in.Bot.Name),
		DisplayName:  interpolate.ResolveDisplayName("", in.Bot.Name, ""),
		AccountID:    in.AccountID,
		PlatformName: interpolate.DefaultPlatformName,
		RoutingMode:  interpolate.ParseRoutingFromModelsJSON(string(in.Bot.Models), models.Main.Effort, models.Main.Model),
		Model:        models.Main.Model,
		Scenario:     "delegate",
	}.WithClock(time.Now().UTC(), "UTC").Normalized()
	res, err := r.Executor.Execute(ctx, &loop.Run{
		ID:             in.RunID,
		AccountID:      in.AccountID,
		BotID:          in.Bot.ID,
		ConversationID: in.ConversationID,
		Origin:         in.Origin.LoopOrigin(),
		ParentRunID:    in.ParentRunID,
		Identity:       &delIdentity,
		Soul:           in.Bot.Instructions,
		MemoryOn:       in.Bot.MemoryOn,
		History:        in.History,
		ExtraTools:     filterToolSpecs(r.Tools, in.AllowedTools),
		Models:         models,
		PolicyMode:     effectiveMode,
		Metadata:       in.Metadata,
	})
	if err != nil {
		return AssigneeTurnOutput{}, err
	}
	return AssigneeTurnOutput{
		RunID:  res.RunID,
		Status: res.Status,
		Result: extractMessageText(res.FinalMessage),
		Usage:  res.Usage,
		Model:  modelRefString(models.Main),
	}, nil
}

// ParkAssigneeRunner adapts *park.Manager to AssigneeRunner, enforcing the
// clamped PolicyMode, sticky Origin, and untrusted brief while supporting
// durable parking when the starting conversation's ask mode triggers approval.
type ParkAssigneeRunner struct {
	Manager       *park.Manager
	DefaultModels registry.ModelRoles
	Tools         []ports.ToolSpec
}

// RunAssignment executes the assignee turn through park.Manager.
func (r *ParkAssigneeRunner) RunAssignment(ctx context.Context, in AssigneeTurnInput) (AssigneeTurnOutput, error) {
	if r == nil || r.Manager == nil {
		return AssigneeTurnOutput{}, fmt.Errorf("%w: park manager is required", ports.ErrInvalidInput)
	}
	models := resolveBotModelRoles(in.Bot.Models, r.DefaultModels)
	effectiveMode := EffectiveApprovalMode(in.PolicyMode, ParsePolicyMode(in.Bot.ApprovalMode))
	delIdentity := interpolate.Identity{
		BotID:        in.Bot.ID,
		Name:         strings.TrimSpace(in.Bot.Name),
		DisplayName:  interpolate.ResolveDisplayName("", in.Bot.Name, ""),
		AccountID:    in.AccountID,
		PlatformName: interpolate.DefaultPlatformName,
		RoutingMode:  interpolate.ParseRoutingFromModelsJSON(string(in.Bot.Models), models.Main.Effort, models.Main.Model),
		Model:        models.Main.Model,
		Scenario:     "delegate",
	}.WithClock(time.Now().UTC(), "UTC").Normalized()
	res, err := r.Manager.Execute(ctx, &loop.Run{
		ID:             in.RunID,
		AccountID:      in.AccountID,
		BotID:          in.Bot.ID,
		ConversationID: in.ConversationID,
		Origin:         in.Origin.LoopOrigin(),
		ParentRunID:    in.ParentRunID,
		Identity:       &delIdentity,
		Soul:           in.Bot.Instructions,
		MemoryOn:       in.Bot.MemoryOn,
		History:        in.History,
		ExtraTools:     filterToolSpecs(r.Tools, in.AllowedTools),
		Models:         models,
		PolicyMode:     effectiveMode,
		Metadata:       in.Metadata,
	})
	if err != nil {
		return AssigneeTurnOutput{}, err
	}
	return AssigneeTurnOutput{
		RunID:  res.RunID,
		Status: res.Status,
		WaitID: res.WaitID,
		Result: extractMessageText(res.FinalMessage),
		Usage:  res.Usage,
		Model:  modelRefString(models.Main),
	}, nil
}

func extractMessageText(msg *ports.Message) string {
	if msg == nil {
		return ""
	}
	return msg.Text()
}

// ToolBindingOptions configures how delegate, message_bot, and spawn_subagents
// tools are registered on a loop.ToolRegistry.
type ToolBindingOptions struct {
	// ParentAssignmentID is set when the bound bot is itself executing a delegated assignment.
	ParentAssignmentID string
	// RootID overrides the root tree ID for depth-1 delegations.
	RootID string
	// RootRunID overrides the root run ID for cost attribution.
	RootRunID string
	// StartingApprovalMode sets the conversation's starting approval ceiling for tool calls.
	StartingApprovalMode ports.PolicyMode
	// ActorSubject is the Casbin subject of the user who initiated the root conversation.
	ActorSubject string
	// AllowedSubagentTools is the parent's tool list used to enforce narrowed subagent tool sets.
	AllowedSubagentTools []string
	// ParkRequesterWhenAsync causes the delegate tool to return park.WaitUserError
	// so park.Manager durably parks the requester until the assignee finishes.
	ParkRequesterWhenAsync bool
	// ExecuteNow causes the delegate tool to invoke the assignee synchronously when not parking.
	ExecuteNow bool
}

// RegisterTools binds delegate, message_bot, and spawn_subagents onto reg with
// ActionKindShare and Untrusted("inter_agent") metadata so loop.Runner and
// park.Manager enforce policy, audit, and taint tracking automatically.
func (s *Service) RegisterTools(reg *loop.ToolRegistry, opts ToolBindingOptions) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}

	if err := reg.Register(ToolDelegate, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			BotID        string          `json:"bot_id"`
			Brief        string          `json:"brief"`
			Mode         AssignmentMode  `json:"mode"`
			Payload      json.RawMessage `json:"payload"`
			ArtifactRefs []ArtifactRef   `json:"artifact_refs"`
		}
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{}, fmt.Errorf("%w: invalid delegate args: %v", ports.ErrInvalidInput, err)
		}
		origin, err := ParseOrigin(tc.Origin)
		if err != nil {
			origin = OriginOutside
		}
		preApproved := tc.Decision.Outcome == ports.PolicyOutcomeAllow
		res, err := s.delegateInternal(ctx, DelegateRequest{
			ParentAssignmentID:   opts.ParentAssignmentID,
			RootID:               firstNonEmpty(opts.RootID, tc.RunID),
			RootRunID:            firstNonEmpty(opts.RootRunID, tc.RunID),
			Origin:               origin,
			StartingApprovalMode: opts.StartingApprovalMode,
			Requester: Party{
				Kind:           PartyKindBot,
				ID:             tc.BotID,
				BotID:          tc.BotID,
				ConversationID: tc.ConversationID,
				RunID:          tc.RunID,
			},
			AssigneeBotID: args.BotID,
			Brief:         args.Brief,
			Payload:       args.Payload,
			ArtifactRefs:  args.ArtifactRefs,
			Mode:          args.Mode,
			ActorSubject:  opts.ActorSubject,
			ExecuteNow:    opts.ExecuteNow && !opts.ParkRequesterWhenAsync,
		}, preApproved)
		if err != nil {
			return loop.ToolResult{}, err
		}
		if opts.ParkRequesterWhenAsync && res.Assignment.Status.IsOpen() {
			return loop.ToolResult{}, park.NewWaitUserError(park.WaitUserRequest{
				WaitID:    res.Assignment.ID,
				Kind:      "delegation",
				Summary:   "waiting for delegated assignment " + res.Assignment.ID,
				SkipEvent: true,
			})
		}
		out, _ := json.Marshal(map[string]any{
			"assignment_id": res.Assignment.ID,
			"status":        res.Assignment.Status,
			"result":        res.Assignment.Result,
		})
		return loop.ToolResult{
			Content:   string(out),
			Untrusted: true,
			Source:    "bot:" + res.Assignment.Assignee.BotID,
			Summary:   "delegated to bot " + res.Assignment.Assignee.BotID,
		}, nil
	}, nil, loop.WithActionKind(ports.ActionKindShare), loop.WithUntrusted("inter_agent")); err != nil {
		return err
	}

	if err := reg.Register(ToolMessageBot, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			BotID        string          `json:"bot_id"`
			Text         string          `json:"text"`
			Payload      json.RawMessage `json:"payload"`
			ArtifactRefs []ArtifactRef   `json:"artifact_refs"`
		}
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{}, fmt.Errorf("%w: invalid message_bot args: %v", ports.ErrInvalidInput, err)
		}
		origin, err := ParseOrigin(tc.Origin)
		if err != nil {
			origin = OriginOutside
		}
		preApproved := tc.Decision.Outcome == ports.PolicyOutcomeAllow
		res, err := s.messageBotInternal(ctx, MessageBotRequest{
			ParentAssignmentID:   opts.ParentAssignmentID,
			RootID:               firstNonEmpty(opts.RootID, tc.RunID),
			RootRunID:            firstNonEmpty(opts.RootRunID, tc.RunID),
			Origin:               origin,
			StartingApprovalMode: opts.StartingApprovalMode,
			Requester: Party{
				Kind:           PartyKindBot,
				ID:             tc.BotID,
				BotID:          tc.BotID,
				ConversationID: tc.ConversationID,
				RunID:          tc.RunID,
			},
			TargetBotID:  args.BotID,
			Text:         args.Text,
			Payload:      args.Payload,
			ArtifactRefs: args.ArtifactRefs,
			ActorSubject: opts.ActorSubject,
		}, preApproved)
		if err != nil {
			return loop.ToolResult{}, err
		}
		out, _ := json.Marshal(map[string]any{
			"assignment_id": res.Assignment.ID,
			"status":        res.Assignment.Status,
		})
		return loop.ToolResult{
			Content:   string(out),
			Untrusted: true,
			Source:    "bot:" + args.BotID,
			Summary:   "messaged bot " + args.BotID,
		}, nil
	}, nil, loop.WithActionKind(ports.ActionKindShare), loop.WithUntrusted("inter_agent")); err != nil {
		return err
	}

	if err := reg.Register(ToolSpawnSubagents, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			Tasks        []SubagentTask `json:"tasks"`
			AllowedTools []string       `json:"allowed_tools"`
		}
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{}, fmt.Errorf("%w: invalid spawn_subagents args: %v", ports.ErrInvalidInput, err)
		}
		origin, err := ParseOrigin(tc.Origin)
		if err != nil {
			origin = OriginOutside
		}
		preApproved := tc.Decision.Outcome == ports.PolicyOutcomeAllow
		res, err := s.spawnSubagentsInternal(ctx, SpawnSubagentsRequest{
			ParentAssignmentID:   opts.ParentAssignmentID,
			RootID:               firstNonEmpty(opts.RootID, tc.RunID),
			RootRunID:            firstNonEmpty(opts.RootRunID, tc.RunID),
			Origin:               origin,
			StartingApprovalMode: opts.StartingApprovalMode,
			BotID:                tc.BotID,
			Requester: Party{
				Kind:           PartyKindBot,
				ID:             tc.BotID,
				BotID:          tc.BotID,
				ConversationID: tc.ConversationID,
				RunID:          tc.RunID,
			},
			ParentTools:  opts.AllowedSubagentTools,
			AllowedTools: args.AllowedTools,
			Tasks:        args.Tasks,
			ActorSubject: opts.ActorSubject,
		}, preApproved)
		if err != nil {
			return loop.ToolResult{}, err
		}
		out, _ := json.Marshal(res)
		return loop.ToolResult{
			Content:   string(out),
			Untrusted: true,
			Source:    "subagent:" + tc.BotID,
			Summary:   fmt.Sprintf("spawned %d subagents", len(res.Results)),
		}, nil
	}, nil, loop.WithActionKind(ports.ActionKindShare), loop.WithUntrusted("inter_agent")); err != nil {
		return err
	}

	return nil
}

// --- internal helpers ---

func (s *Service) resolveChildAuthority(
	ctx context.Context,
	accountID string,
	parentAssignmentID string,
	rootID string,
	rootRunID string,
	origin Origin,
	startingApprovalMode ports.PolicyMode,
	requester Party,
	requesterBot *bots.Bot,
	assigneeBot bots.Bot,
) (EffectiveAuthority, string, error) {
	assigneeMode := ParsePolicyMode(assigneeBot.ApprovalMode)

	if strings.TrimSpace(parentAssignmentID) != "" {
		parent, err := s.GetAssignment(ctx, parentAssignmentID)
		if err != nil {
			return EffectiveAuthority{}, "", err
		}
		if parent.Status.IsTerminal() {
			return EffectiveAuthority{}, "", fmt.Errorf("%w: cannot delegate under terminal parent assignment (%s)", ErrInvalidTransition, parent.Status)
		}
		parentAuth := EffectiveAuthority{
			RootID:             parent.RootID,
			RootRunID:          firstNonEmpty(parent.RootRunID, parent.RootID),
			RootConversationID: parent.Requester.ConversationID,
			Origin:             InheritOrigin(parent.Origin),
			ApprovalMode:       ParsePolicyMode(string(parent.PolicyMode)),
			Depth:              parent.Depth,
			DelegatedByUserID:  firstNonEmpty(parent.Assignee.DelegatedByUser, parent.Requester.DelegatedByUser),
			Tainted:            true,
		}
		return DeriveChildAuthority(parentAuth, assigneeMode), parent.ID, nil
	}

	parsedOrigin, err := ParseOrigin(string(origin))
	if err != nil {
		return EffectiveAuthority{}, "", err
	}

	// Starting conversation's approval mode sets the ceiling. If omitted, fail closed to ask
	// unless requesterBot is explicitly stricter (ask is already strictest).
	startMode := ParsePolicyMode(string(startingApprovalMode))
	if requesterBot != nil {
		startMode = EffectiveApprovalMode(startMode, ParsePolicyMode(requesterBot.ApprovalMode))
	}
	effectiveMode := EffectiveApprovalMode(startMode, assigneeMode)

	resolvedRootRun := firstNonEmpty(rootRunID, requester.RunID, rootID)
	resolvedRootID := firstNonEmpty(rootID, resolvedRootRun)

	return EffectiveAuthority{
		RootID:             resolvedRootID,
		RootRunID:          resolvedRootRun,
		RootConversationID: requester.ConversationID,
		Origin:             parsedOrigin,
		ApprovalMode:       effectiveMode,
		Depth:              1,
		DelegatedByUserID:  requester.DelegatedByUser,
		Tainted:            true,
	}, "", nil
}

type policyGateInput struct {
	AccountID      string
	BotID          string
	ConversationID string
	RunID          string
	ToolName       string
	CallID         string
	Target         string
	TargetBotID    string
	Origin         Origin
	ApprovalMode   ports.PolicyMode
	Tainted        bool
	Depth          int
	Mode           AssignmentMode
	SubagentCount  int
	NarrowedTools  []string
	PreApproved    bool
}

func (s *Service) enforcePolicyAndAudit(ctx context.Context, in policyGateInput) error {
	meta := map[string]string{
		"target_bot":       in.TargetBotID,
		"delegation_depth": strconv.Itoa(in.Depth),
		"mode":             string(in.Mode),
		"origin":           string(in.Origin),
	}
	if in.SubagentCount > 0 {
		meta["subagent_count"] = strconv.Itoa(in.SubagentCount)
	}
	if len(in.NarrowedTools) > 0 {
		meta["narrowed_tools"] = strings.Join(in.NarrowedTools, ",")
	}

	safeArgs, _ := json.Marshal(meta)
	policyReq := ports.PolicyRequest{
		AccountID:      in.AccountID,
		BotID:          in.BotID,
		ConversationID: in.ConversationID,
		RunID:          in.RunID,
		Origin:         in.Origin.LoopOrigin(),
		Mode:           in.ApprovalMode,
		Tainted:        in.Tainted,
		Kind:           ports.ActionKindShare,
		Call: ports.ToolCall{
			ID:        in.CallID,
			Name:      in.ToolName,
			Arguments: safeArgs,
		},
		Target:   in.Target,
		Metadata: meta,
	}

	decision := ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeAllow,
		Reason:  "delegation allowed",
	}
	if !in.PreApproved && s.policy != nil {
		var err error
		decision, err = s.policy.Decide(ctx, policyReq)
		if err != nil {
			return fmt.Errorf("policy decide %s: %w", in.ToolName, err)
		}
	}

	// Write audit row BEFORE dispatch; fail closed if audit persistence fails.
	auditOutcome := "allowed"
	if decision.Outcome == ports.PolicyOutcomeDeny {
		auditOutcome = "denied"
	} else if decision.Outcome == ports.PolicyOutcomeAsk {
		auditOutcome = "ask"
	}
	if s.audit != nil && !in.PreApproved {
		if _, err := s.audit.Record(ctx, loop.AuditEntry{
			AccountID:      in.AccountID,
			BotID:          in.BotID,
			ConversationID: in.ConversationID,
			RunID:          in.RunID,
			Origin:         in.Origin.LoopOrigin(),
			CallID:         in.CallID,
			ToolName:       in.ToolName,
			Kind:           ports.ActionKindShare,
			Decision:       decision,
			Outcome:        auditOutcome,
			At:             s.clock.Now().UTC(),
		}); err != nil {
			return fmt.Errorf("%w: %v", ErrAuditFailed, err)
		}
	}

	switch decision.Outcome {
	case ports.PolicyOutcomeAllow:
		return nil
	case ports.PolicyOutcomeAsk:
		if s.approvals != nil {
			approved, err := s.approvals.AwaitApproval(ctx, policyReq, decision)
			if err != nil {
				return fmt.Errorf("await approval for %s: %w", in.ToolName, err)
			}
			if approved {
				return nil
			}
			return fmt.Errorf("%w: %s", ErrPolicyDenied, firstNonEmpty(decision.Reason, "approval rejected"))
		}
		return fmt.Errorf("%w: %s", ErrApprovalRequired, firstNonEmpty(decision.Reason, "human approval required"))
	default:
		return fmt.Errorf("%w: %s", ErrPolicyDenied, firstNonEmpty(decision.Reason, "policy denied"))
	}
}

func (s *Service) transitionStatus(ctx context.Context, assignmentID string, next AssignmentStatus, assigneeRunID, waitID string) (Assignment, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Assignment{}, err
	}
	cur, err := s.GetAssignment(ctx, assignmentID)
	if err != nil {
		return Assignment{}, err
	}
	if !canTransition(cur.Status, next) {
		return Assignment{}, fmt.Errorf("%w: cannot move assignment from %s to %s", ErrInvalidTransition, cur.Status, next)
	}
	cur.Status = next
	if assigneeRunID != "" {
		cur.Assignee.RunID = assigneeRunID
	}
	if waitID != "" {
		cur.Assignee.WaitID = waitID
	}
	model, err := assignmentToModel(cur)
	if err != nil {
		return Assignment{}, err
	}
	if err := s.inTx(ctx, func(txCtx context.Context) error {
		return s.assignments.Put(txCtx, model)
	}); err != nil {
		return Assignment{}, err
	}
	s.publishLifecycleEvent(ctx, "assignment.updated", cur)
	s.logOutcome(ctx, accountID, cur.Assignee.BotID, cur.Assignee.RunID, string(next))
	return cur, nil
}

// persistedRunUsage is merged into the root bots.Run.Usage JSON column when RunRepo is wired.
type persistedRunUsage struct {
	TotalTokens     ports.TokenUsage             `json:"total_tokens"`
	TotalCostMicros int64                        `json:"total_cost_micros"`
	ByBot           map[string]BotUsageBreakdown `json:"by_bot"`
}

func (s *Service) attributeUsageToRootRunTx(ctx context.Context, rec UsageRecord) error {
	if s.runs == nil || strings.TrimSpace(rec.RootRunID) == "" {
		return nil
	}
	s.rootRunUsageMu.Lock()
	defer s.rootRunUsageMu.Unlock()
	rootRun, err := s.runs.Get(ctx, rec.RootRunID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("load root run %s for usage attribution: %w", rec.RootRunID, err)
	}
	if rootRun.AccountID != rec.AccountID {
		return nil
	}

	var agg persistedRunUsage
	if rootRun.Usage != nil && len(*rootRun.Usage) > 0 {
		_ = json.Unmarshal(*rootRun.Usage, &agg)
	}
	if agg.ByBot == nil {
		agg.ByBot = make(map[string]BotUsageBreakdown)
	}
	agg.TotalTokens = addTokenUsage(agg.TotalTokens, rec.Tokens)
	agg.TotalCostMicros += rec.CostMicros
	b := agg.ByBot[rec.BotID]
	b.BotID = rec.BotID
	b.Runs++
	b.Tokens = addTokenUsage(b.Tokens, rec.Tokens)
	b.CostMicros += rec.CostMicros
	agg.ByBot[rec.BotID] = b

	encoded, err := json.Marshal(agg)
	if err != nil {
		return fmt.Errorf("marshal root run usage: %w", err)
	}
	raw := bots.JSON(encoded)
	rootRun.Usage = &raw
	return s.runs.Put(ctx, rootRun)
}

func (s *Service) listAllAssignments(ctx context.Context, filter map[string]string) ([]bots.Assignment, error) {
	var all []bots.Assignment
	cursor := ""
	for {
		page, err := s.assignments.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  200,
			Filter: filter,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (s *Service) publishLifecycleEvent(ctx context.Context, kind string, a Assignment) {
	if s.bus == nil {
		return
	}
	// Never include brief/message/result content or secrets in bus events.
	payload, err := json.Marshal(map[string]any{
		"kind":          kind,
		"assignment_id": a.ID,
		"account_id":    a.AccountID,
		"root_id":       a.RootID,
		"parent_id":     a.ParentID,
		"depth":         a.Depth,
		"origin":        a.Origin,
		"mode":          a.Mode,
		"status":        a.Status,
		"requester_bot": a.Requester.BotID,
		"assignee_bot":  a.Assignee.BotID,
		"at":            s.clock.Now().UTC(),
	})
	if err != nil {
		return
	}
	_ = s.bus.Publish(ctx, "assignment."+a.AccountID, payload)
}

func (s *Service) logOutcome(ctx context.Context, accountID, botID, runID, outcome string) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, "ros.ros_delegate",
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func (s *Service) inTx(ctx context.Context, fn func(context.Context) error) error {
	if s.tx == nil {
		return fn(ctx)
	}
	return s.tx.InTx(ctx, fn)
}

func (s *Service) secrets() []string {
	if s.knownSecrets == nil {
		return nil
	}
	return s.knownSecrets()
}

func (s *Service) checkIdempotency(accountID, op, key string, payload any) (string, string, any, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", "", nil, nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, err
	}
	hash := sha256Hex(raw)
	fullKey := accountID + "|" + op + "|" + key

	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	if existing, ok := s.idem[fullKey]; ok {
		if existing.hash != hash {
			return "", "", nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
		}
		return fullKey, hash, existing.response, nil
	}
	return fullKey, hash, nil, nil
}

func (s *Service) storeIdempotency(fullKey, hash string, resp any) {
	if fullKey == "" {
		return
	}
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	if len(s.idem) >= maxIdempotencyEntries {
		for k := range s.idem {
			delete(s.idem, k)
			if len(s.idem) < maxIdempotencyEntries/2 {
				break
			}
		}
	}
	s.idem[fullKey] = idemEntry{hash: hash, response: resp}
}

// --- serialization helpers ---

type storedRequester struct {
	Party
	RootRunID  string           `json:"root_run_id,omitempty"`
	PolicyMode ports.PolicyMode `json:"policy_mode,omitempty"`
	Tainted    bool             `json:"tainted,omitempty"`
}

func assignmentToModel(a Assignment) (bots.Assignment, error) {
	reqJSON, err := json.Marshal(storedRequester{
		Party:      a.Requester,
		RootRunID:  a.RootRunID,
		PolicyMode: a.PolicyMode,
		Tainted:    a.Tainted,
	})
	if err != nil {
		return bots.Assignment{}, fmt.Errorf("marshal assignment requester: %w", err)
	}
	assJSON, err := json.Marshal(a.Assignee)
	if err != nil {
		return bots.Assignment{}, fmt.Errorf("marshal assignment assignee: %w", err)
	}
	var parentPtr *string
	if strings.TrimSpace(a.ParentID) != "" {
		p := a.ParentID
		parentPtr = &p
	}
	var resultPtr *string
	if a.Result != "" {
		r := a.Result
		resultPtr = &r
	}
	return bots.Assignment{
		ID:        a.ID,
		AccountID: a.AccountID,
		RootID:    a.RootID,
		ParentID:  parentPtr,
		Depth:     a.Depth,
		Origin:    string(a.Origin),
		Requester: bots.JSON(reqJSON),
		Assignee:  bots.JSON(assJSON),
		Brief:     a.Brief,
		Mode:      string(a.Mode),
		Status:    string(a.Status),
		Result:    resultPtr,
		Deadline:  cloneTimePtr(a.Deadline),
	}, nil
}

func modelToAssignment(m bots.Assignment) (Assignment, error) {
	var req storedRequester
	if len(m.Requester) > 0 {
		if err := json.Unmarshal(m.Requester, &req); err != nil {
			return Assignment{}, fmt.Errorf("unmarshal assignment requester: %w", err)
		}
	}
	var ass Party
	if len(m.Assignee) > 0 {
		if err := json.Unmarshal(m.Assignee, &ass); err != nil {
			return Assignment{}, fmt.Errorf("unmarshal assignment assignee: %w", err)
		}
	}
	origin, err := ParseOrigin(m.Origin)
	if err != nil {
		origin = OriginOutside
	}
	policyMode := req.PolicyMode
	if policyMode == "" {
		policyMode = ass.ApprovalMode
	}
	if policyMode == "" {
		policyMode = req.ApprovalMode
	}
	policyMode = ParsePolicyMode(string(policyMode))

	parentID := ""
	if m.ParentID != nil {
		parentID = *m.ParentID
	}
	res := ""
	if m.Result != nil {
		res = *m.Result
	}
	return Assignment{
		ID:         m.ID,
		AccountID:  m.AccountID,
		RootID:     m.RootID,
		ParentID:   parentID,
		Depth:      m.Depth,
		Origin:     origin,
		Requester:  req.Party,
		Assignee:   ass,
		Brief:      m.Brief,
		Mode:       AssignmentMode(m.Mode),
		Status:     AssignmentStatus(m.Status),
		Result:     res,
		Deadline:   cloneTimePtr(m.Deadline),
		Tainted:    req.Tainted || m.Depth > 0,
		RootRunID:  firstNonEmpty(req.RootRunID, m.RootID),
		PolicyMode: policyMode,
	}, nil
}

func formatDelegatedBrief(a Assignment) string {
	var b strings.Builder
	b.WriteString("Delegated ")
	b.WriteString(string(a.Mode))
	b.WriteString(" assignment (id=")
	b.WriteString(a.ID)
	b.WriteString(", depth=")
	b.WriteString(strconv.Itoa(a.Depth))
	b.WriteString("):\n")
	b.WriteString(a.Brief)
	if len(a.Requester.Payload) > 0 {
		b.WriteString("\n\nStructured payload:\n")
		b.Write(a.Requester.Payload)
	}
	if len(a.Requester.ArtifactRefs) > 0 {
		b.WriteString("\n\nArtifact refs: ")
		names := make([]string, 0, len(a.Requester.ArtifactRefs))
		for _, r := range a.Requester.ArtifactRefs {
			names = append(names, r.BlobID+"(sha256:"+r.SHA256[:12]+")")
		}
		b.WriteString(strings.Join(names, ", "))
	}
	return b.String()
}

func modelRefString(ref registry.ModelRef) string {
	if ref.Engine == "" {
		return ref.Model
	}
	if ref.Model == "" {
		return ref.Engine
	}
	return ref.Engine + ":" + ref.Model
}

func resolveBotModelRoles(raw bots.JSON, defaults registry.ModelRoles) registry.ModelRoles {
	roles := defaults
	if len(raw) == 0 {
		return roles
	}
	var parsed registry.ModelRoles
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return roles
	}
	if parsed.Main.Engine != "" && parsed.Main.Model != "" {
		roles.Main = parsed.Main
	}
	if parsed.Computer != nil && parsed.Computer.Engine != "" && parsed.Computer.Model != "" {
		roles.Computer = parsed.Computer
	}
	if parsed.Approval != nil && parsed.Approval.Engine != "" && parsed.Approval.Model != "" {
		roles.Approval = parsed.Approval
	}
	if parsed.Upkeep != nil && parsed.Upkeep.Engine != "" && parsed.Upkeep.Model != "" {
		roles.Upkeep = parsed.Upkeep
	}
	return roles
}

func resolveActorSubject(explicit, delegatedBy string, requester Party) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if s := strings.TrimSpace(delegatedBy); s != "" {
		if strings.Contains(s, ":") {
			return s
		}
		return "user:" + s
	}
	if requester.Kind == PartyKindPerson && strings.TrimSpace(requester.ID) != "" {
		if strings.Contains(requester.ID, ":") {
			return requester.ID
		}
		return "user:" + requester.ID
	}
	return ""
}

func normalizeTokenUsage(u ports.TokenUsage) ports.TokenUsage {
	if u.TotalTokens == 0 {
		u.TotalTokens = u.InputTokens + u.OutputTokens + u.CacheReadTokens + u.CacheWriteTokens
	}
	return u
}

func addTokenUsage(a, b ports.TokenUsage) ports.TokenUsage {
	b = normalizeTokenUsage(b)
	a = normalizeTokenUsage(a)
	return ports.TokenUsage{
		InputTokens:      a.InputTokens + b.InputTokens,
		OutputTokens:     a.OutputTokens + b.OutputTokens,
		CacheReadTokens:  a.CacheReadTokens + b.CacheReadTokens,
		CacheWriteTokens: a.CacheWriteTokens + b.CacheWriteTokens,
		TotalTokens:      a.TotalTokens + b.TotalTokens,
	}
}

func hasUsage(u ports.TokenUsage, costMicros int64) bool {
	return u.InputTokens > 0 || u.OutputTokens > 0 || u.CacheReadTokens > 0 || u.CacheWriteTokens > 0 || u.TotalTokens > 0 || costMicros > 0
}

func outcomeTag(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrDepthLimitExceeded):
		return "depth_limit_exceeded"
	case errors.Is(err, ErrDelegationNotGranted):
		return "grant_denied"
	case errors.Is(err, ErrForbidden):
		return "authz_denied"
	case errors.Is(err, ErrPolicyDenied):
		return "policy_denied"
	case errors.Is(err, ErrApprovalRequired):
		return "approval_required"
	case errors.Is(err, ErrAuditFailed):
		return "audit_failed"
	case errors.Is(err, ports.ErrNotFound):
		return "not_found"
	default:
		return "error"
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := t.UTC()
	return &cp
}

func cloneArtifactRefs(in []ArtifactRef) []ArtifactRef {
	if len(in) == 0 {
		return nil
	}
	out := make([]ArtifactRef, len(in))
	copy(out, in)
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now().UTC() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

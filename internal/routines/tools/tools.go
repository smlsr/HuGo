// Package tools implements HUGO's chat-driven routine tools (`routine_create`,
// `routine_update`, and `check_back`) with cron/natural-schedule validation,
// IANA time zone handling, interactive RoutineCard responses (rule, zone, next
// three fire times, Edit/Pause/Undo actions), policy.Decide + POL-CARDS
// approval gating, fail-closed pre-mutation audit logging, untrusted
// prompt-injection escalation defense, and secret scrubbing (ticket RTN-TOOLS;
// docs/spec/DESIGN.md §14, docs/spec/DOMAIN-FLOWS.md F2/F8).
package tools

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
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ToolRoutineCreate is the built-in chat tool for creating a scheduled or one-shot routine.
	ToolRoutineCreate = "routine_create"
	// ToolRoutineUpdate is the built-in chat tool for updating an existing routine.
	ToolRoutineUpdate = "routine_update"
	// ToolCheckBack is the built-in chat tool for scheduling a one-shot follow-up on the same conversation.
	ToolCheckBack = "check_back"

	// EventRtnTools is the canonical structured log event name for RTN-TOOLS outcomes.
	EventRtnTools = "rtn.rtn_tools"

	// CardActionEdit identifies the Edit action on a routine confirmation card.
	CardActionEdit = "edit"
	// CardActionPause identifies the Pause action on a routine confirmation card.
	CardActionPause = "pause"
	// CardActionUndo identifies the Undo action on a routine confirmation card.
	CardActionUndo = "undo"

	// DefaultNextFiresCount is the number of upcoming fire times rendered on a schedule routine card.
	DefaultNextFiresCount = 3

	// MaxRoutinesPerBot mirrors fire.MaxRoutinesPerBot (50 routines per bot, DESIGN.md §14).
	MaxRoutinesPerBot = fire.MaxRoutinesPerBot

	maxCheckBackHorizon = 5 * 365 * 24 * time.Hour
	maxRoutineNameRunes = 120
	maxCardSummaryRunes = 200
)

var (
	// ErrInvalidCron is returned when a cron expression, preset, or schedule phrase fails validation.
	ErrInvalidCron = fmt.Errorf("%w: invalid cron schedule", ports.ErrInvalidInput)
	// ErrInvalidTimezone is returned when an IANA time zone name cannot be loaded.
	ErrInvalidTimezone = fmt.Errorf("%w: invalid IANA timezone", ports.ErrInvalidInput)
	// ErrInvalidWhen is returned when check_back receives an unparseable or non-future time.
	ErrInvalidWhen = fmt.Errorf("%w: invalid check_back time", ports.ErrInvalidInput)
	// ErrRoutineLimitExceeded is returned when a bot already has MaxRoutinesPerBot routines.
	ErrRoutineLimitExceeded = fmt.Errorf("%w: bot routine limit (%d) exceeded", ports.ErrConflict, MaxRoutinesPerBot)
	// ErrPolicyDenied is returned when policy evaluation, taint enforcement, or approval denies a mutation.
	ErrPolicyDenied = errors.New("routines/tools: action denied by policy")
	// ErrPolicyRequired is returned when a direct or tainted mutation runs without a configured policy/approval gate.
	ErrPolicyRequired = errors.New("routines/tools: policy and approvals required")
	// ErrUntrustedCardAction is returned when untrusted content attempts to invoke Edit, Pause, or Undo on a card.
	ErrUntrustedCardAction = errors.New("routines/tools: untrusted actor cannot perform card action")
	// ErrCardNotFound is returned when a card ID is unknown or belongs to another tenant.
	ErrCardNotFound = fmt.Errorf("%w: routine card not found", ports.ErrNotFound)
	// ErrAlreadyUndone is returned when UndoFromCard is invoked more than once for the same card.
	ErrAlreadyUndone = fmt.Errorf("%w: routine card action already undone", ports.ErrConflict)
)

var (
	routineCreateInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"at":{"description":"Target timestamp for trigger_kind=once (RFC3339 or local YYYY-MM-DD HH:MM).","type":"string"},"cron":{"description":"5-field cron expression (min hour dom month dow), optionally prefixed with CRON_TZ=<IANA zone>.","type":"string"},"enabled":{"description":"Whether the routine starts enabled (default true).","type":"boolean"},"hour":{"description":"Hour (0-23) used with a schedule preset.","maximum":23,"minimum":0,"type":"integer"},"idempotency_key":{"description":"Optional idempotency key for safe retries.","type":"string"},"instruction":{"description":"Instruction executed by the bot when the routine fires.","type":"string"},"minute":{"description":"Minute (0-59) used with a schedule preset.","maximum":59,"minimum":0,"type":"integer"},"model":{"anyOf":[{"type":"string"},{"additionalProperties":true,"type":"object"}],"description":"Optional per-routine model override (JSON string or ModelRef object; forbidden on tainted runs)."},"name":{"description":"Short human-readable routine title.","type":"string"},"preset":{"description":"Named schedule preset: hourly, daily, weekdays, weekly, monthly, last_day.","enum":["hourly","daily","weekdays","weekly","monthly","last_day"],"type":"string"},"remember_items":{"description":"Whether to remember reported items for 30 days.","type":"boolean"},"retry":{"description":"Failure retry mode: none or safe.","enum":["none","safe"],"type":"string"},"schedule":{"description":"Natural-language schedule (for example 'every weekday at 8') or 5-field cron expression.","type":"string"},"timezone":{"description":"IANA time zone (for example America/New_York).","type":"string"},"trigger_kind":{"description":"Trigger kind: schedule (default), once, or manual.","enum":["schedule","once","manual"],"type":"string"},"tz":{"description":"Alias for timezone (IANA time zone).","type":"string"}},"required":["instruction"],"type":"object"}`)

	routineUpdateInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"at":{"description":"Updated fire timestamp for a once trigger.","type":"string"},"base_version":{"description":"Optional optimistic concurrency base version.","minimum":1,"type":"integer"},"cron":{"description":"Updated 5-field cron expression.","type":"string"},"enabled":{"description":"Enable or pause the routine.","type":"boolean"},"hour":{"description":"Updated preset hour (0-23).","maximum":23,"minimum":0,"type":"integer"},"idempotency_key":{"description":"Optional idempotency key for safe retries.","type":"string"},"instruction":{"description":"Updated routine instruction.","type":"string"},"minute":{"description":"Updated preset minute (0-59).","maximum":59,"minimum":0,"type":"integer"},"model":{"anyOf":[{"type":"string"},{"additionalProperties":true,"type":"object"}],"description":"Updated per-routine model override (forbidden on tainted runs)."},"name":{"description":"Updated routine name.","type":"string"},"preset":{"description":"Updated schedule preset.","enum":["hourly","daily","weekdays","weekly","monthly","last_day"],"type":"string"},"remember_items":{"description":"Updated remember_items flag.","type":"boolean"},"retry":{"description":"Updated retry mode: none or safe.","enum":["none","safe"],"type":"string"},"routine_id":{"description":"ID of the routine to update.","type":"string"},"schedule":{"description":"Updated natural-language schedule or 5-field cron expression.","type":"string"},"timezone":{"description":"Updated IANA time zone.","type":"string"},"tz":{"description":"Alias for timezone.","type":"string"}},"required":["routine_id"],"type":"object"}`)

	checkBackInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"idempotency_key":{"description":"Optional idempotency key for safe retries.","type":"string"},"note":{"description":"Reminder or follow-up instruction for when the bot wakes up on this conversation.","type":"string"},"timezone":{"description":"IANA time zone for parsing local times (for example America/New_York).","type":"string"},"tz":{"description":"Alias for timezone.","type":"string"},"when":{"description":"When to wake up (for example 'in 20 minutes', 'tomorrow at 9am', '20m', or RFC3339 timestamp).","type":"string"}},"required":["when","note"],"type":"object"}`)
)

// AuditRecorder persists fail-closed, hash-chained audit rows before every
// routine mutation (satisfied directly by *audit.Recorder).
type AuditRecorder interface {
	Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error)
}

// RoutineCreateArgs defines the JSON arguments accepted by `routine_create`.
type RoutineCreateArgs struct {
	Name           string          `json:"name,omitempty"`
	Instruction    string          `json:"instruction"`
	Cron           string          `json:"cron,omitempty"`
	Schedule       string          `json:"schedule,omitempty"`
	Preset         string          `json:"preset,omitempty"`
	Hour           *int            `json:"hour,omitempty"`
	Minute         *int            `json:"minute,omitempty"`
	Timezone       string          `json:"timezone,omitempty"`
	TZ             string          `json:"tz,omitempty"`
	TriggerKind    string          `json:"trigger_kind,omitempty"`
	At             string          `json:"at,omitempty"`
	Enabled        *bool           `json:"enabled,omitempty"`
	RememberItems  *bool           `json:"remember_items,omitempty"`
	Retry          string          `json:"retry,omitempty"`
	Model          json.RawMessage `json:"model,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
}

// RoutineUpdateArgs defines the JSON arguments accepted by `routine_update`.
type RoutineUpdateArgs struct {
	RoutineID      string          `json:"routine_id"`
	BaseVersion    *int64          `json:"base_version,omitempty"`
	Name           *string         `json:"name,omitempty"`
	Instruction    *string         `json:"instruction,omitempty"`
	Cron           *string         `json:"cron,omitempty"`
	Schedule       *string         `json:"schedule,omitempty"`
	Preset         *string         `json:"preset,omitempty"`
	Hour           *int            `json:"hour,omitempty"`
	Minute         *int            `json:"minute,omitempty"`
	Timezone       *string         `json:"timezone,omitempty"`
	TZ             *string         `json:"tz,omitempty"`
	At             *string         `json:"at,omitempty"`
	Enabled        *bool           `json:"enabled,omitempty"`
	RememberItems  *bool           `json:"remember_items,omitempty"`
	Retry          *string         `json:"retry,omitempty"`
	Model          json.RawMessage `json:"model,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
}

// CheckBackArgs defines the JSON arguments accepted by `check_back(when, note)`.
type CheckBackArgs struct {
	When           string `json:"when"`
	Note           string `json:"note"`
	Timezone       string `json:"timezone,omitempty"`
	TZ             string `json:"tz,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// CardAction represents one interactive button rendered on a RoutineCard.
type CardAction struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
}

// RoutineCard is the chat confirmation card returned after `routine_create`,
// `routine_update`, `check_back`, or card actions, showing the rule, time zone,
// next fire times, and Edit/Pause/Undo controls (DESIGN.md §14).
type RoutineCard struct {
	CardID         string       `json:"card_id"`
	RoutineID      string       `json:"routine_id"`
	TriggerID      string       `json:"trigger_id"`
	BotID          string       `json:"bot_id"`
	ConversationID string       `json:"conversation_id,omitempty"`
	Name           string       `json:"name"`
	TriggerKind    string       `json:"trigger_kind"`
	Rule           string       `json:"rule"`
	HumanRule      string       `json:"human_rule"`
	Timezone       string       `json:"timezone"`
	Enabled        bool         `json:"enabled"`
	Version        int64        `json:"version"`
	NextFireTimes  []time.Time  `json:"next_fire_times"`
	Actions        []CardAction `json:"actions"`
}

// ToolResponse is the JSON payload returned in loop.ToolResult.Content for
// `routine_create`, `routine_update`, and `check_back`.
type ToolResponse struct {
	Routine fire.Routine `json:"routine"`
	Card    RoutineCard  `json:"card"`
}

// CardActor identifies who invoked an Edit, Pause, or Undo card action.
type CardActor struct {
	ActorID   string
	Source    string
	Untrusted bool
	Tainted   bool
}

// UndoResult reports the outcome of UndoFromCard.
type UndoResult struct {
	CardID    string        `json:"card_id"`
	RoutineID string        `json:"routine_id"`
	Deleted   bool          `json:"deleted"`
	Restored  *fire.Routine `json:"restored,omitempty"`
}

// Config configures a Toolset for `routine_create`, `routine_update`, and `check_back`.
type Config struct {
	// Routines persists tenant-scoped fire.Routine records (required).
	// If it also implements ports.VersionedRepo[fire.Routine], PutIfVersion is used.
	Routines ports.RoutineRepo[fire.Routine]

	// Triggers optionally persists fire.Trigger records separately alongside Routines.
	Triggers ports.Repo[fire.Trigger]

	// Tx optionally wraps multi-repo writes atomically.
	Tx ports.Tx

	// Policy evaluates proposed routine mutations through HUGO's 5-step policy gate.
	Policy ports.Policy

	// Approvals posts POL-CARDS approval cards and awaits human confirmation on PolicyOutcomeAsk.
	Approvals ports.Approvals

	// Audit persists fail-closed, hash-chained audit rows strictly before mutations.
	Audit AuditRecorder

	// TaintChecker reports whether a run has ingested untrusted content.
	TaintChecker engine.TaintChecker

	// PolicyMode sets the fallback mode when Toolset evaluates Policy directly (default ask).
	PolicyMode ports.PolicyMode

	// Bus optionally publishes cloud.EventTopicRoutineChanged after mutations.
	Bus ports.Bus

	// Events optionally appends gen.ConfigChangedEvent to the local event log.
	Events loop.EventSink

	// DefaultZone sets the default IANA time zone when neither tool args nor
	// TimezoneResolver specify one (defaults to "UTC").
	DefaultZone string

	// TimezoneResolver optionally returns the person's IANA time zone for tc.
	TimezoneResolver func(ctx context.Context, tc loop.ToolContext) string

	// Clock overrides wall time for scheduling, next-fire calculation, and events.
	Clock ports.Clock

	// Telemetry provides OTel tracer and structured logger.
	Telemetry *telemetry.Providers

	// Logger optionally overrides Telemetry.Logger for rtn.rtn_tools logs.
	Logger *slog.Logger

	// KnownSecrets lists runtime secret values to scrub from persisted text, cards, events, and logs.
	KnownSecrets []string

	// IDGen optionally overrides ULID generation for deterministic tests.
	IDGen func(prefix string) string
}

type cardRecord struct {
	accountID string
	botID     string
	card      RoutineCard
	created   bool
	previous  *fire.Routine
	undone    bool
}

type idempotencyKey struct {
	accountID string
	botID     string
	tool      string
	key       string
}

type idempotencyRecord struct {
	requestHash string
	response    ToolResponse
}

// Toolset binds `routine_create`, `routine_update`, and `check_back` to a
// routine repository, policy/approval gate, audit recorder, and card store.
type Toolset struct {
	routines         ports.RoutineRepo[fire.Routine]
	versioned        ports.VersionedRepo[fire.Routine]
	triggers         ports.Repo[fire.Trigger]
	tx               ports.Tx
	policy           ports.Policy
	approvals        ports.Approvals
	audit            AuditRecorder
	taintChecker     engine.TaintChecker
	policyMode       ports.PolicyMode
	bus              ports.Bus
	events           loop.EventSink
	defaultZone      string
	defaultLoc       *time.Location
	timezoneResolver func(ctx context.Context, tc loop.ToolContext) string
	clock            ports.Clock
	tracer           trace.Tracer
	logger           *slog.Logger
	knownSecrets     []string
	idGen            func(prefix string) string

	mu          sync.Mutex
	cards       map[string]*cardRecord
	idempotency map[idempotencyKey]idempotencyRecord
}

// NewToolset constructs a validated Toolset from cfg.
func NewToolset(cfg Config) (*Toolset, error) {
	if cfg.Routines == nil {
		return nil, fmt.Errorf("%w: routine repository is required", ports.ErrInvalidInput)
	}

	defaultZone := strings.TrimSpace(cfg.DefaultZone)
	if defaultZone == "" {
		defaultZone = "UTC"
	}
	defaultLoc, err := time.LoadLocation(defaultZone)
	if err != nil {
		return nil, fmt.Errorf("%w: %q", ErrInvalidTimezone, defaultZone)
	}

	mode := cfg.PolicyMode
	if mode == "" {
		mode = ports.PolicyModeAsk
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	var (
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.routines.tools")
		}
		logger = cfg.Telemetry.Logger
	}
	if cfg.Logger != nil {
		logger = cfg.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.routines.tools")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	versioned, _ := cfg.Routines.(ports.VersionedRepo[fire.Routine])

	return &Toolset{
		routines:         cfg.Routines,
		versioned:        versioned,
		triggers:         cfg.Triggers,
		tx:               cfg.Tx,
		policy:           cfg.Policy,
		approvals:        cfg.Approvals,
		audit:            cfg.Audit,
		taintChecker:     cfg.TaintChecker,
		policyMode:       mode,
		bus:              cfg.Bus,
		events:           cfg.Events,
		defaultZone:      defaultZone,
		defaultLoc:       defaultLoc,
		timezoneResolver: cfg.TimezoneResolver,
		clock:            clk,
		tracer:           tracer,
		logger:           logger,
		knownSecrets:     slices.Clone(cfg.KnownSecrets),
		idGen:            cfg.IDGen,
		cards:            make(map[string]*cardRecord),
		idempotency:      make(map[idempotencyKey]idempotencyRecord),
	}, nil
}

// Register registers `routine_create`, `routine_update`, and `check_back` into reg.
func (t *Toolset) Register(reg *loop.ToolRegistry) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}

	type entry struct {
		name        string
		handler     loop.ToolHandler
		annotations *ports.ToolAnnotations
		opts        []loop.ToolOption
	}

	entries := []entry{
		{
			name:    ToolRoutineCreate,
			handler: t.RoutineCreateHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Create Routine",
				ReadOnlyHint:    false,
				IdempotentHint:  false,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Create a scheduled or one-shot routine with validated cron/time zone and return a confirmation card with the next three fire times and Edit, Pause, Undo actions."),
				loop.WithInputSchema(routineCreateInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindChange),
			},
		},
		{
			name:    ToolRoutineUpdate,
			handler: t.RoutineUpdateHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Update Routine",
				ReadOnlyHint:    false,
				IdempotentHint:  false,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Update an existing routine's instruction, schedule, time zone, or enabled state and return an updated confirmation card."),
				loop.WithInputSchema(routineUpdateInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindChange),
			},
		},
		{
			name:    ToolCheckBack,
			handler: t.CheckBackHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Check Back Later",
				ReadOnlyHint:    false,
				IdempotentHint:  false,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Schedule a one-shot follow-up routine that wakes this bot later on the same conversation."),
				loop.WithInputSchema(checkBackInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindChange),
			},
		},
	}

	registered := make([]string, 0, len(entries))
	for _, e := range entries {
		if err := reg.Register(e.name, e.handler, e.annotations, e.opts...); err != nil {
			for _, name := range registered {
				reg.Unregister(name)
			}
			return err
		}
		registered = append(registered, e.name)
	}
	return nil
}

// RoutineCreateHandler implements loop.ToolHandler for `routine_create`.
func (t *Toolset) RoutineCreateHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args RoutineCreateArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: t.scrubSecrets(fmt.Sprintf("invalid routine_create arguments: %v", err)),
			IsError: true,
			Summary: "routine_create invalid arguments",
		}, err
	}

	resp, err := t.RoutineCreate(ctx, tc, args)
	if err != nil {
		return loop.ToolResult{
			Content: t.scrubSecrets(err.Error()),
			IsError: true,
			Summary: toolErrSummary(ToolRoutineCreate, err),
		}, err
	}

	payload, marshalErr := json.Marshal(resp)
	if marshalErr != nil {
		return loop.ToolResult{
			Content: "failed to encode routine_create result",
			IsError: true,
			Summary: "routine_create encode error",
		}, marshalErr
	}

	return loop.ToolResult{
		Content:   string(payload),
		IsError:   false,
		ResultRef: resp.Routine.ID,
		Summary:   fmt.Sprintf("created routine %s (%s, %s)", resp.Routine.ID, resp.Card.Rule, resp.Card.Timezone),
		Metadata: map[string]string{
			"card_id":    resp.Card.CardID,
			"routine_id": resp.Routine.ID,
			"timezone":   resp.Card.Timezone,
		},
	}, nil
}

// RoutineUpdateHandler implements loop.ToolHandler for `routine_update`.
func (t *Toolset) RoutineUpdateHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args RoutineUpdateArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: t.scrubSecrets(fmt.Sprintf("invalid routine_update arguments: %v", err)),
			IsError: true,
			Summary: "routine_update invalid arguments",
		}, err
	}

	resp, err := t.RoutineUpdate(ctx, tc, args)
	if err != nil {
		return loop.ToolResult{
			Content: t.scrubSecrets(err.Error()),
			IsError: true,
			Summary: toolErrSummary(ToolRoutineUpdate, err),
		}, err
	}

	payload, marshalErr := json.Marshal(resp)
	if marshalErr != nil {
		return loop.ToolResult{
			Content: "failed to encode routine_update result",
			IsError: true,
			Summary: "routine_update encode error",
		}, marshalErr
	}

	return loop.ToolResult{
		Content:   string(payload),
		IsError:   false,
		ResultRef: resp.Routine.ID,
		Summary:   fmt.Sprintf("updated routine %s (v%d)", resp.Routine.ID, resp.Routine.Version),
		Metadata: map[string]string{
			"card_id":    resp.Card.CardID,
			"routine_id": resp.Routine.ID,
			"timezone":   resp.Card.Timezone,
		},
	}, nil
}

// CheckBackHandler implements loop.ToolHandler for `check_back`.
func (t *Toolset) CheckBackHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args CheckBackArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: t.scrubSecrets(fmt.Sprintf("invalid check_back arguments: %v", err)),
			IsError: true,
			Summary: "check_back invalid arguments",
		}, err
	}

	resp, err := t.CheckBack(ctx, tc, args)
	if err != nil {
		return loop.ToolResult{
			Content: t.scrubSecrets(err.Error()),
			IsError: true,
			Summary: toolErrSummary(ToolCheckBack, err),
		}, err
	}

	payload, marshalErr := json.Marshal(resp)
	if marshalErr != nil {
		return loop.ToolResult{
			Content: "failed to encode check_back result",
			IsError: true,
			Summary: "check_back encode error",
		}, marshalErr
	}

	return loop.ToolResult{
		Content:   string(payload),
		IsError:   false,
		ResultRef: resp.Routine.ID,
		Summary:   fmt.Sprintf("scheduled check_back %s (%s)", resp.Routine.ID, resp.Card.Timezone),
		Metadata: map[string]string{
			"card_id":    resp.Card.CardID,
			"routine_id": resp.Routine.ID,
			"timezone":   resp.Card.Timezone,
		},
	}, nil
}

// RoutineCreate validates inputs, enforces policy/taint/approvals and audit-first
// persistence, creates a routine with its trigger, and returns a RoutineCard
// showing the rule, time zone, next three fire times, and Edit/Pause/Undo actions.
func (t *Toolset) RoutineCreate(ctx context.Context, tc loop.ToolContext, args RoutineCreateArgs) (ToolResponse, error) {
	ctx, span := t.tracer.Start(ctx, "routines.tools.create",
		trace.WithAttributes(attribute.String("tool", ToolRoutineCreate)),
	)
	defer span.End()

	accountID, ctx, err := t.resolveAccount(ctx, tc.AccountID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return ToolResponse{}, err
	}
	botID := strings.TrimSpace(tc.BotID)
	if botID == "" {
		err = fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		return ToolResponse{}, err
	}

	instruction := strings.TrimSpace(t.scrubSecrets(args.Instruction))
	if instruction == "" {
		err = fmt.Errorf("%w: instruction is required", ports.ErrInvalidInput)
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_input")
		return ToolResponse{}, err
	}

	retryMode, err := normalizeRetry(args.Retry)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_input")
		return ToolResponse{}, err
	}

	if err := validateOptionalModelJSON(args.Model); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_input")
		return ToolResponse{}, err
	}

	triggerKind, err := normalizeTriggerKind(args.TriggerKind)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_input")
		return ToolResponse{}, err
	}

	now := t.clock.Now().UTC()
	resolvedTZ, loc, err := t.resolveTimezone(ctx, tc, args.Timezone, args.TZ, args.Cron)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_timezone")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_timezone")
		return ToolResponse{}, err
	}

	var (
		triggerSpec json.RawMessage
		ruleText    string
		humanRule   string
		nextTimes   []time.Time
	)

	switch triggerKind {
	case fire.TriggerSchedule:
		built, buildErr := buildScheduleTrigger(args.Cron, args.Schedule, args.Preset, args.Hour, args.Minute, resolvedTZ, loc, now)
		if buildErr != nil {
			span.RecordError(buildErr)
			span.SetStatus(codes.Error, "invalid_cron")
			t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_cron")
			return ToolResponse{}, buildErr
		}
		triggerSpec = built.spec
		ruleText = built.rule
		humanRule = built.humanRule
		nextTimes = built.nextTimes
	case fire.TriggerOnce:
		fireAt, parseErr := ParseWhen(args.At, now, loc)
		if parseErr != nil {
			span.RecordError(parseErr)
			span.SetStatus(codes.Error, "invalid_when")
			t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_when")
			return ToolResponse{}, parseErr
		}
		specObj := map[string]any{
			"at": fireAt.UTC().Format(time.RFC3339),
			"tz": resolvedTZ,
		}
		if convID := strings.TrimSpace(tc.ConversationID); convID != "" {
			specObj["creating_chat_id"] = convID
		}
		triggerSpec, _ = json.Marshal(specObj)
		ruleText = "once at " + fireAt.In(loc).Format(time.RFC3339)
		humanRule = fmt.Sprintf("Once at %s (%s)", fireAt.In(loc).Format("2006-01-02 15:04"), resolvedTZ)
		nextTimes = []time.Time{fireAt.In(loc)}
	case fire.TriggerManual:
		triggerSpec = json.RawMessage(`{}`)
		ruleText = "manual"
		humanRule = "Manual trigger"
	}

	// Idempotency lookup before side effects.
	idemKey := strings.TrimSpace(args.IdempotencyKey)
	reqHash := hashJSON(struct {
		Tool        string
		BotID       string
		Instruction string
		Name        string
		Kind        fire.TriggerKind
		Spec        string
		Enabled     *bool
		Remember    *bool
		Retry       string
		Model       string
	}{
		Tool:        ToolRoutineCreate,
		BotID:       botID,
		Instruction: instruction,
		Name:        strings.TrimSpace(t.scrubSecrets(args.Name)),
		Kind:        triggerKind,
		Spec:        string(triggerSpec),
		Enabled:     args.Enabled,
		Remember:    args.RememberItems,
		Retry:       retryMode,
		Model:       strings.TrimSpace(string(args.Model)),
	})
	if cached, found, conflictErr := t.checkIdempotency(accountID, botID, ToolRoutineCreate, idemKey, reqHash); conflictErr != nil {
		span.RecordError(conflictErr)
		span.SetStatus(codes.Error, "idempotency_conflict")
		return ToolResponse{}, conflictErr
	} else if found {
		span.SetStatus(codes.Ok, "idempotent_replay")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "idempotent_replay")
		return cached, nil
	}

	// Policy, taint, prompt-injection defense, and POL-CARDS approval gate.
	target := fmt.Sprintf("routine:create:%s:%s", botID, ruleText)
	summary := t.scrubSecrets(fmt.Sprintf("Create routine (%s in %s)", ruleText, resolvedTZ))
	dec, err := t.enforcePolicyAndApproval(ctx, tc, accountID, botID, ToolRoutineCreate, target, summary, hasNonEmptyJSON(args.Model), args)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_denied")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "policy_denied")
		return ToolResponse{}, err
	}

	// Enforce 50-routines-per-bot cap (DESIGN.md §14).
	if err := t.enforceRoutineCap(ctx, botID); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "limit_exceeded")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "limit_exceeded")
		return ToolResponse{}, err
	}

	routineID := t.nextID("rtn")
	triggerID := t.nextID("trg")
	cardID := t.nextID("crd")

	name := strings.TrimSpace(t.scrubSecrets(args.Name))
	if name == "" {
		name = deriveRoutineName(instruction)
	} else {
		name = truncateRunes(name, maxRoutineNameRunes)
	}

	enabled := true
	if args.Enabled != nil {
		enabled = *args.Enabled
	}
	remember := false
	if args.RememberItems != nil {
		remember = *args.RememberItems
	}

	trigger := fire.Trigger{
		ID:        triggerID,
		AccountID: accountID,
		RoutineID: routineID,
		Kind:      triggerKind,
		Spec:      triggerSpec,
	}
	routine := fire.Routine{
		ID:            routineID,
		AccountID:     accountID,
		BotID:         botID,
		Name:          name,
		Instruction:   instruction,
		Model:         cloneRawJSON(args.Model),
		Enabled:       enabled,
		RememberItems: remember,
		Retry:         retryMode,
		Version:       1,
		Triggers:      []fire.Trigger{trigger},
	}

	// Audit row MUST be written strictly before mutating storage (DOMAIN-FLOWS.md F2).
	auditTarget := fmt.Sprintf("routine:create:%s:%s:%s", botID, routineID, ruleText)
	if err := t.recordAudit(ctx, accountID, botID, tc.RunID, ToolRoutineCreate, auditTarget, dec.RuleID, "allowed", tc.Origin); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "audit_unavailable")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "audit_unavailable")
		return ToolResponse{}, err
	}

	if err := t.persistCreate(ctx, routine, trigger); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_error")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "persist_error")
		return ToolResponse{}, err
	}

	card := RoutineCard{
		CardID:         cardID,
		RoutineID:      routine.ID,
		TriggerID:      trigger.ID,
		BotID:          botID,
		ConversationID: strings.TrimSpace(tc.ConversationID),
		Name:           routine.Name,
		TriggerKind:    string(trigger.Kind),
		Rule:           ruleText,
		HumanRule:      humanRule,
		Timezone:       resolvedTZ,
		Enabled:        routine.Enabled,
		Version:        routine.Version,
		NextFireTimes:  nextTimes,
		Actions:        defaultCardActions(routine.Enabled),
	}

	t.storeCard(&cardRecord{
		accountID: accountID,
		botID:     botID,
		card:      cloneCard(card),
		created:   true,
	})

	resp := ToolResponse{
		Routine: routine.Clone(),
		Card:    cloneCard(card),
	}
	t.saveIdempotency(accountID, botID, ToolRoutineCreate, idemKey, reqHash, resp)
	t.emitRoutineChanged(ctx, accountID, botID, tc.ConversationID, tc.RunID, routine.ID, routine.Version, 0, "create")

	span.SetStatus(codes.Ok, "created")
	t.logOutcome(ctx, accountID, botID, tc.RunID, "created")
	return resp, nil
}

// RoutineUpdate validates updates, enforces tenant/bot ownership, policy/taint/approvals,
// and fail-closed pre-mutation audit logging, persists the versioned update, and
// returns a RoutineCard with Edit/Pause/Undo actions.
func (t *Toolset) RoutineUpdate(ctx context.Context, tc loop.ToolContext, args RoutineUpdateArgs) (ToolResponse, error) {
	ctx, span := t.tracer.Start(ctx, "routines.tools.update",
		trace.WithAttributes(attribute.String("tool", ToolRoutineUpdate)),
	)
	defer span.End()

	accountID, ctx, err := t.resolveAccount(ctx, tc.AccountID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return ToolResponse{}, err
	}
	botID := strings.TrimSpace(tc.BotID)
	if botID == "" {
		return ToolResponse{}, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}

	routineID := strings.TrimSpace(args.RoutineID)
	if routineID == "" {
		return ToolResponse{}, fmt.Errorf("%w: routine_id is required", ports.ErrInvalidInput)
	}

	existing, err := t.routines.Get(ctx, routineID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "not_found")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "not_found")
		return ToolResponse{}, err
	}
	if existing.AccountID != "" && existing.AccountID != accountID {
		return ToolResponse{}, ports.ErrNotFound
	}
	if existing.BotID != botID {
		return ToolResponse{}, ports.ErrNotFound
	}
	if args.BaseVersion != nil && existing.Version != *args.BaseVersion {
		return ToolResponse{}, ports.ErrConflict
	}

	// Ensure existing triggers are hydrated when a separate trigger repo is attached.
	if len(existing.Triggers) == 0 && t.triggers != nil {
		loaded, listErr := t.listTriggersForRoutine(ctx, existing.ID)
		if listErr != nil {
			return ToolResponse{}, listErr
		}
		existing.Triggers = loaded
	}

	previousSnapshot := existing.Clone()
	updated := existing.Clone()

	if args.Name != nil {
		n := strings.TrimSpace(t.scrubSecrets(*args.Name))
		if n == "" {
			return ToolResponse{}, fmt.Errorf("%w: name must not be empty", ports.ErrInvalidInput)
		}
		updated.Name = truncateRunes(n, maxRoutineNameRunes)
	}
	if args.Instruction != nil {
		ins := strings.TrimSpace(t.scrubSecrets(*args.Instruction))
		if ins == "" {
			return ToolResponse{}, fmt.Errorf("%w: instruction must not be empty", ports.ErrInvalidInput)
		}
		updated.Instruction = ins
	}
	if args.Enabled != nil {
		updated.Enabled = *args.Enabled
	}
	if args.RememberItems != nil {
		updated.RememberItems = *args.RememberItems
	}
	if args.Retry != nil {
		r, rErr := normalizeRetry(*args.Retry)
		if rErr != nil {
			return ToolResponse{}, rErr
		}
		updated.Retry = r
	}
	if len(args.Model) > 0 {
		if err := validateOptionalModelJSON(args.Model); err != nil {
			return ToolResponse{}, err
		}
		updated.Model = cloneRawJSON(args.Model)
	}

	now := t.clock.Now().UTC()
	var primaryTrigger *fire.Trigger
	if len(updated.Triggers) > 0 {
		primaryTrigger = &updated.Triggers[0]
	}

	hasSchedulePatch := args.Cron != nil || args.Schedule != nil || args.Preset != nil || args.Hour != nil || args.Minute != nil
	hasTZOnlyPatch := !hasSchedulePatch && args.At == nil && (args.Timezone != nil || args.TZ != nil)
	hasOncePatch := args.At != nil || (hasTZOnlyPatch && primaryTrigger != nil && primaryTrigger.Kind == fire.TriggerOnce)
	if hasTZOnlyPatch && !hasOncePatch {
		hasSchedulePatch = true
	}

	var (
		ruleText   string
		humanRule  string
		resolvedTZ string
		nextTimes  []time.Time
		trigToSave *fire.Trigger
	)

	switch {
	case hasOncePatch:
		tzArg := derefTrim(args.Timezone)
		tzAlias := derefTrim(args.TZ)
		if tzArg == "" && tzAlias == "" && primaryTrigger != nil {
			tzArg = extractTZFromSpec(primaryTrigger.Spec)
		}
		var loc *time.Location
		resolvedTZ, loc, err = t.resolveTimezone(ctx, tc, tzArg, tzAlias, "")
		if err != nil {
			return ToolResponse{}, err
		}
		var fireAt time.Time
		if args.At != nil {
			var parseErr error
			fireAt, parseErr = ParseWhen(*args.At, now, loc)
			if parseErr != nil {
				return ToolResponse{}, parseErr
			}
		} else if primaryTrigger != nil {
			var parseErr error
			fireAt, parseErr = cloud.ParseOnceSpec(primaryTrigger.Spec)
			if parseErr != nil {
				return ToolResponse{}, parseErr
			}
		} else {
			return ToolResponse{}, fmt.Errorf("%w: at timestamp is required", ErrInvalidWhen)
		}
		specObj := map[string]any{
			"at": fireAt.UTC().Format(time.RFC3339),
			"tz": resolvedTZ,
		}
		if convID := strings.TrimSpace(tc.ConversationID); convID != "" {
			specObj["conversation_id"] = convID
		}
		specBytes, _ := json.Marshal(specObj)
		if primaryTrigger == nil {
			tr := fire.Trigger{
				ID:        t.nextID("trg"),
				AccountID: accountID,
				RoutineID: updated.ID,
				Kind:      fire.TriggerOnce,
				Spec:      specBytes,
			}
			updated.Triggers = []fire.Trigger{tr}
			primaryTrigger = &updated.Triggers[0]
		} else {
			primaryTrigger.Kind = fire.TriggerOnce
			primaryTrigger.Spec = specBytes
		}
		trigToSave = primaryTrigger
		ruleText = "once at " + fireAt.In(loc).Format(time.RFC3339)
		humanRule = fmt.Sprintf("Once at %s (%s)", fireAt.In(loc).Format("2006-01-02 15:04"), resolvedTZ)
		nextTimes = []time.Time{fireAt.In(loc)}

	case hasSchedulePatch:
		cronStr := derefTrim(args.Cron)
		schedStr := derefTrim(args.Schedule)
		presetStr := derefTrim(args.Preset)
		tzArg := derefTrim(args.Timezone)
		tzAlias := derefTrim(args.TZ)

		// If caller only updated timezone (or hour/minute) on an existing schedule trigger, preserve its cron/preset.
		if cronStr == "" && schedStr == "" && presetStr == "" && primaryTrigger != nil && primaryTrigger.Kind == fire.TriggerSchedule {
			var prev cloud.ScheduleSpec
			if json.Unmarshal(primaryTrigger.Spec, &prev) == nil {
				cronStr = prev.Cron
				presetStr = prev.Preset
				if args.Hour == nil && prev.Hour != nil {
					h := *prev.Hour
					args.Hour = &h
				}
				if args.Minute == nil && prev.Minute != nil {
					m := *prev.Minute
					args.Minute = &m
				}
			}
		}
		if tzArg == "" && tzAlias == "" && primaryTrigger != nil {
			tzArg = extractTZFromSpec(primaryTrigger.Spec)
		}

		var loc *time.Location
		resolvedTZ, loc, err = t.resolveTimezone(ctx, tc, tzArg, tzAlias, cronStr)
		if err != nil {
			t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_timezone")
			return ToolResponse{}, err
		}

		built, buildErr := buildScheduleTrigger(cronStr, schedStr, presetStr, args.Hour, args.Minute, resolvedTZ, loc, now)
		if buildErr != nil {
			t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_cron")
			return ToolResponse{}, buildErr
		}
		if primaryTrigger == nil {
			tr := fire.Trigger{
				ID:        t.nextID("trg"),
				AccountID: accountID,
				RoutineID: updated.ID,
				Kind:      fire.TriggerSchedule,
				Spec:      built.spec,
			}
			updated.Triggers = []fire.Trigger{tr}
			primaryTrigger = &updated.Triggers[0]
		} else {
			primaryTrigger.Kind = fire.TriggerSchedule
			primaryTrigger.Spec = built.spec
		}
		trigToSave = primaryTrigger
		ruleText = built.rule
		humanRule = built.humanRule
		nextTimes = built.nextTimes

	default:
		resolvedTZ, ruleText, humanRule, nextTimes = t.describeExistingTrigger(ctx, tc, primaryTrigger, now)
	}

	idemKey := strings.TrimSpace(args.IdempotencyKey)
	reqHash := hashJSON(struct {
		Tool    string
		Routine fire.Routine
	}{
		Tool:    ToolRoutineUpdate,
		Routine: updated,
	})
	if cached, found, conflictErr := t.checkIdempotency(accountID, botID, ToolRoutineUpdate, idemKey, reqHash); conflictErr != nil {
		return ToolResponse{}, conflictErr
	} else if found {
		return cached, nil
	}

	target := fmt.Sprintf("routine:update:%s", updated.ID)
	summary := t.scrubSecrets(fmt.Sprintf("Update routine %s (%s in %s)", updated.Name, ruleText, resolvedTZ))
	dec, err := t.enforcePolicyAndApproval(ctx, tc, accountID, botID, ToolRoutineUpdate, target, summary, hasNonEmptyJSON(args.Model), args)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_denied")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "policy_denied")
		return ToolResponse{}, err
	}

	baseVersion := existing.Version
	updated.Version = baseVersion + 1

	// Audit row MUST be written strictly before mutating storage.
	if err := t.recordAudit(ctx, accountID, botID, tc.RunID, ToolRoutineUpdate, target, dec.RuleID, "allowed", tc.Origin); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "audit_unavailable")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "audit_unavailable")
		return ToolResponse{}, err
	}

	if err := t.persistUpdate(ctx, updated, baseVersion, trigToSave); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_error")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "persist_error")
		return ToolResponse{}, err
	}

	trigID := ""
	trigKind := ""
	if primaryTrigger != nil {
		trigID = primaryTrigger.ID
		trigKind = string(primaryTrigger.Kind)
	}

	cardID := t.nextID("crd")
	card := RoutineCard{
		CardID:         cardID,
		RoutineID:      updated.ID,
		TriggerID:      trigID,
		BotID:          botID,
		ConversationID: strings.TrimSpace(tc.ConversationID),
		Name:           updated.Name,
		TriggerKind:    trigKind,
		Rule:           ruleText,
		HumanRule:      humanRule,
		Timezone:       resolvedTZ,
		Enabled:        updated.Enabled,
		Version:        updated.Version,
		NextFireTimes:  nextTimes,
		Actions:        defaultCardActions(updated.Enabled),
	}

	t.storeCard(&cardRecord{
		accountID: accountID,
		botID:     botID,
		card:      cloneCard(card),
		created:   false,
		previous:  &previousSnapshot,
	})

	resp := ToolResponse{
		Routine: updated.Clone(),
		Card:    cloneCard(card),
	}
	t.saveIdempotency(accountID, botID, ToolRoutineUpdate, idemKey, reqHash, resp)
	t.emitRoutineChanged(ctx, accountID, botID, tc.ConversationID, tc.RunID, updated.ID, updated.Version, baseVersion, "update")

	span.SetStatus(codes.Ok, "updated")
	t.logOutcome(ctx, accountID, botID, tc.RunID, "updated")
	return resp, nil
}

// CheckBack creates a one-shot `once` routine that wakes the bot later on the
// same conversation (DESIGN.md §14, §17), enforcing validation, policy/taint
// escalation, POL-CARDS approval when required, and audit-before-mutation.
func (t *Toolset) CheckBack(ctx context.Context, tc loop.ToolContext, args CheckBackArgs) (ToolResponse, error) {
	ctx, span := t.tracer.Start(ctx, "routines.tools.check_back",
		trace.WithAttributes(attribute.String("tool", ToolCheckBack)),
	)
	defer span.End()

	accountID, ctx, err := t.resolveAccount(ctx, tc.AccountID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return ToolResponse{}, err
	}
	botID := strings.TrimSpace(tc.BotID)
	if botID == "" {
		return ToolResponse{}, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}

	note := strings.TrimSpace(t.scrubSecrets(args.Note))
	if note == "" {
		t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_input")
		return ToolResponse{}, fmt.Errorf("%w: note is required", ports.ErrInvalidInput)
	}

	now := t.clock.Now().UTC()
	resolvedTZ, loc, err := t.resolveTimezone(ctx, tc, args.Timezone, args.TZ, "")
	if err != nil {
		t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_timezone")
		return ToolResponse{}, err
	}

	fireAt, err := ParseWhen(args.When, now, loc)
	if err != nil {
		t.logOutcome(ctx, accountID, botID, tc.RunID, "invalid_when")
		return ToolResponse{}, err
	}

	convID := strings.TrimSpace(tc.ConversationID)
	specObj := map[string]any{
		"at":         fireAt.UTC().Format(time.RFC3339),
		"tz":         resolvedTZ,
		"check_back": true,
	}
	if convID != "" {
		specObj["conversation_id"] = convID
	}
	triggerSpec, _ := json.Marshal(specObj)

	idemKey := strings.TrimSpace(args.IdempotencyKey)
	reqHash := hashJSON(struct {
		Tool   string
		BotID  string
		ConvID string
		Note   string
		At     string
		TZ     string
	}{
		Tool:   ToolCheckBack,
		BotID:  botID,
		ConvID: convID,
		Note:   note,
		At:     fireAt.UTC().Format(time.RFC3339),
		TZ:     resolvedTZ,
	})
	if cached, found, conflictErr := t.checkIdempotency(accountID, botID, ToolCheckBack, idemKey, reqHash); conflictErr != nil {
		return ToolResponse{}, conflictErr
	} else if found {
		return cached, nil
	}

	fireLocal := fireAt.In(loc)
	ruleText := "once at " + fireLocal.Format(time.RFC3339)
	humanRule := fmt.Sprintf("Check back at %s (%s)", fireLocal.Format("2006-01-02 15:04"), resolvedTZ)

	target := fmt.Sprintf("routine:check_back:%s:%s", botID, fireAt.UTC().Format(time.RFC3339))
	summary := t.scrubSecrets(fmt.Sprintf("Schedule check back at %s (%s)", fireLocal.Format("2006-01-02 15:04"), resolvedTZ))
	dec, err := t.enforcePolicyAndApproval(ctx, tc, accountID, botID, ToolCheckBack, target, summary, false, args)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_denied")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "policy_denied")
		return ToolResponse{}, err
	}

	if err := t.enforceRoutineCap(ctx, botID); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "limit_exceeded")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "limit_exceeded")
		return ToolResponse{}, err
	}

	routineID := t.nextID("rtn")
	triggerID := t.nextID("trg")
	cardID := t.nextID("crd")

	trigger := fire.Trigger{
		ID:        triggerID,
		AccountID: accountID,
		RoutineID: routineID,
		Kind:      fire.TriggerOnce,
		Spec:      triggerSpec,
	}
	routine := fire.Routine{
		ID:            routineID,
		AccountID:     accountID,
		BotID:         botID,
		Name:          truncateRunes("Check back: "+note, maxRoutineNameRunes),
		Instruction:   note,
		Enabled:       true,
		RememberItems: false,
		Retry:         "none",
		Version:       1,
		Triggers:      []fire.Trigger{trigger},
	}

	auditTarget := fmt.Sprintf("routine:check_back:%s:%s:%s", botID, routineID, fireAt.UTC().Format(time.RFC3339))
	if err := t.recordAudit(ctx, accountID, botID, tc.RunID, ToolCheckBack, auditTarget, dec.RuleID, "allowed", tc.Origin); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "audit_unavailable")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "audit_unavailable")
		return ToolResponse{}, err
	}

	if err := t.persistCreate(ctx, routine, trigger); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_error")
		t.logOutcome(ctx, accountID, botID, tc.RunID, "persist_error")
		return ToolResponse{}, err
	}

	card := RoutineCard{
		CardID:         cardID,
		RoutineID:      routine.ID,
		TriggerID:      trigger.ID,
		BotID:          botID,
		ConversationID: convID,
		Name:           routine.Name,
		TriggerKind:    string(fire.TriggerOnce),
		Rule:           ruleText,
		HumanRule:      humanRule,
		Timezone:       resolvedTZ,
		Enabled:        true,
		Version:        1,
		NextFireTimes:  []time.Time{fireLocal},
		Actions:        defaultCardActions(true),
	}

	t.storeCard(&cardRecord{
		accountID: accountID,
		botID:     botID,
		card:      cloneCard(card),
		created:   true,
	})

	resp := ToolResponse{
		Routine: routine.Clone(),
		Card:    cloneCard(card),
	}
	t.saveIdempotency(accountID, botID, ToolCheckBack, idemKey, reqHash, resp)
	t.emitRoutineChanged(ctx, accountID, botID, convID, tc.RunID, routine.ID, routine.Version, 0, "create")

	span.SetStatus(codes.Ok, "scheduled")
	t.logOutcome(ctx, accountID, botID, tc.RunID, "scheduled")
	return resp, nil
}

// GetCard fetches a previously emitted RoutineCard scoped to the caller's tenant.
func (t *Toolset) GetCard(ctx context.Context, cardID string) (RoutineCard, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return RoutineCard{}, err
	}
	rec, ok := t.lookupCard(accountID, strings.TrimSpace(cardID))
	if !ok {
		return RoutineCard{}, ErrCardNotFound
	}
	return cloneCard(rec.card), nil
}

// PauseFromCard executes the Pause button on a RoutineCard, setting Enabled=false
// with audit-before-mutation and rejecting untrusted callers.
func (t *Toolset) PauseFromCard(ctx context.Context, cardID string, actor CardActor) (RoutineCard, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return RoutineCard{}, err
	}
	if isUntrustedCardActor(actor) {
		return RoutineCard{}, ErrUntrustedCardAction
	}

	rec, ok := t.lookupCard(accountID, strings.TrimSpace(cardID))
	if !ok {
		return RoutineCard{}, ErrCardNotFound
	}

	existing, err := t.routines.Get(ctx, rec.card.RoutineID)
	if err != nil {
		return RoutineCard{}, err
	}
	if existing.AccountID != "" && existing.AccountID != accountID {
		return RoutineCard{}, ports.ErrNotFound
	}

	baseVersion := existing.Version
	updated := existing.Clone()
	updated.Enabled = false
	updated.Version = baseVersion + 1

	target := fmt.Sprintf("routine:pause:%s", updated.ID)
	if err := t.recordAudit(ctx, accountID, updated.BotID, "", "routine_card_pause", target, "", "allowed", normalizeCardActor(actor)); err != nil {
		return RoutineCard{}, err
	}
	if err := t.persistUpdate(ctx, updated, baseVersion, nil); err != nil {
		return RoutineCard{}, err
	}

	t.mu.Lock()
	if cur, exists := t.cards[rec.card.CardID]; exists && cur.accountID == accountID {
		cur.card.Enabled = false
		cur.card.Version = updated.Version
		cur.card.Actions = defaultCardActions(false)
		rec = cur
	}
	outCard := cloneCard(rec.card)
	t.mu.Unlock()

	t.emitRoutineChanged(ctx, accountID, updated.BotID, outCard.ConversationID, "", updated.ID, updated.Version, baseVersion, "pause")
	t.logOutcome(ctx, accountID, updated.BotID, "", "card_paused")
	return outCard, nil
}

// UndoFromCard executes the Undo button on a RoutineCard, deleting a newly
// created routine/check_back or restoring the prior routine version for an update.
func (t *Toolset) UndoFromCard(ctx context.Context, cardID string, actor CardActor) (UndoResult, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return UndoResult{}, err
	}
	if isUntrustedCardActor(actor) {
		return UndoResult{}, ErrUntrustedCardAction
	}

	cardID = strings.TrimSpace(cardID)
	t.mu.Lock()
	rec, ok := t.cards[cardID]
	if !ok || rec.accountID != accountID {
		t.mu.Unlock()
		return UndoResult{}, ErrCardNotFound
	}
	if rec.undone {
		t.mu.Unlock()
		return UndoResult{}, ErrAlreadyUndone
	}
	isCreated := rec.created
	routineID := rec.card.RoutineID
	botID := rec.botID
	convID := rec.card.ConversationID
	var prevCopy *fire.Routine
	if rec.previous != nil {
		cp := rec.previous.Clone()
		prevCopy = &cp
	}
	t.mu.Unlock()

	target := fmt.Sprintf("routine:undo:%s", routineID)
	if err := t.recordAudit(ctx, accountID, botID, "", "routine_card_undo", target, "", "allowed", normalizeCardActor(actor)); err != nil {
		return UndoResult{}, err
	}

	if isCreated {
		if err := t.persistDelete(ctx, routineID); err != nil {
			return UndoResult{}, err
		}
		t.markCardUndone(accountID, cardID)
		t.emitRoutineChanged(ctx, accountID, botID, convID, "", routineID, 0, 1, "delete")
		t.logOutcome(ctx, accountID, botID, "", "card_undone_delete")
		return UndoResult{
			CardID:    cardID,
			RoutineID: routineID,
			Deleted:   true,
		}, nil
	}

	if prevCopy == nil {
		return UndoResult{}, fmt.Errorf("%w: no previous snapshot available to undo", ports.ErrConflict)
	}

	current, err := t.routines.Get(ctx, routineID)
	if err != nil {
		return UndoResult{}, err
	}
	restored := prevCopy.Clone()
	baseVersion := current.Version
	restored.Version = baseVersion + 1

	var trigToSave *fire.Trigger
	if len(restored.Triggers) > 0 {
		tr := restored.Triggers[0].Clone()
		trigToSave = &tr
	}
	if err := t.persistUpdate(ctx, restored, baseVersion, trigToSave); err != nil {
		return UndoResult{}, err
	}

	t.markCardUndone(accountID, cardID)
	t.emitRoutineChanged(ctx, accountID, botID, convID, "", routineID, restored.Version, baseVersion, "undo")
	t.logOutcome(ctx, accountID, botID, "", "card_undone_restore")
	return UndoResult{
		CardID:    cardID,
		RoutineID: routineID,
		Deleted:   false,
		Restored:  &restored,
	}, nil
}

// EditFromCard applies a human-initiated edit from a RoutineCard's Edit action,
// validating cron/zone and writing an audit row before persisting.
func (t *Toolset) EditFromCard(ctx context.Context, cardID string, patch RoutineUpdateArgs, actor CardActor) (RoutineCard, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return RoutineCard{}, err
	}
	if isUntrustedCardActor(actor) {
		return RoutineCard{}, ErrUntrustedCardAction
	}

	rec, ok := t.lookupCard(accountID, strings.TrimSpace(cardID))
	if !ok {
		return RoutineCard{}, ErrCardNotFound
	}

	patch.RoutineID = rec.card.RoutineID
	// Human-initiated card edit runs with explicit Allow decision (still audited before mutation).
	tc := loop.ToolContext{
		AccountID:      accountID,
		BotID:          rec.botID,
		ConversationID: rec.card.ConversationID,
		Origin:         "person",
		Call: ports.ToolCall{
			ID:   t.nextID("cll"),
			Name: ToolRoutineUpdate,
		},
		Decision: ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAllow,
			Kind:    ports.ActionKindChange,
			Step:    "human_card_edit",
			Reason:  "human_card_edit",
		},
	}
	resp, err := t.RoutineUpdate(ctx, tc, patch)
	if err != nil {
		return RoutineCard{}, err
	}
	return resp.Card, nil
}

// --- Policy, Taint, Approval & Audit Gate ---

func (t *Toolset) enforcePolicyAndApproval(
	ctx context.Context,
	tc loop.ToolContext,
	accountID, botID, toolName, target, summary string,
	hasModelOverride bool,
	rawArgs any,
) (ports.PolicyDecision, error) {
	if tc.Decision.Outcome == ports.PolicyOutcomeDeny {
		return tc.Decision, fmt.Errorf("%w: %s", ErrPolicyDenied, t.scrubSecrets(tc.Decision.Reason))
	}

	tainted := t.isRunTainted(ctx, tc)

	call := tc.Call
	if strings.TrimSpace(call.Name) == "" {
		call.Name = toolName
	}
	if strings.TrimSpace(call.ID) == "" {
		call.ID = t.nextID("cll")
	}
	if len(call.Arguments) == 0 && rawArgs != nil {
		if encoded, err := json.Marshal(rawArgs); err == nil {
			call.Arguments = encoded
		}
	}

	origin := normalizeOrigin(tc.Origin)
	req := ports.PolicyRequest{
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: strings.TrimSpace(tc.ConversationID),
		RunID:          strings.TrimSpace(tc.RunID),
		Origin:         origin,
		Mode:           t.policyMode,
		Tainted:        tainted,
		Target:         target,
		Kind:           ports.ActionKindChange,
		Call:           call,
	}

	// Hard-block untrusted prompt-injection attempts to mutate routine model
	// overrides or any control-plane policy (F2/F22).
	if tainted {
		if hasModelOverride {
			dec := ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeDeny,
				Kind:    ports.ActionKindChange,
				RuleID:  taint.RuleHardBlockModelPolicy,
				Reason:  taint.ReasonHardBlock,
				Step:    taint.StepTaint,
			}
			_ = t.recordAudit(ctx, accountID, botID, tc.RunID, toolName, target, dec.RuleID, "denied", tc.Origin)
			return dec, fmt.Errorf("%w: tainted run cannot set routine model override (%s)", ErrPolicyDenied, dec.RuleID)
		}
		if blockDec, blocked := taint.EvaluateTaintHardBlock(req); blocked {
			_ = t.recordAudit(ctx, accountID, botID, tc.RunID, toolName, target, blockDec.RuleID, "denied", tc.Origin)
			return blockDec, fmt.Errorf("%w: %s (%s)", ErrPolicyDenied, blockDec.Reason, blockDec.RuleID)
		}
	}

	// If loop.Runner already ran Policy.Decide and received PolicyOutcomeAsk,
	// loop.Runner only dispatches the tool handler after human approval succeeded.
	if tc.Decision.Outcome == ports.PolicyOutcomeAsk {
		return tc.Decision, nil
	}

	// If untainted and loop.Runner already evaluated Policy.Decide -> Allow (or
	// explicitly marked PolicyApproved), honor it without prompting twice.
	if !tainted && (tc.Decision.Outcome == ports.PolicyOutcomeAllow || tc.PolicyApproved) {
		if tc.Decision.Outcome != "" {
			return tc.Decision, nil
		}
		return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Kind: ports.ActionKindChange}, nil
	}

	// Otherwise (direct call outside loop.Runner, or tainted run that was not
	// already human-approved), evaluate Policy.Decide and enforce POL-CARDS approval.
	var dec ports.PolicyDecision
	if t.policy != nil {
		var err error
		dec, err = t.policy.Decide(ctx, req)
		if err != nil {
			return dec, fmt.Errorf("%w: %v", ErrPolicyDenied, err)
		}
	} else {
		// Fail closed if no Policy is configured for direct or tainted calls.
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    ports.ActionKindChange,
			Reason:  "policy_unconfigured",
		}, ErrPolicyRequired
	}

	// Untrusted runs MUST NEVER silently mutate routines or schedule check_back
	// without explicit human confirmation via POL-CARDS (F2).
	if tainted && dec.Outcome == ports.PolicyOutcomeAllow {
		dec = ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindChange,
			Step:    taint.StepTaint,
			Reason:  taint.ReasonUntrustedEscalation,
		}
	}

	switch dec.Outcome {
	case ports.PolicyOutcomeAllow:
		return dec, nil
	case ports.PolicyOutcomeDeny:
		return dec, fmt.Errorf("%w: %s", ErrPolicyDenied, t.scrubSecrets(dec.Reason))
	case ports.PolicyOutcomeAsk:
		if t.approvals == nil {
			return dec, ErrPolicyRequired
		}
		runID := normalizeULIDLength(tc.RunID, t.nextID("run"))
		callForCard := call
		callForCard.ID = normalizeULIDLength(call.ID, t.nextID("cll"))
		// Scrub secret material from arguments placed on approval cards.
		callForCard.Arguments = t.scrubJSONArguments(call.Arguments)

		ans, err := t.approvals.Await(ctx, ports.ApprovalRequest{
			ID:             t.nextID("apr"),
			AccountID:      accountID,
			BotID:          botID,
			ConversationID: strings.TrimSpace(tc.ConversationID),
			RunID:          runID,
			Call:           callForCard,
			Decision:       dec,
			Summary:        truncateRunes(t.scrubSecrets(summary), maxCardSummaryRunes),
			Metadata: map[string]string{
				"origin":          origin,
				"target":          t.scrubSecrets(target),
				"bot_id":          botID,
				"conversation_id": strings.TrimSpace(tc.ConversationID),
			},
		})
		if err != nil {
			return dec, fmt.Errorf("%w: %v", ErrPolicyDenied, err)
		}
		if !ans.Allowed || (ans.Kind != "" && !ans.Kind.Allowed()) {
			return dec, fmt.Errorf("%w: approval denied", ErrPolicyDenied)
		}
		return dec, nil
	default:
		return dec, ErrPolicyDenied
	}
}

func (t *Toolset) isRunTainted(ctx context.Context, tc loop.ToolContext) bool {
	if tc.Tainted {
		return true
	}
	if isUntrustedOrigin(tc.Origin) {
		return true
	}
	if t.taintChecker == nil || strings.TrimSpace(tc.RunID) == "" {
		return false
	}
	tainted, err := t.taintChecker.Tainted(ctx, tc.RunID)
	if err != nil {
		// Fail closed on taint lookup errors.
		return true
	}
	return tainted
}

func (t *Toolset) recordAudit(ctx context.Context, accountID, botID, runID, tool, target, ruleID, outcome, origin string) error {
	if t.audit == nil {
		return nil
	}
	actor := "bot:" + botID
	if origin != "" {
		actor = normalizeOrigin(origin) + ":" + actor
	}
	_, err := t.audit.Record(ctx, audit.Entry{
		AccountID: accountID,
		Actor:     actor,
		BotID:     botID,
		RunID:     strings.TrimSpace(runID),
		Tool:      tool,
		Kind:      ports.ActionKindChange,
		Target:    t.scrubSecrets(target),
		RuleID:    ruleID,
		Outcome:   outcome,
		Secrets:   t.knownSecrets,
	})
	return err
}

// --- Persistence & Events ---

func (t *Toolset) enforceRoutineCap(ctx context.Context, botID string) error {
	count := 0
	cursor := ""
	seen := make(map[string]struct{})
	for {
		page, err := t.routines.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"bot_id": botID},
		})
		if err != nil {
			return err
		}
		for _, r := range page.Items {
			if r.BotID == botID {
				count++
			}
		}
		if count >= MaxRoutinesPerBot {
			return ErrRoutineLimitExceeded
		}
		if page.NextCursor == "" {
			break
		}
		if _, dup := seen[page.NextCursor]; dup {
			break
		}
		seen[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
	return nil
}

func (t *Toolset) listTriggersForRoutine(ctx context.Context, routineID string) ([]fire.Trigger, error) {
	if t.triggers == nil {
		return nil, nil
	}
	var out []fire.Trigger
	cursor := ""
	seen := make(map[string]struct{})
	for {
		page, err := t.triggers.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"routine_id": routineID},
		})
		if err != nil {
			return nil, err
		}
		for _, tr := range page.Items {
			if tr.RoutineID == routineID {
				out = append(out, tr.Clone())
			}
		}
		if page.NextCursor == "" {
			break
		}
		if _, dup := seen[page.NextCursor]; dup {
			break
		}
		seen[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
	return out, nil
}

func (t *Toolset) persistCreate(ctx context.Context, routine fire.Routine, trigger fire.Trigger) error {
	writeFn := func(txCtx context.Context) error {
		if t.versioned != nil {
			if err := t.versioned.PutIfVersion(txCtx, routine.Clone(), 0); err != nil {
				return err
			}
		} else {
			if err := t.routines.Put(txCtx, routine.Clone()); err != nil {
				return err
			}
		}
		if t.triggers != nil {
			if err := t.triggers.Put(txCtx, trigger.Clone()); err != nil {
				return err
			}
		}
		return nil
	}
	if t.tx != nil {
		return t.tx.InTx(ctx, writeFn)
	}
	return writeFn(ctx)
}

func (t *Toolset) persistUpdate(ctx context.Context, routine fire.Routine, baseVersion int64, trigger *fire.Trigger) error {
	writeFn := func(txCtx context.Context) error {
		if t.versioned != nil {
			if err := t.versioned.PutIfVersion(txCtx, routine.Clone(), baseVersion); err != nil {
				return err
			}
		} else {
			if err := t.routines.Put(txCtx, routine.Clone()); err != nil {
				return err
			}
		}
		if t.triggers != nil && trigger != nil {
			if err := t.triggers.Put(txCtx, trigger.Clone()); err != nil {
				return err
			}
		}
		return nil
	}
	if t.tx != nil {
		return t.tx.InTx(ctx, writeFn)
	}
	return writeFn(ctx)
}

func (t *Toolset) persistDelete(ctx context.Context, routineID string) error {
	writeFn := func(txCtx context.Context) error {
		if t.triggers != nil {
			triggers, err := t.listTriggersForRoutine(txCtx, routineID)
			if err != nil {
				return err
			}
			for _, tr := range triggers {
				if err := t.triggers.Delete(txCtx, tr.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
					return err
				}
			}
		}
		return t.routines.Delete(txCtx, routineID)
	}
	if t.tx != nil {
		return t.tx.InTx(ctx, writeFn)
	}
	return writeFn(ctx)
}

func (t *Toolset) emitRoutineChanged(ctx context.Context, accountID, botID, convID, runID, routineID string, version, baseVersion int64, op string) {
	if t.events != nil {
		_, _ = t.events.Append(ctx, eventlog.AppendRequest{
			BotID:          botID,
			ConversationID: strings.TrimSpace(convID),
			RunID:          strings.TrimSpace(runID),
			At:             t.clock.Now().UTC(),
			Event: gen.ConfigChangedEvent{
				ObjectType:  "routine",
				ID:          routineID,
				Version:     version,
				BaseVersion: baseVersion,
				ChangedBy:   "bot:" + botID,
				Operation:   op,
			},
		})
	}
	if t.bus != nil {
		payload, err := json.Marshal(map[string]any{
			"account_id": accountID,
			"bot_id":     botID,
			"routine_id": routineID,
			"version":    version,
			"operation":  op,
		})
		if err == nil {
			_ = t.bus.Publish(ctx, cloud.EventTopicRoutineChanged, payload)
		}
	}
}

// --- Schedule, Cron, Natural-Language & When Parsing ---

type builtSchedule struct {
	spec      json.RawMessage
	rule      string
	humanRule string
	nextTimes []time.Time
}

func buildScheduleTrigger(
	explicitCron string,
	naturalOrCron string,
	preset string,
	hourOpt *int,
	minOpt *int,
	tzName string,
	loc *time.Location,
	now time.Time,
) (builtSchedule, error) {
	explicitCron = strings.TrimSpace(explicitCron)
	naturalOrCron = strings.TrimSpace(naturalOrCron)
	preset = strings.ToLower(strings.TrimSpace(preset))

	if hourOpt != nil && (*hourOpt < 0 || *hourOpt > 23) {
		return builtSchedule{}, fmt.Errorf("%w: hour must be 0..23", ErrInvalidCron)
	}
	if minOpt != nil && (*minOpt < 0 || *minOpt > 59) {
		return builtSchedule{}, fmt.Errorf("%w: minute must be 0..59", ErrInvalidCron)
	}

	var (
		spec       cloud.ScheduleSpec
		ruleText   string
		humanRule  string
		cronToUse  string
		presetUse  string
		parsedHour = hourOpt
		parsedMin  = minOpt
	)

	switch {
	case explicitCron != "":
		// Strict cron validation: NEVER fall back to natural-language parsing
		// when the model explicitly supplied a `cron` field (AC-2), and always
		// honor explicit `cron` over any default `preset`.
		stripped := stripCronTZPrefix(explicitCron)
		if strings.HasPrefix(stripped, "@") {
			presetUse = strings.ToLower(strings.TrimPrefix(stripped, "@"))
		} else {
			if _, err := cloud.ParseCron(stripped, loc); err != nil {
				return builtSchedule{}, fmt.Errorf("%w: %v", ErrInvalidCron, err)
			}
			cronToUse = stripped
		}
	case naturalOrCron != "" && (preset == "" || (parsedHour == nil && parsedMin == nil)):
		stripped := stripCronTZPrefix(naturalOrCron)
		if _, err := cloud.ParseCron(stripped, loc); err == nil {
			cronToUse = stripped
		} else if nlCron, nlPreset, nlH, nlM, nlErr := ParseNaturalSchedule(naturalOrCron); nlErr == nil {
			cronToUse, presetUse, parsedHour, parsedMin = nlCron, nlPreset, nlH, nlM
		} else if preset != "" {
			presetUse = preset
		} else {
			return builtSchedule{}, nlErr
		}
	case preset != "":
		presetUse = preset
	case naturalOrCron != "":
		stripped := stripCronTZPrefix(naturalOrCron)
		if _, err := cloud.ParseCron(stripped, loc); err == nil {
			cronToUse = stripped
		} else {
			var nlErr error
			cronToUse, presetUse, parsedHour, parsedMin, nlErr = ParseNaturalSchedule(naturalOrCron)
			if nlErr != nil {
				return builtSchedule{}, nlErr
			}
		}
	default:
		return builtSchedule{}, fmt.Errorf("%w: cron, preset, or schedule is required", ErrInvalidCron)
	}

	spec.TZ = tzName
	if presetUse != "" {
		spec.Preset = presetUse
		spec.Hour = parsedHour
		spec.Minute = parsedMin
		// Materialize canonical 5-field cron for standard presets so callers and cards
		// observe the exact cron expression (for example "0 8 * * 1-5").
		if canonical, ok := canonicalPresetCron(presetUse, parsedHour, parsedMin); ok {
			spec.Cron = canonical
			spec.Preset = ""
			spec.Hour = nil
			spec.Minute = nil
			ruleText = canonical
		} else {
			ruleText = "@" + presetUse
		}
	} else {
		spec.Cron = cronToUse
		ruleText = cronToUse
	}

	rawSpec, err := json.Marshal(spec)
	if err != nil {
		return builtSchedule{}, fmt.Errorf("%w: encode schedule spec: %v", ErrInvalidCron, err)
	}

	sched, err := cloud.ParseScheduleSpec(rawSpec)
	if err != nil {
		return builtSchedule{}, fmt.Errorf("%w: %v", ErrInvalidCron, err)
	}

	nextUTC := sched.NextTimes(DefaultNextFiresCount, now)
	if len(nextUTC) < DefaultNextFiresCount {
		return builtSchedule{}, fmt.Errorf("%w: schedule %q produces fewer than %d future fire times", ErrInvalidCron, ruleText, DefaultNextFiresCount)
	}

	nextLocal := make([]time.Time, len(nextUTC))
	for i, ts := range nextUTC {
		nextLocal[i] = ts.In(loc)
	}

	humanRule = formatHumanRule(ruleText, tzName)
	return builtSchedule{
		spec:      rawSpec,
		rule:      ruleText,
		humanRule: humanRule,
		nextTimes: nextLocal,
	}, nil
}

func canonicalPresetCron(preset string, hourOpt, minOpt *int) (string, bool) {
	h := 0
	m := 0
	if hourOpt != nil {
		h = *hourOpt
	}
	if minOpt != nil {
		m = *minOpt
	}
	switch preset {
	case "hourly":
		return fmt.Sprintf("%d * * * *", m), true
	case "daily":
		return fmt.Sprintf("%d %d * * *", m, h), true
	case "weekdays":
		return fmt.Sprintf("%d %d * * 1-5", m, h), true
	case "weekly":
		return fmt.Sprintf("%d %d * * 0", m, h), true
	case "monthly":
		return fmt.Sprintf("%d %d 1 * *", m, h), true
	default:
		return "", false
	}
}

var (
	reEveryMinutes = regexp.MustCompile(`^every\s+(\d+)\s*(?:m|min|mins|minute|minutes)$`)
	reEveryHours   = regexp.MustCompile(`^every\s+(\d+)\s*(?:h|hr|hrs|hour|hours)(?:\s+at\s+:?(\d{1,2}))?$`)
	reHourlyAt     = regexp.MustCompile(`^(?:hourly|every\s+hour)(?:\s+at\s+:?(\d{1,2}))?$`)
	reMonthlyDay   = regexp.MustCompile(`^(?:monthly|every\s+month)(?:\s+on(?:\s+the|\s+day)?\s+(\d{1,2})(?:st|nd|rd|th)?)?(?:\s+at\s+(.+))?$`)
	reMonthlyOrd   = regexp.MustCompile(`^(?:every|on(?:\s+the)?)\s+(\d{1,2})(?:st|nd|rd|th)?\s+(?:day\s+)?of\s+(?:the\s+|every\s+)?month(?:\s+at\s+(.+))?$`)
	reLastDay      = regexp.MustCompile(`^(?:last\s+day(?:\s+of\s+(?:the\s+)?month)?|monthly\s+last\s+day)(?:\s+at\s+(.+))?$`)
	reClockTime    = regexp.MustCompile(`^(\d{1,2})(?::(\d{2}))?\s*(am|pm)?$`)
	reRelativeIn   = regexp.MustCompile(`^(?:in\s+)?(?:(\d+)\s*(w|wk|wks|week|weeks|d|day|days|h|hr|hrs|hour|hours|m|min|mins|minute|minutes|s|sec|secs|second|seconds)\s*(?:and\s+)?)+$`)
	reRelPart      = regexp.MustCompile(`(\d+)\s*(w|wk|wks|week|weeks|d|day|days|h|hr|hrs|hour|hours|m|min|mins|minute|minutes|s|sec|secs|second|seconds)`)
)

var naturalWeekdayMap = map[string]int{
	"sun": 0, "sunday": 0, "sundays": 0,
	"mon": 1, "monday": 1, "mondays": 1,
	"tue": 2, "tues": 2, "tuesday": 2, "tuesdays": 2,
	"wed": 3, "wednesday": 3, "wednesdays": 3,
	"thu": 4, "thur": 4, "thurs": 4, "thursday": 4, "thursdays": 4,
	"fri": 5, "friday": 5, "fridays": 5,
	"sat": 6, "saturday": 6, "saturdays": 6,
}

// ParseNaturalSchedule converts common natural-language schedule descriptions
// (such as "every weekday at 8", "daily at 9:30am", "every monday and wednesday at 14:00",
// "every 15 minutes", "last day of month at 18:00") into a canonical 5-field
// cron expression or preset.
func ParseNaturalSchedule(phrase string) (cronExpr string, preset string, hour *int, minute *int, err error) {
	norm := strings.ToLower(strings.TrimSpace(phrase))
	norm = strings.Join(strings.Fields(norm), " ")
	if norm == "" {
		return "", "", nil, nil, fmt.Errorf("%w: empty schedule", ErrInvalidCron)
	}

	if m := reEveryMinutes.FindStringSubmatch(norm); m != nil {
		n, convErr := strconv.Atoi(m[1])
		if convErr != nil || n < 1 || n > 59 {
			return "", "", nil, nil, fmt.Errorf("%w: minute step must be 1..59", ErrInvalidCron)
		}
		if n == 1 {
			return "* * * * *", "", nil, nil, nil
		}
		return fmt.Sprintf("*/%d * * * *", n), "", nil, nil, nil
	}

	if m := reEveryHours.FindStringSubmatch(norm); m != nil {
		n, convErr := strconv.Atoi(m[1])
		if convErr != nil || n < 1 || n > 23 {
			return "", "", nil, nil, fmt.Errorf("%w: hour step must be 1..23", ErrInvalidCron)
		}
		minVal := 0
		if m[2] != "" {
			minVal, convErr = strconv.Atoi(m[2])
			if convErr != nil || minVal < 0 || minVal > 59 {
				return "", "", nil, nil, fmt.Errorf("%w: invalid minute %q", ErrInvalidCron, m[2])
			}
		}
		if n == 1 {
			return fmt.Sprintf("%d * * * *", minVal), "", nil, nil, nil
		}
		return fmt.Sprintf("%d */%d * * *", minVal, n), "", nil, nil, nil
	}

	if m := reHourlyAt.FindStringSubmatch(norm); m != nil {
		minVal := 0
		if m[1] != "" {
			var convErr error
			minVal, convErr = strconv.Atoi(m[1])
			if convErr != nil || minVal < 0 || minVal > 59 {
				return "", "", nil, nil, fmt.Errorf("%w: invalid minute %q", ErrInvalidCron, m[1])
			}
		}
		return fmt.Sprintf("%d * * * *", minVal), "", nil, nil, nil
	}

	if m := reLastDay.FindStringSubmatch(norm); m != nil {
		h, minVal := 9, 0
		if strings.TrimSpace(m[1]) != "" {
			var tErr error
			h, minVal, tErr = parseClockTime(m[1])
			if tErr != nil {
				return "", "", nil, nil, tErr
			}
		}
		return "", "last_day", &h, &minVal, nil
	}

	if m := reMonthlyDay.FindStringSubmatch(norm); m != nil {
		dom := 1
		if m[1] != "" {
			var convErr error
			dom, convErr = strconv.Atoi(m[1])
			if convErr != nil || dom < 1 || dom > 31 {
				return "", "", nil, nil, fmt.Errorf("%w: day of month must be 1..31", ErrInvalidCron)
			}
		}
		h, minVal := 9, 0
		if strings.TrimSpace(m[2]) != "" {
			var tErr error
			h, minVal, tErr = parseClockTime(m[2])
			if tErr != nil {
				return "", "", nil, nil, tErr
			}
		}
		return fmt.Sprintf("%d %d %d * *", minVal, h, dom), "", nil, nil, nil
	}

	if m := reMonthlyOrd.FindStringSubmatch(norm); m != nil {
		dom, convErr := strconv.Atoi(m[1])
		if convErr != nil || dom < 1 || dom > 31 {
			return "", "", nil, nil, fmt.Errorf("%w: day of month must be 1..31", ErrInvalidCron)
		}
		h, minVal := 9, 0
		if strings.TrimSpace(m[2]) != "" {
			var tErr error
			h, minVal, tErr = parseClockTime(m[2])
			if tErr != nil {
				return "", "", nil, nil, tErr
			}
		}
		return fmt.Sprintf("%d %d %d * *", minVal, h, dom), "", nil, nil, nil
	}

	// Split optional "at <time>" clause.
	cadencePart := norm
	timePart := ""
	if idx := strings.LastIndex(norm, " at "); idx >= 0 {
		cadencePart = strings.TrimSpace(norm[:idx])
		timePart = strings.TrimSpace(norm[idx+4:])
	}

	h, minVal := 9, 0
	if timePart != "" {
		var tErr error
		h, minVal, tErr = parseClockTime(timePart)
		if tErr != nil {
			return "", "", nil, nil, tErr
		}
	}

	switch cadencePart {
	case "weekday", "weekdays", "every weekday", "every weekdays", "on weekdays":
		return fmt.Sprintf("%d %d * * 1-5", minVal, h), "", nil, nil, nil
	case "weekend", "weekends", "every weekend", "on weekends":
		return fmt.Sprintf("%d %d * * 0,6", minVal, h), "", nil, nil, nil
	case "daily", "every day", "everyday", "every morning", "every evening", "every night":
		if timePart == "" {
			switch cadencePart {
			case "every evening":
				h = 18
			case "every night":
				h = 21
			}
		}
		return fmt.Sprintf("%d %d * * *", minVal, h), "", nil, nil, nil
	case "weekly", "every week":
		return fmt.Sprintf("%d %d * * 0", minVal, h), "", nil, nil, nil
	}

	// Match weekday names: "every monday", "every mon, wed, fri", "every week on friday".
	trimmedDays := strings.TrimPrefix(cadencePart, "every week on ")
	trimmedDays = strings.TrimPrefix(trimmedDays, "weekly on ")
	trimmedDays = strings.TrimPrefix(trimmedDays, "every ")
	trimmedDays = strings.TrimPrefix(trimmedDays, "on ")
	if dows, ok := parseWeekdayList(trimmedDays); ok {
		parts := make([]string, len(dows))
		for i, d := range dows {
			parts[i] = strconv.Itoa(d)
		}
		return fmt.Sprintf("%d %d * * %s", minVal, h, strings.Join(parts, ",")), "", nil, nil, nil
	}

	return "", "", nil, nil, fmt.Errorf("%w: unrecognized schedule %q", ErrInvalidCron, phrase)
}

func parseClockTime(raw string) (int, int, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "noon":
		return 12, 0, nil
	case "midnight":
		return 0, 0, nil
	}
	m := reClockTime.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, fmt.Errorf("%w: invalid time %q", ErrInvalidCron, raw)
	}
	h, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, 0, fmt.Errorf("%w: invalid hour %q", ErrInvalidCron, raw)
	}
	minVal := 0
	if m[2] != "" {
		minVal, err = strconv.Atoi(m[2])
		if err != nil || minVal < 0 || minVal > 59 {
			return 0, 0, fmt.Errorf("%w: invalid minute %q", ErrInvalidCron, raw)
		}
	}
	meridiem := m[3]
	if meridiem != "" {
		if h < 1 || h > 12 {
			return 0, 0, fmt.Errorf("%w: 12-hour clock value out of range in %q", ErrInvalidCron, raw)
		}
		if meridiem == "am" && h == 12 {
			h = 0
		} else if meridiem == "pm" && h != 12 {
			h += 12
		}
	} else if h < 0 || h > 23 {
		return 0, 0, fmt.Errorf("%w: hour out of range in %q", ErrInvalidCron, raw)
	}
	return h, minVal, nil
}

func parseWeekdayList(raw string) ([]int, bool) {
	cleaned := strings.ReplaceAll(raw, " and ", ",")
	cleaned = strings.ReplaceAll(cleaned, "&", ",")
	tokens := strings.Split(cleaned, ",")
	seen := make(map[int]struct{})
	var out []int
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		d, ok := naturalWeekdayMap[tok]
		if !ok {
			return nil, false
		}
		if _, dup := seen[d]; !dup {
			seen[d] = struct{}{}
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	sort.Ints(out)
	return out, true
}

// ParseWhen resolves a `check_back` or `once` time expression (RFC3339, local
// datetime, Go duration, "in 20 minutes", "tomorrow at 9am", "at 5pm") into a
// strictly future UTC instant relative to now and loc.
func ParseWhen(raw string, now time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, fmt.Errorf("%w: when is required", ErrInvalidWhen)
	}
	nowUTC := now.UTC()
	var parsed time.Time
	var ok bool

	// 1. RFC3339 / RFC3339Nano timestamps.
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if ts, err := time.Parse(layout, s); err == nil {
			parsed = ts.UTC()
			ok = true
			break
		}
	}

	// 2. Local datetime strings in loc.
	if !ok {
		for _, layout := range []string{
			"2006-01-02T15:04:05",
			"2006-01-02T15:04",
			"2006-01-02 15:04:05",
			"2006-01-02 15:04",
		} {
			if ts, err := time.ParseInLocation(layout, s, loc); err == nil {
				parsed = ts.UTC()
				ok = true
				break
			}
		}
	}

	// 3. Go duration shorthand (for example "20m", "1h30m").
	if !ok {
		if d, err := time.ParseDuration(strings.ToLower(s)); err == nil {
			if d <= 0 {
				return time.Time{}, fmt.Errorf("%w: duration must be positive", ErrInvalidWhen)
			}
			parsed = nowUTC.Add(d)
			ok = true
		}
	}

	// 4. Relative phrases: "in 20 minutes", "in 1 hour and 30 minutes", "tomorrow at 9am", "today at 17:00", "at 5pm".
	if !ok {
		norm := strings.ToLower(strings.Join(strings.Fields(s), " "))
		switch {
		case reRelativeIn.MatchString(norm):
			matches := reRelPart.FindAllStringSubmatch(norm, -1)
			var total time.Duration
			for _, m := range matches {
				n, convErr := strconv.Atoi(m[1])
				if convErr != nil || n <= 0 {
					return time.Time{}, fmt.Errorf("%w: relative duration must be positive", ErrInvalidWhen)
				}
				switch m[2] {
				case "w", "wk", "wks", "week", "weeks":
					total += time.Duration(n) * 7 * 24 * time.Hour
				case "d", "day", "days":
					total += time.Duration(n) * 24 * time.Hour
				case "h", "hr", "hrs", "hour", "hours":
					total += time.Duration(n) * time.Hour
				case "m", "min", "mins", "minute", "minutes":
					total += time.Duration(n) * time.Minute
				case "s", "sec", "secs", "second", "seconds":
					total += time.Duration(n) * time.Second
				}
			}
			if total <= 0 {
				return time.Time{}, fmt.Errorf("%w: relative duration must be positive", ErrInvalidWhen)
			}
			parsed = nowUTC.Add(total)
			ok = true

		case strings.HasPrefix(norm, "tomorrow at "):
			h, minVal, tErr := parseClockTime(strings.TrimPrefix(norm, "tomorrow at "))
			if tErr != nil {
				return time.Time{}, fmt.Errorf("%w: %v", ErrInvalidWhen, tErr)
			}
			localNow := nowUTC.In(loc)
			targetLocal := time.Date(localNow.Year(), localNow.Month(), localNow.Day()+1, h, minVal, 0, 0, loc)
			parsed = targetLocal.UTC()
			ok = true

		case strings.HasPrefix(norm, "today at "):
			h, minVal, tErr := parseClockTime(strings.TrimPrefix(norm, "today at "))
			if tErr != nil {
				return time.Time{}, fmt.Errorf("%w: %v", ErrInvalidWhen, tErr)
			}
			localNow := nowUTC.In(loc)
			targetLocal := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), h, minVal, 0, 0, loc)
			parsed = targetLocal.UTC()
			ok = true

		case strings.HasPrefix(norm, "at "):
			h, minVal, tErr := parseClockTime(strings.TrimPrefix(norm, "at "))
			if tErr != nil {
				return time.Time{}, fmt.Errorf("%w: %v", ErrInvalidWhen, tErr)
			}
			localNow := nowUTC.In(loc)
			targetLocal := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), h, minVal, 0, 0, loc)
			if !targetLocal.UTC().After(nowUTC) {
				targetLocal = time.Date(localNow.Year(), localNow.Month(), localNow.Day()+1, h, minVal, 0, 0, loc)
			}
			parsed = targetLocal.UTC()
			ok = true
		}
	}

	if !ok {
		return time.Time{}, fmt.Errorf("%w: cannot parse %q", ErrInvalidWhen, raw)
	}
	if !parsed.After(nowUTC) {
		return time.Time{}, fmt.Errorf("%w: time %q must be in the future", ErrInvalidWhen, raw)
	}
	if parsed.Sub(nowUTC) > maxCheckBackHorizon {
		return time.Time{}, fmt.Errorf("%w: time %q exceeds maximum 5-year horizon", ErrInvalidWhen, raw)
	}
	return parsed, nil
}

// --- Store Adapter for internal/store/routines ---

// StoreAdapter adapts a concrete *storeroutines.Store (SQLite or PostgreSQL)
// to ports.VersionedRepo[fire.Routine], ports.Repo[fire.Trigger], and ports.Tx.
type StoreAdapter struct {
	store *storeroutines.Store
}

// NewStoreAdapter wraps store so it can be wired directly into Config.
func NewStoreAdapter(store *storeroutines.Store) (*StoreAdapter, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: routines store is required", ports.ErrInvalidInput)
	}
	return &StoreAdapter{store: store}, nil
}

// Routines returns a ports.VersionedRepo[fire.Routine] backed by store.
func (a *StoreAdapter) Routines() ports.VersionedRepo[fire.Routine] {
	return &adaptedRoutineRepo{store: a.store}
}

// Triggers returns a ports.Repo[fire.Trigger] backed by store.
func (a *StoreAdapter) Triggers() ports.Repo[fire.Trigger] {
	return &adaptedTriggerRepo{store: a.store}
}

// Tx returns the store's ports.Tx boundary.
func (a *StoreAdapter) Tx() ports.Tx { return a.store }

type adaptedRoutineRepo struct {
	store *storeroutines.Store
}

func (r *adaptedRoutineRepo) Get(ctx context.Context, id string) (fire.Routine, error) {
	row, err := r.store.Routines().Get(ctx, id)
	if err != nil {
		return fire.Routine{}, err
	}
	out := routineFromStore(row)
	trigs, err := r.store.Triggers().ListByRoutine(ctx, out.ID)
	if err != nil {
		return fire.Routine{}, err
	}
	out.Triggers = make([]fire.Trigger, len(trigs))
	for i, tr := range trigs {
		out.Triggers[i] = triggerFromStore(tr)
	}
	return out, nil
}

func (r *adaptedRoutineRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[fire.Routine], error) {
	page, err := r.store.Routines().List(ctx, opts)
	if err != nil {
		return ports.Page[fire.Routine]{}, err
	}
	items := make([]fire.Routine, len(page.Items))
	for i, row := range page.Items {
		items[i] = routineFromStore(row)
	}
	return ports.Page[fire.Routine]{Items: items, NextCursor: page.NextCursor}, nil
}

func (r *adaptedRoutineRepo) Put(ctx context.Context, item fire.Routine) error {
	return r.store.Routines().Put(ctx, routineToStore(item))
}

func (r *adaptedRoutineRepo) PutIfVersion(ctx context.Context, item fire.Routine, baseVersion int64) error {
	return r.store.Routines().PutIfVersion(ctx, routineToStore(item), baseVersion)
}

func (r *adaptedRoutineRepo) Delete(ctx context.Context, id string) error {
	return r.store.Routines().Delete(ctx, id)
}

type adaptedTriggerRepo struct {
	store *storeroutines.Store
}

func (r *adaptedTriggerRepo) Get(ctx context.Context, id string) (fire.Trigger, error) {
	row, err := r.store.Triggers().Get(ctx, id)
	if err != nil {
		return fire.Trigger{}, err
	}
	return triggerFromStore(row), nil
}

func (r *adaptedTriggerRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[fire.Trigger], error) {
	page, err := r.store.Triggers().List(ctx, opts)
	if err != nil {
		return ports.Page[fire.Trigger]{}, err
	}
	items := make([]fire.Trigger, len(page.Items))
	for i, row := range page.Items {
		items[i] = triggerFromStore(row)
	}
	return ports.Page[fire.Trigger]{Items: items, NextCursor: page.NextCursor}, nil
}

func (r *adaptedTriggerRepo) Put(ctx context.Context, item fire.Trigger) error {
	return r.store.Triggers().Put(ctx, triggerToStore(item))
}

func (r *adaptedTriggerRepo) Delete(ctx context.Context, id string) error {
	return r.store.Triggers().Delete(ctx, id)
}

func routineToStore(in fire.Routine) storeroutines.Routine {
	return storeroutines.Routine{
		ID:            in.ID,
		AccountID:     in.AccountID,
		BotID:         in.BotID,
		Name:          in.Name,
		Instruction:   in.Instruction,
		Model:         storeroutines.JSONB(cloneRawJSON(in.Model)),
		Enabled:       in.Enabled,
		RememberItems: in.RememberItems,
		Retry:         in.Retry,
		Version:       in.Version,
	}
}

func routineFromStore(in storeroutines.Routine) fire.Routine {
	return fire.Routine{
		ID:            in.ID,
		AccountID:     in.AccountID,
		BotID:         in.BotID,
		Name:          in.Name,
		Instruction:   in.Instruction,
		Model:         json.RawMessage(in.Model.Clone()),
		Enabled:       in.Enabled,
		RememberItems: in.RememberItems,
		Retry:         in.Retry,
		Version:       in.Version,
	}
}

func triggerToStore(in fire.Trigger) storeroutines.RoutineTrigger {
	return storeroutines.RoutineTrigger{
		ID:        in.ID,
		AccountID: in.AccountID,
		RoutineID: in.RoutineID,
		Kind:      string(in.Kind),
		Spec:      storeroutines.JSONB(cloneRawJSON(in.Spec)),
	}
}

func triggerFromStore(in storeroutines.RoutineTrigger) fire.Trigger {
	return fire.Trigger{
		ID:        in.ID,
		AccountID: in.AccountID,
		RoutineID: in.RoutineID,
		Kind:      fire.TriggerKind(in.Kind),
		Spec:      json.RawMessage(in.Spec.Clone()),
	}
}

// --- Secret Scrubbing ---

var (
	reSecretURLUserinfo = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^\s/@]+)@`)
	reSecretKVAssign    = regexp.MustCompile(`(?i)(["']?)\b((?:[a-z0-9_-]*[_-])?(?:authorization|proxy[_-]?authorization|cookie|set[_-]?cookie|x[_-]bf[_-]vk|x[_-]api[_-]key|x[_-]auth[_-]token|x[_-]hugo[_-]token|password|passwd|passphrase|secret|client[_-]?secret|webhook[_-]?secret|api[_-]?key|apikey|token|id[_-]?token|oauth[_-]?token|csrf[_-]?token|access[_-]?token|refresh[_-]?token|auth[_-]?token|bearer[_-]?token|session[_-]?token|private[_-]?key|signing[_-]?key|encryption[_-]?key|kms[_-]?key|master[_-]?key|totp[_-]?seed|dsn|connection[_-]?string))\b(["']?)(\s*[:=]\s*)(?:(Bearer\s+\S+)|("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\s,&;"'}\]]+))`)
	reSecretBearer      = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	reSecretAWS         = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	reSecretXAI         = regexp.MustCompile(`\bxai-[A-Za-z0-9_\-]{8,}\b`)
	reSecretPrefixed    = regexp.MustCompile(`\b(?:sk-ant-|sk-proj-|sk_live_|rk_live_|ghp_|gho_|ghu_|ghs_|ghr_|github_pat_|xoxb-|xoxp-|xoxa-|xoxr-|xoxs-)[A-Za-z0-9_\-]{8,}\b`)
	reSecretPEM         = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]+-----[^-]+-----END [A-Z0-9 ]+-----`)
)

// ScrubSecrets redacts known runtime secrets (raw, URL-encoded, base64) and
// common credential/token/DSN/header/PEM patterns without corrupting ordinary prose.
func ScrubSecrets(s string, knownSecrets []string) string {
	if s == "" {
		return ""
	}
	out := scrubKnownSecretVariants(s, knownSecrets)
	out = reSecretPEM.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = telemetry.ScrubString(out, false)
	out = reSecretURLUserinfo.ReplaceAllString(out, "${1}"+telemetry.RedactedPlaceholder+"@")
	out = reSecretAWS.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reSecretXAI.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reSecretPrefixed.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reSecretKVAssign.ReplaceAllStringFunc(out, func(match string) string {
		parts := reSecretKVAssign.FindStringSubmatch(match)
		if len(parts) < 9 {
			return telemetry.RedactedPlaceholder
		}
		prefix := parts[1] + parts[2] + parts[3] + parts[4]
		switch {
		case parts[5] != "":
			return prefix + "Bearer " + telemetry.RedactedPlaceholder
		case parts[6] != "":
			return prefix + `"` + telemetry.RedactedPlaceholder + `"`
		case parts[7] != "":
			return prefix + `'` + telemetry.RedactedPlaceholder + `'`
		default:
			return prefix + telemetry.RedactedPlaceholder
		}
	})
	out = reSecretBearer.ReplaceAllString(out, "${1}"+telemetry.RedactedPlaceholder)
	return out
}

func scrubKnownSecretVariants(s string, secrets []string) string {
	if len(secrets) == 0 || s == "" {
		return s
	}
	seen := make(map[string]struct{}, len(secrets)*4)
	variants := make([]string, 0, len(secrets)*4)
	add := func(v string) {
		if len(v) < 3 {
			return
		}
		if _, dup := seen[v]; dup {
			return
		}
		seen[v] = struct{}{}
		variants = append(variants, v)
	}
	for _, raw := range secrets {
		if raw == "" {
			continue
		}
		add(raw)
		add(url.QueryEscape(raw))
		add(url.PathEscape(raw))
		add(base64.StdEncoding.EncodeToString([]byte(raw)))
		add(base64.RawStdEncoding.EncodeToString([]byte(raw)))
		add(base64.URLEncoding.EncodeToString([]byte(raw)))
		add(base64.RawURLEncoding.EncodeToString([]byte(raw)))
	}
	sort.Slice(variants, func(i, j int) bool {
		if len(variants[i]) != len(variants[j]) {
			return len(variants[i]) > len(variants[j])
		}
		return variants[i] < variants[j]
	})
	out := s
	for _, v := range variants {
		if strings.Contains(out, v) {
			out = strings.ReplaceAll(out, v, telemetry.RedactedPlaceholder)
		}
	}
	return out
}

func (t *Toolset) scrubSecrets(s string) string {
	return ScrubSecrets(s, t.knownSecrets)
}

func (t *Toolset) scrubJSONArguments(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return json.RawMessage(strconv.Quote(t.scrubSecrets(string(raw))))
	}
	scrubbed := t.scrubJSONValue(parsed)
	out, err := json.Marshal(scrubbed)
	if err != nil {
		return nil
	}
	return out
}

func (t *Toolset) scrubJSONValue(v any) any {
	switch node := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		for k, val := range node {
			out[k] = t.scrubJSONValue(val)
		}
		return out
	case []any:
		out := make([]any, len(node))
		for i, elem := range node {
			out[i] = t.scrubJSONValue(elem)
		}
		return out
	case string:
		return t.scrubSecrets(node)
	default:
		return v
	}
}

// --- Internal Helpers ---

func (t *Toolset) resolveAccount(ctx context.Context, explicit string) (string, context.Context, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", ctx, err
	}
	explicit = strings.TrimSpace(explicit)
	ctxAcct, hasCtx := ports.AccountFromContext(ctx)
	if hasCtx && explicit != "" && ctxAcct != explicit {
		return "", ctx, ports.ErrConflict
	}
	if hasCtx {
		return ctxAcct, ctx, nil
	}
	if explicit != "" {
		return explicit, ports.WithAccount(ctx, explicit), nil
	}
	return "", ctx, ports.ErrMissingAccount
}

func (t *Toolset) resolveTimezone(ctx context.Context, tc loop.ToolContext, explicitTimezone, explicitTZ, cronExpr string) (string, *time.Location, error) {
	tz1 := strings.TrimSpace(explicitTimezone)
	tz2 := strings.TrimSpace(explicitTZ)
	if tz1 != "" && tz2 != "" && tz1 != tz2 {
		return "", nil, fmt.Errorf("%w: conflicting timezone %q and tz %q", ErrInvalidTimezone, tz1, tz2)
	}
	tzName := tz1
	if tzName == "" {
		tzName = tz2
	}
	if prefixTZ := extractCronTZPrefix(cronExpr); prefixTZ != "" {
		if strings.EqualFold(prefixTZ, "local") {
			return "", nil, fmt.Errorf("%w: explicit IANA timezone required instead of %q", ErrInvalidTimezone, prefixTZ)
		}
		if _, err := time.LoadLocation(prefixTZ); err != nil {
			return "", nil, fmt.Errorf("%w: %q", ErrInvalidTimezone, prefixTZ)
		}
		if tzName != "" && tzName != prefixTZ {
			return "", nil, fmt.Errorf("%w: conflicting timezone %q and CRON_TZ %q", ErrInvalidTimezone, tzName, prefixTZ)
		}
		tzName = prefixTZ
	}
	if tzName == "" && t.timezoneResolver != nil {
		tzName = strings.TrimSpace(t.timezoneResolver(ctx, tc))
	}
	if tzName == "" {
		return t.defaultZone, t.defaultLoc, nil
	}
	if strings.EqualFold(tzName, "local") {
		return "", nil, fmt.Errorf("%w: explicit IANA timezone required instead of %q", ErrInvalidTimezone, tzName)
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %q", ErrInvalidTimezone, tzName)
	}
	return tzName, loc, nil
}

func (t *Toolset) describeExistingTrigger(ctx context.Context, tc loop.ToolContext, tr *fire.Trigger, now time.Time) (tzName, ruleText, humanRule string, nextTimes []time.Time) {
	if tr == nil {
		return t.defaultZone, "manual", "Manual trigger", nil
	}
	tz := extractTZFromSpec(tr.Spec)
	resolvedTZ, loc, err := t.resolveTimezone(ctx, tc, tz, "", "")
	if err != nil {
		resolvedTZ = t.defaultZone
		loc = t.defaultLoc
	}
	switch tr.Kind {
	case fire.TriggerSchedule:
		var spec cloud.ScheduleSpec
		_ = json.Unmarshal(tr.Spec, &spec)
		rule := strings.TrimSpace(spec.Cron)
		if rule == "" && spec.Preset != "" {
			rule = "@" + spec.Preset
		}
		if sched, sErr := cloud.ParseScheduleSpec(tr.Spec); sErr == nil {
			for _, ts := range sched.NextTimes(DefaultNextFiresCount, now) {
				nextTimes = append(nextTimes, ts.In(loc))
			}
		}
		return resolvedTZ, rule, formatHumanRule(rule, resolvedTZ), nextTimes
	case fire.TriggerOnce:
		if at, pErr := cloud.ParseOnceSpec(tr.Spec); pErr == nil {
			localAt := at.In(loc)
			return resolvedTZ, "once at " + localAt.Format(time.RFC3339), fmt.Sprintf("Once at %s (%s)", localAt.Format("2006-01-02 15:04"), resolvedTZ), []time.Time{localAt}
		}
		return resolvedTZ, "once", "One-shot trigger", nil
	default:
		return resolvedTZ, string(tr.Kind), string(tr.Kind), nil
	}
}

func (t *Toolset) nextID(prefix string) string {
	if t.idGen != nil {
		id := strings.TrimSpace(t.idGen(prefix))
		if id != "" {
			return id
		}
	}
	return storeroutines.NewULID()
}

func (t *Toolset) storeCard(rec *cardRecord) {
	t.mu.Lock()
	t.cards[rec.card.CardID] = rec
	t.mu.Unlock()
}

func (t *Toolset) lookupCard(accountID, cardID string) (*cardRecord, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.cards[cardID]
	if !ok || rec.accountID != accountID {
		return nil, false
	}
	return rec, true
}

func (t *Toolset) markCardUndone(accountID, cardID string) {
	t.mu.Lock()
	if rec, ok := t.cards[cardID]; ok && rec.accountID == accountID {
		rec.undone = true
		for i := range rec.card.Actions {
			if rec.card.Actions[i].ID == CardActionUndo {
				rec.card.Actions[i].Enabled = false
			}
		}
	}
	t.mu.Unlock()
}

func (t *Toolset) checkIdempotency(accountID, botID, tool, key, reqHash string) (ToolResponse, bool, error) {
	if key == "" {
		return ToolResponse{}, false, nil
	}
	k := idempotencyKey{accountID: accountID, botID: botID, tool: tool, key: key}
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.idempotency[k]
	if !ok {
		return ToolResponse{}, false, nil
	}
	if rec.requestHash != reqHash {
		return ToolResponse{}, false, fmt.Errorf("%w: idempotency_key reused with different arguments", ports.ErrConflict)
	}
	return ToolResponse{
		Routine: rec.response.Routine.Clone(),
		Card:    cloneCard(rec.response.Card),
	}, true, nil
}

func (t *Toolset) saveIdempotency(accountID, botID, tool, key, reqHash string, resp ToolResponse) {
	if key == "" {
		return
	}
	k := idempotencyKey{accountID: accountID, botID: botID, tool: tool, key: key}
	t.mu.Lock()
	t.idempotency[k] = idempotencyRecord{
		requestHash: reqHash,
		response: ToolResponse{
			Routine: resp.Routine.Clone(),
			Card:    cloneCard(resp.Card),
		},
	}
	t.mu.Unlock()
}

func (t *Toolset) logOutcome(ctx context.Context, accountID, botID, runID, outcome string) {
	if t.logger == nil {
		return
	}
	// Strictly emit non-secret identifiers and outcome per RTN-TOOLS logging spec.
	t.logger.InfoContext(ctx, EventRtnTools,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", strings.TrimSpace(runID)),
		slog.String("outcome", outcome),
	)
}

func defaultCardActions(enabled bool) []CardAction {
	pauseLabel := "Pause"
	if !enabled {
		pauseLabel = "Paused"
	}
	return []CardAction{
		{ID: CardActionEdit, Label: "Edit", Enabled: true},
		{ID: CardActionPause, Label: pauseLabel, Enabled: enabled},
		{ID: CardActionUndo, Label: "Undo", Enabled: true},
	}
}

func cloneCard(c RoutineCard) RoutineCard {
	out := c
	if c.NextFireTimes != nil {
		out.NextFireTimes = slices.Clone(c.NextFireTimes)
	}
	if c.Actions != nil {
		out.Actions = slices.Clone(c.Actions)
	}
	return out
}

func formatHumanRule(rule, tz string) string {
	return fmt.Sprintf("Schedule %s (%s)", rule, tz)
}

func deriveRoutineName(instruction string) string {
	clean := strings.Join(strings.Fields(instruction), " ")
	if clean == "" {
		return "Routine"
	}
	return truncateRunes(clean, maxRoutineNameRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func extractCronTZPrefix(expr string) string {
	trimmed := strings.TrimSpace(expr)
	if !strings.HasPrefix(trimmed, "CRON_TZ=") && !strings.HasPrefix(trimmed, "TZ=") {
		return ""
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return ""
	}
	_, tz, _ := strings.Cut(fields[0], "=")
	return strings.TrimSpace(tz)
}

func stripCronTZPrefix(expr string) string {
	trimmed := strings.TrimSpace(expr)
	if !strings.HasPrefix(trimmed, "CRON_TZ=") && !strings.HasPrefix(trimmed, "TZ=") {
		return trimmed
	}
	fields := strings.Fields(trimmed)
	if len(fields) < 2 {
		return ""
	}
	return strings.Join(fields[1:], " ")
}

func extractTZFromSpec(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, k := range []string{"tz", "timezone"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func normalizeRetry(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "none":
		return "none", nil
	case "safe":
		return "safe", nil
	default:
		return "", fmt.Errorf("%w: unsupported retry mode %q", ports.ErrInvalidInput, raw)
	}
}

func normalizeTriggerKind(raw string) (fire.TriggerKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(fire.TriggerSchedule):
		return fire.TriggerSchedule, nil
	case string(fire.TriggerOnce):
		return fire.TriggerOnce, nil
	case string(fire.TriggerManual):
		return fire.TriggerManual, nil
	default:
		return "", fmt.Errorf("%w: unsupported trigger_kind %q for chat routine tool", ports.ErrInvalidInput, raw)
	}
}

func validateOptionalModelJSON(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if !json.Valid(trimmed) {
		return fmt.Errorf("%w: model must be valid JSON", ports.ErrInvalidInput)
	}
	return nil
}

func hasNonEmptyJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte("{}"))
}

func normalizeOrigin(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "user"
	}
	return s
}

func isUntrustedOrigin(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "webhook", "email", "mail", "page", "browser", "file", "mcp", "bot", "inter_agent", "external", "untrusted":
		return true
	default:
		return false
	}
}

func isUntrustedCardActor(actor CardActor) bool {
	if actor.Untrusted || actor.Tainted {
		return true
	}
	src := strings.ToLower(strings.TrimSpace(actor.Source))
	if src != "" {
		switch src {
		case "person", "user", "human", "ui", "local_ui", "web", "mobile", "cli":
		default:
			return true
		}
	}
	id := strings.ToLower(strings.TrimSpace(actor.ActorID))
	for _, prefix := range []string{
		"bot:", "mcp:", "page:", "email:", "mail:", "file:",
		"routine:", "webhook:", "agent:", "model:", "tool:", "untrusted:", "plugin:",
	} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

func normalizeCardActor(actor CardActor) string {
	id := strings.TrimSpace(actor.ActorID)
	if id == "" {
		return "person"
	}
	if strings.HasPrefix(id, "user:") {
		return id
	}
	return "user:" + id
}

func normalizeULIDLength(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		s = fallback
	}
	if len(s) <= 26 {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:26]
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("%w: tool arguments must be a JSON object", ports.ErrInvalidInput)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing tokens in tool arguments", ports.ErrInvalidInput)
	}
	return nil
}

func toolErrSummary(tool string, err error) string {
	switch {
	case errors.Is(err, ErrInvalidCron):
		return tool + " invalid cron"
	case errors.Is(err, ErrInvalidTimezone):
		return tool + " invalid timezone"
	case errors.Is(err, ErrInvalidWhen):
		return tool + " invalid time"
	case errors.Is(err, ErrRoutineLimitExceeded):
		return tool + " limit exceeded"
	case errors.Is(err, ErrPolicyDenied), errors.Is(err, ErrPolicyRequired):
		return tool + " denied by policy"
	case errors.Is(err, audit.ErrAuditUnavailable):
		return tool + " audit unavailable"
	case errors.Is(err, ports.ErrNotFound):
		return tool + " not found"
	case errors.Is(err, ports.ErrConflict):
		return tool + " conflict"
	default:
		return tool + " failed"
	}
}

func hashJSON(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func cloneRawJSON(in json.RawMessage) json.RawMessage {
	if in == nil {
		return nil
	}
	return json.RawMessage(slices.Clone(in))
}

func derefTrim(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func boolPtr(v bool) *bool { return &v }

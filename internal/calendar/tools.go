package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storecal "github.com/hugo-ai/hugo/internal/store/calendar"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Built-in calendar agent tool names (CAP-MEM-KV-CALENDAR-02, D-079).
const (
	ToolCalendarNow         = "calendar_now"
	ToolCalendarList        = "calendar_list"
	ToolCalendarListEvents  = "calendar_list_events"
	ToolCalendarAdd         = "calendar_add"
	ToolCalendarCreateEvent = "calendar_create_event"
	ToolCalendarUpdate      = "calendar_update"
	ToolCalendarUpdateEvent = "calendar_update_event"
	ToolCalendarCancel      = "calendar_cancel"
	ToolCalendarCancelEvent = "calendar_cancel_event"
)

var (
	// ErrPolicyDenied indicates policy.Decide or human approval refused the tool call.
	ErrPolicyDenied = errors.New("calendar: tool invocation denied by policy")
	// ErrAuditUnavailable indicates the pre-dispatch audit row could not be written (fail-closed).
	ErrAuditUnavailable = errors.New("calendar: audit unavailable (fail-closed)")
)

var (
	calNowSchema    = json.RawMessage(`{"additionalProperties":false,"properties":{"tz":{"type":"string"},"window_hours":{"maximum":336,"minimum":1,"type":"integer"}},"type":"object"}`)
	calListSchema   = json.RawMessage(`{"additionalProperties":false,"properties":{"from":{"format":"date-time","type":"string"},"include_projected":{"type":"boolean"},"kind":{"type":"string"},"limit":{"maximum":200,"minimum":1,"type":"integer"},"to":{"format":"date-time","type":"string"}},"type":"object"}`)
	calAddSchema    = json.RawMessage(`{"additionalProperties":false,"properties":{"all_day":{"type":"boolean"},"attendees":{"items":{"type":"string"},"type":"array"},"ends_at":{"format":"date-time","type":"string"},"kind":{"enum":["event","milestone","deadline","reminder","block"],"type":"string"},"notes":{"type":"string"},"remind_before_minutes":{"items":{"type":"integer"},"type":"array"},"rrule":{"type":"string"},"starts_at":{"format":"date-time","type":"string"},"timezone":{"type":"string"},"title":{"type":"string"},"wake":{"type":"boolean"}},"required":["kind","title","starts_at"],"type":"object"}`)
	calUpdateSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"all_day":{"type":"boolean"},"attendees":{"items":{"type":"string"},"type":"array"},"ends_at":{"format":"date-time","type":"string"},"event_id":{"type":"string"},"expected_version":{"type":"integer"},"notes":{"type":"string"},"remind_before_minutes":{"items":{"type":"integer"},"type":"array"},"rrule":{"type":"string"},"starts_at":{"format":"date-time","type":"string"},"status":{"enum":["scheduled","done","cancelled"],"type":"string"},"timezone":{"type":"string"},"title":{"type":"string"},"wake":{"type":"boolean"}},"required":["event_id"],"type":"object"}`)
	calCancelSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"event_id":{"type":"string"},"expected_version":{"type":"integer"},"reason":{"type":"string"}},"required":["event_id"],"type":"object"}`)
)

// AuditRecorder persists fail-closed, hash-chained audit rows before every
// calendar tool side effect (satisfied by *audit.Recorder).
type AuditRecorder interface {
	Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error)
}

// ToolContext identifies the active bot run invoking a calendar_* tool.
type ToolContext struct {
	AccountID       string
	BotID           string
	UserID          string
	ConversationID  string
	RunID           string
	TaskSlug        string
	Origin          string
	Mode            ports.PolicyMode
	Tainted         bool
	DefaultTimezone string
}

// ToolboxConfig configures the policy-gated calendar_* agent tools.
type ToolboxConfig struct {
	Service   *Service
	Policy    ports.Policy
	Approvals ports.Approvals
	Audit     AuditRecorder
}

// Toolbox exposes `calendar_now`, `calendar_list`, `calendar_add`,
// `calendar_update`, and `calendar_cancel` gated by policy.Decide with
// pre-dispatch fail-closed audit logging (DOMAIN-FLOWS.md F2).
type Toolbox struct {
	service   *Service
	policy    ports.Policy
	approvals ports.Approvals
	audit     AuditRecorder
}

// NewToolbox constructs a Calendar Toolbox. Policy and Audit are required so
// tool calls always fail closed per DOMAIN-FLOWS.md F2.
func NewToolbox(cfg ToolboxConfig) (*Toolbox, error) {
	if cfg.Service == nil {
		return nil, fmt.Errorf("%w: calendar service is required", ports.ErrInvalidInput)
	}
	if cfg.Policy == nil {
		return nil, fmt.Errorf("%w: calendar policy is required", ports.ErrInvalidInput)
	}
	if cfg.Audit == nil {
		return nil, fmt.Errorf("%w: calendar audit recorder is required", ports.ErrInvalidInput)
	}
	return &Toolbox{
		service:   cfg.Service,
		policy:    cfg.Policy,
		approvals: cfg.Approvals,
		audit:     cfg.Audit,
	}, nil
}

// ToolSpecs returns the JSON Schema tool definitions for model turns.
func (tb *Toolbox) ToolSpecs() []ports.ToolSpec {
	return []ports.ToolSpec{
		{
			Name:        ToolCalendarNow,
			Description: "Return the current local date, time, resolved timezone, business-day flags, and upcoming agenda.",
			InputSchema: calNowSchema,
		},
		{
			Name:        ToolCalendarList,
			Description: "List calendar events and projected routine/assignment items within a time window.",
			InputSchema: calListSchema,
		},
		{
			Name:        ToolCalendarAdd,
			Description: "Create a native calendar entry (event, milestone, deadline, reminder, or block). Set kind=reminder and wake=true for check-backs.",
			InputSchema: calAddSchema,
		},
		{
			Name:        ToolCalendarUpdate,
			Description: "Update an existing native calendar entry with optimistic concurrency.",
			InputSchema: calUpdateSchema,
		},
		{
			Name:        ToolCalendarCancel,
			Description: "Cancel a native calendar entry, its future occurrences, pending reminders, and wake trigger.",
			InputSchema: calCancelSchema,
		},
	}
}

// Execute dispatches one calendar_* tool call after policy evaluation and
// fail-closed audit recording.
func (tb *Toolbox) Execute(ctx context.Context, tc ToolContext, call ports.ToolCall) ports.ToolOutput {
	out := ports.ToolOutput{ToolCallID: call.ID, ToolName: call.Name}
	if tb == nil || tb.service == nil {
		return calToolError(out, "internal_error", "calendar toolbox not initialized")
	}
	if strings.TrimSpace(tc.AccountID) != "" {
		ctx = ports.WithAccount(ctx, tc.AccountID)
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return calToolErrorFromErr(out, err)
	}

	switch call.Name {
	case ToolCalendarNow:
		return tb.execNow(ctx, tc, call, out)
	case ToolCalendarList, ToolCalendarListEvents:
		return tb.execList(ctx, tc, call, out)
	case ToolCalendarAdd, ToolCalendarCreateEvent:
		return tb.execAdd(ctx, tc, call, out)
	case ToolCalendarUpdate, ToolCalendarUpdateEvent:
		return tb.execUpdate(ctx, tc, call, out)
	case ToolCalendarCancel, ToolCalendarCancelEvent:
		return tb.execCancel(ctx, tc, call, out)
	default:
		return calToolError(out, "unknown_tool", fmt.Sprintf("unknown calendar tool %q", call.Name))
	}
}

func (tb *Toolbox) execNow(ctx context.Context, tc ToolContext, call ports.ToolCall, out ports.ToolOutput) ports.ToolOutput {
	var args struct {
		TZ          string `json:"tz,omitempty"`
		WindowHours int    `json:"window_hours,omitempty"`
	}
	if err := decodeCalToolArgs(call.Arguments, &args); err != nil {
		return calToolError(out, "invalid_arguments", err.Error())
	}
	if err := tb.authorizeAndAudit(ctx, tc, call, ports.ActionKindRead, "calendar:now"); err != nil {
		return calToolErrorFromErr(out, err)
	}
	snap, err := tb.service.Now(ctx, NowQuery{
		TZOverride:  args.TZ,
		BotID:       tc.BotID,
		TaskSlug:    tc.TaskSlug,
		UserID:      tc.UserID,
		WindowHours: args.WindowHours,
	})
	if err != nil {
		return calToolErrorFromErr(out, err)
	}
	return calToolJSON(out, snap)
}

func (tb *Toolbox) execList(ctx context.Context, tc ToolContext, call ports.ToolCall, out ports.ToolOutput) ports.ToolOutput {
	var args struct {
		From             *time.Time `json:"from,omitempty"`
		To               *time.Time `json:"to,omitempty"`
		Kind             string     `json:"kind,omitempty"`
		IncludeProjected *bool      `json:"include_projected,omitempty"`
		Limit            int        `json:"limit,omitempty"`
	}
	if err := decodeCalToolArgs(call.Arguments, &args); err != nil {
		return calToolError(out, "invalid_arguments", err.Error())
	}
	if err := tb.authorizeAndAudit(ctx, tc, call, ports.ActionKindRead, "calendar:list"); err != nil {
		return calToolErrorFromErr(out, err)
	}
	inc := true
	if args.IncludeProjected != nil {
		inc = *args.IncludeProjected
	}
	page, err := tb.service.ListEvents(ctx, ListEventsQuery{
		From:             args.From,
		To:               args.To,
		BotID:            tc.BotID,
		Kind:             args.Kind,
		IncludeProjected: inc,
		Limit:            args.Limit,
	})
	if err != nil {
		return calToolErrorFromErr(out, err)
	}
	return calToolJSON(out, page)
}

func (tb *Toolbox) execAdd(ctx context.Context, tc ToolContext, call ports.ToolCall, out ports.ToolOutput) ports.ToolOutput {
	var args struct {
		Kind                string     `json:"kind"`
		Title               string     `json:"title"`
		Notes               *string    `json:"notes,omitempty"`
		StartsAt            time.Time  `json:"starts_at"`
		EndsAt              *time.Time `json:"ends_at,omitempty"`
		AllDay              bool       `json:"all_day,omitempty"`
		Timezone            *string    `json:"timezone,omitempty"`
		RRule               *string    `json:"rrule,omitempty"`
		Wake                bool       `json:"wake,omitempty"`
		RemindBeforeMinutes []int      `json:"remind_before_minutes,omitempty"`
		Attendees           []string   `json:"attendees,omitempty"`
	}
	if err := decodeCalToolArgs(call.Arguments, &args); err != nil {
		return calToolError(out, "invalid_arguments", err.Error())
	}
	target := fmt.Sprintf("calendar:%s:%s", strings.TrimSpace(args.Kind), strings.TrimSpace(tc.BotID))
	if err := tb.authorizeAndAudit(ctx, tc, call, ports.ActionKindChange, target); err != nil {
		return calToolErrorFromErr(out, err)
	}

	var botPtr *string
	if b := strings.TrimSpace(tc.BotID); b != "" {
		botPtr = &b
	}
	var convPtr *string
	if c := strings.TrimSpace(tc.ConversationID); c != "" {
		convPtr = &c
	}
	tz := args.Timezone
	if (tz == nil || strings.TrimSpace(*tz) == "") && strings.TrimSpace(tc.DefaultTimezone) != "" {
		d := strings.TrimSpace(tc.DefaultTimezone)
		tz = &d
	}
	actorID := strings.TrimSpace(tc.BotID)
	if actorID == "" {
		actorID = "bot"
	}

	item, err := tb.service.CreateEvent(ctx, CreateEventInput{
		Kind:                 args.Kind,
		Title:                args.Title,
		Notes:                args.Notes,
		BotID:                botPtr,
		StartsAt:             args.StartsAt,
		EndsAt:               args.EndsAt,
		AllDay:               args.AllDay,
		Timezone:             tz,
		RRule:                args.RRule,
		Wake:                 args.Wake,
		RemindBeforeMinutes:  args.RemindBeforeMinutes,
		Attendees:            args.Attendees,
		Source:               storecal.SourceNative,
		LinkedConversationID: convPtr,
		CreatedByKind:        storecal.ActorBot,
		CreatedByID:          actorID,
	})
	if err != nil {
		return calToolErrorFromErr(out, err)
	}
	return calToolJSON(out, item)
}

func (tb *Toolbox) execUpdate(ctx context.Context, tc ToolContext, call ports.ToolCall, out ports.ToolOutput) ports.ToolOutput {
	var args struct {
		EventID             string     `json:"event_id"`
		ExpectedVersion     *int64     `json:"expected_version,omitempty"`
		Title               *string    `json:"title,omitempty"`
		Notes               *string    `json:"notes,omitempty"`
		StartsAt            *time.Time `json:"starts_at,omitempty"`
		EndsAt              *time.Time `json:"ends_at,omitempty"`
		AllDay              *bool      `json:"all_day,omitempty"`
		Timezone            *string    `json:"timezone,omitempty"`
		RRule               *string    `json:"rrule,omitempty"`
		Wake                *bool      `json:"wake,omitempty"`
		RemindBeforeMinutes *[]int     `json:"remind_before_minutes,omitempty"`
		Attendees           *[]string  `json:"attendees,omitempty"`
		Status              *string    `json:"status,omitempty"`
	}
	if err := decodeCalToolArgs(call.Arguments, &args); err != nil {
		return calToolError(out, "invalid_arguments", err.Error())
	}
	target := "calendar:event:" + strings.TrimSpace(args.EventID)
	if err := tb.authorizeAndAudit(ctx, tc, call, ports.ActionKindChange, target); err != nil {
		return calToolErrorFromErr(out, err)
	}
	item, err := tb.service.UpdateEvent(ctx, UpdateEventInput{
		ID:                  args.EventID,
		ExpectedVersion:     args.ExpectedVersion,
		Title:               args.Title,
		Notes:               args.Notes,
		StartsAt:            args.StartsAt,
		EndsAt:              args.EndsAt,
		AllDay:              args.AllDay,
		Timezone:            args.Timezone,
		RRule:               args.RRule,
		Wake:                args.Wake,
		RemindBeforeMinutes: args.RemindBeforeMinutes,
		Attendees:           args.Attendees,
		Status:              args.Status,
	})
	if err != nil {
		return calToolErrorFromErr(out, err)
	}
	return calToolJSON(out, item)
}

func (tb *Toolbox) execCancel(ctx context.Context, tc ToolContext, call ports.ToolCall, out ports.ToolOutput) ports.ToolOutput {
	var args struct {
		EventID         string `json:"event_id"`
		ExpectedVersion *int64 `json:"expected_version,omitempty"`
		Reason          string `json:"reason,omitempty"`
	}
	if err := decodeCalToolArgs(call.Arguments, &args); err != nil {
		return calToolError(out, "invalid_arguments", err.Error())
	}
	target := "calendar:event:" + strings.TrimSpace(args.EventID)
	if err := tb.authorizeAndAudit(ctx, tc, call, ports.ActionKindDelete, target); err != nil {
		return calToolErrorFromErr(out, err)
	}
	item, err := tb.service.CancelEvent(ctx, CancelEventInput{
		ID:              args.EventID,
		ExpectedVersion: args.ExpectedVersion,
		Reason:          args.Reason,
	})
	if err != nil {
		return calToolErrorFromErr(out, err)
	}
	return calToolJSON(out, item)
}

func (tb *Toolbox) authorizeAndAudit(
	ctx context.Context,
	tc ToolContext,
	call ports.ToolCall,
	kind ports.ActionKind,
	target string,
) error {
	if tb == nil || tb.policy == nil {
		return fmt.Errorf("%w: policy engine unavailable", ErrPolicyDenied)
	}
	if tb.audit == nil {
		return fmt.Errorf("%w: audit recorder unavailable", ErrAuditUnavailable)
	}

	// Never pass raw calendar notes/attendees into policy summaries or audit targets.
	sanitizedCall := ports.ToolCall{
		ID:        call.ID,
		Name:      call.Name,
		Arguments: json.RawMessage(fmt.Sprintf(`{"target":%q}`, target)),
	}

	dec, err := tb.policy.Decide(ctx, ports.PolicyRequest{
		AccountID:      tc.AccountID,
		BotID:          tc.BotID,
		ConversationID: tc.ConversationID,
		RunID:          tc.RunID,
		Origin:         tc.Origin,
		Mode:           tc.Mode,
		Tainted:        tc.Tainted,
		Call:           sanitizedCall,
		Kind:           kind,
		Target:         target,
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPolicyDenied, err)
	}
	outcome := dec.Outcome
	reason := dec.Reason

	// Write audit row BEFORE any side effect (fail-closed per DOMAIN-FLOWS.md F2).
	if _, err := tb.audit.Record(ctx, audit.Entry{
		AccountID: tc.AccountID,
		Actor:     "bot:" + strings.TrimSpace(tc.BotID),
		BotID:     tc.BotID,
		RunID:     tc.RunID,
		Tool:      call.Name,
		Kind:      kind,
		Target:    target,
		Outcome:   string(outcome),
	}); err != nil {
		return fmt.Errorf("%w: %v", ErrAuditUnavailable, err)
	}

	switch outcome {
	case ports.PolicyOutcomeAllow:
		return nil
	case ports.PolicyOutcomeAsk:
		if tb.approvals == nil {
			return fmt.Errorf("%w: approval required (%s)", ErrPolicyDenied, reason)
		}
		ans, err := tb.approvals.Await(ctx, ports.ApprovalRequest{
			AccountID:      tc.AccountID,
			BotID:          tc.BotID,
			ConversationID: tc.ConversationID,
			RunID:          tc.RunID,
			Call:           sanitizedCall,
			Decision: ports.PolicyDecision{
				Outcome: outcome,
				Kind:    kind,
				Reason:  reason,
			},
			Summary: fmt.Sprintf("Allow %s on %s", call.Name, target),
		})
		if err != nil {
			return fmt.Errorf("%w: %v", ErrPolicyDenied, err)
		}
		if !ans.Allowed || ans.Kind == ports.ApprovalDeny {
			return fmt.Errorf("%w: approval denied", ErrPolicyDenied)
		}
		return nil
	default:
		return fmt.Errorf("%w: %s", ErrPolicyDenied, reason)
	}
}

func decodeCalToolArgs(raw json.RawMessage, dst any) error {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func calToolJSON(out ports.ToolOutput, v any) ports.ToolOutput {
	raw, err := json.Marshal(v)
	if err != nil {
		return calToolError(out, "internal_error", err.Error())
	}
	out.Content = string(raw)
	return out
}

func calToolError(out ports.ToolOutput, code, msg string) ports.ToolOutput {
	raw, _ := json.Marshal(map[string]string{
		"error":   code,
		"message": msg,
	})
	out.Content = string(raw)
	out.IsError = true
	return out
}

func calToolErrorFromErr(out ports.ToolOutput, err error) ports.ToolOutput {
	switch {
	case errors.Is(err, ErrAuditUnavailable):
		return calToolError(out, "audit_unavailable", err.Error())
	case errors.Is(err, ErrPolicyDenied):
		return calToolError(out, "policy_denied", err.Error())
	case errors.Is(err, ports.ErrNotFound):
		return calToolError(out, "not_found", err.Error())
	case IsConflictError(err):
		return calToolError(out, "conflict", err.Error())
	case errors.Is(err, ports.ErrInvalidInput):
		return calToolError(out, "validation_failed", err.Error())
	default:
		return calToolError(out, "internal_error", err.Error())
	}
}

package kv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storekv "github.com/hugo-ai/hugo/internal/store/kv"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Built-in KV agent tool names (CAP-MEM-KV-CALENDAR-01, D-082).
const (
	ToolKVGet    = "kv_get"
	ToolKVSet    = "kv_set"
	ToolKVDelete = "kv_delete"
	ToolKVList   = "kv_list"
)

var (
	kvGetSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"key":{"description":"KV key (no '/'; use '.' or ':' for hierarchy).","type":"string"},"namespace":{"default":"bot","enum":["bot","task","account"],"type":"string"},"task_slug":{"description":"Required when namespace is 'task'.","type":"string"}},"required":["key"],"type":"object"}`)

	kvSetSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"expected_version":{"description":"0 = create-only; omitted = last write wins.","minimum":0,"type":"integer"},"key":{"description":"KV key (no '/'; use '.' or ':' for hierarchy).","type":"string"},"namespace":{"default":"bot","enum":["bot","task","account"],"type":"string"},"pinned":{"description":"Render into ctx.kv.pinned (only untainted entries render).","type":"boolean"},"tags":{"items":{"type":"string"},"maxItems":8,"type":"array"},"task_slug":{"description":"Required when namespace is 'task'.","type":"string"},"ttl_seconds":{"maximum":31536000,"minimum":1,"type":"integer"},"value":{"anyOf":[{"type":"string"},{"type":"number"},{"type":"boolean"},{"additionalProperties":true,"type":"object"},{"items":{"type":"string"},"type":"array"}],"description":"Typed JSON value (max 64 KiB encoded; secrets rejected)."},"value_type":{"enum":["string","number","boolean","json","datetime","list"],"type":"string"}},"required":["key","value","value_type"],"type":"object"}`)

	kvDeleteSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"expected_version":{"minimum":1,"type":"integer"},"key":{"type":"string"},"namespace":{"default":"bot","enum":["bot","task","account"],"type":"string"},"task_slug":{"type":"string"}},"required":["key"],"type":"object"}`)

	kvListSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"cursor":{"type":"string"},"limit":{"maximum":200,"minimum":1,"type":"integer"},"namespace":{"default":"bot","enum":["bot","task","account"],"type":"string"},"pinned":{"type":"boolean"},"prefix":{"type":"string"},"task_slug":{"type":"string"}},"type":"object"}`)
)

// AuditRecorder persists fail-closed, hash-chained audit rows before every
// KV tool side effect (satisfied by *audit.Recorder).
type AuditRecorder interface {
	Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error)
}

// ToolContext identifies the active bot run invoking a KV tool.
type ToolContext struct {
	AccountID      string
	BotID          string
	ConversationID string
	RunID          string
	TaskSlug       string
	Origin         string
	Mode           ports.PolicyMode
	Tainted        bool
	Provenance     string // optional override (e.g. "routine" or "a2a")
	// PolicyApproved is true when loop.Runner already ran Policy.Decide,
	// awaited any required human approval, and recorded the audit row.
	PolicyApproved bool
}

// ToolboxConfig configures the policy-gated KV agent tools.
type ToolboxConfig struct {
	Service   *Service
	Policy    ports.Policy
	Approvals ports.Approvals
	Audit     AuditRecorder
}

// Toolbox exposes `kv_get`, `kv_set`, `kv_delete`, and `kv_list` gated by
// policy.Decide with pre-dispatch audit logging (F2).
type Toolbox struct {
	service   *Service
	policy    ports.Policy
	approvals ports.Approvals
	audit     AuditRecorder
}

// NewToolbox constructs a KV Toolbox. Policy and Audit are required so tool
// calls always fail closed per DOMAIN-FLOWS.md F2.
func NewToolbox(cfg ToolboxConfig) (*Toolbox, error) {
	if cfg.Service == nil {
		return nil, fmt.Errorf("%w: kv service is required", ports.ErrInvalidInput)
	}
	if cfg.Policy == nil {
		return nil, fmt.Errorf("%w: kv policy is required", ports.ErrInvalidInput)
	}
	if cfg.Audit == nil {
		return nil, fmt.Errorf("%w: kv audit recorder is required", ports.ErrInvalidInput)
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
			Name:        ToolKVGet,
			Description: "Read one typed entry from the bot, task, or account KV namespace.",
			InputSchema: kvGetSchema,
		},
		{
			Name:        ToolKVSet,
			Description: "Create or update one typed KV entry with optional CAS expected_version, TTL, tags, and pinning. Secrets are rejected.",
			InputSchema: kvSetSchema,
		},
		{
			Name:        ToolKVDelete,
			Description: "Delete one entry from the bot, task, or account KV namespace.",
			InputSchema: kvDeleteSchema,
		},
		{
			Name:        ToolKVList,
			Description: "List KV entries in the bot, task, or account namespace with optional prefix and pinned filters.",
			InputSchema: kvListSchema,
		},
	}
}

// Register registers kv_get, kv_set, kv_delete, and kv_list onto reg, propagating
// PolicyApproved from loop.Runner so human approvals are never prompted twice.
func (tb *Toolbox) Register(reg *loop.ToolRegistry) error {
	if reg == nil || tb == nil {
		return fmt.Errorf("%w: tool registry and kv toolbox are required", ports.ErrInvalidInput)
	}
	for _, spec := range tb.ToolSpecs() {
		spec := spec
		var (
			ann  *ports.ToolAnnotations
			opts = []loop.ToolOption{
				loop.WithDescription(spec.Description),
				loop.WithInputSchema(spec.InputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
			}
		)
		switch spec.Name {
		case ToolKVGet, ToolKVList:
			ann = &ports.ToolAnnotations{ReadOnlyHint: true}
		case ToolKVDelete:
			opts = append(opts, loop.WithActionKind(ports.ActionKindDelete))
		default:
			opts = append(opts, loop.WithActionKind(ports.ActionKindChange))
		}
		if err := reg.Register(spec.Name, func(ctx context.Context, ltc loop.ToolContext) (loop.ToolResult, error) {
			out := tb.Execute(ctx, ToolContext{
				AccountID:      ltc.AccountID,
				BotID:          ltc.BotID,
				ConversationID: ltc.ConversationID,
				RunID:          ltc.RunID,
				Origin:         ltc.Origin,
				Mode:           ltc.Mode,
				Tainted:        ltc.Tainted,
				PolicyApproved: ltc.PolicyApproved,
			}, ltc.Call)
			return loop.ToolResult{
				Content: out.Content,
				IsError: out.IsError,
				Summary: spec.Name,
			}, nil
		}, ann, opts...); err != nil {
			return err
		}
	}
	return nil
}

type kvGetArgs struct {
	Namespace string `json:"namespace,omitempty"`
	TaskSlug  string `json:"task_slug,omitempty"`
	Key       string `json:"key"`
}

type kvSetArgs struct {
	Namespace       string   `json:"namespace,omitempty"`
	TaskSlug        string   `json:"task_slug,omitempty"`
	Key             string   `json:"key"`
	Value           any      `json:"value"`
	ValueType       string   `json:"value_type"`
	ExpectedVersion *int64   `json:"expected_version,omitempty"`
	Pinned          bool     `json:"pinned,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	TTLSeconds      *int     `json:"ttl_seconds,omitempty"`
}

type kvDeleteArgs struct {
	Namespace       string `json:"namespace,omitempty"`
	TaskSlug        string `json:"task_slug,omitempty"`
	Key             string `json:"key"`
	ExpectedVersion *int64 `json:"expected_version,omitempty"`
}

type kvListArgs struct {
	Namespace string `json:"namespace,omitempty"`
	TaskSlug  string `json:"task_slug,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	Pinned    *bool  `json:"pinned,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// Execute dispatches one KV ToolCall through policy.Decide and pre-dispatch
// audit logging.
func (tb *Toolbox) Execute(ctx context.Context, tc ToolContext, call ports.ToolCall) ports.ToolOutput {
	out := ports.ToolOutput{ToolCallID: call.ID, ToolName: call.Name}
	if tb == nil || tb.service == nil {
		return toolError(out, "internal_error", "kv toolbox not initialized")
	}
	if strings.TrimSpace(tc.AccountID) != "" {
		ctx = ports.WithAccount(ctx, strings.TrimSpace(tc.AccountID))
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return toolError(out, "missing_account", err.Error())
	}
	tc.AccountID = accountID

	switch call.Name {
	case ToolKVGet:
		return tb.execGet(ctx, tc, call, out)
	case ToolKVSet:
		return tb.execSet(ctx, tc, call, out)
	case ToolKVDelete:
		return tb.execDelete(ctx, tc, call, out)
	case ToolKVList:
		return tb.execList(ctx, tc, call, out)
	default:
		return toolError(out, "unknown_tool", fmt.Sprintf("unknown kv tool %q", call.Name))
	}
}

func (tb *Toolbox) execGet(ctx context.Context, tc ToolContext, call ports.ToolCall, out ports.ToolOutput) ports.ToolOutput {
	var args kvGetArgs
	if err := decodeToolArgs(call.Arguments, &args); err != nil {
		return toolError(out, "invalid_arguments", err.Error())
	}
	ns, botID, taskSlug := resolveToolScope(args.Namespace, args.TaskSlug, tc)
	target := formatAuditTarget(ns, botID, taskSlug, args.Key)

	if err := tb.authorizeAndAudit(ctx, tc, call, ports.ActionKindRead, target, false); err != nil {
		return toolErrorFromErr(out, err)
	}

	entry, err := tb.service.Get(ctx, storekv.EntryKey{
		Namespace: ns,
		BotID:     botID,
		TaskSlug:  taskSlug,
		Key:       args.Key,
	})
	if err != nil {
		return toolErrorFromErr(out, err)
	}
	return toolJSON(out, entryToolView(entry))
}

func (tb *Toolbox) execSet(ctx context.Context, tc ToolContext, call ports.ToolCall, out ports.ToolOutput) ports.ToolOutput {
	var args kvSetArgs
	if err := decodeToolArgs(call.Arguments, &args); err != nil {
		return toolError(out, "invalid_arguments", err.Error())
	}
	ns, botID, taskSlug := resolveToolScope(args.Namespace, args.TaskSlug, tc)
	target := formatAuditTarget(ns, botID, taskSlug, args.Key)

	// D-082: Tainted write to account namespace requires an explicit policy ask.
	requireAsk := tc.Tainted && ns == storekv.NamespaceAccount
	if err := tb.authorizeAndAudit(ctx, tc, call, ports.ActionKindChange, target, requireAsk); err != nil {
		tb.service.recordOp(ctx, "set", "denied")
		return toolErrorFromErr(out, err)
	}

	prov := strings.TrimSpace(tc.Provenance)
	if prov == "" {
		prov = storekv.ProvenanceBot
	}
	entry, err := tb.service.Set(ctx, SetRequest{
		Namespace:       ns,
		BotID:           botID,
		TaskSlug:        taskSlug,
		Key:             args.Key,
		Value:           args.Value,
		ValueType:       args.ValueType,
		ExpectedVersion: args.ExpectedVersion,
		Pinned:          args.Pinned,
		Provenance:      prov,
		Tainted:         tc.Tainted,
		Tags:            args.Tags,
		TTLSeconds:      args.TTLSeconds,
		ActorKind:       storekv.ActorBot,
		ActorID:         tc.BotID,
	})
	if err != nil {
		return toolErrorFromErr(out, err)
	}
	return toolJSON(out, entryToolView(entry))
}

func (tb *Toolbox) execDelete(ctx context.Context, tc ToolContext, call ports.ToolCall, out ports.ToolOutput) ports.ToolOutput {
	var args kvDeleteArgs
	if err := decodeToolArgs(call.Arguments, &args); err != nil {
		return toolError(out, "invalid_arguments", err.Error())
	}
	ns, botID, taskSlug := resolveToolScope(args.Namespace, args.TaskSlug, tc)
	target := formatAuditTarget(ns, botID, taskSlug, args.Key)

	requireAsk := tc.Tainted && ns == storekv.NamespaceAccount
	if err := tb.authorizeAndAudit(ctx, tc, call, ports.ActionKindDelete, target, requireAsk); err != nil {
		tb.service.recordOp(ctx, "delete", "denied")
		return toolErrorFromErr(out, err)
	}

	deleted, err := tb.service.Delete(ctx, storekv.EntryKey{
		Namespace: ns,
		BotID:     botID,
		TaskSlug:  taskSlug,
		Key:       args.Key,
	}, args.ExpectedVersion)
	if err != nil {
		return toolErrorFromErr(out, err)
	}
	return toolJSON(out, map[string]any{
		"deleted":   true,
		"namespace": deleted.Namespace,
		"key":       deleted.Key,
		"version":   deleted.Version,
	})
}

func (tb *Toolbox) execList(ctx context.Context, tc ToolContext, call ports.ToolCall, out ports.ToolOutput) ports.ToolOutput {
	var args kvListArgs
	if err := decodeToolArgs(call.Arguments, &args); err != nil {
		return toolError(out, "invalid_arguments", err.Error())
	}
	ns, botID, taskSlug := resolveToolScope(args.Namespace, args.TaskSlug, tc)
	target := formatAuditTarget(ns, botID, taskSlug, args.Prefix)

	if err := tb.authorizeAndAudit(ctx, tc, call, ports.ActionKindRead, target, false); err != nil {
		return toolErrorFromErr(out, err)
	}

	page, err := tb.service.List(ctx, storekv.ListFilter{
		Namespace: ns,
		BotID:     botID,
		TaskSlug:  taskSlug,
		Prefix:    args.Prefix,
		Pinned:    args.Pinned,
		Cursor:    args.Cursor,
		Limit:     args.Limit,
	})
	if err != nil {
		return toolErrorFromErr(out, err)
	}
	items := make([]map[string]any, 0, len(page.Items))
	for _, it := range page.Items {
		items = append(items, entryToolView(it))
	}
	return toolJSON(out, map[string]any{
		"items":       items,
		"next_cursor": page.NextCursor,
	})
}

func (tb *Toolbox) authorizeAndAudit(
	ctx context.Context,
	tc ToolContext,
	call ports.ToolCall,
	kind ports.ActionKind,
	target string,
	forceAsk bool,
) error {
	if tc.PolicyApproved && !forceAsk {
		// loop.Runner already evaluated Policy.Decide, awaited any required
		// human approval, and durably recorded the audit row.
		return nil
	}
	if tb == nil || tb.policy == nil {
		return fmt.Errorf("%w: policy engine unavailable", ErrPolicyDenied)
	}
	if tb.audit == nil {
		return fmt.Errorf("%w: audit recorder unavailable", ErrAuditUnavailable)
	}

	// Never pass raw arguments (which carry KV values) into policy summaries or audit targets.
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

	if forceAsk && outcome == ports.PolicyOutcomeAllow {
		outcome = ports.PolicyOutcomeAsk
		reason = "tainted write to account namespace requires human approval"
	}

	// Write audit row BEFORE side-effect dispatch (F2).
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
			return fmt.Errorf("%w: %s", ErrPolicyDenied, reason)
		}
		ans, err := tb.approvals.Await(ctx, ports.ApprovalRequest{
			AccountID:      tc.AccountID,
			BotID:          tc.BotID,
			ConversationID: tc.ConversationID,
			RunID:          tc.RunID,
			Call:           sanitizedCall,
			Decision: ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    kind,
				Reason:  reason,
			},
			Summary: fmt.Sprintf("%s on %s", call.Name, target),
			Metadata: map[string]string{
				"target":  target,
				"tainted": fmt.Sprintf("%t", tc.Tainted),
			},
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

func resolveToolScope(rawNS, rawTask string, tc ToolContext) (ns, botID, taskSlug string) {
	ns = strings.TrimSpace(rawNS)
	if ns == "" {
		ns = storekv.NamespaceBot
	}
	switch ns {
	case storekv.NamespaceAccount:
		return ns, "", ""
	case storekv.NamespaceTask:
		ts := strings.TrimSpace(rawTask)
		if ts == "" {
			ts = strings.TrimSpace(tc.TaskSlug)
		}
		return ns, strings.TrimSpace(tc.BotID), ts
	default:
		return ns, strings.TrimSpace(tc.BotID), ""
	}
}

func formatAuditTarget(ns, botID, taskSlug, key string) string {
	switch ns {
	case storekv.NamespaceAccount:
		return fmt.Sprintf("kv:account/%s", key)
	case storekv.NamespaceTask:
		return fmt.Sprintf("kv:task/%s/%s/%s", botID, taskSlug, key)
	default:
		return fmt.Sprintf("kv:bot/%s/%s", botID, key)
	}
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func entryToolView(e storekv.Entry) map[string]any {
	var val any
	_ = json.Unmarshal(e.Value, &val)
	m := map[string]any{
		"namespace":  e.Namespace,
		"key":        e.Key,
		"value":      val,
		"value_type": e.ValueType,
		"version":    e.Version,
		"pinned":     e.Pinned,
		"provenance": e.Provenance,
		"tainted":    e.Tainted,
		"tags":       e.TagList(),
		"size_bytes": e.SizeBytes,
		"updated_at": e.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
	}
	if e.BotID != "" {
		m["bot_id"] = e.BotID
	}
	if e.TaskSlug != "" {
		m["task_slug"] = e.TaskSlug
	}
	if e.TTLSeconds != nil {
		m["ttl_seconds"] = *e.TTLSeconds
	}
	if e.ExpiresAt != nil {
		m["expires_at"] = e.ExpiresAt.UTC().Format("2006-01-02T15:04:05Z07:00")
	}
	return m
}

func toolJSON(out ports.ToolOutput, payload any) ports.ToolOutput {
	b, _ := json.Marshal(payload)
	out.Content = string(b)
	out.IsError = false
	return out
}

func toolError(out ports.ToolOutput, code, msg string) ports.ToolOutput {
	b, _ := json.Marshal(map[string]any{
		"error":  code,
		"detail": msg,
	})
	out.Content = string(b)
	out.IsError = true
	return out
}

func toolErrorFromErr(out ports.ToolOutput, err error) ports.ToolOutput {
	var fve *FieldValidationError
	if errors.As(err, &fve) {
		code := fve.Code
		if code == "" {
			code = "validation_failed"
		}
		return toolError(out, code, fve.Error())
	}
	var ce *storekv.ConflictError
	if errors.As(err, &ce) {
		b, _ := json.Marshal(map[string]any{
			"error":           "conflict",
			"current_version": ce.CurrentVersion,
			"detail":          ce.Error(),
		})
		out.Content = string(b)
		out.IsError = true
		return out
	}
	switch {
	case errors.Is(err, ErrSecretValueRejected):
		return toolError(out, CodeSecretValueRejected, "value appears to contain a secret")
	case errors.Is(err, ErrPolicyDenied):
		return toolError(out, "policy_denied", err.Error())
	case errors.Is(err, ErrAuditUnavailable):
		return toolError(out, "audit_unavailable", "audit trail unavailable")
	case errors.Is(err, ports.ErrNotFound):
		return toolError(out, "not_found", "key not found")
	default:
		return toolError(out, "kv_error", err.Error())
	}
}

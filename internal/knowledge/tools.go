package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ToolKnowledgeRead is the built-in tool name for reading active layered knowledge entries.
	ToolKnowledgeRead = "knowledge_read"
	// ToolKnowledgeWrite is the built-in tool name for writing layered knowledge entries.
	ToolKnowledgeWrite = "knowledge_write"
	// ToolKnowledgePropose is the built-in tool name for proposing knowledge updates for approval.
	ToolKnowledgePropose = "knowledge_propose"
)

var (
	knowledgeReadInputSchema    = json.RawMessage(`{"additionalProperties":false,"properties":{"key":{"description":"Optional exact knowledge entry key.","type":"string"},"layer":{"description":"Knowledge layer to query (agent_knowledge, task_knowledge, or global_knowledge).","enum":["agent_knowledge","task_knowledge","global_knowledge"],"type":"string"},"limit":{"description":"Maximum number of entries to return.","minimum":1,"type":"integer"},"query":{"description":"Optional search substring matched against title, key, and content.","type":"string"},"scope":{"description":"Optional scope identifier (defaults to bot_id for agent_knowledge and org account for global_knowledge).","type":"string"}},"required":["layer"],"type":"object"}`)
	knowledgeWriteInputSchema   = json.RawMessage(`{"additionalProperties":false,"properties":{"base_rev":{"description":"Optional expected current revision for optimistic concurrency (0 when creating a new entry).","minimum":0,"type":"integer"},"content":{"description":"Markdown or plain-text knowledge content to persist.","type":"string"},"key":{"description":"Stable entry key within (layer, scope).","type":"string"},"layer":{"description":"Target knowledge layer (agent_knowledge, task_knowledge, or global_knowledge).","enum":["agent_knowledge","task_knowledge","global_knowledge"],"type":"string"},"scope":{"description":"Scope identifier (bot_id for agent_knowledge, routine/skill/task key for task_knowledge, or org/account_id for global_knowledge).","type":"string"},"summary":{"description":"Short description of what was learned and why.","type":"string"},"title":{"description":"Optional human-readable title (defaults to key).","type":"string"}},"required":["layer","scope","key","content","summary"],"type":"object"}`)
	knowledgeProposeInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"base_rev":{"description":"Optional expected current revision for optimistic concurrency.","minimum":0,"type":"integer"},"content":{"description":"Proposed knowledge content awaiting approval.","type":"string"},"key":{"description":"Stable entry key within (layer, scope).","type":"string"},"layer":{"description":"Target knowledge layer (typically global_knowledge).","enum":["agent_knowledge","task_knowledge","global_knowledge"],"type":"string"},"rationale":{"description":"Why this learning should be approved and promoted.","type":"string"},"scope":{"description":"Scope identifier (defaults to org/account_id for global_knowledge or bot_id for agent_knowledge).","type":"string"},"title":{"description":"Optional human-readable title (defaults to key).","type":"string"}},"required":["layer","scope","key","content","rationale"],"type":"object"}`)
)

// KnowledgeReadArgs defines the JSON input accepted by `knowledge_read`.
type KnowledgeReadArgs struct {
	Layer string `json:"layer"`
	Scope string `json:"scope,omitempty"`
	Key   string `json:"key,omitempty"`
	Query string `json:"query,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// KnowledgeReadResult defines the JSON output returned by `knowledge_read`.
type KnowledgeReadResult struct {
	Layer   ports.KnowledgeLayer   `json:"layer"`
	ScopeID string                 `json:"scope_id,omitempty"`
	Entries []ports.KnowledgeEntry `json:"entries"`
}

// KnowledgeWriteArgs defines the JSON input accepted by `knowledge_write`.
type KnowledgeWriteArgs struct {
	Layer   string `json:"layer"`
	Scope   string `json:"scope"`
	Key     string `json:"key"`
	Title   string `json:"title,omitempty"`
	Content string `json:"content"`
	Summary string `json:"summary"`
	BaseRev *int64 `json:"base_rev,omitempty"`
}

// KnowledgeProposeArgs defines the JSON input accepted by `knowledge_propose`.
type KnowledgeProposeArgs struct {
	Layer     string `json:"layer"`
	Scope     string `json:"scope"`
	Key       string `json:"key"`
	Title     string `json:"title,omitempty"`
	Content   string `json:"content"`
	Rationale string `json:"rationale"`
	BaseRev   *int64 `json:"base_rev,omitempty"`
}

// KnowledgeMutationResult defines the JSON output returned by `knowledge_write`
// and `knowledge_propose`, carrying the persisted entry and Learning Update card.
type KnowledgeMutationResult struct {
	Entry          ports.KnowledgeEntry  `json:"entry"`
	RevisionID     string                `json:"revision_id"`
	Status         ports.KnowledgeStatus `json:"status"`
	LearningUpdate LearningUpdate        `json:"learning_update"`
	ReportMarkdown string                `json:"report_markdown"`
}

// ConflictPayload is returned inside a tool error when optimistic base_rev
// verification fails.
type ConflictPayload struct {
	Error          string               `json:"error"`
	Layer          ports.KnowledgeLayer `json:"layer"`
	ScopeID        string               `json:"scope_id"`
	Key            string               `json:"key"`
	BaseRev        int64                `json:"base_rev"`
	CurrentRev     int64                `json:"current_rev"`
	CurrentContent string               `json:"current_content"`
}

// ToolsetConfig configures the `knowledge_read`, `knowledge_write`, and
// `knowledge_propose` built-in agent tools.
type ToolsetConfig struct {
	// Service is the backing layered knowledge Service (required).
	Service *Service
	// Policy optionally enforces policy.Decide when tool handlers are invoked
	// directly outside loop.Runner (falls back to Service's configured Policy).
	Policy ports.Policy
	// Approvals optionally awaits human confirmation when Policy returns ask
	// (falls back to Service's configured Approvals).
	Approvals ports.Approvals
	// TaintChecker optionally resolves whether the active run is tainted
	// (falls back to Service's configured TaintChecker).
	TaintChecker engine.TaintChecker
	// AuditWriter optionally records policy decisions before dispatch when Policy
	// does not already wrap an internal audit writer.
	AuditWriter engine.AuditWriter
	// PolicyMode sets the fallback approval mode for direct policy checks (default ask).
	PolicyMode ports.PolicyMode
	// GuestTurn optionally reports whether the current tool call runs on a guest turn.
	GuestTurn func(ctx context.Context, tc loop.ToolContext) bool
	// AudienceID optionally resolves the guest audience identifier when GuestTurn is true.
	AudienceID func(ctx context.Context, tc loop.ToolContext) string
	// DefaultTaskScope optionally supplies a fallback task_knowledge scope when omitted.
	DefaultTaskScope func(ctx context.Context, tc loop.ToolContext) string
	// Telemetry wires optional OTel tracer and structured logger.
	Telemetry *telemetry.Providers
}

// Toolset binds `knowledge_read`, `knowledge_write`, and `knowledge_propose` to
// Service and integrates with loop.ToolRegistry and the policy/taint gate.
type Toolset struct {
	service          *Service
	policy           ports.Policy
	approvals        ports.Approvals
	taintChecker     engine.TaintChecker
	auditWriter      engine.AuditWriter
	policyMode       ports.PolicyMode
	guestTurn        func(ctx context.Context, tc loop.ToolContext) bool
	audienceID       func(ctx context.Context, tc loop.ToolContext) string
	defaultTaskScope func(ctx context.Context, tc loop.ToolContext) string
	tracer           trace.Tracer
	logger           *slog.Logger
}

// NewToolset constructs a validated Toolset from cfg.
func NewToolset(cfg ToolsetConfig) (*Toolset, error) {
	if cfg.Service == nil {
		return nil, fmt.Errorf("%w: knowledge service is required", ports.ErrInvalidInput)
	}
	mode := cfg.PolicyMode
	if mode == "" {
		mode = ports.PolicyModeAsk
	}

	var (
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.knowledge.tools")
		}
		logger = cfg.Telemetry.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.knowledge.tools")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	return &Toolset{
		service:          cfg.Service,
		policy:           cfg.Policy,
		approvals:        cfg.Approvals,
		taintChecker:     cfg.TaintChecker,
		auditWriter:      cfg.AuditWriter,
		policyMode:       mode,
		guestTurn:        cfg.GuestTurn,
		audienceID:       cfg.AudienceID,
		defaultTaskScope: cfg.DefaultTaskScope,
		tracer:           tracer,
		logger:           logger,
	}, nil
}

// Register atomically registers `knowledge_read`, `knowledge_write`, and
// `knowledge_propose` into reg with canonical schemas, annotations, and policy
// action kinds.
func (t *Toolset) Register(reg *loop.ToolRegistry) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}

	type spec struct {
		name        string
		handler     loop.ToolHandler
		annotations *ports.ToolAnnotations
		opts        []loop.ToolOption
	}
	entries := []spec{
		{
			name:    ToolKnowledgeRead,
			handler: t.KnowledgeReadHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Knowledge Read",
				ReadOnlyHint:    true,
				IdempotentHint:  true,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Read active entries from agent_knowledge, task_knowledge, or global_knowledge."),
				loop.WithInputSchema(knowledgeReadInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindRead),
			},
		},
		{
			name:    ToolKnowledgeWrite,
			handler: t.KnowledgeWriteHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Knowledge Write",
				ReadOnlyHint:    false,
				IdempotentHint:  false,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Write a learning to agent_knowledge, task_knowledge, or global_knowledge (global_knowledge defaults to proposed awaiting approval)."),
				loop.WithInputSchema(knowledgeWriteInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindChange),
			},
		},
		{
			name:    ToolKnowledgePropose,
			handler: t.KnowledgeProposeHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Knowledge Propose",
				ReadOnlyHint:    false,
				IdempotentHint:  false,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Propose a knowledge update with rationale for human/admin approval."),
				loop.WithInputSchema(knowledgeProposeInputSchema),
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

// KnowledgeReadHandler implements loop.ToolHandler for `knowledge_read`.
func (t *Toolset) KnowledgeReadHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args KnowledgeReadArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: fmt.Sprintf("invalid knowledge_read arguments: %v", err),
			IsError: true,
			Summary: "knowledge_read invalid arguments",
		}, err
	}

	res, err := t.KnowledgeRead(ctx, tc, args)
	if err != nil {
		return loop.ToolResult{
			Content: t.service.Scrub(err.Error()),
			IsError: true,
			Summary: knowledgeErrSummary(ToolKnowledgeRead, err),
		}, err
	}

	payload, marshalErr := json.Marshal(res)
	if marshalErr != nil {
		return loop.ToolResult{
			Content: "failed to encode knowledge_read result",
			IsError: true,
			Summary: "knowledge_read encode error",
		}, marshalErr
	}

	return loop.ToolResult{
		Content:   string(payload),
		IsError:   false,
		ResultRef: fmt.Sprintf("%s/%s", res.Layer, res.ScopeID),
		Summary:   fmt.Sprintf("read %d active %s entries", len(res.Entries), res.Layer),
	}, nil
}

// KnowledgeRead executes `knowledge_read` for tc, returning strictly active
// entries scoped to tc's tenant, bot layer, and guest audience.
func (t *Toolset) KnowledgeRead(ctx context.Context, tc loop.ToolContext, args KnowledgeReadArgs) (KnowledgeReadResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.knowledge.read",
		trace.WithAttributes(attribute.String("tool", ToolKnowledgeRead)),
	)
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return KnowledgeReadResult{}, err
	}
	ctx, acct, err := t.resolveAccount(ctx, tc)
	if err != nil {
		return KnowledgeReadResult{}, err
	}

	layer := ports.KnowledgeLayer(strings.TrimSpace(args.Layer))
	if !layer.Valid() {
		return KnowledgeReadResult{}, fmt.Errorf("%w: invalid layer %q", ErrInvalidInput, args.Layer)
	}

	scopeID, err := t.resolveBotScope(ctx, acct, tc, layer, args.Scope, true)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "scope_violation")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "read_scope_violation")
		return KnowledgeReadResult{}, err
	}

	guest, audience := t.resolveGuestContext(ctx, tc)
	entries, err := t.service.ReadActive(ctx, ReadActiveRequest{
		Layer:      layer,
		ScopeID:    scopeID,
		Key:        args.Key,
		Query:      args.Query,
		Limit:      args.Limit,
		GuestTurn:  guest,
		AudienceID: audience,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "read_error")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "read_error")
		return KnowledgeReadResult{}, err
	}
	if entries == nil {
		entries = []ports.KnowledgeEntry{}
	}

	span.SetStatus(codes.Ok, "ok")
	t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "read_ok")
	return KnowledgeReadResult{
		Layer:   layer,
		ScopeID: scopeID,
		Entries: entries,
	}, nil
}

// KnowledgeWriteHandler implements loop.ToolHandler for `knowledge_write`.
func (t *Toolset) KnowledgeWriteHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args KnowledgeWriteArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: fmt.Sprintf("invalid knowledge_write arguments: %v", err),
			IsError: true,
			Summary: "knowledge_write invalid arguments",
		}, err
	}

	res, err := t.KnowledgeWrite(ctx, tc, args)
	if err != nil {
		return t.mutationErrorResult(ToolKnowledgeWrite, err), err
	}
	return t.mutationSuccessResult(ToolKnowledgeWrite, res)
}

// KnowledgeWrite executes `knowledge_write` routed through policy.Decide
// (audit-first; tainted runs escalate to ask and refuse silent persistence;
// global_knowledge defaults to proposed awaiting approval).
func (t *Toolset) KnowledgeWrite(ctx context.Context, tc loop.ToolContext, args KnowledgeWriteArgs) (KnowledgeMutationResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.knowledge.write",
		trace.WithAttributes(attribute.String("tool", ToolKnowledgeWrite)),
	)
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return KnowledgeMutationResult{}, err
	}
	ctx, acct, err := t.resolveAccount(ctx, tc)
	if err != nil {
		return KnowledgeMutationResult{}, err
	}
	if tc.Decision.Outcome == ports.PolicyOutcomeDeny {
		err := fmt.Errorf("%w: %s", ErrPolicyDenied, tc.Decision.Reason)
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_denied")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "write_policy_denied")
		return KnowledgeMutationResult{}, err
	}

	layer := ports.KnowledgeLayer(strings.TrimSpace(args.Layer))
	if !layer.Valid() {
		return KnowledgeMutationResult{}, fmt.Errorf("%w: invalid layer %q", ErrInvalidInput, args.Layer)
	}
	scopeID, err := t.resolveBotScope(ctx, acct, tc, layer, args.Scope, false)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "scope_violation")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "write_scope_violation")
		return KnowledgeMutationResult{}, err
	}
	key, err := validateKey(args.Key)
	if err != nil {
		return KnowledgeMutationResult{}, err
	}
	if strings.TrimSpace(args.Summary) == "" {
		return KnowledgeMutationResult{}, fmt.Errorf("%w: summary is required", ErrInvalidInput)
	}

	guest, audience := t.resolveGuestContext(ctx, tc)
	if err := enforceGuestWrite(layer, key, Actor{Kind: ActorBot, ID: tc.BotID, GuestTurn: guest, AudienceID: audience}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "guest_read_only")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "write_guest_denied")
		return KnowledgeMutationResult{}, err
	}

	tainted := t.isRunTainted(ctx, tc.RunID)
	policyApproved, err := t.evaluateWritePolicy(ctx, acct, tc, layer, scopeID, key, ToolKnowledgeWrite, tainted)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_denied")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "write_policy_denied")
		return KnowledgeMutationResult{}, err
	}

	baseRev, entryID, err := t.resolveBaseRev(ctx, layer, scopeID, key, args.BaseRev)
	if err != nil {
		return KnowledgeMutationResult{}, err
	}

	actor := Actor{
		Kind:           ActorBot,
		ID:             tc.BotID,
		RunID:          tc.RunID,
		ConversationID: tc.ConversationID,
		Origin:         tc.Origin,
		PolicyMode:     t.policyMode,
		Tainted:        tainted,
		GuestTurn:      guest,
		AudienceID:     audience,
		PolicyApproved: policyApproved,
	}

	writeRes, err := t.service.Write(ctx, WriteRequest{
		EntryID: entryID,
		Layer:   layer,
		ScopeID: scopeID,
		Key:     key,
		Title:   args.Title,
		Content: args.Content,
		Summary: args.Summary,
		BaseRev: baseRev,
		Actor:   actor,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "write_error")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "write_error")
		return KnowledgeMutationResult{}, err
	}

	md, err := FormatCardMarkdown(ctx, writeRes.LearningUpdate)
	if err != nil {
		return KnowledgeMutationResult{}, err
	}

	span.SetStatus(codes.Ok, "ok")
	t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "write_"+string(writeRes.Entry.Status))
	return KnowledgeMutationResult{
		Entry:          writeRes.Entry,
		RevisionID:     writeRes.RevisionID,
		Status:         writeRes.Entry.Status,
		LearningUpdate: writeRes.LearningUpdate,
		ReportMarkdown: md,
	}, nil
}

// KnowledgeProposeHandler implements loop.ToolHandler for `knowledge_propose`.
func (t *Toolset) KnowledgeProposeHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args KnowledgeProposeArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: fmt.Sprintf("invalid knowledge_propose arguments: %v", err),
			IsError: true,
			Summary: "knowledge_propose invalid arguments",
		}, err
	}

	res, err := t.KnowledgePropose(ctx, tc, args)
	if err != nil {
		return t.mutationErrorResult(ToolKnowledgePropose, err), err
	}
	return t.mutationSuccessResult(ToolKnowledgePropose, res)
}

// KnowledgePropose executes `knowledge_propose`, always persisting in `proposed`
// status awaiting human/admin approval while enforcing policy, taint, scope,
// and guest-turn rules.
func (t *Toolset) KnowledgePropose(ctx context.Context, tc loop.ToolContext, args KnowledgeProposeArgs) (KnowledgeMutationResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.knowledge.propose",
		trace.WithAttributes(attribute.String("tool", ToolKnowledgePropose)),
	)
	defer span.End()

	if err := checkCtx(ctx); err != nil {
		return KnowledgeMutationResult{}, err
	}
	ctx, acct, err := t.resolveAccount(ctx, tc)
	if err != nil {
		return KnowledgeMutationResult{}, err
	}
	if tc.Decision.Outcome == ports.PolicyOutcomeDeny {
		err := fmt.Errorf("%w: %s", ErrPolicyDenied, tc.Decision.Reason)
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_denied")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "propose_policy_denied")
		return KnowledgeMutationResult{}, err
	}

	layer := ports.KnowledgeLayer(strings.TrimSpace(args.Layer))
	if !layer.Valid() {
		return KnowledgeMutationResult{}, fmt.Errorf("%w: invalid layer %q", ErrInvalidInput, args.Layer)
	}
	scopeID, err := t.resolveBotScope(ctx, acct, tc, layer, args.Scope, false)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "scope_violation")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "propose_scope_violation")
		return KnowledgeMutationResult{}, err
	}
	key, err := validateKey(args.Key)
	if err != nil {
		return KnowledgeMutationResult{}, err
	}
	if strings.TrimSpace(args.Rationale) == "" {
		return KnowledgeMutationResult{}, fmt.Errorf("%w: rationale is required", ErrInvalidInput)
	}

	guest, audience := t.resolveGuestContext(ctx, tc)
	if err := enforceGuestWrite(layer, key, Actor{Kind: ActorBot, ID: tc.BotID, GuestTurn: guest, AudienceID: audience}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "guest_read_only")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "propose_guest_denied")
		return KnowledgeMutationResult{}, err
	}

	tainted := t.isRunTainted(ctx, tc.RunID)
	policyApproved, err := t.evaluateWritePolicy(ctx, acct, tc, layer, scopeID, key, ToolKnowledgePropose, tainted)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_denied")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "propose_policy_denied")
		return KnowledgeMutationResult{}, err
	}

	baseRev, entryID, err := t.resolveBaseRev(ctx, layer, scopeID, key, args.BaseRev)
	if err != nil {
		return KnowledgeMutationResult{}, err
	}

	actor := Actor{
		Kind:           ActorBot,
		ID:             tc.BotID,
		RunID:          tc.RunID,
		ConversationID: tc.ConversationID,
		Origin:         tc.Origin,
		PolicyMode:     t.policyMode,
		Tainted:        tainted,
		GuestTurn:      guest,
		AudienceID:     audience,
		PolicyApproved: policyApproved,
	}

	writeRes, err := t.service.Propose(ctx, ProposeRequest{
		EntryID:   entryID,
		Layer:     layer,
		ScopeID:   scopeID,
		Key:       key,
		Title:     args.Title,
		Content:   args.Content,
		Rationale: args.Rationale,
		BaseRev:   baseRev,
		Actor:     actor,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "propose_error")
		t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "propose_error")
		return KnowledgeMutationResult{}, err
	}

	md, err := FormatCardMarkdown(ctx, writeRes.LearningUpdate)
	if err != nil {
		return KnowledgeMutationResult{}, err
	}

	span.SetStatus(codes.Ok, "ok")
	t.logToolOutcome(ctx, acct, tc.BotID, tc.RunID, "propose_ok")
	return KnowledgeMutationResult{
		Entry:          writeRes.Entry,
		RevisionID:     writeRes.RevisionID,
		Status:         writeRes.Entry.Status,
		LearningUpdate: writeRes.LearningUpdate,
		ReportMarkdown: md,
	}, nil
}

// --- Toolset internal helpers ---

func (t *Toolset) resolveAccount(ctx context.Context, tc loop.ToolContext) (context.Context, string, error) {
	if strings.TrimSpace(tc.AccountID) != "" {
		ctx = ports.WithAccount(ctx, tc.AccountID)
	}
	return t.service.resolveAccount(ctx)
}

func (t *Toolset) resolveBotScope(
	ctx context.Context,
	acct string,
	tc loop.ToolContext,
	layer ports.KnowledgeLayer,
	rawScope string,
	allowEmptyTask bool,
) (string, error) {
	trimmed := strings.TrimSpace(rawScope)
	botID := strings.TrimSpace(tc.BotID)

	switch layer {
	case ports.KnowledgeLayerAgent:
		if botID == "" {
			return "", fmt.Errorf("%w: bot_id is required for agent_knowledge", ErrScopeViolation)
		}
		if trimmed == "" || trimmed == botID {
			return normalizeScope(acct, layer, botID)
		}
		return "", fmt.Errorf("%w: bot %q cannot access agent_knowledge for scope %q", ErrScopeViolation, botID, trimmed)

	case ports.KnowledgeLayerGlobal:
		return normalizeScope(acct, layer, trimmed)

	case ports.KnowledgeLayerTask:
		if trimmed == "" && t.defaultTaskScope != nil {
			trimmed = strings.TrimSpace(t.defaultTaskScope(ctx, tc))
		}
		if trimmed == "" {
			if allowEmptyTask {
				return "", nil
			}
			return "", fmt.Errorf("%w: scope is required for task_knowledge writes", ErrScopeViolation)
		}
		return normalizeScope(acct, layer, trimmed)

	default:
		return "", fmt.Errorf("%w: unsupported layer %q", ErrInvalidInput, layer)
	}
}

func (t *Toolset) resolveGuestContext(ctx context.Context, tc loop.ToolContext) (bool, string) {
	guest := false
	if t.guestTurn != nil {
		guest = t.guestTurn(ctx, tc)
	}
	audience := ""
	if guest && t.audienceID != nil {
		audience = strings.TrimSpace(t.audienceID(ctx, tc))
	}
	return guest, audience
}

func (t *Toolset) resolveBaseRev(
	ctx context.Context,
	layer ports.KnowledgeLayer,
	scopeID, key string,
	explicitBaseRev *int64,
) (int64, string, error) {
	if explicitBaseRev != nil {
		if *explicitBaseRev < 0 {
			return 0, "", fmt.Errorf("%w: base_rev must be non-negative", ErrInvalidInput)
		}
		if *explicitBaseRev == 0 {
			return 0, "", nil
		}
		existing, err := t.service.repo.GetByKey(ctx, layer, scopeID, key)
		if errors.Is(err, ports.ErrNotFound) {
			return *explicitBaseRev, "", nil
		}
		if err != nil {
			return 0, "", err
		}
		return *explicitBaseRev, existing.ID, nil
	}

	existing, err := t.service.repo.GetByKey(ctx, layer, scopeID, key)
	if errors.Is(err, ports.ErrNotFound) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	return existing.Rev, existing.ID, nil
}

func (t *Toolset) isRunTainted(ctx context.Context, runID string) bool {
	checker := t.taintChecker
	if checker == nil {
		checker = t.service.taintChecker
	}
	if checker == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	tainted, err := checker.Tainted(ctx, runID)
	if err != nil {
		// Fail closed on taint lookup errors.
		return true
	}
	return tainted
}

func (t *Toolset) evaluateWritePolicy(
	ctx context.Context,
	acct string,
	tc loop.ToolContext,
	layer ports.KnowledgeLayer,
	scopeID, key, toolName string,
	tainted bool,
) (bool, error) {
	switch {
	case tainted:
		if tc.Decision.Outcome == ports.PolicyOutcomeAsk {
			// loop.Runner dispatches a tool handler after PolicyOutcomeAsk only once
			// human approval via Approvals.Await succeeded.
			return true, nil
		}
		if err := t.gatePolicy(ctx, acct, tc, layer, scopeID, key, toolName, true); err != nil {
			return false, err
		}
		return true, nil

	case tc.Decision.Outcome == ports.PolicyOutcomeUnset && t.effectivePolicy() != nil:
		if err := t.gatePolicy(ctx, acct, tc, layer, scopeID, key, toolName, false); err != nil {
			return false, err
		}
		return true, nil

	default:
		return true, nil
	}
}

func (t *Toolset) effectivePolicy() ports.Policy {
	if t.policy != nil {
		return t.policy
	}
	return t.service.policy
}

func (t *Toolset) effectiveApprovals() ports.Approvals {
	if t.approvals != nil {
		return t.approvals
	}
	return t.service.approvals
}

func (t *Toolset) effectiveAuditWriter() engine.AuditWriter {
	if t.auditWriter != nil {
		return t.auditWriter
	}
	return t.service.auditWriter
}

func (t *Toolset) gatePolicy(
	ctx context.Context,
	acct string,
	tc loop.ToolContext,
	layer ports.KnowledgeLayer,
	scopeID, key, toolName string,
	tainted bool,
) error {
	target := fmt.Sprintf("%s/%s/%s", layer, scopeID, key)
	pol := t.effectivePolicy()
	if pol == nil {
		if tainted {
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
		return nil
	}

	call := tc.Call
	if strings.TrimSpace(call.Name) == "" {
		call.Name = toolName
	}
	if strings.TrimSpace(call.ID) == "" {
		call.ID = "kn_call_" + newULID(t.service.clock)
	}
	// Pass non-secret structural metadata to policy.Decide so raw content never
	// leaks into policy/audit records.
	structArgs, _ := json.Marshal(map[string]any{
		"layer": string(layer),
		"scope": scopeID,
		"key":   key,
	})
	call.Arguments = structArgs

	origin := strings.TrimSpace(tc.Origin)
	if origin == "" {
		origin = "user"
	}

	req := ports.PolicyRequest{
		AccountID:      acct,
		BotID:          tc.BotID,
		ConversationID: tc.ConversationID,
		RunID:          tc.RunID,
		Origin:         origin,
		Mode:           t.policyMode,
		Tainted:        tainted,
		Target:         target,
		Kind:           ports.ActionKindChange,
		Call:           call,
	}

	dec, err := pol.Decide(ctx, req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPolicyDenied, err)
	}
	// Tainted knowledge writes/proposals must NEVER silently auto-allow.
	if tainted && dec.Outcome == ports.PolicyOutcomeAllow {
		dec = ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindChange,
			Step:    "taint",
			Reason:  "untrusted_context_escalation",
		}
	}
	if aw := t.effectiveAuditWriter(); aw != nil {
		if auditErr := aw.RecordDecision(ctx, req, dec); auditErr != nil {
			return fmt.Errorf("%w: audit write failed: %v", ErrPolicyDenied, auditErr)
		}
	}

	switch dec.Outcome {
	case ports.PolicyOutcomeAllow:
		return nil
	case ports.PolicyOutcomeDeny:
		return fmt.Errorf("%w: %s", ErrPolicyDenied, dec.Reason)
	case ports.PolicyOutcomeAsk:
		appr := t.effectiveApprovals()
		if appr == nil {
			return &ApprovalRequiredError{
				Tool:     toolName,
				Target:   target,
				Decision: dec,
			}
		}
		ans, awaitErr := appr.Await(ctx, ports.ApprovalRequest{
			ID:             "appr_" + call.ID,
			AccountID:      acct,
			BotID:          tc.BotID,
			ConversationID: tc.ConversationID,
			RunID:          tc.RunID,
			Call:           call,
			Decision:       dec,
			Summary:        fmt.Sprintf("Approve %s on %s", toolName, target),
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

func (t *Toolset) mutationSuccessResult(toolName string, res KnowledgeMutationResult) (loop.ToolResult, error) {
	payload, err := json.Marshal(res)
	if err != nil {
		return loop.ToolResult{
			Content: fmt.Sprintf("failed to encode %s result", toolName),
			IsError: true,
			Summary: toolName + " encode error",
		}, err
	}
	return loop.ToolResult{
		Content:   string(payload),
		IsError:   false,
		ResultRef: fmt.Sprintf("%s/%s/%s@rev%d", res.Entry.Layer, res.Entry.ScopeID, res.Entry.Key, res.Entry.Rev),
		Summary:   fmt.Sprintf("%s %s/%s (status=%s, rev=%d)", toolName, res.Entry.Layer, res.Entry.Key, res.Status, res.Entry.Rev),
		Metadata: map[string]string{
			"learning_update_entry_id":    res.Entry.ID,
			"learning_update_revision_id": res.RevisionID,
			"learning_update_layer":       string(res.Entry.Layer),
			"learning_update_status":      string(res.Status),
		},
	}, nil
}

func (t *Toolset) mutationErrorResult(toolName string, err error) loop.ToolResult {
	var ce *ConflictError
	if errors.As(err, &ce) {
		payload, _ := json.Marshal(ConflictPayload{
			Error:          "conflict",
			Layer:          ce.Layer,
			ScopeID:        ce.ScopeID,
			Key:            ce.Key,
			BaseRev:        ce.BaseRev,
			CurrentRev:     ce.CurrentRev,
			CurrentContent: ce.CurrentContent,
		})
		return loop.ToolResult{
			Content: string(payload),
			IsError: true,
			Summary: fmt.Sprintf("%s conflict on %s/%s (current rev %d)", toolName, ce.Layer, ce.Key, ce.CurrentRev),
		}
	}
	return loop.ToolResult{
		Content: t.service.Scrub(err.Error()),
		IsError: true,
		Summary: knowledgeErrSummary(toolName, err),
	}
}

func (t *Toolset) logToolOutcome(ctx context.Context, accountID, botID, runID, outcome string) {
	if t.logger == nil {
		return
	}
	t.logger.InfoContext(ctx, EventCapKnowledgeCore,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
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

func knowledgeErrSummary(tool string, err error) string {
	switch {
	case errors.Is(err, ErrConflict):
		return tool + " conflict"
	case errors.Is(err, ErrScopeViolation):
		return tool + " scope violation"
	case errors.Is(err, ErrReadOnlyGuestTurn):
		return tool + " guest read-only"
	case errors.Is(err, ErrTaintedRequiresPolicy):
		return tool + " tainted approval required"
	case errors.Is(err, ErrPolicyDenied):
		return tool + " denied by policy"
	case errors.Is(err, ErrNotFound):
		return tool + " not found"
	case errors.Is(err, ErrInvalidInput):
		return tool + " invalid input"
	default:
		return tool + " failed"
	}
}

func boolPtr(v bool) *bool { return &v }

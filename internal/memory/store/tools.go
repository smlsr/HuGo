package store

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
	// ToolMemoryRead is the registered built-in tool name for reading bot or shared memory files.
	ToolMemoryRead = "memory_read"
	// ToolMemoryWrite is the registered built-in tool name for versioned writes to bot or shared memory files.
	ToolMemoryWrite = "memory_write"
)

var (
	memoryReadInputSchema  = json.RawMessage(`{"additionalProperties":false,"properties":{"path":{"description":"Memory Markdown path (for example MEMORY.md, SOUL.md, memory/<topic>.md, memory/archive.md, memory/log/YYYY-MM-DD.md, or shared/MEMORY.md).","type":"string"}},"required":["path"],"type":"object"}`)
	memoryWriteInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"base_rev":{"description":"Expected current file revision (0 when creating a new file).","minimum":0,"type":"integer"},"content":{"description":"Markdown content to persist.","type":"string"},"path":{"description":"Memory Markdown path to write.","type":"string"}},"required":["path","content","base_rev"],"type":"object"}`)
)

// MemoryReadArgs defines the JSON input accepted by `memory_read`.
type MemoryReadArgs struct {
	Path string `json:"path"`
}

// MemoryReadResult defines the JSON output returned by `memory_read`.
type MemoryReadResult struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Rev     int64  `json:"rev"`
	Shared  bool   `json:"shared,omitempty"`
}

// MemoryWriteArgs defines the JSON input accepted by `memory_write`.
type MemoryWriteArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	BaseRev int64  `json:"base_rev"`
}

// MemoryWriteResult defines the JSON output returned by `memory_write`.
type MemoryWriteResult struct {
	Path   string `json:"path"`
	Rev    int64  `json:"rev"`
	Shared bool   `json:"shared,omitempty"`
}

// ConflictPayload is returned inside a tool error when memory_write detects a base_rev conflict.
type ConflictPayload struct {
	Error          string `json:"error"`
	Path           string `json:"path"`
	BaseRev        int64  `json:"base_rev"`
	CurrentRev     int64  `json:"current_rev"`
	CurrentContent string `json:"current_content"`
}

// ToolsetConfig configures the `memory_read` and `memory_write` built-in tools.
type ToolsetConfig struct {
	// Store is the backing FileStore (required).
	Store *FileStore
	// Policy optionally enforces policy evaluation when tool handlers are invoked
	// directly outside loop.Runner or on tainted writes.
	Policy ports.Policy
	// Approvals optionally awaits human confirmation when Policy returns ask.
	Approvals ports.Approvals
	// TaintChecker optionally resolves whether the active run is tainted.
	TaintChecker engine.TaintChecker
	// PolicyMode sets the fallback mode when Toolset invokes Policy directly (default ask).
	PolicyMode ports.PolicyMode
	// GuestTurn optionally reports whether a tool call executes on a guest turn.
	GuestTurn func(ctx context.Context, tc loop.ToolContext) bool
	// Telemetry wires optional OTel tracing and structured logging.
	Telemetry *telemetry.Providers
}

// Toolset binds `memory_read` and `memory_write` to a FileStore and integrates
// with loop.ToolRegistry, loop.Run, and the policy/taint gate.
type Toolset struct {
	store        *FileStore
	policy       ports.Policy
	approvals    ports.Approvals
	taintChecker engine.TaintChecker
	policyMode   ports.PolicyMode
	guestTurn    func(ctx context.Context, tc loop.ToolContext) bool
	tracer       trace.Tracer
	logger       *slog.Logger
}

// NewToolset constructs a validated Toolset from cfg.
func NewToolset(cfg ToolsetConfig) (*Toolset, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: memory store is required", ports.ErrInvalidInput)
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
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.memory.tools")
		}
		logger = cfg.Telemetry.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.memory.tools")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	return &Toolset{
		store:        cfg.Store,
		policy:       cfg.Policy,
		approvals:    cfg.Approvals,
		taintChecker: cfg.TaintChecker,
		policyMode:   mode,
		guestTurn:    cfg.GuestTurn,
		tracer:       tracer,
		logger:       logger,
	}, nil
}

// Register adds `memory_read` and `memory_write` to reg with canonical schemas,
// annotations, and policy action kinds.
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
			name:    ToolMemoryRead,
			handler: t.MemoryReadHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Memory Read",
				ReadOnlyHint:    true,
				IdempotentHint:  true,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Read a bot or shared memory Markdown file and return its current content and revision."),
				loop.WithInputSchema(memoryReadInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindRead),
			},
		},
		{
			name:    ToolMemoryWrite,
			handler: t.MemoryWriteHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Memory Write",
				ReadOnlyHint:    false,
				IdempotentHint:  false,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Write a bot or shared memory Markdown file using optimistic base_rev concurrency."),
				loop.WithInputSchema(memoryWriteInputSchema),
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

// RegisterForBot registers `memory_read` and `memory_write` in reg only when the
// bot's memory switch is enabled. When disabled, any existing memory tools are
// unregistered from reg so they remain hidden during runs (AC-2).
func (t *Toolset) RegisterForBot(ctx context.Context, reg *loop.ToolRegistry, botID string) (bool, error) {
	if reg == nil {
		return false, fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	enabled, err := t.store.IsMemoryEnabled(ctx, botID)
	if err != nil {
		return false, err
	}
	if !enabled {
		reg.Unregister(ToolMemoryRead)
		reg.Unregister(ToolMemoryWrite)
		return false, nil
	}
	if _, ok := reg.Lookup(ToolMemoryRead); !ok {
		if err := reg.Register(ToolMemoryRead, t.MemoryReadHandler, &ports.ToolAnnotations{
			Title:           "Memory Read",
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(false),
		},
			loop.WithDescription("Read a bot or shared memory Markdown file and return its current content and revision."),
			loop.WithInputSchema(memoryReadInputSchema),
			loop.WithClass(loop.ToolClassBuiltin),
			loop.WithActionKind(ports.ActionKindRead),
		); err != nil {
			return false, err
		}
	}
	if _, ok := reg.Lookup(ToolMemoryWrite); !ok {
		if err := reg.Register(ToolMemoryWrite, t.MemoryWriteHandler, &ports.ToolAnnotations{
			Title:           "Memory Write",
			ReadOnlyHint:    false,
			IdempotentHint:  false,
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(false),
		},
			loop.WithDescription("Write a bot or shared memory Markdown file using optimistic base_rev concurrency."),
			loop.WithInputSchema(memoryWriteInputSchema),
			loop.WithClass(loop.ToolClassBuiltin),
			loop.WithActionKind(ports.ActionKindChange),
		); err != nil {
			return false, err
		}
	}
	return true, nil
}

// ApplyToRun hydrates run's SOUL.md, MEMORY.md, shared MEMORY.md, MemoryOn flag,
// and tool registry exposure before Runner.Execute starts (AC-2).
func (t *Toolset) ApplyToRun(ctx context.Context, reg *loop.ToolRegistry, run *loop.Run) error {
	if run == nil {
		return fmt.Errorf("%w: run is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(run.AccountID) != "" {
		ctx = ports.WithAccount(ctx, run.AccountID)
	}
	rm, err := t.store.LoadForRun(ctx, run.BotID)
	if err != nil {
		return err
	}

	if strings.TrimSpace(run.Soul) == "" && rm.Soul != "" {
		run.Soul = rm.Soul
	}
	run.MemoryOn = rm.MemoryOn
	run.MemoryLimitBytes = rm.MemoryLimitBytes
	if rm.MemoryOn {
		run.Memory = rm.Memory
		run.SharedMemory = rm.SharedMemory
	} else {
		run.Memory = ""
		run.SharedMemory = ""
	}
	if reg != nil {
		if _, err := t.RegisterForBot(ctx, reg, run.BotID); err != nil {
			return err
		}
	}
	return nil
}

// MemoryReadHandler implements loop.ToolHandler for `memory_read`.
func (t *Toolset) MemoryReadHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args MemoryReadArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: fmt.Sprintf("invalid memory_read arguments: %v", err),
			IsError: true,
			Summary: "memory_read invalid arguments",
		}, err
	}

	res, err := t.MemoryRead(ctx, tc, args)
	if err != nil {
		return loop.ToolResult{
			Content: t.store.scrub(err.Error()),
			IsError: true,
			Summary: memoryErrSummary(ToolMemoryRead, err),
		}, err
	}

	payload, marshalErr := json.Marshal(res)
	if marshalErr != nil {
		return loop.ToolResult{
			Content: "failed to encode memory_read result",
			IsError: true,
			Summary: "memory_read encode error",
		}, marshalErr
	}

	return loop.ToolResult{
		Content:   string(payload),
		IsError:   false,
		ResultRef: res.Path,
		Summary:   fmt.Sprintf("read %s (rev %d)", res.Path, res.Rev),
	}, nil
}

// MemoryRead executes `memory_read` for tc, refusing when the bot's memory switch is off.
func (t *Toolset) MemoryRead(ctx context.Context, tc loop.ToolContext, args MemoryReadArgs) (MemoryReadResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.memory.read",
		trace.WithAttributes(attribute.String("tool", ToolMemoryRead)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return MemoryReadResult{}, err
	}
	if strings.TrimSpace(tc.AccountID) != "" {
		ctx = ports.WithAccount(ctx, tc.AccountID)
	}
	if strings.TrimSpace(args.Path) == "" {
		return MemoryReadResult{}, ErrInvalidPath
	}

	enabled, err := t.store.IsMemoryEnabled(ctx, tc.BotID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "switch_error")
		return MemoryReadResult{}, err
	}
	if !enabled {
		span.RecordError(ErrMemoryDisabled)
		span.SetStatus(codes.Error, "memory_disabled")
		t.logToolOutcome(ctx, tc, ToolMemoryRead, "memory_disabled", args.Path, 0)
		return MemoryReadResult{}, ErrMemoryDisabled
	}

	f, err := t.store.ReadFile(ctx, tc.BotID, args.Path)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "read_error")
		t.logToolOutcome(ctx, tc, ToolMemoryRead, "error", args.Path, 0)
		return MemoryReadResult{}, err
	}

	span.SetStatus(codes.Ok, "ok")
	t.logToolOutcome(ctx, tc, ToolMemoryRead, "ok", f.Path, f.Rev)
	return MemoryReadResult{
		Path:    f.Path,
		Content: f.Content,
		Rev:     f.Rev,
		Shared:  f.Shared,
	}, nil
}

// MemoryWriteHandler implements loop.ToolHandler for `memory_write`.
func (t *Toolset) MemoryWriteHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args MemoryWriteArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: fmt.Sprintf("invalid memory_write arguments: %v", err),
			IsError: true,
			Summary: "memory_write invalid arguments",
		}, err
	}

	res, err := t.MemoryWrite(ctx, tc, args)
	if err != nil {
		var ce *ConflictError
		if errors.As(err, &ce) {
			payload, _ := json.Marshal(ConflictPayload{
				Error:          "conflict",
				Path:           ce.Path,
				BaseRev:        ce.BaseRev,
				CurrentRev:     ce.CurrentRev,
				CurrentContent: ce.CurrentContent,
			})
			return loop.ToolResult{
				Content: string(payload),
				IsError: true,
				Summary: fmt.Sprintf("memory_write conflict on %s (current rev %d)", ce.Path, ce.CurrentRev),
			}, err
		}
		return loop.ToolResult{
			Content: t.store.scrub(err.Error()),
			IsError: true,
			Summary: memoryErrSummary(ToolMemoryWrite, err),
		}, err
	}

	payload, marshalErr := json.Marshal(res)
	if marshalErr != nil {
		return loop.ToolResult{
			Content: "failed to encode memory_write result",
			IsError: true,
			Summary: "memory_write encode error",
		}, marshalErr
	}

	return loop.ToolResult{
		Content:   string(payload),
		IsError:   false,
		ResultRef: res.Path,
		Summary:   fmt.Sprintf("wrote %s (rev %d)", res.Path, res.Rev),
	}, nil
}

// MemoryWrite executes `memory_write` for tc, enforcing the memory switch,
// guest-turn restriction, tainted-write policy gate, and optimistic base_rev concurrency.
func (t *Toolset) MemoryWrite(ctx context.Context, tc loop.ToolContext, args MemoryWriteArgs) (MemoryWriteResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.memory.write",
		trace.WithAttributes(attribute.String("tool", ToolMemoryWrite)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return MemoryWriteResult{}, err
	}
	if strings.TrimSpace(tc.AccountID) != "" {
		ctx = ports.WithAccount(ctx, tc.AccountID)
	}
	if tc.Decision.Outcome == ports.PolicyOutcomeDeny {
		err := fmt.Errorf("%w: %s", ErrPolicyDenied, tc.Decision.Reason)
		span.RecordError(err)
		span.SetStatus(codes.Error, "policy_denied")
		t.logToolOutcome(ctx, tc, ToolMemoryWrite, "policy_denied", args.Path, args.BaseRev)
		return MemoryWriteResult{}, err
	}

	canonical, isShared, err := NormalizePath(args.Path)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_path")
		return MemoryWriteResult{}, err
	}

	enabled, err := t.store.IsMemoryEnabled(ctx, tc.BotID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "switch_error")
		return MemoryWriteResult{}, err
	}
	if !enabled {
		span.RecordError(ErrMemoryDisabled)
		span.SetStatus(codes.Error, "memory_disabled")
		t.logToolOutcome(ctx, tc, ToolMemoryWrite, "memory_disabled", canonical, args.BaseRev)
		return MemoryWriteResult{}, ErrMemoryDisabled
	}

	tainted := t.isRunTainted(ctx, tc.RunID)
	policyApproved := false

	// Determine whether this write has already passed human approval via loop.Runner,
	// or still needs policy evaluation / human confirmation.
	switch {
	case tainted:
		if tc.Decision.Outcome == ports.PolicyOutcomeAsk {
			// loop.Runner only dispatches after PolicyOutcomeAsk once human approval succeeds.
			policyApproved = true
		} else {
			if err := t.gatePolicy(ctx, tc, canonical, true); err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, "policy_denied")
				t.logToolOutcome(ctx, tc, ToolMemoryWrite, "taint_policy_denied", canonical, args.BaseRev)
				return MemoryWriteResult{}, err
			}
			policyApproved = true
		}
	case canonical == PathSoul:
		// DESIGN.md §16: SOUL.md is edited by the person, or by the bot with explicit approval.
		if tc.Decision.Outcome == ports.PolicyOutcomeAsk {
			policyApproved = true
		} else {
			if err := t.gateSoulApproval(ctx, tc, canonical); err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, "soul_approval_denied")
				t.logToolOutcome(ctx, tc, ToolMemoryWrite, "soul_approval_denied", canonical, args.BaseRev)
				return MemoryWriteResult{}, err
			}
			policyApproved = true
		}
	case tc.Decision.Outcome == ports.PolicyOutcomeUnset && t.policy != nil:
		if err := t.gatePolicy(ctx, tc, canonical, false); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "policy_denied")
			t.logToolOutcome(ctx, tc, ToolMemoryWrite, "policy_denied", canonical, args.BaseRev)
			return MemoryWriteResult{}, err
		}
		policyApproved = true
	default:
		policyApproved = true
	}

	guest := false
	if t.guestTurn != nil {
		guest = t.guestTurn(ctx, tc)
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
		PolicyApproved: policyApproved,
	}

	rev, err := t.store.Write(ctx, tc.BotID, canonical, args.Content, args.BaseRev, actor)
	if err != nil {
		outcome := "error"
		if errors.Is(err, ErrConflict) {
			outcome = "conflict"
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		t.logToolOutcome(ctx, tc, ToolMemoryWrite, outcome, canonical, args.BaseRev)
		return MemoryWriteResult{}, err
	}

	span.SetStatus(codes.Ok, "ok")
	t.logToolOutcome(ctx, tc, ToolMemoryWrite, "ok", canonical, rev)
	return MemoryWriteResult{
		Path:   canonical,
		Rev:    rev,
		Shared: isShared,
	}, nil
}

func (t *Toolset) isRunTainted(ctx context.Context, runID string) bool {
	if t.taintChecker == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	tainted, err := t.taintChecker.Tainted(ctx, runID)
	if err != nil {
		// Fail closed on taint lookup errors.
		return true
	}
	return tainted
}

func (t *Toolset) gatePolicy(ctx context.Context, tc loop.ToolContext, canonical string, tainted bool) error {
	pol := t.policy
	if pol == nil {
		pol = t.store.policy
	}
	if pol == nil {
		if tainted {
			return ErrTaintedRequiresPolicy
		}
		return nil
	}

	call := tc.Call
	if call.Name == "" {
		call.Name = ToolMemoryWrite
	}
	if call.ID == "" {
		call.ID = "mem_call"
	}
	origin := strings.TrimSpace(tc.Origin)
	if origin == "" {
		origin = "user"
	}

	req := ports.PolicyRequest{
		AccountID:      tc.AccountID,
		BotID:          tc.BotID,
		ConversationID: tc.ConversationID,
		RunID:          tc.RunID,
		Origin:         origin,
		Mode:           t.policyMode,
		Tainted:        tainted,
		Target:         canonical,
		Kind:           ports.ActionKindChange,
		Call:           call,
	}

	dec, err := pol.Decide(ctx, req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPolicyDenied, err)
	}
	// Tainted memory_write must never silently auto-allow without human confirmation.
	if tainted && dec.Outcome == ports.PolicyOutcomeAllow {
		dec = ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindChange,
			Step:    "taint",
			Reason:  "untrusted_context_escalation",
		}
	}

	switch dec.Outcome {
	case ports.PolicyOutcomeAllow:
		return nil
	case ports.PolicyOutcomeDeny:
		return fmt.Errorf("%w: %s", ErrPolicyDenied, dec.Reason)
	case ports.PolicyOutcomeAsk:
		appr := t.approvals
		if appr == nil {
			appr = t.store.approvals
		}
		if appr == nil {
			return ErrTaintedRequiresPolicy
		}
		ans, awaitErr := appr.Await(ctx, ports.ApprovalRequest{
			ID:             "appr_" + call.ID,
			AccountID:      tc.AccountID,
			BotID:          tc.BotID,
			ConversationID: tc.ConversationID,
			RunID:          tc.RunID,
			Call:           call,
			Decision:       dec,
			Summary:        fmt.Sprintf("Approve memory_write to %s", canonical),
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

func (t *Toolset) gateSoulApproval(ctx context.Context, tc loop.ToolContext, canonical string) error {
	appr := t.approvals
	if appr == nil {
		appr = t.store.approvals
	}
	if appr == nil {
		return fmt.Errorf("%w: editing SOUL.md by bot requires approval", ErrPolicyDenied)
	}
	call := tc.Call
	if call.Name == "" {
		call.Name = ToolMemoryWrite
	}
	if call.ID == "" {
		call.ID = "soul_call"
	}
	ans, err := appr.Await(ctx, ports.ApprovalRequest{
		ID:             "appr_" + call.ID,
		AccountID:      tc.AccountID,
		BotID:          tc.BotID,
		ConversationID: tc.ConversationID,
		RunID:          tc.RunID,
		Call:           call,
		Decision: ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindChange,
			Step:    "soul_approval",
			Reason:  "soul_edit_requires_approval",
		},
		Summary: fmt.Sprintf("Approve bot edit to %s", canonical),
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPolicyDenied, err)
	}
	if !ans.Allowed || (ans.Kind != "" && !ans.Kind.Allowed()) {
		return fmt.Errorf("%w: approval denied", ErrPolicyDenied)
	}
	return nil
}

func (t *Toolset) logToolOutcome(ctx context.Context, tc loop.ToolContext, tool, outcome, relPath string, rev int64) {
	if t.logger == nil {
		return
	}
	attrs := []any{
		slog.String("account_id", tc.AccountID),
		slog.String("bot_id", tc.BotID),
		slog.String("run_id", tc.RunID),
		slog.String("tool", tool),
		slog.String("outcome", outcome),
	}
	if relPath != "" {
		attrs = append(attrs, slog.String("path", relPath))
	}
	if rev > 0 {
		attrs = append(attrs, slog.Int64("rev", rev))
	}
	t.logger.InfoContext(ctx, EventMemStore, attrs...)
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

func memoryErrSummary(tool string, err error) string {
	switch {
	case errors.Is(err, ErrConflict):
		return tool + " conflict"
	case errors.Is(err, ErrMemoryDisabled):
		return tool + " disabled"
	case errors.Is(err, ErrPathEscape):
		return tool + " path escape"
	case errors.Is(err, ErrInvalidPath):
		return tool + " invalid path"
	case errors.Is(err, ErrPolicyDenied), errors.Is(err, ErrTaintedRequiresPolicy):
		return tool + " denied by policy"
	case errors.Is(err, ErrNotFound):
		return tool + " not found"
	default:
		return tool + " failed"
	}
}

func boolPtr(v bool) *bool { return &v }

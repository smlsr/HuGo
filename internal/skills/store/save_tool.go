package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// SkillSaveToolName is the canonical bot tool name for saving or updating a skill.
	SkillSaveToolName = "skill_save"

	cardHeaderPrefix = "Save skill "
	cardEndSentinel  = "\n--- END SKILL ---"
)

var skillSaveInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"base_revision":{"description":"Optional expected current skill revision for optimistic concurrency.","minimum":0,"type":"integer"},"expected_digest":{"description":"Optional expected canonical sha256:<hex> digest of the skill bundle.","type":"string"},"files":{"description":"Optional multi-file skill bundle entries (SKILL.md, manifest.json, replay.yaml, scripts/*, references/*, assets/*).","items":{"additionalProperties":false,"properties":{"content":{"type":"string"},"executable":{"type":"boolean"},"path":{"type":"string"}},"required":["path","content"],"type":"object"},"type":"array"},"idempotency_key":{"description":"Optional idempotency key for safe retries.","type":"string"},"manifest_json":{"description":"Optional manifest.json content for the skill.","type":"string"},"name":{"description":"Optional skill name (must match SKILL.md front matter name when both are given).","type":"string"},"reason":{"description":"Optional short human-readable summary of why the skill is being saved.","type":"string"},"replay_yaml":{"description":"Optional replay.yaml content for the skill.","type":"string"},"skill_id":{"description":"Optional existing skill ID to update.","type":"string"},"skill_md":{"description":"Full SKILL.md text including YAML front matter (name and description).","type":"string"}},"type":"object"}`)

// ApprovalCardReader fetches persisted POL-CARDS approval cards so SaveTool
// can verify the approved card text and bound content hash before persisting
// (automatically satisfied by *cards.Service).
type ApprovalCardReader interface {
	Get(ctx context.Context, approvalID string) (cards.Card, error)
}

// SaveToolArgs defines the JSON input accepted by `skill_save`.
type SaveToolArgs struct {
	SkillID        string             `json:"skill_id,omitempty"`
	Name           string             `json:"name,omitempty"`
	SkillMD        string             `json:"skill_md,omitempty"`
	ManifestJSON   string             `json:"manifest_json,omitempty"`
	ReplayYAML     string             `json:"replay_yaml,omitempty"`
	Files          []CommandFileInput `json:"files,omitempty"`
	BaseRevision   int                `json:"base_revision,omitempty"`
	ExpectedDigest string             `json:"expected_digest,omitempty"`
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	Reason         string             `json:"reason,omitempty"`
}

// SaveToolResult defines the JSON output returned by `skill_save`.
type SaveToolResult struct {
	SkillID     string `json:"skill_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Revision    int    `json:"revision"`
	Digest      string `json:"digest"`
	ApprovalID  string `json:"approval_id,omitempty"`
}

// SaveToolConfig configures the `skill_save` bot tool.
type SaveToolConfig struct {
	// Store is the backing versioned skill store (required).
	Store *Store
	// Policy evaluates policy rules, hard blocks, taint escalation, and bot mode.
	Policy ports.Policy
	// Approvals posts the full-text hash-bound approval card and awaits human consent.
	// Passing *cards.Service automatically wires CardReader as well.
	Approvals ports.Approvals
	// CardReader optionally overrides the persisted card reader used to verify
	// that the text approved on the card matches the text being saved.
	CardReader ApprovalCardReader
	// TaintChecker reports whether the active run has ingested untrusted content.
	TaintChecker engine.TaintChecker
	// Audit optionally overrides the Store's AuditRecorder for policy/approval denials.
	Audit AuditRecorder
	// PolicyMode sets the default bot approval mode when not overridden per call
	// (defaults to ports.PolicyModeAsk).
	PolicyMode ports.PolicyMode
	// PolicyModeForBot optionally resolves a bot's live approval mode.
	PolicyModeForBot func(ctx context.Context, botID string) ports.PolicyMode
	// Telemetry wires logger and tracer from initialized telemetry.Providers.
	Telemetry *telemetry.Providers
	// Logger overrides the structured logger for skl.skl_store events.
	Logger *slog.Logger
	// Tracer overrides the OpenTelemetry tracer.
	Tracer trace.Tracer
	// KnownSecrets registers additional runtime secret values forbidden in skill text.
	KnownSecrets []string
}

// PreparedSave captures a validated skill bundle and the exact content-hash-bound
// approval card payload shown to a person before applying the save.
type PreparedSave struct {
	SkillID         string
	Existing        *mcpskills.Skill
	TargetRevision  int
	Loaded          *loader.Skill
	Files           []loader.InputFile
	BundleDigest    string
	CardText        string
	CardTextSHA256  string
	Tainted         bool
	ApprovalRequest ports.ApprovalRequest
}

// ApplyApprovedSaveRequest applies a previously approved skill save after
// verifying that the text and hash shown on the approval card match the exact
// bundle being persisted (AC-2).
type ApplyApprovedSaveRequest struct {
	ApprovalID     string
	CardDigest     string
	CardText       string
	CardTextSHA256 string
	AnsweredBy     string
	SkillID        string
	BotID          string
	ConversationID string
	RunID          string
	Source         loader.Source
	BaseRevision   int
	IdempotencyKey string
	Files          []loader.InputFile
}

// SaveTool implements the `skill_save` bot tool gated through POL-CARDS
// content-hash-bound approval cards, taint escalation (even in full mode),
// and audit-row-before-effect persistence.
type SaveTool struct {
	store            *Store
	policy           ports.Policy
	approvals        ports.Approvals
	cardReader       ApprovalCardReader
	taintChecker     engine.TaintChecker
	audit            AuditRecorder
	policyMode       ports.PolicyMode
	policyModeForBot func(ctx context.Context, botID string) ports.PolicyMode
	logger           *slog.Logger
	tracer           trace.Tracer
	knownSecrets     []string
}

// NewSaveTool constructs a validated SaveTool from cfg.
func NewSaveTool(cfg SaveToolConfig) (*SaveTool, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: skill store is required", ports.ErrInvalidInput)
	}
	mode := cfg.PolicyMode
	if mode == "" {
		mode = ports.PolicyModeAsk
	}
	cardReader := cfg.CardReader
	if cardReader == nil && cfg.Approvals != nil {
		if cr, ok := cfg.Approvals.(ApprovalCardReader); ok {
			cardReader = cr
		}
	}
	auditRec := cfg.Audit
	if auditRec == nil {
		auditRec = cfg.Store.audit
	}
	logger := cfg.Logger
	tracer := cfg.Tracer
	if cfg.Telemetry != nil {
		if logger == nil && cfg.Telemetry.Logger != nil {
			logger = cfg.Telemetry.Logger
		}
		if tracer == nil && cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
	}
	if logger == nil {
		logger = cfg.Store.logger
	}
	if tracer == nil {
		tracer = cfg.Store.tracer
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer(telemetry.InstrumentationName)
	}

	known := slices.Clone(cfg.Store.knownSecrets)
	known = append(known, cfg.KnownSecrets...)

	return &SaveTool{
		store:            cfg.Store,
		policy:           cfg.Policy,
		approvals:        cfg.Approvals,
		cardReader:       cardReader,
		taintChecker:     cfg.TaintChecker,
		audit:            auditRec,
		policyMode:       mode,
		policyModeForBot: cfg.PolicyModeForBot,
		logger:           logger,
		tracer:           tracer,
		knownSecrets:     known,
	}, nil
}

// SkillSaveToolSpec returns the canonical ports.ToolSpec for `skill_save`.
func SkillSaveToolSpec() ports.ToolSpec {
	return ports.ToolSpec{
		Name:        SkillSaveToolName,
		Description: "Create or update a bot skill revision after human approval of the full skill text bound to its SHA-256 digest.",
		InputSchema: slices.Clone(skillSaveInputSchema),
	}
}

// Register registers `skill_save` on reg with ToolClassSkill and ActionKindChange.
func (t *SaveTool) Register(reg *loop.ToolRegistry) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	spec := SkillSaveToolSpec()
	return reg.Register(
		spec.Name,
		t.Handler(),
		&ports.ToolAnnotations{
			Title:           "Save Skill",
			ReadOnlyHint:    false,
			IdempotentHint:  false,
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(false),
		},
		loop.WithDescription(spec.Description),
		loop.WithInputSchema(spec.InputSchema),
		loop.WithClass(loop.ToolClassSkill),
		loop.WithActionKind(ports.ActionKindChange),
	)
}

// Handler returns a loop.ToolHandler implementing `skill_save`.
func (t *SaveTool) Handler() loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args SaveToolArgs
		if err := decodeStrictJSON(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{
				Content: fmt.Sprintf("invalid skill_save arguments: %v", err),
				IsError: true,
				Summary: "skill_save invalid arguments",
			}, err
		}

		res, err := t.Execute(ctx, tc, args)
		if err != nil {
			return loop.ToolResult{
				Content: scrubErrorText(err.Error(), t.knownSecrets),
				IsError: true,
				Summary: saveErrSummary(err),
			}, err
		}

		payload, mErr := json.Marshal(res)
		if mErr != nil {
			return loop.ToolResult{
				Content: "failed to encode skill_save result",
				IsError: true,
				Summary: "skill_save encode error",
			}, mErr
		}

		return loop.ToolResult{
			Content:   string(payload),
			IsError:   false,
			ResultRef: res.SkillID,
			Summary:   fmt.Sprintf("Saved skill %s (rev %d)", res.Name, res.Revision),
			Metadata: map[string]string{
				"skill_id":    res.SkillID,
				"skill_name":  res.Name,
				"revision":    strconv.Itoa(res.Revision),
				"digest":      res.Digest,
				"approval_id": res.ApprovalID,
			},
		}, nil
	}
}

// Prepare validates args, resolves whether this save creates rev 1 or updates
// rev N -> N+1, checks policy and taint, and builds the exact full-text
// content-hash-bound approval card request.
func (t *SaveTool) Prepare(ctx context.Context, tc loop.ToolContext, args SaveToolArgs) (PreparedSave, error) {
	if err := ctx.Err(); err != nil {
		return PreparedSave{}, err
	}
	if strings.TrimSpace(tc.AccountID) != "" {
		ctx = ports.WithAccount(ctx, tc.AccountID)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return PreparedSave{}, err
	}

	files, err := buildSaveFiles(args)
	if err != nil {
		return PreparedSave{}, err
	}
	fullText, err := RenderCardText(files)
	if err != nil {
		return PreparedSave{}, err
	}
	if containsSecret(fullText, t.knownSecrets) {
		return PreparedSave{}, ErrSecretInSkill
	}

	botID := strings.TrimSpace(tc.BotID)
	scope := loader.ScopeAccount
	if botID != "" {
		scope = loader.ScopeBot
	}

	loaded, err := loader.LoadFiles(folderLabel(args.SkillID, files), files,
		loader.WithContext(ctx),
		loader.WithSource(loader.SourceSavedByBot),
		loader.WithScope(scope),
		loader.WithRevision(1),
	)
	if err != nil {
		return PreparedSave{}, err
	}
	if reqName := strings.TrimSpace(args.Name); reqName != "" && reqName != loaded.Name {
		return PreparedSave{}, fmt.Errorf("%w: skill_save name %q does not match SKILL.md front matter name %q", ports.ErrInvalidInput, reqName, loaded.Name)
	}
	if err := verifyExpectedDigest(args.ExpectedDigest, loaded.Digest); err != nil {
		t.recordFailureAudit(ctx, acct, tc, loaded.Name, args.SkillID, "digest_mismatch")
		return PreparedSave{}, err
	}

	var existing *mcpskills.Skill
	skillID := strings.TrimSpace(args.SkillID)
	if skillID != "" {
		row, gErr := t.store.Get(ctx, skillID)
		if gErr != nil {
			return PreparedSave{}, gErr
		}
		existing = &row
	} else {
		row, found, fErr := t.store.FindByName(ctx, botID, loaded.Name)
		if fErr != nil {
			return PreparedSave{}, fErr
		}
		if found {
			existing = &row
			skillID = row.ID
		}
	}

	targetRev := 1
	if existing != nil {
		if args.BaseRevision > 0 && existing.Revision != args.BaseRevision {
			return PreparedSave{}, fmt.Errorf("%w: skill %q revision mismatch (expected %d, current %d)", ports.ErrConflict, existing.ID, args.BaseRevision, existing.Revision)
		}
		targetRev = existing.Revision + 1
	} else if args.BaseRevision > 0 {
		return PreparedSave{}, fmt.Errorf("%w: base_revision %d specified for new skill %q", ports.ErrConflict, args.BaseRevision, loaded.Name)
	}

	tainted := t.isRunTainted(ctx, tc)
	mode := t.resolvePolicyMode(ctx, botID)

	call := tc.Call
	if strings.TrimSpace(call.Name) == "" {
		call.Name = SkillSaveToolName
	}

	decision := ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeAsk,
		Kind:    ports.ActionKindChange,
		Reason:  "skill_save_requires_approval",
		Step:    "skill_save",
	}

	if tc.Decision.Outcome == ports.PolicyOutcomeDeny {
		t.recordFailureAudit(ctx, acct, tc, loaded.Name, skillID, "policy_denied")
		return PreparedSave{}, fmt.Errorf("%w: %s", ErrPolicyDenied, tc.Decision.Reason)
	}

	if t.policy != nil {
		policyReq := ports.PolicyRequest{
			AccountID:      acct,
			BotID:          botID,
			ConversationID: strings.TrimSpace(tc.ConversationID),
			RunID:          strings.TrimSpace(tc.RunID),
			Origin:         strings.TrimSpace(tc.Origin),
			Mode:           mode,
			Tainted:        tainted,
			Call:           call,
			Kind:           ports.ActionKindChange,
			Target:         "skills/" + loaded.Name + "/SKILL.md",
			Metadata: map[string]string{
				"skill_name":     loaded.Name,
				"content_digest": loaded.Digest,
			},
		}
		dec, pErr := t.policy.Decide(ctx, policyReq)
		if pErr != nil {
			return PreparedSave{}, fmt.Errorf("skills store: policy.Decide: %w", pErr)
		}
		if dec.Outcome == ports.PolicyOutcomeDeny {
			t.recordFailureAudit(ctx, acct, tc, loaded.Name, skillID, "policy_denied")
			return PreparedSave{}, fmt.Errorf("%w: %s", ErrPolicyDenied, dec.Reason)
		}
		decision = dec
	}

	// Bot-authored skill_save ALWAYS requires human approval bound to the full
	// skill text and content hash, and tainted runs ALWAYS escalate to ask
	// regardless of bot mode (including full mode).
	if tainted {
		decision.Outcome = ports.PolicyOutcomeAsk
		decision.Kind = ports.ActionKindChange
		decision.Step = "taint"
		decision.Reason = "untrusted_context_escalation"
	} else {
		decision.Outcome = ports.PolicyOutcomeAsk
		if decision.Kind == "" {
			decision.Kind = ports.ActionKindChange
		}
		if decision.Reason == "" || decision.Reason == "mode_full" || decision.Reason == "allow_all" {
			decision.Reason = "skill_save_requires_approval"
		}
	}

	textHash := HashText(fullText)
	summary := FormatCardSummary(loaded.Name, targetRev, loaded.Digest, textHash, fullText)

	meta := map[string]string{
		"bot_id":          botID,
		"conversation_id": strings.TrimSpace(tc.ConversationID),
		"origin":          strings.TrimSpace(tc.Origin),
		"target":          "skill:" + loaded.Name,
		"skill_name":      loaded.Name,
		"skill_id":        skillID,
		"target_revision": strconv.Itoa(targetRev),
		"content_digest":  loaded.Digest,
		"text_sha256":     textHash,
		"skill_text":      fullText,
		"tainted":         strconv.FormatBool(tainted),
	}
	if r := strings.TrimSpace(args.Reason); r != "" {
		meta["reason"] = r
	}

	approvalReq := ports.ApprovalRequest{
		AccountID:      acct,
		BotID:          botID,
		ConversationID: strings.TrimSpace(tc.ConversationID),
		RunID:          strings.TrimSpace(tc.RunID),
		Call:           call,
		Decision:       decision,
		Summary:        summary,
		Metadata:       meta,
	}

	return PreparedSave{
		SkillID:         skillID,
		Existing:        existing,
		TargetRevision:  targetRev,
		Loaded:          loaded,
		Files:           files,
		BundleDigest:    loaded.Digest,
		CardText:        fullText,
		CardTextSHA256:  textHash,
		Tainted:         tainted,
		ApprovalRequest: approvalReq,
	}, nil
}

// Execute runs the full `skill_save` lifecycle: validates the bundle, enforces
// policy and taint escalation, posts the full-text content-hash-bound approval
// card via POL-CARDS (`Approvals.Await`), verifies the approved card text and
// hash match the exact bundle being saved, and persists the new revision.
func (t *SaveTool) Execute(ctx context.Context, tc loop.ToolContext, args SaveToolArgs) (SaveToolResult, error) {
	ctx, span := t.tracer.Start(ctx, "skills.store.skill_save")
	defer span.End()

	if strings.TrimSpace(tc.AccountID) != "" {
		ctx = ports.WithAccount(ctx, tc.AccountID)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return SaveToolResult{}, err
	}

	prep, err := t.Prepare(ctx, tc, args)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "prepare_failed")
		return SaveToolResult{}, err
	}

	if t.approvals == nil {
		t.recordFailureAudit(ctx, acct, tc, prep.Loaded.Name, prep.SkillID, "approval_unconfigured")
		return SaveToolResult{}, ErrApprovalRequired
	}

	ans, err := t.approvals.Await(ctx, prep.ApprovalRequest)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "approval_error")
		t.logSaveEvent(ctx, acct, tc, "approval_error", prep.SkillID, prep.Loaded.Name, prep.TargetRevision, prep.BundleDigest)
		return SaveToolResult{}, err
	}

	approved := ans.Allowed && (ans.Kind == "" || ans.Kind.Allowed())
	if !approved {
		t.recordFailureAudit(ctx, acct, tc, prep.Loaded.Name, prep.SkillID, "approval_denied")
		t.logSaveEvent(ctx, acct, tc, "approval_denied", prep.SkillID, prep.Loaded.Name, prep.TargetRevision, prep.BundleDigest)
		return SaveToolResult{}, ErrApprovalDenied
	}

	saved, err := t.ApplyApprovedSave(ctx, ApplyApprovedSaveRequest{
		ApprovalID:     ans.ApprovalID,
		CardDigest:     prep.BundleDigest,
		CardText:       prep.CardText,
		CardTextSHA256: prep.CardTextSHA256,
		AnsweredBy:     ans.AnsweredBy,
		SkillID:        prep.SkillID,
		BotID:          strings.TrimSpace(tc.BotID),
		ConversationID: strings.TrimSpace(tc.ConversationID),
		RunID:          strings.TrimSpace(tc.RunID),
		Source:         loader.SourceSavedByBot,
		BaseRevision:   args.BaseRevision,
		IdempotencyKey: args.IdempotencyKey,
		Files:          prep.Files,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "apply_failed")
		return SaveToolResult{}, err
	}

	span.SetAttributes(
		attribute.Int("skill.revision", saved.Skill.Revision),
		attribute.Bool("skill.tainted", prep.Tainted),
	)
	return SaveToolResult{
		SkillID:     saved.Skill.ID,
		Name:        saved.Skill.Name,
		Description: saved.Skill.Description,
		Revision:    saved.Skill.Revision,
		Digest:      saved.Skill.Digest,
		ApprovalID:  ans.ApprovalID,
	}, nil
}

// ApplyApprovedSave verifies that an approved card's bound content digest and
// full displayed text match the exact files being saved (refusing with
// ErrDigestMismatch on any discrepancy, AC-2), rejects untrusted approvers,
// and applies the save atomically through Store.
func (t *SaveTool) ApplyApprovedSave(ctx context.Context, req ApplyApprovedSaveRequest) (*SavedSkill, error) {
	ctx, span := t.tracer.Start(ctx, "skills.store.apply_approved_save")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}

	tc := loop.ToolContext{
		AccountID:      acct,
		BotID:          strings.TrimSpace(req.BotID),
		ConversationID: strings.TrimSpace(req.ConversationID),
		RunID:          strings.TrimSpace(req.RunID),
	}

	if isUntrustedApprover(req.AnsweredBy) {
		t.recordFailureAudit(ctx, acct, tc, "", req.SkillID, "untrusted_approver_blocked")
		t.logSaveEvent(ctx, acct, tc, "untrusted_approver_blocked", req.SkillID, "", 0, "")
		return nil, ErrUntrustedApprover
	}

	files, err := canonicalizeInputFiles(req.Files)
	if err != nil {
		return nil, err
	}
	actualText, err := RenderCardText(files)
	if err != nil {
		return nil, err
	}
	if containsSecret(actualText, t.knownSecrets) {
		return nil, ErrSecretInSkill
	}

	source := req.Source
	if source == "" {
		source = loader.SourceSavedByBot
	}
	scope := loader.ScopeAccount
	if strings.TrimSpace(req.BotID) != "" {
		scope = loader.ScopeBot
	}
	loaded, err := loader.LoadFiles(folderLabel(req.SkillID, files), files,
		loader.WithContext(ctx),
		loader.WithSource(source),
		loader.WithScope(scope),
		loader.WithRevision(1),
	)
	if err != nil {
		return nil, err
	}
	actualDigest := loaded.Digest
	actualTextHash := HashText(actualText)

	verifiedAnyBinding := false

	// 1. When a POL-CARDS reader and approval ID are available, re-read the
	// persisted approval card and verify the exact text and hash shown on it.
	if t.cardReader != nil && strings.TrimSpace(req.ApprovalID) != "" {
		card, gErr := t.cardReader.Get(ctx, strings.TrimSpace(req.ApprovalID))
		if gErr != nil {
			return nil, gErr
		}
		if card.Approval.Status != approvals.ApprovalStatusAnswered || card.Approval.Answer == nil {
			t.recordFailureAudit(ctx, acct, tc, loaded.Name, req.SkillID, "approval_not_answered")
			return nil, ErrApprovalRequired
		}
		if !ports.ApprovalAnswerKind(*card.Approval.Answer).Allowed() {
			t.recordFailureAudit(ctx, acct, tc, loaded.Name, req.SkillID, "approval_denied")
			return nil, ErrApprovalDenied
		}
		if card.Approval.AnsweredBy != nil && isUntrustedApprover(*card.Approval.AnsweredBy) {
			t.recordFailureAudit(ctx, acct, tc, loaded.Name, req.SkillID, "untrusted_approver_blocked")
			return nil, ErrUntrustedApprover
		}

		cardDigest, cardTextHash, cardBody, ok := ParseCardSummary(card.Approval.Summary)
		if !ok ||
			!digestsEqual(cardDigest, actualDigest) ||
			!digestsEqual(cardTextHash, actualTextHash) ||
			!digestsEqual(HashText(cardBody), actualTextHash) ||
			cardBody != actualText {
			t.recordFailureAudit(ctx, acct, tc, loaded.Name, req.SkillID, "digest_mismatch")
			t.logSaveEvent(ctx, acct, tc, "digest_mismatch", req.SkillID, loaded.Name, 0, actualDigest)
			return nil, fmt.Errorf("%w: approved card text or digest differs from saved skill", ErrDigestMismatch)
		}
		verifiedAnyBinding = true
	}

	// 2. Verify explicit card digest binding when provided.
	if strings.TrimSpace(req.CardDigest) != "" {
		if !digestsEqual(req.CardDigest, actualDigest) {
			t.recordFailureAudit(ctx, acct, tc, loaded.Name, req.SkillID, "digest_mismatch")
			t.logSaveEvent(ctx, acct, tc, "digest_mismatch", req.SkillID, loaded.Name, 0, actualDigest)
			return nil, fmt.Errorf("%w: card digest %q differs from saved digest %q", ErrDigestMismatch, req.CardDigest, actualDigest)
		}
		verifiedAnyBinding = true
	}

	// 3. Verify explicit card text / text hash binding when provided.
	if req.CardText != "" {
		cardHash := HashText(req.CardText)
		if !digestsEqual(cardHash, actualTextHash) || req.CardText != actualText {
			t.recordFailureAudit(ctx, acct, tc, loaded.Name, req.SkillID, "digest_mismatch")
			t.logSaveEvent(ctx, acct, tc, "digest_mismatch", req.SkillID, loaded.Name, 0, actualDigest)
			return nil, fmt.Errorf("%w: card text hash %q differs from saved text hash %q", ErrDigestMismatch, cardHash, actualTextHash)
		}
		verifiedAnyBinding = true
	}
	if strings.TrimSpace(req.CardTextSHA256) != "" {
		if !digestsEqual(req.CardTextSHA256, actualTextHash) {
			t.recordFailureAudit(ctx, acct, tc, loaded.Name, req.SkillID, "digest_mismatch")
			t.logSaveEvent(ctx, acct, tc, "digest_mismatch", req.SkillID, loaded.Name, 0, actualDigest)
			return nil, fmt.Errorf("%w: card text sha256 %q differs from saved text sha256 %q", ErrDigestMismatch, req.CardTextSHA256, actualTextHash)
		}
		verifiedAnyBinding = true
	}

	if !verifiedAnyBinding {
		t.recordFailureAudit(ctx, acct, tc, loaded.Name, req.SkillID, "approval_unbound")
		return nil, ErrApprovalRequired
	}

	author := formatBotSaveAuthor(req.BotID, req.AnsweredBy)
	skillID := strings.TrimSpace(req.SkillID)
	if skillID == "" {
		if existing, found, fErr := t.store.FindByName(ctx, strings.TrimSpace(req.BotID), loaded.Name); fErr != nil {
			return nil, fErr
		} else if found {
			skillID = existing.ID
		}
	}

	if skillID != "" {
		return t.store.Update(ctx, UpdateRequest{
			SkillID:        skillID,
			Source:         source,
			Files:          files,
			BaseRevision:   req.BaseRevision,
			Author:         author,
			RunID:          req.RunID,
			ConversationID: req.ConversationID,
			ExpectedDigest: actualDigest,
			IdempotencyKey: req.IdempotencyKey,
		})
	}

	var botPtr *string
	if b := strings.TrimSpace(req.BotID); b != "" {
		botPtr = &b
	}
	return t.store.Create(ctx, CreateRequest{
		BotID:          botPtr,
		Source:         source,
		Scope:          scope,
		Files:          files,
		Author:         author,
		RunID:          req.RunID,
		ConversationID: req.ConversationID,
		ExpectedDigest: actualDigest,
		IdempotencyKey: req.IdempotencyKey,
	})
}

// RenderCardText renders the full, untruncated text of a skill bundle for display
// on an approval card. Single-file SKILL.md bundles render SKILL.md verbatim;
// multi-file bundles render every file in deterministic sorted path order.
func RenderCardText(files []loader.InputFile) (string, error) {
	canon, err := canonicalizeInputFiles(files)
	if err != nil {
		return "", err
	}
	if len(canon) == 1 && canon[0].Path == "SKILL.md" {
		return string(canon[0].Content), nil
	}
	var sb strings.Builder
	for i, f := range canon {
		if i > 0 {
			sb.WriteString("\n")
		}
		sum := sha256.Sum256(f.Content)
		mode := uint32(0o644)
		if f.Mode&0o111 != 0 {
			mode = 0o755
		}
		fmt.Fprintf(&sb, "=== FILE: %s (mode %04o, sha256 %s) ===\n", f.Path, mode, hex.EncodeToString(sum[:]))
		sb.Write(f.Content)
		if len(f.Content) > 0 && f.Content[len(f.Content)-1] != '\n' {
			sb.WriteByte('\n')
		}
	}
	return sb.String(), nil
}

// HashText computes the canonical "sha256:<64hex>" digest of text.
func HashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// FormatCardSummary formats the plain-language approval card text binding the
// skill name, target revision, bundle digest, and full-text SHA-256 to the
// complete untruncated skill text.
func FormatCardSummary(skillName string, targetRev int, bundleDigest, textHash, fullText string) string {
	return fmt.Sprintf(
		"%s%q (revision %d, digest %s, text_sha256 %s):\n\n%s%s",
		cardHeaderPrefix,
		skillName,
		targetRev,
		strings.ToLower(strings.TrimSpace(bundleDigest)),
		strings.ToLower(strings.TrimSpace(textHash)),
		fullText,
		cardEndSentinel,
	)
}

// ParseCardSummary extracts (bundleDigest, textHash, fullText) from a card
// summary formatted by FormatCardSummary.
func ParseCardSummary(summary string) (bundleDigest, textHash, fullText string, ok bool) {
	sep := strings.Index(summary, "):\n\n")
	if sep < 0 || !strings.HasPrefix(summary, cardHeaderPrefix) {
		return "", "", "", false
	}
	header := summary[:sep]
	rest := summary[sep+4:]
	if !strings.HasSuffix(rest, cardEndSentinel) {
		return "", "", "", false
	}
	fullText = strings.TrimSuffix(rest, cardEndSentinel)

	const digestMarker = ", digest "
	const textMarker = ", text_sha256 "

	dIdx := strings.LastIndex(header, digestMarker)
	tIdx := strings.LastIndex(header, textMarker)
	if dIdx < 0 || tIdx <= dIdx {
		return "", "", "", false
	}
	bundleDigest = strings.TrimSpace(header[dIdx+len(digestMarker) : tIdx])
	textHash = strings.TrimSpace(header[tIdx+len(textMarker):])
	if !strings.HasPrefix(bundleDigest, "sha256:") || !strings.HasPrefix(textHash, "sha256:") {
		return "", "", "", false
	}
	return bundleDigest, textHash, fullText, true
}

func (t *SaveTool) isRunTainted(ctx context.Context, tc loop.ToolContext) bool {
	if strings.EqualFold(strings.TrimSpace(tc.Decision.Step), "taint") {
		return true
	}
	if t.taintChecker == nil || strings.TrimSpace(tc.RunID) == "" {
		return false
	}
	tainted, err := t.taintChecker.Tainted(ctx, strings.TrimSpace(tc.RunID))
	if err != nil {
		// Fail closed: treat taint lookup errors as tainted.
		return true
	}
	return tainted
}

func (t *SaveTool) resolvePolicyMode(ctx context.Context, botID string) ports.PolicyMode {
	if t.policyModeForBot != nil && botID != "" {
		if m := t.policyModeForBot(ctx, botID); m != "" {
			return m
		}
	}
	if t.policyMode != "" {
		return t.policyMode
	}
	return ports.PolicyModeAsk
}

func (t *SaveTool) recordFailureAudit(ctx context.Context, accountID string, tc loop.ToolContext, skillName, skillID, outcome string) {
	if t.audit == nil {
		return
	}
	target := "skill:" + skillName
	if skillName == "" && skillID != "" {
		target = "skill:" + skillID
	}
	actor := "bot"
	if b := strings.TrimSpace(tc.BotID); b != "" {
		actor = "bot:" + b
	}
	_, _ = t.audit.Record(ctx, audit.Entry{
		AccountID: accountID,
		Actor:     actor,
		BotID:     strings.TrimSpace(tc.BotID),
		RunID:     strings.TrimSpace(tc.RunID),
		Tool:      SkillSaveToolName,
		Kind:      ports.ActionKindChange,
		Target:    target,
		Outcome:   outcome,
		Secrets:   t.knownSecrets,
	})
}

func (t *SaveTool) logSaveEvent(ctx context.Context, accountID string, tc loop.ToolContext, outcome, skillID, skillName string, rev int, digest string) {
	if t == nil || t.logger == nil {
		return
	}
	t.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", strings.TrimSpace(tc.BotID)),
		slog.String("run_id", strings.TrimSpace(tc.RunID)),
		slog.String("outcome", outcome),
		slog.String("op", SkillSaveToolName),
		slog.String("skill_id", strings.TrimSpace(skillID)),
		slog.String("skill_name", strings.TrimSpace(skillName)),
		slog.Int("revision", rev),
		slog.String("digest", strings.TrimSpace(digest)),
	)
}

func buildSaveFiles(args SaveToolArgs) ([]loader.InputFile, error) {
	byPath := make(map[string]loader.InputFile)
	add := func(rel string, content []byte, mode uint32) error {
		clean, err := loader.ValidateRelativePath(rel)
		if err != nil {
			return err
		}
		if _, dup := byPath[clean]; dup {
			return fmt.Errorf("%w: duplicate skill file %q", ports.ErrInvalidInput, clean)
		}
		byPath[clean] = loader.InputFile{
			Path:    clean,
			Content: slices.Clone(content),
			Mode:    mode,
		}
		return nil
	}

	if args.SkillMD != "" {
		if err := add("SKILL.md", []byte(args.SkillMD), 0o644); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(args.ManifestJSON) != "" {
		if err := add("manifest.json", []byte(args.ManifestJSON), 0o644); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(args.ReplayYAML) != "" {
		if err := add("replay.yaml", []byte(args.ReplayYAML), 0o644); err != nil {
			return nil, err
		}
	}
	for _, f := range args.Files {
		mode := uint32(0o644)
		if f.Executable {
			mode = 0o755
		}
		if err := add(f.Path, []byte(f.Content), mode); err != nil {
			return nil, err
		}
	}

	if len(byPath) == 0 {
		return nil, fmt.Errorf("%w: skill_md or files with SKILL.md is required", ports.ErrInvalidInput)
	}
	out := make([]loader.InputFile, 0, len(byPath))
	for _, f := range byPath {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b loader.InputFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out, nil
}

func containsSecret(text string, knownSecrets []string) bool {
	if text == "" {
		return false
	}
	for _, sec := range knownSecrets {
		if len(sec) >= 4 && strings.Contains(text, sec) {
			return true
		}
	}
	return telemetry.ScrubString(text, false) != text
}

func scrubErrorText(msg string, knownSecrets []string) string {
	out := telemetry.ScrubString(msg, false)
	for _, sec := range knownSecrets {
		if len(sec) >= 4 {
			out = strings.ReplaceAll(out, sec, telemetry.RedactedPlaceholder)
		}
	}
	return out
}

func isUntrustedApprover(raw string) bool {
	actor := strings.ToLower(strings.TrimSpace(raw))
	if actor == "" {
		return false
	}
	for _, prefix := range []string{
		"bot:", "mcp:", "page:", "email:", "mail:", "file:",
		"routine:", "webhook:", "agent:", "model:", "tool:",
		"untrusted:", "plugin:", "system:",
	} {
		if strings.HasPrefix(actor, prefix) {
			return true
		}
	}
	switch actor {
	case "bot", "mcp", "page", "email", "file", "routine", "webhook", "agent", "model", "tool", "untrusted", "plugin", "system":
		return true
	}
	return false
}

func formatBotSaveAuthor(botID, answeredBy string) string {
	approver := strings.TrimSpace(answeredBy)
	if approver == "" {
		approver = "person"
	}
	bot := strings.TrimSpace(botID)
	if bot == "" {
		return "bot_approved_by:" + approver
	}
	return fmt.Sprintf("bot:%s(approved_by:%s)", bot, approver)
}

func saveErrSummary(err error) string {
	switch {
	case errors.Is(err, ErrDigestMismatch):
		return "skill_save refused: digest mismatch"
	case errors.Is(err, ErrApprovalDenied):
		return "skill_save denied by person"
	case errors.Is(err, ErrPolicyDenied):
		return "skill_save denied by policy"
	case errors.Is(err, ErrUntrustedApprover):
		return "skill_save refused: untrusted approver"
	case errors.Is(err, ErrSecretInSkill):
		return "skill_save refused: secret detected"
	case errors.Is(err, audit.ErrAuditUnavailable):
		return "skill_save refused: audit unavailable"
	default:
		return "skill_save failed"
	}
}

func boolPtr(v bool) *bool { return &v }

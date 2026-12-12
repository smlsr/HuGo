// Package runner implements HUGO's sandboxed Python 3 and Bash skill script
// runner (`skill_run_script`) with SHA-256 digest-pinned human consent
// (`skill_script_approvals` + `POL-CARDS`), fail-closed `policy.Decide` +
// pre-dispatch `POL-AUDIT`, sticky `POL-TAINT` escalation, bounded companion
// (`ports.Box.Exec`) and Linux bubblewrap host execution, daemon-only
// `internal/vault` credential injection via env/stdin (never argv), live
// `SecretScrubber` output/log/error redaction, and `skill.script.executed`
// AsyncAPI event emission (ticket CAP-SKILL-EXEC, CR-003, D-041).
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/skills/files"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/internal/store/bots"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// SkillRunScriptToolName is the canonical built-in tool name exposed to bots.
	SkillRunScriptToolName = "skill_run_script"

	// LogEvent is the canonical structured log event name for CAP-SKILL-EXEC.
	LogEvent = "cap.cap_skill_exec"

	serviceName = "skill-runner"
)

var (
	// ErrPolicyRequired indicates Runner was constructed or invoked without a ports.Policy.
	ErrPolicyRequired = errors.New("skills/runner: policy engine is required")
	// ErrAuditRequired indicates Runner was constructed or invoked without a fail-closed AuditSink.
	ErrAuditRequired = fmt.Errorf("%w: audit sink is required", audit.ErrAuditUnavailable)
	// ErrApprovalsRequired indicates an approval card is needed but no ports.Approvals service is configured.
	ErrApprovalsRequired = errors.New("skills/runner: approvals service is required")
	// ErrApprovalRepoRequired indicates no ports.SkillScriptApprovalRepo is configured.
	ErrApprovalRepoRequired = errors.New("skills/runner: skill script approval repo is required")
	// ErrVaultRequired indicates the script declares secrets[] but no ports.CredentialVault is configured.
	ErrVaultRequired = errors.New("skills/runner: credential vault is required")
	// ErrResolverRequired indicates no SkillResolver is configured.
	ErrResolverRequired = errors.New("skills/runner: skill resolver is required")
	// ErrUndeclaredScript indicates the requested script path is not declared in manifest.json scripts[].
	ErrUndeclaredScript = fmt.Errorf("%w: script not declared in manifest.json", ports.ErrInvalidInput)
	// ErrRuntimeMismatch indicates the requested runtime disagrees with manifest.json scripts[].runtime.
	ErrRuntimeMismatch = fmt.Errorf("%w: script runtime does not match manifest.json", ports.ErrInvalidInput)
	// ErrUndeclaredSecret indicates the request named a secret ref not declared in manifest.json scripts[].secrets.
	ErrUndeclaredSecret = fmt.Errorf("%w: secret not declared in manifest.json", ports.ErrInvalidInput)
	// ErrScriptDenied indicates policy or a human denied execution of the script.
	ErrScriptDenied = errors.New("skills/runner: script execution denied")
	// ErrUntrustedApproval indicates an untrusted source attempted to approve script execution.
	ErrUntrustedApproval = errors.New("skills/runner: untrusted approval answer rejected")
	// ErrSandboxUnavailable indicates bubblewrap (bwrap) isolation is required on Linux but missing.
	ErrSandboxUnavailable = errors.New("skills/runner: bubblewrap (bwrap) required on Linux but not found")
	// ErrSkillNotAttached indicates the requested skill is not attached to the target bot in this tenant.
	ErrSkillNotAttached = fmt.Errorf("%w: skill is not attached to bot", ports.ErrNotFound)
)

var skillRunScriptInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"args":{"description":"Optional argv arguments passed to the script (never secrets).","items":{"type":"string"},"type":"array"},"script":{"description":"Relative POSIX path under scripts/ declared in the skill's manifest.json.","type":"string"},"skill":{"description":"Skill name or ID attached to the bot.","type":"string"},"stdin":{"description":"Optional UTF-8 standard input passed to the script.","type":"string"},"timeout_sec":{"description":"Optional bounded execution timeout override in seconds.","minimum":1,"type":"integer"}},"required":["skill","script"],"type":"object"}`)

// --- Context metadata helpers ---

type ctxKeyConversationID struct{}
type ctxKeyOrigin struct{}
type ctxKeyRunOrigin struct{}
type ctxKeyPolicyMode struct{}
type ctxKeyActor struct{}
type ctxKeyToolCallID struct{}
type ctxKeySecretDelivery struct{}

// WithConversationID attaches an optional conversation ID to ctx for policy,
// approval cards, conversation-scoped grants, and skill.script.executed events.
func WithConversationID(ctx context.Context, conversationID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyConversationID{}, strings.TrimSpace(conversationID))
}

// ConversationIDFromContext returns the optional conversation ID on ctx, or "".
func ConversationIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyConversationID{}).(string)
	return v
}

// WithOrigin attaches an explicit web origin (e.g. "https://crm.acme.localtest.me/")
// used when resolving credentials with site_patterns from ports.CredentialVault.
func WithOrigin(ctx context.Context, origin string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyOrigin{}, strings.TrimSpace(origin))
}

// OriginFromContext returns the explicit web origin on ctx, or "".
func OriginFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyOrigin{}).(string)
	return v
}

// WithRunOrigin attaches the sticky run origin ("person", "routine", "webhook", "bot", "api").
func WithRunOrigin(ctx context.Context, runOrigin string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyRunOrigin{}, strings.TrimSpace(runOrigin))
}

// RunOriginFromContext returns the sticky run origin on ctx, or "".
func RunOriginFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyRunOrigin{}).(string)
	return v
}

// WithPolicyMode attaches the bot's configured PolicyMode ("ask", "auto", "full").
func WithPolicyMode(ctx context.Context, mode ports.PolicyMode) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyPolicyMode{}, mode)
}

// PolicyModeFromContext returns the PolicyMode stored on ctx, or empty.
func PolicyModeFromContext(ctx context.Context) ports.PolicyMode {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyPolicyMode{}).(ports.PolicyMode)
	return v
}

// WithActor attaches the initiating actor identifier for audit rows.
func WithActor(ctx context.Context, actor string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyActor{}, strings.TrimSpace(actor))
}

// ActorFromContext returns the actor stored on ctx, or "".
func ActorFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyActor{}).(string)
	return v
}

// WithToolCallID attaches the model's tool call ID for approval and audit correlation.
func WithToolCallID(ctx context.Context, callID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeyToolCallID{}, strings.TrimSpace(callID))
}

// ToolCallIDFromContext returns the tool call ID stored on ctx, or "".
func ToolCallIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyToolCallID{}).(string)
	return v
}

// WithSecretDelivery selects whether resolved vault credentials are injected via
// environment variables (default) or JSON standard input (never argv).
func WithSecretDelivery(ctx context.Context, mode SecretDeliveryMode) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKeySecretDelivery{}, mode)
}

// SecretDeliveryFromContext returns the SecretDeliveryMode stored on ctx, or empty.
func SecretDeliveryFromContext(ctx context.Context) SecretDeliveryMode {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeySecretDelivery{}).(SecretDeliveryMode)
	return v
}

// --- Contracts & Adapters ---

// ResolvedSkill describes one tenant-validated, bot-attached skill bundle
// resolved for script execution.
type ResolvedSkill struct {
	ID         string
	Name       string
	Revision   int
	Source     loader.Source
	Manifest   *loader.Manifest
	WorkDir    string
	BoxWorkDir string
	// ReadScript loads the authoritative script bytes (and optional stored
	// expected SHA-256 hex digest) for scriptPath inside this skill revision.
	ReadScript func(ctx context.Context, scriptPath string) ([]byte, string, error)
}

// SkillResolver resolves a skill ID or name within the caller's tenant and
// verifies bot attachment.
type SkillResolver interface {
	ResolveSkill(ctx context.Context, botID, skillRef string, revision int) (*ResolvedSkill, error)
}

// AuditRecord captures one secret-free pre-dispatch audit entry for a skill
// script decision or invocation (POL-AUDIT).
type AuditRecord struct {
	AccountID    string
	BotID        string
	RunID        string
	Actor        string
	Tool         string
	Kind         ports.ActionKind
	Target       string
	RuleID       string
	Outcome      string
	Reason       string
	SkillID      string
	ScriptPath   string
	ScriptSHA256 string
	Runtime      ports.SkillScriptRuntime
	Tainted      bool
	Timestamp    time.Time
}

// AuditSink durably records pre-dispatch audit rows before script dispatch.
// Any error returned by Record fails closed and blocks execution.
type AuditSink interface {
	Record(ctx context.Context, rec AuditRecord) error
}

type policyAuditAdapter struct {
	recorder *audit.Recorder
}

// NewPolicyAuditAdapter wraps *audit.Recorder as a fail-closed AuditSink.
func NewPolicyAuditAdapter(recorder *audit.Recorder) AuditSink {
	if recorder == nil {
		return nil
	}
	return &policyAuditAdapter{recorder: recorder}
}

func (a *policyAuditAdapter) Record(ctx context.Context, rec AuditRecord) error {
	if a == nil || a.recorder == nil {
		return ErrAuditRequired
	}
	_, err := a.recorder.Record(ctx, audit.Entry{
		AccountID: rec.AccountID,
		At:        rec.Timestamp,
		Actor:     rec.Actor,
		BotID:     rec.BotID,
		RunID:     rec.RunID,
		Tool:      rec.Tool,
		Kind:      rec.Kind,
		Target:    rec.Target,
		RuleID:    rec.RuleID,
		Outcome:   rec.Outcome,
	})
	return err
}

// EventSink emits canonical skill.script.executed AsyncAPI events.
type EventSink interface {
	EmitScriptExecuted(ctx context.Context, accountID, botID, conversationID, runID string, ev *gen.SkillScriptExecutedEvent) error
}

type eventLogSink struct {
	log *eventlog.Log
}

// NewEventLogSink adapts hugod's local SQLite *eventlog.Log into an EventSink.
func NewEventLogSink(log *eventlog.Log) EventSink {
	if log == nil {
		return nil
	}
	return &eventLogSink{log: log}
}

func (s *eventLogSink) EmitScriptExecuted(ctx context.Context, accountID, botID, conversationID, runID string, ev *gen.SkillScriptExecutedEvent) error {
	if s == nil || s.log == nil || ev == nil {
		return nil
	}
	appendCtx := ctx
	if accountID != "" {
		appendCtx = ports.WithAccount(ctx, accountID)
	}
	_, err := s.log.Append(appendCtx, eventlog.AppendRequest{
		BotID:          botID,
		ConversationID: conversationID,
		RunID:          runID,
		Event:          ev,
	})
	return err
}

// --- Built-in SkillResolver implementations ---

// IndexSkillEntry configures workspace paths and canonical IDs for one loaded
// skill inside IndexSkillResolver.
type IndexSkillEntry struct {
	SkillID     string
	WorkDir     string
	BoxWorkDir  string
	ScriptBytes map[string][]byte
}

// IndexSkillResolver resolves skills from a *loader.Index scoped to one tenant.
type IndexSkillResolver struct {
	AccountID string
	Index     *loader.Index
	Entries   map[string]IndexSkillEntry // keyed by skill name or skill ID
}

// ResolveSkill looks up skillRef by name or canonical ID in Index within AccountID.
func (r *IndexSkillResolver) ResolveSkill(ctx context.Context, _ string, skillRef string, revision int) (*ResolvedSkill, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if r == nil || r.Index == nil {
		return nil, ports.ErrNotFound
	}
	if r.AccountID != "" && r.AccountID != acct {
		return nil, ports.ErrNotFound
	}
	ref := strings.TrimSpace(skillRef)
	if ref == "" {
		return nil, fmt.Errorf("%w: skill is required", ports.ErrInvalidInput)
	}

	var sk *loader.Skill
	var entry IndexSkillEntry
	if got, ok := r.Index.Get(ref); ok {
		sk = got
		if e, has := r.Entries[got.Name]; has {
			entry = e
		} else if e, has := r.Entries[ref]; has {
			entry = e
		}
	} else {
		// Look up by canonical SkillID across Entries and Manifest.ID.
		for _, name := range r.Index.Names() {
			candidate, ok := r.Index.Get(name)
			if !ok {
				continue
			}
			e := r.Entries[candidate.Name]
			if e.SkillID == ref || (candidate.Manifest != nil && candidate.Manifest.ID == ref) {
				sk = candidate
				entry = e
				break
			}
		}
		if sk == nil {
			if e, has := r.Entries[ref]; has {
				if got, ok := r.Index.Get(e.SkillID); ok {
					sk = got
					entry = e
				}
			}
		}
	}
	if sk == nil {
		return nil, ports.ErrNotFound
	}
	if revision > 0 && sk.Revision > 0 && sk.Revision != revision {
		return nil, ports.ErrNotFound
	}

	skillID := strings.TrimSpace(entry.SkillID)
	if skillID == "" && sk.Manifest != nil {
		skillID = strings.TrimSpace(sk.Manifest.ID)
	}
	if skillID == "" {
		skillID = sk.Name
	}

	manifest := sk.Manifest
	workDir := strings.TrimSpace(entry.WorkDir)
	boxWorkDir := strings.TrimSpace(entry.BoxWorkDir)
	inlineBytes := entry.ScriptBytes

	return &ResolvedSkill{
		ID:         skillID,
		Name:       sk.Name,
		Revision:   sk.Revision,
		Source:     sk.Source,
		Manifest:   manifest,
		WorkDir:    workDir,
		BoxWorkDir: boxWorkDir,
		ReadScript: func(_ context.Context, scriptPath string) ([]byte, string, error) {
			var expectedSHA string
			if manifest != nil {
				for _, sp := range manifest.Scripts {
					if sp.Path == scriptPath {
						expectedSHA = strings.ToLower(strings.TrimSpace(sp.SHA256))
						break
					}
				}
			}
			if inlineBytes != nil {
				if b, ok := inlineBytes[scriptPath]; ok {
					return slices.Clone(b), expectedSHA, nil
				}
			}
			if workDir != "" {
				b, err := readConfinedFile(workDir, scriptPath)
				if err != nil {
					return nil, "", err
				}
				return b, expectedSHA, nil
			}
			return nil, "", fmt.Errorf("%w: script %q content unavailable", ports.ErrNotFound, scriptPath)
		},
	}, nil
}

// BundleSkillResolver resolves multi-file skill bundles directly from HUGO's
// tenant-scoped repositories (`skills`, `skill_files`, `ports.Blobs`, and
// optional `bot_grants` attachment check).
type BundleSkillResolver struct {
	Skills     ports.VersionedRepo[mcpskills.Skill]
	SkillFiles ports.SkillFileRepo
	Blobs      ports.Blobs
	Grants     ports.Repo[bots.BotGrant]
	HostDirFor func(botID string, skill mcpskills.Skill) string
	BoxDirFor  func(botID string, skill mcpskills.Skill) string
}

// ResolveSkill loads a tenant-owned, bot-attached skill bundle and parses its
// manifest.json directly from verified content-addressed blobs.
func (r *BundleSkillResolver) ResolveSkill(ctx context.Context, botID, skillRef string, revision int) (*ResolvedSkill, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if r == nil || r.Skills == nil || r.SkillFiles == nil || r.Blobs == nil {
		return nil, ports.ErrNotFound
	}
	ref := strings.TrimSpace(skillRef)
	if ref == "" {
		return nil, fmt.Errorf("%w: skill is required", ports.ErrInvalidInput)
	}

	sk, err := r.findSkill(ctx, acct, ref)
	if err != nil {
		return nil, err
	}
	if !sk.Enabled {
		return nil, ports.ErrNotFound
	}
	if err := r.checkBotAttachment(ctx, acct, botID, sk); err != nil {
		return nil, err
	}

	rev := revision
	if rev <= 0 {
		rev = sk.Revision
	}
	if rev <= 0 {
		return nil, ports.ErrNotFound
	}

	manifestMeta, err := r.SkillFiles.GetFile(ctx, sk.ID, rev, "manifest.json")
	if err != nil {
		return nil, fmt.Errorf("%w: manifest.json missing for skill %q revision %d", ErrUndeclaredScript, sk.ID, rev)
	}
	manifestBytes, err := r.readVerifiedBlob(ctx, manifestMeta)
	if err != nil {
		return nil, err
	}

	var manifest loader.Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, fmt.Errorf("%w: parse manifest.json: %v", loader.ErrInvalidManifest, err)
	}

	var workDir, boxWorkDir string
	if r.HostDirFor != nil {
		workDir = r.HostDirFor(botID, sk)
	}
	if r.BoxDirFor != nil {
		boxWorkDir = r.BoxDirFor(botID, sk)
	}

	return &ResolvedSkill{
		ID:         sk.ID,
		Name:       sk.Name,
		Revision:   rev,
		Source:     loader.Source(sk.Source),
		Manifest:   &manifest,
		WorkDir:    workDir,
		BoxWorkDir: boxWorkDir,
		ReadScript: func(rctx context.Context, scriptPath string) ([]byte, string, error) {
			sf, getErr := r.SkillFiles.GetFile(rctx, sk.ID, rev, scriptPath)
			if getErr != nil {
				return nil, "", getErr
			}
			b, blobErr := r.readVerifiedBlob(rctx, sf)
			if blobErr != nil {
				return nil, "", blobErr
			}
			return b, strings.ToLower(strings.TrimSpace(sf.SHA256)), nil
		},
	}, nil
}

func (r *BundleSkillResolver) findSkill(ctx context.Context, acct, ref string) (mcpskills.Skill, error) {
	if sk, err := r.Skills.Get(ctx, ref); err == nil {
		if sk.AccountID != "" && sk.AccountID != acct {
			return mcpskills.Skill{}, ports.ErrNotFound
		}
		return sk, nil
	} else if !errors.Is(err, ports.ErrNotFound) {
		return mcpskills.Skill{}, err
	}

	cursor := ""
	for {
		page, err := r.Skills.List(ctx, ports.ListOpts{Cursor: cursor, Limit: ports.MaxPageLimit})
		if err != nil {
			return mcpskills.Skill{}, err
		}
		for _, item := range page.Items {
			if item.AccountID != "" && item.AccountID != acct {
				continue
			}
			if item.Name == ref || item.ID == ref {
				return item, nil
			}
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return mcpskills.Skill{}, ports.ErrNotFound
}

func (r *BundleSkillResolver) checkBotAttachment(ctx context.Context, acct, botID string, sk mcpskills.Skill) error {
	trimmedBot := strings.TrimSpace(botID)
	if trimmedBot == "" {
		return fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	if sk.BotID != nil && strings.TrimSpace(*sk.BotID) == trimmedBot {
		return nil
	}
	if r.Grants == nil {
		return ErrSkillNotAttached
	}
	cursor := ""
	for {
		page, err := r.Grants.List(ctx, ports.ListOpts{Cursor: cursor, Limit: ports.MaxPageLimit})
		if err != nil {
			return err
		}
		for _, g := range page.Items {
			if g.AccountID != "" && g.AccountID != acct {
				continue
			}
			if g.BotID == trimmedBot && g.Kind == files.GrantKindSkill && g.Ref == sk.ID {
				return nil
			}
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return ErrSkillNotAttached
}

func (r *BundleSkillResolver) readVerifiedBlob(ctx context.Context, sf ports.SkillFile) ([]byte, error) {
	rc, _, err := r.Blobs.Get(ctx, sf.BlobSHA)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, ports.MaxSkillBundleBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > ports.MaxSkillBundleBytes {
		return nil, fmt.Errorf("%w: skill file %q exceeds max bundle size", ports.ErrInvalidInput, sf.Path)
	}
	gotSHA := sha256Hex(data)
	wantSHA := strings.ToLower(strings.TrimSpace(sf.SHA256))
	if wantSHA != "" && gotSHA != wantSHA {
		return nil, fmt.Errorf("%w: blob digest %s != skill_files.sha256 %s for %q", ports.ErrDigestMismatch, gotSHA, wantSHA, sf.Path)
	}
	return data, nil
}

func readConfinedFile(workDir, relPath string) ([]byte, error) {
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, fmt.Errorf("open skill directory: %w", err)
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(filepath.FromSlash(relPath))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ports.ErrNotFound, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file", ports.ErrPathEscape, relPath)
	}
	data, err := io.ReadAll(io.LimitReader(f, ports.MaxSkillBundleBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > ports.MaxSkillBundleBytes {
		return nil, fmt.Errorf("%w: file %q exceeds max bundle size", ports.ErrInvalidInput, relPath)
	}
	return data, nil
}

// --- Runner configuration & implementation ---

// Config configures a Runner implementing ports.SkillScriptRunner.
type Config struct {
	// Resolver resolves attached skills and script bytes within the caller's tenant. Required.
	Resolver SkillResolver

	// ScriptApprovals persists digest-pinned script approvals (`skill_script_approvals`). Required.
	ScriptApprovals ports.SkillScriptApprovalRepo

	// Policy evaluates every script invocation before dispatch (`policy.Decide`). Required.
	Policy ports.Policy

	// Audit durably persists pre-dispatch audit rows (`POL-AUDIT`, fail-closed). Required.
	Audit AuditSink

	// Approvals posts digest-pinned human approval cards (`POL-CARDS`) when consent
	// is missing, stale, tainted, or policy returns PolicyOutcomeAsk.
	Approvals ports.Approvals

	// TaintTracker optionally queries sticky per-run untrusted-content taint (`POL-TAINT`).
	TaintTracker engine.TaintChecker

	// Vault resolves declared `secrets[]` refs via daemon-only `ResolveForAction`.
	// Required whenever an executed script declares non-empty `secrets[]`.
	Vault ports.CredentialVault

	// Scrubber optionally supplies a shared run-level ports.SecretScrubber in
	// addition to the runner's per-invocation named *vault.Scrubber.
	Scrubber ports.SecretScrubber

	// Box executes scripts inside a companion computer via `ports.Box.Exec`.
	// When Box is nil, execution falls back to HostSandbox (Linux bubblewrap).
	Box ports.Box

	// Events optionally records canonical `skill.script.executed` AsyncAPI events.
	Events EventSink

	// Bus optionally publishes `skill.script.executed` events onto the event bus.
	Bus ports.Bus

	// SecretDelivery selects "env" (default) or "stdin" injection for vaulted secrets.
	// Secrets are never placed in argv.
	SecretDelivery SecretDeliveryMode

	// DefaultTimeout bounds execution when neither manifest nor request sets one.
	DefaultTimeout time.Duration
	// MaxTimeout is the hard upper bound on execution timeouts (defaults to MaxTimeout = 10m).
	MaxTimeout time.Duration
	// MaxOutputBytes bounds combined stdout+stderr bytes (defaults to 10 MiB).
	MaxOutputBytes int
	// KillGracePeriod sets the SIGTERM -> SIGKILL grace window for host executions.
	KillGracePeriod time.Duration

	// Host placement bubblewrap configuration (used when Box == nil).
	HostSandboxMode HostSandboxMode
	BwrapBinary     string
	HostHomeDir     string
	HugoDataDir     string
	ExtraMaskPaths  []string
	DisableHostNet  bool
	BaseEnv         []string

	// Optional test/runtime overrides.
	LookPath func(string) (string, error)
	GOOS     string
	Clock    ports.Clock
	Logger   *slog.Logger
	Tracer   trace.Tracer
}

// Runner implements ports.SkillScriptRunner and provides the `skill_run_script`
// tool handler for HUGO's agent run loop.
type Runner struct {
	resolver        SkillResolver
	scriptApprovals ports.SkillScriptApprovalRepo
	policy          ports.Policy
	audit           AuditSink
	approvals       ports.Approvals
	taintTracker    engine.TaintChecker
	vault           ports.CredentialVault
	scrubber        ports.SecretScrubber
	box             ports.Box
	events          EventSink
	bus             ports.Bus

	secretDelivery  SecretDeliveryMode
	defaultTimeout  time.Duration
	maxTimeout      time.Duration
	maxOutputBytes  int
	killGracePeriod time.Duration

	hostSandboxMode HostSandboxMode
	bwrapBinary     string
	hostHomeDir     string
	hugoDataDir     string
	extraMaskPaths  []string
	disableHostNet  bool
	baseEnv         []string
	lookPath        func(string) (string, error)
	goos            string

	clock  ports.Clock
	logger *slog.Logger
	tracer trace.Tracer

	convMu     sync.RWMutex
	convGrants map[conversationGrantKey]struct{}
	convOrder  []conversationGrantKey
}

var _ ports.SkillScriptRunner = (*Runner)(nil)

// New constructs a validated Runner. Required security dependencies (Resolver,
// ScriptApprovals, Policy, Audit) fail closed if omitted.
func New(cfg Config) (*Runner, error) {
	if cfg.Resolver == nil {
		return nil, ErrResolverRequired
	}
	if cfg.ScriptApprovals == nil {
		return nil, ErrApprovalRepoRequired
	}
	if cfg.Policy == nil {
		return nil, ErrPolicyRequired
	}
	if cfg.Audit == nil {
		return nil, ErrAuditRequired
	}

	maxTimeout := cfg.MaxTimeout
	if maxTimeout <= 0 {
		maxTimeout = MaxTimeout
	}
	defaultTimeout := cfg.DefaultTimeout
	if defaultTimeout <= 0 {
		defaultTimeout = DefaultTimeout
	}
	if defaultTimeout > maxTimeout {
		defaultTimeout = maxTimeout
	}

	maxOut := cfg.MaxOutputBytes
	if maxOut <= 0 || maxOut > DefaultMaxOutputBytes {
		maxOut = DefaultMaxOutputBytes
	}

	grace := cfg.KillGracePeriod
	if grace <= 0 {
		grace = DefaultKillGracePeriod
	}

	delivery := cfg.SecretDelivery
	if delivery == "" {
		delivery = SecretDeliveryEnv
	}
	if delivery != SecretDeliveryEnv && delivery != SecretDeliveryStdin {
		return nil, fmt.Errorf("%w: unsupported secret delivery mode %q", ports.ErrInvalidInput, delivery)
	}

	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	goos := strings.TrimSpace(cfg.GOOS)
	if goos == "" {
		goos = currentGOOS()
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer("github.com/hugo-ai/hugo/internal/skills/runner")
	}

	return &Runner{
		resolver:        cfg.Resolver,
		scriptApprovals: cfg.ScriptApprovals,
		policy:          cfg.Policy,
		audit:           cfg.Audit,
		approvals:       cfg.Approvals,
		taintTracker:    cfg.TaintTracker,
		vault:           cfg.Vault,
		scrubber:        cfg.Scrubber,
		box:             cfg.Box,
		events:          cfg.Events,
		bus:             cfg.Bus,
		secretDelivery:  delivery,
		defaultTimeout:  defaultTimeout,
		maxTimeout:      maxTimeout,
		maxOutputBytes:  maxOut,
		killGracePeriod: grace,
		hostSandboxMode: cfg.HostSandboxMode,
		bwrapBinary:     strings.TrimSpace(cfg.BwrapBinary),
		hostHomeDir:     strings.TrimSpace(cfg.HostHomeDir),
		hugoDataDir:     strings.TrimSpace(cfg.HugoDataDir),
		extraMaskPaths:  slices.Clone(cfg.ExtraMaskPaths),
		disableHostNet:  cfg.DisableHostNet,
		baseEnv:         slices.Clone(cfg.BaseEnv),
		lookPath:        cfg.LookPath,
		goos:            goos,
		clock:           clock,
		logger:          cfg.Logger,
		tracer:          tracer,
		convGrants:      make(map[conversationGrantKey]struct{}),
	}, nil
}

// RunScript executes an approved Python 3 or Bash script declared inside an
// attached skill bundle after verifying path/runtime/SHA-256, digest-pinned
// consent, taint escalation, policy.Decide, and fail-closed pre-dispatch audit.
func (r *Runner) RunScript(ctx context.Context, req ports.SkillScriptRequest) (ports.SkillScriptResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.SkillScriptResult{}, err
	}

	ctx, span := r.tracer.Start(ctx, "skills.runner.run_script")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}
	if reqAcct := strings.TrimSpace(req.AccountID); reqAcct != "" && reqAcct != accountID {
		r.logEvent(ctx, accountID, req.BotID, req.RunID, req.SkillID, req.ScriptPath, "", -1, 0, "tenant_mismatch")
		r.finishSpan(span, ports.ErrNotFound)
		return ports.SkillScriptResult{}, ports.ErrNotFound
	}

	botID := strings.TrimSpace(req.BotID)
	runID := strings.TrimSpace(req.RunID)
	conversationID := ConversationIDFromContext(ctx)
	runOrigin := RunOriginFromContext(ctx)
	policyMode := PolicyModeFromContext(ctx)
	actor := ActorFromContext(ctx)
	if actor == "" && botID != "" {
		actor = "bot:" + botID
	}
	callID := ToolCallIDFromContext(ctx)
	delivery := SecretDeliveryFromContext(ctx)
	if delivery == "" {
		delivery = r.secretDelivery
	}
	if delivery != SecretDeliveryEnv && delivery != SecretDeliveryStdin {
		err := fmt.Errorf("%w: unsupported secret delivery mode %q", ports.ErrInvalidInput, delivery)
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}

	// 1. Validate script path strictly under scripts/ before touching repos or box.
	scriptPath := strings.TrimSpace(req.ScriptPath)
	if err := validateScriptPath(scriptPath); err != nil {
		r.logEvent(ctx, accountID, botID, runID, req.SkillID, scriptPath, "", -1, 0, "invalid_path")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}
	req.ScriptPath = scriptPath

	skillRef := strings.TrimSpace(req.SkillID)
	if skillRef == "" {
		err := fmt.Errorf("%w: skill_id is required", ports.ErrInvalidInput)
		r.logEvent(ctx, accountID, botID, runID, "", scriptPath, "", -1, 0, "invalid_input")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}

	// 2. Resolve attached skill, manifest.json script spec, runtime, and SHA-256.
	skill, err := r.resolver.ResolveSkill(ctx, botID, skillRef, req.Revision)
	if err != nil {
		r.logEvent(ctx, accountID, botID, runID, skillRef, scriptPath, "", -1, 0, "skill_not_found")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}
	if skill == nil || skill.Manifest == nil {
		r.logEvent(ctx, accountID, botID, runID, skillRef, scriptPath, "", -1, 0, "undeclared_script")
		r.finishSpan(span, ErrUndeclaredScript)
		return ports.SkillScriptResult{}, ErrUndeclaredScript
	}

	scriptSpec, found := findDeclaredScript(skill.Manifest, scriptPath)
	if !found {
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, "", -1, 0, "undeclared_script")
		r.finishSpan(span, ErrUndeclaredScript)
		return ports.SkillScriptResult{}, fmt.Errorf("%w: %q", ErrUndeclaredScript, scriptPath)
	}

	rt := ports.SkillScriptRuntime(scriptSpec.Runtime)
	if !rt.Valid() {
		err := fmt.Errorf("%w: unsupported declared runtime %q", ports.ErrInvalidInput, scriptSpec.Runtime)
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, "", -1, 0, "invalid_runtime")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}
	if req.Runtime != "" && req.Runtime != rt {
		err := fmt.Errorf("%w: requested %q, manifest declares %q", ErrRuntimeMismatch, req.Runtime, rt)
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "runtime_mismatch")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}

	// Validate declared secret allowlist up front before policy/approval prompts.
	if err := validateRequestedSecrets(scriptSpec.Secrets, req.SecretRefs); err != nil {
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "undeclared_secret")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}

	effectiveKind, err := strictestActionKind(scriptSpec.ActionKinds)
	if err != nil {
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "invalid_action_kind")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}

	if skill.ReadScript == nil {
		err := fmt.Errorf("%w: skill %q provides no script content reader", ports.ErrNotFound, skill.ID)
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}
	scriptBytes, expectedSHA, err := skill.ReadScript(ctx, scriptPath)
	if err != nil {
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "script_read_error")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}
	scriptSHA256 := sha256Hex(scriptBytes)
	if expectedSHA != "" && expectedSHA != scriptSHA256 {
		err := fmt.Errorf("%w: script %q digest %s does not match recorded digest %s", ports.ErrDigestMismatch, scriptPath, scriptSHA256, expectedSHA)
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "digest_mismatch")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}

	span.SetAttributes(
		attribute.String("skill.runtime", string(rt)),
		attribute.String("policy.action_kind", string(effectiveKind)),
	)

	// 3. Evaluate sticky per-run taint (POL-TAINT).
	tainted := req.Tainted
	if !tainted && r.taintTracker != nil && runID != "" {
		runTainted, taintErr := r.taintTracker.Tainted(ctx, runID)
		if taintErr != nil {
			r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "taint_error")
			r.finishSpan(span, taintErr)
			return ports.SkillScriptResult{}, taintErr
		}
		tainted = runTainted
	}

	// 4. Inspect digest-pinned consent (`skill_script_approvals`) and revoke any
	// stale-digest approvals for this script path.
	consentStatus, err := r.checkDigestConsent(ctx, accountID, conversationID, skill.ID, scriptPath, rt, scriptSHA256, tainted)
	if err != nil {
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "consent_lookup_error")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}

	// 5. Evaluate policy.Decide (never weakening deny; always escalating unapproved,
	// modified-digest, or tainted runs to human confirmation).
	auditTarget := fmt.Sprintf("skill:%s/%s@%s", skill.ID, scriptPath, shortDigest(scriptSHA256))
	safePolicyArgs, _ := json.Marshal(map[string]string{
		"skill":         skill.Name,
		"skill_id":      skill.ID,
		"script":        scriptPath,
		"runtime":       string(rt),
		"script_sha256": scriptSHA256,
	})
	polReq := ports.PolicyRequest{
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: conversationID,
		RunID:          runID,
		Origin:         runOrigin,
		Mode:           policyMode,
		Tainted:        tainted,
		Call: ports.ToolCall{
			ID:        callID,
			Name:      SkillRunScriptToolName,
			Arguments: safePolicyArgs,
		},
		Kind:   effectiveKind,
		Target: auditTarget,
		Metadata: map[string]string{
			"skill_id":        skill.ID,
			"skill_name":      skill.Name,
			"script_path":     scriptPath,
			"script_sha256":   scriptSHA256,
			"runtime":         string(rt),
			"digest_approved": strconv.FormatBool(consentStatus.Approved),
			"digest_changed":  strconv.FormatBool(consentStatus.DigestChanged),
		},
	}

	decision, err := r.policy.Decide(ctx, polReq)
	if err != nil {
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "policy_error")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}
	if decision.Step == "taint" {
		tainted = true
	}

	if decision.Outcome == ports.PolicyOutcomeDeny {
		if auditErr := r.recordAudit(ctx, AuditRecord{
			AccountID:    accountID,
			BotID:        botID,
			RunID:        runID,
			Actor:        actor,
			Tool:         SkillRunScriptToolName,
			Kind:         effectiveKind,
			Target:       auditTarget,
			RuleID:       decision.RuleID,
			Outcome:      string(ports.PolicyOutcomeDeny),
			Reason:       firstNonEmpty(decision.Reason, "policy_denied"),
			SkillID:      skill.ID,
			ScriptPath:   scriptPath,
			ScriptSHA256: scriptSHA256,
			Runtime:      rt,
			Tainted:      tainted,
			Timestamp:    r.now(),
		}); auditErr != nil {
			r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "audit_unavailable")
			r.finishSpan(span, auditErr)
			return ports.SkillScriptResult{}, auditErr
		}
		denyErr := fmt.Errorf("%w: %s", ErrScriptDenied, firstNonEmpty(decision.Reason, "denied by policy"))
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "policy_denied")
		r.finishSpan(span, denyErr)
		return ports.SkillScriptResult{}, denyErr
	}

	// Determine whether human approval is required: unapproved digest, modified
	// digest, tainted run, or PolicyOutcomeAsk.
	needsApproval := !consentStatus.Approved || tainted || decision.Outcome != ports.PolicyOutcomeAllow
	finalDecision := ports.PolicyOutcomeAllow
	if needsApproval {
		finalDecision = ports.PolicyOutcomeAsk
		reason := resolveConsentReason(consentStatus, tainted, decision.Outcome)

		// Fail-closed pre-prompt audit row for the ask escalation.
		if auditErr := r.recordAudit(ctx, AuditRecord{
			AccountID:    accountID,
			BotID:        botID,
			RunID:        runID,
			Actor:        actor,
			Tool:         SkillRunScriptToolName,
			Kind:         effectiveKind,
			Target:       auditTarget,
			RuleID:       decision.RuleID,
			Outcome:      string(ports.PolicyOutcomeAsk),
			Reason:       string(reason),
			SkillID:      skill.ID,
			ScriptPath:   scriptPath,
			ScriptSHA256: scriptSHA256,
			Runtime:      rt,
			Tainted:      tainted,
			Timestamp:    r.now(),
		}); auditErr != nil {
			r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "audit_unavailable")
			r.finishSpan(span, auditErr)
			return ports.SkillScriptResult{}, auditErr
		}

		_, apprErr := r.awaitDigestApproval(ctx, consentCardInput{
			AccountID:      accountID,
			BotID:          botID,
			ConversationID: conversationID,
			RunID:          runID,
			CallID:         callID,
			SkillID:        skill.ID,
			SkillName:      skill.Name,
			ScriptPath:     scriptPath,
			Runtime:        rt,
			ScriptSHA256:   scriptSHA256,
			EffectiveKind:  effectiveKind,
			ActionKinds:    scriptSpec.ActionKinds,
			SecretNames:    effectiveSecretNames(scriptSpec.Secrets, req.SecretRefs),
			Reason:         reason,
			PolicyDecision: decision,
			Tainted:        tainted,
			ConsentStatus:  consentStatus,
		})
		if apprErr != nil {
			outcomeLabel := "approval_denied"
			if errors.Is(apprErr, ErrUntrustedApproval) {
				outcomeLabel = "untrusted_approval"
			} else if errors.Is(apprErr, context.Canceled) || errors.Is(apprErr, context.DeadlineExceeded) {
				outcomeLabel = "approval_canceled"
			}
			_ = r.recordAudit(ctx, AuditRecord{
				AccountID:    accountID,
				BotID:        botID,
				RunID:        runID,
				Actor:        actor,
				Tool:         SkillRunScriptToolName,
				Kind:         effectiveKind,
				Target:       auditTarget,
				RuleID:       decision.RuleID,
				Outcome:      string(ports.PolicyOutcomeDeny),
				Reason:       outcomeLabel,
				SkillID:      skill.ID,
				ScriptPath:   scriptPath,
				ScriptSHA256: scriptSHA256,
				Runtime:      rt,
				Tainted:      tainted,
				Timestamp:    r.now(),
			})
			r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, outcomeLabel)
			r.finishSpan(span, apprErr)
			return ports.SkillScriptResult{}, apprErr
		}
	}

	// 6. Mandatory fail-closed pre-dispatch audit row BEFORE secret resolution or
	// sandbox dispatch (POL-AUDIT).
	if auditErr := r.recordAudit(ctx, AuditRecord{
		AccountID:    accountID,
		BotID:        botID,
		RunID:        runID,
		Actor:        actor,
		Tool:         SkillRunScriptToolName,
		Kind:         effectiveKind,
		Target:       auditTarget,
		RuleID:       decision.RuleID,
		Outcome:      string(ports.PolicyOutcomeAllow),
		Reason:       firstNonEmpty(decision.Reason, "approved_skill_script"),
		SkillID:      skill.ID,
		ScriptPath:   scriptPath,
		ScriptSHA256: scriptSHA256,
		Runtime:      rt,
		Tainted:      tainted,
		Timestamp:    r.now(),
	}); auditErr != nil {
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "audit_unavailable")
		r.finishSpan(span, auditErr)
		return ports.SkillScriptResult{}, auditErr
	}

	// 7. Resolve declared secrets[] via internal/vault (env or stdin only, never argv)
	// and register every secret value in the live SecretScrubber.
	secrets, err := r.resolveDeclaredSecrets(
		ctx,
		accountID, botID, conversationID, runID, runOrigin, actor,
		policyMode, effectiveKind, tainted,
		skill, scriptSpec, req.SecretRefs, req.Stdin, delivery, OriginFromContext(ctx),
	)
	if err != nil {
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), -1, 0, "vault_error")
		r.finishSpan(span, err)
		return ports.SkillScriptResult{}, err
	}

	// 8. Execute inside companion ports.Box.Exec or Linux bubblewrap host sandbox.
	timeout := r.effectiveTimeout(scriptSpec.TimeoutSec, req.Timeout)
	var result ports.SkillScriptResult
	if r.box != nil {
		result, err = r.execInBox(ctx, r.box, skill, scriptSpec, req, rt, scriptSHA256, timeout, secrets)
	} else {
		result, err = r.execOnHost(ctx, skill, scriptSpec, req, rt, scriptSHA256, timeout, secrets)
	}
	if err != nil {
		safeErr := secrets.scrubber.ScrubError(err)
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), result.ExitCode, result.Duration.Milliseconds(), "exec_error")
		r.finishSpan(span, safeErr)
		return result, safeErr
	}

	// 9. Emit skill.script.executed AsyncAPI event (metadata only, zero secrets/stdout).
	ev := &gen.SkillScriptExecutedEvent{
		SkillID:      secrets.scrubber.ScrubString(skill.ID),
		ScriptPath:   secrets.scrubber.ScrubString(scriptPath),
		ScriptSha256: scriptSHA256,
		Runtime:      string(rt),
		ExitCode:     int32(result.ExitCode),
		DurationMs:   result.Duration.Milliseconds(),
		Decision:     string(finalDecision),
		OutputSHA:    result.OutputSHA,
	}
	if result.TimedOut {
		v := true
		ev.TimedOut = &v
	}
	if result.Truncated {
		v := true
		ev.Truncated = &v
	}
	if emitErr := r.emitExecutedEvent(ctx, accountID, botID, conversationID, runID, ev); emitErr != nil {
		r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), result.ExitCode, result.Duration.Milliseconds(), "event_emit_error")
	}

	outcome := "ok"
	if result.TimedOut {
		outcome = "timed_out"
	} else if result.ExitCode != 0 {
		outcome = "nonzero_exit"
	}
	r.logEvent(ctx, accountID, botID, runID, skill.ID, scriptPath, string(rt), result.ExitCode, result.Duration.Milliseconds(), outcome)
	return result, nil
}

// --- Built-in tool spec & loop.ToolRegistry integration ---

// SkillRunScriptToolSpec returns the canonical ports.ToolSpec for `skill_run_script`.
func SkillRunScriptToolSpec() ports.ToolSpec {
	return ports.ToolSpec{
		Name:        SkillRunScriptToolName,
		Description: "Run an approved Python 3 or Bash script declared in an attached skill's manifest.json inside the bot's sandbox.",
		InputSchema: slices.Clone(skillRunScriptInputSchema),
	}
}

type skillRunScriptToolArgs struct {
	Skill      string   `json:"skill"`
	Script     string   `json:"script"`
	Args       []string `json:"args,omitempty"`
	Stdin      string   `json:"stdin,omitempty"`
	TimeoutSec int      `json:"timeout_sec,omitempty"`
}

type skillRunScriptToolOutput struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Duration  int64  `json:"duration_ms"`
	TimedOut  bool   `json:"timed_out,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	OutputSHA string `json:"output_sha,omitempty"`
}

// ToolHandler returns a loop.ToolHandler executing `skill_run_script(skill, script, args[], stdin?)`.
func (r *Runner) ToolHandler() loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args skillRunScriptToolArgs
		trimmed := strings.TrimSpace(string(tc.Call.Arguments))
		if trimmed == "" || trimmed == "null" {
			err := fmt.Errorf("%w: skill and script are required", ports.ErrInvalidInput)
			return loop.ToolResult{
				Content: "invalid arguments: skill and script are required",
				IsError: true,
				Summary: "skill_run_script missing arguments",
			}, err
		}
		dec := json.NewDecoder(bytes.NewReader([]byte(trimmed)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			wrapErr := fmt.Errorf("%w: decode skill_run_script arguments: %v", ports.ErrInvalidInput, err)
			return loop.ToolResult{
				Content: "invalid arguments for skill_run_script",
				IsError: true,
				Summary: "skill_run_script invalid arguments",
			}, wrapErr
		}
		var trailing struct{}
		if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
			wrapErr := fmt.Errorf("%w: trailing JSON tokens in skill_run_script arguments", ports.ErrInvalidInput)
			return loop.ToolResult{
				Content: "invalid arguments for skill_run_script",
				IsError: true,
				Summary: "skill_run_script invalid arguments",
			}, wrapErr
		}
		if args.TimeoutSec < 0 {
			err := fmt.Errorf("%w: timeout_sec must be positive", ports.ErrInvalidInput)
			return loop.ToolResult{
				Content: "invalid arguments: timeout_sec must be positive",
				IsError: true,
				Summary: "skill_run_script invalid timeout",
			}, err
		}

		runCtx := ctx
		if tc.AccountID != "" {
			runCtx = ports.WithAccount(runCtx, tc.AccountID)
		}
		if tc.ConversationID != "" {
			runCtx = WithConversationID(runCtx, tc.ConversationID)
		}
		if tc.Origin != "" {
			runCtx = WithRunOrigin(runCtx, tc.Origin)
		}
		if tc.Call.ID != "" {
			runCtx = WithToolCallID(runCtx, tc.Call.ID)
		}

		req := ports.SkillScriptRequest{
			AccountID:  tc.AccountID,
			BotID:      tc.BotID,
			RunID:      tc.RunID,
			SkillID:    strings.TrimSpace(args.Skill),
			ScriptPath: strings.TrimSpace(args.Script),
			Args:       args.Args,
		}
		if args.Stdin != "" {
			req.Stdin = []byte(args.Stdin)
		}
		if args.TimeoutSec > 0 {
			req.Timeout = time.Duration(args.TimeoutSec) * time.Second
		}

		res, err := r.RunScript(runCtx, req)
		if err != nil {
			msg := err.Error()
			if r.scrubber != nil {
				msg = r.scrubber.ScrubString(msg)
			}
			return loop.ToolResult{
				Content: msg,
				IsError: true,
				Summary: "skill_run_script failed",
			}, err
		}

		payload, _ := json.Marshal(skillRunScriptToolOutput{
			ExitCode:  res.ExitCode,
			Stdout:    res.Stdout,
			Stderr:    res.Stderr,
			Duration:  res.Duration.Milliseconds(),
			TimedOut:  res.TimedOut,
			Truncated: res.Truncated,
			OutputSHA: res.OutputSHA,
		})
		summary := fmt.Sprintf("skill_run_script %s exited %d", req.ScriptPath, res.ExitCode)
		if res.TimedOut {
			summary = fmt.Sprintf("skill_run_script %s timed out", req.ScriptPath)
		}
		return loop.ToolResult{
			Content: string(payload),
			IsError: res.ExitCode != 0 || res.TimedOut,
			Summary: summary,
			Metadata: map[string]string{
				"skill":       req.SkillID,
				"script_path": req.ScriptPath,
				"exit_code":   strconv.Itoa(res.ExitCode),
				"output_sha":  res.OutputSHA,
			},
		}, nil
	}
}

// RegisterTool registers `skill_run_script` on reg under ToolClassSkill / ActionKindExec.
func (r *Runner) RegisterTool(reg *loop.ToolRegistry) error {
	if r == nil {
		return fmt.Errorf("%w: skill script runner is nil", ports.ErrInvalidInput)
	}
	if reg == nil {
		return fmt.Errorf("%w: tool registry is nil", ports.ErrInvalidInput)
	}
	spec := SkillRunScriptToolSpec()
	return reg.Register(
		spec.Name,
		r.ToolHandler(),
		&ports.ToolAnnotations{ReadOnlyHint: false},
		loop.WithDescription(spec.Description),
		loop.WithInputSchema(spec.InputSchema),
		loop.WithClass(loop.ToolClassSkill),
		loop.WithActionKind(ports.ActionKindExec),
	)
}

// --- Helpers ---

func validateScriptPath(scriptPath string) error {
	if err := ports.ValidateSkillFilePath(scriptPath); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrPathEscape, err)
	}
	if !strings.HasPrefix(scriptPath, "scripts/") {
		return fmt.Errorf("%w: skill script path %q must reside under scripts/", ports.ErrPathEscape, scriptPath)
	}
	return nil
}

func findDeclaredScript(m *loader.Manifest, scriptPath string) (loader.ScriptSpec, bool) {
	if m == nil {
		return loader.ScriptSpec{}, false
	}
	for _, sc := range m.Scripts {
		if sc.Path == scriptPath {
			return sc, true
		}
	}
	return loader.ScriptSpec{}, false
}

func validateRequestedSecrets(declared, requested []string) error {
	if len(requested) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(declared))
	for _, raw := range declared {
		if s := strings.TrimSpace(raw); s != "" {
			allowed[s] = struct{}{}
		}
	}
	for _, raw := range requested {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, ok := allowed[s]; !ok {
			return fmt.Errorf("%w: secret %q is not declared in manifest.json scripts[].secrets", ErrUndeclaredSecret, s)
		}
	}
	return nil
}

func effectiveSecretNames(declared, requested []string) []string {
	if len(requested) > 0 {
		return normalizeSortedUnique(requested)
	}
	return normalizeSortedUnique(declared)
}

var actionKindSeverity = map[ports.ActionKind]int{
	ports.ActionKindRead:             1,
	ports.ActionKindChange:           2,
	ports.ActionKindExec:             3,
	ports.ActionKindSend:             4,
	ports.ActionKindShare:            5,
	ports.ActionKindPublish:          6,
	ports.ActionKindDelete:           7,
	ports.ActionKindAccountSetting:   8,
	ports.ActionKindCredentialChange: 9,
	ports.ActionKindPay:              10,
}

func strictestActionKind(declared []string) (ports.ActionKind, error) {
	best := ports.ActionKindExec
	bestRank := actionKindSeverity[best]
	for _, raw := range declared {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		k := ports.ActionKind(trimmed)
		if !kinds.Valid(k) {
			return "", fmt.Errorf("%w: unknown declared action kind %q", ports.ErrInvalidInput, trimmed)
		}
		if rank := actionKindSeverity[k]; rank > bestRank {
			best = k
			bestRank = rank
		}
	}
	return best, nil
}

func (r *Runner) effectiveTimeout(manifestSec int, reqTimeout time.Duration) time.Duration {
	t := r.defaultTimeout
	if manifestSec > 0 {
		t = time.Duration(manifestSec) * time.Second
	}
	if reqTimeout > 0 {
		if manifestSec <= 0 || reqTimeout < t {
			t = reqTimeout
		}
	}
	if t <= 0 {
		t = DefaultTimeout
	}
	if t > r.maxTimeout {
		t = r.maxTimeout
	}
	return t
}

func (r *Runner) recordAudit(ctx context.Context, rec AuditRecord) error {
	if r.audit == nil {
		return ErrAuditRequired
	}
	if err := r.audit.Record(ctx, rec); err != nil {
		if errors.Is(err, audit.ErrAuditUnavailable) {
			return err
		}
		return &audit.UnavailableError{Cause: err}
	}
	return nil
}

func (r *Runner) emitExecutedEvent(ctx context.Context, accountID, botID, conversationID, runID string, ev *gen.SkillScriptExecutedEvent) error {
	var firstErr error
	if r.events != nil {
		if err := r.events.EmitScriptExecuted(ctx, accountID, botID, conversationID, runID, ev); err != nil {
			firstErr = err
		}
	}
	if r.bus != nil {
		env := gen.EventEnvelope{
			Type:           ev.Type(),
			AccountID:      accountID,
			BotID:          botID,
			ConversationID: conversationID,
			RunID:          runID,
			At:             r.now(),
		}
		if wire, err := gen.EncodeEventEnvelope(env, ev); err == nil {
			if pubErr := r.bus.Publish(ctx, string(gen.EventTypeSkillScriptExecuted), wire); pubErr != nil && firstErr == nil {
				firstErr = pubErr
			}
		} else if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (r *Runner) logEvent(
	ctx context.Context,
	accountID, botID, runID, skillID, scriptPath, runtimeName string,
	exitCode int,
	durationMs int64,
	outcome string,
) {
	if r.logger == nil {
		return
	}
	r.logger.InfoContext(ctx, LogEvent,
		slog.String("service", serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("skill_id", skillID),
		slog.String("script_path", scriptPath),
		slog.String("runtime", runtimeName),
		slog.Int("exit_code", exitCode),
		slog.Int64("duration_ms", durationMs),
		slog.String("outcome", outcome),
	)
}

func (r *Runner) finishSpan(span trace.Span, err error) {
	if err != nil {
		span.SetStatus(codes.Error, "skill_script_failed")
	}
}

func (r *Runner) now() time.Time {
	if r.clock != nil {
		return r.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

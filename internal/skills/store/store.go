// Package store implements HUGO's versioned skill store: create, update,
// delete, revision history, canonical bundle digests, deterministic rollback,
// sync events (`skill.saved`, `config.changed`), cloud-to-bot command appliers,
// and the content-hash-bound `skill_save` bot tool (ticket SKL-STORE,
// docs/spec/EXTENSIONS.md, docs/spec/DESIGN.md §11).
package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for SKL-STORE.
	LogEvent = "skl.skl_store"

	// Remote command types handled by SKL-STORE command appliers.
	CmdSkillCreate   = "skill.create"
	CmdSkillUpdate   = "skill.update"
	CmdSkillDelete   = "skill.delete"
	CmdSkillRollback = "skill.rollback"

	bundleManifestVersion   = 1
	bundleManifestMediaType = "application/vnd.hugo.skill-bundle+json"
	blobRefPrefix           = "blob:"
	ulidMaxLen              = 26
)

var (
	// ErrDigestMismatch indicates the proposed or card-bound skill digest differs
	// from the actual skill content being saved or loaded.
	ErrDigestMismatch = fmt.Errorf("%w: skill content digest mismatch", ports.ErrConflict)

	// ErrApprovalRequired indicates a bot-authored skill save was attempted without
	// an approval workflow or verified human approval card.
	ErrApprovalRequired = errors.New("skills store: human approval card is required")

	// ErrApprovalDenied indicates the person denied the skill_save approval card.
	ErrApprovalDenied = errors.New("skills store: skill save denied")

	// ErrPolicyDenied indicates the policy engine denied the skill mutation.
	ErrPolicyDenied = errors.New("skills store: skill mutation denied by policy")

	// ErrUntrustedApprover indicates an untrusted actor (bot, page, email, MCP,
	// routine, webhook, file, or system) attempted to approve a skill save.
	ErrUntrustedApprover = errors.New("skills store: untrusted actor cannot approve skill save")

	// ErrSecretInSkill indicates skill files contain raw secret material.
	ErrSecretInSkill = fmt.Errorf("%w: skill content must not contain secrets", ports.ErrInvalidInput)
)

// EventSink appends generated AsyncAPI events inside the active transaction
// (satisfied by *eventlog.Log and test doubles).
type EventSink interface {
	Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error)
}

// AuditRecorder persists hash-chained audit rows before side effects
// (satisfied by *audit.Recorder and test doubles).
type AuditRecorder interface {
	Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error)
}

// skillScriptApprovalDeleter is optionally implemented by SkillScriptApprovalRepo
// backends (such as *capabilities.SkillScriptApprovalRepo) to remove dependent
// script approval rows before deleting a skill under FK constraints.
type skillScriptApprovalDeleter interface {
	Delete(ctx context.Context, id string) error
}

// Config configures a Store.
type Config struct {
	// Skills persists current skill rows (required). When it also implements
	// ports.VersionedRepo[mcpskills.Skill], updates use PutIfVersion CAS.
	Skills ports.SkillRepo[mcpskills.Skill]
	// Revisions persists immutable per-revision rows keyed by "<skill_id>:<revision>" (required).
	Revisions ports.Repo[mcpskills.SkillRevision]
	// Blobs stores content-addressed skill files and bundle manifests (required).
	Blobs ports.Blobs
	// SkillFiles optionally persists per-file rows into skill_files (0009_capabilities).
	SkillFiles ports.SkillFileRepo
	// ScriptApprovals optionally revokes digest-pinned script approvals when scripts change (D-041).
	ScriptApprovals ports.SkillScriptApprovalRepo
	// Tx optionally wraps DB writes and outbox events in one atomic transaction.
	Tx ports.Tx
	// Events optionally appends skill.saved and config.changed AsyncAPI events.
	Events EventSink
	// Audit optionally writes a fail-closed hash-chained audit row before every mutation.
	Audit AuditRecorder
	// Index optionally holds the default live progressive-disclosure index updated on writes.
	Index *loader.Index
	// IndexForBot optionally resolves a bot-specific *loader.Index by bot ID.
	IndexForBot func(botID string) *loader.Index
	// Clock overrides wall time (defaults to ports.RealClock{}).
	Clock ports.Clock
	// Telemetry wires logger and tracer from initialized telemetry.Providers.
	Telemetry *telemetry.Providers
	// Logger overrides the structured logger for skl.skl_store events.
	Logger *slog.Logger
	// Tracer overrides the OpenTelemetry tracer.
	Tracer trace.Tracer
	// KnownSecrets registers additional runtime secret values to guard against
	// leaking into logs, audit rows, or skill files.
	KnownSecrets []string
}

// SavedSkill combines the persisted skill row, its revision row, the validated
// loader.Skill projection, and the canonical bundle files.
type SavedSkill struct {
	Skill    mcpskills.Skill
	Revision mcpskills.SkillRevision
	Loaded   *loader.Skill
	Files    []loader.InputFile
}

// CreateRequest creates revision 1 of a new skill.
type CreateRequest struct {
	ID             string
	BotID          *string
	Source         loader.Source
	Scope          loader.Scope
	Enabled        *bool
	Files          []loader.InputFile
	Author         string
	RunID          string
	ConversationID string
	ExpectedDigest string
	IdempotencyKey string
}

// UpdateRequest writes the next monotonic revision of an existing skill.
type UpdateRequest struct {
	SkillID        string
	Source         loader.Source
	Enabled        *bool
	Files          []loader.InputFile
	BaseRevision   int
	Author         string
	RunID          string
	ConversationID string
	ExpectedDigest string
	IdempotencyKey string
}

// DeleteRequest removes a skill and its revision rows within the caller's tenant.
type DeleteRequest struct {
	SkillID        string
	Author         string
	RunID          string
	ConversationID string
	IdempotencyKey string
}

// RollbackRequest restores a previous revision's exact bundle as a new monotonic revision.
type RollbackRequest struct {
	SkillID        string
	TargetRevision int
	BaseRevision   int
	Author         string
	RunID          string
	ConversationID string
	IdempotencyKey string
}

// RevisionDiff summarizes deterministic file and metadata differences between two revisions.
type RevisionDiff struct {
	SkillID         string   `json:"skill_id"`
	FromRevision    int      `json:"from_revision"`
	ToRevision      int      `json:"to_revision"`
	FromDigest      string   `json:"from_digest"`
	ToDigest        string   `json:"to_digest"`
	FromDescription string   `json:"from_description"`
	ToDescription   string   `json:"to_description"`
	Added           []string `json:"added,omitempty"`
	Removed         []string `json:"removed,omitempty"`
	Modified        []string `json:"modified,omitempty"`
	Unchanged       []string `json:"unchanged,omitempty"`
}

type bundleManifest struct {
	Version int                  `json:"version"`
	Digest  string               `json:"digest"`
	Files   []bundleManifestFile `json:"files"`
}

type bundleManifestFile struct {
	Path        string `json:"path"`
	BlobSHA     string `json:"blob_sha"`
	SHA256      string `json:"sha256"`
	Mode        uint32 `json:"mode"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	Executable  bool   `json:"executable"`
}

type idemKey struct {
	accountID string
	op        string
	key       string
}

type storeIdemEntry struct {
	payloadHash string
	saved       *SavedSkill
	deleted     bool
}

type cmdIdemEntry struct {
	payloadHash string
	result      ports.CommandResult
}

// Store manages versioned skill bundles, revision history, rollback, live
// progressive-disclosure index updates, sync events, and command appliers.
type Store struct {
	skills          ports.SkillRepo[mcpskills.Skill]
	revisions       ports.Repo[mcpskills.SkillRevision]
	blobs           ports.Blobs
	skillFiles      ports.SkillFileRepo
	scriptApprovals ports.SkillScriptApprovalRepo
	tx              ports.Tx
	events          EventSink
	audit           AuditRecorder
	defaultIndex    *loader.Index
	indexForBot     func(botID string) *loader.Index
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
	knownSecrets    []string

	mu         sync.Mutex
	skillLocks map[string]*sync.Mutex
	idem       map[idemKey]storeIdemEntry
	cmdIdem    map[idemKey]cmdIdemEntry
}

// New constructs a validated Store from cfg.
func New(cfg Config) (*Store, error) {
	if cfg.Skills == nil {
		return nil, fmt.Errorf("%w: skills repository is required", ports.ErrInvalidInput)
	}
	if cfg.Revisions == nil {
		return nil, fmt.Errorf("%w: skill revisions repository is required", ports.ErrInvalidInput)
	}
	if cfg.Blobs == nil {
		return nil, fmt.Errorf("%w: blob store is required", ports.ErrInvalidInput)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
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
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer(telemetry.InstrumentationName)
	}

	return &Store{
		skills:          cfg.Skills,
		revisions:       cfg.Revisions,
		blobs:           cfg.Blobs,
		skillFiles:      cfg.SkillFiles,
		scriptApprovals: cfg.ScriptApprovals,
		tx:              cfg.Tx,
		events:          cfg.Events,
		audit:           cfg.Audit,
		defaultIndex:    cfg.Index,
		indexForBot:     cfg.IndexForBot,
		clock:           clock,
		logger:          logger,
		tracer:          tracer,
		knownSecrets:    slices.Clone(cfg.KnownSecrets),
		skillLocks:      make(map[string]*sync.Mutex),
		idem:            make(map[idemKey]storeIdemEntry),
		cmdIdem:         make(map[idemKey]cmdIdemEntry),
	}, nil
}

// Create validates a new skill bundle, stores its blobs, writes revision 1
// atomically with sync events and pre-effect audit row, and updates the live index.
func (s *Store) Create(ctx context.Context, req CreateRequest) (*SavedSkill, error) {
	ctx, span := s.tracer.Start(ctx, "skills.store.create")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}

	id := strings.TrimSpace(req.ID)
	if id != "" && len(id) > ulidMaxLen {
		return nil, fmt.Errorf("%w: skill id exceeds %d characters", ports.ErrInvalidInput, ulidMaxLen)
	}
	botID := trimPtr(req.BotID)
	if botID != nil && len(*botID) > ulidMaxLen {
		return nil, fmt.Errorf("%w: bot_id exceeds %d characters", ports.ErrInvalidInput, ulidMaxLen)
	}

	source := req.Source
	if source == "" {
		source = loader.SourceAuthored
	}
	if !source.Valid() {
		return nil, fmt.Errorf("%w: %q", loader.ErrInvalidSource, source)
	}
	scope := req.Scope
	if scope == "" {
		if botID != nil {
			scope = loader.ScopeBot
		} else {
			scope = loader.ScopeAccount
		}
	}
	if !scope.Valid() {
		return nil, fmt.Errorf("%w: %q", loader.ErrInvalidScope, scope)
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	author := normalizeAuthor(req.Author)

	files, err := canonicalizeInputFiles(req.Files)
	if err != nil {
		return nil, err
	}
	loaded, err := loader.LoadFiles(folderLabel(id, files), files,
		loader.WithContext(ctx),
		loader.WithSource(source),
		loader.WithScope(scope),
		loader.WithRevision(1),
	)
	if err != nil {
		return nil, err
	}
	if err := verifyExpectedDigest(req.ExpectedDigest, loaded.Digest); err != nil {
		s.logEvent(ctx, acct, deref(botID), req.RunID, "digest_mismatch", "create", id, loaded.Name, 1, loaded.Digest)
		return nil, err
	}

	idemHash := hashCreatePayload(id, deref(botID), source, scope, enabled, author, loaded.Digest)
	if cached, hit, conflict := s.checkIdempotency(acct, "create", req.IdempotencyKey, idemHash); conflict {
		return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
	} else if hit {
		return cloneSavedSkill(cached.saved), nil
	}

	if id == "" {
		id = mcpskills.NewULID()
	}

	lock := s.lockForSkill(acct, id)
	lock.Lock()
	defer lock.Unlock()

	// Re-check idempotency after acquiring lock in case a duplicate raced.
	if cached, hit, conflict := s.checkIdempotency(acct, "create", req.IdempotencyKey, idemHash); conflict {
		return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
	} else if hit {
		return cloneSavedSkill(cached.saved), nil
	}

	// Refuse duplicate ID on create.
	if _, getErr := s.skills.Get(ctx, id); getErr == nil {
		return nil, fmt.Errorf("%w: skill %q already exists", ports.ErrConflict, id)
	} else if !errors.Is(getErr, ports.ErrNotFound) {
		return nil, getErr
	}

	// Audit row FIRST (fail-closed) before any blob or state write.
	if err := s.recordAudit(ctx, audit.Entry{
		AccountID: acct,
		Actor:     author,
		BotID:     deref(botID),
		RunID:     strings.TrimSpace(req.RunID),
		Tool:      "skill_create",
		Kind:      ports.ActionKindChange,
		Target:    auditTarget(loaded.Name, id, 1, loaded.Digest),
		Outcome:   "allow",
		Secrets:   s.knownSecrets,
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "audit_unavailable")
		s.logEvent(ctx, acct, deref(botID), req.RunID, "audit_unavailable", "create", id, loaded.Name, 1, loaded.Digest)
		return nil, err
	}

	now := s.clock.Now().UTC()
	contentRef, manifestFiles, err := s.persistBundleBlobs(ctx, loaded, files)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "blob_put_failed")
		return nil, err
	}

	skillRow := mcpskills.Skill{
		ID:          id,
		AccountID:   acct,
		BotID:       botID,
		Name:        loaded.Name,
		Description: loaded.Description,
		Source:      string(source),
		Revision:    1,
		Digest:      loaded.Digest,
		ContentRef:  contentRef,
		Enabled:     enabled,
	}
	revRow := mcpskills.SkillRevision{
		SkillID:    id,
		Revision:   1,
		AccountID:  acct,
		Digest:     loaded.Digest,
		ContentRef: contentRef,
		Author:     author,
		CreatedAt:  now,
	}

	err = s.runInTx(ctx, func(txCtx context.Context) error {
		if vr, ok := s.skills.(ports.VersionedRepo[mcpskills.Skill]); ok {
			if err := vr.PutIfVersion(txCtx, skillRow, 0); err != nil {
				return err
			}
		} else if err := s.skills.Put(txCtx, skillRow); err != nil {
			return err
		}
		if err := s.revisions.Put(txCtx, revRow); err != nil {
			return err
		}
		return s.emitSaveEvents(txCtx, skillRow, 0, author, "create", req.ConversationID, req.RunID)
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_failed")
		s.logEvent(ctx, acct, deref(botID), req.RunID, "error", "create", id, loaded.Name, 1, loaded.Digest)
		return nil, err
	}
	if err := s.persistSkillFiles(ctx, acct, id, 1, manifestFiles, now); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "skill_files_failed")
		s.logEvent(ctx, acct, deref(botID), req.RunID, "error", "create", id, loaded.Name, 1, loaded.Digest)
		return nil, err
	}

	s.applyIndexUpdate(deref(botID), "", skillRow.Enabled, loaded)

	saved := &SavedSkill{
		Skill:    skillRow,
		Revision: revRow,
		Loaded:   loaded,
		Files:    cloneInputFiles(files),
	}
	s.recordIdempotency(acct, "create", req.IdempotencyKey, storeIdemEntry{
		payloadHash: idemHash,
		saved:       cloneSavedSkill(saved),
	})
	span.SetAttributes(attribute.Int("skill.revision", 1))
	s.logEvent(ctx, acct, deref(botID), req.RunID, "ok", "create", id, loaded.Name, 1, loaded.Digest)
	return saved, nil
}

// Update validates new bundle files, checks optional baseRevision and expectedDigest,
// records the audit row before effect, atomically increments revision + writes
// skill_revisions + sync events, revokes invalidated script approvals, and updates
// the bot's live index.
func (s *Store) Update(ctx context.Context, req UpdateRequest) (*SavedSkill, error) {
	ctx, span := s.tracer.Start(ctx, "skills.store.update")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	skillID := strings.TrimSpace(req.SkillID)
	if skillID == "" || len(skillID) > ulidMaxLen {
		return nil, fmt.Errorf("%w: skill_id is required", ports.ErrInvalidInput)
	}
	if req.BaseRevision < 0 {
		return nil, fmt.Errorf("%w: base_revision must be non-negative", ports.ErrInvalidInput)
	}

	files, err := canonicalizeInputFiles(req.Files)
	if err != nil {
		return nil, err
	}

	lock := s.lockForSkill(acct, skillID)
	lock.Lock()
	defer lock.Unlock()

	existing, err := s.skills.Get(ctx, skillID)
	if err != nil {
		return nil, err
	}
	if existing.AccountID != "" && existing.AccountID != acct {
		return nil, ports.ErrNotFound
	}

	source := req.Source
	if source == "" {
		source = loader.Source(existing.Source)
	}
	if !source.Valid() {
		return nil, fmt.Errorf("%w: %q", loader.ErrInvalidSource, source)
	}
	scope := loader.ScopeAccount
	if existing.BotID != nil && *existing.BotID != "" {
		scope = loader.ScopeBot
	}
	enabled := existing.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	author := normalizeAuthor(req.Author)

	// Validate candidate bundle before checking idempotency/digest so invalid bundles fail consistently.
	nextRev := existing.Revision + 1
	loaded, err := loader.LoadFiles(folderLabel(skillID, files), files,
		loader.WithContext(ctx),
		loader.WithSource(source),
		loader.WithScope(scope),
		loader.WithRevision(nextRev),
	)
	if err != nil {
		return nil, err
	}
	if err := verifyExpectedDigest(req.ExpectedDigest, loaded.Digest); err != nil {
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "digest_mismatch", "update", skillID, loaded.Name, nextRev, loaded.Digest)
		return nil, err
	}

	idemHash := hashUpdatePayload(skillID, req.BaseRevision, source, enabled, author, loaded.Digest)
	if cached, hit, conflict := s.checkIdempotency(acct, "update", req.IdempotencyKey, idemHash); conflict {
		return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
	} else if hit {
		return cloneSavedSkill(cached.saved), nil
	}

	if req.BaseRevision > 0 && existing.Revision != req.BaseRevision {
		return nil, fmt.Errorf("%w: skill %q revision mismatch (expected %d, current %d)", ports.ErrConflict, skillID, req.BaseRevision, existing.Revision)
	}

	// Audit row FIRST (fail-closed) before any blob or state write.
	if err := s.recordAudit(ctx, audit.Entry{
		AccountID: acct,
		Actor:     author,
		BotID:     deref(existing.BotID),
		RunID:     strings.TrimSpace(req.RunID),
		Tool:      "skill_update",
		Kind:      ports.ActionKindChange,
		Target:    auditTarget(loaded.Name, skillID, nextRev, loaded.Digest),
		Outcome:   "allow",
		Secrets:   s.knownSecrets,
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "audit_unavailable")
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "audit_unavailable", "update", skillID, loaded.Name, nextRev, loaded.Digest)
		return nil, err
	}

	now := s.clock.Now().UTC()
	contentRef, manifestFiles, err := s.persistBundleBlobs(ctx, loaded, files)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "blob_put_failed")
		return nil, err
	}

	updatedRow := mcpskills.Skill{
		ID:          existing.ID,
		AccountID:   acct,
		BotID:       trimPtr(existing.BotID),
		Name:        loaded.Name,
		Description: loaded.Description,
		Source:      string(source),
		Revision:    nextRev,
		Digest:      loaded.Digest,
		ContentRef:  contentRef,
		Enabled:     enabled,
	}
	revRow := mcpskills.SkillRevision{
		SkillID:    existing.ID,
		Revision:   nextRev,
		AccountID:  acct,
		Digest:     loaded.Digest,
		ContentRef: contentRef,
		Author:     author,
		CreatedAt:  now,
	}

	err = s.runInTx(ctx, func(txCtx context.Context) error {
		if vr, ok := s.skills.(ports.VersionedRepo[mcpskills.Skill]); ok {
			if err := vr.PutIfVersion(txCtx, updatedRow, int64(existing.Revision)); err != nil {
				return err
			}
		} else if err := s.skills.Put(txCtx, updatedRow); err != nil {
			return err
		}
		if err := s.revisions.Put(txCtx, revRow); err != nil {
			return err
		}
		return s.emitSaveEvents(txCtx, updatedRow, existing.Revision, author, "update", req.ConversationID, req.RunID)
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_failed")
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "error", "update", skillID, loaded.Name, nextRev, loaded.Digest)
		return nil, err
	}
	if err := s.persistSkillFiles(ctx, acct, existing.ID, nextRev, manifestFiles, now); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "skill_files_failed")
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "error", "update", skillID, loaded.Name, nextRev, loaded.Digest)
		return nil, err
	}
	if err := s.revokeStaleScriptApprovals(ctx, existing.ID, loaded, now); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "script_approval_revoke_failed")
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "error", "update", skillID, loaded.Name, nextRev, loaded.Digest)
		return nil, err
	}

	s.applyIndexUpdate(deref(updatedRow.BotID), existing.Name, updatedRow.Enabled, loaded)

	saved := &SavedSkill{
		Skill:    updatedRow,
		Revision: revRow,
		Loaded:   loaded,
		Files:    cloneInputFiles(files),
	}
	s.recordIdempotency(acct, "update", req.IdempotencyKey, storeIdemEntry{
		payloadHash: idemHash,
		saved:       cloneSavedSkill(saved),
	})
	span.SetAttributes(attribute.Int("skill.revision", nextRev))
	s.logEvent(ctx, acct, deref(updatedRow.BotID), req.RunID, "ok", "update", skillID, loaded.Name, nextRev, loaded.Digest)
	return saved, nil
}

// Rollback deterministically restores targetRevision's exact validated bundle as
// a new monotonic revision (current + 1), preserving full revision history,
// writing an audit row first, revoking invalidated script approvals, emitting
// sync events, and updating the bot's live index.
func (s *Store) Rollback(ctx context.Context, req RollbackRequest) (*SavedSkill, error) {
	ctx, span := s.tracer.Start(ctx, "skills.store.rollback")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	skillID := strings.TrimSpace(req.SkillID)
	if skillID == "" || len(skillID) > ulidMaxLen {
		return nil, fmt.Errorf("%w: skill_id is required", ports.ErrInvalidInput)
	}
	if req.TargetRevision <= 0 {
		return nil, fmt.Errorf("%w: target_revision must be positive", ports.ErrInvalidInput)
	}
	if req.BaseRevision < 0 {
		return nil, fmt.Errorf("%w: base_revision must be non-negative", ports.ErrInvalidInput)
	}

	author := normalizeAuthor(req.Author)
	idemHash := hashRollbackPayload(skillID, req.TargetRevision, req.BaseRevision, author)

	lock := s.lockForSkill(acct, skillID)
	lock.Lock()
	defer lock.Unlock()

	if cached, hit, conflict := s.checkIdempotency(acct, "rollback", req.IdempotencyKey, idemHash); conflict {
		return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
	} else if hit {
		return cloneSavedSkill(cached.saved), nil
	}

	existing, err := s.skills.Get(ctx, skillID)
	if err != nil {
		return nil, err
	}
	if existing.AccountID != "" && existing.AccountID != acct {
		return nil, ports.ErrNotFound
	}
	if req.BaseRevision > 0 && existing.Revision != req.BaseRevision {
		return nil, fmt.Errorf("%w: skill %q revision mismatch (expected %d, current %d)", ports.ErrConflict, skillID, req.BaseRevision, existing.Revision)
	}

	targetRev, err := s.revisions.Get(ctx, mcpskills.EncodeSkillRevisionID(skillID, req.TargetRevision))
	if err != nil {
		return nil, err
	}
	if targetRev.AccountID != "" && targetRev.AccountID != acct {
		return nil, ports.ErrNotFound
	}

	source := loader.Source(existing.Source)
	if !source.Valid() {
		source = loader.SourceAuthored
	}
	scope := loader.ScopeAccount
	if existing.BotID != nil && *existing.BotID != "" {
		scope = loader.ScopeBot
	}
	nextRev := existing.Revision + 1

	files, manifestFiles, loaded, err := s.loadAndVerifyRevision(ctx, skillID, targetRev, source, scope, nextRev)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "revision_verify_failed")
		return nil, err
	}

	// Audit row FIRST (fail-closed) before modifying store state.
	if err := s.recordAudit(ctx, audit.Entry{
		AccountID: acct,
		Actor:     author,
		BotID:     deref(existing.BotID),
		RunID:     strings.TrimSpace(req.RunID),
		Tool:      "skill_rollback",
		Kind:      ports.ActionKindChange,
		Target:    auditTarget(loaded.Name, skillID, nextRev, loaded.Digest),
		Outcome:   "allow",
		Secrets:   s.knownSecrets,
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "audit_unavailable")
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "audit_unavailable", "rollback", skillID, loaded.Name, nextRev, loaded.Digest)
		return nil, err
	}

	now := s.clock.Now().UTC()
	updatedRow := mcpskills.Skill{
		ID:          existing.ID,
		AccountID:   acct,
		BotID:       trimPtr(existing.BotID),
		Name:        loaded.Name,
		Description: loaded.Description,
		Source:      existing.Source,
		Revision:    nextRev,
		Digest:      targetRev.Digest,
		ContentRef:  targetRev.ContentRef,
		Enabled:     existing.Enabled,
	}
	revRow := mcpskills.SkillRevision{
		SkillID:    existing.ID,
		Revision:   nextRev,
		AccountID:  acct,
		Digest:     targetRev.Digest,
		ContentRef: targetRev.ContentRef,
		Author:     author,
		CreatedAt:  now,
	}

	err = s.runInTx(ctx, func(txCtx context.Context) error {
		if vr, ok := s.skills.(ports.VersionedRepo[mcpskills.Skill]); ok {
			if err := vr.PutIfVersion(txCtx, updatedRow, int64(existing.Revision)); err != nil {
				return err
			}
		} else if err := s.skills.Put(txCtx, updatedRow); err != nil {
			return err
		}
		if err := s.revisions.Put(txCtx, revRow); err != nil {
			return err
		}
		return s.emitSaveEvents(txCtx, updatedRow, existing.Revision, author, "rollback", req.ConversationID, req.RunID)
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_failed")
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "error", "rollback", skillID, loaded.Name, nextRev, targetRev.Digest)
		return nil, err
	}
	if err := s.persistSkillFiles(ctx, acct, existing.ID, nextRev, manifestFiles, now); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "skill_files_failed")
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "error", "rollback", skillID, loaded.Name, nextRev, targetRev.Digest)
		return nil, err
	}
	if err := s.revokeStaleScriptApprovals(ctx, existing.ID, loaded, now); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "script_approval_revoke_failed")
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "error", "rollback", skillID, loaded.Name, nextRev, targetRev.Digest)
		return nil, err
	}

	s.applyIndexUpdate(deref(updatedRow.BotID), existing.Name, updatedRow.Enabled, loaded)

	saved := &SavedSkill{
		Skill:    updatedRow,
		Revision: revRow,
		Loaded:   loaded,
		Files:    cloneInputFiles(files),
	}
	s.recordIdempotency(acct, "rollback", req.IdempotencyKey, storeIdemEntry{
		payloadHash: idemHash,
		saved:       cloneSavedSkill(saved),
	})
	span.SetAttributes(
		attribute.Int("skill.revision", nextRev),
		attribute.Int("skill.rollback_target", req.TargetRevision),
	)
	s.logEvent(ctx, acct, deref(updatedRow.BotID), req.RunID, "ok", "rollback", skillID, loaded.Name, nextRev, targetRev.Digest)
	return saved, nil
}

// Delete removes a skill and its dependent revision/file/script-approval rows
// within the caller's tenant after recording a fail-closed audit row, emits a
// config.changed delete event, and removes the skill from the live index.
func (s *Store) Delete(ctx context.Context, req DeleteRequest) error {
	ctx, span := s.tracer.Start(ctx, "skills.store.delete")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	skillID := strings.TrimSpace(req.SkillID)
	if skillID == "" || len(skillID) > ulidMaxLen {
		return fmt.Errorf("%w: skill_id is required", ports.ErrInvalidInput)
	}
	author := normalizeAuthor(req.Author)
	idemHash := hashDeletePayload(skillID, author)

	lock := s.lockForSkill(acct, skillID)
	lock.Lock()
	defer lock.Unlock()

	if cached, hit, conflict := s.checkIdempotency(acct, "delete", req.IdempotencyKey, idemHash); conflict {
		return fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
	} else if hit && cached.deleted {
		return nil
	}

	existing, err := s.skills.Get(ctx, skillID)
	if err != nil {
		return err
	}
	if existing.AccountID != "" && existing.AccountID != acct {
		return ports.ErrNotFound
	}

	// Audit row FIRST (fail-closed) before deleting state.
	if err := s.recordAudit(ctx, audit.Entry{
		AccountID: acct,
		Actor:     author,
		BotID:     deref(existing.BotID),
		RunID:     strings.TrimSpace(req.RunID),
		Tool:      "skill_delete",
		Kind:      ports.ActionKindDelete,
		Target:    auditTarget(existing.Name, skillID, existing.Revision, existing.Digest),
		Outcome:   "allow",
		Secrets:   s.knownSecrets,
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "audit_unavailable")
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "audit_unavailable", "delete", skillID, existing.Name, existing.Revision, existing.Digest)
		return err
	}

	revs, err := s.listAllRevisionsUnlocked(ctx, acct, skillID)
	if err != nil {
		return err
	}

	now := s.clock.Now().UTC()
	if s.skillFiles != nil {
		for _, rev := range revs {
			files, fErr := s.skillFiles.ListFiles(ctx, skillID, rev.Revision)
			if fErr != nil {
				return fErr
			}
			for _, f := range files {
				if dErr := s.skillFiles.DeleteFile(ctx, skillID, rev.Revision, f.Path); dErr != nil && !errors.Is(dErr, ports.ErrNotFound) {
					return dErr
				}
			}
		}
	}
	if s.scriptApprovals != nil {
		approvalsList, aErr := s.scriptApprovals.ListBySkill(ctx, skillID)
		if aErr != nil {
			return aErr
		}
		deleter, canDelete := s.scriptApprovals.(skillScriptApprovalDeleter)
		for _, ap := range approvalsList {
			if canDelete {
				if dErr := deleter.Delete(ctx, ap.ID); dErr != nil && !errors.Is(dErr, ports.ErrNotFound) {
					return dErr
				}
			} else if ap.RevokedAt == nil {
				if rErr := s.scriptApprovals.Revoke(ctx, ap.ID, now); rErr != nil && !errors.Is(rErr, ports.ErrNotFound) {
					return rErr
				}
			}
		}
	}

	err = s.runInTx(ctx, func(txCtx context.Context) error {
		for _, rev := range revs {
			revID := mcpskills.EncodeSkillRevisionID(skillID, rev.Revision)
			if dErr := s.revisions.Delete(txCtx, revID); dErr != nil && !errors.Is(dErr, ports.ErrNotFound) {
				return dErr
			}
		}
		if err := s.skills.Delete(txCtx, skillID); err != nil {
			return err
		}
		if s.events != nil {
			if _, err := s.events.Append(txCtx, eventlog.AppendRequest{
				Event: gen.ConfigChangedEvent{
					ObjectType:  "skill",
					ID:          skillID,
					Version:     int64(existing.Revision + 1),
					BaseVersion: int64(existing.Revision),
					ChangedBy:   author,
					Operation:   "delete",
				},
				BotID:          deref(existing.BotID),
				ConversationID: strings.TrimSpace(req.ConversationID),
				RunID:          strings.TrimSpace(req.RunID),
			}); err != nil {
				return fmt.Errorf("skills store: emit config.changed on delete: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "delete_failed")
		s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "error", "delete", skillID, existing.Name, existing.Revision, existing.Digest)
		return err
	}

	if idx := s.resolveIndex(deref(existing.BotID)); idx != nil {
		idx.Remove(existing.Name)
	}
	s.recordIdempotency(acct, "delete", req.IdempotencyKey, storeIdemEntry{
		payloadHash: idemHash,
		deleted:     true,
	})
	s.logEvent(ctx, acct, deref(existing.BotID), req.RunID, "ok", "delete", skillID, existing.Name, existing.Revision, existing.Digest)
	return nil
}

// Get fetches a skill row within the caller's tenant.
func (s *Store) Get(ctx context.Context, skillID string) (mcpskills.Skill, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return mcpskills.Skill{}, err
	}
	row, err := s.skills.Get(ctx, strings.TrimSpace(skillID))
	if err != nil {
		return mcpskills.Skill{}, err
	}
	if row.AccountID != "" && row.AccountID != acct {
		return mcpskills.Skill{}, ports.ErrNotFound
	}
	return row, nil
}

// List lists skills within the caller's tenant.
func (s *Store) List(ctx context.Context, opts ports.ListOpts) (ports.Page[mcpskills.Skill], error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.Page[mcpskills.Skill]{}, err
	}
	return s.skills.List(ctx, opts)
}

// FindByName locates a skill by name for botID (or account-scoped when botID is empty)
// within the caller's tenant, preferring an exact bot_id match.
func (s *Store) FindByName(ctx context.Context, botID, name string) (mcpskills.Skill, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return mcpskills.Skill{}, false, err
	}
	name = strings.TrimSpace(name)
	botID = strings.TrimSpace(botID)
	if name == "" {
		return mcpskills.Skill{}, false, nil
	}

	cursor := ""
	seen := make(map[string]struct{})
	var fallback *mcpskills.Skill
	for {
		page, err := s.skills.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return mcpskills.Skill{}, false, err
		}
		for _, item := range page.Items {
			if item.AccountID != "" && item.AccountID != acct {
				continue
			}
			if item.Name != name {
				continue
			}
			itemBot := deref(item.BotID)
			if botID != "" && itemBot == botID {
				return item, true, nil
			}
			if botID == "" && itemBot == "" {
				return item, true, nil
			}
			if botID != "" && itemBot == "" && fallback == nil {
				cp := item
				fallback = &cp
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
	if fallback != nil {
		return *fallback, true, nil
	}
	return mcpskills.Skill{}, false, nil
}

// GetRevision fetches one revision row for (skillID, revision) within the caller's tenant.
func (s *Store) GetRevision(ctx context.Context, skillID string, revision int) (mcpskills.SkillRevision, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return mcpskills.SkillRevision{}, err
	}
	if revision <= 0 {
		return mcpskills.SkillRevision{}, fmt.Errorf("%w: revision must be positive", ports.ErrInvalidInput)
	}
	if _, err := s.Get(ctx, skillID); err != nil {
		return mcpskills.SkillRevision{}, err
	}
	rev, err := s.revisions.Get(ctx, mcpskills.EncodeSkillRevisionID(strings.TrimSpace(skillID), revision))
	if err != nil {
		return mcpskills.SkillRevision{}, err
	}
	if rev.AccountID != "" && rev.AccountID != acct {
		return mcpskills.SkillRevision{}, ports.ErrNotFound
	}
	return rev, nil
}

// ListRevisions returns revision history for skillID in ascending revision order
// within the caller's tenant.
func (s *Store) ListRevisions(ctx context.Context, skillID string, opts ports.ListOpts) (ports.Page[mcpskills.SkillRevision], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[mcpskills.SkillRevision]{}, err
	}
	skillID = strings.TrimSpace(skillID)
	if _, err := s.Get(ctx, skillID); err != nil {
		return ports.Page[mcpskills.SkillRevision]{}, err
	}

	all, err := s.listAllRevisionsUnlocked(ctx, acct, skillID)
	if err != nil {
		return ports.Page[mcpskills.SkillRevision]{}, err
	}
	slices.SortFunc(all, func(a, b mcpskills.SkillRevision) int {
		if a.Revision < b.Revision {
			return -1
		}
		if a.Revision > b.Revision {
			return 1
		}
		return 0
	})

	start := 0
	if cur := strings.TrimSpace(opts.Cursor); cur != "" {
		found := false
		for i, r := range all {
			if mcpskills.EncodeSkillRevisionID(r.SkillID, r.Revision) == cur {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			return ports.Page[mcpskills.SkillRevision]{}, fmt.Errorf("%w: invalid revision cursor", ports.ErrInvalidInput)
		}
	}

	limit := opts.NormalizeLimit()
	if start >= len(all) {
		return ports.Page[mcpskills.SkillRevision]{}, nil
	}
	end := start + limit
	nextCursor := ""
	if end < len(all) {
		last := all[end-1]
		nextCursor = mcpskills.EncodeSkillRevisionID(last.SkillID, last.Revision)
	} else {
		end = len(all)
	}
	return ports.Page[mcpskills.SkillRevision]{
		Items:      slices.Clone(all[start:end]),
		NextCursor: nextCursor,
	}, nil
}

// LoadRevision reads and digest-verifies the full skill bundle for (skillID, revision).
func (s *Store) LoadRevision(ctx context.Context, skillID string, revision int) (*SavedSkill, error) {
	skillRow, err := s.Get(ctx, skillID)
	if err != nil {
		return nil, err
	}
	revRow, err := s.GetRevision(ctx, skillID, revision)
	if err != nil {
		return nil, err
	}
	source := loader.Source(skillRow.Source)
	if !source.Valid() {
		source = loader.SourceAuthored
	}
	scope := loader.ScopeAccount
	if skillRow.BotID != nil && *skillRow.BotID != "" {
		scope = loader.ScopeBot
	}
	files, _, loaded, err := s.loadAndVerifyRevision(ctx, skillRow.ID, revRow, source, scope, revRow.Revision)
	if err != nil {
		return nil, err
	}
	return &SavedSkill{
		Skill:    skillRow,
		Revision: revRow,
		Loaded:   loaded,
		Files:    files,
	}, nil
}

// DiffRevisions computes a deterministic file and metadata diff between two
// revisions of skillID within the caller's tenant.
func (s *Store) DiffRevisions(ctx context.Context, skillID string, fromRev, toRev int) (RevisionDiff, error) {
	from, err := s.LoadRevision(ctx, skillID, fromRev)
	if err != nil {
		return RevisionDiff{}, err
	}
	to, err := s.LoadRevision(ctx, skillID, toRev)
	if err != nil {
		return RevisionDiff{}, err
	}

	fromMap := make(map[string]loader.BundleFile, len(from.Loaded.Files))
	for _, f := range from.Loaded.Files {
		fromMap[f.Path] = f
	}
	toMap := make(map[string]loader.BundleFile, len(to.Loaded.Files))
	for _, f := range to.Loaded.Files {
		toMap[f.Path] = f
	}

	diff := RevisionDiff{
		SkillID:         from.Skill.ID,
		FromRevision:    fromRev,
		ToRevision:      toRev,
		FromDigest:      from.Revision.Digest,
		ToDigest:        to.Revision.Digest,
		FromDescription: from.Loaded.Description,
		ToDescription:   to.Loaded.Description,
	}
	for p, tf := range toMap {
		ff, ok := fromMap[p]
		if !ok {
			diff.Added = append(diff.Added, p)
			continue
		}
		if ff.SHA256 != tf.SHA256 || ff.Mode != tf.Mode {
			diff.Modified = append(diff.Modified, p)
		} else {
			diff.Unchanged = append(diff.Unchanged, p)
		}
	}
	for p := range fromMap {
		if _, ok := toMap[p]; !ok {
			diff.Removed = append(diff.Removed, p)
		}
	}
	slices.Sort(diff.Added)
	slices.Sort(diff.Removed)
	slices.Sort(diff.Modified)
	slices.Sort(diff.Unchanged)
	return diff, nil
}

// SyncIndex loads all enabled skills belonging to botID (plus account-scoped skills)
// into idx so progressive-disclosure summaries match persisted store state.
func (s *Store) SyncIndex(ctx context.Context, botID string, idx *loader.Index) error {
	if idx == nil {
		return fmt.Errorf("%w: skill index is required", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	botID = strings.TrimSpace(botID)

	var matching []mcpskills.Skill
	cursor := ""
	seen := make(map[string]struct{})
	for {
		page, err := s.skills.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return err
		}
		for _, sk := range page.Items {
			if sk.AccountID != "" && sk.AccountID != acct {
				continue
			}
			if !sk.Enabled {
				continue
			}
			skBot := deref(sk.BotID)
			if skBot == "" || (botID != "" && skBot == botID) {
				matching = append(matching, sk)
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

	// Load account-scoped skills first so bot-scoped skills win on name collision.
	slices.SortFunc(matching, func(a, b mcpskills.Skill) int {
		aBot := deref(a.BotID)
		bBot := deref(b.BotID)
		if (aBot == "") != (bBot == "") {
			if aBot == "" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	for _, sk := range matching {
		loaded, err := s.LoadRevision(ctx, sk.ID, sk.Revision)
		if err != nil {
			return err
		}
		if err := idx.Put(loaded.Loaded); err != nil {
			return err
		}
	}
	return nil
}

// --- Command Appliers (cloud-to-bot sync) ---

// CommandFileInput describes one skill bundle file in a remote sync command.
type CommandFileInput struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Executable bool   `json:"executable,omitempty"`
}

// CreateSkillCommand is the JSON payload for CmdSkillCreate.
type CreateSkillCommand struct {
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	ID             string             `json:"id,omitempty"`
	BotID          *string            `json:"bot_id,omitempty"`
	Source         loader.Source      `json:"source,omitempty"`
	Scope          loader.Scope       `json:"scope,omitempty"`
	Enabled        *bool              `json:"enabled,omitempty"`
	Author         string             `json:"author,omitempty"`
	ExpectedDigest string             `json:"expected_digest,omitempty"`
	Files          []CommandFileInput `json:"files"`
}

// UpdateSkillCommand is the JSON payload for CmdSkillUpdate.
type UpdateSkillCommand struct {
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	SkillID        string             `json:"skill_id"`
	BaseRevision   int                `json:"base_revision,omitempty"`
	Source         loader.Source      `json:"source,omitempty"`
	Enabled        *bool              `json:"enabled,omitempty"`
	Author         string             `json:"author,omitempty"`
	ExpectedDigest string             `json:"expected_digest,omitempty"`
	Files          []CommandFileInput `json:"files"`
}

// DeleteSkillCommand is the JSON payload for CmdSkillDelete.
type DeleteSkillCommand struct {
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	SkillID        string `json:"skill_id"`
	Author         string `json:"author,omitempty"`
}

// RollbackSkillCommand is the JSON payload for CmdSkillRollback.
type RollbackSkillCommand struct {
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	SkillID        string `json:"skill_id"`
	TargetRevision int    `json:"target_revision"`
	BaseRevision   int    `json:"base_revision,omitempty"`
	Author         string `json:"author,omitempty"`
}

type commandAck struct {
	SkillID    string `json:"skill_id"`
	Name       string `json:"name,omitempty"`
	Revision   int    `json:"revision,omitempty"`
	Digest     string `json:"digest,omitempty"`
	Deleted    bool   `json:"deleted,omitempty"`
	Idempotent bool   `json:"idempotent,omitempty"`
}

type conflictDetail struct {
	SkillID         string `json:"skill_id"`
	BaseRevision    int    `json:"base_revision"`
	CurrentRevision int    `json:"current_revision"`
}

// RegisterAppliers registers create, update, delete, and rollback
// ports.CommandApplier implementations for skills onto appliers.
func RegisterAppliers(appliers ports.Appliers, s *Store) error {
	if appliers == nil {
		return fmt.Errorf("%w: appliers registry must not be nil", ports.ErrInvalidInput)
	}
	if s == nil {
		return fmt.Errorf("%w: skill store must not be nil", ports.ErrInvalidInput)
	}
	regs := []struct {
		cmdType string
		applier ports.CommandApplier
	}{
		{CmdSkillCreate, s.applyCreateCommand},
		{CmdSkillUpdate, s.applyUpdateCommand},
		{CmdSkillDelete, s.applyDeleteCommand},
		{CmdSkillRollback, s.applyRollbackCommand},
	}
	for _, r := range regs {
		if err := appliers.Register(r.cmdType, r.applier); err != nil {
			return fmt.Errorf("skills store: register applier %q: %w", r.cmdType, err)
		}
	}
	return nil
}

func (s *Store) applyCreateCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := s.tracer.Start(ctx, "skills.store.apply_command",
		trace.WithAttributes(attribute.String("skill.command_type", CmdSkillCreate)))
	defer span.End()

	var payload CreateSkillCommand
	if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
		return rejectResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := s.checkCmdIdempotency(acct, CmdSkillCreate, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	saved, err := s.Create(ctx, CreateRequest{
		ID:             payload.ID,
		BotID:          payload.BotID,
		Source:         payload.Source,
		Scope:          payload.Scope,
		Enabled:        payload.Enabled,
		Files:          commandFilesToInputs(payload.Files),
		Author:         payload.Author,
		ExpectedDigest: payload.ExpectedDigest,
		IdempotencyKey: payload.IdempotencyKey,
	})
	if err != nil {
		return s.classifyCommandError(ctx, err, payload.ID, 0)
	}

	res := okResult(commandAck{
		SkillID:  saved.Skill.ID,
		Name:     saved.Skill.Name,
		Revision: saved.Skill.Revision,
		Digest:   saved.Skill.Digest,
	})
	s.recordCmdIdempotency(acct, CmdSkillCreate, payload.IdempotencyKey, cmd.Payload, res)
	return res, nil
}

func (s *Store) applyUpdateCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := s.tracer.Start(ctx, "skills.store.apply_command",
		trace.WithAttributes(attribute.String("skill.command_type", CmdSkillUpdate)))
	defer span.End()

	var payload UpdateSkillCommand
	if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
		return rejectResult("invalid_payload", nil), nil
	}
	if strings.TrimSpace(payload.SkillID) == "" {
		return rejectResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := s.checkCmdIdempotency(acct, CmdSkillUpdate, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	saved, err := s.Update(ctx, UpdateRequest{
		SkillID:        payload.SkillID,
		Source:         payload.Source,
		Enabled:        payload.Enabled,
		Files:          commandFilesToInputs(payload.Files),
		BaseRevision:   payload.BaseRevision,
		Author:         payload.Author,
		ExpectedDigest: payload.ExpectedDigest,
		IdempotencyKey: payload.IdempotencyKey,
	})
	if err != nil {
		return s.classifyCommandError(ctx, err, payload.SkillID, payload.BaseRevision)
	}

	res := okResult(commandAck{
		SkillID:  saved.Skill.ID,
		Name:     saved.Skill.Name,
		Revision: saved.Skill.Revision,
		Digest:   saved.Skill.Digest,
	})
	s.recordCmdIdempotency(acct, CmdSkillUpdate, payload.IdempotencyKey, cmd.Payload, res)
	return res, nil
}

func (s *Store) applyDeleteCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := s.tracer.Start(ctx, "skills.store.apply_command",
		trace.WithAttributes(attribute.String("skill.command_type", CmdSkillDelete)))
	defer span.End()

	var payload DeleteSkillCommand
	if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
		return rejectResult("invalid_payload", nil), nil
	}
	if strings.TrimSpace(payload.SkillID) == "" {
		return rejectResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := s.checkCmdIdempotency(acct, CmdSkillDelete, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	if err := s.Delete(ctx, DeleteRequest{
		SkillID:        payload.SkillID,
		Author:         payload.Author,
		IdempotencyKey: payload.IdempotencyKey,
	}); err != nil {
		return s.classifyCommandError(ctx, err, payload.SkillID, 0)
	}

	res := okResult(commandAck{
		SkillID: payload.SkillID,
		Deleted: true,
	})
	s.recordCmdIdempotency(acct, CmdSkillDelete, payload.IdempotencyKey, cmd.Payload, res)
	return res, nil
}

func (s *Store) applyRollbackCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := s.tracer.Start(ctx, "skills.store.apply_command",
		trace.WithAttributes(attribute.String("skill.command_type", CmdSkillRollback)))
	defer span.End()

	var payload RollbackSkillCommand
	if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
		return rejectResult("invalid_payload", nil), nil
	}
	if strings.TrimSpace(payload.SkillID) == "" || payload.TargetRevision <= 0 {
		return rejectResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := s.checkCmdIdempotency(acct, CmdSkillRollback, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	saved, err := s.Rollback(ctx, RollbackRequest{
		SkillID:        payload.SkillID,
		TargetRevision: payload.TargetRevision,
		BaseRevision:   payload.BaseRevision,
		Author:         payload.Author,
		IdempotencyKey: payload.IdempotencyKey,
	})
	if err != nil {
		return s.classifyCommandError(ctx, err, payload.SkillID, payload.BaseRevision)
	}

	res := okResult(commandAck{
		SkillID:  saved.Skill.ID,
		Name:     saved.Skill.Name,
		Revision: saved.Skill.Revision,
		Digest:   saved.Skill.Digest,
	})
	s.recordCmdIdempotency(acct, CmdSkillRollback, payload.IdempotencyKey, cmd.Payload, res)
	return res, nil
}

// --- Internal Persistence, Sync, and Helper Methods ---

func (s *Store) persistBundleBlobs(
	ctx context.Context,
	loaded *loader.Skill,
	files []loader.InputFile,
) (string, []bundleManifestFile, error) {
	byPath := make(map[string]loader.InputFile, len(files))
	for _, f := range files {
		byPath[f.Path] = f
	}

	manifestFiles := make([]bundleManifestFile, 0, len(loaded.Files))
	for _, bf := range loaded.Files {
		in, ok := byPath[bf.Path]
		if !ok {
			return "", nil, fmt.Errorf("%w: missing bundle file %q", ports.ErrInvalidInput, bf.Path)
		}
		ct := detectContentType(bf.Path)
		info, err := s.blobs.Put(ctx, bytes.NewReader(in.Content), ct)
		if err != nil {
			return "", nil, fmt.Errorf("skills store: store blob %q: %w", bf.Path, err)
		}
		if !strings.EqualFold(info.SHA256, bf.SHA256) {
			return "", nil, fmt.Errorf("%w: blob sha256 mismatch for %q", ErrDigestMismatch, bf.Path)
		}
		manifestFiles = append(manifestFiles, bundleManifestFile{
			Path:        bf.Path,
			BlobSHA:     info.SHA256,
			SHA256:      bf.SHA256,
			Mode:        bf.Mode,
			Size:        bf.Size,
			ContentType: ct,
			Executable:  bf.Mode&0o111 != 0,
		})
	}

	manifestBytes, err := json.Marshal(bundleManifest{
		Version: bundleManifestVersion,
		Digest:  loaded.Digest,
		Files:   manifestFiles,
	})
	if err != nil {
		return "", nil, fmt.Errorf("skills store: encode bundle manifest: %w", err)
	}
	manifestBlob, err := s.blobs.Put(ctx, bytes.NewReader(manifestBytes), bundleManifestMediaType)
	if err != nil {
		return "", nil, fmt.Errorf("skills store: store bundle manifest blob: %w", err)
	}
	return blobRefPrefix + manifestBlob.SHA256, manifestFiles, nil
}

func (s *Store) loadAndVerifyRevision(
	ctx context.Context,
	skillID string,
	rev mcpskills.SkillRevision,
	source loader.Source,
	scope loader.Scope,
	targetRevision int,
) ([]loader.InputFile, []bundleManifestFile, *loader.Skill, error) {
	if !strings.HasPrefix(rev.ContentRef, blobRefPrefix) {
		return nil, nil, nil, fmt.Errorf("%w: unsupported content_ref format", ports.ErrInvalidInput)
	}
	refSHA := strings.TrimPrefix(rev.ContentRef, blobRefPrefix)
	if !ports.IsValidSHA256(refSHA) {
		return nil, nil, nil, fmt.Errorf("%w: invalid content_ref blob sha", ports.ErrInvalidInput)
	}

	raw, err := s.readBlob(ctx, refSHA)
	if err != nil {
		return nil, nil, nil, err
	}

	var manifest bundleManifest
	var inputs []loader.InputFile
	var manifestFiles []bundleManifestFile

	if err := json.Unmarshal(raw, &manifest); err == nil && manifest.Version == bundleManifestVersion && len(manifest.Files) > 0 {
		inputs = make([]loader.InputFile, 0, len(manifest.Files))
		manifestFiles = make([]bundleManifestFile, 0, len(manifest.Files))
		for _, mf := range manifest.Files {
			if _, perr := loader.ValidateRelativePath(mf.Path); perr != nil {
				return nil, nil, nil, perr
			}
			data, bErr := s.readBlob(ctx, mf.BlobSHA)
			if bErr != nil {
				return nil, nil, nil, bErr
			}
			sum := sha256.Sum256(data)
			actualHex := hex.EncodeToString(sum[:])
			if !strings.EqualFold(actualHex, mf.SHA256) {
				return nil, nil, nil, fmt.Errorf("%w: file %q blob tampered", ErrDigestMismatch, mf.Path)
			}
			mode := mf.Mode
			if mode == 0 {
				if mf.Executable {
					mode = 0o755
				} else {
					mode = 0o644
				}
			}
			inputs = append(inputs, loader.InputFile{
				Path:    mf.Path,
				Content: data,
				Mode:    mode,
			})
			manifestFiles = append(manifestFiles, mf)
		}
	} else {
		// Fallback for single-file SKILL.md blob refs created outside SKL-STORE.
		sum := sha256.Sum256(raw)
		hexSum := hex.EncodeToString(sum[:])
		inputs = []loader.InputFile{{
			Path:    "SKILL.md",
			Content: raw,
			Mode:    0o644,
		}}
		manifestFiles = []bundleManifestFile{{
			Path:        "SKILL.md",
			BlobSHA:     refSHA,
			SHA256:      hexSum,
			Mode:        0o644,
			Size:        int64(len(raw)),
			ContentType: "text/markdown",
			Executable:  false,
		}}
	}

	loaded, err := loader.LoadFiles(folderLabel(skillID, inputs), inputs,
		loader.WithContext(ctx),
		loader.WithSource(source),
		loader.WithScope(scope),
		loader.WithRevision(targetRevision),
	)
	if err != nil {
		return nil, nil, nil, err
	}
	if !digestsEqual(loaded.Digest, rev.Digest) {
		return nil, nil, nil, fmt.Errorf("%w: stored revision %d digest %q does not match loaded digest %q", ErrDigestMismatch, rev.Revision, rev.Digest, loaded.Digest)
	}
	return inputs, manifestFiles, loaded, nil
}

func (s *Store) readBlob(ctx context.Context, sha string) ([]byte, error) {
	rc, _, err := s.blobs.Get(ctx, sha)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, loader.MaxBundleBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > loader.MaxBundleBytes {
		return nil, loader.ErrBundleTooLarge
	}
	sum := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), sha) {
		return nil, fmt.Errorf("%w: blob %s integrity mismatch", ErrDigestMismatch, sha)
	}
	return data, nil
}

func (s *Store) persistSkillFiles(
	ctx context.Context,
	accountID string,
	skillID string,
	revision int,
	files []bundleManifestFile,
	now time.Time,
) error {
	if s.skillFiles == nil {
		return nil
	}
	for _, f := range files {
		if err := s.skillFiles.PutFile(ctx, ports.SkillFile{
			SkillID:     skillID,
			Revision:    revision,
			Path:        f.Path,
			AccountID:   accountID,
			BlobSHA:     f.BlobSHA,
			Size:        f.Size,
			ContentType: f.ContentType,
			Executable:  f.Executable,
			SHA256:      f.SHA256,
			CreatedAt:   now,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) revokeStaleScriptApprovals(
	ctx context.Context,
	skillID string,
	loaded *loader.Skill,
	now time.Time,
) error {
	if s.scriptApprovals == nil || loaded == nil {
		return nil
	}
	currentScripts := make(map[string]string, len(loaded.Scripts))
	for _, sc := range loaded.Scripts {
		currentScripts[sc.Path] = strings.ToLower(sc.SHA256)
	}
	existingApprovals, err := s.scriptApprovals.ListBySkill(ctx, skillID)
	if err != nil {
		return err
	}
	for _, ap := range existingApprovals {
		if ap.RevokedAt != nil {
			continue
		}
		curSHA, ok := currentScripts[ap.ScriptPath]
		if !ok || curSHA != strings.ToLower(ap.ScriptSHA256) {
			if err := s.scriptApprovals.Revoke(ctx, ap.ID, now); err != nil && !errors.Is(err, ports.ErrNotFound) {
				return err
			}
		}
	}
	return nil
}

func (s *Store) emitSaveEvents(
	ctx context.Context,
	skill mcpskills.Skill,
	baseRevision int,
	author string,
	op string,
	conversationID string,
	runID string,
) error {
	if s.events == nil {
		return nil
	}
	botID := deref(skill.BotID)
	convID := strings.TrimSpace(conversationID)
	rid := strings.TrimSpace(runID)

	if _, err := s.events.Append(ctx, eventlog.AppendRequest{
		Event: gen.SkillSavedEvent{
			ID:       skill.ID,
			Revision: int32(skill.Revision),
			Digest:   skill.Digest,
			Name:     skill.Name,
			Source:   skill.Source,
		},
		BotID:          botID,
		ConversationID: convID,
		RunID:          rid,
	}); err != nil {
		return fmt.Errorf("skills store: emit skill.saved: %w", err)
	}

	if _, err := s.events.Append(ctx, eventlog.AppendRequest{
		Event: gen.ConfigChangedEvent{
			ObjectType:  "skill",
			ID:          skill.ID,
			Version:     int64(skill.Revision),
			BaseVersion: int64(baseRevision),
			ChangedBy:   author,
			Operation:   op,
		},
		BotID:          botID,
		ConversationID: convID,
		RunID:          rid,
	}); err != nil {
		return fmt.Errorf("skills store: emit config.changed: %w", err)
	}
	return nil
}

func (s *Store) listAllRevisionsUnlocked(ctx context.Context, accountID, skillID string) ([]mcpskills.SkillRevision, error) {
	var all []mcpskills.SkillRevision
	cursor := ""
	seen := make(map[string]struct{})
	for {
		page, err := s.revisions.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"skill_id": skillID},
		})
		if err != nil {
			return nil, err
		}
		for _, r := range page.Items {
			if r.AccountID != "" && r.AccountID != accountID {
				continue
			}
			if r.SkillID != skillID {
				continue
			}
			all = append(all, r)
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
	return all, nil
}

func (s *Store) runInTx(ctx context.Context, fn func(context.Context) error) error {
	if s.tx != nil {
		return s.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (s *Store) recordAudit(ctx context.Context, entry audit.Entry) error {
	if s.audit == nil {
		return nil
	}
	_, err := s.audit.Record(ctx, entry)
	return err
}

func (s *Store) resolveIndex(botID string) *loader.Index {
	if s.indexForBot != nil {
		if idx := s.indexForBot(botID); idx != nil {
			return idx
		}
	}
	return s.defaultIndex
}

func (s *Store) applyIndexUpdate(botID, prevName string, enabled bool, loaded *loader.Skill) {
	idx := s.resolveIndex(botID)
	if idx == nil || loaded == nil {
		return
	}
	if prevName != "" && prevName != loaded.Name {
		idx.Remove(prevName)
	}
	if enabled {
		_ = idx.Put(loaded)
	} else {
		idx.Remove(loaded.Name)
	}
}

func (s *Store) lockForSkill(accountID, skillID string) *sync.Mutex {
	key := accountID + ":" + skillID
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.skillLocks[key]
	if !ok {
		m = &sync.Mutex{}
		s.skillLocks[key] = m
	}
	return m
}

func (s *Store) checkIdempotency(acct, op, key, hash string) (storeIdemEntry, bool, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return storeIdemEntry{}, false, false
	}
	s.mu.Lock()
	entry, ok := s.idem[idemKey{accountID: acct, op: op, key: key}]
	s.mu.Unlock()
	if !ok {
		return storeIdemEntry{}, false, false
	}
	if entry.payloadHash != hash {
		return storeIdemEntry{}, false, true
	}
	return entry, true, false
}

func (s *Store) recordIdempotency(acct, op, key string, entry storeIdemEntry) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	s.mu.Lock()
	s.idem[idemKey{accountID: acct, op: op, key: key}] = entry
	s.mu.Unlock()
}

func (s *Store) checkCmdIdempotency(acct, cmdType, key string, rawPayload []byte) (ports.CommandResult, bool, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return ports.CommandResult{}, false, false
	}
	hash := hashBytes(rawPayload)
	s.mu.Lock()
	entry, ok := s.cmdIdem[idemKey{accountID: acct, op: cmdType, key: key}]
	s.mu.Unlock()
	if !ok {
		return ports.CommandResult{}, false, false
	}
	if entry.payloadHash != hash {
		return ports.CommandResult{}, false, true
	}
	res := entry.result
	var ack commandAck
	if len(res.Data) > 0 && json.Unmarshal(res.Data, &ack) == nil {
		ack.Idempotent = true
		if b, err := json.Marshal(ack); err == nil {
			res.Data = b
		}
	}
	return res, true, false
}

func (s *Store) recordCmdIdempotency(acct, cmdType, key string, rawPayload []byte, res ports.CommandResult) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	s.mu.Lock()
	s.cmdIdem[idemKey{accountID: acct, op: cmdType, key: key}] = cmdIdemEntry{
		payloadHash: hashBytes(rawPayload),
		result:      res,
	}
	s.mu.Unlock()
}

func (s *Store) classifyCommandError(ctx context.Context, err error, skillID string, baseRev int) (ports.CommandResult, error) {
	switch {
	case errors.Is(err, ErrDigestMismatch):
		return rejectResult("digest_mismatch", nil), nil
	case errors.Is(err, ErrPolicyDenied), errors.Is(err, ErrApprovalDenied), errors.Is(err, ErrUntrustedApprover):
		return rejectResult("policy_denied", nil), nil
	case errors.Is(err, ports.ErrInvalidInput):
		return rejectResult("invalid_input", nil), nil
	case errors.Is(err, ports.ErrNotFound):
		return rejectResult("not_found", nil), nil
	case errors.Is(err, ports.ErrConflict):
		if baseRev > 0 && strings.TrimSpace(skillID) != "" {
			curRev := 0
			if cur, gErr := s.Get(ctx, skillID); gErr == nil {
				curRev = cur.Revision
			}
			return rejectResult("config_conflict", conflictDetail{
				SkillID:         skillID,
				BaseRevision:    baseRev,
				CurrentRevision: curRev,
			}), nil
		}
		return rejectResult("conflict", nil), nil
	case errors.Is(err, ports.ErrMissingAccount):
		return rejectResult("missing_account", nil), nil
	default:
		// Transient DB, blob, or audit errors return err so the inbox retries.
		return ports.CommandResult{}, err
	}
}

func (s *Store) logEvent(ctx context.Context, accountID, botID, runID, outcome, op, skillID, skillName string, revision int, digest string) {
	if s == nil || s.logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", strings.TrimSpace(runID)),
		slog.String("outcome", outcome),
		slog.String("op", op),
		slog.String("skill_id", strings.TrimSpace(skillID)),
		slog.String("skill_name", strings.TrimSpace(skillName)),
		slog.Int("revision", revision),
		slog.String("digest", strings.TrimSpace(digest)),
	)
}

func canonicalizeInputFiles(in []loader.InputFile) ([]loader.InputFile, error) {
	if len(in) == 0 {
		return nil, fmt.Errorf("%w: at least SKILL.md is required", ports.ErrInvalidInput)
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]loader.InputFile, 0, len(in))
	for _, f := range in {
		clean, err := loader.ValidateRelativePath(f.Path)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[clean]; dup {
			return nil, fmt.Errorf("%w: duplicate skill file %q", ports.ErrInvalidInput, clean)
		}
		seen[clean] = struct{}{}
		mode := f.Mode
		if mode == 0 {
			mode = 0o644
		}
		out = append(out, loader.InputFile{
			Path:    clean,
			Content: slices.Clone(f.Content),
			Mode:    mode,
		})
	}
	slices.SortFunc(out, func(a, b loader.InputFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out, nil
}

func commandFilesToInputs(files []CommandFileInput) []loader.InputFile {
	out := make([]loader.InputFile, len(files))
	for i, f := range files {
		mode := uint32(0o644)
		if f.Executable {
			mode = 0o755
		}
		out[i] = loader.InputFile{
			Path:    f.Path,
			Content: []byte(f.Content),
			Mode:    mode,
		}
	}
	return out
}

func verifyExpectedDigest(expected, actual string) error {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return nil
	}
	if !digestsEqual(expected, actual) {
		return fmt.Errorf("%w: expected %q, got %q", ErrDigestMismatch, expected, actual)
	}
	return nil
}

func digestsEqual(a, b string) bool {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	if na == "" || nb == "" || len(na) != len(nb) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(na), []byte(nb)) == 1
}

func detectContentType(relPath string) string {
	switch strings.ToLower(path.Ext(relPath)) {
	case ".md":
		return "text/markdown"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "application/yaml"
	case ".py":
		return "text/x-python"
	case ".sh":
		return "text/x-shellscript"
	case ".txt":
		return "text/plain"
	default:
		if ct := mime.TypeByExtension(path.Ext(relPath)); ct != "" {
			return ct
		}
		return "application/octet-stream"
	}
}

func folderLabel(skillID string, files []loader.InputFile) string {
	if s := strings.TrimSpace(skillID); s != "" {
		return s
	}
	if len(files) > 0 {
		return "skill-bundle"
	}
	return "<skill>"
}

func auditTarget(name, skillID string, rev int, digest string) string {
	shortDigest := strings.TrimSpace(digest)
	if len(shortDigest) > 23 {
		shortDigest = shortDigest[:23]
	}
	if name != "" {
		return fmt.Sprintf("skill:%s@rev:%d(%s)", name, rev, shortDigest)
	}
	return fmt.Sprintf("skill:%s@rev:%d(%s)", skillID, rev, shortDigest)
}

func normalizeAuthor(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "person"
	}
	return s
}

func trimPtr(p *string) *string {
	if p == nil {
		return nil
	}
	s := strings.TrimSpace(*p)
	if s == "" {
		return nil
	}
	return &s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func cloneInputFiles(in []loader.InputFile) []loader.InputFile {
	if len(in) == 0 {
		return nil
	}
	out := make([]loader.InputFile, len(in))
	for i, f := range in {
		out[i] = loader.InputFile{
			Path:    f.Path,
			Content: slices.Clone(f.Content),
			Mode:    f.Mode,
		}
	}
	return out
}

func cloneSavedSkill(in *SavedSkill) *SavedSkill {
	if in == nil {
		return nil
	}
	cp := *in
	cp.Skill.BotID = trimPtr(in.Skill.BotID)
	cp.Files = cloneInputFiles(in.Files)
	return &cp
}

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hashCreatePayload(id, botID string, src loader.Source, sc loader.Scope, enabled bool, author, digest string) string {
	h := sha256.New()
	fmt.Fprintf(h, "create\x00%s\x00%s\x00%s\x00%s\x00%t\x00%s\x00%s", id, botID, src, sc, enabled, author, digest)
	return hex.EncodeToString(h.Sum(nil))
}

func hashUpdatePayload(id string, baseRev int, src loader.Source, enabled bool, author, digest string) string {
	h := sha256.New()
	fmt.Fprintf(h, "update\x00%s\x00%d\x00%s\x00%t\x00%s\x00%s", id, baseRev, src, enabled, author, digest)
	return hex.EncodeToString(h.Sum(nil))
}

func hashDeletePayload(id, author string) string {
	h := sha256.New()
	fmt.Fprintf(h, "delete\x00%s\x00%s", id, author)
	return hex.EncodeToString(h.Sum(nil))
}

func hashRollbackPayload(id string, targetRev, baseRev int, author string) string {
	h := sha256.New()
	fmt.Fprintf(h, "rollback\x00%s\x00%d\x00%d\x00%s", id, targetRev, baseRev, author)
	return hex.EncodeToString(h.Sum(nil))
}

func prepareCommandContext(ctx context.Context, cmd ports.Command) (context.Context, string, ports.CommandResult, bool) {
	cmdAcct := strings.TrimSpace(cmd.AccountID)
	ctxAcct, hasCtxAcct := ports.AccountFromContext(ctx)
	if cmdAcct == "" {
		cmdAcct = strings.TrimSpace(ctxAcct)
	}
	if cmdAcct == "" {
		return ctx, "", rejectResult("missing_account", nil), false
	}
	if hasCtxAcct && strings.TrimSpace(ctxAcct) != "" && strings.TrimSpace(ctxAcct) != cmdAcct {
		return ctx, "", rejectResult("account_mismatch", nil), false
	}
	return ports.WithAccount(ctx, cmdAcct), cmdAcct, ports.CommandResult{}, true
}

func decodeStrictJSON(raw []byte, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("%w: empty JSON payload", ports.ErrInvalidInput)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing JSON data", ports.ErrInvalidInput)
	}
	return nil
}

func okResult(data any) ports.CommandResult {
	var raw json.RawMessage
	if data != nil {
		if b, err := json.Marshal(data); err == nil {
			raw = b
		}
	}
	return ports.CommandResult{
		Rejected: false,
		Data:     raw,
	}
}

func rejectResult(reason string, data any) ports.CommandResult {
	var raw json.RawMessage
	if data != nil {
		if b, err := json.Marshal(data); err == nil {
			raw = b
		}
	}
	return ports.CommandResult{
		Rejected: true,
		Reason:   reason,
		Data:     raw,
	}
}

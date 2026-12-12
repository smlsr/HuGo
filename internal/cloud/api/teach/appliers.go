package teach

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	botapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Remote command types applied on hugod by the teach command appliers.
const (
	CmdTeachSessionStart = "teach.session.start"
	CmdTeachSessionStop  = "teach.session.stop"
	CmdTeachDraftSave    = "teach.draft.save"
)

// StartSessionCommand is the JSON payload for CmdTeachSessionStart.
type StartSessionCommand struct {
	IdempotencyKey     string `json:"idempotency_key,omitempty"`
	SessionID          string `json:"session_id"`
	BotID              string `json:"bot_id"`
	Goal               string `json:"goal"`
	MaxDurationSeconds int    `json:"max_duration_seconds,omitempty"`
	TargetMode         string `json:"target_mode,omitempty"`
	StartURL           string `json:"start_url,omitempty"`
}

// StopSessionCommand is the JSON payload for CmdTeachSessionStop.
type StopSessionCommand struct {
	IdempotencyKey string       `json:"idempotency_key,omitempty"`
	SessionID      string       `json:"session_id"`
	Events         []TeachEvent `json:"events,omitempty"`
	EventsRef      string       `json:"events_ref,omitempty"`
	Reason         string       `json:"reason,omitempty"`
	Compile        *bool        `json:"compile,omitempty"`
}

// SaveDraftCommand is the JSON payload for CmdTeachDraftSave.
type SaveDraftCommand struct {
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	SessionID      string `json:"session_id"`
	BotID          string `json:"bot_id"`
	SkillID        string `json:"skill_id"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	SkillMD        string `json:"skill_md,omitempty"`
	ReplayYAML     string `json:"replay_yaml,omitempty"`
	StepsCount     int    `json:"steps_count,omitempty"`
	Digest         string `json:"digest,omitempty"`
	ContentRef     string `json:"content_ref,omitempty"`
	Scope          string `json:"scope,omitempty"`
	Enabled        bool   `json:"enabled"`
	Author         string `json:"author,omitempty"`
}

type applierAck struct {
	SessionID  string `json:"session_id"`
	BotID      string `json:"bot_id,omitempty"`
	SkillID    string `json:"skill_id,omitempty"`
	Status     string `json:"status,omitempty"`
	Idempotent bool   `json:"idempotent,omitempty"`
}

type applierIdemKey struct {
	accountID string
	cmdType   string
	key       string
}

type applierIdemEntry struct {
	payloadHash string
	result      ports.CommandResult
	updatedAt   time.Time
}

type localHTTPIdemKey struct {
	accountID string
	callerID  string
	method    string
	path      string
	key       string
}

// LocalConfig configures a bot-side (hugod) LocalService.
type LocalConfig struct {
	Recordings       ports.TeachRecordingRepo[mcpskills.TeachRecording]
	Skills           ports.SkillRepo[mcpskills.Skill]
	SkillRevisions   ports.Repo[mcpskills.SkillRevision]
	Blobs            ports.Blobs
	Tx               ports.Tx
	Enforcer         app.Enforcer
	DefaultAccountID string
	Clock            ports.Clock
	Logger           *slog.Logger
	Tracer           trace.Tracer
}

// LocalService implements bot-side teach state transitions, draft compilation,
// command appliers, and local hugod HTTP handlers for the four teach operations.
type LocalService struct {
	recordings       ports.TeachRecordingRepo[mcpskills.TeachRecording]
	skills           ports.SkillRepo[mcpskills.Skill]
	skillRevisions   ports.Repo[mcpskills.SkillRevision]
	blobs            ports.Blobs
	tx               ports.Tx
	enforcer         app.Enforcer
	defaultAccountID string
	clock            ports.Clock
	logger           *slog.Logger
	tracer           trace.Tracer

	mu       sync.RWMutex
	cmdIdem  map[applierIdemKey]applierIdemEntry
	httpIdem map[localHTTPIdemKey]idempotencyEntry
	meta     map[sessionMetaKey]sessionMeta
}

// NewLocalService constructs a bot-side teach LocalService.
func NewLocalService(cfg LocalConfig) (*LocalService, error) {
	if cfg.Recordings == nil {
		return nil, fmt.Errorf("%w: local teach recordings repo must not be nil", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer("github.com/hugo-ai/hugo/internal/cloud/api/teach/local")
	}
	return &LocalService{
		recordings:       cfg.Recordings,
		skills:           cfg.Skills,
		skillRevisions:   cfg.SkillRevisions,
		blobs:            cfg.Blobs,
		tx:               cfg.Tx,
		enforcer:         cfg.Enforcer,
		defaultAccountID: strings.TrimSpace(cfg.DefaultAccountID),
		clock:            clk,
		logger:           logger,
		tracer:           tracer,
		cmdIdem:          make(map[applierIdemKey]applierIdemEntry),
		httpIdem:         make(map[localHTTPIdemKey]idempotencyEntry),
		meta:             make(map[sessionMetaKey]sessionMeta),
	}, nil
}

// RegisterAppliers registers bot-side ports.CommandApplier implementations for
// teach.session.start, teach.session.stop, and teach.draft.save onto appliers.
func RegisterAppliers(appliers ports.Appliers, local *LocalService) error {
	if appliers == nil {
		return fmt.Errorf("%w: appliers registry must not be nil", ports.ErrInvalidInput)
	}
	if local == nil {
		return fmt.Errorf("%w: local teach service must not be nil", ports.ErrInvalidInput)
	}
	regs := []struct {
		cmdType string
		applier ports.CommandApplier
	}{
		{CmdTeachSessionStart, local.applyStartCommand},
		{CmdTeachSessionStop, local.applyStopCommand},
		{CmdTeachDraftSave, local.applySaveCommand},
	}
	for _, r := range regs {
		if err := appliers.Register(r.cmdType, r.applier); err != nil {
			return fmt.Errorf("teach appliers: register %q: %w", r.cmdType, err)
		}
	}
	return nil
}

// --- Command Appliers ---

func (s *LocalService) applyStartCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := s.tracer.Start(ctx, "teach.local.apply_command",
		trace.WithAttributes(attribute.String("teach.command_type", CmdTeachSessionStart)))
	defer span.End()

	var payload StartSessionCommand
	if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
		return rejectCommand("invalid_payload"), nil
	}
	botID := strings.TrimSpace(payload.BotID)
	if botID == "" || len(botID) > maxULIDLen {
		return rejectCommand("invalid_payload"), nil
	}
	if strings.TrimSpace(payload.Goal) == "" || len(strings.TrimSpace(payload.Goal)) > maxGoalLen {
		return rejectCommand("invalid_payload"), nil
	}
	if payload.MaxDurationSeconds < 0 || payload.MaxDurationSeconds > MaxSessionDurationSeconds {
		return rejectCommand("invalid_payload"), nil
	}
	if payload.StartURL != "" && validateHTTPURL(payload.StartURL) != "" {
		return rejectCommand("invalid_payload"), nil
	}

	if res, hit, conflict := s.checkCmdIdempotency(acct, CmdTeachSessionStart, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectCommand("idempotency_conflict"), nil
	} else if hit {
		return res, nil
	}

	sessionID := strings.TrimSpace(payload.SessionID)
	if sessionID == "" {
		sessionID = mcpskills.NewULID()
	}
	if len(sessionID) > maxULIDLen {
		return rejectCommand("invalid_payload"), nil
	}
	maxDur := clampDurationSeconds(payload.MaxDurationSeconds)
	targetMode := strings.TrimSpace(payload.TargetMode)
	if targetMode == "" {
		targetMode = TargetModeBotBrowser
	}
	if targetMode != TargetModeBotBrowser && targetMode != TargetModeExtension {
		return rejectCommand("invalid_payload"), nil
	}
	cleanURL := scrubTeachURL(payload.StartURL)

	now := s.clock.Now().UTC()
	if hasActive, err := s.hasActiveRecording(ctx, acct, botID, now); err != nil {
		return classifyApplierError(err)
	} else if hasActive {
		return rejectCommand("conflict"), nil
	}

	var eventsRef *string
	if s.blobs != nil {
		if ref, bErr := storeTeachArtifact(ctx, s.blobs, teachArtifact{
			Version:            1,
			MaxDurationSeconds: maxDur,
			TargetMode:         targetMode,
			StartURL:           cleanURL,
		}); bErr == nil && ref != "" {
			eventsRef = &ref
		}
	}

	rec := mcpskills.TeachRecording{
		ID:        sessionID,
		AccountID: acct,
		BotID:     botID,
		Goal:      scrubTeachText(strings.TrimSpace(payload.Goal)),
		Status:    StatusRecording,
		EventsRef: eventsRef,
		StartedAt: now,
	}
	if err := s.recordings.Put(ctx, rec); err != nil {
		return classifyApplierError(err)
	}

	s.saveMeta(acct, sessionID, sessionMeta{
		maxDurationSeconds: maxDur,
		targetMode:         targetMode,
		startURL:           cleanURL,
		updatedAt:          now,
	})

	res := okCommand(applierAck{
		SessionID: sessionID,
		BotID:     rec.BotID,
		Status:    rec.Status,
	})
	s.recordCmdIdempotency(acct, CmdTeachSessionStart, payload.IdempotencyKey, cmd.Payload, res)
	s.logOp(ctx, acct, rec.BotID, "cmd_start_ok")
	return res, nil
}

func (s *LocalService) applyStopCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := s.tracer.Start(ctx, "teach.local.apply_command",
		trace.WithAttributes(attribute.String("teach.command_type", CmdTeachSessionStop)))
	defer span.End()

	var payload StopSessionCommand
	if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
		return rejectCommand("invalid_payload"), nil
	}
	sessionID := strings.TrimSpace(payload.SessionID)
	if sessionID == "" || len(sessionID) > maxULIDLen {
		return rejectCommand("invalid_payload"), nil
	}

	if res, hit, conflict := s.checkCmdIdempotency(acct, CmdTeachSessionStop, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectCommand("idempotency_conflict"), nil
	} else if hit {
		return res, nil
	}

	rec, err := s.recordings.Get(ctx, sessionID)
	if err != nil {
		return classifyApplierError(err)
	}
	if rec.Status == StatusSaved || rec.Status == StatusExpired {
		return rejectCommand("conflict"), nil
	}

	now := s.clock.Now().UTC()
	meta, _ := s.loadSessionState(ctx, acct, rec)
	capDur := durationCapFromMeta(meta)
	if rec.Status == StatusRecording && now.Sub(rec.StartedAt) > capDur {
		rec.Status = StatusExpired
		rec.StoppedAt = &now
		if putErr := s.recordings.Put(ctx, rec); putErr != nil {
			return classifyApplierError(putErr)
		}
		return rejectCommand("expired"), nil
	}

	reason := strings.TrimSpace(payload.Reason)
	if reason == "" {
		reason = "completed"
	}
	compile := true
	if payload.Compile != nil {
		compile = *payload.Compile
	}

	cleanEvents := scrubEvents(payload.Events)
	var compiled *gen.TeachDraft
	switch {
	case reason == "cancelled" || reason == "timeout":
		rec.Status = StatusExpired
	case !compile:
		rec.Status = StatusCompiling
	default:
		d := compileDraft(rec.Goal, cleanEvents, now)
		compiled = &d
		rec.Status = StatusDrafted
	}
	rec.StoppedAt = &now
	meta.draft = cloneTeachDraft(compiled)
	meta.events = append([]TeachEvent(nil), cleanEvents...)
	meta.updatedAt = now

	if strings.TrimSpace(payload.EventsRef) != "" {
		ref := strings.TrimSpace(payload.EventsRef)
		rec.EventsRef = &ref
	} else if s.blobs != nil {
		if ref, bErr := storeTeachArtifact(ctx, s.blobs, teachArtifact{
			Version:            1,
			MaxDurationSeconds: meta.maxDurationSeconds,
			TargetMode:         meta.targetMode,
			StartURL:           meta.startURL,
			DeviceID:           meta.deviceID,
			Events:             cleanEvents,
			Draft:              compiled,
		}); bErr == nil && ref != "" {
			rec.EventsRef = &ref
		}
	}

	if err := s.recordings.Put(ctx, rec); err != nil {
		return classifyApplierError(err)
	}

	s.saveMeta(acct, sessionID, meta)

	res := okCommand(applierAck{
		SessionID: sessionID,
		BotID:     rec.BotID,
		Status:    rec.Status,
	})
	s.recordCmdIdempotency(acct, CmdTeachSessionStop, payload.IdempotencyKey, cmd.Payload, res)
	s.logOp(ctx, acct, rec.BotID, "cmd_stop_ok")
	return res, nil
}

func (s *LocalService) applySaveCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		return reject, nil
	}
	ctx, span := s.tracer.Start(ctx, "teach.local.apply_command",
		trace.WithAttributes(attribute.String("teach.command_type", CmdTeachDraftSave)))
	defer span.End()

	var payload SaveDraftCommand
	if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
		return rejectCommand("invalid_payload"), nil
	}
	sessionID := strings.TrimSpace(payload.SessionID)
	name := strings.TrimSpace(payload.Name)
	if sessionID == "" || len(sessionID) > maxULIDLen || validateSkillName(name) != "" {
		return rejectCommand("invalid_payload"), nil
	}
	if scrubTeachText(name) != name {
		return rejectCommand("invalid_payload"), nil
	}

	if res, hit, conflict := s.checkCmdIdempotency(acct, CmdTeachDraftSave, payload.IdempotencyKey, cmd.Payload); conflict {
		return rejectCommand("idempotency_conflict"), nil
	} else if hit {
		return res, nil
	}

	now := s.clock.Now().UTC()
	rec, err := s.recordings.Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) && strings.TrimSpace(payload.BotID) != "" {
			// Cloud may enqueue teach.draft.save for a session started while the
			// bot was offline; materialize the recording row locally before saving.
			rec = mcpskills.TeachRecording{
				ID:        sessionID,
				AccountID: acct,
				BotID:     strings.TrimSpace(payload.BotID),
				Goal:      scrubTeachText(firstNonEmpty(payload.Description, name)),
				Status:    StatusDrafted,
				StartedAt: now,
			}
		} else {
			return classifyApplierError(err)
		}
	}
	if rec.Status == StatusExpired || rec.Status == StatusCompiling {
		return rejectCommand("conflict"), nil
	}

	// Preserve existing compiled draft & recorded events so neither SKILL.md nor
	// replay.yaml (and its deterministic compiled steps) is ever discarded.
	meta, _ := s.loadSessionState(ctx, acct, rec)
	existingDraft := s.resolveLocalDraft(ctx, rec, meta)

	skillID := strings.TrimSpace(payload.SkillID)
	if skillID == "" && rec.SkillID != nil && strings.TrimSpace(*rec.SkillID) != "" {
		skillID = strings.TrimSpace(*rec.SkillID)
	}
	if skillID == "" {
		skillID = mcpskills.NewULID()
	}

	description := scrubTeachText(firstNonEmpty(payload.Description, derefDraftDesc(existingDraft), rec.Goal))
	skillMD := scrubTeachText(payload.SkillMD)
	if skillMD == "" && existingDraft != nil {
		skillMD = scrubTeachText(derefStr(existingDraft.SkillMd))
	}
	if skillMD == "" {
		skillMD = renderSkillMD(name, description, meta.events)
	}
	replayYAML := scrubTeachText(payload.ReplayYAML)
	if replayYAML == "" && existingDraft != nil {
		replayYAML = scrubTeachText(derefStr(existingDraft.ReplayYaml))
	}
	if replayYAML == "" {
		replayYAML = renderReplayYAML(description, meta.events)
	}

	stepsCount := payload.StepsCount
	if stepsCount == 0 && existingDraft != nil && existingDraft.StepsCount != nil {
		stepsCount = *existingDraft.StepsCount
	}
	if stepsCount == 0 && len(meta.events) > 0 {
		stepsCount = len(meta.events)
	}

	// Store BOTH SKILL.md and replay.yaml in a canonical multi-file bundle blob.
	computedDigest, computedRef, bErr := storeSkillBundle(ctx, s.blobs, skillMD, replayYAML)
	if bErr != nil {
		return classifyApplierError(bErr)
	}
	digest := strings.TrimSpace(payload.Digest)
	if digest == "" {
		digest = computedDigest
	}
	contentRef := strings.TrimSpace(payload.ContentRef)
	if contentRef == "" || s.blobs != nil {
		// Prefer the locally stored bundle manifest ref so local skill loading
		// can read both SKILL.md and replay.yaml directly from local blobs.
		contentRef = computedRef
	}

	scope := strings.TrimSpace(payload.Scope)
	if scope == "" {
		scope = "bot"
	}
	var botIDPtr *string
	if scope == "bot" {
		b := rec.BotID
		botIDPtr = &b
	}
	author := firstNonEmpty(payload.Author, "cloud")

	savedDraft := gen.TeachDraft{
		Name:        strPtr(name),
		Description: strPtr(description),
		SkillMd:     strPtr(skillMD),
		ReplayYaml:  strPtr(replayYAML),
		StepsCount:  intPtr(stepsCount),
		CompiledAt:  &now,
	}

	meta.draft = cloneTeachDraft(&savedDraft)
	meta.updatedAt = now
	if s.blobs != nil {
		if ref, artErr := storeTeachArtifact(ctx, s.blobs, teachArtifact{
			Version:            1,
			MaxDurationSeconds: meta.maxDurationSeconds,
			TargetMode:         meta.targetMode,
			StartURL:           meta.startURL,
			DeviceID:           meta.deviceID,
			Events:             meta.events,
			Draft:              &savedDraft,
		}); artErr == nil && ref != "" {
			rec.EventsRef = &ref
		}
	}

	applyFn := func(txCtx context.Context) error {
		if s.skills != nil {
			revision := 1
			existing, gErr := s.skills.Get(txCtx, skillID)
			if gErr == nil {
				revision = existing.Revision + 1
			} else if !errors.Is(gErr, ports.ErrNotFound) {
				return gErr
			}
			if err := s.skills.Put(txCtx, mcpskills.Skill{
				ID:          skillID,
				AccountID:   acct,
				BotID:       botIDPtr,
				Name:        name,
				Description: description,
				Source:      skillSourceTeach,
				Revision:    revision,
				Digest:      digest,
				ContentRef:  contentRef,
				Enabled:     payload.Enabled,
			}); err != nil {
				return err
			}
			if s.skillRevisions != nil {
				if err := s.skillRevisions.Put(txCtx, mcpskills.SkillRevision{
					SkillID:    skillID,
					Revision:   revision,
					AccountID:  acct,
					Digest:     digest,
					ContentRef: contentRef,
					Author:     author,
					CreatedAt:  now,
				}); err != nil {
					return err
				}
			}
		}
		rec.Status = StatusSaved
		rec.SkillID = &skillID
		if rec.StoppedAt == nil {
			rec.StoppedAt = &now
		}
		return s.recordings.Put(txCtx, rec)
	}

	if s.tx != nil {
		err = s.tx.InTx(ctx, applyFn)
	} else {
		err = applyFn(ctx)
	}
	if err != nil {
		return classifyApplierError(err)
	}

	s.saveMeta(acct, sessionID, meta)

	res := okCommand(applierAck{
		SessionID: sessionID,
		BotID:     rec.BotID,
		SkillID:   skillID,
		Status:    StatusSaved,
	})
	s.recordCmdIdempotency(acct, CmdTeachDraftSave, payload.IdempotencyKey, cmd.Payload, res)
	s.logOp(ctx, acct, rec.BotID, "cmd_save_ok")
	return res, nil
}

// --- Local hugod Strict-Server HTTP Handlers ---

// LocalHandler exposes the four Teach strict-server operations for hugod so
// both local desktop/CLI calls and cloud tunnel forwards are served identically.
type LocalHandler struct {
	svc *LocalService
}

// NewLocalHandler constructs a LocalHandler backed by svc.
func NewLocalHandler(svc *LocalService) (*LocalHandler, error) {
	if svc == nil {
		return nil, fmt.Errorf("%w: local teach service must not be nil", ports.ErrInvalidInput)
	}
	return &LocalHandler{svc: svc}, nil
}

// WrapLocalServer composes h onto base so hugod serves all four teach routes
// through oapi-codegen's generated strict HTTP handler.
func WrapLocalServer(base gen.ServerInterface, h *LocalHandler) gen.ServerInterface {
	return WrapServer(base, h)
}

// authorizeLocal resolves the caller's tenant account and identity and enforces
// Casbin fail-closed on every non-owner caller (e.g. tunnel-forwarded requests).
func (h *LocalHandler) authorizeLocal(ctx context.Context, act string) (accountID, callerID string, prob *gen.Problem) {
	transport := botapp.TransportFromContext(ctx)
	ident, hasIdent := botapi.IdentityFromContext(ctx)
	caller, hasCaller := botapp.CallerFromContext(ctx)
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)

	if transport == botapp.TransportTunnel {
		actor := firstNonEmpty(principal.Subject, ident.Actor, caller.Actor)
		if actor == "" {
			return "", "", problemWith(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required")
		}
		acct := firstNonEmpty(principal.AccountID, ident.AccountID)
		if acct == "" {
			if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
				acct = strings.TrimSpace(ctxAcct)
			}
		}
		if acct == "" {
			return "", actor, problemWith(ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden")
		}
		// Non-owner tunnel callers MUST pass Casbin fail-closed.
		if h.svc.enforcer == nil {
			return acct, actor, problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable")
		}
		allowed, err := h.svc.enforcer.Enforce(ctx, actor, enforcer.DomainForAccount(acct), AuthzObject, act)
		if err != nil {
			return acct, actor, problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "authorization check failed")
		}
		if !allowed {
			return acct, actor, problemWith(ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden")
		}
		return acct, actor, nil
	}

	// Non-tunnel transports (loopback / Unix socket).
	if hasPrincipal && strings.TrimSpace(principal.Subject) != "" {
		acct := strings.TrimSpace(principal.AccountID)
		if acct == "" {
			return "", principal.Subject, problemWith(ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden")
		}
		if h.svc.enforcer == nil {
			return acct, principal.Subject, problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable")
		}
		allowed, err := h.svc.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), AuthzObject, act)
		if err != nil {
			return acct, principal.Subject, problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "authorization check failed")
		}
		if !allowed {
			return acct, principal.Subject, problemWith(ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden")
		}
		return acct, principal.Subject, nil
	}

	if (hasIdent && !ident.IsOwner) || (hasCaller && !caller.IsOwner) {
		actor := firstNonEmpty(ident.Actor, caller.Actor)
		acct := strings.TrimSpace(ident.AccountID)
		if acct == "" {
			if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
				acct = strings.TrimSpace(ctxAcct)
			}
		}
		if actor == "" || acct == "" {
			return "", actor, problemWith(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required")
		}
		if h.svc.enforcer == nil {
			return acct, actor, problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable")
		}
		allowed, err := h.svc.enforcer.Enforce(ctx, actor, enforcer.DomainForAccount(acct), AuthzObject, act)
		if err != nil {
			return acct, actor, problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "authorization check failed")
		}
		if !allowed {
			return acct, actor, problemWith(ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden")
		}
		return acct, actor, nil
	}

	// Local install owner on loopback or Unix socket: account comes ONLY from
	// verified context or configured DefaultAccountID (never spoofed headers).
	acct := ""
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
		acct = strings.TrimSpace(ctxAcct)
	}
	if acct == "" && hasIdent {
		acct = strings.TrimSpace(ident.AccountID)
	}
	if acct == "" {
		acct = h.svc.defaultAccountID
	}
	if acct == "" {
		return "", "", problemWith(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "account context required")
	}
	return acct, botapi.LocalOwnerActor, nil
}

// StartTeachSession handles local POST /api/v1/bots/{botId}/teach/sessions on hugod.
func (h *LocalHandler) StartTeachSession(ctx context.Context, req gen.StartTeachSessionRequestObject) (gen.StartTeachSessionResponseObject, error) {
	acct, callerID, authProb := h.authorizeLocal(ctx, AuthzActWrite)
	if authProb != nil {
		return startProblemResponse(authProb), nil
	}
	ctx = ports.WithAccount(ctx, acct)

	botID := strings.TrimSpace(req.BotId)
	if botID == "" || len(botID) > maxULIDLen {
		return startProblemResponse(validationProblem(ctx, "/botId", "botId must be a non-empty identifier up to 26 characters")), nil
	}
	parsed, fieldErr := parseStartRequest(req.Body)
	if fieldErr != nil {
		return startProblemResponse(validationProblem(ctx, fieldErr.Field, fieldErr.Message)), nil
	}

	canonicalPath := "/api/v1/bots/" + url.PathEscape(botID) + "/teach/sessions"
	idemKey := idempotencyKeyString(req.Params.IdempotencyKey)
	payloadHash := hashCanonical(map[string]any{
		"account_id":           acct,
		"caller_id":            callerID,
		"method":               http.MethodPost,
		"path":                 canonicalPath,
		"bot_id":               botID,
		"goal":                 parsed.goal,
		"max_duration_seconds": parsed.maxDurationSeconds,
		"target_mode":          parsed.targetMode,
		"start_url":            parsed.startURL,
		"device_id":            parsed.deviceID,
	})
	if entry, hit, conflict := h.svc.checkHTTPIdempotency(acct, callerID, http.MethodPost, canonicalPath, idemKey, payloadHash); conflict {
		return startProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		return gen.StartTeachSession200JSONResponse{
			Body:    entry.session,
			Headers: gen.StartTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	now := h.svc.clock.Now().UTC()
	if hasActive, err := h.svc.hasActiveRecording(ctx, acct, botID, now); err != nil {
		return startProblemResponse(mapStoreErr(ctx, err)), nil
	} else if hasActive {
		return startProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "bot already has an active teach recording session")), nil
	}

	maxDur := clampDurationSeconds(parsed.maxDurationSeconds)
	sessionID := mcpskills.NewULID()

	var eventsRef *string
	if h.svc.blobs != nil {
		if ref, bErr := storeTeachArtifact(ctx, h.svc.blobs, teachArtifact{
			Version:            1,
			MaxDurationSeconds: maxDur,
			TargetMode:         parsed.targetMode,
			StartURL:           parsed.startURL,
			DeviceID:           parsed.deviceID,
		}); bErr == nil && ref != "" {
			eventsRef = &ref
		}
	}

	rec := mcpskills.TeachRecording{
		ID:        sessionID,
		AccountID: acct,
		BotID:     botID,
		Goal:      parsed.goal,
		Status:    StatusRecording,
		EventsRef: eventsRef,
		StartedAt: now,
	}
	if err := h.svc.recordings.Put(ctx, rec); err != nil {
		return startProblemResponse(mapStoreErr(ctx, err)), nil
	}

	meta := sessionMeta{
		maxDurationSeconds: maxDur,
		targetMode:         parsed.targetMode,
		startURL:           parsed.startURL,
		deviceID:           parsed.deviceID,
		updatedAt:          now,
	}
	h.svc.saveMeta(acct, sessionID, meta)

	resp := recordingToSession(rec, &meta, nil, "", false)
	h.svc.recordHTTPIdempotency(acct, callerID, http.MethodPost, canonicalPath, idemKey, payloadHash, http.StatusOK, resp)
	h.svc.logOp(ctx, acct, botID, "local_start_ok")

	return gen.StartTeachSession200JSONResponse{
		Body:    cloneTeachSession(resp),
		Headers: gen.StartTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// StopTeachSession handles local POST /api/v1/teach/sessions/{sessionId}/stop on hugod.
func (h *LocalHandler) StopTeachSession(ctx context.Context, req gen.StopTeachSessionRequestObject) (gen.StopTeachSessionResponseObject, error) {
	acct, callerID, authProb := h.authorizeLocal(ctx, AuthzActWrite)
	if authProb != nil {
		return stopProblemResponse(authProb), nil
	}
	ctx = ports.WithAccount(ctx, acct)

	sessionID := strings.TrimSpace(req.SessionId)
	if sessionID == "" || len(sessionID) > maxULIDLen {
		return stopProblemResponse(validationProblem(ctx, "/sessionId", "sessionId must be a non-empty identifier up to 26 characters")), nil
	}
	parsed, fieldErr := parseStopRequest(req.Body)
	if fieldErr != nil {
		return stopProblemResponse(validationProblem(ctx, fieldErr.Field, fieldErr.Message)), nil
	}

	canonicalPath := "/api/v1/teach/sessions/" + url.PathEscape(sessionID) + "/stop"
	idemKey := idempotencyKeyString(req.Params.IdempotencyKey)
	payloadHash := hashCanonical(map[string]any{
		"account_id": acct,
		"caller_id":  callerID,
		"method":     http.MethodPost,
		"path":       canonicalPath,
		"session_id": sessionID,
		"events":     parsed.events,
		"events_ref": parsed.eventsRef,
		"reason":     parsed.reason,
		"compile":    parsed.compile,
	})
	if entry, hit, conflict := h.svc.checkHTTPIdempotency(acct, callerID, http.MethodPost, canonicalPath, idemKey, payloadHash); conflict {
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		return gen.StopTeachSession200JSONResponse{
			Body:    entry.session,
			Headers: gen.StopTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	rec, err := h.svc.recordings.Get(ctx, sessionID)
	if err != nil {
		return stopProblemResponse(mapStoreErr(ctx, err)), nil
	}

	now := h.svc.clock.Now().UTC()
	meta, _ := h.svc.loadSessionState(ctx, acct, rec)
	capDur := durationCapFromMeta(meta)
	if rec.Status == StatusRecording && now.Sub(rec.StartedAt) > capDur {
		rec.Status = StatusExpired
		rec.StoppedAt = &now
		if putErr := h.svc.recordings.Put(ctx, rec); putErr != nil {
			return stopProblemResponse(mapStoreErr(ctx, putErr)), nil
		}
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session exceeded maximum recording duration and expired")), nil
	}
	if rec.Status == StatusSaved || rec.Status == StatusExpired {
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session is already in terminal state "+rec.Status)), nil
	}

	var compiled *gen.TeachDraft
	switch {
	case parsed.reason == "cancelled" || parsed.reason == "timeout":
		rec.Status = StatusExpired
	case !parsed.compile:
		rec.Status = StatusCompiling
	default:
		d := compileDraft(rec.Goal, parsed.events, now)
		compiled = &d
		rec.Status = StatusDrafted
	}
	rec.StoppedAt = &now
	meta.draft = cloneTeachDraft(compiled)
	meta.events = append([]TeachEvent(nil), parsed.events...)
	meta.updatedAt = now

	hasExternalOrInlineEvents := parsed.eventsRef != "" || len(parsed.events) > 0
	if parsed.eventsRef != "" {
		ref := parsed.eventsRef
		rec.EventsRef = &ref
	} else if h.svc.blobs != nil {
		if ref, bErr := storeTeachArtifact(ctx, h.svc.blobs, teachArtifact{
			Version:            1,
			MaxDurationSeconds: meta.maxDurationSeconds,
			TargetMode:         meta.targetMode,
			StartURL:           meta.startURL,
			DeviceID:           meta.deviceID,
			Events:             parsed.events,
			Draft:              compiled,
		}); bErr == nil && ref != "" {
			rec.EventsRef = &ref
		}
	}

	if err := h.svc.recordings.Put(ctx, rec); err != nil {
		return stopProblemResponse(mapStoreErr(ctx, err)), nil
	}
	h.svc.saveMeta(acct, sessionID, meta)

	resp := recordingToSession(rec, &meta, compiled, "", false)
	if !hasExternalOrInlineEvents && botapp.TransportFromContext(ctx) == botapp.TransportTunnel {
		resp.EventsRef = nil
	}
	h.svc.recordHTTPIdempotency(acct, callerID, http.MethodPost, canonicalPath, idemKey, payloadHash, http.StatusOK, resp)
	h.svc.logOp(ctx, acct, rec.BotID, "local_stop_ok")

	return gen.StopTeachSession200JSONResponse{
		Body:    cloneTeachSession(resp),
		Headers: gen.StopTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// GetTeachDraft handles local GET /api/v1/teach/sessions/{sessionId}/draft on hugod.
func (h *LocalHandler) GetTeachDraft(ctx context.Context, req gen.GetTeachDraftRequestObject) (gen.GetTeachDraftResponseObject, error) {
	acct, _, authProb := h.authorizeLocal(ctx, AuthzActRead)
	if authProb != nil {
		return getDraftProblemResponse(authProb), nil
	}
	ctx = ports.WithAccount(ctx, acct)

	sessionID := strings.TrimSpace(req.SessionId)
	if sessionID == "" || len(sessionID) > maxULIDLen {
		return getDraftProblemResponse(validationProblem(ctx, "/sessionId", "sessionId must be a non-empty identifier up to 26 characters")), nil
	}

	rec, err := h.svc.recordings.Get(ctx, sessionID)
	if err != nil {
		return getDraftProblemResponse(mapStoreErr(ctx, err)), nil
	}

	now := h.svc.clock.Now().UTC()
	meta, hasMeta := h.svc.loadSessionState(ctx, acct, rec)
	capDur := durationCapFromMeta(meta)
	if rec.Status == StatusRecording && now.Sub(rec.StartedAt) > capDur {
		rec.Status = StatusExpired
		rec.StoppedAt = &now
		if putErr := h.svc.recordings.Put(ctx, rec); putErr != nil {
			return getDraftProblemResponse(mapStoreErr(ctx, putErr)), nil
		}
	}

	draft := h.svc.resolveLocalDraft(ctx, rec, meta)
	var metaPtr *sessionMeta
	if hasMeta {
		metaPtr = &meta
	}
	resp := recordingToSession(rec, metaPtr, draft, "", false)
	h.svc.logOp(ctx, acct, rec.BotID, "local_get_draft_ok")

	return gen.GetTeachDraft200JSONResponse{
		Body:    resp,
		Headers: gen.GetTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// SaveTeachDraft handles local POST /api/v1/teach/sessions/{sessionId}/save on hugod.
func (h *LocalHandler) SaveTeachDraft(ctx context.Context, req gen.SaveTeachDraftRequestObject) (gen.SaveTeachDraftResponseObject, error) {
	acct, callerID, authProb := h.authorizeLocal(ctx, AuthzActWrite)
	if authProb != nil {
		return saveProblemResponse(authProb), nil
	}
	ctx = ports.WithAccount(ctx, acct)

	sessionID := strings.TrimSpace(req.SessionId)
	if sessionID == "" || len(sessionID) > maxULIDLen {
		return saveProblemResponse(validationProblem(ctx, "/sessionId", "sessionId must be a non-empty identifier up to 26 characters")), nil
	}
	parsed, fieldErr := parseSaveRequest(req.Body)
	if fieldErr != nil {
		return saveProblemResponse(validationProblem(ctx, fieldErr.Field, fieldErr.Message)), nil
	}

	canonicalPath := "/api/v1/teach/sessions/" + url.PathEscape(sessionID) + "/save"
	idemKey := idempotencyKeyString(req.Params.IdempotencyKey)
	payloadHash := hashCanonical(map[string]any{
		"account_id":  acct,
		"caller_id":   callerID,
		"method":      http.MethodPost,
		"path":        canonicalPath,
		"session_id":  sessionID,
		"name":        parsed.name,
		"description": parsed.description,
		"skill_md":    parsed.skillMD,
		"replay_yaml": parsed.replayYAML,
		"enabled":     parsed.enabled,
		"scope":       parsed.scope,
		"skill_id":    parsed.skillID,
	})
	if entry, hit, conflict := h.svc.checkHTTPIdempotency(acct, callerID, http.MethodPost, canonicalPath, idemKey, payloadHash); conflict {
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		return gen.SaveTeachDraft200JSONResponse{
			Body:    entry.session,
			Headers: gen.SaveTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	rec, err := h.svc.recordings.Get(ctx, sessionID)
	if err != nil {
		return saveProblemResponse(mapStoreErr(ctx, err)), nil
	}
	switch rec.Status {
	case StatusExpired:
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "cannot save an expired teach session")), nil
	case StatusRecording:
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session must be stopped before saving")), nil
	case StatusCompiling:
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session draft is still compiling")), nil
	}

	// Preserve existing compiled SKILL.md, replay.yaml, and deterministic steps
	// when the caller omits explicit overrides.
	meta, _ := h.svc.loadSessionState(ctx, acct, rec)
	existingDraft := h.svc.resolveLocalDraft(ctx, rec, meta)
	description := firstNonEmpty(parsed.description, derefDraftDesc(existingDraft), rec.Goal)
	skillMD := parsed.skillMD
	if skillMD == "" && existingDraft != nil {
		skillMD = derefStr(existingDraft.SkillMd)
	}
	if skillMD == "" {
		skillMD = renderSkillMD(parsed.name, description, meta.events)
	}
	replayYAML := parsed.replayYAML
	if replayYAML == "" && existingDraft != nil {
		replayYAML = derefStr(existingDraft.ReplayYaml)
	}
	if replayYAML == "" {
		replayYAML = renderReplayYAML(description, meta.events)
	}
	stepsCount := len(meta.events)
	if existingDraft != nil && existingDraft.StepsCount != nil && *existingDraft.StepsCount > stepsCount {
		stepsCount = *existingDraft.StepsCount
	}

	cmdPayload, _ := json.Marshal(SaveDraftCommand{
		IdempotencyKey: idemKey,
		SessionID:      sessionID,
		BotID:          rec.BotID,
		SkillID:        parsed.skillID,
		Name:           parsed.name,
		Description:    description,
		SkillMD:        skillMD,
		ReplayYAML:     replayYAML,
		StepsCount:     stepsCount,
		Scope:          parsed.scope,
		Enabled:        parsed.enabled,
		Author:         callerID,
	})
	res, err := h.svc.applySaveCommand(ctx, ports.Command{
		AccountID: acct,
		Type:      CmdTeachDraftSave,
		Payload:   cmdPayload,
	})
	if err != nil {
		return saveProblemResponse(mapStoreErr(ctx, err)), nil
	}
	if res.Rejected {
		switch res.Reason {
		case "not_found":
			return saveProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "teach session not found")), nil
		case "conflict", "idempotency_conflict":
			return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, res.Reason)), nil
		default:
			return saveProblemResponse(validationProblem(ctx, "", res.Reason)), nil
		}
	}

	updated, err := h.svc.recordings.Get(ctx, sessionID)
	if err != nil {
		return saveProblemResponse(mapStoreErr(ctx, err)), nil
	}
	meta, hasMeta := h.svc.loadSessionState(ctx, acct, updated)
	var metaPtr *sessionMeta
	if hasMeta {
		metaPtr = &meta
	}
	resp := recordingToSession(updated, metaPtr, meta.draft, "", false)
	h.svc.recordHTTPIdempotency(acct, callerID, http.MethodPost, canonicalPath, idemKey, payloadHash, http.StatusOK, resp)
	h.svc.logOp(ctx, acct, updated.BotID, "local_save_ok")

	return gen.SaveTeachDraft200JSONResponse{
		Body:    cloneTeachSession(resp),
		Headers: gen.SaveTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// TunnelAccountMiddleware extracts X-Hugo-Account, X-Hugo-Actor, and
// X-Hugo-Scopes ONLY when the request arrived over a verified
// botapp.TransportTunnel stream. On loopback or Unix socket transports those
// headers are ignored completely to prevent header spoofing.
func TunnelAccountMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if botapp.TransportFromContext(r.Context()) != botapp.TransportTunnel {
			next.ServeHTTP(w, r)
			return
		}

		actor := strings.TrimSpace(r.Header.Get(botapi.HeaderActor))
		if !isValidHeaderToken(actor) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="hugod"`)
			httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return
		}

		ctx := r.Context()
		acct := ""
		if rawAcct := strings.TrimSpace(r.Header.Get(botapi.HeaderAccount)); rawAcct != "" {
			if !isValidHeaderToken(rawAcct) {
				httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid account header"))
				return
			}
			acct = rawAcct
			ctx = ports.WithAccount(ctx, acct)
		} else if existing, ok := ports.AccountFromContext(ctx); ok {
			acct = strings.TrimSpace(existing)
		}

		scopes := botapi.ParseScopes(r.Header.Get(botapi.HeaderScopes))
		ctx = botapi.WithIdentity(ctx, botapi.Identity{
			Actor:     actor,
			AccountID: acct,
			Transport: botapp.TransportTunnel,
			IsOwner:   false,
			Scopes:    scopes,
		})
		ctx = botapp.WithCaller(ctx, botapp.CallerIdentity{
			Transport: botapp.TransportTunnel,
			IsOwner:   false,
			Actor:     actor,
			Scopes:    scopes,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func isValidHeaderToken(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// --- Applier Helper Functions ---

func prepareCommandContext(ctx context.Context, cmd ports.Command) (context.Context, string, ports.CommandResult, bool) {
	cmdAcct := strings.TrimSpace(cmd.AccountID)
	ctxAcct, hasCtxAcct := ports.AccountFromContext(ctx)
	if cmdAcct == "" {
		cmdAcct = strings.TrimSpace(ctxAcct)
	}
	if cmdAcct == "" {
		return ctx, "", rejectCommand("missing_account"), false
	}
	if hasCtxAcct && strings.TrimSpace(ctxAcct) != "" && strings.TrimSpace(ctxAcct) != cmdAcct {
		return ctx, "", rejectCommand("account_mismatch"), false
	}
	return ports.WithAccount(ctx, cmdAcct), cmdAcct, ports.CommandResult{}, true
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}

func classifyApplierError(err error) (ports.CommandResult, error) {
	switch {
	case errors.Is(err, ports.ErrInvalidInput):
		return rejectCommand("invalid_input"), nil
	case errors.Is(err, ports.ErrNotFound):
		return rejectCommand("not_found"), nil
	case errors.Is(err, ports.ErrConflict):
		return rejectCommand("conflict"), nil
	case errors.Is(err, ports.ErrMissingAccount):
		return rejectCommand("missing_account"), nil
	default:
		// Transient storage errors return err so the command runner retries.
		return ports.CommandResult{}, err
	}
}

func scrubEvents(events []TeachEvent) []TeachEvent {
	if len(events) == 0 {
		return nil
	}
	out := make([]TeachEvent, len(events))
	for i, ev := range events {
		out[i] = TeachEvent{
			Kind:      strings.TrimSpace(ev.Kind),
			Target:    scrubTeachText(ev.Target),
			URL:       scrubTeachURL(ev.URL),
			Selector:  scrubTeachText(ev.Selector),
			Label:     scrubTeachText(ev.Label),
			TextHint:  scrubTeachText(ev.TextHint),
			Timestamp: strings.TrimSpace(ev.Timestamp),
		}
	}
	return out
}

func derefDraftDesc(d *gen.TeachDraft) string {
	if d == nil {
		return ""
	}
	return derefStr(d.Description)
}

func (s *LocalService) hasActiveRecording(ctx context.Context, acct, botID string, now time.Time) (bool, error) {
	cursor := ""
	for {
		page, err := s.recordings.List(ctx, ports.ListOpts{
			Limit:  100,
			Cursor: cursor,
			Filter: map[string]string{
				"bot_id": botID,
				"status": StatusRecording,
			},
		})
		if err != nil {
			return false, err
		}
		for _, existing := range page.Items {
			if existing.BotID != botID || existing.Status != StatusRecording {
				continue
			}
			meta, _ := s.loadSessionState(ctx, acct, existing)
			capDur := durationCapFromMeta(meta)
			if now.Sub(existing.StartedAt) > capDur {
				existing.Status = StatusExpired
				existing.StoppedAt = &now
				if putErr := s.recordings.Put(ctx, existing); putErr != nil {
					return false, putErr
				}
				continue
			}
			return true, nil
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return false, nil
}

func (s *LocalService) loadSessionState(ctx context.Context, acct string, rec mcpskills.TeachRecording) (sessionMeta, bool) {
	if m, ok := s.loadMeta(acct, rec.ID); ok {
		return m, true
	}
	if rec.EventsRef != nil {
		if art, ok := loadTeachArtifact(ctx, s.blobs, *rec.EventsRef); ok {
			m := sessionMeta{
				maxDurationSeconds: clampDurationSecondsOrZero(art.MaxDurationSeconds),
				targetMode:         art.TargetMode,
				startURL:           art.StartURL,
				deviceID:           art.DeviceID,
				draft:              cloneTeachDraft(art.Draft),
				events:             append([]TeachEvent(nil), art.Events...),
				updatedAt:          s.clock.Now().UTC(),
			}
			s.saveMeta(acct, rec.ID, m)
			return m, true
		}
	}
	return sessionMeta{}, false
}

func (s *LocalService) resolveLocalDraft(ctx context.Context, rec mcpskills.TeachRecording, meta sessionMeta) *gen.TeachDraft {
	if meta.draft != nil {
		return cloneTeachDraft(meta.draft)
	}
	if rec.EventsRef != nil && strings.TrimSpace(*rec.EventsRef) != "" {
		if art, ok := loadTeachArtifact(ctx, s.blobs, *rec.EventsRef); ok && art.Draft != nil {
			return cloneTeachDraft(art.Draft)
		}
	}
	if rec.Status == StatusDrafted || rec.Status == StatusSaved {
		ts := rec.StartedAt
		if rec.StoppedAt != nil && !rec.StoppedAt.IsZero() {
			ts = *rec.StoppedAt
		}
		d := compileDraft(rec.Goal, meta.events, ts)
		return &d
	}
	return nil
}

func (s *LocalService) saveMeta(accountID, sessionID string, m sessionMeta) {
	now := s.clock.Now().UTC()
	m.updatedAt = now
	m.draft = cloneTeachDraft(m.draft)
	if len(m.events) > 0 {
		m.events = append([]TeachEvent(nil), m.events...)
	}
	s.mu.Lock()
	evictMetaMapLocked(s.meta, now)
	s.meta[sessionMetaKey{accountID: accountID, sessionID: sessionID}] = m
	s.mu.Unlock()
}

func (s *LocalService) loadMeta(accountID, sessionID string) (sessionMeta, bool) {
	now := s.clock.Now().UTC()
	s.mu.RLock()
	m, ok := s.meta[sessionMetaKey{accountID: accountID, sessionID: sessionID}]
	s.mu.RUnlock()
	if !ok || (!m.updatedAt.IsZero() && now.Sub(m.updatedAt) > cacheTTL) {
		return sessionMeta{}, false
	}
	m.draft = cloneTeachDraft(m.draft)
	if len(m.events) > 0 {
		m.events = append([]TeachEvent(nil), m.events...)
	}
	return m, true
}

func (s *LocalService) checkCmdIdempotency(acct, cmdType, key string, rawPayload []byte) (ports.CommandResult, bool, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return ports.CommandResult{}, false, false
	}
	now := s.clock.Now().UTC()
	hash := hashBytes(rawPayload)
	s.mu.RLock()
	entry, ok := s.cmdIdem[applierIdemKey{accountID: acct, cmdType: cmdType, key: key}]
	s.mu.RUnlock()
	if !ok || (!entry.updatedAt.IsZero() && now.Sub(entry.updatedAt) > cacheTTL) {
		return ports.CommandResult{}, false, false
	}
	if entry.payloadHash != hash {
		return ports.CommandResult{}, false, true
	}
	res := entry.result
	if len(res.Data) > 0 {
		cp := make([]byte, len(res.Data))
		copy(cp, res.Data)
		res.Data = cp
		var ack applierAck
		if json.Unmarshal(res.Data, &ack) == nil {
			ack.Idempotent = true
			if b, err := json.Marshal(ack); err == nil {
				res.Data = b
			}
		}
	}
	return res, true, false
}

func (s *LocalService) recordCmdIdempotency(acct, cmdType, key string, rawPayload []byte, res ports.CommandResult) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	now := s.clock.Now().UTC()
	cp := res
	if len(res.Data) > 0 {
		cp.Data = append([]byte(nil), res.Data...)
	}
	s.mu.Lock()
	evictCmdIdemMapLocked(s.cmdIdem, now)
	s.cmdIdem[applierIdemKey{accountID: acct, cmdType: cmdType, key: key}] = applierIdemEntry{
		payloadHash: hashBytes(rawPayload),
		result:      cp,
		updatedAt:   now,
	}
	s.mu.Unlock()
}

func (s *LocalService) checkHTTPIdempotency(acct, callerID, method, path, key, payloadHash string) (idempotencyEntry, bool, bool) {
	if key == "" {
		return idempotencyEntry{}, false, false
	}
	now := s.clock.Now().UTC()
	s.mu.RLock()
	entry, ok := s.httpIdem[localHTTPIdemKey{accountID: acct, callerID: callerID, method: method, path: path, key: key}]
	s.mu.RUnlock()
	if !ok || (!entry.updatedAt.IsZero() && now.Sub(entry.updatedAt) > cacheTTL) {
		return idempotencyEntry{}, false, false
	}
	if entry.payloadHash != payloadHash {
		return idempotencyEntry{}, false, true
	}
	entry.session = cloneTeachSession(entry.session)
	return entry, true, false
}

func (s *LocalService) recordHTTPIdempotency(acct, callerID, method, path, key, payloadHash string, statusCode int, session gen.TeachSession) {
	if key == "" {
		return
	}
	now := s.clock.Now().UTC()
	s.mu.Lock()
	evictLocalHTTPIdemMapLocked(s.httpIdem, now)
	s.httpIdem[localHTTPIdemKey{accountID: acct, callerID: callerID, method: method, path: path, key: key}] = idempotencyEntry{
		payloadHash: payloadHash,
		statusCode:  statusCode,
		session:     cloneTeachSession(session),
		updatedAt:   now,
	}
	s.mu.Unlock()
}

func evictCmdIdemMapLocked(m map[applierIdemKey]applierIdemEntry, now time.Time) {
	if len(m) < maxCacheEntries {
		return
	}
	for k, v := range m {
		if !v.updatedAt.IsZero() && now.Sub(v.updatedAt) > cacheTTL {
			delete(m, k)
		}
	}
	for len(m) >= maxCacheEntries {
		var oldestKey applierIdemKey
		var oldestTime time.Time
		first := true
		for k, v := range m {
			if first || v.updatedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.updatedAt
				first = false
			}
		}
		if first {
			break
		}
		delete(m, oldestKey)
	}
}

func evictLocalHTTPIdemMapLocked(m map[localHTTPIdemKey]idempotencyEntry, now time.Time) {
	if len(m) < maxCacheEntries {
		return
	}
	for k, v := range m {
		if !v.updatedAt.IsZero() && now.Sub(v.updatedAt) > cacheTTL {
			delete(m, k)
		}
	}
	for len(m) >= maxCacheEntries {
		var oldestKey localHTTPIdemKey
		var oldestTime time.Time
		first := true
		for k, v := range m {
			if first || v.updatedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.updatedAt
				first = false
			}
		}
		if first {
			break
		}
		delete(m, oldestKey)
	}
}

func (s *LocalService) logOp(ctx context.Context, accountID, botID, outcome string) {
	if s.logger == nil {
		return
	}
	s.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func hashBytes(b []byte) string {
	return hashCanonical(string(b))
}

func okCommand(data any) ports.CommandResult {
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

func rejectCommand(reason string) ports.CommandResult {
	return ports.CommandResult{
		Rejected: true,
		Reason:   reason,
	}
}

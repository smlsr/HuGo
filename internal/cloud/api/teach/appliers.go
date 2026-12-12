package teach

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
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
}

// LocalConfig configures a bot-side (hugod) LocalService.
type LocalConfig struct {
	Recordings     ports.TeachRecordingRepo[mcpskills.TeachRecording]
	Skills         ports.SkillRepo[mcpskills.Skill]
	SkillRevisions ports.Repo[mcpskills.SkillRevision]
	Blobs          ports.Blobs
	Tx             ports.Tx
	Clock          ports.Clock
	Logger         *slog.Logger
	Tracer         trace.Tracer
}

// LocalService implements bot-side teach state transitions, draft compilation,
// command appliers, and local hugod HTTP handlers for the four teach operations.
type LocalService struct {
	recordings     ports.TeachRecordingRepo[mcpskills.TeachRecording]
	skills         ports.SkillRepo[mcpskills.Skill]
	skillRevisions ports.Repo[mcpskills.SkillRevision]
	blobs          ports.Blobs
	tx             ports.Tx
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer

	mu       sync.RWMutex
	cmdIdem  map[applierIdemKey]applierIdemEntry
	httpIdem map[idempotencyKey]idempotencyEntry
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
		recordings:     cfg.Recordings,
		skills:         cfg.Skills,
		skillRevisions: cfg.SkillRevisions,
		blobs:          cfg.Blobs,
		tx:             cfg.Tx,
		clock:          clk,
		logger:         logger,
		tracer:         tracer,
		cmdIdem:        make(map[applierIdemKey]applierIdemEntry),
		httpIdem:       make(map[idempotencyKey]idempotencyEntry),
		meta:           make(map[sessionMetaKey]sessionMeta),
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
	if strings.TrimSpace(payload.BotID) == "" || len(strings.TrimSpace(payload.BotID)) > maxULIDLen {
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
	maxDur := payload.MaxDurationSeconds
	if maxDur == 0 {
		maxDur = MaxSessionDurationSeconds
	}
	targetMode := strings.TrimSpace(payload.TargetMode)
	if targetMode == "" {
		targetMode = TargetModeBotBrowser
	}

	now := s.clock.Now().UTC()
	rec := mcpskills.TeachRecording{
		ID:        sessionID,
		AccountID: acct,
		BotID:     strings.TrimSpace(payload.BotID),
		Goal:      scrubTeachText(strings.TrimSpace(payload.Goal)),
		Status:    StatusRecording,
		StartedAt: now,
	}
	if err := s.recordings.Put(ctx, rec); err != nil {
		return classifyApplierError(err)
	}

	s.saveMeta(acct, sessionID, sessionMeta{
		maxDurationSeconds: maxDur,
		targetMode:         targetMode,
		startURL:           strings.TrimSpace(payload.StartURL),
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
	reason := strings.TrimSpace(payload.Reason)
	if reason == "" {
		reason = "completed"
	}
	compile := true
	if payload.Compile != nil {
		compile = *payload.Compile
	}

	var compiled *gen.TeachDraft
	switch {
	case reason == "cancelled":
		rec.Status = StatusExpired
	case !compile:
		rec.Status = StatusCompiling
	default:
		d := compileDraft(rec.Goal, scrubEvents(payload.Events), now)
		compiled = &d
		rec.Status = StatusDrafted
	}
	rec.StoppedAt = &now
	if strings.TrimSpace(payload.EventsRef) != "" {
		ref := strings.TrimSpace(payload.EventsRef)
		rec.EventsRef = &ref
	} else if compiled != nil && s.blobs != nil {
		if raw, mErr := json.Marshal(teachArtifact{Version: 1, Events: scrubEvents(payload.Events), Draft: *compiled}); mErr == nil {
			if info, bErr := s.blobs.Put(ctx, bytes.NewReader(raw), "application/json"); bErr == nil {
				rs := "sha256:" + info.SHA256
				rec.EventsRef = &rs
			}
		}
	}

	if err := s.recordings.Put(ctx, rec); err != nil {
		return classifyApplierError(err)
	}

	meta, _ := s.loadMeta(acct, sessionID)
	meta.draft = compiled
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
	if rec.Status == StatusExpired {
		return rejectCommand("conflict"), nil
	}

	skillID := strings.TrimSpace(payload.SkillID)
	if skillID == "" {
		skillID = mcpskills.NewULID()
	}
	description := scrubTeachText(firstNonEmpty(payload.Description, rec.Goal))
	skillMD := scrubTeachText(payload.SkillMD)
	if skillMD == "" {
		skillMD = renderSkillMD(name, description, nil)
	}
	replayYAML := scrubTeachText(payload.ReplayYAML)
	if replayYAML == "" {
		replayYAML = renderReplayYAML(description, nil)
	}

	digest := strings.TrimSpace(payload.Digest)
	contentRef := strings.TrimSpace(payload.ContentRef)
	if digest == "" || contentRef == "" {
		bundleBytes, _ := json.Marshal(map[string]string{
			"SKILL.md":    skillMD,
			"replay.yaml": replayYAML,
		})
		sum := sha256.Sum256(bundleBytes)
		if digest == "" {
			digest = "sha256:" + hex.EncodeToString(sum[:])
		}
		if contentRef == "" {
			contentRef = digest
			if s.blobs != nil {
				if info, bErr := s.blobs.Put(ctx, bytes.NewReader(bundleBytes), "application/json"); bErr == nil {
					contentRef = "sha256:" + info.SHA256
				}
			}
		}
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

	applyFn := func(txCtx context.Context) error {
		if s.skills != nil {
			revision := 1
			if existing, gErr := s.skills.Get(txCtx, skillID); gErr == nil {
				revision = existing.Revision + 1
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

	meta, _ := s.loadMeta(acct, sessionID)
	meta.draft = &gen.TeachDraft{
		Name:        strPtr(name),
		Description: strPtr(description),
		SkillMd:     strPtr(skillMD),
		ReplayYaml:  strPtr(replayYAML),
		CompiledAt:  &now,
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

// StartTeachSession handles local POST /api/v1/bots/{botId}/teach/sessions on hugod.
func (h *LocalHandler) StartTeachSession(ctx context.Context, req gen.StartTeachSessionRequestObject) (gen.StartTeachSessionResponseObject, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return startProblemResponse(problemWith(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "account context required")), nil
	}
	botID := strings.TrimSpace(req.BotId)
	if botID == "" || len(botID) > maxULIDLen {
		return startProblemResponse(validationProblem(ctx, "/botId", "botId must be a non-empty identifier up to 26 characters")), nil
	}
	parsed, fieldErr := parseStartRequest(req.Body)
	if fieldErr != nil {
		return startProblemResponse(validationProblem(ctx, fieldErr.Field, fieldErr.Message)), nil
	}

	idemKey := idempotencyKeyString(req.Params.IdempotencyKey)
	payloadHash := hashCanonical(map[string]any{
		"bot_id":               botID,
		"goal":                 parsed.goal,
		"max_duration_seconds": parsed.maxDurationSeconds,
		"target_mode":          parsed.targetMode,
		"start_url":            parsed.startURL,
	})
	if cached, hit, conflict := h.svc.checkHTTPIdempotency(acct, "startTeachSession", idemKey, payloadHash); conflict {
		return startProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		return gen.StartTeachSession200JSONResponse{
			Body:    cached,
			Headers: gen.StartTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	now := h.svc.clock.Now().UTC()
	sessionID := mcpskills.NewULID()
	rec := mcpskills.TeachRecording{
		ID:        sessionID,
		AccountID: acct,
		BotID:     botID,
		Goal:      parsed.goal,
		Status:    StatusRecording,
		StartedAt: now,
	}
	if err := h.svc.recordings.Put(ctx, rec); err != nil {
		return startProblemResponse(mapStoreErr(ctx, err)), nil
	}

	meta := sessionMeta{
		maxDurationSeconds: parsed.maxDurationSeconds,
		targetMode:         parsed.targetMode,
		startURL:           parsed.startURL,
		deviceID:           parsed.deviceID,
	}
	h.svc.saveMeta(acct, sessionID, meta)

	resp := recordingToSession(rec, &meta, nil, "", false)
	h.svc.recordHTTPIdempotency(acct, "startTeachSession", idemKey, payloadHash, resp)
	h.svc.logOp(ctx, acct, botID, "local_start_ok")

	return gen.StartTeachSession200JSONResponse{
		Body:    resp,
		Headers: gen.StartTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// StopTeachSession handles local POST /api/v1/teach/sessions/{sessionId}/stop on hugod.
func (h *LocalHandler) StopTeachSession(ctx context.Context, req gen.StopTeachSessionRequestObject) (gen.StopTeachSessionResponseObject, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return stopProblemResponse(problemWith(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "account context required")), nil
	}
	sessionID := strings.TrimSpace(req.SessionId)
	if sessionID == "" || len(sessionID) > maxULIDLen {
		return stopProblemResponse(validationProblem(ctx, "/sessionId", "sessionId must be a non-empty identifier up to 26 characters")), nil
	}
	parsed, fieldErr := parseStopRequest(req.Body)
	if fieldErr != nil {
		return stopProblemResponse(validationProblem(ctx, fieldErr.Field, fieldErr.Message)), nil
	}

	idemKey := idempotencyKeyString(req.Params.IdempotencyKey)
	payloadHash := hashCanonical(map[string]any{
		"session_id": sessionID,
		"events":     parsed.events,
		"events_ref": parsed.eventsRef,
		"reason":     parsed.reason,
		"compile":    parsed.compile,
	})
	if cached, hit, conflict := h.svc.checkHTTPIdempotency(acct, "stopTeachSession", idemKey, payloadHash); conflict {
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		return gen.StopTeachSession200JSONResponse{
			Body:    cached,
			Headers: gen.StopTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	rec, err := h.svc.recordings.Get(ctx, sessionID)
	if err != nil {
		return stopProblemResponse(mapStoreErr(ctx, err)), nil
	}
	if rec.Status == StatusSaved || rec.Status == StatusExpired {
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session is already in terminal state "+rec.Status)), nil
	}

	now := h.svc.clock.Now().UTC()
	var compiled *gen.TeachDraft
	switch {
	case parsed.reason == "cancelled":
		rec.Status = StatusExpired
	case !parsed.compile:
		rec.Status = StatusCompiling
	default:
		d := compileDraft(rec.Goal, parsed.events, now)
		compiled = &d
		rec.Status = StatusDrafted
	}
	rec.StoppedAt = &now
	if parsed.eventsRef != "" {
		ref := parsed.eventsRef
		rec.EventsRef = &ref
	} else if compiled != nil && h.svc.blobs != nil {
		if raw, mErr := json.Marshal(teachArtifact{Version: 1, Events: parsed.events, Draft: *compiled}); mErr == nil {
			if info, bErr := h.svc.blobs.Put(ctx, bytes.NewReader(raw), "application/json"); bErr == nil {
				rs := "sha256:" + info.SHA256
				rec.EventsRef = &rs
			}
		}
	}

	if err := h.svc.recordings.Put(ctx, rec); err != nil {
		return stopProblemResponse(mapStoreErr(ctx, err)), nil
	}
	meta, _ := h.svc.loadMeta(acct, sessionID)
	meta.draft = compiled
	h.svc.saveMeta(acct, sessionID, meta)

	resp := recordingToSession(rec, &meta, compiled, "", false)
	h.svc.recordHTTPIdempotency(acct, "stopTeachSession", idemKey, payloadHash, resp)
	h.svc.logOp(ctx, acct, rec.BotID, "local_stop_ok")

	return gen.StopTeachSession200JSONResponse{
		Body:    resp,
		Headers: gen.StopTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// GetTeachDraft handles local GET /api/v1/teach/sessions/{sessionId}/draft on hugod.
func (h *LocalHandler) GetTeachDraft(ctx context.Context, req gen.GetTeachDraftRequestObject) (gen.GetTeachDraftResponseObject, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return getDraftProblemResponse(problemWith(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "account context required")), nil
	}
	sessionID := strings.TrimSpace(req.SessionId)
	if sessionID == "" || len(sessionID) > maxULIDLen {
		return getDraftProblemResponse(validationProblem(ctx, "/sessionId", "sessionId must be a non-empty identifier up to 26 characters")), nil
	}

	rec, err := h.svc.recordings.Get(ctx, sessionID)
	if err != nil {
		return getDraftProblemResponse(mapStoreErr(ctx, err)), nil
	}

	meta, hasMeta := h.svc.loadMeta(acct, sessionID)
	draft := meta.draft
	if draft == nil && rec.EventsRef != nil && h.svc.blobs != nil {
		sha := strings.TrimPrefix(strings.TrimSpace(*rec.EventsRef), "sha256:")
		if rc, _, bErr := h.svc.blobs.Get(ctx, sha); bErr == nil {
			raw, _ := io.ReadAll(io.LimitReader(rc, maxBlobArtifactBytes))
			_ = rc.Close()
			var art teachArtifact
			if json.Unmarshal(raw, &art) == nil && (art.Draft.Name != nil || art.Draft.SkillMd != nil) {
				draft = &art.Draft
			}
		}
	}
	if draft == nil && (rec.Status == StatusDrafted || rec.Status == StatusSaved) {
		ts := rec.StartedAt
		if rec.StoppedAt != nil {
			ts = *rec.StoppedAt
		}
		d := compileDraft(rec.Goal, nil, ts)
		draft = &d
	}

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
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return saveProblemResponse(problemWith(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "account context required")), nil
	}
	sessionID := strings.TrimSpace(req.SessionId)
	if sessionID == "" || len(sessionID) > maxULIDLen {
		return saveProblemResponse(validationProblem(ctx, "/sessionId", "sessionId must be a non-empty identifier up to 26 characters")), nil
	}
	parsed, fieldErr := parseSaveRequest(req.Body)
	if fieldErr != nil {
		return saveProblemResponse(validationProblem(ctx, fieldErr.Field, fieldErr.Message)), nil
	}

	idemKey := idempotencyKeyString(req.Params.IdempotencyKey)
	payloadHash := hashCanonical(map[string]any{
		"session_id":  sessionID,
		"name":        parsed.name,
		"description": parsed.description,
		"skill_md":    parsed.skillMD,
		"replay_yaml": parsed.replayYAML,
		"enabled":     parsed.enabled,
		"scope":       parsed.scope,
	})
	if cached, hit, conflict := h.svc.checkHTTPIdempotency(acct, "saveTeachDraft", idemKey, payloadHash); conflict {
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		return gen.SaveTeachDraft200JSONResponse{
			Body:    cached,
			Headers: gen.SaveTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	rec, err := h.svc.recordings.Get(ctx, sessionID)
	if err != nil {
		return saveProblemResponse(mapStoreErr(ctx, err)), nil
	}
	if rec.Status == StatusExpired {
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "cannot save an expired teach session")), nil
	}
	if rec.Status == StatusRecording {
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session must be stopped before saving")), nil
	}

	cmdPayload, _ := json.Marshal(SaveDraftCommand{
		IdempotencyKey: idemKey,
		SessionID:      sessionID,
		BotID:          rec.BotID,
		SkillID:        parsed.skillID,
		Name:           parsed.name,
		Description:    parsed.description,
		SkillMD:        parsed.skillMD,
		ReplayYAML:     parsed.replayYAML,
		Scope:          parsed.scope,
		Enabled:        parsed.enabled,
		Author:         "local",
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
	meta, hasMeta := h.svc.loadMeta(acct, sessionID)
	var metaPtr *sessionMeta
	if hasMeta {
		metaPtr = &meta
	}
	resp := recordingToSession(updated, metaPtr, meta.draft, "", false)
	h.svc.recordHTTPIdempotency(acct, "saveTeachDraft", idemKey, payloadHash, resp)
	h.svc.logOp(ctx, acct, updated.BotID, "local_save_ok")

	return gen.SaveTeachDraft200JSONResponse{
		Body:    resp,
		Headers: gen.SaveTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// TunnelAccountMiddleware extracts X-Hugo-Account from tunnel-forwarded HTTP
// requests on hugod and populates the tenant account context when absent.
func TunnelAccountMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := ports.AccountFromContext(r.Context()); !ok {
			if acct := strings.TrimSpace(r.Header.Get("X-Hugo-Account")); acct != "" {
				r = r.WithContext(ports.WithAccount(r.Context(), acct))
			}
		}
		next.ServeHTTP(w, r)
	})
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
			URL:       scrubTeachText(ev.URL),
			Selector:  scrubTeachText(ev.Selector),
			Label:     scrubTeachText(ev.Label),
			TextHint:  scrubTeachText(ev.TextHint),
			Timestamp: strings.TrimSpace(ev.Timestamp),
		}
	}
	return out
}

func (s *LocalService) saveMeta(accountID, sessionID string, m sessionMeta) {
	s.mu.Lock()
	s.meta[sessionMetaKey{accountID: accountID, sessionID: sessionID}] = m
	s.mu.Unlock()
}

func (s *LocalService) loadMeta(accountID, sessionID string) (sessionMeta, bool) {
	s.mu.RLock()
	m, ok := s.meta[sessionMetaKey{accountID: accountID, sessionID: sessionID}]
	s.mu.RUnlock()
	return m, ok
}

func (s *LocalService) checkCmdIdempotency(acct, cmdType, key string, rawPayload []byte) (ports.CommandResult, bool, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return ports.CommandResult{}, false, false
	}
	hash := hashBytes(rawPayload)
	s.mu.RLock()
	entry, ok := s.cmdIdem[applierIdemKey{accountID: acct, cmdType: cmdType, key: key}]
	s.mu.RUnlock()
	if !ok {
		return ports.CommandResult{}, false, false
	}
	if entry.payloadHash != hash {
		return ports.CommandResult{}, false, true
	}
	res := entry.result
	var ack applierAck
	if len(res.Data) > 0 && json.Unmarshal(res.Data, &ack) == nil {
		ack.Idempotent = true
		if b, err := json.Marshal(ack); err == nil {
			res.Data = b
		}
	}
	return res, true, false
}

func (s *LocalService) recordCmdIdempotency(acct, cmdType, key string, rawPayload []byte, res ports.CommandResult) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	s.mu.Lock()
	s.cmdIdem[applierIdemKey{accountID: acct, cmdType: cmdType, key: key}] = applierIdemEntry{
		payloadHash: hashBytes(rawPayload),
		result:      res,
	}
	s.mu.Unlock()
}

func (s *LocalService) checkHTTPIdempotency(acct, op, key, payloadHash string) (gen.TeachSession, bool, bool) {
	if key == "" {
		return gen.TeachSession{}, false, false
	}
	s.mu.RLock()
	entry, ok := s.httpIdem[idempotencyKey{accountID: acct, op: op, key: key}]
	s.mu.RUnlock()
	if !ok {
		return gen.TeachSession{}, false, false
	}
	if entry.payloadHash != payloadHash {
		return gen.TeachSession{}, false, true
	}
	return entry.session, true, false
}

func (s *LocalService) recordHTTPIdempotency(acct, op, key, payloadHash string, session gen.TeachSession) {
	if key == "" {
		return
	}
	s.mu.Lock()
	s.httpIdem[idempotencyKey{accountID: acct, op: op, key: key}] = idempotencyEntry{
		payloadHash: payloadHash,
		session:     session,
	}
	s.mu.Unlock()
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
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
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

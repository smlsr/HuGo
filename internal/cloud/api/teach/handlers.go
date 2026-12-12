// Package teach implements the Cloud API handlers and bot-side command appliers
// for the four Teach operations defined in api/openapi/paths/teach.yaml
// (startTeachSession, stopTeachSession, getTeachDraft, saveTeachDraft) per
// docs/spec/DOMAIN-FLOWS.md (F4, F6) and docs/spec/AUTH-TENANCY.md.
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
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event for API-TEACH.
	LogEvent = "api.api_teach"

	// AuthzObject is the Casbin object for all teach operations.
	AuthzObject = "teach"

	// AuthzActRead is the Casbin action for getTeachDraft.
	AuthzActRead = "read"

	// AuthzActWrite is the Casbin action for start/stop/save teach operations.
	AuthzActWrite = "write"

	// StatusRecording through StatusExpired are the canonical TeachSession
	// lifecycle states defined in docs/spec/DOMAIN-FLOWS.md F6.
	StatusRecording = "recording"
	StatusCompiling = "compiling"
	StatusDrafted   = "drafted"
	StatusSaved     = "saved"
	StatusExpired   = "expired"

	// TargetModeBotBrowser and TargetModeExtension are the supported recording
	// capture targets for startTeachSession.
	TargetModeBotBrowser = "bot_browser"
	TargetModeExtension  = "extension"

	// MaxSessionDuration enforces the 10-minute teach recording cap (DOMAIN-FLOWS.md F6).
	MaxSessionDuration        = 10 * time.Minute
	MaxSessionDurationSeconds = 600

	maxULIDLen           = 26
	maxGoalLen           = 2000
	maxSkillNameLen      = 100
	maxDescriptionLen    = 1000
	maxEventsRefLen      = 512
	maxDraftContentBytes = 64 * 1024
	maxRecordedEvents    = 500
	maxForwardedBody     = 2 << 20
	maxBlobArtifactBytes = 2 << 20

	skillSourceTeach = "teach"
)

var teachSecretTokenRE = regexp.MustCompile(`(?i)\b(?:sk-[a-z0-9_-]{8,}|gh[pou]_[a-z0-9]{12,}|xox[baprs]-[a-z0-9-]{8,}|akia[0-9a-z]{16}|aiza[0-9a-z_-]{20,})\b`)

// scrubTeachText applies app.ScrubText and additionally redacts common API
// credential prefixes so secrets never reach transcripts, events, or drafts.
func scrubTeachText(s string) string {
	if s == "" {
		return ""
	}
	return teachSecretTokenRE.ReplaceAllString(app.ScrubText(s), "[REDACTED]")
}

// TeachEvent captures one scrubbed interaction event recorded during a teach
// session (DOMAIN-FLOWS.md F6).
type TeachEvent struct {
	Kind      string `json:"kind"`
	Target    string `json:"target,omitempty"`
	URL       string `json:"url,omitempty"`
	Selector  string `json:"selector,omitempty"`
	Label     string `json:"label,omitempty"`
	TextHint  string `json:"text_hint,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
}

// teachArtifact is stored as a content-addressed blob under events_ref so both
// the scrubbed events and the compiled draft survive across cloud replicas.
type teachArtifact struct {
	Version int            `json:"version"`
	Events  []TeachEvent   `json:"events,omitempty"`
	Draft   gen.TeachDraft `json:"draft"`
}

// Config configures a cloud Teach API Handler.
type Config struct {
	Recordings     ports.TeachRecordingRepo[mcpskills.TeachRecording]
	Skills         ports.SkillRepo[mcpskills.Skill]
	SkillRevisions ports.Repo[mcpskills.SkillRevision]
	Bots           ports.BotRepo[bots.Bot]
	BotLeases      ports.BotLeaseRepo[devices.BotLease]
	Devices        ports.DeviceRepo[devices.Device]
	Blobs          ports.Blobs
	Commands       ports.Commands
	Forwarder      ports.Forwarder
	Bus            ports.Bus
	Tx             ports.Tx
	Enforcer       *enforcer.Enforcer
	Auditor        enforcer.AuditRecorder
	Clock          ports.Clock
	Logger         *slog.Logger
	Tracer         trace.Tracer
}

type idempotencyKey struct {
	accountID string
	op        string
	key       string
}

type idempotencyEntry struct {
	payloadHash string
	session     gen.TeachSession
}

type sessionMetaKey struct {
	accountID string
	sessionID string
}

type sessionMeta struct {
	maxDurationSeconds int
	targetMode         string
	startURL           string
	deviceID           string
	draft              *gen.TeachDraft
}

// Handler implements the four Teach strict-server OpenAPI operations for
// hugo-cloud: StartTeachSession, StopTeachSession, GetTeachDraft, and
// SaveTeachDraft.
type Handler struct {
	recordings     ports.TeachRecordingRepo[mcpskills.TeachRecording]
	skills         ports.SkillRepo[mcpskills.Skill]
	skillRevisions ports.Repo[mcpskills.SkillRevision]
	bots           ports.BotRepo[bots.Bot]
	botLeases      ports.BotLeaseRepo[devices.BotLease]
	devices        ports.DeviceRepo[devices.Device]
	blobs          ports.Blobs
	commands       ports.Commands
	forwarder      ports.Forwarder
	bus            ports.Bus
	tx             ports.Tx
	enforcer       *enforcer.Enforcer
	auditor        enforcer.AuditRecorder
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer

	mu   sync.RWMutex
	idem map[idempotencyKey]idempotencyEntry
	meta map[sessionMetaKey]sessionMeta
}

// NewHandler constructs a cloud Teach API Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Recordings == nil {
		return nil, fmt.Errorf("%w: teach recordings repo must not be nil", ports.ErrInvalidInput)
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
		tracer = otel.Tracer("github.com/hugo-ai/hugo/internal/cloud/api/teach")
	}
	return &Handler{
		recordings:     cfg.Recordings,
		skills:         cfg.Skills,
		skillRevisions: cfg.SkillRevisions,
		bots:           cfg.Bots,
		botLeases:      cfg.BotLeases,
		devices:        cfg.Devices,
		blobs:          cfg.Blobs,
		commands:       cfg.Commands,
		forwarder:      cfg.Forwarder,
		bus:            cfg.Bus,
		tx:             cfg.Tx,
		enforcer:       cfg.Enforcer,
		auditor:        cfg.Auditor,
		clock:          clk,
		logger:         logger,
		tracer:         tracer,
		idem:           make(map[idempotencyKey]idempotencyEntry),
		meta:           make(map[sessionMetaKey]sessionMeta),
	}, nil
}

// StartTeachSession implements POST /api/v1/bots/{botId}/teach/sessions.
func (h *Handler) StartTeachSession(ctx context.Context, req gen.StartTeachSessionRequestObject) (gen.StartTeachSessionResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "teach.start_session",
		trace.WithAttributes(attribute.String("teach.operation", "startTeachSession")))
	defer span.End()

	accountID, principal, authProb := h.authorize(ctx, AuthzActWrite)
	if authProb != nil {
		h.logOp(ctx, accountID, req.BotId, authOutcome(authProb.Status))
		return startProblemResponse(authProb), nil
	}
	ctx = ports.WithAccount(ctx, accountID)

	botID := strings.TrimSpace(req.BotId)
	if botID == "" || len(botID) > maxULIDLen {
		h.logOp(ctx, accountID, botID, "validation_failed")
		return startProblemResponse(validationProblem(ctx, "/botId", "botId must be a non-empty identifier up to 26 characters")), nil
	}

	parsed, fieldErr := parseStartRequest(req.Body)
	if fieldErr != nil {
		h.logOp(ctx, accountID, botID, "validation_failed")
		return startProblemResponse(validationProblem(ctx, fieldErr.Field, fieldErr.Message)), nil
	}

	idemKey := idempotencyKeyString(req.Params.IdempotencyKey)
	payloadHash := hashCanonical(map[string]any{
		"bot_id":               botID,
		"goal":                 parsed.goal,
		"max_duration_seconds": parsed.maxDurationSeconds,
		"target_mode":          parsed.targetMode,
		"start_url":            parsed.startURL,
		"device_id":            parsed.deviceID,
	})
	if cached, hit, conflict := h.checkIdempotency(accountID, "startTeachSession", idemKey, payloadHash); conflict {
		h.logOp(ctx, accountID, botID, "idempotency_conflict")
		return startProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		h.logOp(ctx, accountID, botID, "idempotent_replay")
		return gen.StartTeachSession200JSONResponse{
			Body:    cached,
			Headers: gen.StartTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	// Verify bot belongs to the caller's tenant when BotRepo is configured.
	var botRow bots.Bot
	if h.bots != nil {
		var err error
		botRow, err = h.bots.Get(ctx, botID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.recordCrossTenantRefusal(ctx, principal, AuthzActWrite)
				h.logOp(ctx, accountID, botID, "not_found")
				return startProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "bot not found")), nil
			}
			h.logOp(ctx, accountID, botID, "store_error")
			return startProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load bot")), nil
		}
	}

	// Validate explicit device_id belongs to caller's tenant when DeviceRepo is wired.
	if parsed.deviceID != "" && h.devices != nil {
		if _, err := h.devices.Get(ctx, parsed.deviceID); err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.recordCrossTenantRefusal(ctx, principal, AuthzActWrite)
				h.logOp(ctx, accountID, botID, "device_not_found")
				return startProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "device not found")), nil
			}
			h.logOp(ctx, accountID, botID, "store_error")
			return startProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load device")), nil
		}
	}

	deviceID := h.resolveDeviceID(ctx, botID, parsed.deviceID, botRow.ComputerID)

	// Per DOMAIN-FLOWS.md F4, live teach operations forward through the device
	// tunnel when a Forwarder is configured and return 503 bot_offline if offline.
	if h.forwarder != nil {
		if deviceID == "" {
			h.logOp(ctx, accountID, botID, "bot_offline")
			return startProblemResponse(problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "target bot has no active online device")), nil
		}
		fwdPayload := map[string]any{
			"goal":                 parsed.goal,
			"max_duration_seconds": parsed.maxDurationSeconds,
			"target_mode":          parsed.targetMode,
		}
		if parsed.startURL != "" {
			fwdPayload["start_url"] = parsed.startURL
		}
		if deviceID != "" {
			fwdPayload["device_id"] = deviceID
		}
		session, prob := h.forwardTeachRequest(
			ctx,
			principal,
			deviceID,
			http.MethodPost,
			"/api/v1/bots/"+url.PathEscape(botID)+"/teach/sessions",
			idemKey,
			fwdPayload,
		)
		if prob != nil {
			h.logOp(ctx, accountID, botID, prob.Code)
			return startProblemResponse(prob), nil
		}
		// Enforce bot_id consistency before mirroring into the cloud store.
		sessionID := derefStr(session.Id)
		if sessionID == "" || len(sessionID) > maxULIDLen {
			sessionID = mcpskills.NewULID()
			session.Id = strPtr(sessionID)
		}
		if derefStr(session.BotId) != "" && derefStr(session.BotId) != botID {
			h.logOp(ctx, accountID, botID, "forward_mismatch")
			return startProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "forwarded teach session bot_id mismatch")), nil
		}
		session.BotId = strPtr(botID)
		if derefStr(session.Goal) == "" {
			session.Goal = strPtr(parsed.goal)
		}
		if derefStr(session.Status) == "" {
			session.Status = strPtr(StatusRecording)
		}
		startedAt := h.now()
		if session.StartedAt != nil && !session.StartedAt.IsZero() {
			startedAt = session.StartedAt.UTC()
		} else {
			session.StartedAt = &startedAt
		}
		session.DeviceId = strPtrIfNotEmpty(deviceID)
		session.MaxDurationSeconds = intPtr(parsed.maxDurationSeconds)
		session.TargetMode = strPtr(parsed.targetMode)
		session.StartUrl = strPtrIfNotEmpty(parsed.startURL)

		row := mcpskills.TeachRecording{
			ID:        sessionID,
			AccountID: accountID,
			BotID:     botID,
			Goal:      derefStr(session.Goal),
			Status:    derefStr(session.Status),
			EventsRef: session.EventsRef,
			SkillID:   session.SkillId,
			StartedAt: startedAt,
			StoppedAt: session.StoppedAt,
		}
		if err := h.recordings.Put(ctx, row); err != nil {
			h.logOp(ctx, accountID, botID, "store_error")
			return startProblemResponse(mapStoreErr(ctx, err)), nil
		}
		h.saveMeta(accountID, sessionID, sessionMeta{
			maxDurationSeconds: parsed.maxDurationSeconds,
			targetMode:         parsed.targetMode,
			startURL:           parsed.startURL,
			deviceID:           deviceID,
			draft:              session.Draft,
		})
		h.recordIdempotency(accountID, "startTeachSession", idemKey, payloadHash, session)
		h.logOp(ctx, accountID, botID, "ok")
		return gen.StartTeachSession200JSONResponse{
			Body:    session,
			Headers: gen.StartTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	// Cloud-persisted path (when no live tunnel forwarder is attached).
	now := h.now()
	sessionID := mcpskills.NewULID()
	row := mcpskills.TeachRecording{
		ID:        sessionID,
		AccountID: accountID,
		BotID:     botID,
		Goal:      parsed.goal,
		Status:    StatusRecording,
		StartedAt: now,
	}
	if err := h.recordings.Put(ctx, row); err != nil {
		h.logOp(ctx, accountID, botID, "store_error")
		return startProblemResponse(mapStoreErr(ctx, err)), nil
	}

	var commandID string
	var queued bool
	if h.commands != nil && deviceID != "" {
		cmdPayload, _ := json.Marshal(StartSessionCommand{
			IdempotencyKey:     idemKey,
			SessionID:          sessionID,
			BotID:              botID,
			Goal:               parsed.goal,
			MaxDurationSeconds: parsed.maxDurationSeconds,
			TargetMode:         parsed.targetMode,
			StartURL:           parsed.startURL,
		})
		if cmd, err := h.commands.Enqueue(ctx, deviceID, CmdTeachSessionStart, cmdPayload); err == nil {
			commandID = formatCommandID(cmd)
			queued = true
		}
	}

	meta := sessionMeta{
		maxDurationSeconds: parsed.maxDurationSeconds,
		targetMode:         parsed.targetMode,
		startURL:           parsed.startURL,
		deviceID:           deviceID,
	}
	h.saveMeta(accountID, sessionID, meta)

	resp := recordingToSession(row, &meta, nil, commandID, queued)
	h.recordIdempotency(accountID, "startTeachSession", idemKey, payloadHash, resp)
	h.publishTeachEvent(ctx, accountID, "teach.session.started", map[string]any{
		"session_id": sessionID,
		"bot_id":     botID,
		"status":     StatusRecording,
	})
	h.logOp(ctx, accountID, botID, "ok")

	return gen.StartTeachSession200JSONResponse{
		Body:    resp,
		Headers: gen.StartTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// StopTeachSession implements POST /api/v1/teach/sessions/{sessionId}/stop.
func (h *Handler) StopTeachSession(ctx context.Context, req gen.StopTeachSessionRequestObject) (gen.StopTeachSessionResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "teach.stop_session",
		trace.WithAttributes(attribute.String("teach.operation", "stopTeachSession")))
	defer span.End()

	accountID, principal, authProb := h.authorize(ctx, AuthzActWrite)
	if authProb != nil {
		h.logOp(ctx, accountID, "", authOutcome(authProb.Status))
		return stopProblemResponse(authProb), nil
	}
	ctx = ports.WithAccount(ctx, accountID)

	sessionID := strings.TrimSpace(req.SessionId)
	if sessionID == "" || len(sessionID) > maxULIDLen {
		h.logOp(ctx, accountID, "", "validation_failed")
		return stopProblemResponse(validationProblem(ctx, "/sessionId", "sessionId must be a non-empty identifier up to 26 characters")), nil
	}

	parsed, fieldErr := parseStopRequest(req.Body)
	if fieldErr != nil {
		h.logOp(ctx, accountID, "", "validation_failed")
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
	if cached, hit, conflict := h.checkIdempotency(accountID, "stopTeachSession", idemKey, payloadHash); conflict {
		h.logOp(ctx, accountID, "", "idempotency_conflict")
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		h.logOp(ctx, accountID, derefStr(cached.BotId), "idempotent_replay")
		return gen.StopTeachSession200JSONResponse{
			Body:    cached,
			Headers: gen.StopTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	rec, err := h.recordings.Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.recordCrossTenantRefusal(ctx, principal, AuthzActWrite)
			h.logOp(ctx, accountID, "", "not_found")
			return stopProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "teach session not found")), nil
		}
		h.logOp(ctx, accountID, "", "store_error")
		return stopProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load teach session")), nil
	}

	now := h.now()
	meta, hasMeta := h.loadMeta(accountID, sessionID)
	capDur := MaxSessionDuration
	if hasMeta && meta.maxDurationSeconds > 0 {
		capDur = time.Duration(meta.maxDurationSeconds) * time.Second
	}

	// Enforce 10-minute cap when stopping an expired recording session.
	if rec.Status == StatusRecording && now.Sub(rec.StartedAt) > capDur {
		rec.Status = StatusExpired
		rec.StoppedAt = &now
		_ = h.recordings.Put(ctx, rec)
		h.logOp(ctx, accountID, rec.BotID, "session_expired")
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session exceeded maximum recording duration and expired")), nil
	}
	if rec.Status == StatusSaved || rec.Status == StatusExpired {
		h.logOp(ctx, accountID, rec.BotID, "session_terminal")
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session is already in terminal state "+rec.Status)), nil
	}

	deviceID := h.resolveDeviceID(ctx, rec.BotID, meta.deviceID, nil)

	// Per DOMAIN-FLOWS.md F4, live teach stop forwards through the tunnel when
	// a Forwarder is configured and returns 503 bot_offline if offline.
	if h.forwarder != nil {
		if deviceID == "" {
			h.logOp(ctx, accountID, rec.BotID, "bot_offline")
			return stopProblemResponse(problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "target bot has no active online device")), nil
		}
		fwdPayload := map[string]any{
			"reason":  parsed.reason,
			"compile": parsed.compile,
		}
		if len(parsed.events) > 0 {
			fwdPayload["events"] = parsed.events
		}
		if parsed.eventsRef != "" {
			fwdPayload["events_ref"] = parsed.eventsRef
		}
		session, prob := h.forwardTeachRequest(
			ctx,
			principal,
			deviceID,
			http.MethodPost,
			"/api/v1/teach/sessions/"+url.PathEscape(sessionID)+"/stop",
			idemKey,
			fwdPayload,
		)
		if prob != nil {
			h.logOp(ctx, accountID, rec.BotID, prob.Code)
			return stopProblemResponse(prob), nil
		}
		if derefStr(session.Id) != "" && derefStr(session.Id) != sessionID {
			h.logOp(ctx, accountID, rec.BotID, "forward_mismatch")
			return stopProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "forwarded teach session id mismatch")), nil
		}
		session.Id = strPtr(sessionID)
		session.BotId = strPtr(rec.BotID)
		if derefStr(session.Goal) == "" {
			session.Goal = strPtr(rec.Goal)
		}
		if derefStr(session.Status) == "" {
			session.Status = strPtr(StatusDrafted)
		}
		stoppedAt := now
		if session.StoppedAt != nil && !session.StoppedAt.IsZero() {
			stoppedAt = session.StoppedAt.UTC()
		} else {
			session.StoppedAt = &stoppedAt
		}
		rec.Status = derefStr(session.Status)
		rec.StoppedAt = &stoppedAt
		if session.EventsRef != nil && strings.TrimSpace(*session.EventsRef) != "" {
			rec.EventsRef = session.EventsRef
		}
		if session.Draft != nil {
			meta.draft = session.Draft
			if rec.EventsRef == nil && h.blobs != nil {
				if ref, bErr := h.storeArtifact(ctx, parsed.events, *session.Draft); bErr == nil {
					rec.EventsRef = &ref
					session.EventsRef = &ref
				}
			}
		}
		if err := h.recordings.Put(ctx, rec); err != nil {
			h.logOp(ctx, accountID, rec.BotID, "store_error")
			return stopProblemResponse(mapStoreErr(ctx, err)), nil
		}
		h.saveMeta(accountID, sessionID, meta)
		h.recordIdempotency(accountID, "stopTeachSession", idemKey, payloadHash, session)
		h.logOp(ctx, accountID, rec.BotID, "ok")
		return gen.StopTeachSession200JSONResponse{
			Body:    session,
			Headers: gen.StopTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	// Local cloud compilation pass (recording -> compiling -> drafted | expired).
	var compiled *gen.TeachDraft
	switch {
	case parsed.reason == "cancelled":
		rec.Status = StatusExpired
	case !parsed.compile:
		rec.Status = StatusCompiling
	default:
		draft := compileDraft(rec.Goal, parsed.events, now)
		compiled = &draft
		rec.Status = StatusDrafted
	}
	rec.StoppedAt = &now

	if parsed.eventsRef != "" {
		ref := parsed.eventsRef
		rec.EventsRef = &ref
	} else if compiled != nil && h.blobs != nil {
		if ref, bErr := h.storeArtifact(ctx, parsed.events, *compiled); bErr == nil {
			rec.EventsRef = &ref
		}
	} else if len(parsed.events) > 0 && h.blobs != nil {
		if raw, mErr := json.Marshal(parsed.events); mErr == nil {
			if info, bErr := h.blobs.Put(ctx, bytes.NewReader(raw), "application/json"); bErr == nil {
				s := "sha256:" + info.SHA256
				rec.EventsRef = &s
			}
		}
	}

	if err := h.recordings.Put(ctx, rec); err != nil {
		h.logOp(ctx, accountID, rec.BotID, "store_error")
		return stopProblemResponse(mapStoreErr(ctx, err)), nil
	}

	meta.draft = compiled
	h.saveMeta(accountID, sessionID, meta)

	resp := recordingToSession(rec, &meta, compiled, "", false)
	h.recordIdempotency(accountID, "stopTeachSession", idemKey, payloadHash, resp)
	h.publishTeachEvent(ctx, accountID, "teach.session.stopped", map[string]any{
		"session_id": sessionID,
		"bot_id":     rec.BotID,
		"status":     rec.Status,
	})
	h.logOp(ctx, accountID, rec.BotID, "ok")

	return gen.StopTeachSession200JSONResponse{
		Body:    resp,
		Headers: gen.StopTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// GetTeachDraft implements GET /api/v1/teach/sessions/{sessionId}/draft.
// Reads are served from the tenant-scoped cloud copy and work even when the
// bot is offline (DOMAIN-FLOWS.md F4).
func (h *Handler) GetTeachDraft(ctx context.Context, req gen.GetTeachDraftRequestObject) (gen.GetTeachDraftResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "teach.get_draft",
		trace.WithAttributes(attribute.String("teach.operation", "getTeachDraft")))
	defer span.End()

	accountID, principal, authProb := h.authorize(ctx, AuthzActRead)
	if authProb != nil {
		h.logOp(ctx, accountID, "", authOutcome(authProb.Status))
		return getDraftProblemResponse(authProb), nil
	}
	ctx = ports.WithAccount(ctx, accountID)

	sessionID := strings.TrimSpace(req.SessionId)
	if sessionID == "" || len(sessionID) > maxULIDLen {
		h.logOp(ctx, accountID, "", "validation_failed")
		return getDraftProblemResponse(validationProblem(ctx, "/sessionId", "sessionId must be a non-empty identifier up to 26 characters")), nil
	}

	rec, err := h.recordings.Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.recordCrossTenantRefusal(ctx, principal, AuthzActRead)
			h.logOp(ctx, accountID, "", "not_found")
			return getDraftProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "teach session not found")), nil
		}
		h.logOp(ctx, accountID, "", "store_error")
		return getDraftProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load teach session")), nil
	}

	now := h.now()
	meta, hasMeta := h.loadMeta(accountID, sessionID)
	capDur := MaxSessionDuration
	if hasMeta && meta.maxDurationSeconds > 0 {
		capDur = time.Duration(meta.maxDurationSeconds) * time.Second
	}
	if rec.Status == StatusRecording && now.Sub(rec.StartedAt) > capDur {
		rec.Status = StatusExpired
		rec.StoppedAt = &now
		_ = h.recordings.Put(ctx, rec)
	}

	draft := h.resolveDraft(ctx, accountID, rec, meta)
	var metaPtr *sessionMeta
	if hasMeta {
		metaPtr = &meta
	}
	resp := recordingToSession(rec, metaPtr, draft, "", false)
	h.logOp(ctx, accountID, rec.BotID, "ok")

	return gen.GetTeachDraft200JSONResponse{
		Body:    resp,
		Headers: gen.GetTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// SaveTeachDraft implements POST /api/v1/teach/sessions/{sessionId}/save.
// Per DOMAIN-FLOWS.md F4, saving a draft into a skill is a config write: the
// cloud writes the skill and updated recording rows and enqueues a durable
// teach.draft.save command so offline bots apply it on reconnect.
func (h *Handler) SaveTeachDraft(ctx context.Context, req gen.SaveTeachDraftRequestObject) (gen.SaveTeachDraftResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "teach.save_draft",
		trace.WithAttributes(attribute.String("teach.operation", "saveTeachDraft")))
	defer span.End()

	accountID, principal, authProb := h.authorize(ctx, AuthzActWrite)
	if authProb != nil {
		h.logOp(ctx, accountID, "", authOutcome(authProb.Status))
		return saveProblemResponse(authProb), nil
	}
	ctx = ports.WithAccount(ctx, accountID)

	sessionID := strings.TrimSpace(req.SessionId)
	if sessionID == "" || len(sessionID) > maxULIDLen {
		h.logOp(ctx, accountID, "", "validation_failed")
		return saveProblemResponse(validationProblem(ctx, "/sessionId", "sessionId must be a non-empty identifier up to 26 characters")), nil
	}

	parsed, fieldErr := parseSaveRequest(req.Body)
	if fieldErr != nil {
		h.logOp(ctx, accountID, "", "validation_failed")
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
		"skill_id":    parsed.skillID,
		"device_id":   parsed.deviceID,
	})
	if cached, hit, conflict := h.checkIdempotency(accountID, "saveTeachDraft", idemKey, payloadHash); conflict {
		h.logOp(ctx, accountID, "", "idempotency_conflict")
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		h.logOp(ctx, accountID, derefStr(cached.BotId), "idempotent_replay")
		return gen.SaveTeachDraft200JSONResponse{
			Body:    cached,
			Headers: gen.SaveTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	rec, err := h.recordings.Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.recordCrossTenantRefusal(ctx, principal, AuthzActWrite)
			h.logOp(ctx, accountID, "", "not_found")
			return saveProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "teach session not found")), nil
		}
		h.logOp(ctx, accountID, "", "store_error")
		return saveProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load teach session")), nil
	}

	if rec.Status == StatusExpired {
		h.logOp(ctx, accountID, rec.BotID, "session_expired")
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "cannot save an expired teach session")), nil
	}
	if rec.Status == StatusRecording {
		h.logOp(ctx, accountID, rec.BotID, "session_recording")
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session must be stopped before saving")), nil
	}

	if parsed.deviceID != "" && h.devices != nil {
		if _, err := h.devices.Get(ctx, parsed.deviceID); err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.recordCrossTenantRefusal(ctx, principal, AuthzActWrite)
				h.logOp(ctx, accountID, rec.BotID, "device_not_found")
				return saveProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "device not found")), nil
			}
			h.logOp(ctx, accountID, rec.BotID, "store_error")
			return saveProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load device")), nil
		}
	}

	now := h.now()
	meta, hasMeta := h.loadMeta(accountID, sessionID)
	existingDraft := h.resolveDraft(ctx, accountID, rec, meta)

	description := parsed.description
	if description == "" {
		description = rec.Goal
	}
	skillMD := parsed.skillMD
	if skillMD == "" && existingDraft != nil {
		skillMD = derefStr(existingDraft.SkillMd)
	}
	if skillMD == "" {
		skillMD = renderSkillMD(parsed.name, description, nil)
	}
	replayYAML := parsed.replayYAML
	if replayYAML == "" && existingDraft != nil {
		replayYAML = derefStr(existingDraft.ReplayYaml)
	}
	if replayYAML == "" {
		replayYAML = renderReplayYAML(description, nil)
	}

	// Scrub any accidental secret-like values before persisting or queueing.
	description = scrubTeachText(description)
	skillMD = scrubTeachText(skillMD)
	replayYAML = scrubTeachText(replayYAML)

	stepsCount := 0
	if existingDraft != nil && existingDraft.StepsCount != nil {
		stepsCount = *existingDraft.StepsCount
	}
	savedDraft := gen.TeachDraft{
		Name:        strPtr(parsed.name),
		Description: strPtr(description),
		SkillMd:     strPtr(skillMD),
		ReplayYaml:  strPtr(replayYAML),
		StepsCount:  intPtr(stepsCount),
		CompiledAt:  &now,
	}

	bundleBytes, _ := json.Marshal(map[string]string{
		"SKILL.md":    skillMD,
		"replay.yaml": replayYAML,
	})
	digestSum := sha256.Sum256(bundleBytes)
	digest := "sha256:" + hex.EncodeToString(digestSum[:])
	contentRef := digest
	if h.blobs != nil {
		if info, bErr := h.blobs.Put(ctx, bytes.NewReader(bundleBytes), "application/json"); bErr == nil {
			contentRef = "sha256:" + info.SHA256
		}
	}

	skillID := parsed.skillID
	if skillID == "" && rec.SkillID != nil && strings.TrimSpace(*rec.SkillID) != "" {
		skillID = strings.TrimSpace(*rec.SkillID)
	}
	if skillID == "" {
		skillID = mcpskills.NewULID()
	}

	var botIDPtr *string
	if parsed.scope == "bot" {
		b := rec.BotID
		botIDPtr = &b
	}

	author := "system"
	if principal != nil && principal.Subject != "" {
		author = principal.Subject
	}

	deviceID := h.resolveDeviceID(ctx, rec.BotID, firstNonEmpty(parsed.deviceID, meta.deviceID), nil)

	var (
		commandID string
		queued    bool
	)

	persistFn := func(txCtx context.Context) error {
		if h.skills != nil {
			revision := 1
			if existing, gErr := h.skills.Get(txCtx, skillID); gErr == nil {
				revision = existing.Revision + 1
			}
			skillRow := mcpskills.Skill{
				ID:          skillID,
				AccountID:   accountID,
				BotID:       botIDPtr,
				Name:        parsed.name,
				Description: description,
				Source:      skillSourceTeach,
				Revision:    revision,
				Digest:      digest,
				ContentRef:  contentRef,
				Enabled:     parsed.enabled,
			}
			if err := h.skills.Put(txCtx, skillRow); err != nil {
				return err
			}
			if h.skillRevisions != nil {
				revRow := mcpskills.SkillRevision{
					SkillID:    skillID,
					Revision:   revision,
					AccountID:  accountID,
					Digest:     digest,
					ContentRef: contentRef,
					Author:     author,
					CreatedAt:  now,
				}
				if err := h.skillRevisions.Put(txCtx, revRow); err != nil {
					return err
				}
			}
		}

		rec.Status = StatusSaved
		rec.SkillID = &skillID
		if rec.StoppedAt == nil {
			rec.StoppedAt = &now
		}
		if err := h.recordings.Put(txCtx, rec); err != nil {
			return err
		}
		return nil
	}

	if h.tx != nil {
		err = h.tx.InTx(ctx, persistFn)
	} else {
		err = persistFn(ctx)
	}
	if err != nil {
		h.logOp(ctx, accountID, rec.BotID, "save_error")
		return saveProblemResponse(mapStoreErr(ctx, err)), nil
	}

	if h.commands != nil && deviceID != "" {
		cmdPayload, _ := json.Marshal(SaveDraftCommand{
			IdempotencyKey: idemKey,
			SessionID:      sessionID,
			BotID:          rec.BotID,
			SkillID:        skillID,
			Name:           parsed.name,
			Description:    description,
			SkillMD:        skillMD,
			ReplayYAML:     replayYAML,
			Digest:         digest,
			ContentRef:     contentRef,
			Scope:          parsed.scope,
			Enabled:        parsed.enabled,
			Author:         author,
		})
		cmd, enqErr := h.commands.Enqueue(ctx, deviceID, CmdTeachDraftSave, cmdPayload)
		if enqErr != nil {
			h.logOp(ctx, accountID, rec.BotID, "enqueue_error")
			return saveProblemResponse(mapStoreErr(ctx, enqErr)), nil
		}
		commandID = formatCommandID(cmd)
		queued = true
	}

	meta.draft = &savedDraft
	if deviceID != "" {
		meta.deviceID = deviceID
	}
	h.saveMeta(accountID, sessionID, meta)

	var metaPtr *sessionMeta
	if hasMeta || meta.deviceID != "" {
		metaPtr = &meta
	}
	resp := recordingToSession(rec, metaPtr, &savedDraft, commandID, queued)
	h.recordIdempotency(accountID, "saveTeachDraft", idemKey, payloadHash, resp)
	h.publishTeachEvent(ctx, accountID, "teach.draft.saved", map[string]any{
		"session_id": sessionID,
		"bot_id":     rec.BotID,
		"skill_id":   skillID,
		"queued":     queued,
	})
	h.logOp(ctx, accountID, rec.BotID, "ok")

	return gen.SaveTeachDraft200JSONResponse{
		Body:    resp,
		Headers: gen.SaveTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// --- Authorization, Forwarding, Persistence, and Compilation Helpers ---

func (h *Handler) authorize(ctx context.Context, act string) (string, *enforcer.Principal, *gen.Problem) {
	if p, ok := enforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(p.AccountID) != "" {
		if h.enforcer != nil {
			allowed, err := h.enforcer.Enforce(ctx, p.Subject, p.Domain(), AuthzObject, act)
			if err != nil {
				prob := problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "authorization check failed")
				return p.AccountID, &p, prob
			}
			if !allowed {
				prob := problemWith(ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden")
				return p.AccountID, &p, prob
			}
		}
		return p.AccountID, &p, nil
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil || strings.TrimSpace(acct) == "" {
		prob := problemWith(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required")
		return "", nil, prob
	}
	return acct, nil, nil
}

func (h *Handler) recordCrossTenantRefusal(ctx context.Context, principal *enforcer.Principal, act string) {
	if h.auditor == nil {
		return
	}
	actor := "anonymous"
	accountID := ""
	if principal != nil {
		actor = principal.Subject
		accountID = principal.AccountID
	} else if acct, ok := ports.AccountFromContext(ctx); ok {
		accountID = acct
	}
	if accountID == "" {
		return
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        h.now(),
		AccountID: accountID,
		Actor:     actor,
		Obj:       AuthzObject,
		Act:       act,
		Target:    "",
		Outcome:   "denied_cross_tenant",
		Reason:    "cross_tenant_or_missing",
		Status:    http.StatusNotFound,
	})
}

func (h *Handler) resolveDeviceID(ctx context.Context, botID, explicitDeviceID string, computerID *string) string {
	if strings.TrimSpace(explicitDeviceID) != "" {
		return strings.TrimSpace(explicitDeviceID)
	}
	if h.botLeases != nil && botID != "" {
		if l, err := h.botLeases.Get(ctx, botID); err == nil {
			if strings.TrimSpace(l.DeviceID) != "" && (l.ExpiresAt.IsZero() || l.ExpiresAt.After(h.now())) {
				return strings.TrimSpace(l.DeviceID)
			}
		}
	}
	if h.devices != nil {
		if page, err := h.devices.List(ctx, ports.ListOpts{Limit: 10}); err == nil {
			for _, d := range page.Items {
				if d.RevokedAt == nil && strings.TrimSpace(d.ID) != "" {
					return strings.TrimSpace(d.ID)
				}
			}
		}
	}
	if computerID != nil && strings.TrimSpace(*computerID) != "" {
		return strings.TrimSpace(*computerID)
	}
	return ""
}

func (h *Handler) forwardTeachRequest(
	ctx context.Context,
	principal *enforcer.Principal,
	deviceID, method, path, idemKey string,
	payload map[string]any,
) (gen.TeachSession, *gen.Problem) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return gen.TeachSession{}, problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to encode forwarded request")
	}

	req, err := http.NewRequestWithContext(ctx, method, "http://hugod.local"+path, bytes.NewReader(bodyBytes))
	if err != nil {
		return gen.TeachSession{}, problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to construct forwarded request")
	}
	req.Header.Set("Content-Type", "application/json")
	if acct, ok := ports.AccountFromContext(ctx); ok && acct != "" {
		req.Header.Set("X-Hugo-Account", acct)
	}
	if principal != nil && principal.Subject != "" {
		req.Header.Set("X-Hugo-Actor", principal.Subject)
		req.Header.Set("X-Hugo-Scopes", AuthzObject+":"+AuthzActWrite)
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}

	rec := httptest.NewRecorder()
	if err := h.forwarder.Forward(rec, req, deviceID); err != nil {
		if errors.Is(err, ports.ErrBotOffline) {
			return gen.TeachSession{}, problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "target bot is offline")
		}
		if errors.Is(err, ports.ErrNotFound) {
			return gen.TeachSession{}, problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "teach session not found")
		}
		return gen.TeachSession{}, problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "failed to forward teach request to bot")
	}

	resp := rec.Result()
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxForwardedBody+1))
	if err != nil {
		return gen.TeachSession{}, problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to read forwarded teach response")
	}
	if len(raw) > maxForwardedBody {
		return gen.TeachSession{}, problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "forwarded teach response exceeded maximum size")
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var p gen.Problem
		if json.Unmarshal(raw, &p) == nil && p.Code != "" {
			if p.Status == 0 {
				p.Status = resp.StatusCode
			}
			if p.Type == "" {
				p.Type = httpx.DefaultProblemType
			}
			if p.Title == "" {
				p.Title = http.StatusText(p.Status)
			}
			if p.Detail != nil {
				scrubbed := scrubTeachText(*p.Detail)
				p.Detail = &scrubbed
			}
			return gen.TeachSession{}, &p
		}
		status := resp.StatusCode
		code := httpx.CodeUnavailable
		if status == http.StatusNotFound {
			code = httpx.CodeNotFound
		} else if status == http.StatusConflict {
			code = httpx.CodeConflict
		} else if status == http.StatusUnprocessableEntity {
			code = httpx.CodeValidationFailed
		} else if status == http.StatusForbidden {
			code = httpx.CodeForbidden
		}
		return gen.TeachSession{}, problemWith(ctx, status, code, "forwarded teach operation failed")
	}

	var session gen.TeachSession
	if err := json.Unmarshal(raw, &session); err != nil {
		return gen.TeachSession{}, problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "invalid forwarded teach session payload")
	}
	return session, nil
}

func (h *Handler) storeArtifact(ctx context.Context, events []TeachEvent, draft gen.TeachDraft) (string, error) {
	if h.blobs == nil {
		return "", nil
	}
	raw, err := json.Marshal(teachArtifact{
		Version: 1,
		Events:  events,
		Draft:   draft,
	})
	if err != nil {
		return "", err
	}
	info, err := h.blobs.Put(ctx, bytes.NewReader(raw), "application/json")
	if err != nil {
		return "", err
	}
	return "sha256:" + info.SHA256, nil
}

func (h *Handler) loadArtifactDraft(ctx context.Context, ref string) *gen.TeachDraft {
	if h.blobs == nil || strings.TrimSpace(ref) == "" {
		return nil
	}
	sha := strings.TrimPrefix(strings.TrimSpace(ref), "sha256:")
	rc, _, err := h.blobs.Get(ctx, sha)
	if err != nil {
		return nil
	}
	defer func() { _ = rc.Close() }()
	raw, err := io.ReadAll(io.LimitReader(rc, maxBlobArtifactBytes))
	if err != nil {
		return nil
	}
	var art teachArtifact
	if err := json.Unmarshal(raw, &art); err != nil {
		return nil
	}
	if art.Draft.Name == nil && art.Draft.SkillMd == nil && art.Draft.ReplayYaml == nil {
		return nil
	}
	return &art.Draft
}

func (h *Handler) resolveDraft(ctx context.Context, accountID string, rec mcpskills.TeachRecording, meta sessionMeta) *gen.TeachDraft {
	if meta.draft != nil {
		cp := *meta.draft
		return &cp
	}
	if rec.EventsRef != nil && strings.TrimSpace(*rec.EventsRef) != "" {
		if fromBlob := h.loadArtifactDraft(ctx, *rec.EventsRef); fromBlob != nil {
			return fromBlob
		}
	}
	if rec.Status == StatusDrafted || rec.Status == StatusSaved {
		ts := rec.StartedAt
		if rec.StoppedAt != nil && !rec.StoppedAt.IsZero() {
			ts = *rec.StoppedAt
		}
		d := compileDraft(rec.Goal, nil, ts)
		return &d
	}
	_ = accountID
	return nil
}

func (h *Handler) now() time.Time {
	return h.clock.Now().UTC().Truncate(time.Microsecond)
}

func (h *Handler) saveMeta(accountID, sessionID string, m sessionMeta) {
	h.mu.Lock()
	h.meta[sessionMetaKey{accountID: accountID, sessionID: sessionID}] = m
	h.mu.Unlock()
}

func (h *Handler) loadMeta(accountID, sessionID string) (sessionMeta, bool) {
	h.mu.RLock()
	m, ok := h.meta[sessionMetaKey{accountID: accountID, sessionID: sessionID}]
	h.mu.RUnlock()
	return m, ok
}

func (h *Handler) checkIdempotency(accountID, op, key, payloadHash string) (gen.TeachSession, bool, bool) {
	if key == "" {
		return gen.TeachSession{}, false, false
	}
	h.mu.RLock()
	entry, ok := h.idem[idempotencyKey{accountID: accountID, op: op, key: key}]
	h.mu.RUnlock()
	if !ok {
		return gen.TeachSession{}, false, false
	}
	if entry.payloadHash != payloadHash {
		return gen.TeachSession{}, false, true
	}
	return entry.session, true, false
}

func (h *Handler) recordIdempotency(accountID, op, key, payloadHash string, session gen.TeachSession) {
	if key == "" {
		return
	}
	h.mu.Lock()
	h.idem[idempotencyKey{accountID: accountID, op: op, key: key}] = idempotencyEntry{
		payloadHash: payloadHash,
		session:     session,
	}
	h.mu.Unlock()
}

func (h *Handler) publishTeachEvent(ctx context.Context, accountID, topic string, payload map[string]any) {
	if h.bus == nil {
		return
	}
	env := map[string]any{
		"id":         mcpskills.NewULID(),
		"account_id": accountID,
		"topic":      topic,
		"time":       h.now().Format(time.RFC3339Nano),
		"payload":    payload,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return
	}
	_ = h.bus.Publish(ctx, topic, raw)
}

func formatCommandID(cmd ports.Command) string {
	return fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq)
}

func (h *Handler) logOp(ctx context.Context, accountID, botID, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

// --- Request Validation & Parsing ---

type parsedStartRequest struct {
	goal               string
	maxDurationSeconds int
	targetMode         string
	startURL           string
	deviceID           string
}

func parseStartRequest(body *gen.StartTeachSessionJSONRequestBody) (parsedStartRequest, *httpx.FieldError) {
	out := parsedStartRequest{
		maxDurationSeconds: MaxSessionDurationSeconds,
		targetMode:         TargetModeBotBrowser,
	}
	if body == nil {
		return out, &httpx.FieldError{Field: "/goal", Message: "goal is required"}
	}
	m := map[string]any(*body)

	rawGoal, ok := m["goal"]
	if !ok || rawGoal == nil {
		return out, &httpx.FieldError{Field: "/goal", Message: "goal is required"}
	}
	goalStr, ok := rawGoal.(string)
	if !ok {
		return out, &httpx.FieldError{Field: "/goal", Message: "goal must be a string"}
	}
	goalStr = strings.TrimSpace(goalStr)
	if goalStr == "" {
		return out, &httpx.FieldError{Field: "/goal", Message: "goal must not be empty"}
	}
	if len(goalStr) > maxGoalLen {
		return out, &httpx.FieldError{Field: "/goal", Message: fmt.Sprintf("goal must be at most %d characters", maxGoalLen)}
	}
	out.goal = scrubTeachText(goalStr)

	if rawMax, exists := m["max_duration_seconds"]; exists && rawMax != nil {
		v, ok := asInt(rawMax)
		if !ok || v < 1 || v > MaxSessionDurationSeconds {
			return out, &httpx.FieldError{
				Field:   "/max_duration_seconds",
				Message: fmt.Sprintf("max_duration_seconds must be an integer between 1 and %d", MaxSessionDurationSeconds),
			}
		}
		out.maxDurationSeconds = v
	}

	if rawMode, exists := m["target_mode"]; exists && rawMode != nil {
		mode, ok := rawMode.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/target_mode", Message: "target_mode must be a string"}
		}
		mode = strings.TrimSpace(mode)
		if mode != TargetModeBotBrowser && mode != TargetModeExtension {
			return out, &httpx.FieldError{Field: "/target_mode", Message: "target_mode must be bot_browser or extension"}
		}
		out.targetMode = mode
	}

	if rawURL, exists := m["start_url"]; exists && rawURL != nil {
		uStr, ok := rawURL.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/start_url", Message: "start_url must be a string"}
		}
		uStr = strings.TrimSpace(uStr)
		if uStr != "" {
			if errMsg := validateHTTPURL(uStr); errMsg != "" {
				return out, &httpx.FieldError{Field: "/start_url", Message: errMsg}
			}
			out.startURL = uStr
		}
	}

	if rawDev, exists := m["device_id"]; exists && rawDev != nil {
		devStr, ok := rawDev.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/device_id", Message: "device_id must be a string"}
		}
		devStr = strings.TrimSpace(devStr)
		if devStr == "" || len(devStr) > maxULIDLen {
			return out, &httpx.FieldError{Field: "/device_id", Message: "device_id must be a non-empty identifier up to 26 characters"}
		}
		out.deviceID = devStr
	}

	return out, nil
}

type parsedStopRequest struct {
	events    []TeachEvent
	eventsRef string
	reason    string
	compile   bool
}

func parseStopRequest(body *gen.StopTeachSessionJSONRequestBody) (parsedStopRequest, *httpx.FieldError) {
	out := parsedStopRequest{
		reason:  "completed",
		compile: true,
	}
	if body == nil {
		return out, nil
	}
	m := map[string]any(*body)

	if rawReason, exists := m["reason"]; exists && rawReason != nil {
		reason, ok := rawReason.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/reason", Message: "reason must be a string"}
		}
		reason = strings.TrimSpace(reason)
		switch reason {
		case "completed", "cancelled", "timeout":
			out.reason = reason
		default:
			return out, &httpx.FieldError{Field: "/reason", Message: "reason must be completed, cancelled, or timeout"}
		}
	}

	if rawCompile, exists := m["compile"]; exists && rawCompile != nil {
		b, ok := rawCompile.(bool)
		if !ok {
			return out, &httpx.FieldError{Field: "/compile", Message: "compile must be a boolean"}
		}
		out.compile = b
	}

	if rawRef, exists := m["events_ref"]; exists && rawRef != nil {
		ref, ok := rawRef.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/events_ref", Message: "events_ref must be a string"}
		}
		ref = strings.TrimSpace(ref)
		if len(ref) > maxEventsRefLen {
			return out, &httpx.FieldError{Field: "/events_ref", Message: fmt.Sprintf("events_ref must be at most %d characters", maxEventsRefLen)}
		}
		out.eventsRef = ref
	}

	if rawEvents, exists := m["events"]; exists && rawEvents != nil {
		arr, ok := rawEvents.([]any)
		if !ok {
			return out, &httpx.FieldError{Field: "/events", Message: "events must be an array"}
		}
		if len(arr) > maxRecordedEvents {
			return out, &httpx.FieldError{Field: "/events", Message: fmt.Sprintf("events must contain at most %d items", maxRecordedEvents)}
		}
		events := make([]TeachEvent, 0, len(arr))
		for i, item := range arr {
			obj, ok := item.(map[string]any)
			if !ok {
				return out, &httpx.FieldError{Field: fmt.Sprintf("/events/%d", i), Message: "each event must be an object"}
			}
			kindRaw, hasKind := obj["kind"]
			kind, ok := kindRaw.(string)
			if !hasKind || !ok || strings.TrimSpace(kind) == "" {
				return out, &httpx.FieldError{Field: fmt.Sprintf("/events/%d/kind", i), Message: "event kind must be a non-empty string"}
			}
			ev := TeachEvent{Kind: strings.TrimSpace(kind)}
			if v, ok := obj["target"]; ok && v != nil {
				s, isStr := v.(string)
				if !isStr {
					return out, &httpx.FieldError{Field: fmt.Sprintf("/events/%d/target", i), Message: "event target must be a string"}
				}
				ev.Target = scrubTeachText(strings.TrimSpace(s))
			}
			if v, ok := obj["url"]; ok && v != nil {
				s, isStr := v.(string)
				if !isStr {
					return out, &httpx.FieldError{Field: fmt.Sprintf("/events/%d/url", i), Message: "event url must be a string"}
				}
				ev.URL = scrubTeachText(strings.TrimSpace(s))
			}
			if v, ok := obj["selector"]; ok && v != nil {
				s, isStr := v.(string)
				if !isStr {
					return out, &httpx.FieldError{Field: fmt.Sprintf("/events/%d/selector", i), Message: "event selector must be a string"}
				}
				ev.Selector = scrubTeachText(strings.TrimSpace(s))
			}
			if v, ok := obj["label"]; ok && v != nil {
				s, isStr := v.(string)
				if !isStr {
					return out, &httpx.FieldError{Field: fmt.Sprintf("/events/%d/label", i), Message: "event label must be a string"}
				}
				ev.Label = scrubTeachText(strings.TrimSpace(s))
			}
			if v, ok := obj["text_hint"]; ok && v != nil {
				s, isStr := v.(string)
				if !isStr {
					return out, &httpx.FieldError{Field: fmt.Sprintf("/events/%d/text_hint", i), Message: "event text_hint must be a string"}
				}
				ev.TextHint = scrubTeachText(strings.TrimSpace(s))
			}
			if v, ok := obj["timestamp"]; ok && v != nil {
				s, isStr := v.(string)
				if !isStr {
					return out, &httpx.FieldError{Field: fmt.Sprintf("/events/%d/timestamp", i), Message: "event timestamp must be a string"}
				}
				ev.Timestamp = strings.TrimSpace(s)
			}
			events = append(events, ev)
		}
		out.events = events
	}

	return out, nil
}

type parsedSaveRequest struct {
	name        string
	description string
	skillMD     string
	replayYAML  string
	enabled     bool
	scope       string
	skillID     string
	deviceID    string
}

func parseSaveRequest(body *gen.SaveTeachDraftJSONRequestBody) (parsedSaveRequest, *httpx.FieldError) {
	out := parsedSaveRequest{
		enabled: true,
		scope:   "bot",
	}
	if body == nil {
		return out, &httpx.FieldError{Field: "/name", Message: "name is required"}
	}
	m := map[string]any(*body)

	rawName, ok := m["name"]
	if !ok || rawName == nil {
		return out, &httpx.FieldError{Field: "/name", Message: "name is required"}
	}
	name, ok := rawName.(string)
	if !ok {
		return out, &httpx.FieldError{Field: "/name", Message: "name must be a string"}
	}
	name = strings.TrimSpace(name)
	if errMsg := validateSkillName(name); errMsg != "" {
		return out, &httpx.FieldError{Field: "/name", Message: errMsg}
	}
	out.name = name

	if rawDesc, exists := m["description"]; exists && rawDesc != nil {
		desc, ok := rawDesc.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/description", Message: "description must be a string"}
		}
		desc = strings.TrimSpace(desc)
		if len(desc) > maxDescriptionLen {
			return out, &httpx.FieldError{Field: "/description", Message: fmt.Sprintf("description must be at most %d characters", maxDescriptionLen)}
		}
		out.description = desc
	}

	if rawMD, exists := m["skill_md"]; exists && rawMD != nil {
		md, ok := rawMD.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/skill_md", Message: "skill_md must be a string"}
		}
		if len(md) > maxDraftContentBytes {
			return out, &httpx.FieldError{Field: "/skill_md", Message: fmt.Sprintf("skill_md must be at most %d bytes", maxDraftContentBytes)}
		}
		out.skillMD = md
	}

	if rawReplay, exists := m["replay_yaml"]; exists && rawReplay != nil {
		ry, ok := rawReplay.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/replay_yaml", Message: "replay_yaml must be a string"}
		}
		if len(ry) > maxDraftContentBytes {
			return out, &httpx.FieldError{Field: "/replay_yaml", Message: fmt.Sprintf("replay_yaml must be at most %d bytes", maxDraftContentBytes)}
		}
		out.replayYAML = ry
	}

	if rawEnabled, exists := m["enabled"]; exists && rawEnabled != nil {
		b, ok := rawEnabled.(bool)
		if !ok {
			return out, &httpx.FieldError{Field: "/enabled", Message: "enabled must be a boolean"}
		}
		out.enabled = b
	}

	if rawScope, exists := m["scope"]; exists && rawScope != nil {
		scope, ok := rawScope.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/scope", Message: "scope must be a string"}
		}
		scope = strings.TrimSpace(scope)
		if scope != "bot" && scope != "account" {
			return out, &httpx.FieldError{Field: "/scope", Message: "scope must be bot or account"}
		}
		out.scope = scope
	}

	if rawSkillID, exists := m["skill_id"]; exists && rawSkillID != nil {
		sid, ok := rawSkillID.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/skill_id", Message: "skill_id must be a string"}
		}
		sid = strings.TrimSpace(sid)
		if sid == "" || len(sid) > maxULIDLen {
			return out, &httpx.FieldError{Field: "/skill_id", Message: "skill_id must be a non-empty identifier up to 26 characters"}
		}
		out.skillID = sid
	}

	if rawDevID, exists := m["device_id"]; exists && rawDevID != nil {
		did, ok := rawDevID.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/device_id", Message: "device_id must be a string"}
		}
		did = strings.TrimSpace(did)
		if did == "" || len(did) > maxULIDLen {
			return out, &httpx.FieldError{Field: "/device_id", Message: "device_id must be a non-empty identifier up to 26 characters"}
		}
		out.deviceID = did
	}

	return out, nil
}

func validateHTTPURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "start_url must be a valid http or https URL"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "start_url scheme must be http or https"
	}
	if strings.TrimSpace(u.Host) == "" {
		return "start_url must include a host"
	}
	if u.User != nil {
		return "start_url must not contain embedded credentials"
	}
	return ""
}

func validateSkillName(name string) string {
	if name == "" {
		return "name must not be empty"
	}
	if len(name) > maxSkillNameLen {
		return fmt.Sprintf("name must be at most %d characters", maxSkillNameLen)
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "name must not contain path separators or traversal segments"
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "name must not contain control characters"
		}
	}
	return ""
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0, false
		}
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	default:
		return 0, false
	}
}

// --- Deterministic Teach Draft Compiler (DOMAIN-FLOWS.md F6) ---

func compileDraft(goal string, events []TeachEvent, now time.Time) gen.TeachDraft {
	cleanGoal := scrubTeachText(strings.TrimSpace(goal))
	name := slugifySkillName(cleanGoal)
	steps := len(events)
	ts := now.UTC()
	return gen.TeachDraft{
		Name:        strPtr(name),
		Description: strPtr(cleanGoal),
		SkillMd:     strPtr(renderSkillMD(name, cleanGoal, events)),
		ReplayYaml:  strPtr(renderReplayYAML(cleanGoal, events)),
		StepsCount:  intPtr(steps),
		CompiledAt:  &ts,
	}
}

func renderReplayYAML(goal string, events []TeachEvent) string {
	var b strings.Builder
	b.WriteString("version: 1\n")
	b.WriteString("fallback: guided\n")
	fmt.Fprintf(&b, "goal: %q\n", scrubTeachText(goal))
	if len(events) == 0 {
		b.WriteString("steps: []\n")
		return b.String()
	}
	b.WriteString("steps:\n")
	for _, ev := range events {
		fmt.Fprintf(&b, "  - kind: %q\n", ev.Kind)
		if ev.Target != "" {
			fmt.Fprintf(&b, "    target: %q\n", scrubTeachText(ev.Target))
		}
		if ev.URL != "" {
			fmt.Fprintf(&b, "    url: %q\n", scrubTeachText(ev.URL))
		}
		if ev.Selector != "" {
			fmt.Fprintf(&b, "    selector: %q\n", scrubTeachText(ev.Selector))
		}
		if ev.Label != "" {
			fmt.Fprintf(&b, "    label: %q\n", scrubTeachText(ev.Label))
		}
		if ev.TextHint != "" {
			fmt.Fprintf(&b, "    text_hint: %q\n", scrubTeachText(ev.TextHint))
		}
	}
	return b.String()
}

// renderSkillMD produces the seven-section SKILL.md format specified in
// docs/spec/DOMAIN-FLOWS.md F6.
func renderSkillMD(name, goal string, events []TeachEvent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", name)
	fmt.Fprintf(&b, "## Purpose\n%s\n\n", scrubTeachText(goal))
	b.WriteString("## Preconditions\n- Bot has access to the configured browser backend and required site grants.\n\n")
	b.WriteString("## Inputs\n- None required beyond the goal context.\n\n")
	b.WriteString("## Steps\n")
	if len(events) == 0 {
		b.WriteString("1. Execute the taught workflow toward the stated goal using guided browser actions.\n\n")
	} else {
		for i, ev := range events {
			target := firstNonEmpty(ev.Target, ev.Label, ev.URL, ev.Selector, "page element")
			fmt.Fprintf(&b, "%d. `%s` on %s\n", i+1, ev.Kind, scrubTeachText(target))
		}
		b.WriteString("\n")
	}
	b.WriteString("## Verification\n- Confirm the final page state satisfies the goal before reporting completion.\n\n")
	b.WriteString("## Safety and Limits\n- Every side effect passes policy.Decide and writes an audit row before dispatch; never log or persist secrets.\n\n")
	b.WriteString("## Fallback\n- If deterministic replay.yaml selectors drift, fall back to guided accessibility-tree navigation.\n")
	return b.String()
}

func slugifySkillName(goal string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(goal)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "taught-skill"
	}
	return out
}

// --- Response Mapping & Problem Builders ---

func recordingToSession(rec mcpskills.TeachRecording, meta *sessionMeta, draft *gen.TeachDraft, commandID string, queued bool) gen.TeachSession {
	started := rec.StartedAt.UTC()
	out := gen.TeachSession{
		Id:        strPtr(rec.ID),
		BotId:     strPtr(rec.BotID),
		Goal:      strPtr(rec.Goal),
		Status:    strPtr(rec.Status),
		EventsRef: rec.EventsRef,
		SkillId:   rec.SkillID,
		StartedAt: &started,
		StoppedAt: rec.StoppedAt,
		Draft:     draft,
	}
	if meta != nil {
		if meta.maxDurationSeconds > 0 {
			out.MaxDurationSeconds = intPtr(meta.maxDurationSeconds)
		}
		if meta.targetMode != "" {
			out.TargetMode = strPtr(meta.targetMode)
		}
		if meta.startURL != "" {
			out.StartUrl = strPtr(meta.startURL)
		}
		if meta.deviceID != "" {
			out.DeviceId = strPtr(meta.deviceID)
		}
	}
	if commandID != "" {
		out.CommandId = strPtr(commandID)
	}
	if queued {
		q := true
		out.Queued = &q
	}
	return out
}

func problemWith(ctx context.Context, status int, code, detail string) *gen.Problem {
	scrubbed := scrubTeachText(detail)
	p := &gen.Problem{
		Type:   httpx.DefaultProblemType,
		Title:  http.StatusText(status),
		Status: status,
		Code:   code,
		Detail: &scrubbed,
	}
	if tid := httpx.TraceIDFromContext(ctx); tid != "" {
		p.TraceId = &tid
	}
	return p
}

func validationProblem(ctx context.Context, pointer, detail string) *gen.Problem {
	p := problemWith(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, detail)
	if pointer != "" {
		ptr := pointer
		if !strings.HasPrefix(ptr, "/") {
			ptr = "/" + ptr
		}
		p.Pointer = &ptr
	}
	return p
}

func mapStoreErr(ctx context.Context, err error) *gen.Problem {
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "resource not found")
	case errors.Is(err, ports.ErrConflict):
		return problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "resource conflict")
	case errors.Is(err, ports.ErrInvalidInput):
		return validationProblem(ctx, "", "invalid request input")
	case errors.Is(err, ports.ErrBotOffline):
		return problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "target bot is offline")
	case errors.Is(err, ports.ErrMissingAccount):
		return problemWith(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required")
	default:
		return problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "internal storage error")
	}
}

func startProblemResponse(p *gen.Problem) gen.StartTeachSessionResponseObject {
	switch p.Status {
	case http.StatusBadRequest:
		return gen.StartTeachSession400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnauthorized:
		return gen.StartTeachSession401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusForbidden:
		return gen.StartTeachSession403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(*p)}
	case http.StatusNotFound:
		return gen.StartTeachSession404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(*p)}
	case http.StatusConflict:
		return gen.StartTeachSession409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnprocessableEntity:
		return gen.StartTeachSession422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(*p)}
	case http.StatusTooManyRequests:
		return gen.StartTeachSession429ApplicationProblemPlusJSONResponse{RateLimitedApplicationProblemPlusJSONResponse: gen.RateLimitedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusServiceUnavailable:
		return gen.StartTeachSession503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(*p)}
	default:
		return gen.StartTeachSession500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(*p)}
	}
}

func stopProblemResponse(p *gen.Problem) gen.StopTeachSessionResponseObject {
	switch p.Status {
	case http.StatusBadRequest:
		return gen.StopTeachSession400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnauthorized:
		return gen.StopTeachSession401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusForbidden:
		return gen.StopTeachSession403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(*p)}
	case http.StatusNotFound:
		return gen.StopTeachSession404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(*p)}
	case http.StatusConflict:
		return gen.StopTeachSession409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnprocessableEntity:
		return gen.StopTeachSession422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(*p)}
	case http.StatusTooManyRequests:
		return gen.StopTeachSession429ApplicationProblemPlusJSONResponse{RateLimitedApplicationProblemPlusJSONResponse: gen.RateLimitedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusServiceUnavailable:
		return gen.StopTeachSession503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(*p)}
	default:
		return gen.StopTeachSession500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(*p)}
	}
}

func getDraftProblemResponse(p *gen.Problem) gen.GetTeachDraftResponseObject {
	switch p.Status {
	case http.StatusBadRequest:
		return gen.GetTeachDraft400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnauthorized:
		return gen.GetTeachDraft401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusForbidden:
		return gen.GetTeachDraft403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(*p)}
	case http.StatusNotFound:
		return gen.GetTeachDraft404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(*p)}
	case http.StatusConflict:
		return gen.GetTeachDraft409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnprocessableEntity:
		return gen.GetTeachDraft422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(*p)}
	case http.StatusTooManyRequests:
		return gen.GetTeachDraft429ApplicationProblemPlusJSONResponse{RateLimitedApplicationProblemPlusJSONResponse: gen.RateLimitedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusServiceUnavailable:
		return gen.GetTeachDraft503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(*p)}
	default:
		return gen.GetTeachDraft500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(*p)}
	}
}

func saveProblemResponse(p *gen.Problem) gen.SaveTeachDraftResponseObject {
	switch p.Status {
	case http.StatusBadRequest:
		return gen.SaveTeachDraft400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnauthorized:
		return gen.SaveTeachDraft401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusForbidden:
		return gen.SaveTeachDraft403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(*p)}
	case http.StatusNotFound:
		return gen.SaveTeachDraft404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(*p)}
	case http.StatusConflict:
		return gen.SaveTeachDraft409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnprocessableEntity:
		return gen.SaveTeachDraft422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(*p)}
	case http.StatusTooManyRequests:
		return gen.SaveTeachDraft429ApplicationProblemPlusJSONResponse{RateLimitedApplicationProblemPlusJSONResponse: gen.RateLimitedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusServiceUnavailable:
		return gen.SaveTeachDraft503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(*p)}
	default:
		return gen.SaveTeachDraft500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(*p)}
	}
}

func authOutcome(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "unauthenticated"
	case http.StatusForbidden:
		return "forbidden"
	default:
		return "auth_error"
	}
}

func idempotencyKeyString(k *gen.IdempotencyKey) string {
	if k == nil {
		return ""
	}
	return strings.TrimSpace(*k)
}

func hashCanonical(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func strPtr(s string) *string { return &s }

func strPtrIfNotEmpty(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	cp := strings.TrimSpace(s)
	return &cp
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func intPtr(i int) *int { return &i }

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// --- ServerInterface Composition & Cloud App Wiring ---

// StrictTeachHandler is the subset of gen.StrictServerInterface served by the
// Teach package (implemented by both cloud Handler and bot LocalHandler).
type StrictTeachHandler interface {
	StartTeachSession(ctx context.Context, request gen.StartTeachSessionRequestObject) (gen.StartTeachSessionResponseObject, error)
	StopTeachSession(ctx context.Context, request gen.StopTeachSessionRequestObject) (gen.StopTeachSessionResponseObject, error)
	GetTeachDraft(ctx context.Context, request gen.GetTeachDraftRequestObject) (gen.GetTeachDraftResponseObject, error)
	SaveTeachDraft(ctx context.Context, request gen.SaveTeachDraftRequestObject) (gen.SaveTeachDraftResponseObject, error)
}

// strictAdapter embeds gen.StrictServerInterface (only the 4 teach methods are
// invoked through teachServer) so all 4 teach routes run through oapi-codegen's
// generated strict HTTP request decoder and response encoder.
type strictAdapter struct {
	gen.StrictServerInterface
	h StrictTeachHandler
}

func (a strictAdapter) StartTeachSession(ctx context.Context, request gen.StartTeachSessionRequestObject) (gen.StartTeachSessionResponseObject, error) {
	return a.h.StartTeachSession(ctx, request)
}

func (a strictAdapter) StopTeachSession(ctx context.Context, request gen.StopTeachSessionRequestObject) (gen.StopTeachSessionResponseObject, error) {
	return a.h.StopTeachSession(ctx, request)
}

func (a strictAdapter) GetTeachDraft(ctx context.Context, request gen.GetTeachDraftRequestObject) (gen.GetTeachDraftResponseObject, error) {
	return a.h.GetTeachDraft(ctx, request)
}

func (a strictAdapter) SaveTeachDraft(ctx context.Context, request gen.SaveTeachDraftRequestObject) (gen.SaveTeachDraftResponseObject, error) {
	return a.h.SaveTeachDraft(ctx, request)
}

type teachServer struct {
	gen.ServerInterface
	strict gen.ServerInterface

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so the four Teach operations are served via
// oapi-codegen's strict handler while every other OpenAPI operation delegates
// to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h StrictTeachHandler) gen.ServerInterface {
	s := newTeachServer(base, h, nil)
	s.resolve()
	return s
}

func newTeachServer(base gen.ServerInterface, h StrictTeachHandler, a *app.App) *teachServer {
	if prev, ok := base.(*teachServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	strict := gen.NewStrictHandlerWithOptions(strictAdapter{h: h}, nil, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.FromError(w, r, err)
		},
	})
	return &teachServer{strict: strict, base: base, app: a}
}

func (s *teachServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *teachServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *teachServer) StartTeachSession(w http.ResponseWriter, r *http.Request, botId string, params gen.StartTeachSessionParams) {
	s.strict.StartTeachSession(w, r, botId, params)
}

func (s *teachServer) StopTeachSession(w http.ResponseWriter, r *http.Request, sessionId string, params gen.StopTeachSessionParams) {
	s.strict.StopTeachSession(w, r, sessionId, params)
}

func (s *teachServer) GetTeachDraft(w http.ResponseWriter, r *http.Request, sessionId string) {
	s.strict.GetTeachDraft(w, r, sessionId)
}

func (s *teachServer) SaveTeachDraft(w http.ResponseWriter, r *http.Request, sessionId string, params gen.SaveTeachDraftParams) {
	s.strict.SaveTeachDraft(w, r, sessionId, params)
}

// WireApp wires the Cloud Teach API handlers onto hugo-cloud's API App from
// cmd/hugo-cloud/wire.go whenever teach repositories (or core.store) are present.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var (
		recRepo    ports.TeachRecordingRepo[mcpskills.TeachRecording]
		skillRepo  ports.SkillRepo[mcpskills.Skill]
		revRepo    ports.Repo[mcpskills.SkillRevision]
		botRepo    ports.BotRepo[bots.Bot]
		leaseRepo  ports.BotLeaseRepo[devices.BotLease]
		deviceRepo ports.DeviceRepo[devices.Device]
		commands   = a.Commands
		tx         = a.Tx
		auditor    enforcer.AuditRecorder
	)

	if raw, ok := a.Repos.Lookup(mcpskills.RepoNameTeachRecordings); ok {
		if r, ok := raw.(ports.TeachRecordingRepo[mcpskills.TeachRecording]); ok {
			recRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup(mcpskills.RepoNameSkills); ok {
		if r, ok := raw.(ports.SkillRepo[mcpskills.Skill]); ok {
			skillRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup(mcpskills.RepoNameSkillRevisions); ok {
		if r, ok := raw.(ports.Repo[mcpskills.SkillRevision]); ok {
			revRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("bots"); ok {
		if r, ok := raw.(ports.BotRepo[bots.Bot]); ok {
			botRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("bot_leases"); ok {
		if r, ok := raw.(ports.BotLeaseRepo[devices.BotLease]); ok {
			leaseRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("devices"); ok {
		if r, ok := raw.(ports.DeviceRepo[devices.Device]); ok {
			deviceRepo = r
		}
	}

	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
			gdb := cs.DB()
			isSQLite := cs.Dialect() == corestore.DialectSQLite

			if recRepo == nil {
				d := mcpskills.DialectPostgres
				if isSQLite {
					d = mcpskills.DialectSQLite
				}
				if ms, err := mcpskills.NewFromGORM(d, gdb, mcpskills.WithLogger(a.Logger), mcpskills.WithClock(a.Clock)); err == nil {
					recRepo = ms.TeachRecordings()
					if skillRepo == nil {
						skillRepo = ms.Skills()
					}
					if revRepo == nil {
						revRepo = ms.SkillRevisions()
					}
					if tx == nil {
						tx = ms
					}
				}
			}

			if botRepo == nil {
				d := bots.DialectPostgres
				if isSQLite {
					d = bots.DialectSQLite
				}
				if bs, err := bots.New(gdb, d, bots.WithLogger(a.Logger), bots.WithClock(a.Clock)); err == nil {
					botRepo = bs.Bots()
				}
			}

			if leaseRepo == nil || deviceRepo == nil || commands == nil {
				d := devices.DialectPostgres
				if isSQLite {
					d = devices.DialectSQLite
				}
				if ds, err := devices.NewStore(gdb, d, devices.WithLogger(a.Logger), devices.WithClock(a.Clock)); err == nil {
					if leaseRepo == nil {
						leaseRepo = ds.BotLeases
					}
					if deviceRepo == nil {
						deviceRepo = ds.Devices
					}
					if commands == nil {
						commands = lease.NewCommandAdapter(ds.Commands)
					}
				}
			}

			if appStore, err := approvals.OpenGORM(gdb, approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
				auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
			}
		}
	}

	if recRepo == nil {
		return
	}

	var enf *enforcer.Enforcer
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if e, ok := rawEnf.(*enforcer.Enforcer); ok {
			enf = e
		}
	}
	if enf == nil && a.Enforcer != nil {
		if e, ok := a.Enforcer.(*enforcer.Enforcer); ok {
			enf = e
		}
	}

	handler, err := NewHandler(Config{
		Recordings:     recRepo,
		Skills:         skillRepo,
		SkillRevisions: revRepo,
		Bots:           botRepo,
		BotLeases:      leaseRepo,
		Devices:        deviceRepo,
		Blobs:          a.Blobs,
		Commands:       commands,
		Forwarder:      a.Forwarder,
		Bus:            a.Bus,
		Tx:             tx,
		Enforcer:       enf,
		Auditor:        auditor,
		Clock:          a.Clock,
		Logger:         a.Logger,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_failed"),
			)
		}
		return
	}

	srv := newTeachServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

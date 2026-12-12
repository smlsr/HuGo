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
	"sync/atomic"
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
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the structured log event name for API-TEACH handlers.
	LogEvent = "api.api_teach"

	// AuthzObject is the Casbin object declared on all four Teach operations
	// in api/openapi/paths/teach.yaml.
	AuthzObject = "teach"

	// AuthzActRead and AuthzActWrite are the Casbin actions declared on Teach operations.
	AuthzActRead  = "read"
	AuthzActWrite = "write"

	// Teach session lifecycle states (DOMAIN-FLOWS.md F6).
	StatusRecording = "recording"
	StatusCompiling = "compiling"
	StatusDrafted   = "drafted"
	StatusSaved     = "saved"
	StatusExpired   = "expired"

	// Valid recording target modes for startTeachSession.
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

	maxCacheEntries = 4096
	cacheTTL        = 24 * time.Hour

	skillSourceTeach        = "teach"
	bundleManifestVersion   = 1
	bundleManifestMediaType = "application/vnd.hugo.skill-bundle+json"
)

var (
	// teachSecretTokenRE redacts API credentials and token formats beyond
	// app.ScrubText and telemetry.ScrubString so secrets never reach
	// transcripts, events, URLs, drafts, or logs.
	teachSecretTokenRE = regexp.MustCompile(`(?i)\b(?:hugo_sk_[a-z0-9_-]{6,}|hugo_[a-z0-9_-]{4,}|(?:sk|rk|pk)[-_](?:proj[-_]|live[-_]|test[-_]|ant[-_])?[a-z0-9_-]{8,}|gh[pousr]_[a-z0-9]{10,}|github_pat_[a-z0-9_]{16,}|xox[baprs]-[a-z0-9-]{8,}|akia[0-9a-z]{16}|aiza[0-9a-z_-]{20,})\b`)
	teachJWTRE         = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{4,}\.eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*`)

	errCrossTenantSkill = errors.New("teach: cross-tenant skill_id collision")
)

// scrubTeachText applies app.ScrubText, telemetry.ScrubString, and extended
// credential token redaction so secrets never reach transcripts, events, or drafts.
func scrubTeachText(s string) string {
	if s == "" {
		return ""
	}
	out := app.ScrubText(s)
	out = telemetry.ScrubString(out, false)
	out = teachJWTRE.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = teachSecretTokenRE.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	return out
}

// scrubTeachURL removes userinfo, query strings, and fragments from a URL and
// scrubs any residual secret tokens in the remaining scheme/host/path.
func scrubTeachURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return scrubTeachText(raw)
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return scrubTeachText(u.String())
}

func scrubTeachDraft(d *gen.TeachDraft) {
	if d == nil {
		return
	}
	if d.Name != nil {
		s := scrubTeachText(*d.Name)
		d.Name = &s
	}
	if d.Description != nil {
		s := scrubTeachText(*d.Description)
		d.Description = &s
	}
	if d.SkillMd != nil {
		s := scrubTeachText(*d.SkillMd)
		d.SkillMd = &s
	}
	if d.ReplayYaml != nil {
		s := scrubTeachText(*d.ReplayYaml)
		d.ReplayYaml = &s
	}
}

func scrubTeachSession(s *gen.TeachSession) {
	if s == nil {
		return
	}
	if s.Goal != nil {
		g := scrubTeachText(*s.Goal)
		s.Goal = &g
	}
	if s.StartUrl != nil {
		u := scrubTeachURL(*s.StartUrl)
		if u == "" {
			s.StartUrl = nil
		} else {
			s.StartUrl = &u
		}
	}
	scrubTeachDraft(s.Draft)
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

// teachArtifact is stored as a content-addressed blob under events_ref so
// session metadata (cap, mode, start_url, device_id), scrubbed events, and
// compiled drafts survive across cloud replicas.
type teachArtifact struct {
	Version            int             `json:"version"`
	CloudManaged       bool            `json:"cloud_managed,omitempty"`
	MaxDurationSeconds int             `json:"max_duration_seconds,omitempty"`
	TargetMode         string          `json:"target_mode,omitempty"`
	StartURL           string          `json:"start_url,omitempty"`
	DeviceID           string          `json:"device_id,omitempty"`
	Events             []TeachEvent    `json:"events,omitempty"`
	Draft              *gen.TeachDraft `json:"draft,omitempty"`
}

// skillBundleManifest mirrors internal/skills/store's canonical multi-file
// bundle manifest so saved teach skills store both SKILL.md and replay.yaml.
type skillBundleManifest struct {
	Version int                       `json:"version"`
	Digest  string                    `json:"digest"`
	Files   []skillBundleManifestFile `json:"files"`
}

type skillBundleManifestFile struct {
	Path        string `json:"path"`
	BlobSHA     string `json:"blob_sha"`
	SHA256      string `json:"sha256"`
	Mode        uint32 `json:"mode"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	Executable  bool   `json:"executable"`
}

// Config configures a cloud Teach API Handler.
type Config struct {
	Recordings     ports.TeachRecordingRepo[mcpskills.TeachRecording]
	Skills         ports.SkillRepo[mcpskills.Skill]
	SkillRevisions ports.Repo[mcpskills.SkillRevision]
	Bots           ports.BotRepo[bots.Bot]
	Computers      ports.ComputerRepo[computers.Computer]
	BotLeases      ports.BotLeaseRepo[devices.BotLease]
	Devices        ports.DeviceRepo[devices.Device]
	Blobs          ports.Blobs
	Commands       ports.Commands
	Forwarder      ports.Forwarder
	Bus            ports.Bus
	Tx             ports.Tx
	Enforcer       app.Enforcer
	Auditor        enforcer.AuditRecorder
	Clock          ports.Clock
	Logger         *slog.Logger
	Tracer         trace.Tracer
}

type idempotencyKey struct {
	accountID string
	subject   string
	op        string
	key       string
}

type idempotencyEntry struct {
	payloadHash string
	statusCode  int
	session     gen.TeachSession
	updatedAt   time.Time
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
	events             []TeachEvent
	updatedAt          time.Time
}

// Handler implements the four Teach strict-server OpenAPI operations for
// hugo-cloud: StartTeachSession, StopTeachSession, GetTeachDraft, and
// SaveTeachDraft.
type Handler struct {
	recordings     ports.TeachRecordingRepo[mcpskills.TeachRecording]
	skills         ports.SkillRepo[mcpskills.Skill]
	skillRevisions ports.Repo[mcpskills.SkillRevision]
	bots           ports.BotRepo[bots.Bot]
	computers      ports.ComputerRepo[computers.Computer]
	botLeases      ports.BotLeaseRepo[devices.BotLease]
	devices        ports.DeviceRepo[devices.Device]
	blobs          ports.Blobs
	commands       ports.Commands
	forwarder      ports.Forwarder
	bus            ports.Bus
	tx             ports.Tx
	enforcer       app.Enforcer
	auditor        enforcer.AuditRecorder
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer
	app            *app.App

	eventSeq atomic.Int64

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
		computers:      cfg.Computers,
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

// --- Lazy Dependency Resolution (supports WireApp registration order independence) ---

func (h *Handler) getEnforcer() app.Enforcer {
	if h.enforcer != nil {
		return h.enforcer
	}
	if h.app != nil {
		if h.app.Enforcer != nil {
			return h.app.Enforcer
		}
		if h.app.Repos != nil {
			if raw, ok := h.app.Repos.Lookup("authz.enforcer"); ok {
				if e, ok := raw.(app.Enforcer); ok && e != nil {
					return e
				}
			}
		}
	}
	return nil
}

func (h *Handler) getForwarder() ports.Forwarder {
	if h.forwarder != nil {
		return h.forwarder
	}
	if h.app != nil {
		return h.app.Forwarder
	}
	return nil
}

func (h *Handler) getCommands() ports.Commands {
	if h.app != nil && h.app.Commands != nil {
		return h.app.Commands
	}
	return h.commands
}

func (h *Handler) getBlobs() ports.Blobs {
	if h.blobs != nil {
		return h.blobs
	}
	if h.app != nil {
		return h.app.Blobs
	}
	return nil
}

func (h *Handler) getBus() ports.Bus {
	if h.bus != nil {
		return h.bus
	}
	if h.app != nil {
		return h.app.Bus
	}
	return nil
}

func (h *Handler) getTx() ports.Tx {
	if h.tx != nil {
		return h.tx
	}
	if h.app != nil {
		return h.app.Tx
	}
	return nil
}

func (h *Handler) getComputers() ports.ComputerRepo[computers.Computer] {
	if h.computers != nil {
		return h.computers
	}
	if h.app != nil && h.app.Repos != nil {
		if raw, ok := h.app.Repos.Lookup("computers"); ok {
			if r, ok := raw.(ports.ComputerRepo[computers.Computer]); ok {
				return r
			}
		}
	}
	return nil
}

func (h *Handler) getBotLeases() ports.BotLeaseRepo[devices.BotLease] {
	if h.botLeases != nil {
		return h.botLeases
	}
	if h.app != nil && h.app.Repos != nil {
		if raw, ok := h.app.Repos.Lookup("bot_leases"); ok {
			if r, ok := raw.(ports.BotLeaseRepo[devices.BotLease]); ok {
				return r
			}
		}
	}
	return nil
}

func (h *Handler) getDevices() ports.DeviceRepo[devices.Device] {
	if h.devices != nil {
		return h.devices
	}
	if h.app != nil && h.app.Repos != nil {
		if raw, ok := h.app.Repos.Lookup("devices"); ok {
			if r, ok := raw.(ports.DeviceRepo[devices.Device]); ok {
				return r
			}
		}
	}
	return nil
}

// StartTeachSession implements POST /api/v1/bots/{botId}/teach/sessions.
func (h *Handler) StartTeachSession(ctx context.Context, req gen.StartTeachSessionRequestObject) (gen.StartTeachSessionResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "teach.start_session",
		trace.WithAttributes(attribute.String("teach.operation", "startTeachSession")))
	defer span.End()

	accountID, principal, authProb := h.authorize(ctx, "startTeachSession", AuthzActWrite)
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
	if entry, hit, conflict := h.checkIdempotency(accountID, principal.Subject, "startTeachSession", idemKey, payloadHash); conflict {
		h.logOp(ctx, accountID, botID, "idempotency_conflict")
		return startProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		h.logOp(ctx, accountID, derefStr(entry.session.BotId), "idempotent_replay")
		return gen.StartTeachSession200JSONResponse{
			Body:    entry.session,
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
				h.recordAuthzRefusal(ctx, principal, "startTeachSession", AuthzActWrite, "cross_tenant_or_missing", http.StatusNotFound)
				h.logOp(ctx, accountID, botID, "not_found")
				return startProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "bot not found")), nil
			}
			h.logOp(ctx, accountID, botID, "store_error")
			return startProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load bot")), nil
		}
	}

	// Validate explicit device_id belongs to caller's tenant and is not revoked.
	if parsed.deviceID != "" {
		if prob := h.validateExplicitDevice(ctx, principal, "startTeachSession", parsed.deviceID); prob != nil {
			h.logOp(ctx, accountID, botID, prob.Code)
			return startProblemResponse(prob), nil
		}
	}

	// Reject concurrent active recording sessions on the same bot (auto-expiring
	// any recording whose duration cap has already elapsed).
	now := h.now()
	if prob := h.checkConcurrentRecording(ctx, accountID, botID, now); prob != nil {
		h.logOp(ctx, accountID, botID, prob.Code)
		return startProblemResponse(prob), nil
	}

	// Per DOMAIN-FLOWS.md F4 & F6, live teach start MUST forward through an
	// active device tunnel and return 503 bot_offline whenever offline or unset.
	fwd := h.getForwarder()
	deviceID, devErr := h.resolveOnlineDeviceID(ctx, botID, parsed.deviceID, "", botRow.ComputerID)
	if devErr != nil {
		h.logOp(ctx, accountID, botID, "store_error")
		return startProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to resolve bot device")), nil
	}
	if fwd == nil || deviceID == "" {
		h.logOp(ctx, accountID, botID, "bot_offline")
		return startProblemResponse(problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "target bot is offline")), nil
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
		fwd,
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

	// Scrub all forwarded text/draft fields before persisting, caching, or returning.
	scrubTeachSession(&session)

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
	startedAt := now
	if session.StartedAt != nil && !session.StartedAt.IsZero() {
		startedAt = session.StartedAt.UTC()
	} else {
		session.StartedAt = &startedAt
	}
	maxDur := clampDurationSeconds(parsed.maxDurationSeconds)
	if session.MaxDurationSeconds != nil && *session.MaxDurationSeconds > 0 && *session.MaxDurationSeconds < maxDur {
		maxDur = *session.MaxDurationSeconds
	}
	session.DeviceId = strPtrIfNotEmpty(deviceID)
	session.MaxDurationSeconds = intPtr(maxDur)
	session.TargetMode = strPtr(parsed.targetMode)
	session.StartUrl = strPtrIfNotEmpty(parsed.startURL)

	meta := sessionMeta{
		maxDurationSeconds: maxDur,
		targetMode:         parsed.targetMode,
		startURL:           parsed.startURL,
		deviceID:           deviceID,
		draft:              cloneTeachDraft(session.Draft),
		updatedAt:          now,
	}

	eventsRef := session.EventsRef
	if blobs := h.getBlobs(); blobs != nil {
		if ref, bErr := storeTeachArtifact(ctx, blobs, teachArtifact{
			Version:            1,
			MaxDurationSeconds: maxDur,
			TargetMode:         parsed.targetMode,
			StartURL:           parsed.startURL,
			DeviceID:           deviceID,
			Draft:              session.Draft,
		}); bErr == nil && ref != "" {
			eventsRef = &ref
			session.EventsRef = &ref
		}
	}

	row := mcpskills.TeachRecording{
		ID:        sessionID,
		AccountID: accountID,
		BotID:     botID,
		Goal:      scrubTeachText(derefStr(session.Goal)),
		Status:    derefStr(session.Status),
		EventsRef: eventsRef,
		SkillID:   session.SkillId,
		StartedAt: startedAt,
		StoppedAt: session.StoppedAt,
	}
	if err := h.recordings.Put(ctx, row); err != nil {
		h.logOp(ctx, accountID, botID, "store_error")
		return startProblemResponse(mapStoreErr(ctx, err)), nil
	}

	h.saveMeta(accountID, sessionID, meta)
	h.recordIdempotency(accountID, principal.Subject, "startTeachSession", idemKey, payloadHash, http.StatusOK, session)
	h.publishAsyncEvent(ctx, accountID, deviceID, botID, gen.TeachStartedEvent{
		SessionID:  sessionID,
		ComputerID: derefStr(botRow.ComputerID),
		Goal:       row.Goal,
	})
	h.logOp(ctx, accountID, botID, "ok")
	return gen.StartTeachSession200JSONResponse{
		Body:    cloneTeachSession(session),
		Headers: gen.StartTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// StopTeachSession implements POST /api/v1/teach/sessions/{sessionId}/stop.
func (h *Handler) StopTeachSession(ctx context.Context, req gen.StopTeachSessionRequestObject) (gen.StopTeachSessionResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "teach.stop_session",
		trace.WithAttributes(attribute.String("teach.operation", "stopTeachSession")))
	defer span.End()

	accountID, principal, authProb := h.authorize(ctx, "stopTeachSession", AuthzActWrite)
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
	if entry, hit, conflict := h.checkIdempotency(accountID, principal.Subject, "stopTeachSession", idemKey, payloadHash); conflict {
		h.logOp(ctx, accountID, "", "idempotency_conflict")
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		h.logOp(ctx, accountID, derefStr(entry.session.BotId), "idempotent_replay")
		return gen.StopTeachSession200JSONResponse{
			Body:    entry.session,
			Headers: gen.StopTeachSession200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	rec, err := h.recordings.Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.recordAuthzRefusal(ctx, principal, "stopTeachSession", AuthzActWrite, "cross_tenant_or_missing", http.StatusNotFound)
			h.logOp(ctx, accountID, "", "not_found")
			return stopProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "teach session not found")), nil
		}
		h.logOp(ctx, accountID, "", "store_error")
		return stopProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load teach session")), nil
	}

	now := h.now()
	meta, _ := h.loadSessionState(ctx, accountID, rec)
	capDur := durationCapFromMeta(meta)

	var botComputerID *string
	if h.bots != nil && rec.BotID != "" {
		if botRow, bErr := h.bots.Get(ctx, rec.BotID); bErr == nil {
			botComputerID = botRow.ComputerID
		}
	}

	fwd := h.getForwarder()
	deviceID, devErr := h.resolveOnlineDeviceID(ctx, rec.BotID, "", meta.deviceID, botComputerID)
	if devErr != nil {
		h.logOp(ctx, accountID, rec.BotID, "store_error")
		return stopProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to resolve bot device")), nil
	}

	// Enforce recording duration cap; still forward stop to hugod when online so
	// the bot-side recorder halts cleanly before transitioning cloud state to expired.
	if rec.Status == StatusRecording && now.Sub(rec.StartedAt) > capDur {
		if fwd != nil && deviceID != "" {
			_, _ = h.forwardTeachRequest(
				ctx,
				fwd,
				principal,
				deviceID,
				http.MethodPost,
				"/api/v1/teach/sessions/"+url.PathEscape(sessionID)+"/stop",
				"",
				map[string]any{
					"reason":  "timeout",
					"compile": false,
				},
			)
		}
		rec.Status = StatusExpired
		rec.StoppedAt = &now
		if putErr := h.recordings.Put(ctx, rec); putErr != nil {
			h.logOp(ctx, accountID, rec.BotID, "store_error")
			return stopProblemResponse(mapStoreErr(ctx, putErr)), nil
		}
		h.publishAsyncEvent(ctx, accountID, deviceID, rec.BotID, gen.TeachStoppedEvent{
			SessionID: sessionID,
			Reason:    "timeout",
			Status:    StatusExpired,
		})
		h.logOp(ctx, accountID, rec.BotID, "session_expired")
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session exceeded maximum recording duration and expired")), nil
	}
	if rec.Status == StatusSaved || rec.Status == StatusExpired {
		h.logOp(ctx, accountID, rec.BotID, "session_terminal")
		return stopProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session is already in terminal state "+rec.Status)), nil
	}

	// Per DOMAIN-FLOWS.md F4 & F6, live teach stop MUST forward through the tunnel
	// and return 503 bot_offline whenever offline or unset.
	if fwd == nil || deviceID == "" {
		h.logOp(ctx, accountID, rec.BotID, "bot_offline")
		return stopProblemResponse(problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "target bot is offline")), nil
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
		fwd,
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

	// Scrub all forwarded fields (including compiled draft) before storing or caching.
	scrubTeachSession(&session)

	if derefStr(session.Id) != "" && derefStr(session.Id) != sessionID {
		h.logOp(ctx, accountID, rec.BotID, "forward_mismatch")
		return stopProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "forwarded teach session id mismatch")), nil
	}
	session.Id = strPtr(sessionID)
	session.BotId = strPtr(rec.BotID)
	if derefStr(session.Goal) == "" {
		session.Goal = strPtr(scrubTeachText(rec.Goal))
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
	if meta.maxDurationSeconds > 0 {
		session.MaxDurationSeconds = intPtr(meta.maxDurationSeconds)
	}
	if meta.targetMode != "" {
		session.TargetMode = strPtr(meta.targetMode)
	}
	if meta.startURL != "" {
		session.StartUrl = strPtr(meta.startURL)
	}
	session.DeviceId = strPtrIfNotEmpty(deviceID)

	rec.Status = derefStr(session.Status)
	rec.StoppedAt = &stoppedAt
	externalRefSupplied := false
	if parsed.eventsRef != "" {
		ref := parsed.eventsRef
		rec.EventsRef = &ref
		session.EventsRef = &ref
		externalRefSupplied = true
	} else if session.EventsRef != nil && strings.TrimSpace(*session.EventsRef) != "" {
		ref := strings.TrimSpace(*session.EventsRef)
		rec.EventsRef = &ref
		session.EventsRef = &ref
		externalRefSupplied = true
	}
	if session.Draft != nil {
		meta.draft = cloneTeachDraft(session.Draft)
	}
	if len(parsed.events) > 0 {
		meta.events = append([]TeachEvent(nil), parsed.events...)
	}
	meta.deviceID = deviceID
	meta.updatedAt = now

	if blobs := h.getBlobs(); blobs != nil && (len(meta.events) > 0 || (!externalRefSupplied && isCloudTeachArtifactRef(ctx, blobs, rec.EventsRef))) {
		if ref, bErr := storeTeachArtifact(ctx, blobs, teachArtifact{
			Version:            1,
			MaxDurationSeconds: meta.maxDurationSeconds,
			TargetMode:         meta.targetMode,
			StartURL:           meta.startURL,
			DeviceID:           meta.deviceID,
			Events:             meta.events,
			Draft:              meta.draft,
		}); bErr == nil && ref != "" {
			rec.EventsRef = &ref
			session.EventsRef = &ref
		}
	}
	if (session.EventsRef == nil || strings.TrimSpace(*session.EventsRef) == "") && rec.EventsRef != nil && strings.TrimSpace(*rec.EventsRef) != "" {
		ref := strings.TrimSpace(*rec.EventsRef)
		session.EventsRef = &ref
	}

	if err := h.recordings.Put(ctx, rec); err != nil {
		h.logOp(ctx, accountID, rec.BotID, "store_error")
		return stopProblemResponse(mapStoreErr(ctx, err)), nil
	}

	h.saveMeta(accountID, sessionID, meta)
	h.recordIdempotency(accountID, principal.Subject, "stopTeachSession", idemKey, payloadHash, http.StatusOK, session)

	var evCountPtr *int32
	if session.Draft != nil && session.Draft.StepsCount != nil {
		c := int32(*session.Draft.StepsCount)
		evCountPtr = &c
	} else if len(parsed.events) > 0 {
		c := int32(len(parsed.events))
		evCountPtr = &c
	}
	h.publishAsyncEvent(ctx, accountID, deviceID, rec.BotID, gen.TeachStoppedEvent{
		SessionID:  sessionID,
		EventCount: evCountPtr,
		Reason:     parsed.reason,
		Status:     teachStoppedEventStatus(parsed.reason, rec.Status),
	})
	if rec.Status == StatusDrafted {
		var draftDigest string
		if session.Draft != nil {
			draftDigest, _ = computeSkillBundleDigest(derefStr(session.Draft.SkillMd), derefStr(session.Draft.ReplayYaml))
		}
		h.publishAsyncEvent(ctx, accountID, deviceID, rec.BotID, gen.TeachDraftedEvent{
			SessionID: sessionID,
			Digest:    draftDigest,
		})
	}

	h.logOp(ctx, accountID, rec.BotID, "ok")
	return gen.StopTeachSession200JSONResponse{
		Body:    cloneTeachSession(session),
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

	accountID, principal, authProb := h.authorize(ctx, "getTeachDraft", AuthzActRead)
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
			h.recordAuthzRefusal(ctx, principal, "getTeachDraft", AuthzActRead, "cross_tenant_or_missing", http.StatusNotFound)
			h.logOp(ctx, accountID, "", "not_found")
			return getDraftProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "teach session not found")), nil
		}
		h.logOp(ctx, accountID, "", "store_error")
		return getDraftProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load teach session")), nil
	}

	now := h.now()
	meta, hasMeta := h.loadSessionState(ctx, accountID, rec)
	capDur := durationCapFromMeta(meta)
	if rec.Status == StatusRecording && now.Sub(rec.StartedAt) > capDur {
		rec.Status = StatusExpired
		rec.StoppedAt = &now
		if putErr := h.recordings.Put(ctx, rec); putErr != nil {
			h.logOp(ctx, accountID, rec.BotID, "store_error")
			return getDraftProblemResponse(mapStoreErr(ctx, putErr)), nil
		}
	}

	draft := h.resolveDraft(ctx, rec, meta)
	var metaPtr *sessionMeta
	if hasMeta {
		metaPtr = &meta
	}
	resp := recordingToSession(rec, metaPtr, draft, "", false)
	scrubTeachSession(&resp)
	h.logOp(ctx, accountID, rec.BotID, "ok")

	return gen.GetTeachDraft200JSONResponse{
		Body:    resp,
		Headers: gen.GetTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// SaveTeachDraft implements POST /api/v1/teach/sessions/{sessionId}/save.
// Per DOMAIN-FLOWS.md F4, saving a draft into a skill is a config write: the
// cloud atomically writes the skill, revision, updated recording, and enqueues
// a durable teach.draft.save command so offline bots apply it on reconnect
// (returning 202 Accepted when queued).
func (h *Handler) SaveTeachDraft(ctx context.Context, req gen.SaveTeachDraftRequestObject) (gen.SaveTeachDraftResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "teach.save_draft",
		trace.WithAttributes(attribute.String("teach.operation", "saveTeachDraft")))
	defer span.End()

	accountID, principal, authProb := h.authorize(ctx, "saveTeachDraft", AuthzActWrite)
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
	if entry, hit, conflict := h.checkIdempotency(accountID, principal.Subject, "saveTeachDraft", idemKey, payloadHash); conflict {
		h.logOp(ctx, accountID, "", "idempotency_conflict")
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "Idempotency-Key reused with different request payload")), nil
	} else if hit {
		h.logOp(ctx, accountID, derefStr(entry.session.BotId), "idempotent_replay")
		if entry.statusCode == http.StatusAccepted {
			return gen.SaveTeachDraft202JSONResponse{
				Body:    entry.session,
				Headers: gen.SaveTeachDraft202ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
			}, nil
		}
		return gen.SaveTeachDraft200JSONResponse{
			Body:    entry.session,
			Headers: gen.SaveTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}

	rec, err := h.recordings.Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.recordAuthzRefusal(ctx, principal, "saveTeachDraft", AuthzActWrite, "cross_tenant_or_missing", http.StatusNotFound)
			h.logOp(ctx, accountID, "", "not_found")
			return saveProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "teach session not found")), nil
		}
		h.logOp(ctx, accountID, "", "store_error")
		return saveProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load teach session")), nil
	}

	switch rec.Status {
	case StatusExpired:
		h.logOp(ctx, accountID, rec.BotID, "session_expired")
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "cannot save an expired teach session")), nil
	case StatusRecording:
		h.logOp(ctx, accountID, rec.BotID, "session_recording")
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session must be stopped before saving")), nil
	case StatusCompiling:
		h.logOp(ctx, accountID, rec.BotID, "session_compiling")
		return saveProblemResponse(problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "teach session draft is still compiling")), nil
	}

	if parsed.deviceID != "" {
		if prob := h.validateExplicitDevice(ctx, principal, "saveTeachDraft", parsed.deviceID); prob != nil {
			h.logOp(ctx, accountID, rec.BotID, prob.Code)
			return saveProblemResponse(prob), nil
		}
	}

	var botComputerID *string
	if h.bots != nil && rec.BotID != "" {
		if botRow, bErr := h.bots.Get(ctx, rec.BotID); bErr == nil {
			botComputerID = botRow.ComputerID
		}
	}

	now := h.now()
	meta, hasMeta := h.loadSessionState(ctx, accountID, rec)
	existingDraft := h.resolveDraft(ctx, rec, meta)

	description := parsed.description
	if description == "" {
		description = rec.Goal
	}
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

	// Scrub any accidental secret-like values before persisting or queueing.
	cleanName := scrubTeachText(parsed.name)
	description = scrubTeachText(description)
	skillMD = scrubTeachText(skillMD)
	replayYAML = scrubTeachText(replayYAML)

	stepsCount := len(meta.events)
	if existingDraft != nil && existingDraft.StepsCount != nil && *existingDraft.StepsCount > stepsCount {
		stepsCount = *existingDraft.StepsCount
	}
	savedDraft := gen.TeachDraft{
		Name:        strPtr(cleanName),
		Description: strPtr(description),
		SkillMd:     strPtr(skillMD),
		ReplayYaml:  strPtr(replayYAML),
		StepsCount:  intPtr(stepsCount),
		CompiledAt:  &now,
	}

	blobs := h.getBlobs()
	digest, contentRef, bErr := storeSkillBundle(ctx, blobs, skillMD, replayYAML)
	if bErr != nil {
		h.logOp(ctx, accountID, rec.BotID, "blob_error")
		return saveProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to store skill bundle")), nil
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

	author := principal.Subject
	if author == "" {
		author = "system"
	}

	// Resolve target device preserving paired/last-known unrevoked device even
	// when its online lease has expired so offline bots drain teach.draft.save
	// upon reconnect (DOMAIN-FLOWS.md F4).
	deviceID, _, devErr := h.resolveTargetDeviceID(ctx, rec.BotID, parsed.deviceID, meta.deviceID, botComputerID)
	if devErr != nil {
		h.logOp(ctx, accountID, rec.BotID, "store_error")
		return saveProblemResponse(problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to resolve target device")), nil
	}

	priorRec := rec
	priorRec.EventsRef = cloneStrPtr(rec.EventsRef)
	priorRec.SkillID = cloneStrPtr(rec.SkillID)
	priorRec.StoppedAt = cloneTimePtr(rec.StoppedAt)

	meta.draft = cloneTeachDraft(&savedDraft)
	if deviceID != "" {
		meta.deviceID = deviceID
	}
	meta.updatedAt = now
	if blobs != nil && isCloudTeachArtifactRef(ctx, blobs, rec.EventsRef) {
		if ref, artErr := storeTeachArtifact(ctx, blobs, teachArtifact{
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

	cmds := h.getCommands()
	var (
		commandID       string
		queued          bool
		savedRevision   = 1
		existedInTenant bool
		priorSkill      mcpskills.Skill
		wroteSkill      bool
		wroteRevision   bool
	)

	persistFn := func(txCtx context.Context) error {
		if h.skills != nil {
			revision := 1
			existedInTenant = false
			priorSkill = mcpskills.Skill{}
			existing, gErr := h.skills.Get(txCtx, skillID)
			if gErr == nil {
				revision = existing.Revision + 1
				existedInTenant = true
				priorSkill = existing
			} else if !errors.Is(gErr, ports.ErrNotFound) {
				// Never swallow transient storage errors as revision 1.
				return gErr
			}
			savedRevision = revision

			skillRow := mcpskills.Skill{
				ID:          skillID,
				AccountID:   accountID,
				BotID:       botIDPtr,
				Name:        cleanName,
				Description: description,
				Source:      skillSourceTeach,
				Revision:    revision,
				Digest:      digest,
				ContentRef:  contentRef,
				Enabled:     parsed.enabled,
			}
			if putErr := h.skills.Put(txCtx, skillRow); putErr != nil {
				// Distinguish a cross-tenant PK collision from an in-tenant conflict
				// so another tenant's skill_id never leaks via a 409 oracle.
				if parsed.skillID != "" && !existedInTenant && errors.Is(putErr, ports.ErrConflict) {
					return errCrossTenantSkill
				}
				return putErr
			}
			wroteSkill = true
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
				wroteRevision = true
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

	if tx := h.getTx(); tx != nil {
		err = tx.InTx(ctx, persistFn)
	} else {
		err = persistFn(ctx)
	}
	if err != nil {
		if errors.Is(err, errCrossTenantSkill) {
			h.recordAuthzRefusal(ctx, principal, "saveTeachDraft", AuthzActWrite, "cross_tenant_skill", http.StatusNotFound)
			h.logOp(ctx, accountID, rec.BotID, "not_found")
			return saveProblemResponse(problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "skill not found")), nil
		}
		h.logOp(ctx, accountID, rec.BotID, "save_error")
		return saveProblemResponse(mapStoreErr(ctx, err)), nil
	}

	// Enqueue the bot command AFTER committing the mcp-skills transaction so
	// separate store transaction keys / single-connection SQLite pools never
	// deadlock; execute a compensating rollback if Enqueue fails.
	if cmds != nil && deviceID != "" {
		cmdPayload, _ := json.Marshal(SaveDraftCommand{
			IdempotencyKey: idemKey,
			SessionID:      sessionID,
			BotID:          rec.BotID,
			SkillID:        skillID,
			Name:           cleanName,
			Description:    description,
			SkillMD:        skillMD,
			ReplayYAML:     replayYAML,
			StepsCount:     stepsCount,
			Digest:         digest,
			ContentRef:     contentRef,
			Scope:          parsed.scope,
			Enabled:        parsed.enabled,
			Author:         author,
		})
		cmd, enqErr := cmds.Enqueue(ctx, deviceID, CmdTeachDraftSave, cmdPayload)
		if enqErr != nil {
			compCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			rollbackFn := func(rbCtx context.Context) error {
				if err := h.recordings.Put(rbCtx, priorRec); err != nil {
					return err
				}
				if wroteRevision && h.skillRevisions != nil {
					if err := h.skillRevisions.Delete(rbCtx, mcpskills.EncodeSkillRevisionID(skillID, savedRevision)); err != nil && !errors.Is(err, ports.ErrNotFound) {
						return err
					}
				}
				if wroteSkill && h.skills != nil {
					if existedInTenant {
						if err := h.skills.Put(rbCtx, priorSkill); err != nil {
							return err
						}
					} else {
						if err := h.skills.Delete(rbCtx, skillID); err != nil && !errors.Is(err, ports.ErrNotFound) {
							return err
						}
					}
				}
				return nil
			}
			var rbErr error
			if tx := h.getTx(); tx != nil {
				rbErr = tx.InTx(compCtx, rollbackFn)
			} else {
				rbErr = rollbackFn(compCtx)
			}
			if rbErr != nil {
				h.logOp(ctx, accountID, rec.BotID, "save_rollback_error")
			} else {
				h.logOp(ctx, accountID, rec.BotID, "save_enqueue_error")
			}
			return saveProblemResponse(mapStoreErr(ctx, enqErr)), nil
		}
		commandID = formatCommandID(cmd)
		queued = true
	}

	h.saveMeta(accountID, sessionID, meta)

	var metaPtr *sessionMeta
	if hasMeta || meta.deviceID != "" {
		metaPtr = &meta
	}
	resp := recordingToSession(rec, metaPtr, &savedDraft, commandID, queued)

	statusCode := http.StatusOK
	if queued {
		statusCode = http.StatusAccepted
	}
	h.recordIdempotency(accountID, principal.Subject, "saveTeachDraft", idemKey, payloadHash, statusCode, resp)
	h.publishAsyncEvent(ctx, accountID, deviceID, rec.BotID, gen.SkillSavedEvent{
		ID:       skillID,
		Revision: int32(savedRevision),
		Digest:   digest,
		Name:     cleanName,
		Source:   skillSourceTeach,
	})
	h.logOp(ctx, accountID, rec.BotID, "ok")

	if queued {
		return gen.SaveTeachDraft202JSONResponse{
			Body:    cloneTeachSession(resp),
			Headers: gen.SaveTeachDraft202ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
		}, nil
	}
	return gen.SaveTeachDraft200JSONResponse{
		Body:    cloneTeachSession(resp),
		Headers: gen.SaveTeachDraft200ResponseHeaders{XHugoVersion: strPtr(buildinfo.FullVersion())},
	}, nil
}

// --- Authorization, Device Resolution, Forwarding, Persistence, and Compilation Helpers ---

// authorize enforces fail-closed authentication, tenant scoping, and Casbin
// authorization on every Teach operation.
func (h *Handler) authorize(ctx context.Context, opID, act string) (string, *enforcer.Principal, *gen.Problem) {
	p, ok := enforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(p.Subject) == "" {
		return "", nil, problemWith(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required")
	}

	acct := strings.TrimSpace(p.AccountID)
	if acct == "" {
		// Tenant-scoped teach routes require a concrete tenant account (reject
		// platform operators or unscoped principals fail-closed with 403).
		h.recordAuthzRefusal(ctx, &p, opID, act, "missing_tenant_scope", http.StatusForbidden)
		return "", &p, problemWith(ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden")
	}

	// Reject cross-tenant account context mismatches as 404 without leaking existence.
	if ctxAcct, hasCtx := ports.AccountFromContext(ctx); hasCtx {
		if trimmed := strings.TrimSpace(ctxAcct); trimmed != "" && !strings.EqualFold(trimmed, acct) {
			h.recordAuthzRefusal(ctx, &p, opID, act, "cross_tenant", http.StatusNotFound)
			return acct, &p, problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "resource not found")
		}
	}

	enf := h.getEnforcer()
	if enf == nil {
		return acct, &p, problemWith(ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable")
	}

	allowed, err := enf.Enforce(ctx, p.Subject, p.Domain(), AuthzObject, act)
	if err != nil {
		return acct, &p, problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "authorization check failed")
	}
	if !allowed {
		h.recordAuthzRefusal(ctx, &p, opID, act, "policy_denied", http.StatusForbidden)
		return acct, &p, problemWith(ctx, http.StatusForbidden, httpx.CodeForbidden, "forbidden")
	}
	return acct, &p, nil
}

func (h *Handler) recordAuthzRefusal(ctx context.Context, principal *enforcer.Principal, opID, act, reason string, status int) {
	if h.auditor == nil {
		return
	}
	actor := "anonymous"
	accountID := ""
	if principal != nil {
		if sub := strings.TrimSpace(principal.Subject); sub != "" {
			actor = sanitizeAuditActor(sub)
		}
		accountID = strings.TrimSpace(principal.AccountID)
	}
	if accountID == "" {
		if acct, ok := ports.AccountFromContext(ctx); ok {
			accountID = strings.TrimSpace(acct)
		}
	}
	outcome := "deny"
	if status == http.StatusNotFound {
		outcome = "denied_cross_tenant"
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        h.now(),
		AccountID: accountID,
		Actor:     actor,
		Obj:       AuthzObject,
		Act:       act,
		Operation: opID,
		Target:    AuthzObject, // Generic object class only — never target resource or tenant name.
		Outcome:   outcome,
		Reason:    reason,
		Status:    status,
	})
}

func sanitizeAuditActor(sub string) string {
	s := strings.TrimSpace(sub)
	if s == "" || strings.Contains(s, "@") {
		return "redacted_actor"
	}
	return s
}

func (h *Handler) validateExplicitDevice(ctx context.Context, principal *enforcer.Principal, opID, deviceID string) *gen.Problem {
	devRepo := h.getDevices()
	if devRepo == nil || strings.TrimSpace(deviceID) == "" {
		return nil
	}
	dev, err := devRepo.Get(ctx, strings.TrimSpace(deviceID))
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.recordAuthzRefusal(ctx, principal, opID, AuthzActWrite, "cross_tenant_or_missing_device", http.StatusNotFound)
			return problemWith(ctx, http.StatusNotFound, httpx.CodeNotFound, "device not found")
		}
		return problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to load device")
	}
	if dev.RevokedAt != nil {
		return problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "target device is revoked")
	}
	return nil
}

func (h *Handler) isDeviceUnrevoked(ctx context.Context, deviceID string) (bool, error) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return false, nil
	}
	devRepo := h.getDevices()
	if devRepo == nil {
		return true, nil
	}
	dev, err := devRepo.Get(ctx, deviceID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return dev.RevokedAt == nil, nil
}

func (h *Handler) deviceFromComputer(ctx context.Context, computerID *string) (string, error) {
	if computerID == nil || strings.TrimSpace(*computerID) == "" {
		return "", nil
	}
	compRepo := h.getComputers()
	if compRepo == nil {
		return "", nil
	}
	comp, err := compRepo.Get(ctx, strings.TrimSpace(*computerID))
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	if comp.DeviceID == nil || strings.TrimSpace(*comp.DeviceID) == "" {
		return "", nil
	}
	devID := strings.TrimSpace(*comp.DeviceID)
	ok, err := h.isDeviceUnrevoked(ctx, devID)
	if err != nil || !ok {
		return "", err
	}
	return devID, nil
}

// resolveOnlineDeviceID resolves an active, unrevoked device for live teach
// operations (start/stop): explicit device -> unexpired bot_lease ->
// bot's computer.device_id -> last-known session device. Never falls back to
// unrelated tenant devices or a raw computer ID.
func (h *Handler) resolveOnlineDeviceID(ctx context.Context, botID, explicitDeviceID, fallbackDeviceID string, computerID *string) (string, error) {
	if devID := strings.TrimSpace(explicitDeviceID); devID != "" {
		ok, err := h.isDeviceUnrevoked(ctx, devID)
		if err != nil || !ok {
			return "", err
		}
		return devID, nil
	}
	if leaseRepo := h.getBotLeases(); leaseRepo != nil && strings.TrimSpace(botID) != "" {
		l, err := leaseRepo.Get(ctx, strings.TrimSpace(botID))
		if err == nil {
			devID := strings.TrimSpace(l.DeviceID)
			if devID != "" && (l.ExpiresAt.IsZero() || l.ExpiresAt.After(h.now())) {
				ok, dErr := h.isDeviceUnrevoked(ctx, devID)
				if dErr != nil {
					return "", dErr
				}
				if ok {
					return devID, nil
				}
			}
		} else if !errors.Is(err, ports.ErrNotFound) {
			return "", err
		}
	}
	if devID, err := h.deviceFromComputer(ctx, computerID); err != nil || devID != "" {
		return devID, err
	}
	if devID := strings.TrimSpace(fallbackDeviceID); devID != "" {
		ok, err := h.isDeviceUnrevoked(ctx, devID)
		if err != nil || !ok {
			return "", err
		}
		return devID, nil
	}
	return "", nil
}

// resolveTargetDeviceID resolves the bot's paired/last-known unrevoked device
// for offline-queueable config writes (SaveTeachDraft), preserving the bot's
// device_id even when its online lease has expired so the bot drains
// teach.draft.save on reconnect. Never falls back to unrelated tenant devices
// or a raw computer ID.
func (h *Handler) resolveTargetDeviceID(ctx context.Context, botID, explicitDeviceID, fallbackDeviceID string, computerID *string) (deviceID string, onlineLease bool, err error) {
	if devID := strings.TrimSpace(explicitDeviceID); devID != "" {
		ok, dErr := h.isDeviceUnrevoked(ctx, devID)
		if dErr != nil || !ok {
			return "", false, dErr
		}
		return devID, false, nil
	}
	if leaseRepo := h.getBotLeases(); leaseRepo != nil && strings.TrimSpace(botID) != "" {
		l, lErr := leaseRepo.Get(ctx, strings.TrimSpace(botID))
		if lErr == nil {
			devID := strings.TrimSpace(l.DeviceID)
			if devID != "" {
				ok, dErr := h.isDeviceUnrevoked(ctx, devID)
				if dErr != nil {
					return "", false, dErr
				}
				if ok {
					online := l.ExpiresAt.IsZero() || l.ExpiresAt.After(h.now())
					return devID, online, nil
				}
			}
		} else if !errors.Is(lErr, ports.ErrNotFound) {
			return "", false, lErr
		}
	}
	if devID, cErr := h.deviceFromComputer(ctx, computerID); cErr != nil || devID != "" {
		return devID, false, cErr
	}
	if devID := strings.TrimSpace(fallbackDeviceID); devID != "" {
		ok, dErr := h.isDeviceUnrevoked(ctx, devID)
		if dErr != nil || !ok {
			return "", false, dErr
		}
		return devID, false, nil
	}
	return "", false, nil
}

// checkConcurrentRecording rejects starting a new recording on a bot that
// already has an active (non-expired) recording session.
func (h *Handler) checkConcurrentRecording(ctx context.Context, accountID, botID string, now time.Time) *gen.Problem {
	cursor := ""
	for {
		page, err := h.recordings.List(ctx, ports.ListOpts{
			Limit:  100,
			Cursor: cursor,
			Filter: map[string]string{
				"bot_id": botID,
				"status": StatusRecording,
			},
		})
		if err != nil {
			return problemWith(ctx, http.StatusInternalServerError, httpx.CodeInternal, "failed to check active teach sessions")
		}
		for _, existing := range page.Items {
			if existing.BotID != botID || existing.Status != StatusRecording {
				continue
			}
			meta, _ := h.loadSessionState(ctx, accountID, existing)
			capDur := durationCapFromMeta(meta)
			if now.Sub(existing.StartedAt) > capDur {
				existing.Status = StatusExpired
				existing.StoppedAt = &now
				if putErr := h.recordings.Put(ctx, existing); putErr != nil {
					return mapStoreErr(ctx, putErr)
				}
				continue
			}
			return problemWith(ctx, http.StatusConflict, httpx.CodeConflict, "bot already has an active teach recording session")
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return nil
}

func (h *Handler) forwardTeachRequest(
	ctx context.Context,
	fwd ports.Forwarder,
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
	if err := fwd.Forward(rec, req, deviceID); err != nil {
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
		switch status {
		case http.StatusNotFound:
			code = httpx.CodeNotFound
		case http.StatusConflict:
			code = httpx.CodeConflict
		case http.StatusUnprocessableEntity:
			code = httpx.CodeValidationFailed
		case http.StatusForbidden:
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

func storeTeachArtifact(ctx context.Context, blobs ports.Blobs, art teachArtifact) (string, error) {
	if blobs == nil {
		return "", nil
	}
	if art.Version == 0 {
		art.Version = 1
	}
	art.CloudManaged = true
	art.StartURL = scrubTeachURL(art.StartURL)
	if art.Draft != nil {
		cp := cloneTeachDraft(art.Draft)
		scrubTeachDraft(cp)
		art.Draft = cp
	}
	raw, err := json.Marshal(art)
	if err != nil {
		return "", err
	}
	info, err := blobs.Put(ctx, bytes.NewReader(raw), "application/json")
	if err != nil {
		return "", err
	}
	return "sha256:" + info.SHA256, nil
}

func loadTeachArtifact(ctx context.Context, blobs ports.Blobs, ref string) (*teachArtifact, bool) {
	if blobs == nil || strings.TrimSpace(ref) == "" {
		return nil, false
	}
	sha := strings.TrimPrefix(strings.TrimSpace(ref), "sha256:")
	rc, _, err := blobs.Get(ctx, sha)
	if err != nil {
		return nil, false
	}
	defer func() { _ = rc.Close() }()
	raw, err := io.ReadAll(io.LimitReader(rc, maxBlobArtifactBytes))
	if err != nil {
		return nil, false
	}
	var art teachArtifact
	if err := json.Unmarshal(raw, &art); err != nil {
		return nil, false
	}
	if art.Version == 0 && art.Draft == nil && art.MaxDurationSeconds == 0 && len(art.Events) == 0 && art.DeviceID == "" {
		return nil, false
	}
	if art.Draft != nil {
		scrubTeachDraft(art.Draft)
	}
	art.StartURL = scrubTeachURL(art.StartURL)
	return &art, true
}

// isCloudTeachArtifactRef reports whether ref is nil/empty or points to a
// cloud-managed teachArtifact blob in blobs (explicitly tagged cloud_managed:
// true, as opposed to an external caller- or bot-supplied events_ref that must
// be preserved untouched).
func isCloudTeachArtifactRef(ctx context.Context, blobs ports.Blobs, ref *string) bool {
	if ref == nil || strings.TrimSpace(*ref) == "" {
		return true
	}
	art, ok := loadTeachArtifact(ctx, blobs, *ref)
	return ok && art.CloudManaged
}

func computeSkillBundleDigest(skillMD, replayYAML string) (string, []byte) {
	mdSum := sha256.Sum256([]byte(skillMD))
	rySum := sha256.Sum256([]byte(replayYAML))
	canonical := fmt.Sprintf("SKILL.md:%x\nreplay.yaml:%x\n", mdSum, rySum)
	bundleSum := sha256.Sum256([]byte(canonical))
	return "sha256:" + hex.EncodeToString(bundleSum[:]), []byte(canonical)
}

// storeSkillBundle persists both SKILL.md and replay.yaml as content-addressed
// blobs plus a canonical bundle manifest matching internal/skills/store.
func storeSkillBundle(ctx context.Context, blobs ports.Blobs, skillMD, replayYAML string) (digest, contentRef string, err error) {
	digest, _ = computeSkillBundleDigest(skillMD, replayYAML)
	if blobs == nil {
		return digest, digest, nil
	}

	mdBytes := []byte(skillMD)
	mdInfo, err := blobs.Put(ctx, bytes.NewReader(mdBytes), "text/markdown; charset=utf-8")
	if err != nil {
		return "", "", err
	}
	ryBytes := []byte(replayYAML)
	ryInfo, err := blobs.Put(ctx, bytes.NewReader(ryBytes), "application/yaml; charset=utf-8")
	if err != nil {
		return "", "", err
	}

	manifestBytes, err := json.Marshal(skillBundleManifest{
		Version: bundleManifestVersion,
		Digest:  digest,
		Files: []skillBundleManifestFile{
			{
				Path:        "SKILL.md",
				BlobSHA:     mdInfo.SHA256,
				SHA256:      mdInfo.SHA256,
				Mode:        0o644,
				Size:        int64(len(mdBytes)),
				ContentType: "text/markdown; charset=utf-8",
				Executable:  false,
			},
			{
				Path:        "replay.yaml",
				BlobSHA:     ryInfo.SHA256,
				SHA256:      ryInfo.SHA256,
				Mode:        0o644,
				Size:        int64(len(ryBytes)),
				ContentType: "application/yaml; charset=utf-8",
				Executable:  false,
			},
		},
	})
	if err != nil {
		return "", "", err
	}
	manifestInfo, err := blobs.Put(ctx, bytes.NewReader(manifestBytes), bundleManifestMediaType)
	if err != nil {
		return "", "", err
	}
	return digest, "sha256:" + manifestInfo.SHA256, nil
}

func (h *Handler) loadSessionState(ctx context.Context, accountID string, rec mcpskills.TeachRecording) (sessionMeta, bool) {
	if m, ok := h.loadMeta(accountID, rec.ID); ok {
		return m, true
	}
	if rec.EventsRef != nil {
		if art, ok := loadTeachArtifact(ctx, h.getBlobs(), *rec.EventsRef); ok {
			m := sessionMeta{
				maxDurationSeconds: clampDurationSecondsOrZero(art.MaxDurationSeconds),
				targetMode:         art.TargetMode,
				startURL:           art.StartURL,
				deviceID:           art.DeviceID,
				draft:              cloneTeachDraft(art.Draft),
				events:             append([]TeachEvent(nil), art.Events...),
				updatedAt:          h.now(),
			}
			h.saveMeta(accountID, rec.ID, m)
			return m, true
		}
	}
	return sessionMeta{}, false
}

func (h *Handler) resolveDraft(ctx context.Context, rec mcpskills.TeachRecording, meta sessionMeta) *gen.TeachDraft {
	if meta.draft != nil {
		return cloneTeachDraft(meta.draft)
	}
	if rec.EventsRef != nil && strings.TrimSpace(*rec.EventsRef) != "" {
		if art, ok := loadTeachArtifact(ctx, h.getBlobs(), *rec.EventsRef); ok && art.Draft != nil {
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

func clampDurationSeconds(sec int) int {
	if sec <= 0 || sec > MaxSessionDurationSeconds {
		return MaxSessionDurationSeconds
	}
	return sec
}

func clampDurationSecondsOrZero(sec int) int {
	if sec <= 0 {
		return 0
	}
	if sec > MaxSessionDurationSeconds {
		return MaxSessionDurationSeconds
	}
	return sec
}

func durationCapFromMeta(meta sessionMeta) time.Duration {
	if meta.maxDurationSeconds > 0 && meta.maxDurationSeconds <= MaxSessionDurationSeconds {
		return time.Duration(meta.maxDurationSeconds) * time.Second
	}
	return MaxSessionDuration
}

func (h *Handler) now() time.Time {
	return h.clock.Now().UTC().Truncate(time.Microsecond)
}

func (h *Handler) saveMeta(accountID, sessionID string, m sessionMeta) {
	now := h.now()
	m.updatedAt = now
	m.draft = cloneTeachDraft(m.draft)
	if len(m.events) > 0 {
		m.events = append([]TeachEvent(nil), m.events...)
	}
	h.mu.Lock()
	evictMetaMapLocked(h.meta, now)
	h.meta[sessionMetaKey{accountID: accountID, sessionID: sessionID}] = m
	h.mu.Unlock()
}

func (h *Handler) loadMeta(accountID, sessionID string) (sessionMeta, bool) {
	now := h.now()
	h.mu.RLock()
	m, ok := h.meta[sessionMetaKey{accountID: accountID, sessionID: sessionID}]
	h.mu.RUnlock()
	if !ok || (!m.updatedAt.IsZero() && now.Sub(m.updatedAt) > cacheTTL) {
		return sessionMeta{}, false
	}
	m.draft = cloneTeachDraft(m.draft)
	if len(m.events) > 0 {
		m.events = append([]TeachEvent(nil), m.events...)
	}
	return m, true
}

func (h *Handler) checkIdempotency(accountID, subject, op, key, payloadHash string) (idempotencyEntry, bool, bool) {
	if key == "" {
		return idempotencyEntry{}, false, false
	}
	now := h.now()
	h.mu.RLock()
	entry, ok := h.idem[idempotencyKey{accountID: accountID, subject: subject, op: op, key: key}]
	h.mu.RUnlock()
	if !ok || (!entry.updatedAt.IsZero() && now.Sub(entry.updatedAt) > cacheTTL) {
		return idempotencyEntry{}, false, false
	}
	if entry.payloadHash != payloadHash {
		return idempotencyEntry{}, false, true
	}
	entry.session = cloneTeachSession(entry.session)
	return entry, true, false
}

func (h *Handler) recordIdempotency(accountID, subject, op, key, payloadHash string, statusCode int, session gen.TeachSession) {
	if key == "" {
		return
	}
	now := h.now()
	h.mu.Lock()
	evictIdemMapLocked(h.idem, now)
	h.idem[idempotencyKey{accountID: accountID, subject: subject, op: op, key: key}] = idempotencyEntry{
		payloadHash: payloadHash,
		statusCode:  statusCode,
		session:     cloneTeachSession(session),
		updatedAt:   now,
	}
	h.mu.Unlock()
}

func evictIdemMapLocked(m map[idempotencyKey]idempotencyEntry, now time.Time) {
	if len(m) < maxCacheEntries {
		return
	}
	for k, v := range m {
		if !v.updatedAt.IsZero() && now.Sub(v.updatedAt) > cacheTTL {
			delete(m, k)
		}
	}
	for len(m) >= maxCacheEntries {
		var oldestKey idempotencyKey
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

func evictMetaMapLocked(m map[sessionMetaKey]sessionMeta, now time.Time) {
	if len(m) < maxCacheEntries {
		return
	}
	for k, v := range m {
		if !v.updatedAt.IsZero() && now.Sub(v.updatedAt) > cacheTTL {
			delete(m, k)
		}
	}
	for len(m) >= maxCacheEntries {
		var oldestKey sessionMetaKey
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

func cloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func cloneTimePtr(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func cloneTeachDraft(d *gen.TeachDraft) *gen.TeachDraft {
	if d == nil {
		return nil
	}
	return &gen.TeachDraft{
		Name:        cloneStrPtr(d.Name),
		Description: cloneStrPtr(d.Description),
		SkillMd:     cloneStrPtr(d.SkillMd),
		ReplayYaml:  cloneStrPtr(d.ReplayYaml),
		StepsCount:  cloneIntPtr(d.StepsCount),
		CompiledAt:  cloneTimePtr(d.CompiledAt),
	}
}

func cloneTeachSession(s gen.TeachSession) gen.TeachSession {
	return gen.TeachSession{
		Id:                 cloneStrPtr(s.Id),
		BotId:              cloneStrPtr(s.BotId),
		Goal:               cloneStrPtr(s.Goal),
		Status:             cloneStrPtr(s.Status),
		EventsRef:          cloneStrPtr(s.EventsRef),
		SkillId:            cloneStrPtr(s.SkillId),
		StartedAt:          cloneTimePtr(s.StartedAt),
		StoppedAt:          cloneTimePtr(s.StoppedAt),
		MaxDurationSeconds: cloneIntPtr(s.MaxDurationSeconds),
		TargetMode:         cloneStrPtr(s.TargetMode),
		StartUrl:           cloneStrPtr(s.StartUrl),
		DeviceId:           cloneStrPtr(s.DeviceId),
		CommandId:          cloneStrPtr(s.CommandId),
		Queued:             cloneBoolPtr(s.Queued),
		Draft:              cloneTeachDraft(s.Draft),
	}
}

// teachStoppedEventStatus maps a teach stop reason and recording status strictly
// to the AsyncAPI TeachStoppedData.status enum ("stopped", "expired", "cancelled").
func teachStoppedEventStatus(reason, recStatus string) string {
	switch reason {
	case "cancelled":
		return "cancelled"
	case "timeout":
		return StatusExpired
	}
	if recStatus == StatusExpired {
		return StatusExpired
	}
	return "stopped"
}

// publishAsyncEvent publishes a canonical AsyncAPI event encoded with
// gen.EncodeEventEnvelope to the configured ports.Bus.
func (h *Handler) publishAsyncEvent(ctx context.Context, accountID, deviceID, botID string, ev gen.HugoEvent) {
	bus := h.getBus()
	if bus == nil || ev == nil {
		return
	}
	env := gen.EventEnvelope{
		Type:      ev.Type(),
		AccountID: accountID,
		DeviceID:  deviceID,
		Seq:       h.eventSeq.Add(1),
		At:        h.now(),
		BotID:     botID,
	}
	raw, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return
	}
	_ = bus.Publish(ctx, ev.Type(), raw)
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
			out.startURL = scrubTeachURL(uStr)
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
				ev.URL = scrubTeachURL(strings.TrimSpace(s))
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
	if scrubTeachText(name) != name {
		return out, &httpx.FieldError{Field: "/name", Message: "name must not contain credential or secret values"}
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
		out.description = scrubTeachText(desc)
	}

	if rawMD, exists := m["skill_md"]; exists && rawMD != nil {
		md, ok := rawMD.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/skill_md", Message: "skill_md must be a string"}
		}
		if len(md) > maxDraftContentBytes {
			return out, &httpx.FieldError{Field: "/skill_md", Message: fmt.Sprintf("skill_md must be at most %d bytes", maxDraftContentBytes)}
		}
		out.skillMD = scrubTeachText(md)
	}

	if rawReplay, exists := m["replay_yaml"]; exists && rawReplay != nil {
		ry, ok := rawReplay.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/replay_yaml", Message: "replay_yaml must be a string"}
		}
		if len(ry) > maxDraftContentBytes {
			return out, &httpx.FieldError{Field: "/replay_yaml", Message: fmt.Sprintf("replay_yaml must be at most %d bytes", maxDraftContentBytes)}
		}
		out.replayYAML = scrubTeachText(ry)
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
			fmt.Fprintf(&b, "    url: %q\n", scrubTeachURL(ev.URL))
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
	fmt.Fprintf(&b, "# %s\n\n", scrubTeachText(name))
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
		Goal:      strPtr(scrubTeachText(rec.Goal)),
		Status:    strPtr(rec.Status),
		EventsRef: cloneStrPtr(rec.EventsRef),
		SkillId:   cloneStrPtr(rec.SkillID),
		StartedAt: &started,
		StoppedAt: cloneTimePtr(rec.StoppedAt),
		Draft:     cloneTeachDraft(draft),
	}
	if meta != nil {
		if meta.maxDurationSeconds > 0 {
			out.MaxDurationSeconds = intPtr(meta.maxDurationSeconds)
		}
		if meta.targetMode != "" {
			out.TargetMode = strPtr(meta.targetMode)
		}
		if meta.startURL != "" {
			out.StartUrl = strPtr(scrubTeachURL(meta.startURL))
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
	case http.StatusNotFound:
		return "cross_tenant_not_found"
	case http.StatusServiceUnavailable:
		return "authz_unavailable"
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
// Runtime ports (Enforcer, Forwarder, Commands, Blobs, Bus) are resolved lazily
// from a so registration order in cmd/hugo-cloud/wire.go cannot cause nil ports.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var (
		recRepo    ports.TeachRecordingRepo[mcpskills.TeachRecording]
		skillRepo  ports.SkillRepo[mcpskills.Skill]
		revRepo    ports.Repo[mcpskills.SkillRevision]
		botRepo    ports.BotRepo[bots.Bot]
		compRepo   ports.ComputerRepo[computers.Computer]
		leaseRepo  ports.BotLeaseRepo[devices.BotLease]
		deviceRepo ports.DeviceRepo[devices.Device]
		commands   ports.Commands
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
	if raw, ok := a.Repos.Lookup("computers"); ok {
		if r, ok := raw.(ports.ComputerRepo[computers.Computer]); ok {
			compRepo = r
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

			if compRepo == nil {
				d := computers.DialectPostgres
				if isSQLite {
					d = computers.DialectSQLite
				}
				if compStore, err := computers.NewStore(gdb, d, computers.WithLogger(a.Logger)); err == nil {
					compRepo = compStore.Computers()
				}
			}

			if leaseRepo == nil || deviceRepo == nil || a.Commands == nil {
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
					if a.Commands == nil {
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

	handler, err := NewHandler(Config{
		Recordings:     recRepo,
		Skills:         skillRepo,
		SkillRevisions: revRepo,
		Bots:           botRepo,
		Computers:      compRepo,
		BotLeases:      leaseRepo,
		Devices:        deviceRepo,
		Commands:       commands,
		Tx:             tx,
		Auditor:        auditor,
		Clock:          a.Clock,
		Logger:         a.Logger,
	})
	if err != nil {
		return
	}
	// Attach app reference so Enforcer, Forwarder, Commands, Blobs, and Bus
	// resolve lazily even when registered after teachapi.WireApp.
	handler.app = a

	srv := newTeachServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register("teach.handler", handler)
}

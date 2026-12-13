// Package session implements HUGO's Teach session state machine
// (`recording` -> `compiling` -> `drafted` -> `saved` | `expired`),
// draft-skill card events with editable fields and Save / Test / Add to routine
// actions, and local HTTP handlers for the four teach operations on hugod
// (ticket TCH-SESSION, docs/spec/DESIGN.md §10.2, docs/spec/DOMAIN-FLOWS.md F6).
package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillsstore "github.com/hugo-ai/hugo/internal/skills/store"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/teach/compile"
	"github.com/hugo-ai/hugo/internal/teach/recorder"
	"github.com/hugo-ai/hugo/internal/teach/replay"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// Session lifecycle states (DOMAIN-FLOWS F6).
	StatusRecording = "recording"
	StatusCompiling = "compiling"
	StatusDrafted   = "drafted"
	StatusSaved     = "saved"
	StatusExpired   = "expired"

	// DefaultMaxRecordingDuration caps an active teach recording (10 min, DESIGN §10.2).
	DefaultMaxRecordingDuration = recorder.DefaultMaxDuration

	// DefaultDraftTTL bounds how long an unsaved draft remains actionable before
	// transitioning to expired.
	DefaultDraftTTL = 24 * time.Hour

	// DefaultGoal is persisted on TeachRecording when startTeachSession omits
	// or supplies a whitespace-only goal (mcpskills requires non-empty goal).
	DefaultGoal = "Teach session"

	// LogEvent is the canonical structured log event name for TCH-SESSION.
	LogEvent = "tch.tch_session"

	// Machine-readable RFC 9457 Problem Details error codes for Teach sessions.
	CodeTeachInProgress     = "teach_in_progress"
	CodeTeachSessionExpired = "teach_session_expired"
	CodeTeachDraftNotReady  = "teach_draft_not_ready"
	CodeTeachAlreadySaved   = "teach_already_saved"
	CodeTeachInvalidState   = "teach_invalid_state"

	ownerSubject       = "role:owner"
	maxEventsBlobBytes = 16 * 1024 * 1024
)

var (
	// ErrTeachInProgress indicates a recording is already active for this bot
	// (maps to HTTP 409 with code `teach_in_progress`).
	ErrTeachInProgress = fmt.Errorf("%w: %s", ports.ErrConflict, CodeTeachInProgress)

	// ErrSessionExpired indicates a teach session expired before completion.
	ErrSessionExpired = fmt.Errorf("%w: %s", ports.ErrConflict, CodeTeachSessionExpired)

	// ErrDraftNotReady indicates a draft was requested or saved before compiling completed.
	ErrDraftNotReady = fmt.Errorf("%w: %s", ports.ErrConflict, CodeTeachDraftNotReady)

	// ErrAlreadySaved indicates a draft was already saved into the skill store.
	ErrAlreadySaved = fmt.Errorf("%w: %s", ports.ErrConflict, CodeTeachAlreadySaved)

	// ErrInvalidState indicates an operation is not valid for the session's current state.
	ErrInvalidState = fmt.Errorf("%w: %s", ports.ErrConflict, CodeTeachInvalidState)

	// ErrUntrustedActor indicates untrusted text/actor attempted to mutate or test a teach draft.
	ErrUntrustedActor = errors.New("teach session: untrusted actor cannot perform teach action")

	reValidSessionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

	// Fallback goal sanitization mirrors internal/teach/compile safety checks so
	// goal-synthesized SKILL.md drafts never carry executable code fences,
	// untrusted tags, or control-plane directives.
	reFallbackFenceBlock   = regexp.MustCompile("(?s)(?:```.*?```|~~~.*?~~~)")
	reFallbackFenceMarker  = regexp.MustCompile("(?:```+|~~~+)")
	reFallbackUntrustedTag = regexp.MustCompile(`(?i)</?\s*untrusted_content\b[^>]*>`)
	reFallbackControlPlane = regexp.MustCompile(`(?i)(?:\b(?:skill_run_script|set_approval_mode|change_approval_mode|policy_set_mode|set_policy_mode|policy_override|bypass_policy|disable_policy|grant_role|approve_action|install_plugin|plugin_install|add_policy_rule|policy_rule_add|exec_command|run_shell|run_command|shell_exec)\b|\b(?:bash|sh|zsh|dash|powershell|pwsh|cmd\.exe|python|python3|node|perl|ruby)\s+(?:-c|-e|-Command)\b|\|\s*(?:ba|z)?sh\b|\b(?:curl|wget)\s+https?://\S*|\$\([^)]*\))`)

	// Compile-time checks against real upstream packages.
	_ RecordingHandle = (*recorder.Recorder)(nil)
	_ DraftCompiler   = (*compile.Compiler)(nil)
	_ SkillSaver      = (*skillsstore.Store)(nil)
	_ SkillTester     = (*replay.Toolset)(nil)
	_ EventSink       = (*eventlog.Log)(nil)
)

// RecordingHandle represents an active teach recording (satisfied by *recorder.Recorder).
type RecordingHandle interface {
	SessionID() string
	Stop(ctx context.Context) (recorder.RecordingResult, error)
}

// StartRecordingInput supplies parameters to RecorderFactory.StartRecording.
type StartRecordingInput struct {
	SessionID      string
	AccountID      string
	BotID          string
	ComputerID     string
	ConversationID string
	Goal           string
	Actor          string
}

// RecorderFactory starts an underlying teach recording when a session begins.
type RecorderFactory interface {
	StartRecording(ctx context.Context, req StartRecordingInput) (RecordingHandle, error)
}

// RecorderFactoryFunc adapts a plain function to RecorderFactory.
type RecorderFactoryFunc func(ctx context.Context, req StartRecordingInput) (RecordingHandle, error)

// StartRecording calls f(ctx, req).
func (f RecorderFactoryFunc) StartRecording(ctx context.Context, req StartRecordingInput) (RecordingHandle, error) {
	return f(ctx, req)
}

// DraftCompiler compiles a stopped recording into a skill draft (satisfied by *compile.Compiler).
type DraftCompiler interface {
	Compile(ctx context.Context, req compile.CompileRequest) (*compile.CompileResult, error)
}

// SkillSaver persists a reviewed teach draft into the skill store (satisfied by *skillsstore.Store).
type SkillSaver interface {
	Create(ctx context.Context, req skillsstore.CreateRequest) (*skillsstore.SavedSkill, error)
}

// SkillTester runs a skill once in ask mode (satisfied by *replay.Toolset).
type SkillTester interface {
	TestSkill(ctx context.Context, req replay.TestSkillRequest) (*replay.RunResult, error)
}

// EventSink appends generated AsyncAPI events inside the active transaction
// (satisfied by *eventlog.Log).
type EventSink interface {
	Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error)
}

// CardSink receives draft-skill card events when a session compiles to drafted.
type CardSink interface {
	EmitDraftCard(ctx context.Context, ev DraftCardEvent) error
}

// CardSinkFunc adapts a plain function to CardSink.
type CardSinkFunc func(ctx context.Context, ev DraftCardEvent) error

// EmitDraftCard calls f(ctx, ev).
func (f CardSinkFunc) EmitDraftCard(ctx context.Context, ev DraftCardEvent) error {
	return f(ctx, ev)
}

// Config configures a teach session Manager.
type Config struct {
	// Repo persists tenant-scoped teach_recordings rows (defaults to in-memory repo when nil).
	Repo ports.TeachRecordingRepo[mcpskills.TeachRecording]

	// Tx optionally wraps repository writes and event appends in one transaction.
	Tx ports.Tx

	// Events optionally appends teach.started, teach.stopped, and teach.drafted events.
	Events EventSink

	// Cards optionally receives rich DraftCardEvent payloads on draft creation.
	Cards CardSink

	// RecorderFactory optionally starts a live *recorder.Recorder on Start.
	RecorderFactory RecorderFactory

	// Compiler compiles stopped recordings into SKILL.md + replay.yaml drafts.
	Compiler DraftCompiler

	// Skills persists reviewed drafts into the versioned skill store.
	Skills SkillSaver

	// Tester runs saved or drafted skills in forced ask mode.
	Tester SkillTester

	// RecordingTTL bounds active recordings before expiry (defaults to DefaultMaxRecordingDuration).
	RecordingTTL time.Duration

	// DraftTTL bounds unsaved drafts before expiry (defaults to DefaultDraftTTL).
	DraftTTL time.Duration

	// Redactor overrides the default secret redactor.
	Redactor *recorder.Redactor

	// KnownSecrets registers additional raw secret strings that must never appear in drafts or logs.
	KnownSecrets []string

	// Clock overrides wall time (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Telemetry wires logger and tracer from initialized telemetry.Providers.
	Telemetry *telemetry.Providers

	// Logger overrides the structured logger for tch.tch_session events.
	Logger *slog.Logger

	// Tracer overrides the OpenTelemetry tracer.
	Tracer trace.Tracer
}

// StartRequest starts a new teach recording session for one bot.
type StartRequest struct {
	SessionID      string
	BotID          string
	ComputerID     string
	ConversationID string
	Goal           string
	Actor          string
	Origin         string
	IdempotencyKey string
}

// StopRequest stops an active teach recording session and compiles its draft.
type StopRequest struct {
	SessionID      string
	Reason         string
	Events         []recorder.Event
	EventsPath     string
	EventsRef      string
	WorkDir        string
	StartURL       string
	Actor          string
	Origin         string
	IdempotencyKey string
}

// SaveRequest saves a drafted skill (with optional user edits) into the skill store.
type SaveRequest struct {
	SessionID      string
	Edits          DraftEdits
	Scope          loader.Scope
	Enabled        *bool
	Actor          string
	Origin         string
	IdempotencyKey string
}

// TestRequest executes a drafted or saved skill once in forced ask mode.
type TestRequest struct {
	SessionID      string
	RunID          string
	ConversationID string
	Mode           replay.Mode
	Params         map[string]any
	SecretParams   []string
	KnownSecrets   []string
	Target         actions.Target
	SkipNavigate   bool
	Actor          string
	Origin         string
	IdempotencyKey string
}

// SessionResult wraps the persisted TeachRecording row and its generated OpenAPI projection.
type SessionResult struct {
	Recording mcpskills.TeachRecording
	Session   gen.TeachSession
	ExpiresAt time.Time
}

// DraftResult wraps a teach session and its reviewable draft-skill card.
type DraftResult struct {
	Recording mcpskills.TeachRecording
	Session   gen.TeachSession
	Card      DraftCard
}

// SaveResult wraps the saved teach session, persisted skill, and updated draft card.
type SaveResult struct {
	Recording mcpskills.TeachRecording
	Session   gen.TeachSession
	Skill     *skillsstore.SavedSkill
	Card      DraftCard
}

// TestResult captures the outcome of running a teach session's skill in ask mode.
type TestResult struct {
	RunID     string            `json:"run_id"`
	SessionID string            `json:"session_id"`
	BotID     string            `json:"bot_id"`
	SkillID   string            `json:"skill_id,omitempty"`
	SkillName string            `json:"skill_name"`
	Mode      ports.PolicyMode  `json:"mode"`
	ForceAsk  bool              `json:"force_ask"`
	Replay    *replay.RunResult `json:"replay,omitempty"`
}

type botKey struct {
	accountID string
	botID     string
}

type mgrIdemKey struct {
	accountID string
	op        string
	key       string
}

type mgrIdemEntry struct {
	payloadHash string
	sessionRes  *SessionResult
	draftRes    *DraftResult
	saveRes     *SaveResult
}

const maxMgrIdemEntries = 4096

type sessionState struct {
	recording       mcpskills.TeachRecording
	conversationID  string
	computerID      string
	handle          RecordingHandle
	card            *DraftCard
	savedSkill      *skillsstore.SavedSkill
	expiresAt       time.Time
	stopping        bool
	saving          bool
	saveIdemKey     string
	savePayloadHash string
	savedResult     *SaveResult
}

// Manager coordinates the teach session state machine across recorder,
// compiler, skill store, and replay tester.
type Manager struct {
	repo            ports.TeachRecordingRepo[mcpskills.TeachRecording]
	tx              ports.Tx
	events          EventSink
	cards           CardSink
	recorderFactory RecorderFactory
	compiler        DraftCompiler
	skills          SkillSaver
	tester          SkillTester
	recordingTTL    time.Duration
	draftTTL        time.Duration
	redactor        *recorder.Redactor
	knownSecrets    []string
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer

	mu        sync.Mutex
	sessions  map[string]*sessionState
	activeBot map[botKey]string
	idem      map[mgrIdemKey]mgrIdemEntry
}

// NewManager constructs a teach session Manager from cfg.
func NewManager(cfg Config) (*Manager, error) {
	repo := cfg.Repo
	if repo == nil {
		repo = fakes.NewMemoryRepo[mcpskills.TeachRecording](
			func(r mcpskills.TeachRecording) string { return r.ID },
		)
	}

	recordingTTL := cfg.RecordingTTL
	if recordingTTL <= 0 {
		recordingTTL = DefaultMaxRecordingDuration
	}
	if recordingTTL > DefaultMaxRecordingDuration {
		recordingTTL = DefaultMaxRecordingDuration
	}

	draftTTL := cfg.DraftTTL
	if draftTTL <= 0 {
		draftTTL = DefaultDraftTTL
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	logger := cfg.Logger
	if logger == nil && cfg.Telemetry != nil {
		logger = cfg.Telemetry.Logger
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	tracer := cfg.Tracer
	if tracer == nil && cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil {
		tracer = cfg.Telemetry.TracerProvider.Tracer("github.com/hugo-ai/hugo/internal/teach/session")
	}
	if tracer == nil {
		tracer = otel.Tracer("github.com/hugo-ai/hugo/internal/teach/session")
	}

	redactor := cfg.Redactor
	if redactor == nil {
		redactor = newRedactorWithSecrets(cfg.KnownSecrets)
	}

	return &Manager{
		repo:            repo,
		tx:              cfg.Tx,
		events:          cfg.Events,
		cards:           cfg.Cards,
		recorderFactory: cfg.RecorderFactory,
		compiler:        cfg.Compiler,
		skills:          cfg.Skills,
		tester:          cfg.Tester,
		recordingTTL:    recordingTTL,
		draftTTL:        draftTTL,
		redactor:        redactor,
		knownSecrets:    slices.Clone(cfg.KnownSecrets),
		clock:           clk,
		logger:          logger,
		tracer:          tracer,
		sessions:        make(map[string]*sessionState),
		activeBot:       make(map[botKey]string),
		idem:            make(map[mgrIdemKey]mgrIdemEntry),
	}, nil
}

// Start creates a new teach session in `recording` state for req.BotID.
// Returns ErrTeachInProgress (HTTP 409 `teach_in_progress`) if another session
// is already recording for the same tenant and bot.
func (m *Manager) Start(ctx context.Context, req StartRequest) (*SessionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "teach.session.start")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "context_error")
		return nil, err
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return nil, err
	}

	if isUntrustedOrigin(req.Origin) {
		m.logEvent(ctx, acct, strings.TrimSpace(req.BotID), "", "untrusted_blocked")
		return nil, ErrUntrustedActor
	}

	botID := strings.TrimSpace(req.BotID)
	if botID == "" {
		return nil, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}

	goal := scrubString(strings.TrimSpace(req.Goal), m.redactor, m.knownSecrets)
	startIdemKey := strings.TrimSpace(req.IdempotencyKey)
	startHash := hashPayload(struct {
		BotID          string `json:"bot_id"`
		ComputerID     string `json:"computer_id"`
		ConversationID string `json:"conversation_id"`
		Goal           string `json:"goal"`
		SessionID      string `json:"session_id"`
	}{
		BotID:          botID,
		ComputerID:     strings.TrimSpace(req.ComputerID),
		ConversationID: strings.TrimSpace(req.ConversationID),
		Goal:           goal,
		SessionID:      strings.TrimSpace(req.SessionID),
	})
	if startIdemKey != "" {
		if entry, ok, mismatch := m.lookupIdem(acct, "start", startIdemKey, startHash); mismatch {
			return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
		} else if ok && entry.sessionRes != nil {
			return cloneSessionResult(entry.sessionRes), nil
		}
	}

	now := m.clock.Now().UTC()
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		sessionID = newULID(now)
	} else if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}

	persistedGoal := goal
	if persistedGoal == "" {
		persistedGoal = DefaultGoal
	}

	rec := mcpskills.TeachRecording{
		ID:        sessionID,
		AccountID: acct,
		BotID:     botID,
		Goal:      persistedGoal,
		Status:    StatusRecording,
		StartedAt: now,
	}
	expiresAt := now.Add(m.recordingTTL)

	key := botKey{accountID: acct, botID: botID}
	var expiredHandle RecordingHandle
	var expiredRec *mcpskills.TeachRecording

	m.mu.Lock()
	if existingID, ok := m.activeBot[key]; ok {
		if existing, exists := m.sessions[existingID]; exists {
			if m.isExpiredLocked(existing, now) {
				expiredHandle = m.markExpiredLocked(existing, now)
				cp := existing.recording
				expiredRec = &cp
				delete(m.activeBot, key)
			} else if existing.recording.Status == StatusRecording {
				m.mu.Unlock()
				span.SetStatus(codes.Error, CodeTeachInProgress)
				m.logEvent(ctx, acct, botID, sessionID, CodeTeachInProgress)
				return nil, ErrTeachInProgress
			}
		} else {
			delete(m.activeBot, key)
		}
	}
	if _, dup := m.sessions[sessionID]; dup {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: session_id already exists", ports.ErrConflict)
	}
	st := &sessionState{
		recording:      rec,
		conversationID: strings.TrimSpace(req.ConversationID),
		computerID:     strings.TrimSpace(req.ComputerID),
		expiresAt:      expiresAt,
	}
	m.sessions[sessionID] = st
	m.activeBot[key] = sessionID
	m.mu.Unlock()

	if expiredHandle != nil {
		_, _ = expiredHandle.Stop(ctx)
	}
	if expiredRec != nil {
		_ = m.repo.Put(ctx, *expiredRec)
		m.logEvent(ctx, acct, expiredRec.BotID, expiredRec.ID, "expired")
	}

	rollbackReservation := func() {
		m.mu.Lock()
		if cur, ok := m.sessions[sessionID]; ok && cur == st {
			delete(m.sessions, sessionID)
		}
		if curID, ok := m.activeBot[key]; ok && curID == sessionID {
			delete(m.activeBot, key)
		}
		m.mu.Unlock()
	}

	var handle RecordingHandle
	if m.recorderFactory != nil {
		h, startErr := m.recorderFactory.StartRecording(ctx, StartRecordingInput{
			SessionID:      sessionID,
			AccountID:      acct,
			BotID:          botID,
			ComputerID:     st.computerID,
			ConversationID: st.conversationID,
			Goal:           persistedGoal,
			Actor:          strings.TrimSpace(req.Actor),
		})
		if startErr != nil {
			rollbackReservation()
			span.RecordError(startErr)
			span.SetStatus(codes.Error, "recorder_start_failed")
			m.logEvent(ctx, acct, botID, sessionID, "recorder_start_failed")
			return nil, startErr
		}
		handle = h
	}

	persistErr := m.persistWithEvent(ctx, rec, botID, st.conversationID, sessionID, gen.TeachStartedEvent{
		SessionID:  sessionID,
		ComputerID: st.computerID,
		Goal:       persistedGoal,
	})
	if persistErr != nil {
		if handle != nil {
			_, _ = handle.Stop(ctx)
			if cleaner, ok := handle.(interface{ Cleanup() error }); ok {
				_ = cleaner.Cleanup()
			}
		}
		rollbackReservation()
		span.RecordError(persistErr)
		span.SetStatus(codes.Error, "persist_failed")
		m.logEvent(ctx, acct, botID, sessionID, "persist_failed")
		return nil, persistErr
	}

	m.mu.Lock()
	st.handle = handle
	m.mu.Unlock()

	res := &SessionResult{
		Recording: rec,
		Session:   ToGenTeachSession(rec),
		ExpiresAt: expiresAt,
	}
	if startIdemKey != "" {
		m.storeIdem(acct, "start", startIdemKey, mgrIdemEntry{
			payloadHash: startHash,
			sessionRes:  cloneSessionResult(res),
		})
	}

	span.SetAttributes(attribute.String("teach.status", StatusRecording))
	m.logEvent(ctx, acct, botID, sessionID, "started")
	return res, nil
}

// Stop stops an active recording (`recording` -> `compiling` -> `drafted`),
// compiles the recorded events into a draft skill, builds and emits the
// DraftCardEvent, and returns the resulting DraftResult.
func (m *Manager) Stop(ctx context.Context, req StopRequest) (*DraftResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "teach.session.stop")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "context_error")
		return nil, err
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return nil, err
	}

	if isUntrustedOrigin(req.Origin) {
		m.logEvent(ctx, acct, "", strings.TrimSpace(req.SessionID), "untrusted_blocked")
		return nil, ErrUntrustedActor
	}

	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}

	stopIdemKey := strings.TrimSpace(req.IdempotencyKey)
	stopHash := hashPayload(struct {
		SessionID  string           `json:"session_id"`
		Reason     string           `json:"reason"`
		StartURL   string           `json:"start_url"`
		EventsRef  string           `json:"events_ref"`
		EventsPath string           `json:"events_path"`
		Events     []recorder.Event `json:"events,omitempty"`
	}{
		SessionID:  sessionID,
		Reason:     strings.TrimSpace(req.Reason),
		StartURL:   strings.TrimSpace(req.StartURL),
		EventsRef:  strings.TrimSpace(req.EventsRef),
		EventsPath: strings.TrimSpace(req.EventsPath),
		Events:     req.Events,
	})
	if stopIdemKey != "" {
		if entry, ok, mismatch := m.lookupIdem(acct, "stop", stopIdemKey, stopHash); mismatch {
			return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
		} else if ok && entry.draftRes != nil {
			return cloneDraftResult(entry.draftRes), nil
		}
	}

	now := m.clock.Now().UTC()

	m.mu.Lock()
	st, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		rec, repoErr := m.repo.Get(ctx, sessionID)
		if repoErr != nil {
			return nil, repoErr
		}
		if rec.AccountID != acct {
			return nil, ports.ErrNotFound
		}
		if rec.Status == StatusExpired {
			return nil, ErrSessionExpired
		}
		return nil, ErrInvalidState
	}
	if st.recording.AccountID != acct {
		m.mu.Unlock()
		return nil, ports.ErrNotFound
	}
	if m.isExpiredLocked(st, now) {
		expiredHandle := m.markExpiredLocked(st, now)
		expiredRec := st.recording
		key := botKey{accountID: acct, botID: expiredRec.BotID}
		if m.activeBot[key] == sessionID {
			delete(m.activeBot, key)
		}
		m.mu.Unlock()
		if expiredHandle != nil {
			_, _ = expiredHandle.Stop(ctx)
		}
		_ = m.repo.Put(ctx, expiredRec)
		m.logEvent(ctx, acct, expiredRec.BotID, sessionID, CodeTeachSessionExpired)
		return nil, ErrSessionExpired
	}
	if st.recording.Status != StatusRecording || st.stopping {
		status := st.recording.Status
		m.mu.Unlock()
		if status == StatusExpired {
			return nil, ErrSessionExpired
		}
		return nil, ErrInvalidState
	}

	st.stopping = true
	st.recording.Status = StatusCompiling
	stoppedAt := now
	st.recording.StoppedAt = &stoppedAt
	handle := st.handle
	st.handle = nil
	compilingRec := st.recording
	convID := st.conversationID
	m.mu.Unlock()

	releaseBotSlot := func() {
		m.mu.Lock()
		key := botKey{accountID: acct, botID: compilingRec.BotID}
		if m.activeBot[key] == sessionID {
			delete(m.activeBot, key)
		}
		m.mu.Unlock()
	}

	var recRes recorder.RecordingResult
	if handle != nil {
		var stopErr error
		recRes, stopErr = handle.Stop(ctx)
		releaseBotSlot()
		if stopErr != nil {
			m.failToExpired(ctx, st, acct, sessionID, "recorder_stop_failed")
			span.RecordError(stopErr)
			span.SetStatus(codes.Error, "recorder_stop_failed")
			return nil, stopErr
		}
	} else {
		releaseBotSlot()
		recRes = recorder.RecordingResult{
			SessionID:  sessionID,
			AccountID:  acct,
			BotID:      compilingRec.BotID,
			Goal:       compilingRec.Goal,
			Status:     StatusCompiling,
			StopReason: recorder.StopReasonManual,
			StartedAt:  compilingRec.StartedAt,
			StoppedAt:  stoppedAt,
			Events:     req.Events,
			EventsPath: strings.TrimSpace(req.EventsPath),
			EventsRef:  strings.TrimSpace(req.EventsRef),
			EventCount: len(req.Events),
		}
	}

	eventsRef := firstNonEmpty(strings.TrimSpace(recRes.EventsRef), strings.TrimSpace(req.EventsRef))
	if eventsRef != "" {
		compilingRec.EventsRef = &eventsRef
	}

	stopReason := firstNonEmpty(strings.TrimSpace(req.Reason), string(recRes.StopReason), string(recorder.StopReasonManual))
	eventCount := int32(recRes.EventCount)
	if eventCount == 0 && len(req.Events) > 0 {
		eventCount = int32(len(req.Events))
	}

	if err := m.persistWithEvent(ctx, compilingRec, compilingRec.BotID, convID, sessionID, gen.TeachStoppedEvent{
		SessionID:  sessionID,
		EventCount: &eventCount,
		Reason:     stopReason,
		Status:     StatusCompiling,
	}); err != nil {
		m.failToExpired(ctx, st, acct, sessionID, "stop_persist_failed")
		span.RecordError(err)
		span.SetStatus(codes.Error, "stop_persist_failed")
		return nil, err
	}

	// Compile the stopped recording into a skill draft.
	var compiled *compile.CompileResult
	var rawSkillMD, rawReplayYAML string
	if recRes.Draft != nil && strings.TrimSpace(recRes.Draft.SkillMD) != "" {
		rawSkillMD = recRes.Draft.SkillMD
		rawReplayYAML = recRes.Draft.ReplayYAML
	}
	if m.compiler != nil && rawSkillMD == "" {
		events := recRes.Events
		if len(events) == 0 {
			events = req.Events
		}
		compileReq := compile.CompileRequest{
			SessionID:      sessionID,
			AccountID:      acct,
			BotID:          compilingRec.BotID,
			RunID:          sessionID,
			Goal:           compilingRec.Goal,
			StartURL:       strings.TrimSpace(req.StartURL),
			Events:         events,
			EventsPath:     firstNonEmpty(strings.TrimSpace(recRes.EventsPath), strings.TrimSpace(req.EventsPath)),
			EventsRef:      eventsRef,
			WorkDir:        strings.TrimSpace(req.WorkDir),
			IdempotencyKey: firstNonEmpty(strings.TrimSpace(req.IdempotencyKey), "teach-session-compile:"+sessionID),
		}
		var compileErr error
		compiled, compileErr = m.compiler.Compile(ctx, compileReq)
		if compileErr != nil {
			m.failToExpired(ctx, st, acct, sessionID, "compile_failed")
			span.RecordError(compileErr)
			span.SetStatus(codes.Error, "compile_failed")
			return nil, compileErr
		}
	}

	draftedAt := m.clock.Now().UTC()
	draftExpiresAt := draftedAt.Add(m.draftTTL)

	card, cardErr := BuildDraftCard(BuildCardInput{
		SessionID:      sessionID,
		BotID:          compilingRec.BotID,
		ConversationID: convID,
		Goal:           compilingRec.Goal,
		Status:         StatusDrafted,
		Compiled:       compiled,
		SkillMD:        rawSkillMD,
		ReplayYAML:     rawReplayYAML,
		CreatedAt:      draftedAt,
		ExpiresAt:      draftExpiresAt,
		Redactor:       m.redactor,
		KnownSecrets:   m.knownSecrets,
	})
	if cardErr != nil {
		m.failToExpired(ctx, st, acct, sessionID, "draft_card_failed")
		span.RecordError(cardErr)
		span.SetStatus(codes.Error, "draft_card_failed")
		return nil, cardErr
	}

	draftedRec := compilingRec
	draftedRec.Status = StatusDrafted

	cardEv := DraftCardEvent{
		Type:           CardEventType,
		AccountID:      acct,
		BotID:          draftedRec.BotID,
		ConversationID: convID,
		SessionID:      sessionID,
		At:             draftedAt,
		Card:           CloneDraftCard(card),
	}

	if err := m.persistWithEvent(ctx, draftedRec, draftedRec.BotID, convID, sessionID, cardEv.ToTeachDraftedEvent()); err != nil {
		m.failToExpired(ctx, st, acct, sessionID, "draft_persist_failed")
		span.RecordError(err)
		span.SetStatus(codes.Error, "draft_persist_failed")
		return nil, err
	}

	m.mu.Lock()
	st.recording = draftedRec
	cardCopy := CloneDraftCard(card)
	st.card = &cardCopy
	st.expiresAt = draftExpiresAt
	st.stopping = false
	m.mu.Unlock()

	if m.cards != nil {
		if emitErr := m.cards.EmitDraftCard(ctx, cardEv); emitErr != nil {
			m.logEvent(ctx, acct, draftedRec.BotID, sessionID, "card_emit_failed")
		}
	}

	res := &DraftResult{
		Recording: draftedRec,
		Session:   ToGenTeachSession(draftedRec),
		Card:      CloneDraftCard(card),
	}
	if stopIdemKey != "" {
		m.storeIdem(acct, "stop", stopIdemKey, mgrIdemEntry{
			payloadHash: stopHash,
			draftRes:    cloneDraftResult(res),
		})
	}

	span.SetAttributes(attribute.String("teach.status", StatusDrafted))
	m.logEvent(ctx, acct, draftedRec.BotID, sessionID, "drafted")
	return res, nil
}

// GetSession returns the current TeachRecording metadata for sessionID,
// applying lazy expiry if the session's TTL has elapsed.
func (m *Manager) GetSession(ctx context.Context, sessionID string) (*SessionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}

	now := m.clock.Now().UTC()
	var expiredHandle RecordingHandle
	var needPersistExpired bool
	var rec mcpskills.TeachRecording
	var expiresAt time.Time

	m.mu.Lock()
	st, ok := m.sessions[sessionID]
	if ok {
		if st.recording.AccountID != acct {
			m.mu.Unlock()
			return nil, ports.ErrNotFound
		}
		if m.isExpiredLocked(st, now) {
			expiredHandle = m.markExpiredLocked(st, now)
			key := botKey{accountID: acct, botID: st.recording.BotID}
			if m.activeBot[key] == sessionID {
				delete(m.activeBot, key)
			}
			needPersistExpired = true
		}
		rec = st.recording
		expiresAt = st.expiresAt
		m.mu.Unlock()
	} else {
		m.mu.Unlock()
		repoRec, repoErr := m.repo.Get(ctx, sessionID)
		if repoErr != nil {
			return nil, repoErr
		}
		if repoRec.AccountID != acct {
			return nil, ports.ErrNotFound
		}
		rec = repoRec
	}

	if expiredHandle != nil {
		_, _ = expiredHandle.Stop(ctx)
	}
	if needPersistExpired {
		_ = m.repo.Put(ctx, rec)
	}

	return &SessionResult{
		Recording: rec,
		Session:   ToGenTeachSession(rec),
		ExpiresAt: expiresAt,
	}, nil
}

// GetDraft fetches the compiled draft-skill card for a drafted or saved session.
func (m *Manager) GetDraft(ctx context.Context, sessionID string) (*DraftResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "teach.session.draft")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "context_error")
		return nil, err
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return nil, err
	}

	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}

	now := m.clock.Now().UTC()

	m.mu.Lock()
	st, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		rec, repoErr := m.repo.Get(ctx, sessionID)
		if repoErr != nil {
			return nil, repoErr
		}
		if rec.AccountID != acct {
			return nil, ports.ErrNotFound
		}
		switch rec.Status {
		case StatusExpired:
			return nil, ErrSessionExpired
		case StatusRecording, StatusCompiling:
			return nil, ErrDraftNotReady
		default:
			return &DraftResult{
				Recording: rec,
				Session:   ToGenTeachSession(rec),
			}, nil
		}
	}
	if st.recording.AccountID != acct {
		m.mu.Unlock()
		return nil, ports.ErrNotFound
	}
	if m.isExpiredLocked(st, now) {
		expiredHandle := m.markExpiredLocked(st, now)
		expiredRec := st.recording
		key := botKey{accountID: acct, botID: expiredRec.BotID}
		if m.activeBot[key] == sessionID {
			delete(m.activeBot, key)
		}
		m.mu.Unlock()
		if expiredHandle != nil {
			_, _ = expiredHandle.Stop(ctx)
		}
		_ = m.repo.Put(ctx, expiredRec)
		m.logEvent(ctx, acct, expiredRec.BotID, sessionID, CodeTeachSessionExpired)
		return nil, ErrSessionExpired
	}

	rec := st.recording
	var card DraftCard
	if st.card != nil {
		card = CloneDraftCard(*st.card)
	}
	m.mu.Unlock()

	switch rec.Status {
	case StatusExpired:
		return nil, ErrSessionExpired
	case StatusRecording, StatusCompiling:
		return nil, ErrDraftNotReady
	}

	span.SetAttributes(attribute.String("teach.status", rec.Status))
	m.logEvent(ctx, acct, rec.BotID, sessionID, "draft_fetched")
	return &DraftResult{
		Recording: rec,
		Session:   ToGenTeachSession(rec),
		Card:      card,
	}, nil
}

// Save applies any user edits to the draft card, persists the skill via
// SkillSaver (`SKL-STORE`), and transitions the session from `drafted` to `saved`.
func (m *Manager) Save(ctx context.Context, req SaveRequest) (*SaveResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "teach.session.save")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "context_error")
		return nil, err
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return nil, err
	}

	if isUntrustedOrigin(req.Origin) {
		m.logEvent(ctx, acct, "", strings.TrimSpace(req.SessionID), "untrusted_blocked")
		return nil, ErrUntrustedActor
	}

	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}
	if m.skills == nil {
		return nil, fmt.Errorf("%w: skill store is not configured", ports.ErrInvalidInput)
	}

	saveIdemKey := strings.TrimSpace(req.IdempotencyKey)
	saveHash := hashPayload(struct {
		SessionID string       `json:"session_id"`
		Edits     DraftEdits   `json:"edits"`
		Scope     loader.Scope `json:"scope"`
		Enabled   *bool        `json:"enabled"`
	}{
		SessionID: sessionID,
		Edits:     req.Edits,
		Scope:     req.Scope,
		Enabled:   req.Enabled,
	})
	if saveIdemKey != "" {
		if entry, ok, mismatch := m.lookupIdem(acct, "save", saveIdemKey, saveHash); mismatch {
			return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
		} else if ok && entry.saveRes != nil {
			return cloneSaveResult(entry.saveRes), nil
		}
	}

	now := m.clock.Now().UTC()

	m.mu.Lock()
	st, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		rec, repoErr := m.repo.Get(ctx, sessionID)
		if repoErr != nil {
			return nil, repoErr
		}
		if rec.AccountID != acct {
			return nil, ports.ErrNotFound
		}
		switch rec.Status {
		case StatusExpired:
			return nil, ErrSessionExpired
		case StatusSaved:
			return nil, ErrAlreadySaved
		default:
			return nil, ErrDraftNotReady
		}
	}
	if st.recording.AccountID != acct {
		m.mu.Unlock()
		return nil, ports.ErrNotFound
	}
	if m.isExpiredLocked(st, now) {
		expiredHandle := m.markExpiredLocked(st, now)
		expiredRec := st.recording
		key := botKey{accountID: acct, botID: expiredRec.BotID}
		if m.activeBot[key] == sessionID {
			delete(m.activeBot, key)
		}
		m.mu.Unlock()
		if expiredHandle != nil {
			_, _ = expiredHandle.Stop(ctx)
		}
		_ = m.repo.Put(ctx, expiredRec)
		m.logEvent(ctx, acct, expiredRec.BotID, sessionID, CodeTeachSessionExpired)
		return nil, ErrSessionExpired
	}
	switch st.recording.Status {
	case StatusExpired:
		m.mu.Unlock()
		return nil, ErrSessionExpired
	case StatusSaved:
		if saveIdemKey != "" && st.saveIdemKey == saveIdemKey {
			if st.savePayloadHash != saveHash {
				m.mu.Unlock()
				return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
			}
			if st.savedResult != nil {
				replay := cloneSaveResult(st.savedResult)
				m.mu.Unlock()
				return replay, nil
			}
		}
		m.mu.Unlock()
		return nil, ErrAlreadySaved
	case StatusRecording, StatusCompiling:
		m.mu.Unlock()
		return nil, ErrDraftNotReady
	}
	if st.saving || st.card == nil {
		m.mu.Unlock()
		return nil, ErrInvalidState
	}
	st.saving = true
	baseCard := CloneDraftCard(*st.card)
	rec := st.recording
	convID := st.conversationID
	m.mu.Unlock()

	clearSaving := func() {
		m.mu.Lock()
		st.saving = false
		m.mu.Unlock()
	}

	editedCard := baseCard
	if req.Edits.HasAnyEdits() {
		var editErr error
		editedCard, editErr = ApplyEdits(baseCard, req.Edits, m.redactor, m.knownSecrets)
		if editErr != nil {
			clearSaving()
			span.RecordError(editErr)
			span.SetStatus(codes.Error, "edit_invalid")
			m.logEvent(ctx, acct, rec.BotID, sessionID, "edit_invalid")
			return nil, editErr
		}
	}

	files := []loader.InputFile{
		{Path: "SKILL.md", Content: []byte(editedCard.SkillMD)},
	}
	if strings.TrimSpace(editedCard.ReplayYAML) != "" {
		files = append(files, loader.InputFile{Path: "replay.yaml", Content: []byte(editedCard.ReplayYAML)})
	}

	scope := req.Scope
	if scope == "" {
		scope = loader.ScopeBot
	}
	var botIDPtr *string
	if scope == loader.ScopeBot {
		b := rec.BotID
		botIDPtr = &b
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	storeIdemKey := firstNonEmpty(saveIdemKey, "teach-session-save:"+sessionID)
	deterministicSkillID := deterministicULID("teach-skill", acct, sessionID, storeIdemKey)

	savedSkill, saveErr := m.skills.Create(ctx, skillsstore.CreateRequest{
		ID:             deterministicSkillID,
		BotID:          botIDPtr,
		Source:         loader.SourceTaught,
		Scope:          scope,
		Enabled:        &enabled,
		Files:          files,
		Author:         firstNonEmpty(strings.TrimSpace(req.Actor), "owner"),
		RunID:          sessionID,
		ConversationID: convID,
		ExpectedDigest: editedCard.Digest,
		IdempotencyKey: storeIdemKey,
	})
	if saveErr != nil {
		clearSaving()
		span.RecordError(saveErr)
		span.SetStatus(codes.Error, "skill_save_failed")
		m.logEvent(ctx, acct, rec.BotID, sessionID, "skill_save_failed")
		return nil, saveErr
	}

	skillID := savedSkill.Skill.ID
	savedRec := rec
	savedRec.Status = StatusSaved
	savedRec.SkillID = &skillID

	editedCard.Status = StatusSaved
	editedCard.SkillID = skillID
	editedCard.Digest = savedSkill.Skill.Digest
	editedCard.Actions = cardActionsForStatus(StatusSaved)

	if err := m.repo.Put(ctx, savedRec); err != nil {
		clearSaving()
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_saved_failed")
		m.logEvent(ctx, acct, rec.BotID, sessionID, "persist_saved_failed")
		return nil, err
	}

	res := &SaveResult{
		Recording: savedRec,
		Session:   ToGenTeachSession(savedRec),
		Skill:     savedSkill,
		Card:      CloneDraftCard(editedCard),
	}

	m.mu.Lock()
	st.recording = savedRec
	cardCopy := CloneDraftCard(editedCard)
	st.card = &cardCopy
	st.savedSkill = savedSkill
	st.saving = false
	if saveIdemKey != "" {
		st.saveIdemKey = saveIdemKey
		st.savePayloadHash = saveHash
		st.savedResult = cloneSaveResult(res)
	}
	m.mu.Unlock()

	if saveIdemKey != "" {
		m.storeIdem(acct, "save", saveIdemKey, mgrIdemEntry{
			payloadHash: saveHash,
			saveRes:     cloneSaveResult(res),
		})
	}

	span.SetAttributes(attribute.String("teach.status", StatusSaved))
	m.logEvent(ctx, acct, savedRec.BotID, sessionID, "saved")
	return res, nil
}

// Test starts a test run of the session's drafted or saved skill in forced ask
// mode via SkillTester (`TCH-REPLAY` `Toolset.TestSkill`).
func (m *Manager) Test(ctx context.Context, req TestRequest) (*TestResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "teach.session.test")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "context_error")
		return nil, err
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return nil, err
	}

	if isUntrustedOrigin(req.Origin) {
		m.logEvent(ctx, acct, "", strings.TrimSpace(req.SessionID), "untrusted_blocked")
		return nil, ErrUntrustedActor
	}

	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}
	if m.tester == nil {
		return nil, fmt.Errorf("%w: skill tester is not configured", ports.ErrInvalidInput)
	}

	now := m.clock.Now().UTC()

	m.mu.Lock()
	st, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return nil, ports.ErrNotFound
	}
	if st.recording.AccountID != acct {
		m.mu.Unlock()
		return nil, ports.ErrNotFound
	}
	if m.isExpiredLocked(st, now) {
		expiredHandle := m.markExpiredLocked(st, now)
		expiredRec := st.recording
		key := botKey{accountID: acct, botID: expiredRec.BotID}
		if m.activeBot[key] == sessionID {
			delete(m.activeBot, key)
		}
		m.mu.Unlock()
		if expiredHandle != nil {
			_, _ = expiredHandle.Stop(ctx)
		}
		_ = m.repo.Put(ctx, expiredRec)
		m.logEvent(ctx, acct, expiredRec.BotID, sessionID, CodeTeachSessionExpired)
		return nil, ErrSessionExpired
	}

	switch st.recording.Status {
	case StatusExpired:
		m.mu.Unlock()
		return nil, ErrSessionExpired
	case StatusRecording, StatusCompiling:
		m.mu.Unlock()
		return nil, ErrDraftNotReady
	}

	rec := st.recording
	convID := firstNonEmpty(strings.TrimSpace(req.ConversationID), st.conversationID)
	var card DraftCard
	if st.card != nil {
		card = CloneDraftCard(*st.card)
	}
	var savedLoaded *loader.Skill
	if st.savedSkill != nil && st.savedSkill.Loaded != nil {
		savedLoaded = st.savedSkill.Loaded
	}
	m.mu.Unlock()

	sk := savedLoaded
	if sk == nil {
		if strings.TrimSpace(card.SkillMD) == "" {
			return nil, ErrDraftNotReady
		}
		var parseErr error
		sk, parseErr = validateSkillBundle(card.SkillMD, card.ReplayYAML)
		if parseErr != nil {
			return nil, parseErr
		}
	}

	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = newULID(now)
	}

	target := req.Target
	target.AccountID = acct
	if strings.TrimSpace(target.BotID) == "" {
		target.BotID = rec.BotID
	}
	if strings.TrimSpace(target.ConversationID) == "" {
		target.ConversationID = convID
	}
	if strings.TrimSpace(target.RunID) == "" {
		target.RunID = runID
	}
	// Always force ask mode for teach skill test runs (DESIGN §10.2, AC-1).
	target.Mode = ports.PolicyModeAsk

	testCtx := replay.WithForceAsk(ports.WithAccount(ctx, acct))
	runRes, testErr := m.tester.TestSkill(testCtx, replay.TestSkillRequest{
		AccountID:      acct,
		BotID:          rec.BotID,
		ConversationID: convID,
		RunID:          runID,
		Origin:         firstNonEmpty(strings.TrimSpace(req.Origin), "user"),
		SkillName:      sk.Name,
		Skill:          sk,
		Mode:           req.Mode,
		Params:         req.Params,
		SecretParams:   req.SecretParams,
		KnownSecrets:   append(slices.Clone(m.knownSecrets), req.KnownSecrets...),
		Target:         target,
		SkipNavigate:   req.SkipNavigate,
		IdempotencyKey: req.IdempotencyKey,
	})
	if testErr != nil {
		span.RecordError(testErr)
		span.SetStatus(codes.Error, "test_failed")
		m.logEvent(ctx, acct, rec.BotID, runID, "test_failed")
		return nil, testErr
	}

	skillID := ""
	if rec.SkillID != nil {
		skillID = *rec.SkillID
	}

	span.SetAttributes(attribute.String("teach.test_mode", string(ports.PolicyModeAsk)))
	m.logEvent(ctx, acct, rec.BotID, runID, "tested")
	return &TestResult{
		RunID:     runID,
		SessionID: sessionID,
		BotID:     rec.BotID,
		SkillID:   skillID,
		SkillName: sk.Name,
		Mode:      ports.PolicyModeAsk,
		ForceAsk:  true,
		Replay:    runRes,
	}, nil
}

// Expire transitions a non-saved session to `expired`, stops any active
// recording handle, releases the per-bot active lock, and persists the update.
func (m *Manager) Expire(ctx context.Context, sessionID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "teach.session.expire")
	defer span.End()

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}

	now := m.clock.Now().UTC()

	m.mu.Lock()
	st, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return ports.ErrNotFound
	}
	if st.recording.AccountID != acct {
		m.mu.Unlock()
		return ports.ErrNotFound
	}
	if st.recording.Status == StatusSaved {
		m.mu.Unlock()
		return ErrAlreadySaved
	}
	handle := m.markExpiredLocked(st, now)
	expiredRec := st.recording
	key := botKey{accountID: acct, botID: expiredRec.BotID}
	if m.activeBot[key] == sessionID {
		delete(m.activeBot, key)
	}
	m.mu.Unlock()

	if handle != nil {
		_, _ = handle.Stop(ctx)
	}
	if err := m.repo.Put(ctx, expiredRec); err != nil {
		return err
	}
	m.logEvent(ctx, acct, expiredRec.BotID, sessionID, "expired")
	return nil
}

// SweepExpired scans tracked sessions for the caller's tenant (or all tenants
// when no account is set in ctx) and expires every recording or draft whose
// TTL has elapsed. Returns the count of newly expired sessions.
func (m *Manager) SweepExpired(ctx context.Context) int {
	if ctx == nil {
		ctx = context.Background()
	}
	filterAcct, hasAcct := ports.AccountFromContext(ctx)
	now := m.clock.Now().UTC()

	type expiredItem struct {
		rec    mcpskills.TeachRecording
		handle RecordingHandle
	}
	var expired []expiredItem

	m.mu.Lock()
	for id, st := range m.sessions {
		if hasAcct && st.recording.AccountID != filterAcct {
			continue
		}
		if !m.isExpiredLocked(st, now) {
			continue
		}
		h := m.markExpiredLocked(st, now)
		key := botKey{accountID: st.recording.AccountID, botID: st.recording.BotID}
		if m.activeBot[key] == id {
			delete(m.activeBot, key)
		}
		expired = append(expired, expiredItem{rec: st.recording, handle: h})
	}
	m.mu.Unlock()

	for _, item := range expired {
		itemCtx := ports.WithAccount(ctx, item.rec.AccountID)
		if item.handle != nil {
			_, _ = item.handle.Stop(itemCtx)
		}
		_ = m.repo.Put(itemCtx, item.rec)
		m.logEvent(itemCtx, item.rec.AccountID, item.rec.BotID, item.rec.ID, "expired")
	}
	return len(expired)
}

func (m *Manager) isExpiredLocked(st *sessionState, now time.Time) bool {
	if st == nil {
		return false
	}
	if st.recording.Status == StatusSaved || st.recording.Status == StatusExpired {
		return false
	}
	if st.expiresAt.IsZero() {
		return false
	}
	return !now.Before(st.expiresAt)
}

func (m *Manager) markExpiredLocked(st *sessionState, now time.Time) RecordingHandle {
	st.recording.Status = StatusExpired
	if st.recording.StoppedAt == nil {
		t := now
		st.recording.StoppedAt = &t
	}
	if st.card != nil {
		st.card.Status = StatusExpired
		st.card.Actions = cardActionsForStatus(StatusExpired)
	}
	h := st.handle
	st.handle = nil
	st.stopping = false
	st.saving = false
	return h
}

func (m *Manager) failToExpired(ctx context.Context, st *sessionState, acct, sessionID, outcome string) {
	now := m.clock.Now().UTC()
	m.mu.Lock()
	_ = m.markExpiredLocked(st, now)
	expiredRec := st.recording
	key := botKey{accountID: acct, botID: expiredRec.BotID}
	if m.activeBot[key] == sessionID {
		delete(m.activeBot, key)
	}
	m.mu.Unlock()

	_ = m.repo.Put(ctx, expiredRec)
	m.logEvent(ctx, acct, expiredRec.BotID, sessionID, outcome)
}

// persistWithEvent persists rec via m.repo and appends ev via m.events without
// deadlocking single-connection SQLite pools (SetMaxOpenConns(1), G-035). Each
// store uses its own unexported transaction context key (botapp.SQLiteStore,
// mcpskills.Store, eventlog.Log), so wrapping a store call in a foreign
// transaction manager's InTx on the same single-connection SQLite pool would
// block waiting for a second connection. We only wrap calls in m.tx.InTx when
// the target store participates in m.tx.
func (m *Manager) persistWithEvent(ctx context.Context, rec mcpskills.TeachRecording, botID, convID, runID string, ev gen.HugoEvent) error {
	if m.tx != nil && m.sharesRepoTx() && m.sharesEventTx() {
		return m.tx.InTx(ctx, func(txCtx context.Context) error {
			if err := m.repo.Put(txCtx, rec); err != nil {
				return err
			}
			return m.appendEvent(txCtx, rec.AccountID, botID, convID, runID, ev)
		})
	}
	if m.tx != nil && m.sharesRepoTx() {
		if err := m.tx.InTx(ctx, func(txCtx context.Context) error {
			return m.repo.Put(txCtx, rec)
		}); err != nil {
			return err
		}
	} else {
		if err := m.repo.Put(ctx, rec); err != nil {
			return err
		}
	}
	if m.tx != nil && m.sharesEventTx() {
		return m.tx.InTx(ctx, func(txCtx context.Context) error {
			return m.appendEvent(txCtx, rec.AccountID, botID, convID, runID, ev)
		})
	}
	return m.appendEvent(ctx, rec.AccountID, botID, convID, runID, ev)
}

func (m *Manager) sharesEventTx() bool {
	if m.tx == nil || m.events == nil {
		return false
	}
	if _, isEventLog := m.events.(*eventlog.Log); isEventLog {
		return any(m.tx) == any(m.events)
	}
	if _, isSQLiteStore := m.tx.(*botapp.SQLiteStore); isSQLiteStore {
		return false
	}
	if _, isMCPStore := m.tx.(*mcpskills.Store); isMCPStore {
		return false
	}
	return true
}

func (m *Manager) sharesRepoTx() bool {
	if m.tx == nil {
		return false
	}
	if _, isSQLiteStore := m.tx.(*botapp.SQLiteStore); isSQLiteStore {
		return false
	}
	if _, isEventLog := m.tx.(*eventlog.Log); isEventLog {
		return false
	}
	return true
}

func (m *Manager) lookupIdem(acct, op, key, payloadHash string) (mgrIdemEntry, bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.idem[mgrIdemKey{accountID: acct, op: op, key: key}]
	if !ok {
		return mgrIdemEntry{}, false, false
	}
	if entry.payloadHash != payloadHash {
		return mgrIdemEntry{}, true, true
	}
	return entry, true, false
}

func (m *Manager) storeIdem(acct, op, key string, entry mgrIdemEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.idem) >= maxMgrIdemEntries {
		clear(m.idem)
	}
	m.idem[mgrIdemKey{accountID: acct, op: op, key: key}] = entry
}

func hashPayload(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func cloneSessionResult(r *SessionResult) *SessionResult {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Session = ToGenTeachSession(cp.Recording)
	return &cp
}

func cloneDraftResult(r *DraftResult) *DraftResult {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Session = ToGenTeachSession(cp.Recording)
	cp.Card = CloneDraftCard(r.Card)
	return &cp
}

func cloneSaveResult(r *SaveResult) *SaveResult {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Session = ToGenTeachSession(cp.Recording)
	cp.Card = CloneDraftCard(r.Card)
	return &cp
}

const crockfordBase32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// deterministicULID derives a valid 26-char Crockford Base32 ULID string
// (matching ^[0-9A-HJKMNP-TV-Z]{26}$) deterministically from parts.
func deterministicULID(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	sum := h.Sum(nil)
	// Encode 16 bytes (128 bits) as 26 Crockford Base32 characters; mask top 2
	// bits so the leading character is always in '0'..'7' (canonical ULID).
	var b [16]byte
	copy(b[:], sum[:16])
	b[0] &= 0x7f
	out := make([]byte, 26)
	out[0] = crockfordBase32[(b[0]&0xe0)>>5]
	out[1] = crockfordBase32[b[0]&0x1f]
	out[2] = crockfordBase32[(b[1]&0xf8)>>3]
	out[3] = crockfordBase32[((b[1]&0x07)<<2)|((b[2]&0xc0)>>6)]
	out[4] = crockfordBase32[(b[2]&0x3e)>>1]
	out[5] = crockfordBase32[((b[2]&0x01)<<4)|((b[3]&0xf0)>>4)]
	out[6] = crockfordBase32[((b[3]&0x0f)<<1)|((b[4]&0x80)>>7)]
	out[7] = crockfordBase32[(b[4]&0x7c)>>2]
	out[8] = crockfordBase32[((b[4]&0x03)<<3)|((b[5]&0xe0)>>5)]
	out[9] = crockfordBase32[b[5]&0x1f]
	out[10] = crockfordBase32[(b[6]&0xf8)>>3]
	out[11] = crockfordBase32[((b[6]&0x07)<<2)|((b[7]&0xc0)>>6)]
	out[12] = crockfordBase32[(b[7]&0x3e)>>1]
	out[13] = crockfordBase32[((b[7]&0x01)<<4)|((b[8]&0xf0)>>4)]
	out[14] = crockfordBase32[((b[8]&0x0f)<<1)|((b[9]&0x80)>>7)]
	out[15] = crockfordBase32[(b[9]&0x7c)>>2]
	out[16] = crockfordBase32[((b[9]&0x03)<<3)|((b[10]&0xe0)>>5)]
	out[17] = crockfordBase32[b[10]&0x1f]
	out[18] = crockfordBase32[(b[11]&0xf8)>>3]
	out[19] = crockfordBase32[((b[11]&0x07)<<2)|((b[12]&0xc0)>>6)]
	out[20] = crockfordBase32[(b[12]&0x3e)>>1]
	out[21] = crockfordBase32[((b[12]&0x01)<<4)|((b[13]&0xf0)>>4)]
	out[22] = crockfordBase32[((b[13]&0x0f)<<1)|((b[14]&0x80)>>7)]
	out[23] = crockfordBase32[(b[14]&0x7c)>>2]
	out[24] = crockfordBase32[((b[14]&0x03)<<3)|((b[15]&0xe0)>>5)]
	out[25] = crockfordBase32[b[15]&0x1f]
	return string(out)
}

func (m *Manager) appendEvent(ctx context.Context, acct, botID, convID, runID string, ev gen.HugoEvent) error {
	if m.events == nil || ev == nil {
		return nil
	}
	_, err := m.events.Append(ports.WithAccount(ctx, acct), eventlog.AppendRequest{
		BotID:          botID,
		ConversationID: convID,
		RunID:          runID,
		Event:          ev,
	})
	return err
}

func (m *Manager) logEvent(ctx context.Context, accountID, botID, runID, outcome string) {
	if m == nil || m.logger == nil {
		return
	}
	m.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

// ToGenTeachSession converts a persisted TeachRecording row into the generated
// OpenAPI TeachSession schema (never exposing secret or tenant columns).
func ToGenTeachSession(rec mcpskills.TeachRecording) gen.TeachSession {
	id := rec.ID
	botID := rec.BotID
	goal := rec.Goal
	status := rec.Status
	startedAt := rec.StartedAt.UTC()
	out := gen.TeachSession{
		Id:        &id,
		BotId:     &botID,
		Goal:      &goal,
		Status:    &status,
		StartedAt: &startedAt,
	}
	if rec.EventsRef != nil && strings.TrimSpace(*rec.EventsRef) != "" {
		v := *rec.EventsRef
		out.EventsRef = &v
	}
	if rec.SkillID != nil && strings.TrimSpace(*rec.SkillID) != "" {
		v := *rec.SkillID
		out.SkillId = &v
	}
	if rec.StoppedAt != nil && !rec.StoppedAt.IsZero() {
		t := rec.StoppedAt.UTC()
		out.StoppedAt = &t
	}
	return out
}

// --- Local HTTP Handlers for the four Teach operations on hugod ---

// HandlerConfig configures LocalHandler.
type HandlerConfig struct {
	Manager         *Manager
	Authorizer      localapi.Authorizer
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	DefaultAccount  string
	MaxBodyBytes    int64
	Clock           ports.Clock
	Logger          *slog.Logger
}

// LocalHandler serves the four local Teach HTTP operations defined in
// api/openapi/paths/teach.yaml using generated api/gen types:
//   - POST /api/v1/bots/{botId}/teach/sessions (startTeachSession)
//   - POST /api/v1/teach/sessions/{sessionId}/stop (stopTeachSession)
//   - GET  /api/v1/teach/sessions/{sessionId}/draft (getTeachDraft)
//   - POST /api/v1/teach/sessions/{sessionId}/save (saveTeachDraft)
type LocalHandler struct {
	manager        *Manager
	authorizer     localapi.Authorizer
	idemRepo       ports.Repo[httpx.IdempotencyRecord]
	defaultAccount string
	maxBodyBytes   int64
	clock          ports.Clock
	logger         *slog.Logger
}

// NewLocalHandler constructs a LocalHandler from cfg.
func NewLocalHandler(cfg HandlerConfig) (*LocalHandler, error) {
	if cfg.Manager == nil {
		return nil, fmt.Errorf("%w: teach session Manager is required", ports.ErrInvalidInput)
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = fakes.NewMemoryRepo[httpx.IdempotencyRecord](
			httpx.IdempotencyRecordID,
			fakes.WithClone(httpx.CloneIdempotencyRecord),
		)
	}
	acct := strings.TrimSpace(cfg.DefaultAccount)
	if acct == "" {
		acct = localapi.DefaultAccountID
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = httpx.DefaultMaxBodyBytes
	}
	clk := cfg.Clock
	if clk == nil {
		clk = cfg.Manager.clock
	}
	logger := cfg.Logger
	if logger == nil {
		logger = cfg.Manager.logger
	}
	return &LocalHandler{
		manager:        cfg.Manager,
		authorizer:     cfg.Authorizer,
		idemRepo:       idemRepo,
		defaultAccount: acct,
		maxBodyBytes:   maxBody,
		clock:          clk,
		logger:         logger,
	}, nil
}

// LocalOperationKeys returns the four OpenAPI operation keys implemented by LocalHandler.
func LocalOperationKeys() map[gen.OperationKey]struct{} {
	return map[gen.OperationKey]struct{}{
		{Method: http.MethodPost, Path: "/api/v1/bots/{botId}/teach/sessions"}:     {},
		{Method: http.MethodPost, Path: "/api/v1/teach/sessions/{sessionId}/stop"}: {},
		{Method: http.MethodGet, Path: "/api/v1/teach/sessions/{sessionId}/draft"}: {},
		{Method: http.MethodPost, Path: "/api/v1/teach/sessions/{sessionId}/save"}: {},
	}
}

// Router builds a standalone Chi router serving the four local teach operations
// with identity resolution and Idempotency-Key middleware.
func (h *LocalHandler) Router() chi.Router {
	r := chi.NewRouter()
	r.Use(localapi.IdentityMiddleware(h.defaultAccount, h.logger))
	h.RegisterRoutes(r)
	return r
}

// RegisterRoutes mounts the four teach routes on r, enforcing authentication
// and Casbin authorization strictly BEFORE Idempotency-Key middleware so
// unauthorized callers can never replay cached responses or poison keys.
func (h *LocalHandler) RegisterRoutes(r chi.Router) {
	idem := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  h.idemRepo,
		Clock: h.clock,
	})
	r.Group(func(g chi.Router) {
		g.Use(h.requireAuthz("teach", "write"))
		g.Use(idem)
		g.Post("/api/v1/bots/{botId}/teach/sessions", h.HandleStartTeachSession)
		g.Post("/api/v1/teach/sessions/{sessionId}/stop", h.HandleStopTeachSession)
		g.Post("/api/v1/teach/sessions/{sessionId}/save", h.HandleSaveTeachDraft)
	})
	r.Group(func(g chi.Router) {
		g.Use(h.requireAuthz("teach", "read"))
		g.Get("/api/v1/teach/sessions/{sessionId}/draft", h.HandleGetTeachDraft)
	})
}

type authzCheckedKey struct{}

type authzChecked struct {
	ident localapi.Identity
	obj   string
	act   string
}

func (h *LocalHandler) requireAuthz(obj, act string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ident, ok := h.authorize(w, r, obj, act)
			if !ok {
				return
			}
			ctx := context.WithValue(r.Context(), authzCheckedKey{}, authzChecked{
				ident: ident,
				obj:   obj,
				act:   act,
			})
			if _, hasAcct := ports.AccountFromContext(ctx); !hasAcct && ident.AccountID != "" {
				ctx = ports.WithAccount(ctx, ident.AccountID)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// HandleStartTeachSession implements POST /api/v1/bots/{botId}/teach/sessions.
func (h *LocalHandler) HandleStartTeachSession(w http.ResponseWriter, r *http.Request) {
	ident, ok := h.authorize(w, r, "teach", "write")
	if !ok {
		return
	}
	botID := strings.TrimSpace(chi.URLParam(r, "botId"))
	var rawBody map[string]any
	if !h.decodeJSONMap(w, r, &rawBody) {
		return
	}
	body := gen.StartTeachSessionJSONRequestBody(rawBody)

	goal, err := optionalString(body, "goal")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	computerID, err := optionalString(body, "computer_id")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	convID, err := optionalString(body, "conversation_id")
	if err != nil {
		h.writeError(w, r, err)
		return
	}

	res, err := h.manager.Start(r.Context(), StartRequest{
		BotID:          botID,
		ComputerID:     computerID,
		ConversationID: convID,
		Goal:           goal,
		Actor:          ident.Actor,
		IdempotencyKey: strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey)),
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, res.Session)
}

// HandleStopTeachSession implements POST /api/v1/teach/sessions/{sessionId}/stop.
func (h *LocalHandler) HandleStopTeachSession(w http.ResponseWriter, r *http.Request) {
	ident, ok := h.authorize(w, r, "teach", "write")
	if !ok {
		return
	}
	sessionID := strings.TrimSpace(chi.URLParam(r, "sessionId"))
	var rawBody map[string]any
	if !h.decodeJSONMap(w, r, &rawBody) {
		return
	}
	body := gen.StopTeachSessionJSONRequestBody(rawBody)

	reason, err := optionalString(body, "reason")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	startURL, err := optionalString(body, "start_url")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	eventsRef, err := optionalString(body, "events_ref")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	var events []recorder.Event
	if rawEvents, exists := body["events"]; exists && rawEvents != nil {
		rawBytes, mErr := json.Marshal(rawEvents)
		if mErr != nil {
			h.writeError(w, r, fmt.Errorf("%w: invalid events field", ports.ErrInvalidInput))
			return
		}
		if uErr := json.Unmarshal(rawBytes, &events); uErr != nil {
			h.writeError(w, r, fmt.Errorf("%w: field \"events\" must be an array of recorder events", ports.ErrInvalidInput))
			return
		}
	}

	res, err := h.manager.Stop(r.Context(), StopRequest{
		SessionID:      sessionID,
		Reason:         reason,
		Events:         events,
		StartURL:       startURL,
		EventsRef:      eventsRef,
		Actor:          ident.Actor,
		IdempotencyKey: strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey)),
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, res.Session)
}

// HandleGetTeachDraft implements GET /api/v1/teach/sessions/{sessionId}/draft.
func (h *LocalHandler) HandleGetTeachDraft(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authorize(w, r, "teach", "read"); !ok {
		return
	}
	sessionID := strings.TrimSpace(chi.URLParam(r, "sessionId"))
	res, err := h.manager.GetDraft(r.Context(), sessionID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if res.Card.Digest != "" {
		w.Header().Set("X-Hugo-Draft-Digest", res.Card.Digest)
	}
	_ = httpx.WriteJSON(w, http.StatusOK, res.Session)
}

// HandleSaveTeachDraft implements POST /api/v1/teach/sessions/{sessionId}/save.
func (h *LocalHandler) HandleSaveTeachDraft(w http.ResponseWriter, r *http.Request) {
	ident, ok := h.authorize(w, r, "teach", "write")
	if !ok {
		return
	}
	sessionID := strings.TrimSpace(chi.URLParam(r, "sessionId"))
	var rawBody map[string]any
	if !h.decodeJSONMap(w, r, &rawBody) {
		return
	}
	body := gen.SaveTeachDraftJSONRequestBody(rawBody)

	edits, err := ParseDraftEditsFromMap(body)
	if err != nil {
		h.writeError(w, r, err)
		return
	}

	var scope loader.Scope
	if rawScope, sErr := optionalString(body, "scope"); sErr != nil {
		h.writeError(w, r, sErr)
		return
	} else if rawScope != "" {
		sc := loader.Scope(rawScope)
		if !sc.Valid() {
			h.writeError(w, r, fmt.Errorf("%w: invalid scope %q", ports.ErrInvalidInput, rawScope))
			return
		}
		scope = sc
	}

	var enabledPtr *bool
	if rawEnabled, exists := body["enabled"]; exists && rawEnabled != nil {
		b, ok := rawEnabled.(bool)
		if !ok {
			h.writeError(w, r, fmt.Errorf("%w: field \"enabled\" must be a boolean", ports.ErrInvalidInput))
			return
		}
		enabledPtr = &b
	}

	res, err := h.manager.Save(r.Context(), SaveRequest{
		SessionID:      sessionID,
		Edits:          edits,
		Scope:          scope,
		Enabled:        enabledPtr,
		Actor:          ident.Actor,
		IdempotencyKey: strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey)),
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, res.Session)
}

func (h *LocalHandler) authorize(w http.ResponseWriter, r *http.Request, obj, act string) (localapi.Identity, bool) {
	if checked, ok := r.Context().Value(authzCheckedKey{}).(authzChecked); ok && checked.obj == obj && checked.act == act {
		return checked.ident, true
	}
	ident, ok := localapi.IdentityFromContext(r.Context())
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="hugod"`)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnauthorized),
			Status:  http.StatusUnauthorized,
			Code:    httpx.CodeInvalidCredentials,
			Detail:  "authentication required",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
		return localapi.Identity{}, false
	}

	if h.authorizer != nil {
		sub := ident.Actor
		if ident.IsOwner {
			sub = ownerSubject
		}
		allowed, err := h.authorizer.Can(r.Context(), sub, ident.AccountID, obj, act)
		if err != nil {
			httpx.FromError(w, r, err)
			return localapi.Identity{}, false
		}
		if !allowed || (!ident.IsOwner && !hasScope(ident.Scopes, obj, act)) {
			h.writeForbidden(w, r)
			return localapi.Identity{}, false
		}
		return ident, true
	}

	if ident.IsOwner {
		allowed, err := defaultCasbinAllows(ownerSubject, obj, act)
		if err != nil {
			httpx.FromError(w, r, err)
			return localapi.Identity{}, false
		}
		if !allowed {
			h.writeForbidden(w, r)
			return localapi.Identity{}, false
		}
		return ident, true
	}

	if !hasScope(ident.Scopes, obj, act) {
		h.writeForbidden(w, r)
		return localapi.Identity{}, false
	}
	return ident, true
}

func (h *LocalHandler) writeForbidden(w http.ResponseWriter, r *http.Request) {
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusForbidden),
		Status:  http.StatusForbidden,
		Code:    httpx.CodeForbidden,
		Detail:  "insufficient permissions",
		TraceID: httpx.TraceIDFromContext(r.Context()),
	})
}

func (h *LocalHandler) decodeJSONMap(w http.ResponseWriter, r *http.Request, dst *map[string]any) bool {
	if r.Body == nil {
		*dst = map[string]any{}
		return true
	}
	limited := io.LimitReader(r.Body, h.maxBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return false
	}
	if int64(len(raw)) > h.maxBodyBytes {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusRequestEntityTooLarge),
			Status:  http.StatusRequestEntityTooLarge,
			Code:    httpx.CodePayloadTooLarge,
			Detail:  "request body exceeds maximum size",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
		return false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		*dst = map[string]any{}
		return true
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "request body must be a valid JSON object",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
		return false
	}
	if m == nil {
		m = map[string]any{}
	}
	*dst = m
	return true
}

func (h *LocalHandler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	traceID := httpx.TraceIDFromContext(r.Context())
	switch {
	case errors.Is(err, ErrTeachInProgress):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    CodeTeachInProgress,
			Detail:  "a teach session is already recording for this bot",
			TraceID: traceID,
		})
	case errors.Is(err, ErrSessionExpired):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    CodeTeachSessionExpired,
			Detail:  "teach session has expired",
			TraceID: traceID,
		})
	case errors.Is(err, ErrDraftNotReady):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    CodeTeachDraftNotReady,
			Detail:  "teach session draft is not ready",
			TraceID: traceID,
		})
	case errors.Is(err, ErrAlreadySaved):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    CodeTeachAlreadySaved,
			Detail:  "teach session draft has already been saved",
			TraceID: traceID,
		})
	case errors.Is(err, ErrInvalidState):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    CodeTeachInvalidState,
			Detail:  "teach session is not in a valid state for this operation",
			TraceID: traceID,
		})
	case errors.Is(err, ErrUntrustedActor):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusForbidden),
			Status:  http.StatusForbidden,
			Code:    httpx.CodeForbidden,
			Detail:  "untrusted actor cannot perform teach action",
			TraceID: traceID,
		})
	case isSecretError(err):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "draft skill must not contain secrets",
			TraceID: traceID,
		})
	default:
		httpx.FromError(w, r, err)
	}
}

// --- hugod Composition Root Wiring ---

var wiredManagers sync.Map // map[*botapp.App]*Manager

// WireHugod wires a teach session Manager (backed by hugod's persistent SQLite
// teach_recordings and skill stores, local draft compiler, and recorder
// factory) and its four local HTTP handlers onto hugod's App composition root
// (cmd/hugod/wire.go).
func WireHugod(a *botapp.App) error {
	if a == nil {
		return nil
	}

	clk := a.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	blobs := a.Blobs
	if blobs == nil {
		blobs = fakes.NewMemoryBlobs(clk)
	}

	var (
		repo       ports.TeachRecordingRepo[mcpskills.TeachRecording]
		tx         ports.Tx
		skillStore *skillsstore.Store
		mcpStore   *mcpskills.Store
	)

	if a.Store != nil && a.Store.DB() != nil {
		ms, err := mcpskills.New(
			mcpskills.DialectSQLite,
			a.Store.DB(),
			mcpskills.WithClock(clk),
			mcpskills.WithLogger(a.Logger),
		)
		if err != nil {
			return fmt.Errorf("teach session: init sqlite store: %w", err)
		}
		mcpStore = ms
		repo = ms.TeachRecordings()
		tx = ms

		// Intentionally omit eventlog from skillsstore.Store when Tx is mcpStore
		// over hugod's single-connection SQLite pool (SetMaxOpenConns(1), G-035)
		// to prevent cross-tx deadlock inside skillsstore.Store.Create.
		ss, err := skillsstore.New(skillsstore.Config{
			Skills:    ms.Skills(),
			Revisions: ms.SkillRevisions(),
			Blobs:     blobs,
			Tx:        ms,
			Clock:     clk,
			Telemetry: a.Telemetry,
			Logger:    a.Logger,
		})
		if err != nil {
			_ = ms.Close()
			return fmt.Errorf("teach session: init skill store: %w", err)
		}
		skillStore = ss
	} else {
		tx = a.Tx
		skillRepo := fakes.NewMemoryRepo[mcpskills.Skill](
			func(s mcpskills.Skill) string { return s.ID },
			fakes.WithVersionCheck(func(s mcpskills.Skill) int64 { return int64(s.Revision) }),
		)
		revRepo := fakes.NewMemoryRepo[mcpskills.SkillRevision](func(r mcpskills.SkillRevision) string {
			return fmt.Sprintf("%s:%d", r.SkillID, r.Revision)
		})
		ss, err := skillsstore.New(skillsstore.Config{
			Skills:    skillRepo,
			Revisions: revRepo,
			Blobs:     blobs,
			Clock:     clk,
			Telemetry: a.Telemetry,
			Logger:    a.Logger,
		})
		if err != nil {
			return fmt.Errorf("teach session: init memory skill store: %w", err)
		}
		skillStore = ss
	}

	mgr, err := NewManager(Config{
		Repo:            repo,
		Tx:              tx,
		Events:          eventlog.FromApp(a),
		RecorderFactory: newHugodRecorderFactory(a.Config.DataDir, clk),
		Compiler:        newHugodDraftCompiler(a, blobs, clk),
		Skills:          skillStore,
		Clock:           clk,
		Telemetry:       a.Telemetry,
		Logger:          a.Logger,
	})
	if err != nil {
		if mcpStore != nil {
			_ = mcpStore.Close()
		}
		return err
	}

	wiredManagers.Store(a, mgr)
	a.AddCloseHook(func(_ context.Context) error {
		wiredManagers.Delete(a)
		if mcpStore != nil {
			return mcpStore.Close()
		}
		return nil
	})

	implemented := LocalOperationKeys()
	if a.Config.OpenAPISpec != nil {
		planned := gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
		for k := range planned {
			delete(implemented, k)
		}
	}
	if len(implemented) == 0 {
		return nil
	}

	handler, err := NewLocalHandler(HandlerConfig{
		Manager:      mgr,
		MaxBodyBytes: a.Config.MaxBodyBytes,
		Clock:        clk,
		Logger:       a.Logger,
	})
	if err != nil {
		return err
	}

	sub := chi.NewRouter()
	handler.RegisterRoutes(sub)
	fallbackIdentity := localapi.IdentityMiddleware(localapi.DefaultAccountID, a.Logger)

	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx == nil {
				next.ServeHTTP(w, r)
				return
			}
			key := gen.OperationKey{
				Method: strings.ToUpper(r.Method),
				Path:   rctx.RoutePattern(),
			}
			if _, ok := implemented[key]; !ok {
				next.ServeHTTP(w, r)
				return
			}
			if _, hasIdent := localapi.IdentityFromContext(r.Context()); hasIdent {
				sub.ServeHTTP(w, r)
				return
			}
			fallbackIdentity(sub).ServeHTTP(w, r)
		})
	})

	return nil
}

// --- hugod default recorder factory and draft compiler ---

type hugodRecorderFactory struct {
	dataDir string
	clock   ports.Clock
}

func newHugodRecorderFactory(dataDir string, clk ports.Clock) RecorderFactory {
	return &hugodRecorderFactory{dataDir: strings.TrimSpace(dataDir), clock: clk}
}

func validateSessionID(id string) error {
	if id == "" {
		return fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}
	if id == "." || id == ".." || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") || !reValidSessionID.MatchString(id) {
		return fmt.Errorf("%w: invalid session_id", ports.ErrInvalidInput)
	}
	return nil
}

func (f *hugodRecorderFactory) StartRecording(_ context.Context, req StartRecordingInput) (RecordingHandle, error) {
	sessionID := strings.TrimSpace(req.SessionID)
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	now := f.clock.Now().UTC()
	var workDir string
	var createdDir bool
	if f.dataDir != "" {
		absBase, err := filepath.Abs(filepath.Join(f.dataDir, "recordings"))
		if err != nil {
			return nil, fmt.Errorf("teach session: resolve recordings dir: %w", err)
		}
		absWork, err := filepath.Abs(filepath.Join(absBase, sessionID))
		if err != nil {
			return nil, fmt.Errorf("teach session: resolve recording dir: %w", err)
		}
		rel, err := filepath.Rel(absBase, absWork)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return nil, fmt.Errorf("%w: session_id escapes recordings directory", ports.ErrInvalidInput)
		}
		if _, statErr := os.Stat(absWork); errors.Is(statErr, os.ErrNotExist) {
			createdDir = true
		}
		if err := os.MkdirAll(absWork, 0o700); err != nil {
			return nil, fmt.Errorf("teach session: create recording dir: %w", err)
		}
		workDir = absWork
	}
	return &hugodRecordingHandle{
		sessionID:  sessionID,
		accountID:  req.AccountID,
		botID:      req.BotID,
		goal:       req.Goal,
		workDir:    workDir,
		createdDir: createdDir,
		startedAt:  now,
		clock:      f.clock,
	}, nil
}

type hugodRecordingHandle struct {
	sessionID  string
	accountID  string
	botID      string
	goal       string
	workDir    string
	createdDir bool
	startedAt  time.Time
	clock      ports.Clock
}

func (h *hugodRecordingHandle) SessionID() string { return h.sessionID }

func (h *hugodRecordingHandle) Cleanup() error {
	if !h.createdDir || h.workDir == "" {
		return nil
	}
	return os.RemoveAll(h.workDir)
}

func (h *hugodRecordingHandle) Stop(_ context.Context) (recorder.RecordingResult, error) {
	stoppedAt := h.clock.Now().UTC()
	var eventsPath string
	if h.workDir != "" {
		candidate := filepath.Join(h.workDir, "events.jsonl")
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			eventsPath = candidate
		}
	}
	return recorder.RecordingResult{
		SessionID:  h.sessionID,
		AccountID:  h.accountID,
		BotID:      h.botID,
		Goal:       h.goal,
		Status:     StatusCompiling,
		StopReason: recorder.StopReasonManual,
		StartedAt:  h.startedAt,
		StoppedAt:  stoppedAt,
		Duration:   stoppedAt.Sub(h.startedAt),
		EventsPath: eventsPath,
	}, nil
}

type hugodDraftCompiler struct {
	app   *botapp.App
	blobs ports.Blobs
	clock ports.Clock
}

func newHugodDraftCompiler(a *botapp.App, blobs ports.Blobs, clk ports.Clock) DraftCompiler {
	return &hugodDraftCompiler{app: a, blobs: blobs, clock: clk}
}

func (c *hugodDraftCompiler) Compile(ctx context.Context, req compile.CompileRequest) (*compile.CompileResult, error) {
	normEventsRef, refErr := normalizeEventsRef(req.EventsRef)
	if refErr != nil {
		return nil, refErr
	}
	req.EventsRef = normEventsRef

	if reqAcct := strings.TrimSpace(req.AccountID); reqAcct != "" {
		if acct, aErr := ports.RequireAccount(ctx); aErr == nil && reqAcct != acct {
			return nil, ports.ErrNotFound
		}
	}

	opts := compile.NormalizeOptions{StartURL: req.StartURL}
	if req.NormalizeOptions != nil {
		opts = *req.NormalizeOptions
		if opts.StartURL == "" {
			opts.StartURL = req.StartURL
		}
	}
	if opts.Redactor == nil {
		opts.Redactor = recorder.NewRedactor(opts.Scrubber)
	}
	for _, sec := range opts.KnownSecrets {
		if sec != "" {
			opts.Redactor.RegisterSecret(sec)
		}
	}
	sharedOpts := opts
	req.NormalizeOptions = &sharedOpts

	hasEventSource := len(req.Events) > 0 ||
		strings.TrimSpace(req.EventsPath) != "" ||
		req.EventsRef != ""

	var rawEvents []recorder.Event
	switch {
	case len(req.Events) > 0:
		rawEvents = req.Events
	case strings.TrimSpace(req.EventsPath) != "":
		loadedEv, lErr := recorder.ReadEventsFile(req.EventsPath)
		if lErr != nil {
			return nil, lErr
		}
		rawEvents = loadedEv
	case req.EventsRef != "":
		if c.blobs == nil {
			return nil, fmt.Errorf("%w: blob store is not configured for events_ref", ports.ErrInvalidInput)
		}
		rc, _, bErr := c.blobs.Get(ctx, req.EventsRef)
		if bErr != nil {
			return nil, fmt.Errorf("teach session: load events blob %q: %w", req.EventsRef, bErr)
		}
		loadedEv, lErr := recorder.ReadEventsJSONL(io.LimitReader(rc, maxEventsBlobBytes))
		_ = rc.Close()
		if lErr != nil {
			return nil, lErr
		}
		rawEvents = loadedEv
	}

	// Scan raw events BEFORE compile.Normalize or comp.Compile mutates/drops
	// sensitive keystrokes so coalesced and Backspace-edited secrets are
	// registered in opts.Redactor prior to replay/note scrubbing and drafting.
	sensitiveDetected := eventsHaveSensitiveInput(rawEvents, opts.Redactor, opts.KnownSecrets)

	// Only invoke the live upkeep model compiler when recorded events exist.
	// If the upkeep model returns empty_recording or non-playbook output (such
	// as /fake/xai in local/CI stacks), fall back cleanly to deterministic
	// Pass-1 normalization + goal synthesis. Fail closed on secret leaks,
	// missing blobs, and other non-fallback errors.
	if hasEventSource {
		if reg := xai.RegistryFromApp(c.app); reg != nil {
			if catalogs, err := reg.ListCatalogs(ctx); err == nil {
				for _, cat := range catalogs {
					if cat.Status == registry.StatusAvailable && len(cat.Models) > 0 {
						ref := registry.ModelRef{Engine: cat.EngineID, Model: cat.Models[0].ID}
						roles := registry.ModelRoles{
							Main:   ref,
							Upkeep: &ref,
						}
						if drv, resolved, dErr := reg.DriverForRole(ctx, roles, registry.RoleUpkeep); dErr == nil && drv != nil {
							comp, cErr := compile.NewCompiler(compile.CompilerConfig{
								Driver:    drv,
								Model:     resolved.Ref.Model,
								Blobs:     c.blobs,
								Clock:     c.clock,
								Telemetry: c.app.Telemetry,
								Logger:    c.app.Logger,
							})
							if cErr == nil {
								compReq := req
								if len(compReq.Events) == 0 && len(rawEvents) > 0 {
									compReq.Events = rawEvents
								}
								res, compErr := comp.Compile(ctx, compReq)
								if compErr == nil {
									if sensitiveDetected {
										if nErr := ensureSensitiveSignInNotice(ctx, res); nErr != nil {
											return nil, nErr
										}
									}
									return res, nil
								}
								if !errors.Is(compErr, compile.ErrEmptyRecording) && !errors.Is(compErr, compile.ErrInvalidDraft) {
									return nil, compErr
								}
							}
						}
						break
					}
				}
			}
		}
	}

	// Deterministic local fallback using Pass-1 compile.Normalize.
	var norm *compile.NormalizeResult
	var normErr error
	if len(rawEvents) > 0 {
		norm, normErr = compile.Normalize(rawEvents, opts)
	}

	hadSensitiveInput := (norm != nil && norm.HadSensitiveInput) || sensitiveDetected

	safeGoal := sanitizeFallbackGoal(req.Goal, opts.Redactor, opts.KnownSecrets)
	if normErr != nil {
		if errors.Is(normErr, compile.ErrEmptyRecording) && safeGoal != "" {
			norm = nil
			normErr = nil
		} else {
			return nil, normErr
		}
	}

	if norm == nil && safeGoal == "" {
		return nil, compile.ErrEmptyRecording
	}

	title := safeGoal
	if title == "" {
		title = "Taught Skill"
	}
	title = clampSessionRunes(title, 120)
	slug := strings.TrimRight(clampSessionRunes(normalizeSkillSlug(title), loader.MaxNameRunes), "-")
	if slug == "" {
		slug = "taught-skill"
	}

	steps := []string{"Follow the demonstrated workflow."}
	var replayYAML string
	var replayObj *loader.Replay
	if norm != nil && norm.Replay != nil && len(norm.Replay.Steps) > 0 {
		replayYAML = norm.ReplayYAML
		replayObj = norm.Replay
		steps = make([]string, 0, len(norm.Replay.Steps))
		for _, s := range norm.Replay.Steps {
			steps = append(steps, fmt.Sprintf("Perform %s step %s.", s.Do, s.ID))
		}
	}

	approvalBoundaries := compile.DefaultApprovalBoundaries
	if hadSensitiveInput {
		approvalBoundaries += "\n\n" + compile.SensitiveSignInApprovalNotice
	}

	desc := clampSessionRunes(fmt.Sprintf("Taught skill for: %s.", title), loader.MaxDescriptionRunes)
	whenToUse := fmt.Sprintf("Use when the user asks to %s.", strings.ToLower(title))

	pb := &compile.Playbook{
		Name:               slug,
		Title:              title,
		Description:        desc,
		WhenToUse:          whenToUse,
		Steps:              steps,
		HowToCheck:         "Verify the final page state reflects the completed task.",
		WhatToReturn:       "Return a concise summary of what was performed.",
		ApprovalBoundaries: approvalBoundaries,
		FailureHandling:    compile.DefaultFailureHandling,
	}

	skillMD, err := renderSkillMDFromFields(EditableFields{
		Name:               pb.Name,
		Title:              pb.Title,
		Description:        pb.Description,
		WhenToUse:          pb.WhenToUse,
		Steps:              pb.Steps,
		HowToCheck:         pb.HowToCheck,
		WhatToReturn:       pb.WhatToReturn,
		ApprovalBoundaries: pb.ApprovalBoundaries,
		FailureHandling:    pb.FailureHandling,
	})
	if err != nil {
		return nil, err
	}

	loaded, err := validateSkillBundle(skillMD, replayYAML)
	if err != nil {
		return nil, err
	}

	return &compile.CompileResult{
		SessionID:   req.SessionID,
		Outcome:     "ok",
		SkillMD:     skillMD,
		ReplayYAML:  replayYAML,
		Replay:      replayObj,
		Playbook:    pb,
		Skill:       loaded,
		Digest:      loaded.Digest,
		Normalized:  norm,
		GeneratedAt: c.clock.Now().UTC(),
	}, nil
}

func normalizeEventsRef(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "blob:") {
		sha := strings.TrimSpace(strings.TrimPrefix(trimmed, "blob:"))
		if sha == "" {
			return "", fmt.Errorf("%w: invalid events_ref blob digest", ports.ErrInvalidInput)
		}
		return sha, nil
	}
	return trimmed, nil
}

var sessionModifierOnlyKeys = map[string]struct{}{
	"shift":        {},
	"control":      {},
	"ctrl":         {},
	"alt":          {},
	"altgraph":     {},
	"meta":         {},
	"os":           {},
	"capslock":     {},
	"numlock":      {},
	"scrolllock":   {},
	"fn":           {},
	"fnlock":       {},
	"dead":         {},
	"unidentified": {},
	"process":      {},
}

func sessionPrintableKeyRune(key string) (rune, bool) {
	if strings.EqualFold(key, "Space") || strings.EqualFold(key, "Spacebar") {
		return ' ', true
	}
	if utf8.RuneCountInString(key) != 1 {
		return 0, false
	}
	r, _ := utf8.DecodeRuneInString(key)
	if unicode.IsControl(r) {
		return 0, false
	}
	return r, true
}

func sameEventTarget(a, b *recorder.Target) bool {
	if a == nil || b == nil {
		return false
	}
	if a.TestID != "" && b.TestID != "" {
		return a.TestID == b.TestID
	}
	if a.CSS != "" && b.CSS != "" {
		return a.CSS == b.CSS
	}
	roleA := strings.ToLower(strings.TrimSpace(a.Role))
	roleB := strings.ToLower(strings.TrimSpace(b.Role))
	nameA := firstNonEmpty(strings.TrimSpace(a.Name), strings.TrimSpace(a.Label), strings.TrimSpace(a.Text))
	nameB := firstNonEmpty(strings.TrimSpace(b.Name), strings.TrimSpace(b.Label), strings.TrimSpace(b.Text))
	if roleA == "" || roleA != roleB || nameA == "" || !strings.EqualFold(nameA, nameB) {
		return false
	}
	if len(a.Ancestors) > 0 && len(b.Ancestors) > 0 {
		return slices.Equal(a.Ancestors, b.Ancestors)
	}
	return true
}

func targetHasLocator(t *recorder.Target) bool {
	if t == nil {
		return false
	}
	return strings.TrimSpace(t.TestID) != "" ||
		strings.TrimSpace(t.CSS) != "" ||
		firstNonEmpty(strings.TrimSpace(t.Name), strings.TrimSpace(t.Label), strings.TrimSpace(t.Text)) != ""
}

func sameKeystrokeTarget(a, b *recorder.Target) bool {
	if a == nil || b == nil {
		return false
	}
	if (a.TestID != "" && b.TestID != "") || (a.CSS != "" && b.CSS != "") {
		return sameEventTarget(a, b)
	}
	if sameEventTarget(a, b) {
		return true
	}
	if a.TestID != "" || b.TestID != "" || a.CSS != "" || b.CSS != "" {
		return false
	}
	roleA := strings.ToLower(strings.TrimSpace(a.Role))
	roleB := strings.ToLower(strings.TrimSpace(b.Role))
	if roleA != roleB {
		return false
	}
	nameA := firstNonEmpty(strings.TrimSpace(a.Name), strings.TrimSpace(a.Label), strings.TrimSpace(a.Text))
	nameB := firstNonEmpty(strings.TrimSpace(b.Name), strings.TrimSpace(b.Label), strings.TrimSpace(b.Text))
	// Treat consecutive empty-locator targets (or same-label roleless targets)
	// with matching role and ancestors as the same input until an explicit
	// click, focus, blur, URL, or action boundary occurs.
	if (!targetHasLocator(a) && !targetHasLocator(b)) || (nameA != "" && strings.EqualFold(nameA, nameB)) {
		if len(a.Ancestors) > 0 && len(b.Ancestors) > 0 {
			return slices.Equal(a.Ancestors, b.Ancestors)
		}
		return true
	}
	return false
}

func ensureSensitiveSignInNotice(ctx context.Context, res *compile.CompileResult) error {
	if res == nil {
		return nil
	}
	if res.Normalized != nil {
		res.Normalized.HadSensitiveInput = true
	}
	if res.Playbook == nil {
		return nil
	}
	if strings.Contains(res.Playbook.ApprovalBoundaries, compile.SensitiveSignInApprovalNotice) &&
		strings.Contains(res.SkillMD, compile.SensitiveSignInApprovalNotice) {
		return nil
	}
	if !strings.Contains(res.Playbook.ApprovalBoundaries, compile.SensitiveSignInApprovalNotice) {
		ab := strings.TrimSpace(res.Playbook.ApprovalBoundaries)
		if ab == "" {
			ab = compile.DefaultApprovalBoundaries
		}
		res.Playbook.ApprovalBoundaries = ab + "\n\n" + compile.SensitiveSignInApprovalNotice
	}
	skillMD, err := compile.RenderSkillMD(*res.Playbook)
	if err != nil {
		return err
	}
	files := []loader.InputFile{
		{Path: "SKILL.md", Content: []byte(skillMD), Mode: 0o644},
	}
	if strings.TrimSpace(res.ReplayYAML) != "" {
		files = append(files, loader.InputFile{Path: "replay.yaml", Content: []byte(res.ReplayYAML), Mode: 0o644})
	}
	folderName := firstNonEmpty(strings.TrimSpace(res.Playbook.Name), "teach-draft")
	loaded, err := loader.LoadFiles(folderName, files,
		loader.WithContext(ctx),
		loader.WithSource(loader.SourceTaught),
		loader.WithScope(loader.ScopeBot),
		loader.WithRevision(1),
	)
	if err != nil {
		return fmt.Errorf("%w: loader rejected skill after sign-in notice enforcement: %v", compile.ErrInvalidDraft, err)
	}
	res.SkillMD = skillMD
	res.Skill = loaded
	res.Digest = loaded.Digest
	return nil
}

func registerSecretIfRaw(redactor *recorder.Redactor, raw string) {
	if redactor == nil || raw == "" {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if utf8.RuneCountInString(trimmed) < 4 || trimmed == "[REDACTED]" || (strings.HasPrefix(trimmed, "[secret:") && strings.HasSuffix(trimmed, "]")) {
		return
	}
	redactor.RegisterSecret(raw)
}

func eventsHaveSensitiveInput(events []recorder.Event, redactor *recorder.Redactor, knownSecrets []string) bool {
	if len(events) == 0 {
		return false
	}
	if redactor == nil {
		redactor = recorder.NewRedactor(nil)
	}

	var (
		found            bool
		keyRunes         []rune
		keyTarget        *recorder.Target
		keyURL           string
		keySensitive     bool
		lastWasBackspace bool
	)

	checkAssembled := func(assembled string, allowKeySensitive bool) bool {
		if assembled == "" {
			return false
		}
		patternMatch := redactor.LooksLikeSecretValue(assembled) ||
			redactor.ScrubText(assembled) != assembled ||
			containsSecret(assembled, redactor, knownSecrets)
		if patternMatch || (allowKeySensitive && keySensitive) {
			registerSecretIfRaw(redactor, assembled)
			return true
		}
		return false
	}

	flushKeyBuf := func() {
		if len(keyRunes) > 0 {
			if checkAssembled(string(keyRunes), true) {
				found = true
			}
			keyRunes = keyRunes[:0]
		}
		keyTarget = nil
		keyURL = ""
		keySensitive = false
		lastWasBackspace = false
	}

	for _, ev := range events {
		evSensitive := ev.Sensitive || redactor.RedactEvent(ev, nil).Sensitive
		if evSensitive {
			found = true
			registerSecretIfRaw(redactor, ev.Value)
		}
		if ev.Value != "" && (redactor.ScrubText(ev.Value) != ev.Value || containsSecret(ev.Value, redactor, knownSecrets)) {
			found = true
			registerSecretIfRaw(redactor, ev.Value)
		}

		kind := strings.ToLower(strings.TrimSpace(ev.Kind))
		switch kind {
		case recorder.KindKey:
			if ev.Sensitive {
				flushKeyBuf()
				continue
			}
			if ev.Key == "" {
				continue
			}
			lowerKey := strings.ToLower(strings.TrimSpace(ev.Key))
			if _, isMod := sessionModifierOnlyKeys[lowerKey]; isMod {
				continue
			}
			if lowerKey == "enter" || lowerKey == "tab" || lowerKey == "escape" ||
				ev.Key == "\n" || ev.Key == "\r" || ev.Key == "\t" {
				flushKeyBuf()
				continue
			}
			if len(keyRunes) > 0 {
				// Note: ev.Frame is a pre-action screenshot blob digest/path (not a DOM
				// iframe ID) and legitimately changes on every keystroke when
				// captureFrames is enabled, so it must never split keyRunes.
				targetChanged := ev.Target != nil && keyTarget != nil && !sameKeystrokeTarget(keyTarget, ev.Target)
				urlChanged := keyURL != "" && ev.URL != "" && keyURL != ev.URL
				if targetChanged || urlChanged {
					flushKeyBuf()
				}
			}
			if lowerKey == "backspace" {
				if len(keyRunes) > 0 {
					// Check before popping so a secret typed and then erased still triggers notice and scrubbing.
					// Only apply keySensitive registration at the start of a backspace streak so erasing a
					// password down to 4 chars cannot register short ordinary words.
					if checkAssembled(string(keyRunes), !lastWasBackspace) {
						found = true
					}
					keyRunes = keyRunes[:len(keyRunes)-1]
				}
				lastWasBackspace = true
				continue
			}
			ch, printable := sessionPrintableKeyRune(ev.Key)
			if !printable {
				continue
			}
			lastWasBackspace = false
			if len(keyRunes) == 0 {
				keyTarget = ev.Target
				keyURL = ev.URL
				keySensitive = evSensitive
			} else {
				if keyTarget == nil && ev.Target != nil {
					keyTarget = ev.Target
				}
				if keyURL == "" && ev.URL != "" {
					keyURL = ev.URL
				}
				if evSensitive {
					keySensitive = true
				}
			}
			keyRunes = append(keyRunes, ch)

		case recorder.KindClick:
			// Ignore a focus click on the same located target while mid-typing keystrokes.
			if len(keyRunes) > 0 && ev.Target != nil && keyTarget != nil && sameEventTarget(keyTarget, ev.Target) && !ev.Sensitive {
				continue
			}
			flushKeyBuf()

		case recorder.KindNavigate, recorder.KindInput, recorder.KindSelect, recorder.KindUpload, recorder.KindTab,
			"submit", "focus", "blur", "change":
			flushKeyBuf()

		default:
			// Passive non-focus-changing events (scroll, hover, wait, screenshot,
			// snapshot, note, download, etc.) do not split typed keystrokes.
		}
	}

	flushKeyBuf()
	return found
}

func sanitizeFallbackGoal(raw string, redactor *recorder.Redactor, knownSecrets []string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if redactor == nil {
		redactor = recorder.NewRedactor(nil)
	}
	s = scrubString(s, redactor, knownSecrets)
	s = reFallbackFenceBlock.ReplaceAllString(s, " ")
	s = reFallbackFenceMarker.ReplaceAllString(s, " ")
	s = reFallbackUntrustedTag.ReplaceAllString(s, " ")
	s = reFallbackControlPlane.ReplaceAllString(s, " ")
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimSpace(s)
}

func clampSessionRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:max]))
}

// FromApp returns the teach session Manager wired onto a by WireHugod, or nil.
func FromApp(a *botapp.App) *Manager {
	if a == nil {
		return nil
	}
	v, ok := wiredManagers.Load(a)
	if !ok {
		return nil
	}
	mgr, _ := v.(*Manager)
	return mgr
}

// --- Helpers ---

var (
	casbinOnce  sync.Once
	casbinAllow map[casbinTriple]struct{}
	casbinDeny  map[casbinTriple]struct{}
	casbinErr   error
)

type casbinTriple struct {
	sub, obj, act string
}

func defaultCasbinAllows(sub, obj, act string) (bool, error) {
	casbinOnce.Do(func() {
		rows, err := authzload.ParseDefaultPolicy()
		if err != nil {
			casbinErr = err
			return
		}
		casbinAllow = make(map[casbinTriple]struct{}, len(rows))
		casbinDeny = make(map[casbinTriple]struct{})
		for _, row := range rows {
			if row.Dom != "*" {
				continue
			}
			k := casbinTriple{sub: row.Sub, obj: row.Obj, act: row.Act}
			if row.Eft == "deny" {
				casbinDeny[k] = struct{}{}
			} else if row.Eft == "allow" {
				casbinAllow[k] = struct{}{}
			}
		}
	})
	if casbinErr != nil {
		return false, casbinErr
	}
	k := casbinTriple{sub: sub, obj: obj, act: act}
	if _, denied := casbinDeny[k]; denied {
		return false, nil
	}
	_, allowed := casbinAllow[k]
	return allowed, nil
}

func hasScope(scopes []string, obj, act string) bool {
	want := obj + ":" + act
	for _, s := range scopes {
		if s == want || s == obj+":*" || s == "*:*" {
			return true
		}
	}
	return false
}

func isUntrustedOrigin(origin string) bool {
	switch strings.ToLower(strings.TrimSpace(origin)) {
	case "page", "email", "file", "mcp", "bot", "other_bot", "webhook", "untrusted":
		return true
	default:
		return false
	}
}

func optionalString(body map[string]any, key string) (string, error) {
	raw, ok := body[key]
	if !ok || raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%w: field %q must be a string", ports.ErrInvalidInput, key)
	}
	return strings.TrimSpace(s), nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

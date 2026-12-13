package otel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultHistoryLimit        = 20
	defaultHealthProbeTimeout  = 5 * time.Second
	defaultHealthProbeInterval = 100 * time.Millisecond
	defaultHealthProbeAttempts = 10
	maxHealthzBodyBytes        = 16 * 1024
)

var (
	// ErrAuditUnavailable refuses every mutation when no audit store or mirror is wired.
	ErrAuditUnavailable = errors.New("platform otel audit store unavailable")
	// ErrCollectorWiring refuses PID-file mutations when ConfigPath is empty so
	// entrypoint digest verification cannot be bypassed.
	ErrCollectorWiring = errors.New("platform otel collector wiring invalid: PIDFile requires ConfigPath")
)

// ValidationFailedError is returned by PutConfig (or Reload) when the candidate
// collector configuration fails deterministic validation.
type ValidationFailedError struct {
	Result ValidationResult
}

func (e *ValidationFailedError) Error() string {
	if len(e.Result.Messages) > 0 {
		return "otel config validation failed: " + e.Result.Messages[0]
	}
	return "otel config validation failed"
}

// PrimaryPointer returns the JSON pointer for the first deterministic error.
func (e *ValidationFailedError) PrimaryPointer() string {
	if len(e.Result.Errors) == 0 {
		return "/config_text"
	}
	p := strings.TrimSpace(e.Result.Errors[0].Path)
	switch {
	case p == "" || p == "config_text":
		return "/config_text"
	case p == "exporter_mode":
		return "/exporter_mode"
	case p == "project_id":
		return "/project_id"
	case p == "reload_mode":
		return "/reload_mode"
	case p == "summary":
		return "/summary"
	case p == "reason":
		return "/reason"
	default:
		return "/config_text"
	}
}

// CollectorUnhealthyError is returned when a reload or restart fails post-action
// /healthz verification (failing closed instead of reporting health: ok).
type CollectorUnhealthyError struct {
	Action           string
	RolledBack       bool
	RollbackRevision string
	Detail           string
}

func (e *CollectorUnhealthyError) Error() string {
	detail := SanitizeText(e.Detail)
	if e.RolledBack {
		return fmt.Sprintf("otel collector unhealthy after %s; rolled back to %s: %s", e.Action, e.RollbackRevision, detail)
	}
	return fmt.Sprintf("otel collector unhealthy after %s: %s", e.Action, detail)
}

// AuditMirrorFunc mirrors a platform admin audit row to the central or local
// audit chain; a non-nil error aborts the mutation (fail closed).
type AuditMirrorFunc func(ctx context.Context, ev platformadmin.PlatformAdminAudit) error

// Config configures the Platform OTel Collector supervisor service.
type Config struct {
	Store               *platformadmin.Store
	MirrorAudit         AuditMirrorFunc
	ConfigPath          string
	PIDFile             string
	HealthzURL          string
	HTTPClient          *http.Client
	ReloadMode          string
	DefaultProjectID    string
	DefaultExporterMode string

	// Optional test/runtime hooks overriding signal delivery and health probing.
	// HotReloadFunc and RestartFunc must return only after the action completed.
	HotReloadFunc   func(ctx context.Context, configPath string) error
	RestartFunc     func(ctx context.Context, configPath string) error
	HealthCheckFunc func(ctx context.Context) error

	AckTimeout          time.Duration
	MutationTimeout     time.Duration
	HealthProbeTimeout  time.Duration
	HealthProbeInterval time.Duration
	HealthProbeAttempts int

	Clock  ports.Clock
	Logger *slog.Logger
}

// RevisionSummary is a secret-free summary of one persisted OTel config revision.
type RevisionSummary struct {
	ID             string     `json:"id"`
	Revision       string     `json:"revision"`
	RevisionNumber int64      `json:"revision_number"`
	Digest         string     `json:"digest"`
	Status         string     `json:"status"`
	ExporterMode   string     `json:"exporter_mode"`
	ProjectID      string     `json:"project_id"`
	Summary        string     `json:"summary"`
	CreatedBy      string     `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
	AppliedAt      *time.Time `json:"applied_at,omitempty"`
}

// ConfigSnapshot is the domain view returned by GetConfig and PutConfig.
type ConfigSnapshot struct {
	Revision       string            `json:"revision"`
	RevisionNumber int64             `json:"revision_number"`
	ConfigText     string            `json:"config_text"`
	ExporterMode   string            `json:"exporter_mode"`
	ProjectID      string            `json:"project_id"`
	ReloadMode     string            `json:"reload_mode"`
	Digest         string            `json:"digest"`
	Status         string            `json:"status"`
	Summary        string            `json:"summary"`
	Reason         string            `json:"reason,omitempty"`
	UpdatedBy      string            `json:"updated_by"`
	UpdatedAt      *time.Time        `json:"updated_at,omitempty"`
	AppliedAt      *time.Time        `json:"applied_at,omitempty"`
	AuditID        string            `json:"audit_id,omitempty"`
	Revisions      []RevisionSummary `json:"revisions,omitempty"`
}

// StatusSnapshot is the domain view returned by GetStatus, Reload, and Restart.
type StatusSnapshot struct {
	Service           string            `json:"service"`
	Health            string            `json:"health"`
	ExporterMode      string            `json:"exporter_mode"`
	ProjectID         string            `json:"project_id"`
	ReloadMode        string            `json:"reload_mode"`
	ActiveRevision    string            `json:"active_revision"`
	RevisionNumber    int64             `json:"revision_number"`
	ConfigDigest      string            `json:"config_digest"`
	LastAction        string            `json:"last_action"`
	LastActionMode    string            `json:"last_action_mode"`
	LastActionOutcome string            `json:"last_action_outcome"`
	LastActionAt      *time.Time        `json:"last_action_at,omitempty"`
	HealthCheckedAt   *time.Time        `json:"health_checked_at,omitempty"`
	RestartCount      int64             `json:"restart_count"`
	RolledBack        bool              `json:"rolled_back"`
	RollbackRevision  string            `json:"rollback_revision,omitempty"`
	AuditID           string            `json:"audit_id,omitempty"`
	Error             string            `json:"error,omitempty"`
	Revisions         []RevisionSummary `json:"revisions,omitempty"`
}

type runtimeState struct {
	lastAction        string
	lastActionMode    string
	lastActionOutcome string
	lastActionAt      *time.Time
	healthCheckedAt   *time.Time
	restartCount      int64
	rolledBack        bool
	rollbackRevision  string
	lastAuditID       string
	lastError         string
}

type diskSnapshot struct {
	bytes   []byte
	existed bool
}

type reloadSelection struct {
	candidate    ConfigSnapshot
	active       platformadmin.PlatformConfigRevision
	hasActive    bool
	watermarkOut int64
}

// Service manages Platform OpenTelemetry Collector config persistence,
// deterministic validation, atomic config writes, SIGHUP hot reload with
// supervised restart fallback, and post-action /healthz verification.
type Service struct {
	cfg    Config
	client *http.Client
	clock  ports.Clock
	logger *slog.Logger

	opMu    sync.Mutex // serializes PutConfig, Reload, and Restart (always acquired before DB tx)
	stateMu sync.RWMutex
	state   runtimeState
}

// NewService constructs a Platform OTel Collector supervisor service.
func NewService(cfg Config) *Service {
	if strings.TrimSpace(cfg.DefaultProjectID) == "" {
		if envProj := strings.TrimSpace(os.Getenv("OTEL_GCP_PROJECT_ID")); envProj != "" {
			cfg.DefaultProjectID = envProj
		} else if envProj := strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_PROJECT")); envProj != "" {
			cfg.DefaultProjectID = envProj
		} else {
			cfg.DefaultProjectID = DefaultProjectID
		}
	}
	if strings.TrimSpace(cfg.ReloadMode) == "" {
		if envMode := strings.TrimSpace(os.Getenv("OTEL_CONFIG_RELOAD_MODE")); IsValidReloadMode(envMode) {
			cfg.ReloadMode = envMode
		} else {
			cfg.ReloadMode = DefaultReloadMode
		}
	}
	if strings.TrimSpace(cfg.DefaultExporterMode) == "" {
		env := strings.ToLower(strings.TrimSpace(os.Getenv("HUGO_ENV")))
		if env == "local" || env == "test" {
			cfg.DefaultExporterMode = ExporterModeFile
		} else {
			cfg.DefaultExporterMode = ExporterModeGoogleCloud
		}
	}
	if cfg.AckTimeout <= 0 {
		cfg.AckTimeout = defaultAckTimeout
	}
	if cfg.MutationTimeout <= 0 {
		cfg.MutationTimeout = defaultMutationTimeout
	}
	if cfg.HealthProbeTimeout <= 0 {
		cfg.HealthProbeTimeout = defaultHealthProbeTimeout
	}
	if cfg.HealthProbeInterval <= 0 {
		cfg.HealthProbeInterval = defaultHealthProbeInterval
	}
	if cfg.HealthProbeAttempts <= 0 {
		cfg.HealthProbeAttempts = defaultHealthProbeAttempts
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: cfg.HealthProbeTimeout}
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	return &Service{
		cfg:    cfg,
		client: httpClient,
		clock:  clk,
		logger: logger,
		state: runtimeState{
			lastAction:        "bootstrap",
			lastActionMode:    "none",
			lastActionOutcome: "ok",
		},
	}
}

func (s *Service) validate(input ConfigInput) ValidationResult {
	if strings.TrimSpace(input.ReloadMode) == "" {
		input.ReloadMode = s.cfg.ReloadMode
	}
	if strings.TrimSpace(input.FallbackProjectID) == "" {
		input.FallbackProjectID = s.cfg.DefaultProjectID
	}
	return ValidateConfig(input)
}

func (s *Service) requireMutationWiring() error {
	if s.cfg.Store == nil && s.cfg.MirrorAudit == nil {
		return ErrAuditUnavailable
	}
	if s.cfg.PIDFile != "" && s.cfg.ConfigPath == "" {
		return ErrCollectorWiring
	}
	return nil
}

// Validate runs deterministic, pure validation without mutating any revision,
// disk file, or collector process.
func (s *Service) Validate(_ context.Context, input ConfigInput) ValidationResult {
	return s.validate(input)
}

// GetConfig returns the pending validated config (if any), otherwise the latest
// active config revision (or baseline), along with recent revision history.
func (s *Service) GetConfig(ctx context.Context) (ConfigSnapshot, error) {
	sel, err := s.selectReloadCandidate(ctx)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	revs, err := s.listRevisions(ctx, defaultHistoryLimit)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	snap := sel.candidate
	snap.Revisions = summarizeRevisions(revs)
	return snap, nil
}

// PutConfig validates input deterministically and persists a new validated
// revision in platform_config_revisions (`component = 'otel'`) with an
// immutable platform_admin_audit row (and pre-mutation audit mirror) written
// inside the same serialized transaction. Invalid configs fail with
// *ValidationFailedError without mutating state.
func (s *Service) PutConfig(ctx context.Context, actor string, input ConfigInput) (ConfigSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	actor = normalizeActor(actor)
	res := s.validate(input)
	if !res.OK {
		return ConfigSnapshot{}, &ValidationFailedError{Result: res}
	}

	if s.cfg.Store == nil {
		return ConfigSnapshot{}, ErrAuditUnavailable
	}

	summary := SanitizeText(strings.TrimSpace(input.Summary))
	if summary == "" {
		if r := strings.TrimSpace(input.Reason); r != "" {
			summary = SanitizeText(r)
		} else {
			summary = fmt.Sprintf("validated %s collector config", res.ExporterMode)
		}
	}
	reason := SanitizeText(strings.TrimSpace(input.Reason))

	var (
		created platformadmin.PlatformConfigRevision
		auditEv platformadmin.PlatformAdminAudit
	)

	err := s.cfg.Store.InSerializedTx(ctx, "platform_otel_config", func(txCtx context.Context) error {
		var err error
		auditEv, err = s.cfg.Store.Audit().Append(txCtx, platformadmin.PlatformAdminAudit{
			Actor:        actor,
			Action:       "platform.otel.config.put",
			ResourceType: "platform_otel",
			ResourceID:   platformadmin.ConfigComponentOtel,
			Outcome:      "allow",
			Reason:       reason,
			Metadata: platformadmin.JSONMap{
				"digest":        res.Digest,
				"exporter_mode": res.ExporterMode,
				"project_id":    res.ProjectID,
				"reload_mode":   res.ReloadMode,
			},
		})
		if err != nil {
			return fmt.Errorf("append otel config audit: %w", err)
		}
		if s.cfg.MirrorAudit != nil {
			if err := s.cfg.MirrorAudit(txCtx, auditEv); err != nil {
				return fmt.Errorf("mirror otel config audit: %w", err)
			}
		}

		created, err = s.cfg.Store.ConfigRevisions().AppendNext(txCtx, platformadmin.PlatformConfigRevision{
			Component:  platformadmin.ConfigComponentOtel,
			Digest:     res.Digest,
			StorageRef: s.storageRef(),
			Summary:    summary,
			Status:     "validated",
			Metadata: platformadmin.JSONMap{
				"config_text":   input.ConfigText,
				"exporter_mode": res.ExporterMode,
				"project_id":    res.ProjectID,
				"reload_mode":   res.ReloadMode,
				"reason":        reason,
				"audit_id":      auditEv.ID,
			},
			CreatedBy: actor,
		})
		if err != nil {
			return fmt.Errorf("append otel config revision: %w", err)
		}
		return nil
	})
	if err != nil {
		return ConfigSnapshot{}, err
	}

	revs, err := s.listRevisions(ctx, defaultHistoryLimit)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	snap := s.revisionToConfigSnapshot(created, revs)
	snap.AuditID = auditEv.ID
	return snap, nil
}

// GetStatus returns the current Platform OTel Collector status including a live
// /healthz probe (when configured), active revision metadata, and recent history.
func (s *Service) GetStatus(ctx context.Context) (StatusSnapshot, error) {
	active, hasActive, err := s.latestRevision(ctx, []string{"active"}, 0)
	if err != nil {
		return StatusSnapshot{}, err
	}
	revs, err := s.listRevisions(ctx, defaultHistoryLimit)
	if err != nil {
		return StatusSnapshot{}, err
	}

	var (
		activeRevID  = "otel-r0"
		activeRevNum int64
		digest       string
		exporterMode = s.cfg.DefaultExporterMode
		projectID    = s.cfg.DefaultProjectID
		reloadMode   = s.cfg.ReloadMode
	)
	if hasActive {
		activeRevID = formatRevisionID(active.Revision)
		activeRevNum = active.Revision
		digest = active.Digest
		if m := metaString(active.Metadata, "exporter_mode"); m != "" {
			exporterMode = m
		}
		if p := metaString(active.Metadata, "project_id"); p != "" {
			projectID = p
		}
		if rm := metaString(active.Metadata, "reload_mode"); IsValidReloadMode(rm) {
			reloadMode = rm
		}
	} else {
		base := s.baselineConfig()
		activeRevID = base.Revision
		activeRevNum = base.RevisionNumber
		digest = base.Digest
		exporterMode = base.ExporterMode
		projectID = base.ProjectID
		reloadMode = base.ReloadMode
	}

	health := "ok"
	healthErr := ""
	now := s.clock.Now().UTC()
	var checkedAt *time.Time

	if s.hasHealthProbe() {
		if err := s.probeHealthOnce(ctx); err != nil {
			health = "unhealthy"
			healthErr = SanitizeText(err.Error())
		}
		checkedAt = &now
	} else {
		s.stateMu.RLock()
		if s.state.lastActionOutcome == "failed" {
			health = "unhealthy"
			healthErr = s.state.lastError
		}
		checkedAt = &now
		s.stateMu.RUnlock()
	}

	s.stateMu.RLock()
	st := s.state
	s.stateMu.RUnlock()

	if healthErr == "" && st.lastError != "" && health != "ok" {
		healthErr = st.lastError
	}

	return StatusSnapshot{
		Service:           ServiceName,
		Health:            health,
		ExporterMode:      exporterMode,
		ProjectID:         projectID,
		ReloadMode:        reloadMode,
		ActiveRevision:    activeRevID,
		RevisionNumber:    activeRevNum,
		ConfigDigest:      digest,
		LastAction:        st.lastAction,
		LastActionMode:    st.lastActionMode,
		LastActionOutcome: st.lastActionOutcome,
		LastActionAt:      st.lastActionAt,
		HealthCheckedAt:   checkedAt,
		RestartCount:      st.restartCount,
		RolledBack:        st.rolledBack,
		RollbackRevision:  st.rollbackRevision,
		AuditID:           st.lastAuditID,
		Error:             healthErr,
		Revisions:         summarizeRevisions(revs),
	}, nil
}

// Reload atomically writes the latest pending validated (or active) collector
// config to disk, attempts hot reload (SIGHUP / reload hook) first, falls back
// to a supervised restart if hot reload fails or is unsupported, and verifies
// post-action /healthz before reporting health: ok.
// If /healthz remains unhealthy, Reload atomically restores the prior on-disk
// state (or removes a newly created file), re-applies and verifies recovery,
// records a rolled_back/failed revision & error audit row, and returns
// *CollectorUnhealthyError (fail closed).
func (s *Service) Reload(ctx context.Context, actor, reason string) (StatusSnapshot, error) {
	return s.reload(ctx, actor, reason, nil)
}

func (s *Service) reload(ctx context.Context, actor, reason string, extra platformadmin.JSONMap) (StatusSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	actor = normalizeActor(actor)
	reason = SanitizeText(strings.TrimSpace(reason))

	if err := s.requireMutationWiring(); err != nil {
		return StatusSnapshot{}, err
	}

	sel, err := s.selectReloadCandidate(ctx)
	if err != nil {
		return StatusSnapshot{}, err
	}
	cand := sel.candidate

	// Re-validate candidate deterministically before auditing or touching disk/process.
	valRes := s.validate(ConfigInput{
		ConfigText:   cand.ConfigText,
		ExporterMode: cand.ExporterMode,
		ProjectID:    cand.ProjectID,
		ReloadMode:   cand.ReloadMode,
	})
	if !valRes.OK {
		return StatusSnapshot{}, &ValidationFailedError{Result: valRes}
	}

	reloadMode := cand.ReloadMode
	if !IsValidReloadMode(reloadMode) {
		reloadMode = s.cfg.ReloadMode
	}

	// Record immutable audit (+ mirror) BEFORE touching disk or signalling collector.
	auditID, err := s.appendAudit(ctx, actor, "platform.otel.reload", cand.Revision, mergeMeta(platformadmin.JSONMap{
		"digest":        valRes.Digest,
		"exporter_mode": valRes.ExporterMode,
		"project_id":    valRes.ProjectID,
		"reload_mode":   reloadMode,
		"reason":        reason,
	}, extra))
	if err != nil {
		return StatusSnapshot{}, err
	}

	// The collector may mutate from here on; detach from caller cancellation so
	// forward verification and rollback always run to completion within MutationTimeout.
	mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cfg.MutationTimeout)
	defer cancel()

	prior, err := s.snapshotDisk()
	wroteDisk := false
	if err == nil {
		err = s.writeDisk(cand.ConfigText)
		if err == nil && s.cfg.ConfigPath != "" {
			wroteDisk = true
		}
	}

	var (
		mode     string
		restarts int64
	)
	if err == nil {
		mode, restarts, err = s.applyAndVerify(mctx, reloadMode, valRes.Digest)
	}
	if err != nil {
		return s.failReload(ctx, actor, auditID, sel, valRes, reloadMode, mode, restarts, prior, wroteDisk, extra, err)
	}

	now := s.clock.Now().UTC()
	var activeRev platformadmin.PlatformConfigRevision
	if s.cfg.Store != nil {
		applied := now
		activeRev, err = s.cfg.Store.ConfigRevisions().AppendNext(mctx, platformadmin.PlatformConfigRevision{
			Component:  platformadmin.ConfigComponentOtel,
			Digest:     valRes.Digest,
			StorageRef: s.storageRef(),
			Summary:    fmt.Sprintf("applied %s collector config via %s", valRes.ExporterMode, mode),
			Status:     "active",
			Metadata: platformadmin.JSONMap{
				"config_text":           cand.ConfigText,
				"exporter_mode":         valRes.ExporterMode,
				"project_id":            valRes.ProjectID,
				"reload_mode":           reloadMode,
				"applied_from_revision": cand.Revision,
				"processed_through":     strconv.FormatInt(sel.watermarkOut, 10),
				"last_action":           "reload",
				"last_action_mode":      mode,
				"audit_id":              auditID,
			},
			CreatedBy: actor,
			AppliedAt: &applied,
		})
		if err != nil {
			return StatusSnapshot{}, fmt.Errorf("record active otel revision: %w", err)
		}
	}

	s.stateMu.Lock()
	s.state.lastAction = "reload"
	s.state.lastActionMode = mode
	s.state.lastActionOutcome = "ok"
	s.state.lastActionAt = &now
	s.state.healthCheckedAt = &now
	s.state.restartCount += restarts
	s.state.rolledBack = false
	s.state.rollbackRevision = ""
	s.state.lastAuditID = auditID
	s.state.lastError = ""
	restartCount := s.state.restartCount
	s.stateMu.Unlock()

	updatedRevs, err := s.listRevisions(mctx, defaultHistoryLimit)
	if err != nil {
		return StatusSnapshot{}, err
	}

	activeID := cand.Revision
	activeNum := cand.RevisionNumber
	if activeRev.Revision > 0 {
		activeID = formatRevisionID(activeRev.Revision)
		activeNum = activeRev.Revision
	}

	return StatusSnapshot{
		Service:           ServiceName,
		Health:            "ok",
		ExporterMode:      valRes.ExporterMode,
		ProjectID:         valRes.ProjectID,
		ReloadMode:        reloadMode,
		ActiveRevision:    activeID,
		RevisionNumber:    activeNum,
		ConfigDigest:      valRes.Digest,
		LastAction:        "reload",
		LastActionMode:    mode,
		LastActionOutcome: "ok",
		LastActionAt:      &now,
		HealthCheckedAt:   &now,
		RestartCount:      restartCount,
		RolledBack:        false,
		AuditID:           auditID,
		Revisions:         summarizeRevisions(updatedRevs),
	}, nil
}

func (s *Service) failReload(
	parent context.Context,
	actor, auditID string,
	sel reloadSelection,
	valRes ValidationResult,
	reloadMode, actionMode string,
	restarts int64,
	prior diskSnapshot,
	wroteDisk bool,
	extra platformadmin.JSONMap,
	cause error,
) (StatusSnapshot, error) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(parent), s.cfg.MutationTimeout)
	defer cancel()

	var (
		rolledBack bool
		rbRestarts int64
		rbErr      error
	)
	if wroteDisk {
		rolledBack, rbRestarts, rbErr = s.rollbackDisk(rctx, prior)
		restarts += rbRestarts
	}

	outcome := "failed"
	if rolledBack {
		outcome = "rolled_back"
	}
	rollbackRev := ""
	if rolledBack {
		rollbackRev = "otel-r0"
		if sel.hasActive {
			rollbackRev = formatRevisionID(sel.active.Revision)
		}
	}

	detail := SanitizeText(cause.Error())
	if rbErr != nil {
		detail += "; rollback: " + SanitizeText(rbErr.Error())
	}

	var revErr error
	if s.cfg.Store != nil {
		rbSummary := fmt.Sprintf("reload failed after post-action /healthz check (%s)", outcome)
		_, revErr = s.cfg.Store.ConfigRevisions().AppendNext(rctx, platformadmin.PlatformConfigRevision{
			Component:  platformadmin.ConfigComponentOtel,
			Digest:     valRes.Digest,
			StorageRef: s.storageRef(),
			Summary:    rbSummary,
			Status:     outcome,
			Metadata: platformadmin.JSONMap{
				"config_text":           sel.candidate.ConfigText,
				"exporter_mode":         valRes.ExporterMode,
				"project_id":            valRes.ProjectID,
				"reload_mode":           reloadMode,
				"applied_from_revision": sel.candidate.Revision,
				"processed_through":     strconv.FormatInt(sel.watermarkOut, 10),
				"last_action":           "reload",
				"last_action_mode":      actionMode,
				"outcome":               outcome,
				"rollback_revision":     rollbackRev,
				"error":                 detail,
				"audit_id":              auditID,
			},
			CreatedBy: actor,
		})
	}

	_, audErr := s.appendAudit(rctx, actor, "platform.otel.reload."+outcome, sel.candidate.Revision, mergeMeta(platformadmin.JSONMap{
		"digest":            valRes.Digest,
		"rollback_revision": rollbackRev,
		"error":             detail,
		"audit_id":          auditID,
	}, extra))

	now := s.clock.Now().UTC()
	s.stateMu.Lock()
	s.state.lastAction = "reload"
	s.state.lastActionMode = actionMode
	s.state.lastActionOutcome = outcome
	s.state.lastActionAt = &now
	s.state.healthCheckedAt = &now
	s.state.restartCount += restarts
	s.state.rolledBack = rolledBack
	s.state.rollbackRevision = rollbackRev
	s.state.lastAuditID = auditID
	s.state.lastError = detail
	s.stateMu.Unlock()

	return StatusSnapshot{}, errors.Join(
		&CollectorUnhealthyError{
			Action:           "reload",
			RolledBack:       rolledBack,
			RollbackRevision: rollbackRev,
			Detail:           detail,
		},
		revErr,
		audErr,
	)
}

// rollbackDisk restores exactly what was on disk before the write (removing a
// file that did not exist) and re-applies it; recovery always allows a restart.
func (s *Service) rollbackDisk(ctx context.Context, prior diskSnapshot) (bool, int64, error) {
	if s.cfg.ConfigPath == "" {
		return false, 0, errors.New("no collector config path to restore")
	}
	expect := ""
	if prior.existed {
		if err := WriteConfigAtomic(s.cfg.ConfigPath, prior.bytes, 0o640); err != nil {
			return false, 0, err
		}
		expect = ConfigDigest(string(prior.bytes))
	} else if err := os.Remove(s.cfg.ConfigPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, 0, err
	}
	_, restarts, err := s.applyAndVerify(ctx, ReloadModeSighupThenRestart, expect)
	return err == nil, restarts, err
}

// Restart performs a supervised restart of the Platform OpenTelemetry Collector,
// records an immutable audit event before restart, and verifies post-action
// /healthz before reporting health: ok. Fails closed if unhealthy.
func (s *Service) Restart(ctx context.Context, actor, reason string) (StatusSnapshot, error) {
	return s.restart(ctx, actor, reason, nil)
}

func (s *Service) restart(ctx context.Context, actor, reason string, extra platformadmin.JSONMap) (StatusSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	actor = normalizeActor(actor)
	reason = SanitizeText(strings.TrimSpace(reason))

	if err := s.requireMutationWiring(); err != nil {
		return StatusSnapshot{}, err
	}

	active, hasActive, err := s.latestRevision(ctx, []string{"active"}, 0)
	if err != nil {
		return StatusSnapshot{}, err
	}
	revs, err := s.listRevisions(ctx, defaultHistoryLimit)
	if err != nil {
		return StatusSnapshot{}, err
	}

	activeID := "otel-r0"
	var activeNum int64
	digest := ""
	exporterMode := s.cfg.DefaultExporterMode
	projectID := s.cfg.DefaultProjectID
	if hasActive {
		activeID = formatRevisionID(active.Revision)
		activeNum = active.Revision
		digest = active.Digest
		if m := metaString(active.Metadata, "exporter_mode"); m != "" {
			exporterMode = m
		}
		if p := metaString(active.Metadata, "project_id"); p != "" {
			projectID = p
		}
	} else {
		base := s.baselineConfig()
		activeID = base.Revision
		activeNum = base.RevisionNumber
		digest = base.Digest
		exporterMode = base.ExporterMode
		projectID = base.ProjectID
	}

	auditID, err := s.appendAudit(ctx, actor, "platform.otel.restart", activeID, mergeMeta(platformadmin.JSONMap{
		"digest":        digest,
		"exporter_mode": exporterMode,
		"project_id":    projectID,
		"reason":        reason,
	}, extra))
	if err != nil {
		return StatusSnapshot{}, err
	}

	mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cfg.MutationTimeout)
	defer cancel()

	// Restart passes expectDigest="" because the running file may legitimately be
	// the baked base config when no runtime override has been written yet.
	restartErr := s.invokeRestart(mctx, "")
	var healthErr error
	if restartErr == nil {
		healthErr = s.verifyHealthzAfterAction(mctx)
	} else {
		healthErr = restartErr
	}

	now := s.clock.Now().UTC()

	if healthErr != nil {
		sanitizedDetail := SanitizeText(healthErr.Error())
		_, audErr := s.appendAudit(mctx, actor, "platform.otel.restart.failed", activeID, mergeMeta(platformadmin.JSONMap{
			"error":    sanitizedDetail,
			"audit_id": auditID,
		}, extra))

		s.stateMu.Lock()
		s.state.lastAction = "restart"
		s.state.lastActionMode = actionModeRestart
		s.state.lastActionOutcome = "failed"
		s.state.lastActionAt = &now
		s.state.healthCheckedAt = &now
		s.state.restartCount++
		s.state.rolledBack = false
		s.state.rollbackRevision = ""
		s.state.lastAuditID = auditID
		s.state.lastError = sanitizedDetail
		s.stateMu.Unlock()

		return StatusSnapshot{}, errors.Join(
			&CollectorUnhealthyError{
				Action: "restart",
				Detail: sanitizedDetail,
			},
			audErr,
		)
	}

	s.stateMu.Lock()
	s.state.lastAction = "restart"
	s.state.lastActionMode = actionModeRestart
	s.state.lastActionOutcome = "ok"
	s.state.lastActionAt = &now
	s.state.healthCheckedAt = &now
	s.state.restartCount++
	s.state.rolledBack = false
	s.state.rollbackRevision = ""
	s.state.lastAuditID = auditID
	s.state.lastError = ""
	restartCount := s.state.restartCount
	s.stateMu.Unlock()

	return StatusSnapshot{
		Service:           ServiceName,
		Health:            "ok",
		ExporterMode:      exporterMode,
		ProjectID:         projectID,
		ReloadMode:        actionModeRestart,
		ActiveRevision:    activeID,
		RevisionNumber:    activeNum,
		ConfigDigest:      digest,
		LastAction:        "restart",
		LastActionMode:    actionModeRestart,
		LastActionOutcome: "ok",
		LastActionAt:      &now,
		HealthCheckedAt:   &now,
		RestartCount:      restartCount,
		RolledBack:        false,
		AuditID:           auditID,
		Revisions:         summarizeRevisions(revs),
	}, nil
}

func (s *Service) snapshotDisk() (diskSnapshot, error) {
	if s.cfg.ConfigPath == "" {
		return diskSnapshot{}, nil
	}
	b, ok, err := ReadConfigFile(s.cfg.ConfigPath)
	if err != nil {
		return diskSnapshot{}, fmt.Errorf("read prior otel config before reload: %w", err)
	}
	return diskSnapshot{bytes: b, existed: ok}, nil
}

func (s *Service) writeDisk(configText string) error {
	if s.cfg.ConfigPath == "" {
		return nil
	}
	if err := WriteConfigAtomic(s.cfg.ConfigPath, []byte(configText), 0o640); err != nil {
		return fmt.Errorf("atomic write otel config: %w", err)
	}
	return nil
}

func (s *Service) usesEntrypointProtocol() bool {
	return s.cfg.PIDFile != "" && s.cfg.HotReloadFunc == nil && s.cfg.RestartFunc == nil
}

func (s *Service) executeReloadOrRestart(ctx context.Context, reloadMode, expectDigest string) (string, int64, error) {
	if s.usesEntrypointProtocol() {
		action, mode := collectorActionReload, actionModeSighup
		if reloadMode == ReloadModeRestartOnly {
			action, mode = collectorActionRestart, actionModeRestart
		}
		ack, err := s.requestCollectorAction(ctx, action, reloadMode, expectDigest)
		if ack.Mode != "" {
			mode = ack.Mode
		}
		var restarts int64
		if mode == actionModeRestart {
			restarts = 1
		}
		return mode, restarts, err
	}

	if reloadMode == ReloadModeRestartOnly {
		if rErr := s.invokeRestart(ctx, expectDigest); rErr != nil {
			return actionModeRestart, 1, rErr
		}
		return actionModeRestart, 1, nil
	}

	hotErr := s.invokeHotReload(ctx)
	if hotErr == nil {
		return actionModeSighup, 0, nil
	}
	if reloadMode == ReloadModeSighupOnly {
		return actionModeSighup, 0, hotErr
	}

	s.logger.Warn("otel hot reload failed or unsupported; falling back to supervised restart",
		"service", ServiceName,
		"reason", SanitizeText(hotErr.Error()),
	)
	if rErr := s.invokeRestart(ctx, expectDigest); rErr != nil {
		return actionModeRestart, 1, rErr
	}
	return actionModeRestart, 1, nil
}

func (s *Service) invokeHotReload(ctx context.Context) error {
	if s.cfg.HotReloadFunc != nil {
		return s.cfg.HotReloadFunc(ctx, s.cfg.ConfigPath)
	}
	if s.cfg.RestartFunc != nil {
		return ErrReloadUnsupported
	}
	// Control-plane-only mode (no external collector PID or hook wired).
	return nil
}

func (s *Service) invokeRestart(ctx context.Context, expectDigest string) error {
	switch {
	case s.cfg.RestartFunc != nil:
		return s.cfg.RestartFunc(ctx, s.cfg.ConfigPath)
	case s.cfg.PIDFile != "":
		_, err := s.requestCollectorAction(ctx, collectorActionRestart, ReloadModeRestartOnly, expectDigest)
		return err
	default:
		return nil
	}
}

// applyAndVerify performs one reload/restart and its post-action /healthz check;
// under sighup_then_restart an unhealthy hot reload gets exactly one supervised restart.
func (s *Service) applyAndVerify(ctx context.Context, reloadMode, expectDigest string) (string, int64, error) {
	mode, restarts, err := s.executeReloadOrRestart(ctx, reloadMode, expectDigest)
	if err == nil {
		err = s.verifyHealthzAfterAction(ctx)
	}
	if err != nil && mode == actionModeSighup && reloadMode == ReloadModeSighupThenRestart && s.hasRestartMechanism() {
		s.logger.Warn("otel collector unhealthy after SIGHUP; attempting supervised restart fallback",
			"service", ServiceName,
		)
		mode = actionModeRestart
		restarts++
		if err = s.invokeRestart(ctx, expectDigest); err == nil {
			err = s.verifyHealthzAfterAction(ctx)
		}
	}
	return mode, restarts, err
}

func (s *Service) hasRestartMechanism() bool {
	return s.cfg.RestartFunc != nil || s.cfg.PIDFile != ""
}

func (s *Service) hasHealthProbe() bool {
	return s.cfg.HealthCheckFunc != nil || strings.TrimSpace(s.cfg.HealthzURL) != ""
}

func (s *Service) verifyHealthzAfterAction(ctx context.Context) error {
	if !s.hasHealthProbe() {
		return nil
	}
	deadline := time.Now().Add(s.cfg.HealthProbeTimeout)
	var lastErr error
	for attempt := 0; attempt < s.cfg.HealthProbeAttempts; attempt++ {
		if err := s.probeHealthOnce(ctx); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) || attempt+1 >= s.cfg.HealthProbeAttempts {
			break
		}
		timer := time.NewTimer(s.cfg.HealthProbeInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	if lastErr == nil {
		lastErr = errors.New("collector /healthz check did not pass")
	}
	return lastErr
}

func (s *Service) probeHealthOnce(ctx context.Context) error {
	if s.cfg.HealthCheckFunc != nil {
		return s.cfg.HealthCheckFunc(ctx)
	}
	url := strings.TrimSpace(s.cfg.HealthzURL)
	if url == "" {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, s.cfg.HealthProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build collector healthz request: %w", err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("collector healthz request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxHealthzBodyBytes))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("collector /healthz returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Service string `json:"service"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("collector /healthz returned non-JSON body")
	}
	status := strings.ToLower(strings.TrimSpace(payload.Status))
	if status != "ok" && status != "server available" {
		return fmt.Errorf("collector /healthz reported unhealthy status %q", payload.Status)
	}
	if payload.Service != "" && payload.Service != ServiceName {
		return fmt.Errorf("collector /healthz service mismatch %q", payload.Service)
	}
	return nil
}

func (s *Service) latestRevision(ctx context.Context, statuses []string, afterRevision int64) (platformadmin.PlatformConfigRevision, bool, error) {
	if s.cfg.Store == nil {
		return platformadmin.PlatformConfigRevision{}, false, nil
	}
	var rows []platformadmin.PlatformConfigRevision
	q := s.cfg.Store.TxDB(ctx).
		Where("component = ? AND status IN ?", platformadmin.ConfigComponentOtel, statuses)
	if afterRevision > 0 {
		q = q.Where("revision > ?", afterRevision)
	}
	if err := q.Order("revision DESC").Limit(1).Find(&rows).Error; err != nil {
		return platformadmin.PlatformConfigRevision{}, false, fmt.Errorf("lookup otel revision: %w", err)
	}
	if len(rows) == 0 {
		return platformadmin.PlatformConfigRevision{}, false, nil
	}
	return rows[0], true, nil
}

// processedThrough returns the newest validated revision a terminal row has
// consumed; legacy rows without the metadata key count as consumed through
// their own revision number. An explicit "0" watermark (written by a baseline
// reload before any validated revision existed) returns 0 rather than r.Revision.
func processedThrough(r platformadmin.PlatformConfigRevision) int64 {
	if r.Metadata != nil {
		if raw, ok := r.Metadata["processed_through"]; ok {
			if s, ok := raw.(string); ok {
				if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && n >= 0 {
					return n
				}
			}
		}
	}
	return r.Revision
}

func (s *Service) selectReloadCandidate(ctx context.Context) (reloadSelection, error) {
	var (
		sel       reloadSelection
		watermark int64
	)
	if term, ok, err := s.latestRevision(ctx, []string{"active", "rolled_back", "failed"}, 0); err != nil {
		return sel, err
	} else if ok {
		watermark = processedThrough(term)
	}
	pending, hasPending, err := s.latestRevision(ctx, []string{"validated"}, watermark)
	if err != nil {
		return sel, err
	}
	sel.active, sel.hasActive, err = s.latestRevision(ctx, []string{"active"}, 0)
	if err != nil {
		return sel, err
	}
	sel.watermarkOut = watermark
	switch {
	case hasPending:
		sel.candidate = s.revisionToConfigSnapshot(pending, nil)
		sel.watermarkOut = pending.Revision
	case sel.hasActive:
		sel.candidate = s.revisionToConfigSnapshot(sel.active, nil)
	default:
		sel.candidate = s.baselineConfig()
	}
	return sel, nil
}

func (s *Service) listRevisions(ctx context.Context, limit int) ([]platformadmin.PlatformConfigRevision, error) {
	if s.cfg.Store == nil {
		return nil, nil
	}
	revs, err := s.cfg.Store.ConfigRevisions().ListByComponent(ctx, platformadmin.ConfigComponentOtel, limit)
	if err != nil {
		return nil, fmt.Errorf("list otel config revisions: %w", err)
	}
	return revs, nil
}

func (s *Service) appendAudit(ctx context.Context, actor, action, target string, meta platformadmin.JSONMap) (string, error) {
	outcome := "allow"
	if strings.HasSuffix(action, ".failed") || strings.HasSuffix(action, ".rolled_back") {
		outcome = "error"
	}
	reason, _ := meta["reason"].(string)

	if s.cfg.Store == nil {
		if s.cfg.MirrorAudit == nil {
			return "", ErrAuditUnavailable
		}
		ev := platformadmin.PlatformAdminAudit{
			ID:           platformadmin.NewULID(s.clock),
			At:           s.clock.Now().UTC(),
			Actor:        actor,
			Action:       action,
			ResourceType: "platform_otel",
			ResourceID:   target,
			Outcome:      outcome,
			Reason:       SanitizeText(reason),
			Metadata:     meta,
		}
		if err := s.cfg.MirrorAudit(ctx, ev); err != nil {
			return "", fmt.Errorf("mirror platform otel audit (%s): %w", action, err)
		}
		return ev.ID, nil
	}

	var id string
	err := s.cfg.Store.InSerializedTx(ctx, "platform_otel_audit", func(txCtx context.Context) error {
		ev, err := s.cfg.Store.Audit().Append(txCtx, platformadmin.PlatformAdminAudit{
			Actor:        actor,
			Action:       action,
			ResourceType: "platform_otel",
			ResourceID:   target,
			Outcome:      outcome,
			Reason:       SanitizeText(reason),
			Metadata:     meta,
		})
		if err != nil {
			return err
		}
		if s.cfg.MirrorAudit != nil {
			if err := s.cfg.MirrorAudit(txCtx, ev); err != nil {
				return fmt.Errorf("mirror platform otel audit: %w", err)
			}
		}
		id = ev.ID
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("append platform otel audit (%s): %w", action, err)
	}
	return id, nil
}

func (s *Service) storageRef() string {
	if s.cfg.ConfigPath != "" {
		return s.cfg.ConfigPath
	}
	return "db://platform_config_revisions/otel"
}

func (s *Service) baselineConfig() ConfigSnapshot {
	mode := s.cfg.DefaultExporterMode
	projectID := s.cfg.DefaultProjectID
	var text string
	if s.cfg.ConfigPath != "" {
		if b, ok, err := ReadConfigFile(s.cfg.ConfigPath); err == nil && ok && len(strings.TrimSpace(string(b))) > 0 {
			text = string(b)
		}
	}
	if text == "" {
		if mode == ExporterModeFile {
			text = DefaultLocalConfigYAML()
		} else {
			mode = ExporterModeGoogleCloud
			text = DefaultCloudConfigYAML(projectID)
		}
	}
	val := s.validate(ConfigInput{
		ConfigText:   text,
		ExporterMode: mode,
		ProjectID:    projectID,
		ReloadMode:   s.cfg.ReloadMode,
	})
	if val.ExporterMode != "" {
		mode = val.ExporterMode
	}
	if val.ProjectID != "" {
		projectID = val.ProjectID
	}
	now := s.clock.Now().UTC()
	return ConfigSnapshot{
		Revision:       "otel-r0",
		RevisionNumber: 0,
		ConfigText:     text,
		ExporterMode:   mode,
		ProjectID:      projectID,
		ReloadMode:     s.cfg.ReloadMode,
		Digest:         ConfigDigest(text),
		Status:         "active",
		Summary:        "default platform collector configuration",
		UpdatedBy:      "system",
		UpdatedAt:      &now,
		AppliedAt:      &now,
	}
}

func (s *Service) revisionToConfigSnapshot(rev platformadmin.PlatformConfigRevision, history []platformadmin.PlatformConfigRevision) ConfigSnapshot {
	cfgText := metaString(rev.Metadata, "config_text")
	exporterMode := metaString(rev.Metadata, "exporter_mode")
	projectID := metaString(rev.Metadata, "project_id")
	reloadMode := metaString(rev.Metadata, "reload_mode")
	if exporterMode == "" {
		exporterMode = s.cfg.DefaultExporterMode
	}
	if projectID == "" && exporterMode == ExporterModeGoogleCloud {
		projectID = s.cfg.DefaultProjectID
	}
	if !IsValidReloadMode(reloadMode) {
		reloadMode = s.cfg.ReloadMode
	}
	if cfgText == "" {
		if exporterMode == ExporterModeFile {
			cfgText = DefaultLocalConfigYAML()
		} else {
			cfgText = DefaultCloudConfigYAML(projectID)
		}
	}
	createdAt := rev.CreatedAt.UTC()
	return ConfigSnapshot{
		Revision:       formatRevisionID(rev.Revision),
		RevisionNumber: rev.Revision,
		ConfigText:     cfgText,
		ExporterMode:   exporterMode,
		ProjectID:      projectID,
		ReloadMode:     reloadMode,
		Digest:         rev.Digest,
		Status:         rev.Status,
		Summary:        SanitizeText(rev.Summary),
		Reason:         SanitizeText(metaString(rev.Metadata, "reason")),
		UpdatedBy:      rev.CreatedBy,
		UpdatedAt:      &createdAt,
		AppliedAt:      rev.AppliedAt,
		AuditID:        metaString(rev.Metadata, "audit_id"),
		Revisions:      summarizeRevisions(history),
	}
}

func summarizeRevisions(revs []platformadmin.PlatformConfigRevision) []RevisionSummary {
	if len(revs) == 0 {
		return nil
	}
	out := make([]RevisionSummary, 0, len(revs))
	for _, r := range revs {
		out = append(out, RevisionSummary{
			ID:             r.ID,
			Revision:       formatRevisionID(r.Revision),
			RevisionNumber: r.Revision,
			Digest:         r.Digest,
			Status:         r.Status,
			ExporterMode:   metaString(r.Metadata, "exporter_mode"),
			ProjectID:      metaString(r.Metadata, "project_id"),
			Summary:        SanitizeText(r.Summary),
			CreatedBy:      r.CreatedBy,
			CreatedAt:      r.CreatedAt.UTC(),
			AppliedAt:      r.AppliedAt,
		})
	}
	return out
}

func mergeMeta(base, extra platformadmin.JSONMap) platformadmin.JSONMap {
	if len(extra) == 0 {
		return base
	}
	if base == nil {
		base = platformadmin.JSONMap{}
	}
	for k, v := range extra {
		base[k] = v
	}
	return base
}

func formatRevisionID(num int64) string {
	return fmt.Sprintf("otel-r%d", num)
}

func metaString(m platformadmin.JSONMap, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func normalizeActor(actor string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return "platform:operator"
	}
	return actor
}

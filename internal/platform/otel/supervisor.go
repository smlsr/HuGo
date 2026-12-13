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

// ValidationFailedError is returned by PutConfig when the candidate collector
// configuration fails deterministic validation.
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

// AuditMirrorFunc mirrors platform admin audit events to the central audit sink.
type AuditMirrorFunc func(ctx context.Context, actor, action, target string, meta map[string]any)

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
	HotReloadFunc   func(ctx context.Context, configPath string) error
	RestartFunc     func(ctx context.Context, configPath string) error
	HealthCheckFunc func(ctx context.Context) error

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

// Service manages Platform OpenTelemetry Collector config persistence,
// deterministic validation, atomic config writes, SIGHUP hot reload with
// supervised restart fallback, and post-action /healthz verification.
type Service struct {
	cfg    Config
	client *http.Client
	clock  ports.Clock
	logger *slog.Logger

	opMu    sync.Mutex // serializes disk write + reload/restart + rollback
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

// Validate runs deterministic, pure validation without mutating any revision,
// disk file, or collector process.
func (s *Service) Validate(_ context.Context, input ConfigInput) ValidationResult {
	if strings.TrimSpace(input.ProjectID) == "" && strings.EqualFold(strings.TrimSpace(input.ExporterMode), ExporterModeGoogleCloud) {
		input.ProjectID = s.cfg.DefaultProjectID
	}
	return ValidateConfig(input)
}

// GetConfig returns the latest persisted OTel collector config revision and
// revision history. If no revision has been persisted yet, returns a safe
// baseline configuration reflecting the environment defaults.
func (s *Service) GetConfig(ctx context.Context) (ConfigSnapshot, error) {
	revs, err := s.listRevisions(ctx, defaultHistoryLimit)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	if len(revs) == 0 {
		return s.baselineConfig(), nil
	}
	latest := revs[0]
	return s.revisionToConfigSnapshot(latest, revs), nil
}

// PutConfig validates input deterministically and persists a new validated
// revision in platform_config_revisions (`component = 'otel'`) with an
// immutable platform_admin_audit row written before persistence.
// Invalid configs fail with *ValidationFailedError without mutating state.
func (s *Service) PutConfig(ctx context.Context, actor string, input ConfigInput) (ConfigSnapshot, error) {
	actor = normalizeActor(actor)
	if strings.TrimSpace(input.ReloadMode) == "" {
		input.ReloadMode = s.cfg.ReloadMode
	}
	res := ValidateConfig(input)
	if !res.OK {
		return ConfigSnapshot{}, &ValidationFailedError{Result: res}
	}
	if res.ExporterMode == ExporterModeGoogleCloud && res.ProjectID == "" {
		res.ProjectID = s.cfg.DefaultProjectID
	}

	if s.cfg.Store == nil {
		return ConfigSnapshot{}, errors.New("platform admin store is not configured")
	}

	summary := strings.TrimSpace(input.Summary)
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

		storageRef := s.cfg.ConfigPath
		if storageRef == "" {
			storageRef = "db://platform_config_revisions/otel"
		}

		created, err = s.cfg.Store.ConfigRevisions().AppendNext(txCtx, platformadmin.PlatformConfigRevision{
			Component:  platformadmin.ConfigComponentOtel,
			Digest:     res.Digest,
			StorageRef: storageRef,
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

	s.mirrorAudit(ctx, actor, "platform.otel.config.put", formatRevisionID(created.Revision), map[string]any{
		"audit_id":      auditEv.ID,
		"digest":        res.Digest,
		"exporter_mode": res.ExporterMode,
		"project_id":    res.ProjectID,
	})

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
	revs, err := s.listRevisions(ctx, defaultHistoryLimit)
	if err != nil {
		return StatusSnapshot{}, err
	}

	active, hasActive := findLatestByStatus(revs, "active")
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

// Reload atomically writes the latest validated (or active) collector config to
// disk, attempts hot reload (SIGHUP / reload hook) first, falls back to a
// supervised restart if hot reload fails or is unsupported, and verifies
// post-action /healthz before reporting health: ok.
// If /healthz remains unhealthy, Reload atomically restores the prior known-good
// configuration, records a rolled_back/failed revision & audit row, and returns
// *CollectorUnhealthyError (fail closed).
func (s *Service) Reload(ctx context.Context, actor, reason string) (StatusSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	actor = normalizeActor(actor)
	reason = SanitizeText(strings.TrimSpace(reason))

	revs, err := s.listRevisions(ctx, defaultHistoryLimit)
	if err != nil {
		return StatusSnapshot{}, err
	}

	priorActive, hasPriorActive := findLatestByStatus(revs, "active")

	var candidate ConfigSnapshot
	if len(revs) > 0 && revs[0].Status == "validated" {
		candidate = s.revisionToConfigSnapshot(revs[0], revs)
	} else if hasPriorActive {
		candidate = s.revisionToConfigSnapshot(priorActive, revs)
	} else {
		candidate = s.baselineConfig()
	}

	// Re-validate candidate deterministically before touching disk or process.
	valRes := ValidateConfig(ConfigInput{
		ConfigText:   candidate.ConfigText,
		ExporterMode: candidate.ExporterMode,
		ProjectID:    candidate.ProjectID,
		ReloadMode:   candidate.ReloadMode,
	})
	if !valRes.OK {
		return StatusSnapshot{}, &ValidationFailedError{Result: valRes}
	}

	reloadMode := candidate.ReloadMode
	if !IsValidReloadMode(reloadMode) {
		reloadMode = s.cfg.ReloadMode
	}

	// Record immutable audit BEFORE touching disk or signalling collector.
	auditID, err := s.appendAudit(ctx, actor, "platform.otel.reload", candidate.Revision, platformadmin.JSONMap{
		"digest":        valRes.Digest,
		"exporter_mode": valRes.ExporterMode,
		"project_id":    valRes.ProjectID,
		"reload_mode":   reloadMode,
		"reason":        reason,
	})
	if err != nil {
		return StatusSnapshot{}, err
	}

	// Snapshot prior on-disk config bytes so we can atomically roll back on failure.
	var (
		priorBytes     []byte
		hasPriorOnDisk bool
	)
	if s.cfg.ConfigPath != "" {
		priorBytes, hasPriorOnDisk, err = ReadConfigFile(s.cfg.ConfigPath)
		if err != nil {
			return StatusSnapshot{}, fmt.Errorf("read prior otel config before reload: %w", err)
		}
		if !hasPriorOnDisk && hasPriorActive {
			if prevText := metaString(priorActive.Metadata, "config_text"); prevText != "" {
				priorBytes = []byte(prevText)
				hasPriorOnDisk = true
			}
		}
		if err := WriteConfigAtomic(s.cfg.ConfigPath, []byte(candidate.ConfigText), 0o640); err != nil {
			return StatusSnapshot{}, fmt.Errorf("atomic write otel config: %w", err)
		}
	}

	// Attempt hot reload first, falling back to supervised restart when unsupported/failed.
	actionMode, restartDelta, actionErr := s.executeReloadOrRestart(ctx, reloadMode)

	// Mandatory post-action /healthz verification before reporting health: ok.
	var healthErr error
	if actionErr == nil {
		healthErr = s.verifyHealthzAfterAction(ctx)
	} else {
		healthErr = actionErr
	}

	now := s.clock.Now().UTC()

	// If hot reload ran and post-action /healthz failed under sighup_then_restart,
	// try one supervised restart fallback before declaring failure & rolling back.
	if healthErr != nil && actionMode == "sighup" && reloadMode == ReloadModeSighupThenRestart && s.hasRestartMechanism() {
		s.logger.Warn("otel collector unhealthy after SIGHUP; attempting supervised restart fallback",
			"service", ServiceName,
			"revision", candidate.Revision,
		)
		if restartErr := s.invokeRestart(ctx); restartErr == nil {
			restartDelta++
			actionMode = "supervised_restart"
			healthErr = s.verifyHealthzAfterAction(ctx)
		} else {
			restartDelta++
			actionMode = "supervised_restart"
			healthErr = restartErr
		}
	}

	if healthErr != nil {
		// Fail closed: roll back disk config to prior known-good bytes if available.
		rolledBack := false
		rollbackRev := ""
		if hasPriorActive {
			rollbackRev = formatRevisionID(priorActive.Revision)
		}
		if s.cfg.ConfigPath != "" && hasPriorOnDisk {
			if rbErr := WriteConfigAtomic(s.cfg.ConfigPath, priorBytes, 0o640); rbErr == nil {
				rolledBack = true
				_, _, _ = s.executeReloadOrRestart(ctx, reloadMode)
				_ = s.verifyHealthzAfterAction(ctx)
			}
		} else if hasPriorActive {
			rolledBack = true
		}

		outcome := "failed"
		revStatus := "failed"
		if rolledBack {
			outcome = "rolled_back"
			revStatus = "rolled_back"
		}
		sanitizedDetail := SanitizeText(healthErr.Error())

		if s.cfg.Store != nil {
			rbSummary := fmt.Sprintf("reload failed after post-action /healthz check (%s)", outcome)
			_, _ = s.cfg.Store.ConfigRevisions().AppendNext(ctx, platformadmin.PlatformConfigRevision{
				Component:  platformadmin.ConfigComponentOtel,
				Digest:     valRes.Digest,
				StorageRef: s.storageRef(),
				Summary:    rbSummary,
				Status:     revStatus,
				Metadata: platformadmin.JSONMap{
					"config_text":       candidate.ConfigText,
					"exporter_mode":     valRes.ExporterMode,
					"project_id":        valRes.ProjectID,
					"reload_mode":       reloadMode,
					"last_action":       "reload",
					"last_action_mode":  actionMode,
					"outcome":           outcome,
					"rollback_revision": rollbackRev,
					"error":             sanitizedDetail,
					"audit_id":          auditID,
				},
				CreatedBy: actor,
			})
			_, _ = s.appendAudit(ctx, actor, "platform.otel.reload."+outcome, candidate.Revision, platformadmin.JSONMap{
				"digest":            valRes.Digest,
				"rollback_revision": rollbackRev,
				"error":             sanitizedDetail,
			})
		}

		s.stateMu.Lock()
		s.state.lastAction = "reload"
		s.state.lastActionMode = actionMode
		s.state.lastActionOutcome = outcome
		s.state.lastActionAt = &now
		s.state.healthCheckedAt = &now
		s.state.restartCount += restartDelta
		s.state.rolledBack = rolledBack
		s.state.rollbackRevision = rollbackRev
		s.state.lastAuditID = auditID
		s.state.lastError = sanitizedDetail
		s.stateMu.Unlock()

		return StatusSnapshot{}, &CollectorUnhealthyError{
			Action:           "reload",
			RolledBack:       rolledBack,
			RollbackRevision: rollbackRev,
			Detail:           sanitizedDetail,
		}
	}

	// Post-action /healthz succeeded! Persist active revision row.
	var activeRev platformadmin.PlatformConfigRevision
	if s.cfg.Store != nil {
		applied := now
		activeRev, err = s.cfg.Store.ConfigRevisions().AppendNext(ctx, platformadmin.PlatformConfigRevision{
			Component:  platformadmin.ConfigComponentOtel,
			Digest:     valRes.Digest,
			StorageRef: s.storageRef(),
			Summary:    fmt.Sprintf("applied %s collector config via %s", valRes.ExporterMode, actionMode),
			Status:     "active",
			Metadata: platformadmin.JSONMap{
				"config_text":           candidate.ConfigText,
				"exporter_mode":         valRes.ExporterMode,
				"project_id":            valRes.ProjectID,
				"reload_mode":           reloadMode,
				"applied_from_revision": candidate.Revision,
				"last_action":           "reload",
				"last_action_mode":      actionMode,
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
	s.state.lastActionMode = actionMode
	s.state.lastActionOutcome = "ok"
	s.state.lastActionAt = &now
	s.state.healthCheckedAt = &now
	s.state.restartCount += restartDelta
	s.state.rolledBack = false
	s.state.rollbackRevision = ""
	s.state.lastAuditID = auditID
	s.state.lastError = ""
	restartCount := s.state.restartCount
	s.stateMu.Unlock()

	s.mirrorAudit(ctx, actor, "platform.otel.reload", formatRevisionID(activeRev.Revision), map[string]any{
		"audit_id":      auditID,
		"mode":          actionMode,
		"digest":        valRes.Digest,
		"exporter_mode": valRes.ExporterMode,
		"project_id":    valRes.ProjectID,
	})

	updatedRevs, err := s.listRevisions(ctx, defaultHistoryLimit)
	if err != nil {
		return StatusSnapshot{}, err
	}

	activeID := candidate.Revision
	activeNum := candidate.RevisionNumber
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
		LastActionMode:    actionMode,
		LastActionOutcome: "ok",
		LastActionAt:      &now,
		HealthCheckedAt:   &now,
		RestartCount:      restartCount,
		RolledBack:        false,
		AuditID:           auditID,
		Revisions:         summarizeRevisions(updatedRevs),
	}, nil
}

// Restart performs a supervised restart of the Platform OpenTelemetry Collector,
// records an immutable audit event before restart, and verifies post-action
// /healthz before reporting health: ok. Fails closed if unhealthy.
func (s *Service) Restart(ctx context.Context, actor, reason string) (StatusSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	actor = normalizeActor(actor)
	reason = SanitizeText(strings.TrimSpace(reason))

	revs, err := s.listRevisions(ctx, defaultHistoryLimit)
	if err != nil {
		return StatusSnapshot{}, err
	}

	active, hasActive := findLatestByStatus(revs, "active")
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

	auditID, err := s.appendAudit(ctx, actor, "platform.otel.restart", activeID, platformadmin.JSONMap{
		"digest":        digest,
		"exporter_mode": exporterMode,
		"project_id":    projectID,
		"reason":        reason,
	})
	if err != nil {
		return StatusSnapshot{}, err
	}

	restartErr := s.invokeRestart(ctx)
	var healthErr error
	if restartErr == nil {
		healthErr = s.verifyHealthzAfterAction(ctx)
	} else {
		healthErr = restartErr
	}

	now := s.clock.Now().UTC()

	if healthErr != nil {
		sanitizedDetail := SanitizeText(healthErr.Error())
		_, _ = s.appendAudit(ctx, actor, "platform.otel.restart.failed", activeID, platformadmin.JSONMap{
			"error": sanitizedDetail,
		})

		s.stateMu.Lock()
		s.state.lastAction = "restart"
		s.state.lastActionMode = "supervised_restart"
		s.state.lastActionOutcome = "failed"
		s.state.lastActionAt = &now
		s.state.healthCheckedAt = &now
		s.state.restartCount++
		s.state.rolledBack = false
		s.state.rollbackRevision = ""
		s.state.lastAuditID = auditID
		s.state.lastError = sanitizedDetail
		s.stateMu.Unlock()

		return StatusSnapshot{}, &CollectorUnhealthyError{
			Action: "restart",
			Detail: sanitizedDetail,
		}
	}

	s.stateMu.Lock()
	s.state.lastAction = "restart"
	s.state.lastActionMode = "supervised_restart"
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

	s.mirrorAudit(ctx, actor, "platform.otel.restart", activeID, map[string]any{
		"audit_id":      auditID,
		"restart_count": restartCount,
	})

	return StatusSnapshot{
		Service:           ServiceName,
		Health:            "ok",
		ExporterMode:      exporterMode,
		ProjectID:         projectID,
		ReloadMode:        "supervised_restart",
		ActiveRevision:    activeID,
		RevisionNumber:    activeNum,
		ConfigDigest:      digest,
		LastAction:        "restart",
		LastActionMode:    "supervised_restart",
		LastActionOutcome: "ok",
		LastActionAt:      &now,
		HealthCheckedAt:   &now,
		RestartCount:      restartCount,
		RolledBack:        false,
		AuditID:           auditID,
		Revisions:         summarizeRevisions(revs),
	}, nil
}

func (s *Service) executeReloadOrRestart(ctx context.Context, reloadMode string) (actionMode string, restartDelta int64, err error) {
	if reloadMode == ReloadModeRestartOnly {
		if rErr := s.invokeRestart(ctx); rErr != nil {
			return "supervised_restart", 1, rErr
		}
		return "supervised_restart", 1, nil
	}

	hotErr := s.invokeHotReload(ctx)
	if hotErr == nil {
		return "sighup", 0, nil
	}
	if reloadMode == ReloadModeSighupOnly {
		return "sighup", 0, hotErr
	}

	s.logger.Warn("otel hot reload failed or unsupported; falling back to supervised restart",
		"service", ServiceName,
		"reason", SanitizeText(hotErr.Error()),
	)
	if rErr := s.invokeRestart(ctx); rErr != nil {
		return "supervised_restart", 1, rErr
	}
	return "supervised_restart", 1, nil
}

func (s *Service) invokeHotReload(ctx context.Context) error {
	if s.cfg.HotReloadFunc != nil {
		return s.cfg.HotReloadFunc(ctx, s.cfg.ConfigPath)
	}
	if s.cfg.PIDFile != "" {
		pid, err := ReadPIDFile(s.cfg.PIDFile)
		if err != nil {
			return err
		}
		return SendSIGHUP(pid)
	}
	if s.cfg.RestartFunc != nil {
		return ErrReloadUnsupported
	}
	// Control-plane-only mode (no external collector PID or hook wired).
	return nil
}

func (s *Service) invokeRestart(ctx context.Context) error {
	if s.cfg.RestartFunc != nil {
		return s.cfg.RestartFunc(ctx, s.cfg.ConfigPath)
	}
	if s.cfg.PIDFile != "" {
		pid, err := ReadPIDFile(s.cfg.PIDFile)
		if err != nil {
			return err
		}
		return SendRestartSignal(pid)
	}
	// Control-plane-only mode (no external collector PID or hook wired).
	return nil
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
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.cfg.HealthProbeInterval):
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
	if s.cfg.Store == nil {
		return "", nil
	}
	outcome := "allow"
	if strings.HasSuffix(action, ".failed") || strings.HasSuffix(action, ".rolled_back") {
		outcome = "error"
	}
	reason, _ := meta["reason"].(string)
	ev, err := s.cfg.Store.Audit().Append(ctx, platformadmin.PlatformAdminAudit{
		Actor:        actor,
		Action:       action,
		ResourceType: "platform_otel",
		ResourceID:   target,
		Outcome:      outcome,
		Reason:       SanitizeText(reason),
		Metadata:     meta,
	})
	if err != nil {
		return "", fmt.Errorf("append platform otel audit (%s): %w", action, err)
	}
	return ev.ID, nil
}

func (s *Service) mirrorAudit(ctx context.Context, actor, action, target string, meta map[string]any) {
	if s.cfg.MirrorAudit != nil {
		s.cfg.MirrorAudit(ctx, actor, action, target, meta)
	}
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
	val := ValidateConfig(ConfigInput{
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
		Summary:        rev.Summary,
		Reason:         metaString(rev.Metadata, "reason"),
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
			Summary:        r.Summary,
			CreatedBy:      r.CreatedBy,
			CreatedAt:      r.CreatedAt.UTC(),
			AppliedAt:      r.AppliedAt,
		})
	}
	return out
}

func findLatestByStatus(revs []platformadmin.PlatformConfigRevision, status string) (platformadmin.PlatformConfigRevision, bool) {
	for _, r := range revs {
		if r.Status == status {
			return r, true
		}
	}
	return platformadmin.PlatformConfigRevision{}, false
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

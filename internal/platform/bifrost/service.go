package bifrost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	platformsvc "github.com/hugo-ai/hugo/internal/platform"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const advisoryLockBifrost = "hugo:platform_bifrost:config"

// ServiceConfig wires dependencies and defaults for the Platform Bifrost service.
type ServiceConfig struct {
	PlatformService        *platformsvc.Service
	Supervisor             RuntimeSupervisor
	VertexVerifier         VertexVerifier
	ProviderProber         ProviderProber
	MirrorAudit            platformsvc.MirrorAuditFunc
	DefaultBackendMode     string
	DefaultVertexProjectID string
	DefaultVertexRegion    string
	DefaultVertexRegions   []string
	DefaultReloadMode      string
	Clock                  ports.Clock
	Logger                 *slog.Logger
}

type lifecycleState struct {
	LastAction        string
	LastActionOutcome string
	Healthz           HealthzResult
	HasHealthz        bool
	LastAuditID       string
}

// Service implements platform-managed Bifrost router administration on top of
// platform_config_revisions, platform_secrets, and immutable platform_admin_audit.
type Service struct {
	platformSvc            *platformsvc.Service
	store                  *platformadmin.Store
	supervisor             RuntimeSupervisor
	vertex                 VertexVerifier
	prober                 ProviderProber
	mirrorAudit            platformsvc.MirrorAuditFunc
	defaultBackendMode     string
	defaultVertexProjectID string
	defaultVertexRegion    string
	defaultVertexRegions   []string
	defaultReloadMode      string
	clock                  ports.Clock
	logger                 *slog.Logger

	opSem     chan struct{}
	mu        sync.RWMutex
	lifecycle lifecycleState
}

// NewService constructs a Platform Bifrost domain service.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.PlatformService == nil || cfg.PlatformService.Store() == nil {
		return nil, fmt.Errorf("%w: platform admin service is required", ErrUnavailable)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	backendMode := strings.TrimSpace(cfg.DefaultBackendMode)
	if backendMode != GoogleBackendAIStudio {
		backendMode = GoogleBackendVertex
	}
	projectID := strings.TrimSpace(cfg.DefaultVertexProjectID)
	if projectID == "" {
		projectID = DefaultVertexProjectID
	} else if !gcpProjectIDRe.MatchString(projectID) {
		return nil, fmt.Errorf("%w: invalid default_vertex_project_id %q", ErrInvalidInput, projectID)
	}
	region := strings.TrimSpace(cfg.DefaultVertexRegion)
	if region == "" {
		region = DefaultVertexRegion
	} else if !gcpRegionRe.MatchString(region) {
		return nil, fmt.Errorf("%w: invalid default_vertex_region %q", ErrInvalidInput, region)
	}
	reloadMode := strings.TrimSpace(cfg.DefaultReloadMode)
	if reloadMode != ReloadModeReloadOnly && reloadMode != ReloadModeSupervisedRestart {
		reloadMode = ReloadModeReloadOrRestart
	}
	regions := normalizeRegions(cfg.DefaultVertexRegions, nil, region)
	for _, r := range regions {
		if !gcpRegionRe.MatchString(r) {
			return nil, fmt.Errorf("%w: invalid default_vertex_regions entry %q", ErrInvalidInput, r)
		}
	}

	sup := cfg.Supervisor
	if sup == nil {
		sup = NewHTTPSupervisor(SupervisorConfig{
			OfflineDefaultHealthy: true,
			AllowNoopRestart:      true,
			Clock:                 clock,
		})
	}
	vertex := cfg.VertexVerifier
	if vertex == nil {
		vertex = NewDefaultVertexVerifier(DefaultVertexVerifierConfig{Env: "local"})
	}
	prober := cfg.ProviderProber
	if prober == nil {
		prober = &DefaultProviderProber{
			Vertex: vertex,
			Clock:  clock,
		}
	}

	return &Service{
		platformSvc:            cfg.PlatformService,
		store:                  cfg.PlatformService.Store(),
		supervisor:             sup,
		vertex:                 vertex,
		prober:                 prober,
		mirrorAudit:            cfg.MirrorAudit,
		defaultBackendMode:     backendMode,
		defaultVertexProjectID: projectID,
		defaultVertexRegion:    region,
		defaultVertexRegions:   regions,
		defaultReloadMode:      reloadMode,
		clock:                  clock,
		logger:                 logger,
		opSem:                  make(chan struct{}, 1),
		lifecycle: lifecycleState{
			LastAction:        "status",
			LastActionOutcome: "ok",
		},
	}, nil
}

func (s *Service) acquireOp(ctx context.Context) (func(), error) {
	select {
	case s.opSem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-s.opSem })
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// GetConfig returns the active persisted Bifrost configuration revision (or
// deterministic `google_vertex` defaults on `hugo-517401` if no revision exists yet).
func (s *Service) GetConfig(ctx context.Context) (ConfigDocument, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	doc, err := s.loadActiveConfig(ctx)
	if err != nil {
		return ConfigDocument{}, err
	}
	revs, err := s.providerSecretRevisions(ctx, doc.GoogleBackendMode)
	if err != nil {
		return ConfigDocument{}, err
	}
	doc.SecretRevisions = revs
	return doc, nil
}

// ValidateConfig validates a candidate Bifrost config without mutating persisted state.
// Cross-plane violations write an immutable refusal audit row before returning ErrCrossPlaneForbidden.
func (s *Service) ValidateConfig(ctx context.Context, in PutConfigInput) (ValidationResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := s.clock.Now().UTC()
	current, err := s.loadActiveConfig(ctx)
	if err != nil {
		return ValidationResult{}, err
	}

	doc, msgs, valErr := ValidateConfigDocument(in, current)
	if errors.Is(valErr, ErrCrossPlaneForbidden) {
		auditRow, _ := s.appendAudit(ctx, in.Actor, "bifrost.config.validate", "platform_bifrost", ServiceName, "deny", valErr.Error(), platformadmin.JSONMap{
			"plane":             PlanePlatformManaged,
			"credential_source": CredentialSourcePlatformManaged,
			"violation":         "cross_plane_tenant_byok",
		})
		return ValidationResult{
			OK:                false,
			Messages:          msgs,
			GoogleBackendMode: current.GoogleBackendMode,
			Health:            "error",
			CheckedAt:         now,
			AuditID:           auditRow.ID,
		}, valErr
	}
	if valErr != nil {
		return ValidationResult{
			OK:                false,
			Messages:          msgs,
			GoogleBackendMode: current.GoogleBackendMode,
			Health:            "error",
			CheckedAt:         now,
		}, nil
	}

	return ValidationResult{
		OK:                true,
		Messages:          msgs,
		Revision:          doc.Revision,
		GoogleBackendMode: doc.GoogleBackendMode,
		Health:            "ok",
		CheckedAt:         now,
	}, nil
}

// PutConfig validates and persists a new platform-managed Bifrost configuration
// revision atomically with its immutable audit row inside a serialized transaction.
func (s *Service) PutConfig(ctx context.Context, in PutConfigInput) (ConfigDocument, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var (
		persisted ConfigDocument
		denyErr   error
	)
	err := s.store.InSerializedTx(ctx, advisoryLockBifrost, func(txCtx context.Context) error {
		var txErr error
		persisted, denyErr, txErr = s.putConfigTx(txCtx, in)
		return txErr
	})
	if err != nil {
		return ConfigDocument{}, err
	}
	if denyErr != nil {
		return ConfigDocument{}, denyErr
	}

	revs, err := s.providerSecretRevisions(ctx, persisted.GoogleBackendMode)
	if err != nil {
		return ConfigDocument{}, err
	}
	persisted.SecretRevisions = revs

	s.mu.Lock()
	s.lifecycle.LastAction = "config_update"
	s.lifecycle.LastActionOutcome = "ok"
	s.lifecycle.LastAuditID = persisted.AuditID
	s.mu.Unlock()

	s.logOutcome(ctx, slog.LevelInfo, "bifrost_config_updated",
		slog.String("revision", persisted.Revision),
		slog.String("google_backend_mode", persisted.GoogleBackendMode),
		slog.String("vertex_project_id", persisted.DefaultVertexProjectID),
		slog.String("audit_id", persisted.AuditID),
	)
	return persisted, nil
}

// putConfigTx executes load -> validate -> audit -> persistConfigRevision inside an active
// serialized transaction using txCtx exclusively. A cross-plane refusal commits its deny audit
// row and returns (zero, valErr, nil); any unexpected persistence or mirror error returns a
// non-nil txErr so the enclosing transaction rolls back atomically.
func (s *Service) putConfigTx(txCtx context.Context, in PutConfigInput) (ConfigDocument, error, error) {
	current, err := s.loadActiveConfig(txCtx)
	if err != nil {
		return ConfigDocument{}, nil, err
	}

	doc, _, valErr := ValidateConfigDocument(in, current)
	if valErr != nil {
		if errors.Is(valErr, ErrCrossPlaneForbidden) {
			if _, auditErr := s.appendAudit(txCtx, in.Actor, "bifrost.config.put", "platform_bifrost", ServiceName, "deny", valErr.Error(), platformadmin.JSONMap{
				"plane":     PlanePlatformManaged,
				"violation": "cross_plane_tenant_byok",
			}); auditErr != nil {
				return ConfigDocument{}, nil, auditErr
			}
		}
		return ConfigDocument{}, valErr, nil
	}

	actor := sanitizeActor(in.Actor)
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "update platform bifrost config"
	}

	// Mandatory audit-before-mutation invariant (atomic with revision persist in txCtx).
	auditRow, err := s.appendAudit(txCtx, actor, "bifrost.config.put", "platform_bifrost", ServiceName, "allow", reason, platformadmin.JSONMap{
		"plane":                     PlanePlatformManaged,
		"credential_source":         CredentialSourcePlatformManaged,
		"google_backend_mode":       doc.GoogleBackendMode,
		"default_vertex_project_id": doc.DefaultVertexProjectID,
		"default_vertex_region":     doc.DefaultVertexRegion,
		"reload_mode":               doc.ReloadMode,
		"default_provider":          doc.Routing.DefaultProvider,
	})
	if err != nil {
		return ConfigDocument{}, nil, err
	}

	persisted, err := s.persistConfigRevision(txCtx, actor, reason, auditRow.ID, doc)
	if err != nil {
		return ConfigDocument{}, nil, err
	}
	return persisted, nil, nil
}

// PutEnabledModels validates and atomically persists the explicit allowlist of
// upstream models enabled on the Cloud Bifrost Router, writing an immutable
// platform_admin_audit row before appending the next config revision (CR-034).
func (s *Service) PutEnabledModels(ctx context.Context, in PutEnabledModelsInput) (ConfigDocument, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normModels, valErr := ValidateEnabledModels(in.EnabledModels)
	if valErr != nil {
		if errors.Is(valErr, ErrCrossPlaneForbidden) {
			_, _ = s.appendAudit(ctx, in.Actor, "bifrost.models.put", "platform_bifrost", ServiceName, "deny", valErr.Error(), platformadmin.JSONMap{
				"plane":     PlanePlatformManaged,
				"violation": "cross_plane_tenant_byok",
			})
		}
		return ConfigDocument{}, valErr
	}

	var persisted ConfigDocument
	err := s.store.InSerializedTx(ctx, advisoryLockBifrost, func(txCtx context.Context) error {
		current, err := s.loadActiveConfig(txCtx)
		if err != nil {
			return err
		}
		actor := sanitizeActor(in.Actor)
		reason := strings.TrimSpace(in.Reason)
		if reason == "" {
			reason = "update cloud bifrost enabled models"
		}
		auditRow, err := s.appendAudit(txCtx, actor, "bifrost.models.put", "platform_bifrost", ServiceName, "allow", reason, platformadmin.JSONMap{
			"plane":          PlanePlatformManaged,
			"enabled_models": normModels,
			"enabled_count":  len(normModels),
		})
		if err != nil {
			return err
		}
		nextDoc := current
		nextDoc.EnabledModels = normModels
		nextDoc.EnabledModelsSet = true
		p, err := s.persistConfigRevision(txCtx, actor, reason, auditRow.ID, nextDoc)
		if err != nil {
			return err
		}
		persisted = p
		return nil
	})
	if err != nil {
		return ConfigDocument{}, err
	}

	revs, err := s.providerSecretRevisions(ctx, persisted.GoogleBackendMode)
	if err == nil {
		persisted.SecretRevisions = revs
	}
	s.mu.Lock()
	s.lifecycle.LastAction = "models_update"
	s.lifecycle.LastActionOutcome = "ok"
	s.lifecycle.LastAuditID = persisted.AuditID
	s.mu.Unlock()
	s.logOutcome(ctx, slog.LevelInfo, "bifrost_models_updated",
		slog.String("revision", persisted.Revision),
		slog.Int("enabled_count", len(persisted.EnabledModels)),
		slog.String("audit_id", persisted.AuditID),
	)
	return persisted, nil
}

// Status returns live platform-managed Bifrost status, active provider pools,
// Vertex AI enablement/IAM readiness, routing policy, secret revisions, and `/healthz` evidence.
func (s *Service) Status(ctx context.Context) (Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	doc, err := s.loadActiveConfig(ctx)
	if err != nil {
		return Status{}, err
	}
	healthz, healthzErr := s.supervisor.CheckHealthz(ctx)
	return s.statusWith(ctx, doc, healthz, healthzErr)
}

func (s *Service) statusWith(ctx context.Context, doc ConfigDocument, healthz HealthzResult, healthzErr error) (Status, error) {
	pools, err := s.ListProviders(ctx)
	if err != nil {
		return Status{}, err
	}

	activePools := make([]string, 0, len(pools))
	secretRevs := make(map[string]string, len(pools))
	for _, p := range pools {
		if p.Version != "" {
			secretRevs[p.ProviderID] = p.Version
		}
		if p.Health == "ok" {
			activePools = append(activePools, p.ProviderID)
		}
	}
	sort.Strings(activePools)

	var (
		vertexStatus VertexStatus
		vertexErr    error
	)
	if doc.GoogleBackendMode == GoogleBackendVertex {
		vertexStatus, vertexErr = s.vertex.VerifyVertex(ctx, doc.DefaultVertexProjectID, doc.DefaultVertexRegion)
	}

	overallHealth := "ok"
	if healthzErr != nil || !healthz.Healthy {
		overallHealth = "degraded"
	}
	if doc.GoogleBackendMode == GoogleBackendVertex && (vertexErr != nil || !vertexStatus.APIEnabled || !vertexStatus.IAMReady) {
		overallHealth = "degraded"
	}
	for _, p := range pools {
		if p.ProviderID == ProviderGoogle && p.Health != "ok" {
			overallHealth = "degraded"
		}
	}

	s.mu.RLock()
	lc := s.lifecycle
	s.mu.RUnlock()

	checkedAt := healthz.CheckedAt
	if checkedAt.IsZero() {
		checkedAt = s.clock.Now().UTC()
	}

	return Status{
		Service:             ServiceName,
		Health:              overallHealth,
		Plane:               PlanePlatformManaged,
		CredentialSource:    CredentialSourcePlatformManaged,
		Revision:            doc.Revision,
		ActiveProviderPools: activePools,
		GoogleBackendMode:   doc.GoogleBackendMode,
		ReloadMode:          doc.ReloadMode,
		VertexProjectID:     doc.DefaultVertexProjectID,
		VertexRegion:        doc.DefaultVertexRegion,
		VertexRegions:       doc.VertexRegions,
		VertexAPIEnabled:    vertexStatus.APIEnabled,
		VertexIAMReady:      vertexStatus.IAMReady,
		Routing:             doc.Routing,
		SecretRevisions:     secretRevs,
		LastAction:          lc.LastAction,
		LastActionOutcome:   lc.LastActionOutcome,
		HealthzVerified:     healthzErr == nil && healthz.Healthy,
		HealthzStatusCode:   healthz.StatusCode,
		HealthzCheckedAt:    &checkedAt,
		UpdatedAt:           doc.UpdatedAt,
		AuditID:             firstNonEmpty(lc.LastAuditID, doc.AuditID),
	}, nil
}

// Reload applies the active platform Bifrost configuration using reload-first
// semantics, automatically falling back to supervised restart when live reload
// is unsupported or fails (unless reload_mode == reload_only), and ALWAYS
// requires post-action `/healthz` verification to pass before reporting success.
// Lifecycle operations are serialized per process via opSem.
func (s *Service) Reload(ctx context.Context, in LifecycleInput) (Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	release, err := s.acquireOp(ctx)
	if err != nil {
		return Status{}, err
	}
	defer release()

	doc, err := s.loadActiveConfig(ctx)
	if err != nil {
		return Status{}, err
	}
	actor := sanitizeActor(in.Actor)
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "reload platform bifrost config"
	}

	// Immutable audit BEFORE action.
	auditRow, err := s.appendAudit(ctx, actor, "bifrost.config.reload", "platform_bifrost", ServiceName, "allow", reason, platformadmin.JSONMap{
		"revision":            doc.Revision,
		"google_backend_mode": doc.GoogleBackendMode,
		"reload_mode":         doc.ReloadMode,
	})
	if err != nil {
		return Status{}, err
	}

	action := "reload"
	outcome := "ok"
	if doc.ReloadMode == ReloadModeSupervisedRestart {
		action = "supervised_restart"
		if err := s.supervisor.Restart(ctx, doc); err != nil {
			s.recordLifecycle(action, "failed", HealthzResult{CheckedAt: s.clock.Now().UTC(), Detail: err.Error()}, auditRow.ID)
			s.logOutcome(ctx, slog.LevelError, "bifrost_restart_failed", slog.String("revision", doc.Revision))
			return Status{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
	} else {
		reloadErr := s.supervisor.Reload(ctx, doc)
		if reloadErr != nil {
			if doc.ReloadMode == ReloadModeReloadOnly {
				s.recordLifecycle(action, "failed", HealthzResult{CheckedAt: s.clock.Now().UTC(), Detail: reloadErr.Error()}, auditRow.ID)
				s.logOutcome(ctx, slog.LevelError, "bifrost_reload_failed", slog.String("revision", doc.Revision))
				return Status{}, fmt.Errorf("%w: %v", ErrUnavailable, reloadErr)
			}
			// Fallback to supervised restart (TestAC4).
			action = "supervised_restart"
			outcome = "fallback_restart_ok"
			if restartErr := s.supervisor.Restart(ctx, doc); restartErr != nil {
				s.recordLifecycle(action, "failed", HealthzResult{CheckedAt: s.clock.Now().UTC(), Detail: restartErr.Error()}, auditRow.ID)
				s.logOutcome(ctx, slog.LevelError, "bifrost_fallback_restart_failed", slog.String("revision", doc.Revision))
				return Status{}, fmt.Errorf("%w: reload failed (%v) and supervised restart failed (%v)", ErrUnavailable, reloadErr, restartErr)
			}
		}
	}

	// Mandatory post-action `/healthz` verification (fail closed!).
	healthz, healthzErr := s.supervisor.CheckHealthz(ctx)
	if healthzErr != nil || !healthz.Healthy {
		s.recordLifecycle(action, "failed", healthz, auditRow.ID)
		s.logOutcome(ctx, slog.LevelError, "bifrost_healthz_failed",
			slog.String("action", action),
			slog.Int("status_code", healthz.StatusCode),
		)
		if healthzErr == nil {
			healthzErr = fmt.Errorf("%w: unhealthy status code %d", ErrHealthzFailed, healthz.StatusCode)
		}
		return Status{}, fmt.Errorf("%w: %v", ErrHealthzFailed, healthzErr)
	}

	s.recordLifecycle(action, outcome, healthz, auditRow.ID)
	s.logOutcome(ctx, slog.LevelInfo, "bifrost_reload_verified",
		slog.String("action", action),
		slog.String("outcome", outcome),
		slog.String("revision", doc.Revision),
		slog.Int("healthz_status", healthz.StatusCode),
	)

	st, err := s.statusWith(ctx, doc, healthz, healthzErr)
	if err != nil {
		return Status{}, err
	}
	st.LastAction = action
	st.LastActionOutcome = outcome
	st.AuditID = auditRow.ID
	return st, nil
}

// Restart executes a supervised restart of platform Bifrost with immutable
// audit-before-action and mandatory post-action `/healthz` verification.
// Lifecycle operations are serialized per process via opSem.
func (s *Service) Restart(ctx context.Context, in LifecycleInput) (Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	release, err := s.acquireOp(ctx)
	if err != nil {
		return Status{}, err
	}
	defer release()

	doc, err := s.loadActiveConfig(ctx)
	if err != nil {
		return Status{}, err
	}
	actor := sanitizeActor(in.Actor)
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "supervised restart of platform bifrost"
	}

	auditRow, err := s.appendAudit(ctx, actor, "bifrost.service.restart", "platform_bifrost", ServiceName, "allow", reason, platformadmin.JSONMap{
		"revision":            doc.Revision,
		"google_backend_mode": doc.GoogleBackendMode,
	})
	if err != nil {
		return Status{}, err
	}

	if err := s.supervisor.Restart(ctx, doc); err != nil {
		s.recordLifecycle("supervised_restart", "failed", HealthzResult{CheckedAt: s.clock.Now().UTC(), Detail: err.Error()}, auditRow.ID)
		s.logOutcome(ctx, slog.LevelError, "bifrost_restart_failed", slog.String("revision", doc.Revision))
		return Status{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	healthz, healthzErr := s.supervisor.CheckHealthz(ctx)
	if healthzErr != nil || !healthz.Healthy {
		s.recordLifecycle("supervised_restart", "failed", healthz, auditRow.ID)
		s.logOutcome(ctx, slog.LevelError, "bifrost_restart_healthz_failed", slog.Int("status_code", healthz.StatusCode))
		if healthzErr == nil {
			healthzErr = fmt.Errorf("%w: unhealthy status code %d", ErrHealthzFailed, healthz.StatusCode)
		}
		return Status{}, fmt.Errorf("%w: %v", ErrHealthzFailed, healthzErr)
	}

	s.recordLifecycle("supervised_restart", "ok", healthz, auditRow.ID)
	st, err := s.statusWith(ctx, doc, healthz, healthzErr)
	if err != nil {
		return Status{}, err
	}
	st.ReloadMode = ReloadModeSupervisedRestart
	st.LastAction = "supervised_restart"
	st.LastActionOutcome = "ok"
	st.AuditID = auditRow.ID
	return st, nil
}

// ListProviders returns metadata-only views of all platform-managed Bifrost
// upstream pools (`google`, `openai`, `anthropic`, `xai`), strictly scoped to
// `plane=platform_managed` and `credential_source=platform_managed`.
func (s *Service) ListProviders(ctx context.Context) ([]ProviderPool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	doc, err := s.loadActiveConfig(ctx)
	if err != nil {
		return nil, err
	}
	secByProvider, err := s.bifrostSecretsByProvider(ctx)
	if err != nil {
		return nil, err
	}

	out := []ProviderPool{
		s.buildGooglePool(doc, secByProvider),
		s.buildKeyedPool(ProviderOpenAI, secByProvider[ProviderOpenAI], doc),
		s.buildKeyedPool(ProviderAnthropic, secByProvider[ProviderAnthropic], doc),
		s.buildKeyedPool(ProviderXAI, secByProvider[ProviderXAI], doc),
	}
	return out, nil
}

// PutProviderSecret rotates or configures a platform-managed Bifrost upstream
// provider secret or ADC binding, enforcing plane separation and returning
// ONLY metadata (secret ref, fingerprint, version, timestamps — NEVER plaintext).
func (s *Service) PutProviderSecret(ctx context.Context, in PutProviderSecretInput) (ProviderPool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	secretBuf := []byte(in.SecretValue)
	defer clear(secretBuf)

	if err := ValidatePlaneSeparation(in.Plane, in.CredentialSource, in.ExtraFields); err != nil {
		_, _ = s.appendAudit(ctx, in.Actor, "bifrost.provider_secret.put", "platform_bifrost_provider", strings.TrimSpace(in.ProviderID), "deny", err.Error(), platformadmin.JSONMap{
			"plane":     PlanePlatformManaged,
			"violation": "cross_plane_tenant_byok",
		})
		return ProviderPool{}, err
	}

	var (
		outPool       ProviderPool
		retErr        error
		configUpdated bool
		updatedDoc    ConfigDocument
	)

	err := s.store.InSerializedTx(ctx, advisoryLockBifrost, func(txCtx context.Context) error {
		doc, err := s.loadActiveConfig(txCtx)
		if err != nil {
			return err
		}

		targetPool, secretName, secretProvider, err := resolveProviderTarget(in.ProviderID, in.GoogleBackendMode, doc.GoogleBackendMode)
		if err != nil {
			retErr = err
			return nil
		}

		actor := sanitizeActor(in.Actor)
		reason := strings.TrimSpace(in.Reason)
		if reason == "" {
			reason = fmt.Sprintf("rotate platform bifrost secret for %s", targetPool)
		}

		// Handle explicit google_vertex ADC binding (requires zero static Gemini API key).
		if secretProvider == ProviderGoogleVertex {
			if strings.TrimSpace(in.SecretValue) != "" {
				retErr = fmt.Errorf("%w: google_vertex uses ADC; set google_backend_mode=google_ai_studio to store a Gemini API key", ErrInvalidInput)
				return nil
			}
			projectID := firstNonEmpty(strings.TrimSpace(in.VertexProjectID), doc.DefaultVertexProjectID, DefaultVertexProjectID)
			region := firstNonEmpty(strings.TrimSpace(in.VertexRegion), doc.DefaultVertexRegion, DefaultVertexRegion)
			if !gcpProjectIDRe.MatchString(projectID) {
				retErr = fmt.Errorf("%w: invalid vertex_project_id %q", ErrInvalidInput, projectID)
				return nil
			}
			if !gcpRegionRe.MatchString(region) {
				retErr = fmt.Errorf("%w: invalid vertex_region %q", ErrInvalidInput, region)
				return nil
			}
			secretRef := strings.TrimSpace(in.SecretRef)
			if secretRef == "" {
				secretRef = fmt.Sprintf("adc://%s/%s/vertex-ai", projectID, region)
			}
			if err := validateVertexSecretRef(secretRef); err != nil {
				retErr = err
				return nil
			}

			secByProvider, err := s.bifrostSecretsByProvider(txCtx)
			if err != nil {
				return err
			}

			var metaView platformsvc.SecretMetadataView
			existing, hasExisting := secByProvider[ProviderGoogleVertex]
			if hasExisting && existing.ID != "" && existing.Status != platformadmin.SecretStatusRevoked {
				metaView, err = s.platformSvc.RotateSecret(txCtx, platformsvc.RotateSecretInput{
					Actor:     actor,
					SecretID:  existing.ID,
					Plane:     PlanePlatformManaged,
					SecretRef: secretRef,
					Reason:    reason,
				})
			} else {
				metaView, err = s.platformSvc.CreateOrReplaceSecret(txCtx, platformsvc.CreateSecretInput{
					Actor:     actor,
					Name:      secretName,
					Plane:     PlanePlatformManaged,
					Provider:  ProviderGoogleVertex,
					Service:   SecretServiceBifrost,
					SecretRef: secretRef,
					Reason:    reason,
				})
			}
			if err != nil {
				if isPlatformRefusalErr(err) {
					retErr = err
					return nil
				}
				return err
			}

			// Update active Bifrost config atomically if switching backend mode or Vertex target.
			if doc.GoogleBackendMode != GoogleBackendVertex || doc.DefaultVertexProjectID != projectID || doc.DefaultVertexRegion != region {
				updated, denyErr, txErr := s.putConfigTx(txCtx, PutConfigInput{
					Actor:                  actor,
					GoogleBackendMode:      GoogleBackendVertex,
					DefaultVertexProjectID: projectID,
					DefaultVertexRegion:    region,
					ConfigText:             reconcileConfigText(doc, GoogleBackendVertex, projectID, region),
					Reason:                 reason,
				})
				if txErr != nil {
					return txErr
				}
				if denyErr != nil {
					return denyErr
				}
				doc = updated
				updatedDoc = updated
				configUpdated = true
			}

			outPool = s.buildGoogleVertexPool(targetPool, doc, metaView.Secret)
			outPool.AuditID = metaView.AuditID
			return nil
		}

		// KMS-backed secret providers (google_ai_studio, openai, anthropic, xai):
		// delegate creation/rotation to internal/platform.Service so KMS envelope
		// encryption, AAD=platform_managed, plaintext zeroing, and immutable audit-before-mutation
		// are enforced identically across all platform secrets.
		if strings.TrimSpace(in.SecretValue) == "" && strings.TrimSpace(in.SecretRef) == "" {
			retErr = fmt.Errorf("%w: secret_value or secret_ref is required for %s", ErrInvalidInput, secretProvider)
			return nil
		}

		secByProvider, err := s.bifrostSecretsByProvider(txCtx)
		if err != nil {
			return err
		}

		var metaView platformsvc.SecretMetadataView
		existing, hasExisting := secByProvider[secretProvider]
		if hasExisting && existing.ID != "" && existing.Status != platformadmin.SecretStatusRevoked {
			metaView, err = s.platformSvc.RotateSecret(txCtx, platformsvc.RotateSecretInput{
				Actor:       actor,
				SecretID:    existing.ID,
				Plane:       PlanePlatformManaged,
				SecretValue: in.SecretValue,
				SecretRef:   strings.TrimSpace(in.SecretRef),
				Reason:      reason,
			})
		} else {
			metaView, err = s.platformSvc.CreateOrReplaceSecret(txCtx, platformsvc.CreateSecretInput{
				Actor:       actor,
				Name:        secretName,
				Plane:       PlanePlatformManaged,
				Provider:    secretProvider,
				Service:     SecretServiceBifrost,
				SecretValue: in.SecretValue,
				SecretRef:   strings.TrimSpace(in.SecretRef),
				Reason:      reason,
			})
		}
		if err != nil {
			if isPlatformRefusalErr(err) {
				retErr = err
				return nil
			}
			return err
		}

		// If targeting google_ai_studio and caller explicitly requested google_ai_studio mode,
		// ensure active Bifrost config reflects google_ai_studio while preserving custom config_text.
		if secretProvider == ProviderGoogleAIStudio && (strings.EqualFold(strings.TrimSpace(in.GoogleBackendMode), GoogleBackendAIStudio) || strings.EqualFold(strings.TrimSpace(in.ProviderID), ProviderGoogleAIStudio)) {
			if doc.GoogleBackendMode != GoogleBackendAIStudio {
				updated, denyErr, txErr := s.putConfigTx(txCtx, PutConfigInput{
					Actor:             actor,
					GoogleBackendMode: GoogleBackendAIStudio,
					ConfigText:        reconcileConfigText(doc, GoogleBackendAIStudio, doc.DefaultVertexProjectID, doc.DefaultVertexRegion),
					Reason:            reason,
				})
				if txErr != nil {
					return txErr
				}
				if denyErr != nil {
					return denyErr
				}
				doc = updated
				updatedDoc = updated
				configUpdated = true
			}
		}

		outPool = poolFromSecret(targetPool, secretProvider, metaView.Secret, doc)
		outPool.AuditID = metaView.AuditID
		if secretProvider == ProviderGoogleAIStudio {
			outPool.GoogleBackendMode = GoogleBackendAIStudio
		}
		return nil
	})
	if err != nil {
		return ProviderPool{}, err
	}
	if retErr != nil {
		return ProviderPool{}, retErr
	}
	if configUpdated {
		s.mu.Lock()
		s.lifecycle.LastAction = "config_update"
		s.lifecycle.LastActionOutcome = "ok"
		s.lifecycle.LastAuditID = updatedDoc.AuditID
		s.mu.Unlock()
	}
	return outPool, nil
}

func isPlatformRefusalErr(err error) bool {
	var valErr *platformsvc.ValidationError
	return errors.As(err, &valErr) ||
		errors.Is(err, platformsvc.ErrCrossPlaneRefused) ||
		errors.Is(err, platformsvc.ErrAlreadyRevoked)
}

func reconcileConfigText(current ConfigDocument, newMode, newProject, newRegion string) string {
	curText := strings.TrimSpace(current.ConfigText)
	defaultCur := DefaultConfigText(current.GoogleBackendMode, current.DefaultVertexProjectID, current.DefaultVertexRegion, current.Routing)
	if curText == "" || curText == defaultCur {
		return DefaultConfigText(newMode, newProject, newRegion, current.Routing)
	}
	return current.ConfigText
}

// RevokeProviderSecret revokes the active platform-managed secret backing a
// Bifrost upstream provider pool after recording an immutable audit row BEFORE
// the side effect.
func (s *Service) RevokeProviderSecret(ctx context.Context, in RevokeProviderSecretInput) (ProviderPool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	doc, err := s.loadActiveConfig(ctx)
	if err != nil {
		return ProviderPool{}, err
	}
	targetPool, _, secretProvider, err := resolveProviderTarget(in.ProviderID, "", doc.GoogleBackendMode)
	if err != nil {
		return ProviderPool{}, err
	}

	secByProvider, err := s.bifrostSecretsByProvider(ctx)
	if err != nil {
		return ProviderPool{}, err
	}
	existing, ok := secByProvider[secretProvider]
	if !ok || existing.ID == "" {
		return ProviderPool{}, fmt.Errorf("%w: no platform secret found for provider %s", ports.ErrNotFound, targetPool)
	}

	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = fmt.Sprintf("revoke platform bifrost secret for %s", targetPool)
	}
	metaView, err := s.platformSvc.RevokeSecret(ctx, sanitizeActor(in.Actor), existing.ID, reason)
	if err != nil {
		return ProviderPool{}, err
	}

	pool := poolFromSecret(targetPool, secretProvider, metaView.Secret, doc)
	pool.AuditID = metaView.AuditID
	if secretProvider == ProviderGoogleVertex || secretProvider == ProviderGoogleAIStudio {
		pool.GoogleBackendMode = secretProvider
	}
	return pool, nil
}

// TestProvider probes connectivity and credential readiness for one platform-managed
// Bifrost upstream pool without ever logging or returning secret material.
func (s *Service) TestProvider(ctx context.Context, providerID string) (ValidationResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	doc, err := s.loadActiveConfig(ctx)
	if err != nil {
		return ValidationResult{}, err
	}
	targetPool, _, secretProvider, err := resolveProviderTarget(providerID, "", doc.GoogleBackendMode)
	if err != nil {
		return ValidationResult{}, err
	}

	secByProvider, err := s.bifrostSecretsByProvider(ctx)
	if err != nil {
		return ValidationResult{}, err
	}

	var pool ProviderPool
	switch secretProvider {
	case ProviderGoogleVertex:
		pool = s.buildGoogleVertexPool(targetPool, doc, secByProvider[ProviderGoogleVertex])
	case ProviderGoogleAIStudio:
		pool = s.buildKeyedPool(targetPool, secByProvider[ProviderGoogleAIStudio], doc)
		pool.Provider = ProviderGoogleAIStudio
		pool.GoogleBackendMode = GoogleBackendAIStudio
	default:
		pool = s.buildKeyedPool(targetPool, secByProvider[secretProvider], doc)
	}

	res, err := s.prober.ProbeProvider(ctx, pool, doc)
	if err != nil {
		return ValidationResult{}, err
	}

	return ValidationResult{
		OK:                res.OK,
		Messages:          res.Messages,
		Revision:          doc.Revision,
		ProviderID:        targetPool,
		GoogleBackendMode: doc.GoogleBackendMode,
		Health:            res.Health,
		LatencyMS:         res.LatencyMS,
		CheckedAt:         s.clock.Now().UTC(),
	}, nil
}

func (s *Service) loadActiveConfig(ctx context.Context) (ConfigDocument, error) {
	rev, err := s.store.ConfigRevisions().GetLatest(ctx, platformadmin.ConfigComponentBifrost)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return s.defaultConfigDocument(), nil
		}
		return ConfigDocument{}, err
	}
	return configDocumentFromRevision(rev, s.defaultConfigDocument()), nil
}

func (s *Service) defaultConfigDocument() ConfigDocument {
	routing := DefaultRoutingPolicy()
	now := s.clock.Now().UTC()
	return ConfigDocument{
		Revision:               "bf-r0",
		RevisionNumber:         0,
		Plane:                  PlanePlatformManaged,
		CredentialSource:       CredentialSourcePlatformManaged,
		ConfigText:             DefaultConfigText(s.defaultBackendMode, s.defaultVertexProjectID, s.defaultVertexRegion, routing),
		GoogleBackendMode:      s.defaultBackendMode,
		DefaultVertexProjectID: s.defaultVertexProjectID,
		DefaultVertexRegion:    s.defaultVertexRegion,
		VertexRegions:          append([]string(nil), s.defaultVertexRegions...),
		ReloadMode:             s.defaultReloadMode,
		Routing:                routing,
		UpdatedBy:              "system",
		UpdatedAt:              now,
	}
}

func (s *Service) persistConfigRevision(ctx context.Context, actor, summary, auditID string, doc ConfigDocument) (ConfigDocument, error) {
	now := s.clock.Now().UTC()
	sum := sha256.Sum256([]byte(doc.ConfigText))
	digest := "sha256:" + hex.EncodeToString(sum[:])

	meta := platformadmin.JSONMap{
		"plane":                     PlanePlatformManaged,
		"credential_source":         CredentialSourcePlatformManaged,
		"config_text":               doc.ConfigText,
		"google_backend_mode":       doc.GoogleBackendMode,
		"default_vertex_project_id": doc.DefaultVertexProjectID,
		"default_vertex_region":     doc.DefaultVertexRegion,
		"vertex_regions":            doc.VertexRegions,
		"reload_mode":               doc.ReloadMode,
		"routing":                   doc.Routing,
		"audit_id":                  auditID,
	}
	if doc.EnabledModelsSet {
		modelsCopy := doc.EnabledModels
		if modelsCopy == nil {
			modelsCopy = []string{}
		}
		meta["enabled_models"] = modelsCopy
	}

	rev, err := s.store.ConfigRevisions().AppendNext(ctx, platformadmin.PlatformConfigRevision{
		ID:         platformadmin.NewULID(s.clock),
		Component:  platformadmin.ConfigComponentBifrost,
		Digest:     digest,
		StorageRef: fmt.Sprintf("platform_config:%s:%s", platformadmin.ConfigComponentBifrost, digest[:19]),
		Summary:    summary,
		Status:     "active",
		Metadata:   meta,
		CreatedBy:  actor,
		CreatedAt:  now,
		AppliedAt:  &now,
	})
	if err != nil {
		return ConfigDocument{}, err
	}

	out := configDocumentFromRevision(rev, doc)
	out.AuditID = auditID
	return out, nil
}

func configDocumentFromRevision(rev platformadmin.PlatformConfigRevision, fallback ConfigDocument) ConfigDocument {
	doc := fallback
	doc.RevisionNumber = rev.Revision
	doc.Revision = fmt.Sprintf("bf-r%d", rev.Revision)
	doc.Plane = PlanePlatformManaged
	doc.CredentialSource = CredentialSourcePlatformManaged
	doc.UpdatedBy = rev.CreatedBy
	doc.UpdatedAt = rev.CreatedAt

	if rev.Metadata != nil {
		if v := stringFromMap(rev.Metadata, "config_text"); v != "" {
			doc.ConfigText = v
		}
		if v := stringFromMap(rev.Metadata, "google_backend_mode"); v == GoogleBackendVertex || v == GoogleBackendAIStudio {
			doc.GoogleBackendMode = v
		}
		if v := stringFromMap(rev.Metadata, "default_vertex_project_id"); v != "" && gcpProjectIDRe.MatchString(v) {
			doc.DefaultVertexProjectID = v
		}
		if v := stringFromMap(rev.Metadata, "default_vertex_region"); v != "" && gcpRegionRe.MatchString(v) {
			doc.DefaultVertexRegion = v
		}
		if v := stringFromMap(rev.Metadata, "reload_mode"); v != "" {
			doc.ReloadMode = v
		}
		if v := stringFromMap(rev.Metadata, "audit_id"); v != "" {
			doc.AuditID = v
		}
		if regions := stringSliceFromMap(rev.Metadata, "vertex_regions"); len(regions) > 0 {
			validRegions := make([]string, 0, len(regions))
			for _, r := range regions {
				if gcpRegionRe.MatchString(r) {
					validRegions = append(validRegions, r)
				}
			}
			if len(validRegions) > 0 {
				doc.VertexRegions = validRegions
			}
		}
		if rawRouting, ok := rev.Metadata["routing"]; ok && rawRouting != nil {
			if b, err := json.Marshal(rawRouting); err == nil {
				var parsed RoutingPolicy
				if json.Unmarshal(b, &parsed) == nil && parsed.DefaultProvider != "" {
					doc.Routing = parsed
				}
			}
		}
		if _, hasModels := rev.Metadata["enabled_models"]; hasModels {
			parsedModels := stringSliceFromMap(rev.Metadata, "enabled_models")
			if parsedModels == nil {
				parsedModels = []string{}
			}
			doc.EnabledModels = parsedModels
			doc.EnabledModelsSet = true
		}
	}
	if strings.TrimSpace(doc.ConfigText) == "" {
		doc.ConfigText = DefaultConfigText(doc.GoogleBackendMode, doc.DefaultVertexProjectID, doc.DefaultVertexRegion, doc.Routing)
	}
	return doc
}

func canonicalSecretName(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderOpenAI:
		return "bifrost/openai/api_key"
	case ProviderAnthropic:
		return "bifrost/anthropic/api_key"
	case ProviderXAI:
		return "bifrost/xai/api_key"
	case ProviderGoogleAIStudio:
		return "bifrost/google_ai_studio/api_key"
	case ProviderGoogleVertex:
		return "bifrost/google_vertex/adc_mode"
	default:
		return ""
	}
}

func (s *Service) bifrostSecretsByProvider(ctx context.Context) (map[string]platformadmin.PlatformSecret, error) {
	list, err := s.platformSvc.ListSecrets(ctx, platformadmin.PlatformSecretListFilter{
		Service:        SecretServiceBifrost,
		IncludeRevoked: true,
		Limit:          100,
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]platformadmin.PlatformSecret, len(list.Items))
	for _, sec := range list.Items {
		if sec.Plane != PlanePlatformManaged {
			continue
		}
		prov := strings.ToLower(strings.TrimSpace(sec.Provider))
		wantName := canonicalSecretName(prov)
		if wantName == "" || sec.Name != wantName {
			continue
		}
		out[prov] = sec
	}
	return out, nil
}

func (s *Service) providerSecretRevisions(ctx context.Context, backendMode string) (map[string]string, error) {
	secByProvider, err := s.bifrostSecretsByProvider(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, 4)
	if backendMode == GoogleBackendVertex {
		if sec, ok := secByProvider[ProviderGoogleVertex]; ok {
			out[ProviderGoogle] = secretVersionLabel(sec, AuthModeADC)
		} else {
			out[ProviderGoogle] = AuthModeADC
		}
	} else {
		if sec, ok := secByProvider[ProviderGoogleAIStudio]; ok {
			out[ProviderGoogle] = secretVersionLabel(sec, "pending")
		} else {
			out[ProviderGoogle] = "pending"
		}
	}
	for _, prov := range []string{ProviderOpenAI, ProviderAnthropic, ProviderXAI} {
		if sec, ok := secByProvider[prov]; ok {
			out[prov] = secretVersionLabel(sec, "pending")
		} else {
			out[prov] = "pending"
		}
	}
	return out, nil
}

func (s *Service) buildGooglePool(doc ConfigDocument, secByProvider map[string]platformadmin.PlatformSecret) ProviderPool {
	if doc.GoogleBackendMode == GoogleBackendAIStudio {
		pool := s.buildKeyedPool(ProviderGoogle, secByProvider[ProviderGoogleAIStudio], doc)
		pool.Provider = ProviderGoogleAIStudio
		pool.GoogleBackendMode = GoogleBackendAIStudio
		return pool
	}
	return s.buildGoogleVertexPool(ProviderGoogle, doc, secByProvider[ProviderGoogleVertex])
}

func (s *Service) buildGoogleVertexPool(providerID string, doc ConfigDocument, sec platformadmin.PlatformSecret) ProviderPool {
	secretRef := strings.TrimSpace(sec.SecretRef)
	if secretRef == "" {
		secretRef = fmt.Sprintf("adc://%s/%s/vertex-ai", doc.DefaultVertexProjectID, doc.DefaultVertexRegion)
	}
	health := "ok"
	if sec.Status == platformadmin.SecretStatusRevoked {
		health = "revoked"
	}
	version := secretVersionLabel(sec, AuthModeADC)
	fp := strings.TrimSpace(sec.Fingerprint)
	if fp == "" {
		fp = AuthModeADC
	}
	var updatedAt *time.Time
	if !sec.UpdatedAt.IsZero() {
		u := sec.UpdatedAt.UTC()
		updatedAt = &u
	}
	return ProviderPool{
		ProviderID:        providerID,
		Provider:          ProviderGoogleVertex,
		Plane:             PlanePlatformManaged,
		CredentialSource:  CredentialSourcePlatformManaged,
		GoogleBackendMode: GoogleBackendVertex,
		AuthMode:          AuthModeADC,
		SecretID:          sec.ID,
		SecretRef:         secretRef,
		Version:           version,
		KMSKeyVersion:     firstNonEmpty(sec.KMSKeyVersion, AuthModeADC),
		Fingerprint:       fp,
		Health:            health,
		CircuitState:      firstNonEmpty(doc.Routing.CircuitBreaker.State, "closed"),
		VertexProjectID:   doc.DefaultVertexProjectID,
		VertexRegion:      doc.DefaultVertexRegion,
		RotatedAt:         sec.RotatedAt,
		RevokedAt:         sec.RevokedAt,
		UpdatedAt:         updatedAt,
	}
}

func (s *Service) buildKeyedPool(providerID string, sec platformadmin.PlatformSecret, doc ConfigDocument) ProviderPool {
	if sec.ID == "" {
		return ProviderPool{
			ProviderID:       providerID,
			Provider:         providerID,
			Plane:            PlanePlatformManaged,
			CredentialSource: CredentialSourcePlatformManaged,
			AuthMode:         AuthModeKMSSecretRef,
			Version:          "v0",
			Fingerprint:      "unset",
			Health:           "pending_ref",
			CircuitState:     firstNonEmpty(doc.Routing.CircuitBreaker.State, "closed"),
		}
	}
	return poolFromSecret(providerID, sec.Provider, sec, doc)
}

func poolFromSecret(providerID, provider string, sec platformadmin.PlatformSecret, doc ConfigDocument) ProviderPool {
	health := deriveSecretHealth(sec)
	version := secretVersionLabel(sec, "v0")
	authMode := AuthModeKMSSecretRef
	if provider == ProviderGoogleVertex || sec.KMSKeyVersion == AuthModeADC || strings.HasPrefix(sec.SecretRef, "adc://") {
		authMode = AuthModeADC
	}
	var updatedAt *time.Time
	if !sec.UpdatedAt.IsZero() {
		u := sec.UpdatedAt.UTC()
		updatedAt = &u
	}
	return ProviderPool{
		ProviderID:       providerID,
		Provider:         firstNonEmpty(provider, providerID),
		Plane:            PlanePlatformManaged,
		CredentialSource: CredentialSourcePlatformManaged,
		AuthMode:         authMode,
		SecretID:         sec.ID,
		SecretRef:        sec.SecretRef,
		Version:          version,
		KMSKeyVersion:    sec.KMSKeyVersion,
		Fingerprint:      sec.Fingerprint,
		Health:           health,
		CircuitState:     firstNonEmpty(doc.Routing.CircuitBreaker.State, "closed"),
		RotatedAt:        sec.RotatedAt,
		RevokedAt:        sec.RevokedAt,
		UpdatedAt:        updatedAt,
	}
}

func deriveSecretHealth(sec platformadmin.PlatformSecret) string {
	switch sec.Status {
	case platformadmin.SecretStatusRevoked:
		return "revoked"
	case platformadmin.SecretStatusActive:
		if h := strings.TrimSpace(sec.Health); h != "" {
			return h
		}
		if strings.TrimSpace(sec.SecretRef) == "" && sec.ActiveVersion <= 0 {
			return "pending_ref"
		}
		if strings.HasPrefix(sec.Fingerprint, "pending:") {
			return "pending_ref"
		}
		return "ok"
	default:
		return "pending_ref"
	}
}

func secretVersionLabel(sec platformadmin.PlatformSecret, fallback string) string {
	if sec.Status == platformadmin.SecretStatusRevoked {
		return "revoked"
	}
	if sec.KMSKeyVersion == AuthModeADC || strings.HasPrefix(sec.SecretRef, "adc://") {
		return AuthModeADC
	}
	if sec.ActiveVersion > 0 {
		return fmt.Sprintf("v%d", sec.ActiveVersion)
	}
	return fallback
}

func resolveProviderTarget(rawProviderID, requestedMode, activeGoogleMode string) (poolID, secretName, secretProvider string, err error) {
	pid := strings.ToLower(strings.TrimSpace(rawProviderID))
	mode := strings.ToLower(strings.TrimSpace(requestedMode))
	if mode != "" && mode != GoogleBackendVertex && mode != GoogleBackendAIStudio {
		return "", "", "", fmt.Errorf("%w: google_backend_mode must be %q or %q", ErrInvalidInput, GoogleBackendVertex, GoogleBackendAIStudio)
	}

	switch pid {
	case ProviderOpenAI:
		return ProviderOpenAI, "bifrost/openai/api_key", ProviderOpenAI, nil
	case ProviderAnthropic:
		return ProviderAnthropic, "bifrost/anthropic/api_key", ProviderAnthropic, nil
	case ProviderXAI:
		return ProviderXAI, "bifrost/xai/api_key", ProviderXAI, nil
	case ProviderGoogleVertex, "vertex":
		return ProviderGoogle, "bifrost/google_vertex/adc_mode", ProviderGoogleVertex, nil
	case ProviderGoogleAIStudio, "gemini", "aistudio":
		return ProviderGoogle, "bifrost/google_ai_studio/api_key", ProviderGoogleAIStudio, nil
	case ProviderGoogle:
		effMode := mode
		if effMode == "" {
			effMode = activeGoogleMode
		}
		if effMode == GoogleBackendAIStudio {
			return ProviderGoogle, "bifrost/google_ai_studio/api_key", ProviderGoogleAIStudio, nil
		}
		return ProviderGoogle, "bifrost/google_vertex/adc_mode", ProviderGoogleVertex, nil
	default:
		return "", "", "", fmt.Errorf("%w: %q", ErrUnknownProvider, rawProviderID)
	}
}

func (s *Service) appendAudit(
	ctx context.Context,
	actor, action, resourceType, resourceID, outcome, reason string,
	meta platformadmin.JSONMap,
) (platformadmin.PlatformAdminAudit, error) {
	var stored platformadmin.PlatformAdminAudit
	run := func(txCtx context.Context) error {
		var err error
		stored, err = s.store.Audit().Append(txCtx, platformadmin.PlatformAdminAudit{
			ID:           platformadmin.NewULID(s.clock),
			At:           s.clock.Now().UTC(),
			Actor:        sanitizeActor(actor),
			Action:       action,
			ResourceType: resourceType,
			ResourceID:   resourceID,
			Outcome:      outcome,
			Reason:       reason,
			Metadata:     meta,
		})
		if err != nil {
			return err
		}
		if s.mirrorAudit != nil {
			if mErr := s.mirrorAudit(txCtx, stored); mErr != nil {
				return mErr
			}
		}
		return nil
	}

	if s.store.InActiveTx(ctx) {
		if err := run(ctx); err != nil {
			return platformadmin.PlatformAdminAudit{}, err
		}
		return stored, nil
	}
	if err := s.store.InSerializedTx(ctx, advisoryLockBifrost, run); err != nil {
		return platformadmin.PlatformAdminAudit{}, err
	}
	return stored, nil
}

func (s *Service) recordLifecycle(action, outcome string, healthz HealthzResult, auditID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lifecycle = lifecycleState{
		LastAction:        action,
		LastActionOutcome: outcome,
		Healthz:           healthz,
		HasHealthz:        true,
		LastAuditID:       auditID,
	}
}

func (s *Service) logOutcome(ctx context.Context, level slog.Level, outcome string, extra ...slog.Attr) {
	if s.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, len(extra)+4)
	attrs = append(attrs,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
	attrs = append(attrs, extra...)
	s.logger.LogAttrs(ctx, level, "platform.bifrost", attrs...)
}

func sanitizeActor(actor string) string {
	trimmed := strings.TrimSpace(actor)
	if trimmed == "" {
		return "system"
	}
	return trimmed
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func stringFromMap(m platformadmin.JSONMap, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func stringSliceFromMap(m platformadmin.JSONMap, key string) []string {
	if m == nil {
		return nil
	}
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	switch typed := v.(type) {
	case []string:
		return append([]string(nil), typed...)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return nil
	}
}

// Keep http import referenced for status code constants if refactored later.
var _ = http.StatusOK

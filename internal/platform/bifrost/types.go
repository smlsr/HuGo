// Package bifrost implements platform-managed Bifrost router administration,
// strict tenant-BYOK vs platform-managed plane separation, explicit Gemini
// backend selection (`google_vertex` ADC vs `google_ai_studio` KMS secret ref),
// Vertex AI enablement/IAM readiness verification, and reload-or-supervised-restart
// orchestration with mandatory post-action `/healthz` verification.
package bifrost

import (
	"errors"
	"fmt"
	"time"
)

const (
	// ServiceName is the canonical Bifrost service identifier reported in status responses.
	ServiceName = "hugo-bifrost"

	// SecretServiceBifrost is the platform_secrets.service tag for Bifrost upstream pools.
	SecretServiceBifrost = "bifrost"

	// PlanePlatformManaged is the sole allowed plane for platform Bifrost state and secrets.
	PlanePlatformManaged = "platform_managed"

	// CredentialSourcePlatformManaged tags platform-funded Inference-as-a-Service usage.
	CredentialSourcePlatformManaged = "platform_managed"
	// CredentialSourceTenantBYOK tags tenant/user BYOK usage (strictly excluded from platform Bifrost pools).
	CredentialSourceTenantBYOK = "tenant_byok"
	// CredentialSourcePlatformNone tags local/non-cloud execution that uses neither
	// platform-managed pools nor tenant BYOK credentials.
	CredentialSourcePlatformNone = "platform_none"

	// GoogleBackendVertex configures Gemini via Vertex AI using ADC / Workload Identity
	// on DefaultVertexProjectID with zero static Gemini API key required.
	GoogleBackendVertex = "google_vertex"
	// GoogleBackendAIStudio configures Gemini via Google AI Studio using KMS-backed GEMINI_API_KEY secret refs.
	GoogleBackendAIStudio = "google_ai_studio"

	// DefaultVertexProjectID is the managed GCP project hosting HuGo's Vertex AI pool.
	DefaultVertexProjectID = "hugo-517401"
	// DefaultVertexRegion is the primary GCP region hosting Vertex AI Gemini endpoints.
	DefaultVertexRegion = "us-central1"

	// ReloadModeReloadOrRestart tries live reload first, falling back to supervised restart.
	ReloadModeReloadOrRestart = "reload_or_restart"
	// ReloadModeReloadOnly attempts live reload only (never falls back to restart).
	ReloadModeReloadOnly = "reload_only"
	// ReloadModeSupervisedRestart always performs a supervised restart.
	ReloadModeSupervisedRestart = "supervised_restart"

	// Canonical platform-managed provider pool identifiers.
	ProviderGoogle         = "google"
	ProviderGoogleVertex   = "google_vertex"
	ProviderGoogleAIStudio = "google_ai_studio"
	ProviderOpenAI         = "openai"
	ProviderAnthropic      = "anthropic"
	ProviderXAI            = "xai"

	// AuthModeADC denotes Application Default Credentials / Workload Identity (no static key).
	AuthModeADC = "adc"
	// AuthModeKMSSecretRef denotes a KMS-envelope-encrypted secret or external GSM/env secret ref.
	AuthModeKMSSecretRef = "kms_secret_ref"
)

var (
	// ErrInvalidInput indicates a malformed request or invalid Bifrost configuration.
	ErrInvalidInput = errors.New("platform bifrost: invalid input")
	// ErrCrossPlaneForbidden indicates an attempt to mix tenant/user BYOK credentials or scope into the platform plane.
	ErrCrossPlaneForbidden = errors.New("platform bifrost: cross-plane tenant_byok credential or scope forbidden")
	// ErrUnknownProvider indicates an unrecognized Bifrost provider pool ID.
	ErrUnknownProvider = errors.New("platform bifrost: unknown provider pool")
	// ErrReloadUnsupported indicates the running Bifrost process does not support live reload.
	ErrReloadUnsupported = errors.New("platform bifrost: live reload unsupported")
	// ErrHealthzFailed indicates post-action /healthz verification failed (fail closed).
	ErrHealthzFailed = errors.New("platform bifrost: post-action /healthz verification failed")
	// ErrVertexNotReady indicates Vertex AI enablement or IAM verification failed.
	ErrVertexNotReady = errors.New("platform bifrost: vertex ai not ready")
	// ErrUnavailable indicates a required backing dependency is unavailable.
	ErrUnavailable = errors.New("platform bifrost: service unavailable")
)

// CircuitBreakerPolicy defines failure thresholds and cooldowns for upstream pools.
type CircuitBreakerPolicy struct {
	FailureThreshold int    `json:"failure_threshold,omitempty"`
	CooldownSeconds  int    `json:"cooldown_seconds,omitempty"`
	HalfOpenMaxCalls int    `json:"half_open_max_calls,omitempty"`
	State            string `json:"state,omitempty"`
}

// RoutingPolicy defines default upstream selection, fallback order, and circuit-breaker rules.
type RoutingPolicy struct {
	DefaultProvider string               `json:"default_provider,omitempty"`
	FallbackOrder   []string             `json:"fallback_order,omitempty"`
	CircuitBreaker  CircuitBreakerPolicy `json:"circuit_breaker"`
}

// ConfigDocument is the persisted platform-managed Bifrost configuration revision.
type ConfigDocument struct {
	Revision               string            `json:"revision"`
	RevisionNumber         int64             `json:"revision_number"`
	Plane                  string            `json:"plane"`
	CredentialSource       string            `json:"credential_source"`
	ConfigText             string            `json:"config_text"`
	GoogleBackendMode      string            `json:"google_backend_mode"`
	DefaultVertexProjectID string            `json:"default_vertex_project_id"`
	DefaultVertexRegion    string            `json:"default_vertex_region"`
	VertexRegions          []string          `json:"vertex_regions,omitempty"`
	ReloadMode             string            `json:"reload_mode"`
	Routing                RoutingPolicy     `json:"routing"`
	SecretRevisions        map[string]string `json:"secret_revisions,omitempty"`
	EnabledModels          []string          `json:"enabled_models,omitempty"`
	EnabledModelsSet       bool              `json:"-"`
	UpdatedBy              string            `json:"updated_by,omitempty"`
	UpdatedAt              time.Time         `json:"updated_at"`
	AuditID                string            `json:"audit_id,omitempty"`
}

// Status reports live platform-managed Bifrost health, pool state, Vertex readiness,
// and latest reload/restart `/healthz` verification evidence.
type Status struct {
	Service             string            `json:"service"`
	Health              string            `json:"health"`
	Plane               string            `json:"plane"`
	CredentialSource    string            `json:"credential_source"`
	Revision            string            `json:"revision"`
	ActiveProviderPools []string          `json:"active_provider_pools"`
	GoogleBackendMode   string            `json:"google_backend_mode"`
	ReloadMode          string            `json:"reload_mode"`
	VertexProjectID     string            `json:"vertex_project_id"`
	VertexRegion        string            `json:"vertex_region"`
	VertexRegions       []string          `json:"vertex_regions,omitempty"`
	VertexAPIEnabled    bool              `json:"vertex_api_enabled"`
	VertexIAMReady      bool              `json:"vertex_iam_ready"`
	Routing             RoutingPolicy     `json:"routing"`
	SecretRevisions     map[string]string `json:"secret_revisions,omitempty"`
	LastAction          string            `json:"last_action"`
	LastActionOutcome   string            `json:"last_action_outcome"`
	HealthzVerified     bool              `json:"healthz_verified"`
	HealthzStatusCode   int               `json:"healthz_status_code"`
	HealthzCheckedAt    *time.Time        `json:"healthz_checked_at,omitempty"`
	UpdatedAt           time.Time         `json:"updated_at"`
	AuditID             string            `json:"audit_id,omitempty"`
}

// ProviderPool is the metadata-only view of one platform-managed Bifrost upstream pool.
// It NEVER carries plaintext secret values.
type ProviderPool struct {
	ProviderID        string     `json:"provider_id"`
	Provider          string     `json:"provider"`
	Plane             string     `json:"plane"`
	CredentialSource  string     `json:"credential_source"`
	GoogleBackendMode string     `json:"google_backend_mode,omitempty"`
	AuthMode          string     `json:"auth_mode"`
	SecretID          string     `json:"secret_id,omitempty"`
	SecretRef         string     `json:"secret_ref,omitempty"`
	Version           string     `json:"version,omitempty"`
	KMSKeyVersion     string     `json:"kms_key_version,omitempty"`
	Fingerprint       string     `json:"fingerprint"`
	Health            string     `json:"health"`
	CircuitState      string     `json:"circuit_state,omitempty"`
	VertexProjectID   string     `json:"vertex_project_id,omitempty"`
	VertexRegion      string     `json:"vertex_region,omitempty"`
	RotatedAt         *time.Time `json:"rotated_at,omitempty"`
	RevokedAt         *time.Time `json:"revoked_at,omitempty"`
	UpdatedAt         *time.Time `json:"updated_at,omitempty"`
	AuditID           string     `json:"audit_id,omitempty"`
}

// ValidationResult describes deterministic config validation or provider connectivity probe outcomes.
type ValidationResult struct {
	OK                bool      `json:"ok"`
	Messages          []string  `json:"messages"`
	Revision          string    `json:"revision,omitempty"`
	ProviderID        string    `json:"provider_id,omitempty"`
	GoogleBackendMode string    `json:"google_backend_mode,omitempty"`
	Health            string    `json:"health,omitempty"`
	LatencyMS         int64     `json:"latency_ms,omitempty"`
	CheckedAt         time.Time `json:"checked_at"`
	AuditID           string    `json:"audit_id,omitempty"`
}

// HealthzResult records one post-action `/healthz` verification probe outcome.
type HealthzResult struct {
	Healthy    bool
	StatusCode int
	Version    string
	Commit     string
	CheckedAt  time.Time
	Detail     string
}

// VertexStatus captures `aiplatform.googleapis.com` enablement and IAM/ADC verification state.
type VertexStatus struct {
	ProjectID  string
	Region     string
	APIEnabled bool
	IAMReady   bool
	AuthMode   string
	Detail     string
}

// ProbeResult captures one upstream provider connectivity probe outcome.
type ProbeResult struct {
	OK        bool
	Health    string
	LatencyMS int64
	Messages  []string
}

// PutConfigInput holds operator input for validating or persisting Bifrost config.
type PutConfigInput struct {
	Actor                  string
	Revision               string
	Plane                  string
	CredentialSource       string
	ConfigText             string
	GoogleBackendMode      string
	DefaultVertexProjectID string
	DefaultVertexRegion    string
	VertexRegions          []string
	ReloadMode             string
	Routing                *RoutingPolicy
	EnabledModels          []string
	EnabledModelsSet       bool
	Reason                 string
	ExtraFields            map[string]any
}

// PutEnabledModelsInput holds operator input to update the Cloud Bifrost Router
// enabled-models allowlist independently of other config fields (CR-034).
type PutEnabledModelsInput struct {
	Actor         string
	EnabledModels []string
	Reason        string
}

// PutProviderSecretInput holds write-only operator input to rotate or bind a platform Bifrost provider key/ref.
type PutProviderSecretInput struct {
	Actor             string
	ProviderID        string
	Plane             string
	CredentialSource  string
	GoogleBackendMode string
	SecretValue       string
	SecretRef         string
	VertexProjectID   string
	VertexRegion      string
	Reason            string
	ExtraFields       map[string]any
}

// RevokeProviderSecretInput holds operator input to revoke a platform Bifrost provider secret.
type RevokeProviderSecretInput struct {
	Actor      string
	ProviderID string
	Reason     string
}

// LifecycleInput holds operator input for Reload or Restart operations.
type LifecycleInput struct {
	Actor  string
	Reason string
}

// DefaultRoutingPolicy returns the standard platform-managed Bifrost routing/fallback/circuit-breaker policy.
func DefaultRoutingPolicy() RoutingPolicy {
	return RoutingPolicy{
		DefaultProvider: ProviderGoogle,
		FallbackOrder:   []string{ProviderGoogle, ProviderAnthropic, ProviderOpenAI, ProviderXAI},
		CircuitBreaker: CircuitBreakerPolicy{
			FailureThreshold: 5,
			CooldownSeconds:  30,
			HalfOpenMaxCalls: 2,
			State:            "closed",
		},
	}
}

// DefaultConfigText builds a clean, deterministic JSON representation of the Bifrost config
// with zero plaintext secrets (referencing only ADC or secret refs).
func DefaultConfigText(backendMode, projectID, region string, routing RoutingPolicy) string {
	if backendMode == "" {
		backendMode = GoogleBackendVertex
	}
	if projectID == "" {
		projectID = DefaultVertexProjectID
	}
	if region == "" {
		region = DefaultVertexRegion
	}
	if backendMode == GoogleBackendAIStudio {
		return fmt.Sprintf(
			`{"plane":"platform_managed","credential_source":"platform_managed","google_backend_mode":"google_ai_studio","providers":{"google_ai_studio":{"auth":"kms_secret_ref","secret_name":"GEMINI_API_KEY"},"openai":{"auth":"kms_secret_ref","secret_name":"OPENAI_API_KEY"},"anthropic":{"auth":"kms_secret_ref","secret_name":"ANTHROPIC_API_KEY"},"xai":{"auth":"kms_secret_ref","secret_name":"XAI_API_KEY"}},"routing":{"default_provider":%q}}`,
			routing.DefaultProvider,
		)
	}
	return fmt.Sprintf(
		`{"plane":"platform_managed","credential_source":"platform_managed","google_backend_mode":"google_vertex","providers":{"vertex":{"auth":"adc","project_id":%q,"region":%q},"openai":{"auth":"kms_secret_ref","secret_name":"OPENAI_API_KEY"},"anthropic":{"auth":"kms_secret_ref","secret_name":"ANTHROPIC_API_KEY"},"xai":{"auth":"kms_secret_ref","secret_name":"XAI_API_KEY"}},"routing":{"default_provider":%q}}`,
		projectID, region, routing.DefaultProvider,
	)
}

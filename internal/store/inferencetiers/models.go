// Package inferencetiers stores and evaluates Tier 2 (Team/Org BYOK, Team/Org Token,
// and Org Admin enabled-models allowlist) and Tier 3 (User Personal BYOK keys and
// personal models) for CR-031, strictly isolated from Tier 1 Platform Bifrost secrets.
package inferencetiers

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/httpx"
)

const (
	// RoutingPlaneCloudBifrost marks inference routed exclusively via HuGo's Cloud Bifrost Router.
	RoutingPlaneCloudBifrost = "cloud_bifrost"
	// RoutingPlaneDirectProvider marks Team BYOK and Personal BYOK routed directly from the
	// bot runtime to the upstream provider without traversing Cloud Bifrost.
	RoutingPlaneDirectProvider = "direct_provider"

	// StatusActive indicates a live vaulted BYOK provider key.
	StatusActive = "active"
	// StatusRevoked indicates a revoked BYOK key whose ciphertext has been scrubbed.
	StatusRevoked = "revoked"

	// AccountKindOrg marks an organization/team account with Team/Org Token & Team BYOK support.
	AccountKindOrg = "org"
	// AccountKindPersonal marks a standalone individual account without Team/Org Token/BYOK.
	AccountKindPersonal = "personal"

	// AAD scope prefixes keeping Team BYOK and User Personal BYOK cryptographically domain-separated
	// from each other and from Tier 1 platform_managed secrets.
	aadScopeTeamByok = "team_byok:"
	aadScopeUserByok = "user_byok:"
)

type accountBlockedError struct{}

func (accountBlockedError) Error() string {
	return "account is blocked or deactivated"
}

func (accountBlockedError) ToProblem() httpx.Problem {
	return httpx.Problem{
		Type:   httpx.DefaultProblemType,
		Title:  http.StatusText(http.StatusForbidden),
		Status: http.StatusForbidden,
		Code:   httpx.CodeAccountBlocked,
		Detail: "account is blocked or deactivated",
	}
}

var (
	// ErrOrgRequired is returned when a standalone personal/individual account attempts
	// to access Team/Org inference controls, Team/Org Token, or Team BYOK credentials.
	ErrOrgRequired = errors.New("team inference and Team BYOK are only available to organization accounts")
	// ErrTeamTokenDisabled is returned when an Org Admin has disabled Team/Org Token access.
	ErrTeamTokenDisabled = errors.New("Team/Org Token inference access is disabled by the Team/Org Admin")
	// ErrTeamByokDisabled is returned when an Org Admin has disabled Team BYOK access.
	ErrTeamByokDisabled = errors.New("Team BYOK access is disabled by the Team/Org Admin")
	// ErrOrgCloudInferenceDisabled is returned when HuGo Cloud Inference (Bifrost) is disabled at the Org level (CR-034).
	ErrOrgCloudInferenceDisabled = errors.New("HuGo Cloud Inference is disabled by Organization policy")
	// ErrPlanCloudInferenceDisabled is returned when the account's subscription plan disables HuGo Cloud Inference (CR-034).
	ErrPlanCloudInferenceDisabled = errors.New("HuGo Cloud Inference is disabled on the account subscription plan")
	// ErrAccountBlocked is returned when the account is placed on the system-protected `blocked` plan (CR-049).
	ErrAccountBlocked error = accountBlockedError{}
	// ErrModelNotEnabledInBifrost is returned when a cloud model is disabled on the Cloud Bifrost Router (CR-034).
	ErrModelNotEnabledInBifrost = errors.New("model is not enabled on the Cloud Bifrost Router")
	// ErrModelNotEnabledInPlan is returned when a cloud model is not permitted by the account's subscription plan (CR-034).
	ErrModelNotEnabledInPlan = errors.New("model is not enabled on the account subscription plan")
	// ErrPersonalByokDisabledByOrg is returned when an Organization disables Personal BYOK tokens for its members (CR-034).
	ErrPersonalByokDisabledByOrg = errors.New("personal BYOK tokens are disabled by Organization policy")
	// ErrModelNotEnabledByOrgAdmin is returned when a model is not in the Org Admin's enabled allowlist.
	ErrModelNotEnabledByOrgAdmin = errors.New("model is not enabled by the Team/Org Admin")
	// ErrKeyRevoked is returned when mutating or binding a revoked BYOK key.
	ErrKeyRevoked = errors.New("BYOK key is revoked")
	// ErrKeyNotSealed is returned when attempting to unseal a metadata-only/unsealed key.
	ErrKeyNotSealed = errors.New("BYOK key has no sealed secret material")
	// ErrCipherUnavailable is returned when the KMS envelope cipher is not configured.
	ErrCipherUnavailable = errors.New("BYOK envelope cipher is unavailable")
	// ErrInvalidInput indicates a caller validation failure.
	ErrInvalidInput = errors.New("invalid input")
)

// Dialect selects PostgreSQL or SQLite DDL/upsert semantics.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

// ValidByokProvider reports whether provider is a supported direct-to-provider BYOK backend.
func ValidByokProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openai", "anthropic", "google", "xai", "compat":
		return true
	default:
		return false
	}
}

// ProviderDisplayName returns the human-readable provider label for UI and API responses.
func ProviderDisplayName(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openai":
		return "OpenAI"
	case "anthropic":
		return "Anthropic"
	case "google", "google_vertex", "google_ai_studio":
		return "Google Gemini"
	case "xai":
		return "xAI (Grok)"
	case "compat":
		return "OpenAI-Compatible"
	case "hugo":
		return "HuGo Inference"
	default:
		p := strings.TrimSpace(provider)
		if p == "" {
			return "Unknown Provider"
		}
		return p
	}
}

// CanonicalPersonalModelRef formats a canonical Tier 3 Personal BYOK model ref.
func CanonicalPersonalModelRef(provider, modelID string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	m := strings.TrimSpace(modelID)
	return "personal_byok:" + p + "/" + m
}

// CanonicalTeamByokModelRef formats a canonical Tier 2 Team BYOK model ref.
func CanonicalTeamByokModelRef(provider, modelID string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	m := strings.TrimSpace(modelID)
	return "team_byok:" + p + "/" + m
}

// CanonicalCloudModelRef formats a canonical Tier 1 / Team Token cloud model ref
// guaranteed to satisfy modelselect.ParseModelRef ("cloud:<provider>/<model>").
func CanonicalCloudModelRef(provider, modelID string) string {
	raw := strings.TrimSpace(modelID)
	if raw == "" {
		return ""
	}
	if len(raw) >= len("cloud:") && strings.EqualFold(raw[:len("cloud:")], "cloud:") {
		raw = strings.TrimSpace(raw[len("cloud:"):])
	}
	if strings.Contains(raw, "/") {
		return "cloud:" + raw
	}
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		p = "hugo"
	}
	return "cloud:" + p + "/" + raw
}

// TrimTeamByokPrefix strips either "team_byok:" or "org_byok:" (case-insensitive).
func TrimTeamByokPrefix(ref string) string {
	s := strings.TrimSpace(ref)
	low := strings.ToLower(s)
	switch {
	case strings.HasPrefix(low, "team_byok:"):
		return strings.TrimSpace(s[len("team_byok:"):])
	case strings.HasPrefix(low, "org_byok:"):
		return strings.TrimSpace(s[len("org_byok:"):])
	default:
		return s
	}
}

// IsBYOKModelRef reports whether modelRef targets a BYOK or local direct-to-provider
// model that must NEVER route through Cloud Bifrost. Repeated leading "cloud:" prefixes
// are stripped first so smuggled refs like "cloud:cloud:team_byok:..." fail closed.
func IsBYOKModelRef(modelRef string) bool {
	low := strings.ToLower(strings.TrimSpace(modelRef))
	for strings.HasPrefix(low, "cloud:") {
		low = strings.TrimSpace(low[len("cloud:"):])
	}
	for _, prefix := range []string{
		"local:",
		"team_byok:",
		"org_byok:",
		"user_byok:",
		"personal_byok:",
		"byok:",
	} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return false
}

// IsTeamByokModelRef reports whether modelRef targets a Tier 2 Team/Org BYOK model.
func IsTeamByokModelRef(modelRef string) bool {
	low := strings.ToLower(strings.TrimSpace(modelRef))
	return strings.HasPrefix(low, "team_byok:") || strings.HasPrefix(low, "org_byok:")
}

// IsPersonalByokModelRef reports whether modelRef targets a Tier 3 User Personal BYOK model.
func IsPersonalByokModelRef(modelRef string) bool {
	low := strings.ToLower(strings.TrimSpace(modelRef))
	return strings.HasPrefix(low, "personal_byok:") || strings.HasPrefix(low, "user_byok:")
}

// NormalizeModelToken strips optional "cloud:" prefix and lowercases for allowlist matching.
func NormalizeModelToken(ref string) string {
	s := strings.ToLower(strings.TrimSpace(ref))
	s = strings.TrimPrefix(s, "cloud:")
	return strings.TrimSpace(s)
}

// ModelMatchesAllowlist checks whether a model ID or any of its aliases is present
// in an Org Admin's explicit enabled_models allowlist.
func ModelMatchesAllowlist(modelID string, aliases []string, enabledModels []string) bool {
	if len(enabledModels) == 0 {
		return false
	}
	allowed := make(map[string]struct{}, len(enabledModels)*2)
	for _, entry := range enabledModels {
		trimmed := strings.ToLower(strings.TrimSpace(entry))
		if trimmed == "" {
			continue
		}
		allowed[trimmed] = struct{}{}
		allowed[NormalizeModelToken(trimmed)] = struct{}{}
		if IsTeamByokModelRef(trimmed) {
			rest := TrimTeamByokPrefix(trimmed)
			allowed["team_byok:"+rest] = struct{}{}
			allowed["org_byok:"+rest] = struct{}{}
		}
		// Also accept suffix after provider/ if both sides omit/include provider prefix for cloud models.
		if !IsBYOKModelRef(trimmed) {
			norm := NormalizeModelToken(trimmed)
			if idx := strings.IndexByte(norm, '/'); idx > 0 && !strings.HasPrefix(norm, "hugo/") {
				allowed[norm[idx+1:]] = struct{}{}
			}
		}
	}

	candidates := make([]string, 0, 1+len(aliases))
	candidates = append(candidates, modelID)
	candidates = append(candidates, aliases...)
	for _, c := range candidates {
		raw := strings.ToLower(strings.TrimSpace(c))
		if raw == "" {
			continue
		}
		if _, ok := allowed[raw]; ok {
			return true
		}
		norm := NormalizeModelToken(raw)
		if _, ok := allowed[norm]; ok {
			return true
		}
		if !IsBYOKModelRef(raw) {
			if idx := strings.IndexByte(norm, '/'); idx > 0 && !strings.HasPrefix(norm, "hugo/") {
				if _, ok := allowed[norm[idx+1:]]; ok {
					return true
				}
			}
		}
	}
	return false
}

// FingerprintSecret returns a deterministic, non-reversible fingerprint for a BYOK API key.
func FingerprintSecret(plaintext string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(plaintext)))
	return "sha256:" + hex.EncodeToString(sum[:8])
}

// AccountInfo holds non-secret account metadata needed for tier scoping and UI display.
type AccountInfo struct {
	ID     string
	Slug   string
	Name   string
	Kind   string
	PlanID string
}

// UserInfo holds non-secret user metadata for UI display.
type UserInfo struct {
	ID          string
	Email       string
	DisplayName string
}

// TeamInferencePolicy mirrors team_inference_policies.
// Pointer booleans CloudInferenceEnabled and AllowPersonalByok default to true
// when nil (preserving backwards compatibility for partial struct literals and
// existing DB values during PutTeamPolicy updates).
type TeamInferencePolicy struct {
	AccountID               string
	TeamTokenEnabled        bool
	TeamByokEnabled         bool
	CloudInferenceEnabled   *bool
	AllowPersonalByok       *bool
	EnabledModelsRestricted *bool
	MonthlyBudgetMicros     int64
	EnabledModels           []string
	Version                 int64
	UpdatedBy               string
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

// IsCloudInferenceEnabled returns whether Org-level Cloud Inference is enabled (default true).
func (p TeamInferencePolicy) IsCloudInferenceEnabled() bool {
	if p.CloudInferenceEnabled == nil {
		return true
	}
	return *p.CloudInferenceEnabled
}

// IsPersonalByokAllowed returns whether Org members may use Personal BYOK tokens (default true).
func (p TeamInferencePolicy) IsPersonalByokAllowed() bool {
	if p.AllowPersonalByok == nil {
		return true
	}
	return *p.AllowPersonalByok
}

// IsEnabledModelsRestricted reports whether EnabledModels acts as an explicit
// allowlist (true by default for Org Admin saved policies; false when a row was
// created solely by Platform Admin Org governance defaults before an Org Admin
// configured an explicit allowlist).
func (p TeamInferencePolicy) IsEnabledModelsRestricted() bool {
	if p.EnabledModelsRestricted == nil {
		return true
	}
	return *p.EnabledModelsRestricted
}

// BoolPtr returns a pointer to v.
func BoolPtr(v bool) *bool { return &v }

// CloudInferenceGovernance captures the resolved 4-layer Cloud Inference and
// Personal BYOK governance state for an account (Bifrost Router -> Plan -> Org Policy).
type CloudInferenceGovernance struct {
	Account                  AccountInfo
	BifrostModelsConfigured  bool
	BifrostEnabledModels     []string
	PlanHugoInferenceEnabled bool
	PlanModelsConfigured     bool
	PlanCloudInferenceModels []string
	OrgPolicyFound           bool
	OrgPolicy                TeamInferencePolicy
	OrgCloudInferenceEnabled bool
	AllowPersonalByok        bool
	CloudInferenceEnabled    bool
	PersonalTokensAllowed    bool
}

// TeamByokKey mirrors team_byok_keys. Ciphertext and DEKWrapped are never serialized or logged.
type TeamByokKey struct {
	ID            string     `json:"id"`
	AccountID     string     `json:"account_id"`
	Provider      string     `json:"provider"`
	Label         string     `json:"label"`
	BaseURL       string     `json:"base_url,omitempty"`
	Fingerprint   string     `json:"fingerprint"`
	Ciphertext    []byte     `json:"-"`
	DEKWrapped    []byte     `json:"-"`
	KMSKeyVersion string     `json:"kms_key_version,omitempty"`
	Status        string     `json:"status"`
	CreatedBy     string     `json:"created_by,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	RotatedAt     *time.Time `json:"rotated_at,omitempty"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	Version       int64      `json:"version"`
}

// LogValue redacts encrypted blobs from structured logs.
func (k TeamByokKey) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", k.ID),
		slog.String("account_id", k.AccountID),
		slog.String("provider", k.Provider),
		slog.String("status", k.Status),
		slog.String("fingerprint", k.Fingerprint),
		slog.Int64("version", k.Version),
		slog.String("ciphertext", "[REDACTED]"),
	)
}

// UserByokKey mirrors user_byok_keys. Ciphertext and DEKWrapped are never serialized or logged.
type UserByokKey struct {
	ID            string     `json:"id"`
	AccountID     string     `json:"account_id"`
	UserID        string     `json:"user_id"`
	Provider      string     `json:"provider"`
	Label         string     `json:"label"`
	BaseURL       string     `json:"base_url,omitempty"`
	Fingerprint   string     `json:"fingerprint"`
	Ciphertext    []byte     `json:"-"`
	DEKWrapped    []byte     `json:"-"`
	KMSKeyVersion string     `json:"kms_key_version,omitempty"`
	Status        string     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	RotatedAt     *time.Time `json:"rotated_at,omitempty"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	Version       int64      `json:"version"`
}

// LogValue redacts encrypted blobs from structured logs.
func (k UserByokKey) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", k.ID),
		slog.String("account_id", k.AccountID),
		slog.String("user_id", k.UserID),
		slog.String("provider", k.Provider),
		slog.String("status", k.Status),
		slog.String("fingerprint", k.Fingerprint),
		slog.Int64("version", k.Version),
		slog.String("ciphertext", "[REDACTED]"),
	)
}

// UserByokModel mirrors user_byok_models.
type UserByokModel struct {
	ID             string    `json:"id"`
	AccountID      string    `json:"account_id"`
	UserID         string    `json:"user_id"`
	KeyID          string    `json:"key_id"`
	Provider       string    `json:"provider"`
	ModelID        string    `json:"model_id"`
	DisplayName    string    `json:"display_name"`
	ModelRef       string    `json:"model_ref"`
	Enabled        bool      `json:"enabled"`
	SupportsTools  bool      `json:"supports_tools"`
	SupportsVision bool      `json:"supports_vision"`
	ContextWindow  int32     `json:"context_window"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// UserByokModelPatch carries optional partial updates for a Personal BYOK model.
type UserByokModelPatch struct {
	DisplayName    *string
	Enabled        *bool
	SupportsTools  *bool
	SupportsVision *bool
	ContextWindow  *int32
}

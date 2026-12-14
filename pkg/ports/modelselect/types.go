// Package modelselect defines transport-agnostic types, validators, sentinel
// errors, and hexagonal port interfaces for CR-010 dynamic model selection,
// natural-language routing profiles, account model governance policies,
// short-TTL staged prompt caching (F22), and non-content selection receipts.
package modelselect

import (
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// MinProfileInstructionsLen is the minimum UTF-8 character count for
	// natural-language model profile instructions.
	MinProfileInstructionsLen = 1

	// MaxProfileInstructionsLen is the maximum UTF-8 character count for
	// natural-language model profile instructions (SCHEMA.md, D-068).
	MaxProfileInstructionsLen = 4000

	// DefaultStageTTL is the default short-TTL lifetime for a staged cloud
	// prompt payload in Redis (INFERENCE_STAGE_TTL_SECONDS = 120, D-067).
	DefaultStageTTL = 120 * time.Second

	// MinStageTTL is the minimum clamped stage TTL (30s, D-067).
	MinStageTTL = 30 * time.Second

	// MaxStageTTL is the maximum clamped stage TTL (300s, D-067).
	MaxStageTTL = 300 * time.Second

	// DefaultStageMaxBytes is the default maximum byte length of a staged prompt
	// payload (INFERENCE_STAGE_MAX_BYTES = 1 MiB, D-067).
	DefaultStageMaxBytes = 1 << 20
)

// Sentinel errors returned by modelselect ports and mapped to RFC 9457
// problem+json responses by internal/httpx and CAP-MDL-API.
var (
	// ErrInvalidModelRef indicates a malformed or un-namespaced model reference.
	// It wraps ports.ErrInvalidInput so callers can match either sentinel.
	ErrInvalidModelRef = fmt.Errorf("%w: invalid model reference", ports.ErrInvalidInput)

	// ErrModelPolicyViolation indicates that an account, role, or bot model
	// governance policy forbids the requested selection (mapped to HTTP 403).
	ErrModelPolicyViolation = errors.New("modelselect: model policy violation")

	// ErrModelNotAllowed indicates that a specific cloud or local model or
	// provider is outside the effective policy allowlist or cost ceiling (HTTP 403).
	ErrModelNotAllowed = errors.New("modelselect: model not allowed by policy")

	// ErrStageExpired indicates that a staged prompt entry has expired past its
	// short TTL or was evicted before consumption (mapped to HTTP 410).
	ErrStageExpired = errors.New("modelselect: staged prompt expired")

	// ErrStageConsumed indicates that a single-use staged prompt entry was
	// already consumed by an earlier request (mapped to HTTP 410).
	ErrStageConsumed = errors.New("modelselect: staged prompt already consumed")

	// ErrStagePayloadTooLarge indicates that a prompt payload exceeds the
	// configured staging byte cap (mapped to HTTP 413).
	ErrStagePayloadTooLarge = errors.New("modelselect: staged prompt payload too large")

	// ErrProfileLocked indicates that a profile is locked by org governance or
	// that a profile_locked policy forbids overriding it (mapped to HTTP 403).
	ErrProfileLocked = errors.New("modelselect: model profile is locked by organization policy")

	// ErrProfileInUse indicates that a profile cannot be deleted because it is
	// referenced by an active account_model_policies.locked_profile_id (HTTP 409).
	ErrProfileInUse = fmt.Errorf("%w: model profile is referenced by an active policy", ports.ErrConflict)
)

// InvalidModelRefError is a typed validation error returned by ParseModelRef
// and FormatModelRef when a model reference violates the canonical
// "cloud:<provider>/<model>" or "local:<engine>/<model>" format.
type InvalidModelRefError struct {
	Raw    string
	Reason string
}

// Error formats a concise, bounded validation message without echoing unbounded input.
func (e *InvalidModelRefError) Error() string {
	raw := e.Raw
	if len(raw) > 128 {
		raw = raw[:128] + "..."
	}
	if e.Reason == "" {
		return fmt.Sprintf("%s: %q", ErrInvalidModelRef.Error(), raw)
	}
	return fmt.Sprintf("%s (%s): %q", ErrInvalidModelRef.Error(), e.Reason, raw)
}

// Unwrap allows errors.Is matching against ErrInvalidModelRef and ports.ErrInvalidInput.
func (e *InvalidModelRefError) Unwrap() error {
	return ErrInvalidModelRef
}

// SelectionMode identifies how a prompt, conversation, or bot selects a model.
type SelectionMode string

const (
	// SelectionModeCloud delegates routing to managed HUGO Cloud auto-selection.
	SelectionModeCloud SelectionMode = "cloud"
	// SelectionModeProfile routes using natural-language instructions from a stored or ad-hoc profile.
	SelectionModeProfile SelectionMode = "profile"
	// SelectionModeManual pins an explicit canonical cloud:* or local:* model reference.
	SelectionModeManual SelectionMode = "manual"
)

// AllSelectionModes returns all canonical SelectionMode values in stable order.
func AllSelectionModes() []SelectionMode {
	return []SelectionMode{
		SelectionModeCloud,
		SelectionModeProfile,
		SelectionModeManual,
	}
}

// Valid reports whether m is a known SelectionMode.
func (m SelectionMode) Valid() bool {
	switch m {
	case SelectionModeCloud, SelectionModeProfile, SelectionModeManual:
		return true
	default:
		return false
	}
}

// ProviderScope identifies whether a model executes via metered HUGO Cloud
// inference or via a paired local hugod engine / BYOK key.
type ProviderScope string

const (
	// ProviderScopeCloud targets metered HUGO Inference through hugo-cloud/Bifrost.
	ProviderScopeCloud ProviderScope = "cloud"
	// ProviderScopeLocal targets paired local hugod BYOK keys or local engines (Ollama/vLLM/MLX/ACP).
	ProviderScopeLocal ProviderScope = "local"
	// ProviderScopeTeamBYOK targets direct-to-provider Team/Org BYOK keys (CR-031; bypasses Cloud Bifrost).
	ProviderScopeTeamBYOK ProviderScope = "team_byok"
	// ProviderScopePersonalBYOK targets direct-to-provider User Personal BYOK keys (CR-031; bypasses Cloud Bifrost).
	ProviderScopePersonalBYOK ProviderScope = "personal_byok"
)

// Valid reports whether s is a canonical ProviderScope.
func (s ProviderScope) Valid() bool {
	switch s {
	case ProviderScopeCloud, ProviderScopeLocal, ProviderScopeTeamBYOK, ProviderScopePersonalBYOK:
		return true
	default:
		return false
	}
}

// LockMode governs how tightly an organization constrains model selection (D-068).
type LockMode string

const (
	// LockModeUnrestricted allows all modes, custom profile text, and local BYOK.
	LockModeUnrestricted LockMode = "unrestricted"
	// LockModeCurated filters modes, models, local providers, effort, and cost tier.
	LockModeCurated LockMode = "curated"
	// LockModeProfileLocked forces all turns through a mandatory locked_profile_id.
	LockModeProfileLocked LockMode = "profile_locked"
	// LockModeCloudAutoOnly enforces Auto Lockdown: cloud auto only, zero user choice.
	LockModeCloudAutoOnly LockMode = "cloud_auto_only"
)

// Valid reports whether l is a known LockMode.
func (l LockMode) Valid() bool {
	switch l {
	case LockModeUnrestricted, LockModeCurated, LockModeProfileLocked, LockModeCloudAutoOnly:
		return true
	default:
		return false
	}
}

// Strictness returns a monotonically increasing rank used for strictest-wins
// policy intersection: unrestricted (0) < curated (1) < profile_locked (2) < cloud_auto_only (3).
func (l LockMode) Strictness() int {
	switch l {
	case LockModeUnrestricted:
		return 0
	case LockModeCurated:
		return 1
	case LockModeProfileLocked:
		return 2
	case LockModeCloudAutoOnly:
		return 3
	default:
		return -1
	}
}

// ReasoningEffort controls adaptive or explicit model reasoning depth.
type ReasoningEffort string

const (
	ReasoningEffortAuto   ReasoningEffort = "auto"
	ReasoningEffortNone   ReasoningEffort = "none"
	ReasoningEffortLow    ReasoningEffort = "low"
	ReasoningEffortMedium ReasoningEffort = "medium"
	ReasoningEffortHigh   ReasoningEffort = "high"
	ReasoningEffortMax    ReasoningEffort = "max"
)

// Valid reports whether e is a known ReasoningEffort.
func (e ReasoningEffort) Valid() bool {
	switch e {
	case ReasoningEffortAuto,
		ReasoningEffortNone,
		ReasoningEffortLow,
		ReasoningEffortMedium,
		ReasoningEffortHigh,
		ReasoningEffortMax:
		return true
	default:
		return false
	}
}

// CeilingRank returns the relative upper-bound strictness of e when used as a
// maximum reasoning ceiling (none=0 < low=1 < medium=2 < high=3 < max/auto=4).
func (e ReasoningEffort) CeilingRank() int {
	switch e {
	case ReasoningEffortNone:
		return 0
	case ReasoningEffortLow:
		return 1
	case ReasoningEffortMedium:
		return 2
	case ReasoningEffortHigh:
		return 3
	case ReasoningEffortMax, ReasoningEffortAuto, "":
		return 4
	default:
		return -1
	}
}

// MinReasoningEffortCeiling returns the stricter (lower) reasoning effort ceiling.
func MinReasoningEffortCeiling(a, b ReasoningEffort) ReasoningEffort {
	if a == "" || a == ReasoningEffortAuto {
		if b == "" || b == ReasoningEffortAuto {
			return ReasoningEffortMax
		}
		return b
	}
	if b == "" || b == ReasoningEffortAuto {
		return a
	}
	if b.CeilingRank() < a.CeilingRank() {
		return b
	}
	return a
}

// ClampReasoningEffort clamps requested so it never exceeds maxCeiling.
func ClampReasoningEffort(requested, maxCeiling ReasoningEffort) ReasoningEffort {
	if requested == "" {
		requested = ReasoningEffortAuto
	}
	if maxCeiling == "" || maxCeiling == ReasoningEffortAuto || maxCeiling == ReasoningEffortMax {
		return requested
	}
	if maxCeiling == ReasoningEffortNone {
		return ReasoningEffortNone
	}
	if requested == ReasoningEffortAuto {
		return ReasoningEffortAuto
	}
	if requested.CeilingRank() > maxCeiling.CeilingRank() {
		return maxCeiling
	}
	return requested
}

// CostTier classifies metered or local model cost tiers for policy ceilings.
type CostTier string

const (
	CostTierEconomy   CostTier = "economy"
	CostTierStandard  CostTier = "standard"
	CostTierFlagship  CostTier = "flagship"
	CostTierUnlimited CostTier = "unlimited"
)

// Valid reports whether c is a known CostTier.
func (c CostTier) Valid() bool {
	switch c {
	case CostTierEconomy, CostTierStandard, CostTierFlagship, CostTierUnlimited:
		return true
	default:
		return false
	}
}

// Rank returns the ordering rank of c (economy=0 < standard=1 < flagship=2 < unlimited=3).
func (c CostTier) Rank() int {
	switch c {
	case CostTierEconomy:
		return 0
	case CostTierStandard:
		return 1
	case CostTierFlagship:
		return 2
	case CostTierUnlimited, "":
		return 3
	default:
		return -1
	}
}

// MinCostTier returns the stricter (lower) cost tier ceiling.
func MinCostTier(a, b CostTier) CostTier {
	if a == "" {
		a = CostTierUnlimited
	}
	if b == "" {
		b = CostTierUnlimited
	}
	if b.Rank() < a.Rank() {
		return b
	}
	return a
}

// ProfileScope identifies the visibility and governance scope of a ModelProfile.
type ProfileScope string

const (
	ProfileScopeUser    ProfileScope = "user"
	ProfileScopeBot     ProfileScope = "bot"
	ProfileScopeAccount ProfileScope = "account"
)

// Valid reports whether s is a known ProfileScope.
func (s ProfileScope) Valid() bool {
	switch s {
	case ProfileScopeUser, ProfileScopeBot, ProfileScopeAccount:
		return true
	default:
		return false
	}
}

// DecisionSource records which mechanism produced a SelectDecision.
type DecisionSource string

const (
	DecisionSourceDirect            DecisionSource = "direct"
	DecisionSourceRouterFast        DecisionSource = "router_fast"
	DecisionSourceFallbackHeuristic DecisionSource = "fallback_heuristic"
)

// Valid reports whether s is a known DecisionSource.
func (s DecisionSource) Valid() bool {
	switch s {
	case DecisionSourceDirect, DecisionSourceRouterFast, DecisionSourceFallbackHeuristic:
		return true
	default:
		return false
	}
}

// ComplexityTier classifies estimated task complexity reported by the classifier.
type ComplexityTier string

const (
	ComplexityEasy   ComplexityTier = "easy"
	ComplexityMedium ComplexityTier = "medium"
	ComplexityLarge  ComplexityTier = "large"
	ComplexityExpert ComplexityTier = "expert"
)

// Valid reports whether c is a known ComplexityTier.
func (c ComplexityTier) Valid() bool {
	switch c {
	case ComplexityEasy, ComplexityMedium, ComplexityLarge, ComplexityExpert:
		return true
	default:
		return false
	}
}

// NamespacedModelRef is a parsed canonical model identifier strictly formatted
// as "cloud:<provider>/<model>" or "local:<engine>/<model>" (D-065).
type NamespacedModelRef struct {
	Scope    ProviderScope `json:"scope"`
	Provider string        `json:"provider"`
	Model    string        `json:"model"`
}

// IsZero reports whether all components of r are empty.
func (r NamespacedModelRef) IsZero() bool {
	return r.Scope == "" && r.Provider == "" && r.Model == ""
}

// String formats r into its canonical "<scope>:<provider>/<model>" representation.
func (r NamespacedModelRef) String() string {
	if r.Scope == "" || r.Provider == "" || r.Model == "" {
		return ""
	}
	return string(r.Scope) + ":" + r.Provider + "/" + r.Model
}

// ModelID returns the "<provider>/<model>" portion without the scope namespace.
func (r NamespacedModelRef) ModelID() string {
	if r.Provider == "" || r.Model == "" {
		return ""
	}
	return r.Provider + "/" + r.Model
}

// Validate checks that every component of r obeys canonical namespacing rules.
func (r NamespacedModelRef) Validate() error {
	raw := r.String()
	if !r.Scope.Valid() {
		return &InvalidModelRefError{Raw: raw, Reason: "scope must be 'cloud' or 'local'"}
	}
	if err := validateProviderSegment(r.Provider, raw); err != nil {
		return err
	}
	if err := validateModelSegment(r.Model, raw); err != nil {
		return err
	}
	return nil
}

// MarshalText encodes r as its canonical "<scope>:<provider>/<model>" string.
func (r NamespacedModelRef) MarshalText() ([]byte, error) {
	if r.IsZero() {
		return []byte{}, nil
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return []byte(r.String()), nil
}

// UnmarshalText parses a canonical "<scope>:<provider>/<model>" string into r.
func (r *NamespacedModelRef) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*r = NamespacedModelRef{}
		return nil
	}
	parsed, err := ParseModelRef(string(text))
	if err != nil {
		return err
	}
	*r = parsed
	return nil
}

// ParseModelRef parses and validates a canonical "cloud:<provider>/<model>" or
// "local:<engine>/<model>" identifier. Un-namespaced, empty, or malformed refs
// return a typed *InvalidModelRefError wrapping ErrInvalidModelRef and
// ports.ErrInvalidInput.
func ParseModelRef(raw string) (NamespacedModelRef, error) {
	if raw == "" {
		return NamespacedModelRef{}, &InvalidModelRefError{Raw: raw, Reason: "empty model reference"}
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return NamespacedModelRef{}, &InvalidModelRefError{Raw: raw, Reason: "must not contain whitespace or control characters"}
		}
	}

	scopeRaw, rest, hasColon := strings.Cut(raw, ":")
	if !hasColon {
		return NamespacedModelRef{}, &InvalidModelRefError{Raw: raw, Reason: "missing 'cloud:' or 'local:' namespace prefix"}
	}
	scope := ProviderScope(scopeRaw)
	if !scope.Valid() {
		return NamespacedModelRef{}, &InvalidModelRefError{Raw: raw, Reason: "unsupported namespace prefix; expected 'cloud' or 'local'"}
	}
	if rest == "" {
		return NamespacedModelRef{}, &InvalidModelRefError{Raw: raw, Reason: "missing provider/model after namespace prefix"}
	}

	provider, model, hasSlash := strings.Cut(rest, "/")
	if !hasSlash {
		return NamespacedModelRef{}, &InvalidModelRefError{Raw: raw, Reason: "expected '<provider>/<model>' after namespace prefix"}
	}
	if err := validateProviderSegment(provider, raw); err != nil {
		return NamespacedModelRef{}, err
	}
	if err := validateModelSegment(model, raw); err != nil {
		return NamespacedModelRef{}, err
	}
	return NamespacedModelRef{
		Scope:    scope,
		Provider: provider,
		Model:    model,
	}, nil
}

// FormatModelRef validates scope, provider, and model and returns the canonical
// "<scope>:<provider>/<model>" string.
func FormatModelRef(scope ProviderScope, provider, model string) (string, error) {
	ref := NamespacedModelRef{
		Scope:    scope,
		Provider: provider,
		Model:    model,
	}
	if err := ref.Validate(); err != nil {
		return "", err
	}
	return ref.String(), nil
}

func validateProviderSegment(provider, raw string) error {
	if provider == "" {
		return &InvalidModelRefError{Raw: raw, Reason: "provider/engine segment must not be empty"}
	}
	if strings.Contains(provider, "..") {
		return &InvalidModelRefError{Raw: raw, Reason: "provider/engine segment must not contain '..'"}
	}
	for i, r := range provider {
		isLower := r >= 'a' && r <= 'z'
		isDigit := r >= '0' && r <= '9'
		if i == 0 && !isLower && !isDigit {
			return &InvalidModelRefError{Raw: raw, Reason: "provider/engine must start with a lowercase alphanumeric character"}
		}
		if !isLower && !isDigit && r != '-' && r != '_' && r != '.' {
			return &InvalidModelRefError{Raw: raw, Reason: "provider/engine contains invalid character"}
		}
	}
	return nil
}

func validateModelSegment(model, raw string) error {
	if model == "" {
		return &InvalidModelRefError{Raw: raw, Reason: "model segment must not be empty"}
	}
	if strings.HasPrefix(model, "/") || strings.HasSuffix(model, "/") {
		return &InvalidModelRefError{Raw: raw, Reason: "model segment must not start or end with '/'"}
	}
	segments := strings.Split(model, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return &InvalidModelRefError{Raw: raw, Reason: "model segment contains empty or traversal path component"}
		}
		for i, r := range seg {
			isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
			if i == 0 && !isAlphaNum {
				return &InvalidModelRefError{Raw: raw, Reason: "model path segment must start with an alphanumeric character"}
			}
			if !isAlphaNum && r != '-' && r != '_' && r != '.' && r != ':' && r != '@' && r != '+' {
				return &InvalidModelRefError{Raw: raw, Reason: "model segment contains invalid character"}
			}
		}
	}
	return nil
}

// ClampStageTTL normalizes a staging TTL into [MinStageTTL, MaxStageTTL],
// applying DefaultStageTTL when d <= 0.
func ClampStageTTL(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultStageTTL
	}
	if d < MinStageTTL {
		return MinStageTTL
	}
	if d > MaxStageTTL {
		return MaxStageTTL
	}
	return d
}

// ModelSelection is the structured selector carried on bots.default_selection,
// conversations.active_selection, and per-prompt chat composer submissions (D-065).
type ModelSelection struct {
	Mode            SelectionMode   `json:"mode"`
	ProfileID       string          `json:"profile_id,omitempty"`
	ProfileText     string          `json:"profile_text,omitempty"`
	ModelRef        string          `json:"model_ref,omitempty"`
	ReasoningEffort ReasoningEffort `json:"reasoning_effort,omitempty"`
}

// ValidateModelSelection validates structural invariants on a ModelSelection.
func ValidateModelSelection(s ModelSelection) error {
	if !s.Mode.Valid() {
		return fmt.Errorf("%w: invalid selection mode %q", ports.ErrInvalidInput, s.Mode)
	}
	if s.ReasoningEffort != "" && !s.ReasoningEffort.Valid() {
		return fmt.Errorf("%w: invalid reasoning effort %q", ports.ErrInvalidInput, s.ReasoningEffort)
	}
	profileID := strings.TrimSpace(s.ProfileID)
	profileText := strings.TrimSpace(s.ProfileText)
	modelRef := strings.TrimSpace(s.ModelRef)

	switch s.Mode {
	case SelectionModeCloud:
		if profileID != "" || profileText != "" || modelRef != "" {
			return fmt.Errorf("%w: cloud mode must not set profile_id, profile_text, or model_ref", ports.ErrInvalidInput)
		}
	case SelectionModeProfile:
		if modelRef != "" {
			return fmt.Errorf("%w: profile mode must not set model_ref", ports.ErrInvalidInput)
		}
		if (profileID == "") == (profileText == "") {
			return fmt.Errorf("%w: profile mode requires exactly one of profile_id or profile_text", ports.ErrInvalidInput)
		}
		if profileText != "" {
			n := utf8.RuneCountInString(s.ProfileText)
			if n < MinProfileInstructionsLen || n > MaxProfileInstructionsLen {
				return fmt.Errorf("%w: profile_text must be %d..%d characters", ports.ErrInvalidInput, MinProfileInstructionsLen, MaxProfileInstructionsLen)
			}
		}
	case SelectionModeManual:
		if profileID != "" || profileText != "" {
			return fmt.Errorf("%w: manual mode must not set profile_id or profile_text", ports.ErrInvalidInput)
		}
		if _, err := ParseModelRef(s.ModelRef); err != nil {
			return err
		}
	}
	return nil
}

// ModelProfile represents a stored natural-language model routing profile
// (model_profiles table in docs/spec/SCHEMA.md).
type ModelProfile struct {
	ID                     string          `json:"id"`
	AccountID              string          `json:"account_id"`
	Scope                  ProfileScope    `json:"scope"`
	OwnerUserID            string          `json:"owner_user_id"`
	BotID                  string          `json:"bot_id,omitempty"`
	Name                   string          `json:"name"`
	Slug                   string          `json:"slug"`
	Description            string          `json:"description,omitempty"`
	Instructions           string          `json:"instructions"`
	FallbackModelRef       string          `json:"fallback_model_ref"`
	DefaultReasoningEffort ReasoningEffort `json:"default_reasoning_effort"`
	IsDefault              bool            `json:"is_default"`
	LockedByOrg            bool            `json:"locked_by_org"`
	Version                int64           `json:"version"`
	CreatedAt              time.Time       `json:"created_at"`
	UpdatedAt              time.Time       `json:"updated_at"`
	DeletedAt              *time.Time      `json:"deleted_at,omitempty"`
}

// ValidateModelProfile validates schema constraints for a ModelProfile.
func ValidateModelProfile(p ModelProfile) error {
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("%w: profile id is required", ports.ErrInvalidInput)
	}
	if !p.Scope.Valid() {
		return fmt.Errorf("%w: invalid profile scope %q", ports.ErrInvalidInput, p.Scope)
	}
	if strings.TrimSpace(p.OwnerUserID) == "" {
		return fmt.Errorf("%w: owner_user_id is required", ports.ErrInvalidInput)
	}
	botID := strings.TrimSpace(p.BotID)
	if p.Scope == ProfileScopeBot && botID == "" {
		return fmt.Errorf("%w: bot_id is required when scope is 'bot'", ports.ErrInvalidInput)
	}
	if p.Scope != ProfileScopeBot && botID != "" {
		return fmt.Errorf("%w: bot_id must be empty when scope is %q", ports.ErrInvalidInput, p.Scope)
	}
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("%w: profile name is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(p.Slug) == "" {
		return fmt.Errorf("%w: profile slug is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(p.Instructions) == "" {
		return fmt.Errorf("%w: profile instructions are required", ports.ErrInvalidInput)
	}
	n := utf8.RuneCountInString(p.Instructions)
	if n < MinProfileInstructionsLen || n > MaxProfileInstructionsLen {
		return fmt.Errorf("%w: profile instructions must be %d..%d characters", ports.ErrInvalidInput, MinProfileInstructionsLen, MaxProfileInstructionsLen)
	}
	if _, err := ParseModelRef(p.FallbackModelRef); err != nil {
		return err
	}
	if !p.DefaultReasoningEffort.Valid() {
		return fmt.Errorf("%w: invalid default_reasoning_effort %q", ports.ErrInvalidInput, p.DefaultReasoningEffort)
	}
	return nil
}

// AccountModelPolicy represents one account-default, role-override, bot-override,
// or bot+role-override governance row (account_model_policies in SCHEMA.md).
type AccountModelPolicy struct {
	ID                     string          `json:"id"`
	AccountID              string          `json:"account_id"`
	BotID                  string          `json:"bot_id,omitempty"`
	RoleName               string          `json:"role_name,omitempty"`
	LockMode               LockMode        `json:"lock_mode"`
	LockedProfileID        string          `json:"locked_profile_id,omitempty"`
	DefaultCloudModel      string          `json:"default_cloud_model,omitempty"`
	AllowedModes           []SelectionMode `json:"allowed_modes"`
	AllowCustomProfileText bool            `json:"allow_custom_profile_text"`
	AllowLocalBYOK         bool            `json:"allow_local_byok"`
	AllowedCloudModels     []string        `json:"allowed_cloud_models"`
	AllowedLocalProviders  []string        `json:"allowed_local_providers"`
	MaxReasoningEffort     ReasoningEffort `json:"max_reasoning_effort"`
	MaxCostTier            CostTier        `json:"max_cost_tier"`
	Version                int64           `json:"version"`
	UpdatedBy              string          `json:"updated_by,omitempty"`
	UpdatedAt              time.Time       `json:"updated_at"`
}

// DefaultUnrestrictedPolicy returns a baseline unrestricted AccountModelPolicy
// for accountID with all modes, custom profile text, local BYOK, max effort,
// and unlimited cost tier enabled.
func DefaultUnrestrictedPolicy(accountID string) AccountModelPolicy {
	return AccountModelPolicy{
		AccountID:              accountID,
		LockMode:               LockModeUnrestricted,
		AllowedModes:           AllSelectionModes(),
		AllowCustomProfileText: true,
		AllowLocalBYOK:         true,
		MaxReasoningEffort:     ReasoningEffortMax,
		MaxCostTier:            CostTierUnlimited,
	}
}

// ValidateAccountModelPolicy validates schema constraints on an AccountModelPolicy.
func ValidateAccountModelPolicy(p AccountModelPolicy) error {
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("%w: policy id is required", ports.ErrInvalidInput)
	}
	if !p.LockMode.Valid() {
		return fmt.Errorf("%w: invalid lock_mode %q", ports.ErrInvalidInput, p.LockMode)
	}
	if p.LockMode == LockModeProfileLocked && strings.TrimSpace(p.LockedProfileID) == "" {
		return fmt.Errorf("%w: locked_profile_id is required when lock_mode is 'profile_locked'", ports.ErrInvalidInput)
	}
	if p.DefaultCloudModel != "" {
		ref, err := ParseModelRef(p.DefaultCloudModel)
		if err != nil {
			return err
		}
		if ref.Scope != ProviderScopeCloud {
			return fmt.Errorf("%w: default_cloud_model must use 'cloud:' namespace", ports.ErrInvalidInput)
		}
	}
	for _, m := range p.AllowedModes {
		if !m.Valid() {
			return fmt.Errorf("%w: invalid allowed mode %q", ports.ErrInvalidInput, m)
		}
	}
	if !p.MaxReasoningEffort.Valid() {
		return fmt.Errorf("%w: invalid max_reasoning_effort %q", ports.ErrInvalidInput, p.MaxReasoningEffort)
	}
	if !p.MaxCostTier.Valid() {
		return fmt.Errorf("%w: invalid max_cost_tier %q", ports.ErrInvalidInput, p.MaxCostTier)
	}
	return nil
}

// EffectiveModelPolicy is the resolved strictest-wins governance ceiling
// produced by intersecting applicable AccountModelPolicy layers (account
// default, role override, bot override, and bot+role override).
type EffectiveModelPolicy struct {
	AccountID                string          `json:"account_id"`
	BotID                    string          `json:"bot_id,omitempty"`
	RoleName                 string          `json:"role_name,omitempty"`
	LockMode                 LockMode        `json:"lock_mode"`
	LockedProfileID          string          `json:"locked_profile_id,omitempty"`
	DefaultCloudModel        string          `json:"default_cloud_model,omitempty"`
	AllowedModes             []SelectionMode `json:"allowed_modes"`
	AllowCustomProfileText   bool            `json:"allow_custom_profile_text"`
	AllowLocalBYOK           bool            `json:"allow_local_byok"`
	AllowedCloudModels       []string        `json:"allowed_cloud_models,omitempty"`
	CloudModelsRestricted    bool            `json:"cloud_models_restricted,omitempty"`
	AllowedLocalProviders    []string        `json:"allowed_local_providers,omitempty"`
	LocalProvidersRestricted bool            `json:"local_providers_restricted,omitempty"`
	MaxReasoningEffort       ReasoningEffort `json:"max_reasoning_effort"`
	MaxCostTier              CostTier        `json:"max_cost_tier"`
	AppliedPolicyIDs         []string        `json:"applied_policy_ids,omitempty"`

	// cloudModelAllowlistLayers preserves each non-empty layer allowlist so
	// AllowsCloudModel evaluates exact set intersection across overlapping globs.
	cloudModelAllowlistLayers    [][]string
	localProviderAllowlistLayers [][]string
}

// AllowsMode reports whether mode is permitted under the effective policy.
func (e EffectiveModelPolicy) AllowsMode(mode SelectionMode) bool {
	return slices.Contains(e.AllowedModes, mode)
}

// AllowsCloudModel reports whether a canonical "cloud:<provider>/<model>" ref
// satisfies every cloud model allowlist layer in the effective policy.
func (e EffectiveModelPolicy) AllowsCloudModel(ref string) bool {
	parsed, err := ParseModelRef(ref)
	if err != nil || parsed.Scope != ProviderScopeCloud {
		return false
	}
	if !e.CloudModelsRestricted {
		return true
	}
	if len(e.cloudModelAllowlistLayers) > 0 {
		for _, layer := range e.cloudModelAllowlistLayers {
			if !matchesAnyPattern(parsed.String(), layer) {
				return false
			}
		}
		return true
	}
	if len(e.AllowedCloudModels) == 0 {
		return false
	}
	return matchesAnyPattern(parsed.String(), e.AllowedCloudModels)
}

// AllowsLocalProvider reports whether a local engine/provider name (for example
// "ollama" or "anthropic") is permitted under the effective policy.
func (e EffectiveModelPolicy) AllowsLocalProvider(provider string) bool {
	if !e.AllowLocalBYOK || e.LockMode == LockModeCloudAutoOnly {
		return false
	}
	norm := strings.ToLower(strings.TrimSpace(provider))
	if norm == "" {
		return false
	}
	if !e.LocalProvidersRestricted {
		return true
	}
	if len(e.localProviderAllowlistLayers) > 0 {
		for _, layer := range e.localProviderAllowlistLayers {
			if !matchesAnyLocalProvider(norm, layer) {
				return false
			}
		}
		return true
	}
	if len(e.AllowedLocalProviders) == 0 {
		return false
	}
	return matchesAnyLocalProvider(norm, e.AllowedLocalProviders)
}

// AllowsCostTier reports whether tier is within the effective MaxCostTier ceiling.
func (e EffectiveModelPolicy) AllowsCostTier(tier CostTier) bool {
	if tier == "" {
		return true
	}
	if !tier.Valid() {
		return false
	}
	return tier.Rank() <= e.MaxCostTier.Rank()
}

// AllowsModelRef reports whether a canonical "cloud:*" or "local:*" model ref
// is allowed by the effective policy's scope, allowlist, and BYOK rules.
func (e EffectiveModelPolicy) AllowsModelRef(ref string) bool {
	parsed, err := ParseModelRef(ref)
	if err != nil {
		return false
	}
	switch parsed.Scope {
	case ProviderScopeCloud:
		return e.AllowsCloudModel(parsed.String())
	case ProviderScopeLocal, ProviderScopeTeamBYOK, ProviderScopePersonalBYOK:
		return e.AllowsLocalProvider(parsed.Provider)
	default:
		return false
	}
}

// IntersectPolicies computes the strictest-wins EffectiveModelPolicy across
// layers ordered from broadest to narrowest (account default -> role override
// -> bot override -> bot+role override). A narrower override can tighten any
// constraint but can never weaken a broader cloud_auto_only, profile_locked,
// allowlist, mode, effort, or cost-tier restriction.
func IntersectPolicies(accountID, botID, roleName string, layers ...AccountModelPolicy) EffectiveModelPolicy {
	eff := EffectiveModelPolicy{
		AccountID:              accountID,
		BotID:                  botID,
		RoleName:               strings.ToLower(strings.TrimSpace(roleName)),
		LockMode:               LockModeUnrestricted,
		AllowedModes:           AllSelectionModes(),
		AllowCustomProfileText: true,
		AllowLocalBYOK:         true,
		MaxReasoningEffort:     ReasoningEffortMax,
		MaxCostTier:            CostTierUnlimited,
	}
	if len(layers) == 0 {
		return eff
	}

	modeSet := map[SelectionMode]bool{
		SelectionModeCloud:   true,
		SelectionModeProfile: true,
		SelectionModeManual:  true,
	}

	var defaultCloudCandidates []string

	for _, layer := range layers {
		if layer.ID != "" {
			eff.AppliedPolicyIDs = append(eff.AppliedPolicyIDs, layer.ID)
		}

		if layer.LockMode.Strictness() > eff.LockMode.Strictness() {
			eff.LockMode = layer.LockMode
		}

		// Preserve the broadest (first) profile_locked mandate so narrower
		// role/bot overrides cannot swap an org-mandated profile.
		if layer.LockMode == LockModeProfileLocked && eff.LockedProfileID == "" && strings.TrimSpace(layer.LockedProfileID) != "" {
			eff.LockedProfileID = strings.TrimSpace(layer.LockedProfileID)
		}

		if strings.TrimSpace(layer.DefaultCloudModel) != "" {
			defaultCloudCandidates = append(defaultCloudCandidates, strings.TrimSpace(layer.DefaultCloudModel))
		}

		layerModes := effectiveLayerModes(layer)
		for m := range modeSet {
			if !layerModes[m] {
				delete(modeSet, m)
			}
		}

		eff.AllowCustomProfileText = eff.AllowCustomProfileText && layer.AllowCustomProfileText
		eff.AllowLocalBYOK = eff.AllowLocalBYOK && layer.AllowLocalBYOK
		eff.MaxReasoningEffort = MinReasoningEffortCeiling(eff.MaxReasoningEffort, layer.MaxReasoningEffort)
		eff.MaxCostTier = MinCostTier(eff.MaxCostTier, layer.MaxCostTier)

		cloudPatterns := cleanPatterns(layer.AllowedCloudModels, false)
		if len(cloudPatterns) > 0 {
			eff.cloudModelAllowlistLayers = append(eff.cloudModelAllowlistLayers, cloudPatterns)
			if !eff.CloudModelsRestricted {
				eff.CloudModelsRestricted = true
				eff.AllowedCloudModels = cloudPatterns
			} else {
				eff.AllowedCloudModels = intersectGlobPatterns(eff.AllowedCloudModels, cloudPatterns)
			}
		}

		localPatterns := cleanPatterns(layer.AllowedLocalProviders, true)
		if len(localPatterns) > 0 {
			eff.localProviderAllowlistLayers = append(eff.localProviderAllowlistLayers, localPatterns)
			if !eff.LocalProvidersRestricted {
				eff.LocalProvidersRestricted = true
				eff.AllowedLocalProviders = localPatterns
			} else {
				eff.AllowedLocalProviders = intersectGlobPatterns(eff.AllowedLocalProviders, localPatterns)
			}
		}
	}

	// Enforce hard lock-mode invariants after intersecting all layers.
	switch eff.LockMode {
	case LockModeCloudAutoOnly:
		eff.LockedProfileID = ""
		eff.AllowedModes = []SelectionMode{SelectionModeCloud}
		eff.AllowCustomProfileText = false
		eff.AllowLocalBYOK = false
		eff.AllowedLocalProviders = nil
		eff.LocalProvidersRestricted = true
		eff.localProviderAllowlistLayers = nil
	case LockModeProfileLocked:
		if modeSet[SelectionModeProfile] {
			eff.AllowedModes = []SelectionMode{SelectionModeProfile}
		} else {
			eff.AllowedModes = nil
		}
		eff.AllowCustomProfileText = false
	default:
		ordered := make([]SelectionMode, 0, len(modeSet))
		for _, m := range AllSelectionModes() {
			if modeSet[m] {
				ordered = append(ordered, m)
			}
		}
		eff.AllowedModes = ordered
	}

	if !eff.AllowLocalBYOK {
		eff.AllowedLocalProviders = nil
		eff.LocalProvidersRestricted = true
		eff.localProviderAllowlistLayers = nil
	}

	// Select the most specific DefaultCloudModel that remains permitted by the
	// effective cloud allowlist (under cloud_auto_only, prefer the broadest
	// permitted org default so overrides cannot hijack org cloud routing).
	if eff.LockMode == LockModeCloudAutoOnly {
		for _, cand := range defaultCloudCandidates {
			if eff.AllowsCloudModel(cand) {
				eff.DefaultCloudModel = cand
				break
			}
		}
	} else {
		for i := len(defaultCloudCandidates) - 1; i >= 0; i-- {
			if eff.AllowsCloudModel(defaultCloudCandidates[i]) {
				eff.DefaultCloudModel = defaultCloudCandidates[i]
				break
			}
		}
	}

	return eff
}

func effectiveLayerModes(layer AccountModelPolicy) map[SelectionMode]bool {
	switch layer.LockMode {
	case LockModeCloudAutoOnly:
		return map[SelectionMode]bool{SelectionModeCloud: true}
	case LockModeProfileLocked:
		return map[SelectionMode]bool{SelectionModeProfile: true}
	case LockModeUnrestricted:
		if len(layer.AllowedModes) == 0 {
			return map[SelectionMode]bool{
				SelectionModeCloud:   true,
				SelectionModeProfile: true,
				SelectionModeManual:  true,
			}
		}
	}
	if len(layer.AllowedModes) == 0 {
		// An empty allowed_modes list on a curated override inherits the parent
		// mode set so effort/cost-only overrides do not accidentally empty modes.
		return map[SelectionMode]bool{
			SelectionModeCloud:   true,
			SelectionModeProfile: true,
			SelectionModeManual:  true,
		}
	}
	out := make(map[SelectionMode]bool, len(layer.AllowedModes))
	for _, m := range layer.AllowedModes {
		if m.Valid() {
			out[m] = true
		}
	}
	return out
}

func cleanPatterns(in []string, lower bool) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		p := strings.TrimSpace(raw)
		if lower {
			p = strings.ToLower(p)
		}
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func intersectGlobPatterns(a, b []string) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(p string) {
		if _, dup := seen[p]; !dup {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	for _, pa := range a {
		if matchesAnyPattern(pa, b) {
			add(pa)
		}
	}
	for _, pb := range b {
		if matchesAnyPattern(pb, a) {
			add(pb)
		}
	}
	return out
}

func matchesAnyPattern(value string, patterns []string) bool {
	for _, pattern := range patterns {
		if globMatch(pattern, value) {
			return true
		}
	}
	return false
}

func matchesAnyLocalProvider(provider string, patterns []string) bool {
	for _, pattern := range patterns {
		p := strings.ToLower(strings.TrimSpace(pattern))
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "local:") {
			p = strings.TrimPrefix(p, "local:")
			if idx := strings.IndexByte(p, '/'); idx >= 0 {
				p = p[:idx]
			}
		}
		if globMatch(p, provider) {
			return true
		}
	}
	return false
}

// globMatch matches value against pattern supporting '*' (matching any sequence
// of characters, including '/') and '?' (matching any single character).
func globMatch(pattern, value string) bool {
	if pattern == "*" {
		return true
	}
	if !strings.ContainsAny(pattern, "*?") {
		return pattern == value
	}
	// Fast path when pattern has no '/' wildcards beyond standard path.Match.
	if !strings.Contains(pattern, "*") {
		ok, err := path.Match(pattern, value)
		return err == nil && ok
	}
	// Dynamic-programming wildcard matcher so '*' crosses '/' boundaries
	// cleanly (for example "cloud:*" matches "cloud:google/gemini-4-neon").
	p := []rune(pattern)
	v := []rune(value)
	pi, vi := 0, 0
	starIdx, matchIdx := -1, 0
	for vi < len(v) {
		switch {
		case pi < len(p) && (p[pi] == '?' || p[pi] == v[vi]):
			pi++
			vi++
		case pi < len(p) && p[pi] == '*':
			starIdx = pi
			matchIdx = vi
			pi++
		case starIdx != -1:
			pi = starIdx + 1
			matchIdx++
			vi = matchIdx
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

// SelectionCandidate describes one non-secret selectable cloud or local model
// advertised to the model selector or catalog UI. Never carries API keys or secrets.
type SelectionCandidate struct {
	Ref                     string        `json:"ref"`
	Scope                   ProviderScope `json:"scope"`
	Provider                string        `json:"provider"`
	Model                   string        `json:"model"`
	DisplayName             string        `json:"display_name,omitempty"`
	Aliases                 []string      `json:"aliases,omitempty"`
	CostTier                CostTier      `json:"cost_tier,omitempty"`
	ContextWindow           int           `json:"context_window,omitempty"`
	SupportsTools           bool          `json:"supports_tools"`
	SupportsVision          bool          `json:"supports_vision"`
	SupportsReasoningEffort bool          `json:"supports_reasoning_effort"`
	RouterEligible          bool          `json:"router_eligible"`
}

// ParsedRef parses and validates c.Ref as a canonical NamespacedModelRef.
func (c SelectionCandidate) ParsedRef() (NamespacedModelRef, error) {
	return ParseModelRef(c.Ref)
}

// PromptHints carries non-secret turn metadata supplied to the fast classifier.
type PromptHints struct {
	HasImages       bool `json:"has_images,omitempty"`
	AttachmentCount int  `json:"attachment_count,omitempty"`
	ApproxTokens    int  `json:"approx_tokens,omitempty"`
	RequiresTools   bool `json:"requires_tools,omitempty"`
	RequiresVision  bool `json:"requires_vision,omitempty"`
	RecentTurnCount int  `json:"recent_turn_count,omitempty"`
}

// SelectRequest carries inputs to ModelSelector.SelectAndStage (F22 Step 1).
type SelectRequest struct {
	BotID           string               `json:"bot_id"`
	ConversationID  string               `json:"conversation_id,omitempty"`
	ActorUserID     string               `json:"actor_user_id"`
	ActorRole       string               `json:"actor_role,omitempty"`
	Selection       ModelSelection       `json:"selection"`
	TaskExcerpt     string               `json:"task_excerpt,omitempty"`
	PromptPayload   []byte               `json:"prompt_payload,omitempty"`
	ContentType     string               `json:"content_type,omitempty"`
	Hints           PromptHints          `json:"hints,omitempty"`
	LocalCandidates []SelectionCandidate `json:"local_candidates,omitempty"`
	StagePrompt     bool                 `json:"stage_prompt,omitempty"`
	StageTTL        time.Duration        `json:"stage_ttl,omitempty"`
	IdempotencyKey  string               `json:"idempotency_key,omitempty"`
}

// LogValue implements slog.LogValuer and redacts prompt payload and excerpt text.
func (r SelectRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("bot_id", r.BotID),
		slog.String("conversation_id", r.ConversationID),
		slog.String("actor_user_id", r.ActorUserID),
		slog.String("mode", string(r.Selection.Mode)),
		slog.String("profile_id", r.Selection.ProfileID),
		slog.String("model_ref", r.Selection.ModelRef),
		slog.Bool("stage_prompt", r.StagePrompt),
		slog.Int("local_candidates", len(r.LocalCandidates)),
		slog.Int("payload_bytes", len(r.PromptPayload)),
		slog.String("prompt_payload", "[REDACTED]"),
		slog.String("task_excerpt", "[REDACTED]"),
	)
}

// TestProfileRequest carries inputs to ModelSelector.TestProfile for dry-run
// natural-language profile evaluation without staging or billing a run.
type TestProfileRequest struct {
	BotID           string               `json:"bot_id,omitempty"`
	ActorUserID     string               `json:"actor_user_id"`
	ActorRole       string               `json:"actor_role,omitempty"`
	ProfileID       string               `json:"profile_id,omitempty"`
	ProfileText     string               `json:"profile_text,omitempty"`
	FallbackModel   string               `json:"fallback_model_ref,omitempty"`
	SamplePrompt    string               `json:"sample_prompt"`
	Hints           PromptHints          `json:"hints,omitempty"`
	LocalCandidates []SelectionCandidate `json:"local_candidates,omitempty"`
}

// LogValue implements slog.LogValuer and redacts sample prompt and custom profile text.
func (r TestProfileRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("bot_id", r.BotID),
		slog.String("actor_user_id", r.ActorUserID),
		slog.String("profile_id", r.ProfileID),
		slog.Int("local_candidates", len(r.LocalCandidates)),
		slog.String("sample_prompt", "[REDACTED]"),
	)
}

// SelectDecision is the resolved model selection outcome returned by
// ModelSelector.SelectAndStage and ModelSelector.TestProfile (F22).
type SelectDecision struct {
	SelectionID     string          `json:"selection_id"`
	ConversationID  string          `json:"conversation_id,omitempty"`
	ModeRequested   SelectionMode   `json:"mode_requested"`
	ProfileID       string          `json:"profile_id,omitempty"`
	Target          string          `json:"target"`
	ProviderScope   ProviderScope   `json:"provider_scope"`
	Provider        string          `json:"provider"`
	ModelID         string          `json:"model_id"`
	ReasoningEffort ReasoningEffort `json:"reasoning_effort"`
	Complexity      ComplexityTier  `json:"complexity"`
	DecisionSource  DecisionSource  `json:"decision_source"`
	RationaleShort  string          `json:"rationale_short,omitempty"`
	RouterLatencyMS int             `json:"router_latency_ms"`
	Staged          bool            `json:"staged"`
	ExpiresAt       *time.Time      `json:"expires_at,omitempty"`
}

// StagedPrompt holds a short-TTL staged cloud prompt payload bound to
// (AccountID, ConversationID, ActorUserID, SelectionID) for F22 Step 2
// zero-reupload cloud execution (D-067).
type StagedPrompt struct {
	SelectionID     string          `json:"selection_id"`
	AccountID       string          `json:"account_id"`
	BotID           string          `json:"bot_id"`
	ConversationID  string          `json:"conversation_id"`
	ActorUserID     string          `json:"actor_user_id"`
	ModeRequested   SelectionMode   `json:"mode_requested"`
	ProfileID       string          `json:"profile_id,omitempty"`
	ResolvedTarget  string          `json:"resolved_target"`
	ReasoningEffort ReasoningEffort `json:"reasoning_effort"`
	PromptPayload   []byte          `json:"prompt_payload"`
	ContentType     string          `json:"content_type,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	ExpiresAt       time.Time       `json:"expires_at"`
}

// LogValue implements slog.LogValuer and strictly redacts PromptPayload bytes
// so prompt text can never leak into structured logs.
func (s StagedPrompt) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("selection_id", s.SelectionID),
		slog.String("account_id", s.AccountID),
		slog.String("bot_id", s.BotID),
		slog.String("conversation_id", s.ConversationID),
		slog.String("actor_user_id", s.ActorUserID),
		slog.String("mode_requested", string(s.ModeRequested)),
		slog.String("profile_id", s.ProfileID),
		slog.String("resolved_target", s.ResolvedTarget),
		slog.String("reasoning_effort", string(s.ReasoningEffort)),
		slog.Int("payload_bytes", len(s.PromptPayload)),
		slog.String("prompt_payload", "[REDACTED]"),
		slog.Time("expires_at", s.ExpiresAt),
	)
}

// StageConsumeRequest supplies the binding tuple verified atomically before
// deleting and releasing a staged prompt (D-067).
type StageConsumeRequest struct {
	SelectionID    string `json:"selection_id"`
	ConversationID string `json:"conversation_id"`
	ActorUserID    string `json:"actor_user_id"`
}

// SelectionReceipt stores non-content decision metadata in
// model_selection_receipts (SCHEMA.md). Prompt payloads are never stored here.
type SelectionReceipt struct {
	SelectionID     string          `json:"selection_id"`
	AccountID       string          `json:"account_id"`
	BotID           string          `json:"bot_id"`
	ConversationID  string          `json:"conversation_id"`
	RunID           string          `json:"run_id,omitempty"`
	ActorUserID     string          `json:"actor_user_id"`
	ModeRequested   SelectionMode   `json:"mode_requested"`
	ProfileID       string          `json:"profile_id,omitempty"`
	ResolvedTarget  string          `json:"resolved_target"`
	ProviderScope   ProviderScope   `json:"provider_scope"`
	ReasoningEffort ReasoningEffort `json:"reasoning_effort"`
	Complexity      ComplexityTier  `json:"complexity"`
	DecisionSource  DecisionSource  `json:"decision_source"`
	RationaleShort  string          `json:"rationale_short,omitempty"`
	RouterLatencyMS int             `json:"router_latency_ms"`
	CreatedAt       time.Time       `json:"created_at"`
}

// ValidateSelectionReceipt validates required metadata fields on a SelectionReceipt.
func ValidateSelectionReceipt(r SelectionReceipt) error {
	if strings.TrimSpace(r.SelectionID) == "" {
		return fmt.Errorf("%w: selection_id is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(r.BotID) == "" {
		return fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(r.ConversationID) == "" {
		return fmt.Errorf("%w: conversation_id is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(r.ActorUserID) == "" {
		return fmt.Errorf("%w: actor_user_id is required", ports.ErrInvalidInput)
	}
	if !r.ModeRequested.Valid() {
		return fmt.Errorf("%w: invalid mode_requested %q", ports.ErrInvalidInput, r.ModeRequested)
	}
	parsed, err := ParseModelRef(r.ResolvedTarget)
	if err != nil {
		return err
	}
	if r.ProviderScope != "" && r.ProviderScope != parsed.Scope {
		return fmt.Errorf("%w: provider_scope %q does not match resolved_target scope %q", ports.ErrInvalidInput, r.ProviderScope, parsed.Scope)
	}
	if !r.ReasoningEffort.Valid() {
		return fmt.Errorf("%w: invalid reasoning_effort %q", ports.ErrInvalidInput, r.ReasoningEffort)
	}
	if r.Complexity != "" && !r.Complexity.Valid() {
		return fmt.Errorf("%w: invalid complexity %q", ports.ErrInvalidInput, r.Complexity)
	}
	if !r.DecisionSource.Valid() {
		return fmt.Errorf("%w: invalid decision_source %q", ports.ErrInvalidInput, r.DecisionSource)
	}
	if r.RouterLatencyMS < 0 {
		return fmt.Errorf("%w: router_latency_ms must be non-negative", ports.ErrInvalidInput)
	}
	return nil
}

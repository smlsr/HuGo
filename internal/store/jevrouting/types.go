package jevrouting

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Dialect selects PostgreSQL 17 or SQLite SQL conventions.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

// Scope identifies which maintenance tier owns a JEV routing profile.
type Scope string

const (
	ScopePlatform   Scope = "platform"
	ScopeTeam       Scope = "team"
	ScopeIndividual Scope = "individual"
)

// Valid reports whether s is a supported JEV routing profile scope.
func (s Scope) Valid() bool {
	return s == ScopePlatform || s == ScopeTeam || s == ScopeIndividual
}

// MaxCostTier caps candidate model cost tiers during JEV scoring.
type MaxCostTier string

const (
	MaxCostTierEconomy  MaxCostTier = "economy"
	MaxCostTierStandard MaxCostTier = "standard"
	MaxCostTierFlagship MaxCostTier = "flagship"
)

// Valid reports whether t is a known max cost tier.
func (t MaxCostTier) Valid() bool {
	return t == MaxCostTierEconomy || t == MaxCostTierStandard || t == MaxCostTierFlagship
}

// Default constants for Platform JEV settings and dip billing.
const (
	DefaultSettingsID         = "default"
	DefaultClassifierModel    = "gemini-3-flash-preview"
	DefaultDipSKU             = "jev-decision-dip"
	DefaultDipFeeMicros       = int64(500) // $0.0005 per dip ($0.50 per 1,000 dips)
	DefaultClassifierInMTok   = int64(150_000)
	DefaultClassifierOutMTok  = int64(600_000)
	DefaultSimpleMaxChars     = 400
	DefaultComplexMinChars    = 1800
	DefaultAutoProfileSlug    = "auto"
	DefaultAutoProfileID      = "01J0000000000000000JEV0001"
	MaxDipFeeMicros           = int64(10_000_000) // $10.00 max guard
	MaxCandidateModelsPerProf = 64
)

var (
	// ErrSystemProfileProtected is returned when attempting to delete a system profile (e.g. Auto).
	ErrSystemProfileProtected = errors.New("jevrouting: system profile cannot be deleted")

	slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

// RoutingRules holds optional structured routing hints stored in routing_rules JSON.
type RoutingRules struct {
	PreferBYOK           bool   `json:"prefer_byok,omitempty"`
	PreferToolsModel     bool   `json:"prefer_tools_model,omitempty"`
	PreferReasoningModel bool   `json:"prefer_reasoning_model,omitempty"`
	SystemHint           string `json:"system_hint,omitempty"`
}

// PlatformSettings represents the singleton row in platform_jev_settings.
type PlatformSettings struct {
	ID                      string
	Enabled                 bool
	ClassifierModel         string
	DipFeeMicros            int64
	DipSKU                  string
	IncludeClassifierTokens bool
	Version                 int64
	UpdatedBy               string
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

// DipPricePer1kUSD formats dip_fee_micros as a USD string per 1,000 dips (e.g. "$0.5000").
func (s PlatformSettings) DipPricePer1kUSD() string {
	// 1,000 dips * dip_fee_micros / 1,000,000 = dip_fee_micros / 1,000 USD.
	dollars := float64(s.DipFeeMicros) / 1000.0
	return fmt.Sprintf("$%.4f", dollars)
}

// Profile represents a row in jev_routing_profiles across Platform, Team, or Individual scopes.
type Profile struct {
	ID              string
	Scope           Scope
	AccountID       string
	OwnerUserID     string
	Slug            string
	DisplayName     string
	Description     string
	IsSystem        bool
	Enabled         bool
	CostWeight      int
	QualityWeight   int
	LatencyWeight   int
	SimpleMaxChars  int
	ComplexMinChars int
	MaxCostTier     MaxCostTier
	CandidateModels []string
	RoutingRules    RoutingRules
	Version         int64
	CreatedBy       string
	UpdatedBy       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// TeamPolicy represents a row in team_jev_policies.
type TeamPolicy struct {
	AccountID                    string
	AllowPersonalRoutingProfiles bool
	PlatformProfilesConfigured   bool
	EnabledPlatformProfileIDs    []string
	DefaultProfileID             string
	Version                      int64
	UpdatedBy                    string
	CreatedAt                    time.Time
	UpdatedAt                    time.Time
}

// DipMetrics summarizes billed JEV decision dips from usage_ledger.
type DipMetrics struct {
	TotalDips              int64
	CloudDipsBilled        int64
	ByokDipsBilled         int64
	TeamByokDipsBilled     int64
	PersonalByokDipsBilled int64
	TotalDipRevenueMicros  int64
}

// AccountInfo holds lightweight account metadata needed for Org vs Personal gating.
type AccountInfo struct {
	ID   string
	Kind string
	Name string
}

// UserInfo holds lightweight user display metadata.
type UserInfo struct {
	ID          string
	DisplayName string
	Email       string
}

// NormalizeSlug trims and lowercases a profile slug and validates format.
func NormalizeSlug(raw string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if !slugPattern.MatchString(slug) {
		return "", fmt.Errorf("slug %q must match ^[a-z0-9][a-z0-9-]{0,62}$", raw)
	}
	return slug, nil
}

package jevrouting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Store persists Platform JEV settings, 3-level JEV routing profiles (Platform,
// Team, Individual), and Team JEV governance policies across PostgreSQL 17 and SQLite.
type Store struct {
	db      *gorm.DB
	dialect Dialect
	clock   ports.Clock
}

// Option customizes Store construction.
type Option func(*Store)

// WithClock overrides the clock used for timestamps.
func WithClock(clk ports.Clock) Option {
	return func(s *Store) {
		if clk != nil {
			s.clock = clk
		}
	}
}

// New constructs a Store backed by db.
func New(dialect Dialect, db *gorm.DB, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, errors.New("jevrouting: nil db")
	}
	if dialect == "" {
		dialect = DialectSQLite
	}
	s := &Store{
		db:      db,
		dialect: dialect,
		clock:   ports.RealClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// WithTx returns a shallow Store clone bound to an existing GORM transaction so
// callers can compose JEV mutations atomically with cross-store writes (such as
// platform_admin_audit inside platformadmin.Store.InSerializedTx).
func (s *Store) WithTx(tx *gorm.DB) *Store {
	if s == nil || tx == nil {
		return s
	}
	clone := *s
	clone.db = tx
	return &clone
}

// EnsureSchema applies an idempotent DDL mirror of 0034_jev_routing_profiles_dip_billing.sql
// so SQLite unit/integration tests and auto-booted dev instances share identical tables.
func (s *Store) EnsureSchema(ctx context.Context) error {
	var stmts []string
	if s.dialect == DialectPostgres {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS platform_jev_settings (
				id text PRIMARY KEY CHECK (id = 'default'),
				enabled boolean NOT NULL DEFAULT true,
				classifier_model text NOT NULL DEFAULT 'gemini-3-flash-preview',
				dip_fee_micros bigint NOT NULL DEFAULT 500 CHECK (dip_fee_micros >= 0),
				dip_sku text NOT NULL DEFAULT 'jev-decision-dip',
				include_classifier_tokens boolean NOT NULL DEFAULT true,
				version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
				updated_by text NOT NULL DEFAULT '',
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`CREATE TABLE IF NOT EXISTS jev_routing_profiles (
				id char(26) PRIMARY KEY,
				scope text NOT NULL CHECK (scope IN ('platform', 'team', 'individual')),
				account_id char(26) REFERENCES accounts(id) ON DELETE CASCADE,
				owner_user_id char(26) REFERENCES users(id) ON DELETE CASCADE,
				slug text NOT NULL,
				display_name text NOT NULL,
				description text NOT NULL DEFAULT '',
				is_system boolean NOT NULL DEFAULT false,
				enabled boolean NOT NULL DEFAULT true,
				cost_weight integer NOT NULL DEFAULT 34 CHECK (cost_weight >= 0 AND cost_weight <= 100),
				quality_weight integer NOT NULL DEFAULT 33 CHECK (quality_weight >= 0 AND quality_weight <= 100),
				latency_weight integer NOT NULL DEFAULT 33 CHECK (latency_weight >= 0 AND latency_weight <= 100),
				simple_max_chars integer NOT NULL DEFAULT 400 CHECK (simple_max_chars >= 0),
				complex_min_chars integer NOT NULL DEFAULT 1800 CHECK (complex_min_chars >= simple_max_chars),
				max_cost_tier text NOT NULL DEFAULT 'flagship' CHECK (max_cost_tier IN ('economy', 'standard', 'flagship')),
				candidate_models jsonb NOT NULL DEFAULT '[]'::jsonb,
				routing_rules jsonb NOT NULL DEFAULT '{}'::jsonb,
				version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
				created_by text NOT NULL DEFAULT '',
				updated_by text NOT NULL DEFAULT '',
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`CREATE UNIQUE INDEX IF NOT EXISTS uq_jev_routing_profiles_scope_slug
				ON jev_routing_profiles (scope, COALESCE(account_id, ''), COALESCE(owner_user_id, ''), slug)`,
			`CREATE INDEX IF NOT EXISTS idx_jev_routing_profiles_scope_acct
				ON jev_routing_profiles (scope, account_id, enabled)`,
			`CREATE INDEX IF NOT EXISTS idx_jev_routing_profiles_owner
				ON jev_routing_profiles (account_id, owner_user_id, enabled)`,
			`CREATE TABLE IF NOT EXISTS team_jev_policies (
				account_id char(26) PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
				allow_personal_routing_profiles boolean NOT NULL DEFAULT true,
				platform_profiles_configured boolean NOT NULL DEFAULT false,
				enabled_platform_profile_ids jsonb NOT NULL DEFAULT '[]'::jsonb,
				default_profile_id char(26),
				version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
				updated_by text NOT NULL DEFAULT '',
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
		}
	} else {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS platform_jev_settings (
				id text PRIMARY KEY CHECK (id = 'default'),
				enabled boolean NOT NULL DEFAULT 1,
				classifier_model text NOT NULL DEFAULT 'gemini-3-flash-preview',
				dip_fee_micros integer NOT NULL DEFAULT 500 CHECK (dip_fee_micros >= 0),
				dip_sku text NOT NULL DEFAULT 'jev-decision-dip',
				include_classifier_tokens boolean NOT NULL DEFAULT 1,
				version integer NOT NULL DEFAULT 1 CHECK (version >= 1),
				updated_by text NOT NULL DEFAULT '',
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`CREATE TABLE IF NOT EXISTS jev_routing_profiles (
				id text PRIMARY KEY,
				scope text NOT NULL CHECK (scope IN ('platform', 'team', 'individual')),
				account_id text,
				owner_user_id text,
				slug text NOT NULL,
				display_name text NOT NULL,
				description text NOT NULL DEFAULT '',
				is_system boolean NOT NULL DEFAULT 0,
				enabled boolean NOT NULL DEFAULT 1,
				cost_weight integer NOT NULL DEFAULT 34 CHECK (cost_weight >= 0 AND cost_weight <= 100),
				quality_weight integer NOT NULL DEFAULT 33 CHECK (quality_weight >= 0 AND quality_weight <= 100),
				latency_weight integer NOT NULL DEFAULT 33 CHECK (latency_weight >= 0 AND latency_weight <= 100),
				simple_max_chars integer NOT NULL DEFAULT 400 CHECK (simple_max_chars >= 0),
				complex_min_chars integer NOT NULL DEFAULT 1800 CHECK (complex_min_chars >= simple_max_chars),
				max_cost_tier text NOT NULL DEFAULT 'flagship' CHECK (max_cost_tier IN ('economy', 'standard', 'flagship')),
				candidate_models text NOT NULL DEFAULT '[]',
				routing_rules text NOT NULL DEFAULT '{}',
				version integer NOT NULL DEFAULT 1 CHECK (version >= 1),
				created_by text NOT NULL DEFAULT '',
				updated_by text NOT NULL DEFAULT '',
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`CREATE UNIQUE INDEX IF NOT EXISTS uq_jev_routing_profiles_scope_slug
				ON jev_routing_profiles (scope, COALESCE(account_id, ''), COALESCE(owner_user_id, ''), slug)`,
			`CREATE INDEX IF NOT EXISTS idx_jev_routing_profiles_scope_acct
				ON jev_routing_profiles (scope, account_id, enabled)`,
			`CREATE INDEX IF NOT EXISTS idx_jev_routing_profiles_owner
				ON jev_routing_profiles (account_id, owner_user_id, enabled)`,
			`CREATE TABLE IF NOT EXISTS team_jev_policies (
				account_id text PRIMARY KEY,
				allow_personal_routing_profiles boolean NOT NULL DEFAULT 1,
				platform_profiles_configured boolean NOT NULL DEFAULT 0,
				enabled_platform_profile_ids text NOT NULL DEFAULT '[]',
				default_profile_id text,
				version integer NOT NULL DEFAULT 1 CHECK (version >= 1),
				updated_by text NOT NULL DEFAULT '',
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
		}
	}
	for _, stmt := range stmts {
		if err := s.db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("jevrouting ensure schema: %w", err)
		}
	}
	return nil
}

// --- Internal GORM rows ---

type platformSettingsRow struct {
	ID                      string    `gorm:"column:id;primaryKey"`
	Enabled                 bool      `gorm:"column:enabled"`
	ClassifierModel         string    `gorm:"column:classifier_model"`
	DipFeeMicros            int64     `gorm:"column:dip_fee_micros"`
	DipSKU                  string    `gorm:"column:dip_sku"`
	IncludeClassifierTokens bool      `gorm:"column:include_classifier_tokens"`
	Version                 int64     `gorm:"column:version"`
	UpdatedBy               string    `gorm:"column:updated_by"`
	CreatedAt               time.Time `gorm:"column:created_at"`
	UpdatedAt               time.Time `gorm:"column:updated_at"`
}

func (platformSettingsRow) TableName() string { return "platform_jev_settings" }

type profileRow struct {
	ID              string    `gorm:"column:id;primaryKey"`
	Scope           string    `gorm:"column:scope"`
	AccountID       *string   `gorm:"column:account_id"`
	OwnerUserID     *string   `gorm:"column:owner_user_id"`
	Slug            string    `gorm:"column:slug"`
	DisplayName     string    `gorm:"column:display_name"`
	Description     string    `gorm:"column:description"`
	IsSystem        bool      `gorm:"column:is_system"`
	Enabled         bool      `gorm:"column:enabled"`
	CostWeight      int       `gorm:"column:cost_weight"`
	QualityWeight   int       `gorm:"column:quality_weight"`
	LatencyWeight   int       `gorm:"column:latency_weight"`
	SimpleMaxChars  int       `gorm:"column:simple_max_chars"`
	ComplexMinChars int       `gorm:"column:complex_min_chars"`
	MaxCostTier     string    `gorm:"column:max_cost_tier"`
	CandidateModels string    `gorm:"column:candidate_models"`
	RoutingRules    string    `gorm:"column:routing_rules"`
	Version         int64     `gorm:"column:version"`
	CreatedBy       string    `gorm:"column:created_by"`
	UpdatedBy       string    `gorm:"column:updated_by"`
	CreatedAt       time.Time `gorm:"column:created_at"`
	UpdatedAt       time.Time `gorm:"column:updated_at"`
}

func (profileRow) TableName() string { return "jev_routing_profiles" }

type teamPolicyRow struct {
	AccountID                    string    `gorm:"column:account_id;primaryKey"`
	AllowPersonalRoutingProfiles bool      `gorm:"column:allow_personal_routing_profiles"`
	PlatformProfilesConfigured   bool      `gorm:"column:platform_profiles_configured"`
	EnabledPlatformProfileIDs    string    `gorm:"column:enabled_platform_profile_ids"`
	DefaultProfileID             *string   `gorm:"column:default_profile_id"`
	Version                      int64     `gorm:"column:version"`
	UpdatedBy                    string    `gorm:"column:updated_by"`
	CreatedAt                    time.Time `gorm:"column:created_at"`
	UpdatedAt                    time.Time `gorm:"column:updated_at"`
}

func (teamPolicyRow) TableName() string { return "team_jev_policies" }

type priceListSyncRow struct {
	Model                  string     `gorm:"column:model;primaryKey"`
	Provider               string     `gorm:"column:provider"`
	UpstreamModel          string     `gorm:"column:upstream_model"`
	SKUKind                string     `gorm:"column:sku_kind"`
	UnitKind               string     `gorm:"column:unit_kind"`
	InputPerMTokMicros     int64      `gorm:"column:input_per_mtok_micros"`
	CacheReadPerMTokMicros int64      `gorm:"column:cache_read_per_mtok_micros"`
	CacheWritePerMTokMicro int64      `gorm:"column:cache_write_per_mtok_micros"`
	OutputPerMTokMicros    int64      `gorm:"column:output_per_mtok_micros"`
	ReasoningPerMTokMicros int64      `gorm:"column:reasoning_per_mtok_micros"`
	EmbeddingPerMTokMicros int64      `gorm:"column:embedding_per_mtok_micros"`
	AudioInPerMinMicros    int64      `gorm:"column:audio_in_per_min_micros"`
	AudioOutPerMinMicros   int64      `gorm:"column:audio_out_per_min_micros"`
	ImagePerUnitMicros     int64      `gorm:"column:image_per_unit_micros"`
	UnitPriceMicros        int64      `gorm:"column:unit_price_micros"`
	MarkupBPS              int        `gorm:"column:markup_bps"`
	RateCardVersion        string     `gorm:"column:rate_card_version"`
	EffectiveFrom          time.Time  `gorm:"column:effective_from"`
	EffectiveTo            *time.Time `gorm:"column:effective_to"`
	Enabled                bool       `gorm:"column:enabled"`
}

func (priceListSyncRow) TableName() string { return "price_list" }

func (s *Store) withTenantTx(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres && strings.TrimSpace(accountID) != "" {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", strings.TrimSpace(accountID)).Error; err != nil {
				return err
			}
		}
		return fn(tx)
	})
}

func (s *Store) now() time.Time {
	return s.clock.Now().UTC()
}

func (s *Store) newID() string {
	return storebilling.NewULID(s.now())
}

func defaultPlatformSettings(now time.Time) PlatformSettings {
	return PlatformSettings{
		ID:                      DefaultSettingsID,
		Enabled:                 true,
		ClassifierModel:         DefaultClassifierModel,
		DipFeeMicros:            DefaultDipFeeMicros,
		DipSKU:                  DefaultDipSKU,
		IncludeClassifierTokens: true,
		Version:                 1,
		UpdatedBy:               "",
		CreatedAt:               now,
		UpdatedAt:               now,
	}
}

func (r platformSettingsRow) toDomain() PlatformSettings {
	dipSKU := strings.TrimSpace(r.DipSKU)
	if dipSKU == "" {
		dipSKU = DefaultDipSKU
	}
	classifier := strings.TrimSpace(r.ClassifierModel)
	if classifier == "" {
		classifier = DefaultClassifierModel
	}
	return PlatformSettings{
		ID:                      r.ID,
		Enabled:                 r.Enabled,
		ClassifierModel:         classifier,
		DipFeeMicros:            r.DipFeeMicros,
		DipSKU:                  dipSKU,
		IncludeClassifierTokens: r.IncludeClassifierTokens,
		Version:                 r.Version,
		UpdatedBy:               strings.TrimSpace(r.UpdatedBy),
		CreatedAt:               r.CreatedAt.UTC(),
		UpdatedAt:               r.UpdatedAt.UTC(),
	}
}

// GetPlatformSettings returns the singleton Platform JEV settings row, or defaults if not yet seeded.
func (s *Store) GetPlatformSettings(ctx context.Context) (PlatformSettings, error) {
	var row platformSettingsRow
	err := s.db.WithContext(ctx).Where("id = ?", DefaultSettingsID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return defaultPlatformSettings(s.now()), nil
	}
	if err != nil {
		return PlatformSettings{}, mapErr(err)
	}
	return row.toDomain(), nil
}

// UpsertPlatformSettingsInput carries the fields to update on platform_jev_settings.
type UpsertPlatformSettingsInput struct {
	Enabled                 bool
	ClassifierModel         string
	DipFeeMicros            int64
	IncludeClassifierTokens *bool
	ExpectedVersion         *int64
	UpdatedBy               string
}

// UpsertPlatformSettings updates platform_jev_settings and atomically synchronizes the
// jev-decision-dip SKU row in price_list so runtime dip billing reflects the new fee immediately.
func (s *Store) UpsertPlatformSettings(ctx context.Context, in UpsertPlatformSettingsInput) (PlatformSettings, error) {
	classifier := strings.TrimSpace(in.ClassifierModel)
	if classifier == "" || len(classifier) > 128 {
		return PlatformSettings{}, fmt.Errorf("%w: classifier_model must be 1..128 characters", ports.ErrInvalidInput)
	}
	if in.DipFeeMicros < 0 || in.DipFeeMicros > MaxDipFeeMicros {
		return PlatformSettings{}, fmt.Errorf("%w: dip_fee_micros must be in [0, %d]", ports.ErrInvalidInput, MaxDipFeeMicros)
	}

	now := s.now()
	var saved PlatformSettings

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing platformSettingsRow
		err := tx.Where("id = ?", DefaultSettingsID).Take(&existing).Error
		exists := true
		if errors.Is(err, gorm.ErrRecordNotFound) {
			exists = false
			existing = platformSettingsRow{
				ID:                      DefaultSettingsID,
				Enabled:                 true,
				ClassifierModel:         DefaultClassifierModel,
				DipFeeMicros:            DefaultDipFeeMicros,
				DipSKU:                  DefaultDipSKU,
				IncludeClassifierTokens: true,
				Version:                 1,
				CreatedAt:               now,
				UpdatedAt:               now,
			}
		} else if err != nil {
			return mapErr(err)
		}

		if in.ExpectedVersion != nil && *in.ExpectedVersion != existing.Version {
			return fmt.Errorf("%w: expected version %d, current version %d", ports.ErrConflict, *in.ExpectedVersion, existing.Version)
		}

		includeTokens := existing.IncludeClassifierTokens
		if in.IncludeClassifierTokens != nil {
			includeTokens = *in.IncludeClassifierTokens
		}
		dipSKU := strings.TrimSpace(existing.DipSKU)
		if dipSKU == "" {
			dipSKU = DefaultDipSKU
		}

		nextVersion := existing.Version + 1
		if !exists {
			nextVersion = 1
			if in.ExpectedVersion != nil && *in.ExpectedVersion == 1 {
				nextVersion = 2
			}
		}

		row := platformSettingsRow{
			ID:                      DefaultSettingsID,
			Enabled:                 in.Enabled,
			ClassifierModel:         classifier,
			DipFeeMicros:            in.DipFeeMicros,
			DipSKU:                  dipSKU,
			IncludeClassifierTokens: includeTokens,
			Version:                 nextVersion,
			UpdatedBy:               strings.TrimSpace(in.UpdatedBy),
			CreatedAt:               existing.CreatedAt,
			UpdatedAt:               now,
		}
		if exists {
			res := tx.Model(&platformSettingsRow{}).
				Where("id = ? AND version = ?", DefaultSettingsID, existing.Version).
				Updates(map[string]any{
					"enabled":                   row.Enabled,
					"classifier_model":          row.ClassifierModel,
					"dip_fee_micros":            row.DipFeeMicros,
					"dip_sku":                   row.DipSKU,
					"include_classifier_tokens": row.IncludeClassifierTokens,
					"version":                   row.Version,
					"updated_by":                row.UpdatedBy,
					"updated_at":                row.UpdatedAt,
				})
			if res.Error != nil {
				return mapErr(res.Error)
			}
			if res.RowsAffected == 0 {
				return ports.ErrConflict
			}
		} else {
			if err := tx.Create(&row).Error; err != nil {
				return mapErr(err)
			}
		}

		// Sync price_list SKU row atomically if price_list exists in this DB.
		if s.hasTableTx(tx, "price_list") {
			if err := s.syncDipPriceListTx(tx, dipSKU, classifier, in.DipFeeMicros, now); err != nil {
				return err
			}
		}

		saved = row.toDomain()
		return nil
	})
	if err != nil {
		return PlatformSettings{}, err
	}
	return saved, nil
}

func (s *Store) hasTableTx(tx *gorm.DB, name string) bool {
	if s.dialect == DialectSQLite {
		var count int64
		if err := tx.Raw(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&count).Error; err == nil {
			return count > 0
		}
		return false
	}
	var exists bool
	if err := tx.Raw(`SELECT to_regclass(?) IS NOT NULL`, name).Scan(&exists).Error; err == nil {
		return exists
	}
	return tx.Migrator().HasTable(name)
}

func (s *Store) hasColumnTx(tx *gorm.DB, tableName, columnName string) bool {
	if s.dialect == DialectSQLite {
		var count int64
		if err := tx.Raw(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, tableName, columnName).Scan(&count).Error; err == nil {
			return count > 0
		}
		return false
	}
	var exists bool
	if err := tx.Raw(
		`SELECT EXISTS (
			SELECT 1
			FROM information_schema.columns
			WHERE table_schema = ANY(current_schemas(false))
			  AND table_name = ?
			  AND column_name = ?
		)`,
		tableName, columnName,
	).Scan(&exists).Error; err == nil {
		return exists
	}
	return false
}

func (s *Store) syncDipPriceListTx(tx *gorm.DB, dipSKU, classifierModel string, dipFeeMicros int64, _ time.Time) error {
	hasRouterEligible := s.hasColumnTx(tx, "price_list", "router_eligible")
	var existing priceListSyncRow
	err := tx.Where("model = ?", dipSKU).Take(&existing).Error
	if err == nil {
		updates := map[string]any{
			"upstream_model":    classifierModel,
			"sku_kind":          "router",
			"unit_kind":         "execution",
			"unit_price_micros": dipFeeMicros,
			"enabled":           true,
		}
		if hasRouterEligible {
			updates["router_eligible"] = false
		}
		return mapErr(tx.Model(&priceListSyncRow{}).Where("model = ?", dipSKU).Updates(updates).Error)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return mapErr(err)
	}
	newPrice := priceListSyncRow{
		Model:               dipSKU,
		Provider:            "hugo",
		UpstreamModel:       classifierModel,
		SKUKind:             "router",
		UnitKind:            "execution",
		InputPerMTokMicros:  DefaultClassifierInMTok,
		OutputPerMTokMicros: DefaultClassifierOutMTok,
		UnitPriceMicros:     dipFeeMicros,
		MarkupBPS:           0,
		RateCardVersion:     "v1",
		EffectiveFrom:       time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Enabled:             true,
	}
	if err := mapErr(tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "model"}},
		UpdateAll: true,
	}).Create(&newPrice).Error); err != nil {
		return err
	}
	if hasRouterEligible {
		return mapErr(tx.Table("price_list").Where("model = ?", dipSKU).Update("router_eligible", false).Error)
	}
	return nil
}

// --- Profiles ---

func (r profileRow) toDomain() Profile {
	var candidates []string
	if raw := strings.TrimSpace(r.CandidateModels); raw != "" {
		_ = json.Unmarshal([]byte(raw), &candidates)
	}
	if candidates == nil {
		candidates = []string{}
	}
	var rules RoutingRules
	if raw := strings.TrimSpace(r.RoutingRules); raw != "" {
		_ = json.Unmarshal([]byte(raw), &rules)
	}
	acctID := ""
	if r.AccountID != nil {
		acctID = strings.TrimSpace(*r.AccountID)
	}
	ownerID := ""
	if r.OwnerUserID != nil {
		ownerID = strings.TrimSpace(*r.OwnerUserID)
	}
	return Profile{
		ID:              strings.TrimSpace(r.ID),
		Scope:           Scope(strings.TrimSpace(r.Scope)),
		AccountID:       acctID,
		OwnerUserID:     ownerID,
		Slug:            strings.TrimSpace(r.Slug),
		DisplayName:     strings.TrimSpace(r.DisplayName),
		Description:     strings.TrimSpace(r.Description),
		IsSystem:        r.IsSystem,
		Enabled:         r.Enabled,
		CostWeight:      r.CostWeight,
		QualityWeight:   r.QualityWeight,
		LatencyWeight:   r.LatencyWeight,
		SimpleMaxChars:  r.SimpleMaxChars,
		ComplexMinChars: r.ComplexMinChars,
		MaxCostTier:     MaxCostTier(strings.TrimSpace(r.MaxCostTier)),
		CandidateModels: candidates,
		RoutingRules:    rules,
		Version:         r.Version,
		CreatedBy:       strings.TrimSpace(r.CreatedBy),
		UpdatedBy:       strings.TrimSpace(r.UpdatedBy),
		CreatedAt:       r.CreatedAt.UTC(),
		UpdatedAt:       r.UpdatedAt.UTC(),
	}
}

func validateProfileFields(scope Scope, acctID, ownerID, slug, displayName, description string, costW, qualW, latW, simpleMax, complexMin int, maxTier MaxCostTier, candidates []string) (string, []string, error) {
	if !scope.Valid() {
		return "", nil, fmt.Errorf("%w: invalid scope %q", ports.ErrInvalidInput, scope)
	}
	switch scope {
	case ScopePlatform:
		if acctID != "" || ownerID != "" {
			return "", nil, fmt.Errorf("%w: platform profile must not set account_id or owner_user_id", ports.ErrInvalidInput)
		}
	case ScopeTeam:
		if acctID == "" || ownerID != "" {
			return "", nil, fmt.Errorf("%w: team profile requires account_id and empty owner_user_id", ports.ErrInvalidInput)
		}
	case ScopeIndividual:
		if acctID == "" || ownerID == "" {
			return "", nil, fmt.Errorf("%w: individual profile requires account_id and owner_user_id", ports.ErrInvalidInput)
		}
	}
	normSlug, err := NormalizeSlug(slug)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	if strings.TrimSpace(displayName) == "" || len(strings.TrimSpace(displayName)) > 120 {
		return "", nil, fmt.Errorf("%w: display_name must be 1..120 characters", ports.ErrInvalidInput)
	}
	if len(description) > 512 {
		return "", nil, fmt.Errorf("%w: description exceeds 512 characters", ports.ErrInvalidInput)
	}
	if costW < 0 || costW > 100 || qualW < 0 || qualW > 100 || latW < 0 || latW > 100 {
		return "", nil, fmt.Errorf("%w: weights must be in [0, 100]", ports.ErrInvalidInput)
	}
	if simpleMax < 0 || complexMin < simpleMax {
		return "", nil, fmt.Errorf("%w: simple_max_chars must be >= 0 and <= complex_min_chars", ports.ErrInvalidInput)
	}
	if !maxTier.Valid() {
		return "", nil, fmt.Errorf("%w: invalid max_cost_tier %q", ports.ErrInvalidInput, maxTier)
	}
	if len(candidates) > MaxCandidateModelsPerProf {
		return "", nil, fmt.Errorf("%w: candidate_models exceeds limit of %d", ports.ErrInvalidInput, MaxCandidateModelsPerProf)
	}
	seen := make(map[string]struct{}, len(candidates))
	cleanCandidates := make([]string, 0, len(candidates))
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if len(c) > 160 {
			return "", nil, fmt.Errorf("%w: candidate model ref too long", ports.ErrInvalidInput)
		}
		if _, dup := seen[c]; !dup {
			seen[c] = struct{}{}
			cleanCandidates = append(cleanCandidates, c)
		}
	}
	return normSlug, cleanCandidates, nil
}

// CreateProfileInput defines inputs for creating a JEV routing profile.
type CreateProfileInput struct {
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
	Actor           string
}

// CreateProfile inserts a new Platform, Team, or Individual JEV routing profile.
func (s *Store) CreateProfile(ctx context.Context, in CreateProfileInput) (Profile, error) {
	acctID := strings.TrimSpace(in.AccountID)
	ownerID := strings.TrimSpace(in.OwnerUserID)
	normSlug, cleanCandidates, err := validateProfileFields(
		in.Scope, acctID, ownerID, in.Slug, in.DisplayName, in.Description,
		in.CostWeight, in.QualityWeight, in.LatencyWeight, in.SimpleMaxChars, in.ComplexMinChars,
		in.MaxCostTier, in.CandidateModels,
	)
	if err != nil {
		return Profile{}, err
	}

	candJSON, err := json.Marshal(cleanCandidates)
	if err != nil {
		return Profile{}, err
	}
	rulesJSON, err := json.Marshal(in.RoutingRules)
	if err != nil {
		return Profile{}, err
	}

	now := s.now()
	var acctPtr *string
	if acctID != "" {
		v := acctID
		acctPtr = &v
	}
	var ownerPtr *string
	if ownerID != "" {
		v := ownerID
		ownerPtr = &v
	}
	row := profileRow{
		ID:              s.newID(),
		Scope:           string(in.Scope),
		AccountID:       acctPtr,
		OwnerUserID:     ownerPtr,
		Slug:            normSlug,
		DisplayName:     strings.TrimSpace(in.DisplayName),
		Description:     strings.TrimSpace(in.Description),
		IsSystem:        in.IsSystem,
		Enabled:         in.Enabled,
		CostWeight:      in.CostWeight,
		QualityWeight:   in.QualityWeight,
		LatencyWeight:   in.LatencyWeight,
		SimpleMaxChars:  in.SimpleMaxChars,
		ComplexMinChars: in.ComplexMinChars,
		MaxCostTier:     string(in.MaxCostTier),
		CandidateModels: string(candJSON),
		RoutingRules:    string(rulesJSON),
		Version:         1,
		CreatedBy:       strings.TrimSpace(in.Actor),
		UpdatedBy:       strings.TrimSpace(in.Actor),
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	err = s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return mapErr(tx.Create(&row).Error)
	})
	if err != nil {
		return Profile{}, err
	}
	return row.toDomain(), nil
}

// UpdateProfileInput carries partial update fields for a JEV routing profile.
type UpdateProfileInput struct {
	ID              string
	Scope           Scope
	AccountID       string
	OwnerUserID     string
	DisplayName     *string
	Description     *string
	Enabled         *bool
	CostWeight      *int
	QualityWeight   *int
	LatencyWeight   *int
	SimpleMaxChars  *int
	ComplexMinChars *int
	MaxCostTier     *MaxCostTier
	CandidateModels *[]string
	RoutingRules    *RoutingRules
	ExpectedVersion *int64
	Actor           string
}

// UpdateProfile updates an existing JEV routing profile scoped strictly to (scope, accountID, ownerUserID).
// Cross-tenant or cross-owner IDs return ports.ErrNotFound.
func (s *Store) UpdateProfile(ctx context.Context, in UpdateProfileInput) (Profile, error) {
	id := strings.TrimSpace(in.ID)
	acctID := strings.TrimSpace(in.AccountID)
	ownerID := strings.TrimSpace(in.OwnerUserID)
	if id == "" {
		return Profile{}, ports.ErrNotFound
	}

	var updated Profile
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		var row profileRow
		q := tx.Where("id = ? AND scope = ?", id, string(in.Scope))
		switch in.Scope {
		case ScopePlatform:
			q = q.Where("account_id IS NULL AND owner_user_id IS NULL")
		case ScopeTeam:
			q = q.Where("account_id = ? AND owner_user_id IS NULL", acctID)
		case ScopeIndividual:
			q = q.Where("account_id = ? AND owner_user_id = ?", acctID, ownerID)
		default:
			return fmt.Errorf("%w: invalid scope %q", ports.ErrInvalidInput, in.Scope)
		}
		if err := q.Take(&row).Error; err != nil {
			return mapErr(err)
		}

		if in.ExpectedVersion != nil && *in.ExpectedVersion != row.Version {
			return fmt.Errorf("%w: expected version %d, current version %d", ports.ErrConflict, *in.ExpectedVersion, row.Version)
		}

		cur := row.toDomain()
		displayName := cur.DisplayName
		if in.DisplayName != nil {
			displayName = strings.TrimSpace(*in.DisplayName)
		}
		description := cur.Description
		if in.Description != nil {
			description = strings.TrimSpace(*in.Description)
		}
		enabled := cur.Enabled
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		costW := cur.CostWeight
		if in.CostWeight != nil {
			costW = *in.CostWeight
		}
		qualW := cur.QualityWeight
		if in.QualityWeight != nil {
			qualW = *in.QualityWeight
		}
		latW := cur.LatencyWeight
		if in.LatencyWeight != nil {
			latW = *in.LatencyWeight
		}
		simpleMax := cur.SimpleMaxChars
		if in.SimpleMaxChars != nil {
			simpleMax = *in.SimpleMaxChars
		}
		complexMin := cur.ComplexMinChars
		if in.ComplexMinChars != nil {
			complexMin = *in.ComplexMinChars
		}
		maxTier := cur.MaxCostTier
		if in.MaxCostTier != nil {
			maxTier = *in.MaxCostTier
		}
		candidates := cur.CandidateModels
		if in.CandidateModels != nil {
			candidates = *in.CandidateModels
		}
		rules := cur.RoutingRules
		if in.RoutingRules != nil {
			rules = *in.RoutingRules
		}

		_, cleanCandidates, valErr := validateProfileFields(
			in.Scope, acctID, ownerID, cur.Slug, displayName, description,
			costW, qualW, latW, simpleMax, complexMin, maxTier, candidates,
		)
		if valErr != nil {
			return valErr
		}

		candJSON, err := json.Marshal(cleanCandidates)
		if err != nil {
			return err
		}
		rulesJSON, err := json.Marshal(rules)
		if err != nil {
			return err
		}

		now := s.now()
		nextVersion := row.Version + 1
		res := tx.Model(&profileRow{}).
			Where("id = ? AND version = ?", id, row.Version).
			Updates(map[string]any{
				"display_name":      displayName,
				"description":       description,
				"enabled":           enabled,
				"cost_weight":       costW,
				"quality_weight":    qualW,
				"latency_weight":    latW,
				"simple_max_chars":  simpleMax,
				"complex_min_chars": complexMin,
				"max_cost_tier":     string(maxTier),
				"candidate_models":  string(candJSON),
				"routing_rules":     string(rulesJSON),
				"version":           nextVersion,
				"updated_by":        strings.TrimSpace(in.Actor),
				"updated_at":        now,
			})
		if res.Error != nil {
			return mapErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}

		row.DisplayName = displayName
		row.Description = description
		row.Enabled = enabled
		row.CostWeight = costW
		row.QualityWeight = qualW
		row.LatencyWeight = latW
		row.SimpleMaxChars = simpleMax
		row.ComplexMinChars = complexMin
		row.MaxCostTier = string(maxTier)
		row.CandidateModels = string(candJSON)
		row.RoutingRules = string(rulesJSON)
		row.Version = nextVersion
		row.UpdatedBy = strings.TrimSpace(in.Actor)
		row.UpdatedAt = now
		updated = row.toDomain()
		return nil
	})
	if err != nil {
		return Profile{}, err
	}
	return updated, nil
}

// DeleteProfile deletes a non-system profile strictly scoped to (scope, accountID, ownerUserID).
// Deleting a system profile returns ErrSystemProfileProtected; missing/cross-tenant returns ports.ErrNotFound.
func (s *Store) DeleteProfile(ctx context.Context, scope Scope, accountID, ownerUserID, id string) (Profile, error) {
	id = strings.TrimSpace(id)
	acctID := strings.TrimSpace(accountID)
	ownerID := strings.TrimSpace(ownerUserID)
	if id == "" {
		return Profile{}, ports.ErrNotFound
	}

	var deleted Profile
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		var row profileRow
		q := tx.Where("id = ? AND scope = ?", id, string(scope))
		switch scope {
		case ScopePlatform:
			q = q.Where("account_id IS NULL AND owner_user_id IS NULL")
		case ScopeTeam:
			q = q.Where("account_id = ? AND owner_user_id IS NULL", acctID)
		case ScopeIndividual:
			q = q.Where("account_id = ? AND owner_user_id = ?", acctID, ownerID)
		default:
			return fmt.Errorf("%w: invalid scope %q", ports.ErrInvalidInput, scope)
		}
		if err := q.Take(&row).Error; err != nil {
			return mapErr(err)
		}
		if row.IsSystem {
			return ErrSystemProfileProtected
		}
		if err := tx.Delete(&profileRow{}, "id = ?", id).Error; err != nil {
			return mapErr(err)
		}
		deleted = row.toDomain()
		return nil
	})
	if err != nil {
		return Profile{}, err
	}
	return deleted, nil
}

// ListPlatformProfiles returns all Platform-level JEV routing profiles ordered system-first then slug.
func (s *Store) ListPlatformProfiles(ctx context.Context) ([]Profile, error) {
	var rows []profileRow
	if err := s.db.WithContext(ctx).
		Where("scope = ? AND account_id IS NULL AND owner_user_id IS NULL", string(ScopePlatform)).
		Order("is_system DESC, slug ASC").
		Find(&rows).Error; err != nil {
		return nil, mapErr(err)
	}
	out := make([]Profile, len(rows))
	for i, r := range rows {
		out[i] = r.toDomain()
	}
	return out, nil
}

// ListTeamProfiles returns all Team-level JEV routing profiles for accountID.
func (s *Store) ListTeamProfiles(ctx context.Context, accountID string) ([]Profile, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return []Profile{}, nil
	}
	var rows []profileRow
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return mapErr(tx.
			Where("scope = ? AND account_id = ? AND owner_user_id IS NULL", string(ScopeTeam), acctID).
			Order("slug ASC").
			Find(&rows).Error)
	})
	if err != nil {
		return nil, err
	}
	out := make([]Profile, len(rows))
	for i, r := range rows {
		out[i] = r.toDomain()
	}
	return out, nil
}

// ListPersonalProfiles returns all Individual-level JEV routing profiles owned by (accountID, userID).
func (s *Store) ListPersonalProfiles(ctx context.Context, accountID, userID string) ([]Profile, error) {
	acctID := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	if acctID == "" || uid == "" {
		return []Profile{}, nil
	}
	var rows []profileRow
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return mapErr(tx.
			Where("scope = ? AND account_id = ? AND owner_user_id = ?", string(ScopeIndividual), acctID, uid).
			Order("slug ASC").
			Find(&rows).Error)
	})
	if err != nil {
		return nil, err
	}
	out := make([]Profile, len(rows))
	for i, r := range rows {
		out[i] = r.toDomain()
	}
	return out, nil
}

// GetProfileByID loads a profile by ID strictly within the caller's tenant
// visibility context (Platform profiles or profiles owned by accountID).
func (s *Store) GetProfileByID(ctx context.Context, accountID, id string) (Profile, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Profile{}, ports.ErrNotFound
	}
	acctID := strings.TrimSpace(accountID)
	var row profileRow
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		q := tx.Where("id = ?", id)
		if acctID == "" {
			q = q.Where("scope = ?", string(ScopePlatform))
		} else {
			q = q.Where("(scope = ? OR account_id = ?)", string(ScopePlatform), acctID)
		}
		return mapErr(q.Take(&row).Error)
	})
	if err != nil {
		return Profile{}, err
	}
	return row.toDomain(), nil
}

// --- Team Policies ---

func defaultTeamPolicy(accountID string, now time.Time) TeamPolicy {
	return TeamPolicy{
		AccountID:                    strings.TrimSpace(accountID),
		AllowPersonalRoutingProfiles: true,
		PlatformProfilesConfigured:   false,
		EnabledPlatformProfileIDs:    []string{},
		DefaultProfileID:             "",
		Version:                      1,
		UpdatedBy:                    "",
		CreatedAt:                    now,
		UpdatedAt:                    now,
	}
}

func (r teamPolicyRow) toDomain() TeamPolicy {
	var ids []string
	if raw := strings.TrimSpace(r.EnabledPlatformProfileIDs); raw != "" {
		_ = json.Unmarshal([]byte(raw), &ids)
	}
	if ids == nil {
		ids = []string{}
	}
	defID := ""
	if r.DefaultProfileID != nil {
		defID = strings.TrimSpace(*r.DefaultProfileID)
	}
	return TeamPolicy{
		AccountID:                    strings.TrimSpace(r.AccountID),
		AllowPersonalRoutingProfiles: r.AllowPersonalRoutingProfiles,
		PlatformProfilesConfigured:   r.PlatformProfilesConfigured,
		EnabledPlatformProfileIDs:    ids,
		DefaultProfileID:             defID,
		Version:                      r.Version,
		UpdatedBy:                    strings.TrimSpace(r.UpdatedBy),
		CreatedAt:                    r.CreatedAt.UTC(),
		UpdatedAt:                    r.UpdatedAt.UTC(),
	}
}

// GetTeamPolicy returns the Team JEV policy for accountID, or defaults if not yet saved.
func (s *Store) GetTeamPolicy(ctx context.Context, accountID string) (TeamPolicy, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return TeamPolicy{}, fmt.Errorf("%w: account_id is required", ports.ErrInvalidInput)
	}
	var row teamPolicyRow
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return tx.Where("account_id = ?", acctID).Take(&row).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return defaultTeamPolicy(acctID, s.now()), nil
	}
	if err != nil {
		return TeamPolicy{}, mapErr(err)
	}
	return row.toDomain(), nil
}

// UpsertTeamPolicyInput updates team_jev_policies for an Org account.
type UpsertTeamPolicyInput struct {
	AccountID                    string
	AllowPersonalRoutingProfiles bool
	EnabledPlatformProfileIDs    []string
	DefaultProfileID             *string
	ExpectedVersion              *int64
	UpdatedBy                    string
}

// UpsertTeamPolicy creates or updates team_jev_policies with optimistic version checks.
func (s *Store) UpsertTeamPolicy(ctx context.Context, in UpsertTeamPolicyInput) (TeamPolicy, error) {
	acctID := strings.TrimSpace(in.AccountID)
	if acctID == "" {
		return TeamPolicy{}, fmt.Errorf("%w: account_id is required", ports.ErrInvalidInput)
	}

	seen := make(map[string]struct{}, len(in.EnabledPlatformProfileIDs))
	cleanIDs := make([]string, 0, len(in.EnabledPlatformProfileIDs))
	for _, id := range in.EnabledPlatformProfileIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if len(id) > 26 {
			return TeamPolicy{}, fmt.Errorf("%w: enabled_platform_profile_ids contains invalid profile id %q", ports.ErrInvalidInput, id)
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			cleanIDs = append(cleanIDs, id)
		}
	}
	if in.DefaultProfileID != nil {
		d := strings.TrimSpace(*in.DefaultProfileID)
		if len(d) > 26 {
			return TeamPolicy{}, fmt.Errorf("%w: default_profile_id must be at most 26 characters", ports.ErrInvalidInput)
		}
	}
	idsJSON, err := json.Marshal(cleanIDs)
	if err != nil {
		return TeamPolicy{}, err
	}

	now := s.now()
	var saved TeamPolicy
	err = s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		// Validate all referenced enabled_platform_profile_ids exist as Platform profiles.
		if len(cleanIDs) > 0 {
			var validCount int64
			if err := tx.Model(&profileRow{}).
				Where("scope = ? AND id IN ?", string(ScopePlatform), cleanIDs).
				Count(&validCount).Error; err != nil {
				return mapErr(err)
			}
			if int(validCount) != len(cleanIDs) {
				return fmt.Errorf("%w: enabled_platform_profile_ids must reference existing platform routing profiles", ports.ErrInvalidInput)
			}
		}

		var existing teamPolicyRow
		err := tx.Where("account_id = ?", acctID).Take(&existing).Error
		exists := true
		if errors.Is(err, gorm.ErrRecordNotFound) {
			exists = false
			existing = teamPolicyRow{
				AccountID: acctID,
				Version:   1,
				CreatedAt: now,
				UpdatedAt: now,
			}
		} else if err != nil {
			return mapErr(err)
		}

		if in.ExpectedVersion != nil && *in.ExpectedVersion != existing.Version {
			return fmt.Errorf("%w: expected version %d, current version %d", ports.ErrConflict, *in.ExpectedVersion, existing.Version)
		}

		var defPtr *string
		if in.DefaultProfileID != nil {
			d := strings.TrimSpace(*in.DefaultProfileID)
			if d != "" {
				var defRow profileRow
				if err := tx.Where("id = ?", d).Take(&defRow).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return fmt.Errorf("%w: default_profile_id %q does not exist", ports.ErrInvalidInput, d)
					}
					return mapErr(err)
				}
				if !defRow.Enabled {
					return fmt.Errorf("%w: default_profile_id %q is disabled", ports.ErrInvalidInput, d)
				}
				switch Scope(strings.TrimSpace(defRow.Scope)) {
				case ScopePlatform:
					if _, allowed := seen[d]; !allowed {
						return fmt.Errorf("%w: default_profile_id %q is not enabled for this team", ports.ErrInvalidInput, d)
					}
				case ScopeTeam:
					if defRow.AccountID == nil || strings.TrimSpace(*defRow.AccountID) != acctID {
						return fmt.Errorf("%w: default_profile_id %q does not belong to this team", ports.ErrInvalidInput, d)
					}
				default:
					return fmt.Errorf("%w: default_profile_id %q must reference a platform or team profile", ports.ErrInvalidInput, d)
				}
				defPtr = &d
			}
		} else {
			defPtr = existing.DefaultProfileID
		}

		nextVersion := existing.Version + 1
		if !exists {
			nextVersion = 1
			if in.ExpectedVersion != nil && *in.ExpectedVersion == 1 {
				nextVersion = 2
			}
		}

		row := teamPolicyRow{
			AccountID:                    acctID,
			AllowPersonalRoutingProfiles: in.AllowPersonalRoutingProfiles,
			PlatformProfilesConfigured:   true,
			EnabledPlatformProfileIDs:    string(idsJSON),
			DefaultProfileID:             defPtr,
			Version:                      nextVersion,
			UpdatedBy:                    strings.TrimSpace(in.UpdatedBy),
			CreatedAt:                    existing.CreatedAt,
			UpdatedAt:                    now,
		}
		if exists {
			res := tx.Model(&teamPolicyRow{}).
				Where("account_id = ? AND version = ?", acctID, existing.Version).
				Updates(map[string]any{
					"allow_personal_routing_profiles": row.AllowPersonalRoutingProfiles,
					"platform_profiles_configured":    row.PlatformProfilesConfigured,
					"enabled_platform_profile_ids":    row.EnabledPlatformProfileIDs,
					"default_profile_id":              row.DefaultProfileID,
					"version":                         row.Version,
					"updated_by":                      row.UpdatedBy,
					"updated_at":                      row.UpdatedAt,
				})
			if res.Error != nil {
				return mapErr(res.Error)
			}
			if res.RowsAffected == 0 {
				return ports.ErrConflict
			}
		} else {
			if err := tx.Create(&row).Error; err != nil {
				return mapErr(err)
			}
		}
		saved = row.toDomain()
		return nil
	})
	if err != nil {
		return TeamPolicy{}, err
	}
	return saved, nil
}

// --- Dip Billing Metrics Aggregation ---

type dipMetricsAggRow struct {
	TotalDips             int64 `gorm:"column:total_dips"`
	TotalDipRevenueMicros int64 `gorm:"column:total_dip_revenue_micros"`
	TeamByokDipsBilled    int64 `gorm:"column:team_byok_dips_billed"`
	PersonalByokDipsBill  int64 `gorm:"column:personal_byok_dips_billed"`
}

// AggregateDipMetrics computes platform-wide JEV dip volume and revenue directly
// in SQL from usage_ledger, broken down by whether JEV selected a HuGo Cloud,
// Team BYOK, or Personal BYOK target model.
func (s *Store) AggregateDipMetrics(ctx context.Context) (DipMetrics, error) {
	if !s.hasTableTx(s.db.WithContext(ctx), "usage_ledger") {
		return DipMetrics{}, nil
	}
	var agg dipMetricsAggRow
	var err error
	if s.dialect == DialectPostgres {
		err = s.db.WithContext(ctx).Raw(
			`SELECT
				COUNT(*) AS total_dips,
				COALESCE(SUM(billed_cost_micros), 0) AS total_dip_revenue_micros,
				COALESCE(SUM(CASE WHEN LOWER(TRIM(COALESCE(tags->>'resolved_key_tier', ''))) = 'team_byok' THEN 1 ELSE 0 END), 0) AS team_byok_dips_billed,
				COALESCE(SUM(CASE WHEN LOWER(TRIM(COALESCE(tags->>'resolved_key_tier', ''))) = 'personal_byok' THEN 1 ELSE 0 END), 0) AS personal_byok_dips_billed
			FROM usage_ledger
			WHERE COALESCE(sku, '') = ? OR COALESCE(tags->>'usage_kind', '') = ?`,
			DefaultDipSKU, "jev_dip",
		).Scan(&agg).Error
	} else {
		err = s.db.WithContext(ctx).Raw(
			`SELECT
				COUNT(*) AS total_dips,
				COALESCE(SUM(billed_cost_micros), 0) AS total_dip_revenue_micros,
				COALESCE(SUM(CASE WHEN json_valid(tags) AND LOWER(TRIM(COALESCE(json_extract(tags, '$.resolved_key_tier'), ''))) = 'team_byok' THEN 1 ELSE 0 END), 0) AS team_byok_dips_billed,
				COALESCE(SUM(CASE WHEN json_valid(tags) AND LOWER(TRIM(COALESCE(json_extract(tags, '$.resolved_key_tier'), ''))) = 'personal_byok' THEN 1 ELSE 0 END), 0) AS personal_byok_dips_billed
			FROM usage_ledger
			WHERE COALESCE(sku, '') = ? OR (json_valid(tags) AND COALESCE(json_extract(tags, '$.usage_kind'), '') = ?)`,
			DefaultDipSKU, "jev_dip",
		).Scan(&agg).Error
	}
	if err != nil {
		return DipMetrics{}, mapErr(err)
	}
	byok := agg.TeamByokDipsBilled + agg.PersonalByokDipsBill
	cloud := agg.TotalDips - byok
	if cloud < 0 {
		cloud = 0
	}
	return DipMetrics{
		TotalDips:              agg.TotalDips,
		CloudDipsBilled:        cloud,
		ByokDipsBilled:         byok,
		TeamByokDipsBilled:     agg.TeamByokDipsBilled,
		PersonalByokDipsBilled: agg.PersonalByokDipsBill,
		TotalDipRevenueMicros:  agg.TotalDipRevenueMicros,
	}, nil
}

// --- Lightweight Lookups ---

// LookupAccount fetches account kind and display name by account ID.
func (s *Store) LookupAccount(ctx context.Context, accountID string) (AccountInfo, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return AccountInfo{}, ports.ErrNotFound
	}
	var row struct {
		ID   string `gorm:"column:id"`
		Kind string `gorm:"column:kind"`
		Name string `gorm:"column:name"`
	}
	err := s.db.WithContext(ctx).
		Table("accounts").
		Select("id, kind, name").
		Where("id = ?", acctID).
		Take(&row).Error
	if err != nil {
		return AccountInfo{}, mapErr(err)
	}
	kind := strings.TrimSpace(row.Kind)
	if kind == "" {
		kind = "org"
	}
	name := strings.TrimSpace(row.Name)
	if name == "" {
		name = acctID
	}
	return AccountInfo{ID: strings.TrimSpace(row.ID), Kind: kind, Name: name}, nil
}

// LookupUser fetches display_name and email for userID.
func (s *Store) LookupUser(ctx context.Context, userID string) (UserInfo, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return UserInfo{}, ports.ErrNotFound
	}
	var row struct {
		ID          string `gorm:"column:id"`
		DisplayName string `gorm:"column:display_name"`
		Email       string `gorm:"column:email"`
	}
	err := s.db.WithContext(ctx).
		Table("users").
		Select("id, display_name, email").
		Where("id = ?", uid).
		Take(&row).Error
	if err != nil {
		return UserInfo{}, mapErr(err)
	}
	dn := strings.TrimSpace(row.DisplayName)
	if dn == "" {
		dn = strings.TrimSpace(row.Email)
	}
	if dn == "" {
		dn = uid
	}
	return UserInfo{
		ID:          strings.TrimSpace(row.ID),
		DisplayName: dn,
		Email:       strings.TrimSpace(row.Email),
	}, nil
}

// IsPlatformProfileEnabledForTeam reports whether platformProfileID is enabled under policy.
// When PlatformProfilesConfigured is false, all enabled Platform profiles are allowed by default.
func IsPlatformProfileEnabledForTeam(policy TeamPolicy, platformProfileID string) bool {
	if !policy.PlatformProfilesConfigured {
		return true
	}
	target := strings.TrimSpace(platformProfileID)
	for _, id := range policy.EnabledPlatformProfileIDs {
		if strings.TrimSpace(id) == target {
			return true
		}
	}
	return false
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ports.ErrConflict
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "sqlstate 23505") {
		return ports.ErrConflict
	}
	return err
}

package inferencetiers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// Store persists Tier 2 Team/Org inference policies & BYOK keys and Tier 3 User Personal BYOK
// keys & models across PostgreSQL 17 and SQLite.
type Store struct {
	db      *gorm.DB
	dialect Dialect
	cipher  *vault.EnvelopeCipher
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

// WithCipher attaches the AES-256-GCM envelope cipher used to seal BYOK keys at rest.
func WithCipher(c *vault.EnvelopeCipher) Option {
	return func(s *Store) {
		s.cipher = c
	}
}

// New constructs a Store over db with the given dialect.
func New(dialect Dialect, db *gorm.DB, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, errors.New("inferencetiers: nil db")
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

// EnsureSchema applies an idempotent DDL mirror of 0030_three_tier_inference_byok.sql
// so SQLite unit/integration tests and auto-booted dev instances share identical tables.
func (s *Store) EnsureSchema(ctx context.Context) error {
	var stmts []string
	if s.dialect == DialectPostgres {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS team_inference_policies (
				account_id char(26) PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
				team_token_enabled boolean NOT NULL DEFAULT true,
				team_byok_enabled boolean NOT NULL DEFAULT true,
				cloud_inference_enabled boolean NOT NULL DEFAULT true,
				allow_personal_byok boolean NOT NULL DEFAULT true,
				enabled_models_restricted boolean NOT NULL DEFAULT true,
				monthly_budget_micros bigint NOT NULL DEFAULT 0 CHECK (monthly_budget_micros >= 0),
				enabled_models jsonb NOT NULL DEFAULT '[]'::jsonb,
				version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
				updated_by text NOT NULL DEFAULT '',
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`ALTER TABLE team_inference_policies ADD COLUMN IF NOT EXISTS cloud_inference_enabled boolean NOT NULL DEFAULT true`,
			`ALTER TABLE team_inference_policies ADD COLUMN IF NOT EXISTS allow_personal_byok boolean NOT NULL DEFAULT true`,
			`ALTER TABLE team_inference_policies ADD COLUMN IF NOT EXISTS enabled_models_restricted boolean NOT NULL DEFAULT true`,
			`CREATE TABLE IF NOT EXISTS team_byok_keys (
				id char(26) PRIMARY KEY,
				account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
				provider text NOT NULL CHECK (provider IN ('openai', 'anthropic', 'google', 'xai', 'compat')),
				label text NOT NULL,
				base_url text NOT NULL DEFAULT '',
				fingerprint text NOT NULL,
				ciphertext bytea,
				dek_wrapped bytea,
				kms_key_version text NOT NULL DEFAULT '',
				status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
				created_by text NOT NULL DEFAULT '',
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				rotated_at timestamptz,
				revoked_at timestamptz,
				version bigint NOT NULL DEFAULT 1 CHECK (version >= 1)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_byok_keys_account ON team_byok_keys (account_id, status)`,
			`CREATE TABLE IF NOT EXISTS user_byok_keys (
				id char(26) PRIMARY KEY,
				account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
				user_id char(26) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				provider text NOT NULL CHECK (provider IN ('openai', 'anthropic', 'google', 'xai', 'compat')),
				label text NOT NULL,
				base_url text NOT NULL DEFAULT '',
				fingerprint text NOT NULL,
				ciphertext bytea,
				dek_wrapped bytea,
				kms_key_version text NOT NULL DEFAULT '',
				status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				rotated_at timestamptz,
				revoked_at timestamptz,
				version bigint NOT NULL DEFAULT 1 CHECK (version >= 1)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_user_byok_keys_owner ON user_byok_keys (account_id, user_id, status)`,
			`CREATE TABLE IF NOT EXISTS user_byok_models (
				id char(26) PRIMARY KEY,
				account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
				user_id char(26) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				key_id char(26) NOT NULL REFERENCES user_byok_keys(id) ON DELETE CASCADE,
				provider text NOT NULL CHECK (provider IN ('openai', 'anthropic', 'google', 'xai', 'compat')),
				model_id text NOT NULL,
				display_name text NOT NULL,
				model_ref text NOT NULL,
				enabled boolean NOT NULL DEFAULT true,
				supports_tools boolean NOT NULL DEFAULT true,
				supports_vision boolean NOT NULL DEFAULT false,
				context_window integer NOT NULL DEFAULT 128000 CHECK (context_window >= 1024),
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, user_id, model_ref)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_user_byok_models_owner ON user_byok_models (account_id, user_id, enabled)`,
		}
	} else {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS team_inference_policies (
				account_id text PRIMARY KEY,
				team_token_enabled integer NOT NULL DEFAULT 1,
				team_byok_enabled integer NOT NULL DEFAULT 1,
				cloud_inference_enabled integer NOT NULL DEFAULT 1,
				allow_personal_byok integer NOT NULL DEFAULT 1,
				enabled_models_restricted integer NOT NULL DEFAULT 1,
				monthly_budget_micros integer NOT NULL DEFAULT 0 CHECK (monthly_budget_micros >= 0),
				enabled_models text NOT NULL DEFAULT '[]',
				version integer NOT NULL DEFAULT 1 CHECK (version >= 1),
				updated_by text NOT NULL DEFAULT '',
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`CREATE TABLE IF NOT EXISTS team_byok_keys (
				id text PRIMARY KEY,
				account_id text NOT NULL,
				provider text NOT NULL CHECK (provider IN ('openai', 'anthropic', 'google', 'xai', 'compat')),
				label text NOT NULL,
				base_url text NOT NULL DEFAULT '',
				fingerprint text NOT NULL,
				ciphertext blob,
				dek_wrapped blob,
				kms_key_version text NOT NULL DEFAULT '',
				status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
				created_by text NOT NULL DEFAULT '',
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				rotated_at datetime,
				revoked_at datetime,
				version integer NOT NULL DEFAULT 1 CHECK (version >= 1)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_byok_keys_account ON team_byok_keys (account_id, status)`,
			`CREATE TABLE IF NOT EXISTS user_byok_keys (
				id text PRIMARY KEY,
				account_id text NOT NULL,
				user_id text NOT NULL,
				provider text NOT NULL CHECK (provider IN ('openai', 'anthropic', 'google', 'xai', 'compat')),
				label text NOT NULL,
				base_url text NOT NULL DEFAULT '',
				fingerprint text NOT NULL,
				ciphertext blob,
				dek_wrapped blob,
				kms_key_version text NOT NULL DEFAULT '',
				status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				rotated_at datetime,
				revoked_at datetime,
				version integer NOT NULL DEFAULT 1 CHECK (version >= 1)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_user_byok_keys_owner ON user_byok_keys (account_id, user_id, status)`,
			`CREATE TABLE IF NOT EXISTS user_byok_models (
				id text PRIMARY KEY,
				account_id text NOT NULL,
				user_id text NOT NULL,
				key_id text NOT NULL,
				provider text NOT NULL CHECK (provider IN ('openai', 'anthropic', 'google', 'xai', 'compat')),
				model_id text NOT NULL,
				display_name text NOT NULL,
				model_ref text NOT NULL,
				enabled integer NOT NULL DEFAULT 1,
				supports_tools integer NOT NULL DEFAULT 1,
				supports_vision integer NOT NULL DEFAULT 0,
				context_window integer NOT NULL DEFAULT 128000 CHECK (context_window >= 1024),
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, user_id, model_ref)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_user_byok_models_owner ON user_byok_models (account_id, user_id, enabled)`,
		}
	}
	for _, stmt := range stmts {
		if err := s.db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("inferencetiers: ensure schema: %w", err)
		}
	}
	if s.dialect != DialectPostgres {
		// SQLite lacks ADD COLUMN IF NOT EXISTS; ignore duplicate-column errors on upgraded DBs.
		for _, alter := range []string{
			`ALTER TABLE team_inference_policies ADD COLUMN cloud_inference_enabled integer NOT NULL DEFAULT 1`,
			`ALTER TABLE team_inference_policies ADD COLUMN allow_personal_byok integer NOT NULL DEFAULT 1`,
			`ALTER TABLE team_inference_policies ADD COLUMN enabled_models_restricted integer NOT NULL DEFAULT 1`,
		} {
			if err := s.db.WithContext(ctx).Exec(alter).Error; err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
				return fmt.Errorf("inferencetiers: ensure schema alter: %w", err)
			}
		}
	}
	return nil
}

// LookupAccount resolves account display name, kind (`org` vs `personal`), and plan_id.
// Falls back safely when minimal test schemas omit accounts.kind or accounts.plan_id.
func (s *Store) LookupAccount(ctx context.Context, accountID string) (AccountInfo, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return AccountInfo{}, ports.ErrNotFound
	}
	type rowWithKind struct {
		ID     string
		Slug   string
		Name   string
		Kind   string
		PlanID string
	}
	var row rowWithKind
	err := s.db.WithContext(ctx).
		Raw(`SELECT id, slug, name, COALESCE(NULLIF(kind, ''), 'personal') AS kind, COALESCE(plan_id, '') AS plan_id FROM accounts WHERE id = ? LIMIT 1`, acctID).
		Scan(&row).Error
	if err != nil {
		// Fallback for minimal SQLite schemas that omit plan_id or kind.
		var mid struct {
			ID   string
			Slug string
			Name string
			Kind string
		}
		if errKind := s.db.WithContext(ctx).
			Raw(`SELECT id, slug, name, COALESCE(NULLIF(kind, ''), 'personal') AS kind FROM accounts WHERE id = ? LIMIT 1`, acctID).
			Scan(&mid).Error; errKind == nil {
			if strings.TrimSpace(mid.ID) == "" {
				return AccountInfo{}, ports.ErrNotFound
			}
			kind := strings.ToLower(strings.TrimSpace(mid.Kind))
			if kind != AccountKindOrg {
				kind = AccountKindPersonal
			}
			return AccountInfo{
				ID:   strings.TrimSpace(mid.ID),
				Slug: strings.TrimSpace(mid.Slug),
				Name: strings.TrimSpace(mid.Name),
				Kind: kind,
			}, nil
		}
		var basic struct {
			ID   string
			Slug string
			Name string
		}
		if err2 := s.db.WithContext(ctx).
			Raw(`SELECT id, slug, name FROM accounts WHERE id = ? LIMIT 1`, acctID).
			Scan(&basic).Error; err2 != nil {
			return AccountInfo{}, fmt.Errorf("inferencetiers: lookup account: %w", err2)
		}
		if basic.ID == "" {
			return AccountInfo{}, ports.ErrNotFound
		}
		return AccountInfo{
			ID:   strings.TrimSpace(basic.ID),
			Slug: strings.TrimSpace(basic.Slug),
			Name: strings.TrimSpace(basic.Name),
			Kind: AccountKindPersonal,
		}, nil
	}
	if strings.TrimSpace(row.ID) == "" {
		return AccountInfo{}, ports.ErrNotFound
	}
	kind := strings.ToLower(strings.TrimSpace(row.Kind))
	if kind != AccountKindOrg {
		kind = AccountKindPersonal
	}
	return AccountInfo{
		ID:     strings.TrimSpace(row.ID),
		Slug:   strings.TrimSpace(row.Slug),
		Name:   strings.TrimSpace(row.Name),
		Kind:   kind,
		PlanID: strings.TrimSpace(row.PlanID),
	}, nil
}

// LookupUser resolves user email and human-readable display name.
func (s *Store) LookupUser(ctx context.Context, userID string) (UserInfo, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return UserInfo{}, ports.ErrNotFound
	}
	var row struct {
		ID          string
		Email       string
		DisplayName string
	}
	err := s.db.WithContext(ctx).
		Raw(`SELECT id, email, COALESCE(NULLIF(display_name, ''), email) AS display_name FROM users WHERE id = ? LIMIT 1`, uid).
		Scan(&row).Error
	if err != nil {
		var basic struct {
			ID    string
			Email string
		}
		if err2 := s.db.WithContext(ctx).
			Raw(`SELECT id, email FROM users WHERE id = ? LIMIT 1`, uid).
			Scan(&basic).Error; err2 != nil {
			return UserInfo{}, fmt.Errorf("inferencetiers: lookup user: %w", err2)
		}
		if basic.ID == "" {
			return UserInfo{}, ports.ErrNotFound
		}
		return UserInfo{
			ID:          strings.TrimSpace(basic.ID),
			Email:       strings.TrimSpace(basic.Email),
			DisplayName: strings.TrimSpace(basic.Email),
		}, nil
	}
	if strings.TrimSpace(row.ID) == "" {
		return UserInfo{}, ports.ErrNotFound
	}
	return UserInfo{
		ID:          strings.TrimSpace(row.ID),
		Email:       strings.TrimSpace(row.Email),
		DisplayName: strings.TrimSpace(row.DisplayName),
	}, nil
}

type teamPolicyRow struct {
	AccountID               string    `gorm:"column:account_id;primaryKey"`
	TeamTokenEnabled        bool      `gorm:"column:team_token_enabled"`
	TeamByokEnabled         bool      `gorm:"column:team_byok_enabled"`
	CloudInferenceEnabled   bool      `gorm:"column:cloud_inference_enabled"`
	AllowPersonalByok       bool      `gorm:"column:allow_personal_byok"`
	EnabledModelsRestricted bool      `gorm:"column:enabled_models_restricted"`
	MonthlyBudgetMicros     int64     `gorm:"column:monthly_budget_micros"`
	EnabledModels           string    `gorm:"column:enabled_models"`
	Version                 int64     `gorm:"column:version"`
	UpdatedBy               string    `gorm:"column:updated_by"`
	CreatedAt               time.Time `gorm:"column:created_at"`
	UpdatedAt               time.Time `gorm:"column:updated_at"`
}

func (teamPolicyRow) TableName() string { return "team_inference_policies" }

func (r teamPolicyRow) toDomain() TeamInferencePolicy {
	var models []string
	if strings.TrimSpace(r.EnabledModels) != "" {
		_ = json.Unmarshal([]byte(r.EnabledModels), &models)
	}
	if models == nil {
		models = []string{}
	}
	cloudInf := r.CloudInferenceEnabled
	allowPersonal := r.AllowPersonalByok
	restricted := r.EnabledModelsRestricted
	return TeamInferencePolicy{
		AccountID:               strings.TrimSpace(r.AccountID),
		TeamTokenEnabled:        r.TeamTokenEnabled,
		TeamByokEnabled:         r.TeamByokEnabled,
		CloudInferenceEnabled:   &cloudInf,
		AllowPersonalByok:       &allowPersonal,
		EnabledModelsRestricted: &restricted,
		MonthlyBudgetMicros:     r.MonthlyBudgetMicros,
		EnabledModels:           models,
		Version:                 r.Version,
		UpdatedBy:               strings.TrimSpace(r.UpdatedBy),
		CreatedAt:               r.CreatedAt.UTC(),
		UpdatedAt:               r.UpdatedAt.UTC(),
	}
}

// withTenantTx scopes a query or mutation to accountID, setting PostgreSQL
// transaction-local `app.account_id` for row-level security enforcement.
func (s *Store) withTenantTx(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	acct := strings.TrimSpace(accountID)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres && acct != "" {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
				return err
			}
		}
		return fn(tx)
	})
}

// GetTeamPolicy loads the Team/Org inference policy row for accountID.
// Returns (zero, false, nil) when no explicit row has been saved yet.
func (s *Store) GetTeamPolicy(ctx context.Context, accountID string) (TeamInferencePolicy, bool, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return TeamInferencePolicy{}, false, nil
	}
	var row teamPolicyRow
	var found bool
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		res := tx.Where("account_id = ?", acctID).Limit(1).Find(&row)
		if res.Error != nil {
			return fmt.Errorf("inferencetiers: get team policy: %w", res.Error)
		}
		found = res.RowsAffected > 0 && strings.TrimSpace(row.AccountID) != ""
		return nil
	})
	if err != nil {
		return TeamInferencePolicy{}, false, err
	}
	if !found {
		return TeamInferencePolicy{}, false, nil
	}
	return row.toDomain(), true, nil
}

// PutTeamPolicy creates or updates the Team/Org inference policy for an org account.
func (s *Store) PutTeamPolicy(ctx context.Context, pol TeamInferencePolicy, expectedVersion *int64) (TeamInferencePolicy, error) {
	acctID := strings.TrimSpace(pol.AccountID)
	if acctID == "" {
		return TeamInferencePolicy{}, fmt.Errorf("%w: account_id is required", ErrInvalidInput)
	}
	if pol.MonthlyBudgetMicros < 0 {
		return TeamInferencePolicy{}, fmt.Errorf("%w: monthly_budget_micros must be >= 0", ErrInvalidInput)
	}
	cleanModels := sanitizeEnabledModels(pol.EnabledModels)
	rawModels, err := json.Marshal(cleanModels)
	if err != nil {
		return TeamInferencePolicy{}, fmt.Errorf("inferencetiers: marshal enabled_models: %w", err)
	}

	now := s.clock.Now().UTC()
	var saved TeamInferencePolicy
	err = s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		var existing teamPolicyRow
		res := tx.Where("account_id = ?", acctID).Limit(1).Find(&existing)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 || strings.TrimSpace(existing.AccountID) == "" {
			if expectedVersion != nil && *expectedVersion > 0 {
				return ports.ErrConflict
			}
			cloudInf := pol.IsCloudInferenceEnabled()
			allowPersonal := pol.IsPersonalByokAllowed()
			restricted := pol.IsEnabledModelsRestricted()
			row := teamPolicyRow{
				AccountID:               acctID,
				TeamTokenEnabled:        pol.TeamTokenEnabled,
				TeamByokEnabled:         pol.TeamByokEnabled,
				CloudInferenceEnabled:   cloudInf,
				AllowPersonalByok:       allowPersonal,
				EnabledModelsRestricted: restricted,
				MonthlyBudgetMicros:     pol.MonthlyBudgetMicros,
				EnabledModels:           string(rawModels),
				Version:                 1,
				UpdatedBy:               strings.TrimSpace(pol.UpdatedBy),
				CreatedAt:               now,
				UpdatedAt:               now,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			saved = row.toDomain()
			return nil
		}
		if expectedVersion != nil && existing.Version != *expectedVersion {
			return ports.ErrConflict
		}
		cloudInf := existing.CloudInferenceEnabled
		if pol.CloudInferenceEnabled != nil {
			cloudInf = *pol.CloudInferenceEnabled
		}
		allowPersonal := existing.AllowPersonalByok
		if pol.AllowPersonalByok != nil {
			allowPersonal = *pol.AllowPersonalByok
		}
		restricted := pol.IsEnabledModelsRestricted()
		nextVer := existing.Version + 1
		upd := tx.Model(&teamPolicyRow{}).
			Where("account_id = ? AND version = ?", acctID, existing.Version).
			Updates(map[string]any{
				"team_token_enabled":        pol.TeamTokenEnabled,
				"team_byok_enabled":         pol.TeamByokEnabled,
				"cloud_inference_enabled":   cloudInf,
				"allow_personal_byok":       allowPersonal,
				"enabled_models_restricted": restricted,
				"monthly_budget_micros":     pol.MonthlyBudgetMicros,
				"enabled_models":            string(rawModels),
				"version":                   nextVer,
				"updated_by":                strings.TrimSpace(pol.UpdatedBy),
				"updated_at":                now,
			})
		if upd.Error != nil {
			return upd.Error
		}
		if upd.RowsAffected == 0 {
			return ports.ErrConflict
		}
		saved = TeamInferencePolicy{
			AccountID:               acctID,
			TeamTokenEnabled:        pol.TeamTokenEnabled,
			TeamByokEnabled:         pol.TeamByokEnabled,
			CloudInferenceEnabled:   BoolPtr(cloudInf),
			AllowPersonalByok:       BoolPtr(allowPersonal),
			EnabledModelsRestricted: BoolPtr(restricted),
			MonthlyBudgetMicros:     pol.MonthlyBudgetMicros,
			EnabledModels:           cleanModels,
			Version:                 nextVer,
			UpdatedBy:               strings.TrimSpace(pol.UpdatedBy),
			CreatedAt:               existing.CreatedAt.UTC(),
			UpdatedAt:               now,
		}
		return nil
	})
	if err != nil {
		return TeamInferencePolicy{}, err
	}
	return saved, nil
}

// UpsertOrgGovernancePolicy atomically updates only the Org-level Cloud
// Inference and Personal BYOK switches on team_inference_policies while
// preserving existing Team Token, Team BYOK, budget, and enabled_models
// settings (CR-034). When creating a brand-new governance row for an Org that
// has never saved an Org Admin allowlist, enabled_models_restricted is set to
// false so Plan ∩ Bifrost Cloud Inference models remain available instead of
// being blocked by an empty allowlist.
func (s *Store) UpsertOrgGovernancePolicy(
	ctx context.Context,
	accountID string,
	cloudInferenceEnabled *bool,
	allowPersonalByok *bool,
	actor string,
) (TeamInferencePolicy, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return TeamInferencePolicy{}, fmt.Errorf("%w: account_id is required", ErrInvalidInput)
	}
	var saved TeamInferencePolicy
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		var err error
		saved, err = s.upsertOrgGovernancePolicyInTx(tx, acctID, cloudInferenceEnabled, allowPersonalByok, actor)
		return err
	})
	if err != nil {
		return TeamInferencePolicy{}, err
	}
	return saved, nil
}

// UpsertOrgGovernancePolicyTx runs UpsertOrgGovernancePolicy inside a caller-managed
// transaction (for atomic account + org governance creation/updates on PostgreSQL
// and SQLite without running DDL in the request path).
func (s *Store) UpsertOrgGovernancePolicyTx(
	tx *gorm.DB,
	accountID string,
	cloudInferenceEnabled *bool,
	allowPersonalByok *bool,
	actor string,
) (TeamInferencePolicy, error) {
	if tx == nil {
		return TeamInferencePolicy{}, fmt.Errorf("%w: tx is required", ErrInvalidInput)
	}
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return TeamInferencePolicy{}, fmt.Errorf("%w: account_id is required", ErrInvalidInput)
	}
	if s.dialect == DialectPostgres {
		if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acctID).Error; err != nil {
			return TeamInferencePolicy{}, err
		}
	}
	return s.upsertOrgGovernancePolicyInTx(tx, acctID, cloudInferenceEnabled, allowPersonalByok, actor)
}

func (s *Store) upsertOrgGovernancePolicyInTx(
	tx *gorm.DB,
	acctID string,
	cloudInferenceEnabled *bool,
	allowPersonalByok *bool,
	actor string,
) (TeamInferencePolicy, error) {
	now := s.clock.Now().UTC()
	cleanActor := strings.TrimSpace(actor)
	initCloudInf := true
	if cloudInferenceEnabled != nil {
		initCloudInf = *cloudInferenceEnabled
	}
	initAllowPersonal := true
	if allowPersonalByok != nil {
		initAllowPersonal = *allowPersonalByok
	}

	// Atomically insert or update ONLY the requested governance columns so
	// concurrent Org Admin writes to enabled_models, budget, or Team Token/BYOK
	// flags are never overwritten.
	if s.dialect == DialectPostgres {
		setClauses := []string{"version = team_inference_policies.version + 1", "updated_by = EXCLUDED.updated_by", "updated_at = EXCLUDED.updated_at"}
		if cloudInferenceEnabled != nil {
			setClauses = append(setClauses, "cloud_inference_enabled = EXCLUDED.cloud_inference_enabled")
		}
		if allowPersonalByok != nil {
			setClauses = append(setClauses, "allow_personal_byok = EXCLUDED.allow_personal_byok")
		}
		stmt := fmt.Sprintf(`INSERT INTO team_inference_policies
			(account_id, team_token_enabled, team_byok_enabled, cloud_inference_enabled, allow_personal_byok, enabled_models_restricted, monthly_budget_micros, enabled_models, version, updated_by, created_at, updated_at)
			VALUES (?, true, true, ?, ?, false, 0, '[]'::jsonb, 1, ?, ?, ?)
			ON CONFLICT (account_id) DO UPDATE SET %s`, strings.Join(setClauses, ", "))
		if err := tx.Exec(stmt, acctID, initCloudInf, initAllowPersonal, cleanActor, now, now).Error; err != nil {
			return TeamInferencePolicy{}, err
		}
	} else {
		setClauses := []string{"version = team_inference_policies.version + 1", "updated_by = excluded.updated_by", "updated_at = excluded.updated_at"}
		if cloudInferenceEnabled != nil {
			setClauses = append(setClauses, "cloud_inference_enabled = excluded.cloud_inference_enabled")
		}
		if allowPersonalByok != nil {
			setClauses = append(setClauses, "allow_personal_byok = excluded.allow_personal_byok")
		}
		stmt := fmt.Sprintf(`INSERT INTO team_inference_policies
			(account_id, team_token_enabled, team_byok_enabled, cloud_inference_enabled, allow_personal_byok, enabled_models_restricted, monthly_budget_micros, enabled_models, version, updated_by, created_at, updated_at)
			VALUES (?, 1, 1, ?, ?, 0, 0, '[]', 1, ?, ?, ?)
			ON CONFLICT (account_id) DO UPDATE SET %s`, strings.Join(setClauses, ", "))
		if err := tx.Exec(stmt, acctID, initCloudInf, initAllowPersonal, cleanActor, now, now).Error; err != nil {
			return TeamInferencePolicy{}, err
		}
	}

	var saved teamPolicyRow
	if err := tx.Where("account_id = ?", acctID).Limit(1).Take(&saved).Error; err != nil {
		return TeamInferencePolicy{}, err
	}
	return saved.toDomain(), nil
}

// MonthlyCloudTokenSpendMicros sums current-month HuGo Cloud usage_ledger spend for an account.
// If the usage_ledger table does not exist in a minimal test schema, it returns 0, nil.
func (s *Store) MonthlyCloudTokenSpendMicros(ctx context.Context, accountID string, now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return 0, nil
	}
	if now.IsZero() {
		now = s.clock.Now().UTC()
	}
	monthStart := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	var total int64
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return tx.Raw(
			`SELECT COALESCE(SUM(billed_cost_micros), 0) FROM usage_ledger WHERE account_id = ? AND hosted_by = 'hugo_cloud' AND at >= ?`,
			acctID, monthStart,
		).Scan(&total).Error
	})
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "no such table: usage_ledger") ||
			strings.Contains(low, `relation "usage_ledger" does not exist`) ||
			strings.Contains(low, "undefined_table") {
			return 0, nil
		}
		return 0, fmt.Errorf("inferencetiers: query monthly cloud spend: %w", err)
	}
	return total, nil
}

// lookupBifrostEnabledModels reads the latest active Bifrost revision's
// metadata.enabled_models from platform_config_revisions (if present).
func (s *Store) lookupBifrostEnabledModels(ctx context.Context) ([]string, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, nil
	}
	var row struct {
		Metadata string `gorm:"column:metadata"`
	}
	res := s.db.WithContext(ctx).
		Raw(`SELECT metadata FROM platform_config_revisions WHERE component = 'bifrost' ORDER BY revision DESC LIMIT 1`).
		Scan(&row)
	if res.Error != nil {
		low := strings.ToLower(res.Error.Error())
		if strings.Contains(low, "no such table") ||
			strings.Contains(low, "does not exist") ||
			strings.Contains(low, "undefined_table") {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("inferencetiers: lookup bifrost enabled models: %w", res.Error)
	}
	if res.RowsAffected == 0 || strings.TrimSpace(row.Metadata) == "" {
		return nil, false, nil
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(row.Metadata), &meta); err != nil {
		return nil, false, nil
	}
	rawVal, exists := meta["enabled_models"]
	if !exists {
		return nil, false, nil
	}
	models := parseJSONStringSlice(rawVal)
	return models, true, nil
}

// lookupPlanCloudInference reads hugo_inference_enabled and cloud_inference_models
// from plans for planID (gracefully unconstrained if plans table/row is absent).
func (s *Store) lookupPlanCloudInference(ctx context.Context, planID string) (enabled bool, models []string, configured bool, err error) {
	pid := strings.TrimSpace(planID)
	if s == nil || s.db == nil || pid == "" {
		return true, nil, false, nil
	}
	var row struct {
		Entitlements string `gorm:"column:entitlements"`
	}
	res := s.db.WithContext(ctx).
		Raw(`SELECT entitlements FROM plans WHERE id = ? LIMIT 1`, pid).
		Scan(&row)
	if res.Error != nil {
		low := strings.ToLower(res.Error.Error())
		if strings.Contains(low, "no such table") ||
			strings.Contains(low, "does not exist") ||
			strings.Contains(low, "undefined_table") {
			return true, nil, false, nil
		}
		return true, nil, false, fmt.Errorf("inferencetiers: lookup plan %q: %w", pid, res.Error)
	}
	if res.RowsAffected == 0 || strings.TrimSpace(row.Entitlements) == "" {
		return true, nil, false, nil
	}
	var ent map[string]any
	if err := json.Unmarshal([]byte(row.Entitlements), &ent); err != nil {
		return true, nil, false, nil
	}
	enabled = true
	if rawEnabled, ok := ent["hugo_inference_enabled"]; ok {
		if b, ok := rawEnabled.(bool); ok {
			enabled = b
		}
	}
	if rawModels, exists := ent["cloud_inference_models"]; exists {
		models = parseJSONStringSlice(rawModels)
		configured = true
	}
	return enabled, models, configured, nil
}

func parseJSONStringSlice(raw any) []string {
	arr, ok := raw.([]any)
	if !ok {
		return []string{}
	}
	seen := make(map[string]struct{}, len(arr))
	out := make([]string, 0, len(arr))
	for _, elem := range arr {
		s, ok := elem.(string)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// ResolveCloudInferenceGovernance computes the effective 4-layer Cloud Inference
// & Personal BYOK governance state for accountID (Bifrost Router -> Plan -> Org Policy).
func (s *Store) ResolveCloudInferenceGovernance(ctx context.Context, accountID string) (CloudInferenceGovernance, error) {
	acct, err := s.LookupAccount(ctx, accountID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return CloudInferenceGovernance{
				PlanHugoInferenceEnabled: true,
				OrgCloudInferenceEnabled: true,
				AllowPersonalByok:        true,
				CloudInferenceEnabled:    true,
				PersonalTokensAllowed:    true,
			}, nil
		}
		return CloudInferenceGovernance{}, err
	}
	bifrostModels, bifrostConfigured, err := s.lookupBifrostEnabledModels(ctx)
	if err != nil {
		return CloudInferenceGovernance{}, err
	}
	planEnabled, planModels, planConfigured, err := s.lookupPlanCloudInference(ctx, acct.PlanID)
	if err != nil {
		return CloudInferenceGovernance{}, err
	}

	gov := CloudInferenceGovernance{
		Account:                  acct,
		BifrostModelsConfigured:  bifrostConfigured,
		BifrostEnabledModels:     bifrostModels,
		PlanHugoInferenceEnabled: planEnabled,
		PlanModelsConfigured:     planConfigured,
		PlanCloudInferenceModels: planModels,
		OrgCloudInferenceEnabled: true,
		AllowPersonalByok:        true,
	}
	if acct.Kind == AccountKindOrg {
		pol, found, err := s.GetTeamPolicy(ctx, acct.ID)
		if err != nil {
			return CloudInferenceGovernance{}, err
		}
		if found {
			gov.OrgPolicyFound = true
			gov.OrgPolicy = pol
			gov.OrgCloudInferenceEnabled = pol.IsCloudInferenceEnabled()
			gov.AllowPersonalByok = pol.IsPersonalByokAllowed()
		}
	}
	gov.CloudInferenceEnabled = gov.PlanHugoInferenceEnabled && gov.OrgCloudInferenceEnabled
	gov.PersonalTokensAllowed = acct.Kind != AccountKindOrg || gov.AllowPersonalByok
	if corestore.IsBlockedPlanID(acct.PlanID) {
		gov.PlanHugoInferenceEnabled = false
		gov.CloudInferenceEnabled = false
		gov.PersonalTokensAllowed = false
	}
	return gov, nil
}

// EvaluatePersonalByokAllowed enforces Org-level Personal BYOK token governance (CR-034).
// Returns ErrAccountBlocked when the account is on the system-protected `blocked` plan (CR-049),
// or ErrPersonalByokDisabledByOrg when an Organization sets allow_personal_byok == false.
func (s *Store) EvaluatePersonalByokAllowed(ctx context.Context, accountID string) error {
	gov, err := s.ResolveCloudInferenceGovernance(ctx, accountID)
	if err != nil {
		return err
	}
	if corestore.IsBlockedPlanID(gov.Account.PlanID) {
		return ErrAccountBlocked
	}
	if !gov.PersonalTokensAllowed {
		return ErrPersonalByokDisabledByOrg
	}
	return nil
}

// checkNotBlocked returns ErrAccountBlocked when either accountID is on the
// system-protected `blocked` plan or userID holds a personal workspace on the
// `blocked` plan (CR-049). Returns a non-nil error on unexpected DB errors so
// runtime key unsealing fails closed.
func (s *Store) checkNotBlocked(ctx context.Context, accountID, userID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	if strings.TrimSpace(accountID) != "" {
		acct, err := s.LookupAccount(ctx, accountID)
		if err != nil {
			if corestore.IsMissingTableError(err) {
				return nil
			}
			if !errors.Is(err, ports.ErrNotFound) {
				return err
			}
		} else if corestore.IsBlockedPlanID(acct.PlanID) {
			return ErrAccountBlocked
		}
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil
	}
	var rawBlockedIDs []string
	if err := s.db.WithContext(ctx).Table("accounts").
		Where("LOWER(TRIM(COALESCE(plan_id, ''))) = ?", corestore.BlockedPlanID).
		Pluck("id", &rawBlockedIDs).Error; err != nil {
		if corestore.IsMissingTableError(err) {
			return nil
		}
		return fmt.Errorf("inferencetiers: query blocked accounts: %w", err)
	}
	if len(rawBlockedIDs) == 0 {
		return nil
	}
	personalBlockedIDs := make([]string, 0, len(rawBlockedIDs))
	hasKind := corestore.HasColumn(s.db, "accounts", "kind")
	for _, rawID := range rawBlockedIDs {
		aid := strings.TrimSpace(rawID)
		if aid == "" {
			continue
		}
		if hasKind {
			var kind string
			if err := s.db.WithContext(ctx).Table("accounts").
				Select("COALESCE(NULLIF(kind, ''), 'personal')").
				Where("id = ?", aid).
				Scan(&kind).Error; err != nil {
				return fmt.Errorf("inferencetiers: query account kind: %w", err)
			}
			if strings.EqualFold(strings.TrimSpace(kind), AccountKindOrg) {
				continue
			}
		}
		personalBlockedIDs = append(personalBlockedIDs, aid)
	}
	if len(personalBlockedIDs) == 0 {
		return nil
	}
	if s.dialect == DialectPostgres {
		blocked := false
		if txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var prevAcct string
			_ = tx.Raw("SELECT COALESCE(current_setting('app.account_id', true), '')").Scan(&prevAcct).Error
			defer func() {
				_ = tx.Exec("SELECT set_config('app.account_id', ?, true)", prevAcct).Error
			}()
			for _, aid := range personalBlockedIDs {
				if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", aid).Error; err != nil {
					return err
				}
				var cnt int64
				if err := tx.Table("memberships").
					Where("account_id = ? AND user_id = ?", aid, uid).
					Count(&cnt).Error; err != nil {
					return err
				}
				if cnt > 0 {
					blocked = true
					return nil
				}
			}
			return nil
		}); txErr != nil {
			if corestore.IsMissingTableError(txErr) {
				return nil
			}
			return fmt.Errorf("inferencetiers: check user personal blocked membership: %w", txErr)
		}
		if blocked {
			return ErrAccountBlocked
		}
		return nil
	}
	var cnt int64
	if err := s.db.WithContext(ctx).Table("memberships").
		Where("account_id IN ? AND user_id = ?", personalBlockedIDs, uid).
		Count(&cnt).Error; err != nil {
		if corestore.IsMissingTableError(err) {
			return nil
		}
		return fmt.Errorf("inferencetiers: check user personal blocked membership: %w", err)
	}
	if cnt > 0 {
		return ErrAccountBlocked
	}
	return nil
}

// CheckPersonalByokRuntimeAllowed enforces blocked-plan (both target account
// and user's personal workspace) and Org-level Personal BYOK governance before
// unsealing or dispatching Personal BYOK credentials at runtime (CR-034, CR-049).
func (s *Store) CheckPersonalByokRuntimeAllowed(ctx context.Context, accountID, userID string) error {
	if err := s.checkNotBlocked(ctx, accountID, userID); err != nil {
		return err
	}
	if s == nil || s.db == nil || strings.TrimSpace(accountID) == "" {
		return nil
	}
	if err := s.EvaluatePersonalByokAllowed(ctx, accountID); err != nil {
		if errors.Is(err, ports.ErrNotFound) || corestore.IsMissingTableError(err) {
			return nil
		}
		return err
	}
	return nil
}

// BuildOrgCloudModelFilter loads the account, Bifrost Router allowlist, Plan
// cloud_inference_models, and Team/Org policy ONCE and returns a predicate for
// filtering HuGo Inference (Cloud Bifrost) catalog models without N+1 queries.
func (s *Store) BuildOrgCloudModelFilter(ctx context.Context, accountID string) (func(modelID, upstreamModel string, aliases []string) bool, error) {
	gov, err := s.ResolveCloudInferenceGovernance(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if !gov.CloudInferenceEnabled {
		return func(string, string, []string) bool { return false }, nil
	}

	var orgEnabled []string
	checkOrgAllowlist := false
	if gov.Account.Kind == AccountKindOrg && gov.OrgPolicyFound {
		if !gov.OrgPolicy.TeamTokenEnabled {
			return func(string, string, []string) bool { return false }, nil
		}
		if gov.OrgPolicy.MonthlyBudgetMicros > 0 {
			spend, err := s.MonthlyCloudTokenSpendMicros(ctx, gov.Account.ID, s.clock.Now().UTC())
			if err != nil {
				return nil, err
			}
			if spend >= gov.OrgPolicy.MonthlyBudgetMicros {
				return func(string, string, []string) bool { return false }, nil
			}
		}
		if gov.OrgPolicy.IsEnabledModelsRestricted() {
			orgEnabled = append([]string(nil), gov.OrgPolicy.EnabledModels...)
			checkOrgAllowlist = true
		}
	}

	bifrostConfigured := gov.BifrostModelsConfigured
	bifrostModels := append([]string(nil), gov.BifrostEnabledModels...)
	planConfigured := gov.PlanModelsConfigured
	planModels := append([]string(nil), gov.PlanCloudInferenceModels...)

	return func(modelID, _ string, aliases []string) bool {
		if bifrostConfigured && !ModelMatchesAllowlist(modelID, aliases, bifrostModels) {
			return false
		}
		if planConfigured && !ModelMatchesAllowlist(modelID, aliases, planModels) {
			return false
		}
		if checkOrgAllowlist && !ModelMatchesAllowlist(modelID, aliases, orgEnabled) {
			return false
		}
		return true
	}, nil
}

// EvaluateOrgInferenceAccess enforces CR-031 + CR-034 inference governance rules
// across Bifrost Router -> Plan -> Org Policy on inference execution and bot model assignment:
//   - Standalone `personal` accounts cannot invoke `team_byok:*` / `org_byok:*` models (ErrOrgRequired).
//   - For `team_byok:*` models on `org` accounts: requires `team_byok_enabled == true`
//     AND membership in `enabled_models` (independent of `cloud_inference_enabled`).
//   - For HuGo Cloud Inference (Bifrost) models on any account:
//     1. Plan must have `hugo_inference_enabled == true` (`ErrPlanCloudInferenceDisabled`).
//     2. Org must have `cloud_inference_enabled == true` (`ErrOrgCloudInferenceDisabled`).
//     3. If Bifrost Router has `enabled_models` configured, model must be enabled (`ErrModelNotEnabledInBifrost`).
//     4. If Plan has `cloud_inference_models` configured, model must be enabled (`ErrModelNotEnabledInPlan`).
//     5. If Org has `team_inference_policies`, requires `team_token_enabled == true`,
//     remaining monthly budget (when > 0), AND membership in `enabled_models`.
func (s *Store) EvaluateOrgInferenceAccess(ctx context.Context, accountID, modelRef string, aliases []string) error {
	gov, err := s.ResolveCloudInferenceGovernance(ctx, accountID)
	if err != nil {
		return err
	}
	if corestore.IsBlockedPlanID(gov.Account.PlanID) {
		return ErrAccountBlocked
	}
	isTeamByok := IsTeamByokModelRef(modelRef)
	if gov.Account.ID == "" {
		if isTeamByok {
			return ErrOrgRequired
		}
		return nil
	}
	if gov.Account.Kind != AccountKindOrg {
		if isTeamByok {
			return ErrOrgRequired
		}
		if !gov.PlanHugoInferenceEnabled {
			return ErrPlanCloudInferenceDisabled
		}
		if gov.BifrostModelsConfigured && !ModelMatchesAllowlist(modelRef, aliases, gov.BifrostEnabledModels) {
			return ErrModelNotEnabledInBifrost
		}
		if gov.PlanModelsConfigured && !ModelMatchesAllowlist(modelRef, aliases, gov.PlanCloudInferenceModels) {
			return ErrModelNotEnabledInPlan
		}
		return nil
	}

	if isTeamByok {
		if !gov.OrgPolicyFound {
			return ErrModelNotEnabledByOrgAdmin
		}
		if !gov.OrgPolicy.TeamByokEnabled {
			return ErrTeamByokDisabled
		}
		if !ModelMatchesAllowlist(modelRef, aliases, gov.OrgPolicy.EnabledModels) {
			return ErrModelNotEnabledByOrgAdmin
		}
		return nil
	}

	// HuGo Cloud Inference (Bifrost) model on an Organization account.
	if !gov.PlanHugoInferenceEnabled {
		return ErrPlanCloudInferenceDisabled
	}
	if !gov.OrgCloudInferenceEnabled {
		return ErrOrgCloudInferenceDisabled
	}
	if gov.BifrostModelsConfigured && !ModelMatchesAllowlist(modelRef, aliases, gov.BifrostEnabledModels) {
		return ErrModelNotEnabledInBifrost
	}
	if gov.PlanModelsConfigured && !ModelMatchesAllowlist(modelRef, aliases, gov.PlanCloudInferenceModels) {
		return ErrModelNotEnabledInPlan
	}
	if !gov.OrgPolicyFound {
		return nil
	}
	if !gov.OrgPolicy.TeamTokenEnabled {
		return ErrTeamTokenDisabled
	}
	if gov.OrgPolicy.MonthlyBudgetMicros > 0 {
		spend, err := s.MonthlyCloudTokenSpendMicros(ctx, gov.Account.ID, s.clock.Now().UTC())
		if err != nil {
			return err
		}
		if spend >= gov.OrgPolicy.MonthlyBudgetMicros {
			return fmt.Errorf("%w: monthly Team/Org Token budget exhausted", ErrTeamTokenDisabled)
		}
	}
	if gov.OrgPolicy.IsEnabledModelsRestricted() && !ModelMatchesAllowlist(modelRef, aliases, gov.OrgPolicy.EnabledModels) {
		return ErrModelNotEnabledByOrgAdmin
	}
	return nil
}

// ---- Team BYOK Keys ----

type teamByokKeyRow struct {
	ID            string     `gorm:"column:id;primaryKey"`
	AccountID     string     `gorm:"column:account_id"`
	Provider      string     `gorm:"column:provider"`
	Label         string     `gorm:"column:label"`
	BaseURL       string     `gorm:"column:base_url"`
	Fingerprint   string     `gorm:"column:fingerprint"`
	Ciphertext    []byte     `gorm:"column:ciphertext"`
	DEKWrapped    []byte     `gorm:"column:dek_wrapped"`
	KMSKeyVersion string     `gorm:"column:kms_key_version"`
	Status        string     `gorm:"column:status"`
	CreatedBy     string     `gorm:"column:created_by"`
	CreatedAt     time.Time  `gorm:"column:created_at"`
	RotatedAt     *time.Time `gorm:"column:rotated_at"`
	RevokedAt     *time.Time `gorm:"column:revoked_at"`
	Version       int64      `gorm:"column:version"`
}

func (teamByokKeyRow) TableName() string { return "team_byok_keys" }

func (r teamByokKeyRow) toDomain() TeamByokKey {
	return TeamByokKey{
		ID:            strings.TrimSpace(r.ID),
		AccountID:     strings.TrimSpace(r.AccountID),
		Provider:      strings.TrimSpace(r.Provider),
		Label:         strings.TrimSpace(r.Label),
		BaseURL:       strings.TrimSpace(r.BaseURL),
		Fingerprint:   strings.TrimSpace(r.Fingerprint),
		Ciphertext:    append([]byte(nil), r.Ciphertext...),
		DEKWrapped:    append([]byte(nil), r.DEKWrapped...),
		KMSKeyVersion: strings.TrimSpace(r.KMSKeyVersion),
		Status:        strings.TrimSpace(r.Status),
		CreatedBy:     strings.TrimSpace(r.CreatedBy),
		CreatedAt:     r.CreatedAt.UTC(),
		RotatedAt:     cloneTimePtr(r.RotatedAt),
		RevokedAt:     cloneTimePtr(r.RevokedAt),
		Version:       r.Version,
	}
}

// ListTeamByokKeys returns all Team BYOK keys for an account ordered deterministically by id.
func (s *Store) ListTeamByokKeys(ctx context.Context, accountID string) ([]TeamByokKey, error) {
	acctID := strings.TrimSpace(accountID)
	var rows []teamByokKeyRow
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return tx.Where("account_id = ?", acctID).Order("id ASC").Find(&rows).Error
	}); err != nil {
		return nil, fmt.Errorf("inferencetiers: list team byok keys: %w", err)
	}
	out := make([]TeamByokKey, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.toDomain())
	}
	return out, nil
}

// GetTeamByokKey loads one Team BYOK key scoped to accountID.
func (s *Store) GetTeamByokKey(ctx context.Context, accountID, keyID string) (TeamByokKey, error) {
	acctID := strings.TrimSpace(accountID)
	var row teamByokKeyRow
	var found bool
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		res := tx.Where("account_id = ? AND id = ?", acctID, strings.TrimSpace(keyID)).Limit(1).Find(&row)
		if res.Error != nil {
			return fmt.Errorf("inferencetiers: get team byok key: %w", res.Error)
		}
		found = res.RowsAffected > 0 && strings.TrimSpace(row.ID) != ""
		return nil
	}); err != nil {
		return TeamByokKey{}, err
	}
	if !found {
		return TeamByokKey{}, ports.ErrNotFound
	}
	return row.toDomain(), nil
}

// CreateTeamByokKey seals a write-only Team BYOK provider API key at rest.
func (s *Store) CreateTeamByokKey(ctx context.Context, accountID, createdBy, provider, label, baseURL, plaintextAPIKey string) (TeamByokKey, error) {
	if s.cipher == nil {
		return TeamByokKey{}, ErrCipherUnavailable
	}
	acctID := strings.TrimSpace(accountID)
	prov := strings.ToLower(strings.TrimSpace(provider))
	lbl := strings.TrimSpace(label)
	burl, err := validateOptionalBaseURL(baseURL)
	if err != nil {
		return TeamByokKey{}, err
	}
	secret := strings.TrimSpace(plaintextAPIKey)
	if acctID == "" || !ValidByokProvider(prov) || lbl == "" || len(secret) < 4 {
		return TeamByokKey{}, fmt.Errorf("%w: provider, label, and api_key are required", ErrInvalidInput)
	}

	now := s.clock.Now().UTC()
	id := newULID(now)
	sealed, err := s.cipher.Seal(ctx, aadScopeTeamByok+acctID, id, map[string]string{
		"api_key":  secret,
		"provider": prov,
	})
	if err != nil {
		return TeamByokKey{}, fmt.Errorf("inferencetiers: seal team byok key: %w", err)
	}
	row := teamByokKeyRow{
		ID:            id,
		AccountID:     acctID,
		Provider:      prov,
		Label:         lbl,
		BaseURL:       burl,
		Fingerprint:   FingerprintSecret(secret),
		Ciphertext:    sealed.Ciphertext,
		DEKWrapped:    sealed.DEKWrapped,
		KMSKeyVersion: sealed.KeyVersion,
		Status:        StatusActive,
		CreatedBy:     strings.TrimSpace(createdBy),
		CreatedAt:     now,
		Version:       1,
	}
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return tx.Create(&row).Error
	}); err != nil {
		return TeamByokKey{}, fmt.Errorf("inferencetiers: create team byok key: %w", err)
	}
	return row.toDomain(), nil
}

// RotateTeamByokKey re-seals an active Team BYOK key with a new API key.
func (s *Store) RotateTeamByokKey(ctx context.Context, accountID, keyID, plaintextAPIKey string, label, baseURL *string) (TeamByokKey, error) {
	if s.cipher == nil {
		return TeamByokKey{}, ErrCipherUnavailable
	}
	secret := strings.TrimSpace(plaintextAPIKey)
	if len(secret) < 4 {
		return TeamByokKey{}, fmt.Errorf("%w: api_key must be at least 4 characters", ErrInvalidInput)
	}
	existing, err := s.GetTeamByokKey(ctx, accountID, keyID)
	if err != nil {
		return TeamByokKey{}, err
	}
	if existing.Status != StatusActive {
		return TeamByokKey{}, ErrKeyRevoked
	}
	nextLabel := existing.Label
	if label != nil && strings.TrimSpace(*label) != "" {
		nextLabel = strings.TrimSpace(*label)
	}
	nextBaseURL := existing.BaseURL
	if baseURL != nil {
		cleanURL, err := validateOptionalBaseURL(*baseURL)
		if err != nil {
			return TeamByokKey{}, err
		}
		nextBaseURL = cleanURL
	}

	now := s.clock.Now().UTC()
	sealed, err := s.cipher.Seal(ctx, aadScopeTeamByok+existing.AccountID, existing.ID, map[string]string{
		"api_key":  secret,
		"provider": existing.Provider,
	})
	if err != nil {
		return TeamByokKey{}, fmt.Errorf("inferencetiers: seal rotated team byok key: %w", err)
	}
	fp := FingerprintSecret(secret)
	nextVer := existing.Version + 1
	var rowsAffected int64
	if err := s.withTenantTx(ctx, existing.AccountID, func(tx *gorm.DB) error {
		upd := tx.Model(&teamByokKeyRow{}).
			Where("account_id = ? AND id = ? AND status = ? AND version = ?", existing.AccountID, existing.ID, StatusActive, existing.Version).
			Updates(map[string]any{
				"label":           nextLabel,
				"base_url":        nextBaseURL,
				"fingerprint":     fp,
				"ciphertext":      sealed.Ciphertext,
				"dek_wrapped":     sealed.DEKWrapped,
				"kms_key_version": sealed.KeyVersion,
				"rotated_at":      now,
				"version":         nextVer,
			})
		if upd.Error != nil {
			return fmt.Errorf("inferencetiers: rotate team byok key: %w", upd.Error)
		}
		rowsAffected = upd.RowsAffected
		return nil
	}); err != nil {
		return TeamByokKey{}, err
	}
	if rowsAffected == 0 {
		return TeamByokKey{}, ports.ErrConflict
	}
	existing.Label = nextLabel
	existing.BaseURL = nextBaseURL
	existing.Fingerprint = fp
	existing.Ciphertext = sealed.Ciphertext
	existing.DEKWrapped = sealed.DEKWrapped
	existing.KMSKeyVersion = sealed.KeyVersion
	existing.RotatedAt = &now
	existing.Version = nextVer
	return existing, nil
}

// RevokeTeamByokKey marks a Team BYOK key revoked and scrubs ciphertext & wrapped DEK at rest.
func (s *Store) RevokeTeamByokKey(ctx context.Context, accountID, keyID string) (TeamByokKey, error) {
	existing, err := s.GetTeamByokKey(ctx, accountID, keyID)
	if err != nil {
		return TeamByokKey{}, err
	}
	if existing.Status == StatusRevoked {
		return existing, nil
	}
	now := s.clock.Now().UTC()
	nextVer := existing.Version + 1
	if err := s.withTenantTx(ctx, existing.AccountID, func(tx *gorm.DB) error {
		return tx.Model(&teamByokKeyRow{}).
			Where("account_id = ? AND id = ?", existing.AccountID, existing.ID).
			Updates(map[string]any{
				"status":      StatusRevoked,
				"ciphertext":  nil,
				"dek_wrapped": nil,
				"revoked_at":  now,
				"version":     nextVer,
			}).Error
	}); err != nil {
		return TeamByokKey{}, fmt.Errorf("inferencetiers: revoke team byok key: %w", err)
	}
	existing.Status = StatusRevoked
	existing.Ciphertext = nil
	existing.DEKWrapped = nil
	existing.RevokedAt = &now
	existing.Version = nextVer
	return existing, nil
}

// UnsealTeamByokKey decrypts an active Team BYOK key for direct-to-provider bot runtime dispatch.
func (s *Store) UnsealTeamByokKey(ctx context.Context, accountID, keyID string) (string, error) {
	if err := s.checkNotBlocked(ctx, accountID, ""); err != nil {
		return "", err
	}
	if s.cipher == nil {
		return "", ErrCipherUnavailable
	}
	key, err := s.GetTeamByokKey(ctx, accountID, keyID)
	if err != nil {
		return "", err
	}
	if key.Status != StatusActive {
		return "", ErrKeyRevoked
	}
	if len(key.Ciphertext) == 0 || len(key.DEKWrapped) == 0 {
		return "", ErrKeyNotSealed
	}
	plain, err := s.cipher.Open(ctx, aadScopeTeamByok+key.AccountID, key.ID, key.KMSKeyVersion, key.Ciphertext, key.DEKWrapped)
	if err != nil {
		return "", fmt.Errorf("inferencetiers: open team byok key: %w", err)
	}
	apiKey := strings.TrimSpace(plain["api_key"])
	if apiKey == "" {
		return "", ErrKeyNotSealed
	}
	return apiKey, nil
}

// ---- User Personal BYOK Keys ----

type userByokKeyRow struct {
	ID            string     `gorm:"column:id;primaryKey"`
	AccountID     string     `gorm:"column:account_id"`
	UserID        string     `gorm:"column:user_id"`
	Provider      string     `gorm:"column:provider"`
	Label         string     `gorm:"column:label"`
	BaseURL       string     `gorm:"column:base_url"`
	Fingerprint   string     `gorm:"column:fingerprint"`
	Ciphertext    []byte     `gorm:"column:ciphertext"`
	DEKWrapped    []byte     `gorm:"column:dek_wrapped"`
	KMSKeyVersion string     `gorm:"column:kms_key_version"`
	Status        string     `gorm:"column:status"`
	CreatedAt     time.Time  `gorm:"column:created_at"`
	RotatedAt     *time.Time `gorm:"column:rotated_at"`
	RevokedAt     *time.Time `gorm:"column:revoked_at"`
	Version       int64      `gorm:"column:version"`
}

func (userByokKeyRow) TableName() string { return "user_byok_keys" }

func (r userByokKeyRow) toDomain() UserByokKey {
	return UserByokKey{
		ID:            strings.TrimSpace(r.ID),
		AccountID:     strings.TrimSpace(r.AccountID),
		UserID:        strings.TrimSpace(r.UserID),
		Provider:      strings.TrimSpace(r.Provider),
		Label:         strings.TrimSpace(r.Label),
		BaseURL:       strings.TrimSpace(r.BaseURL),
		Fingerprint:   strings.TrimSpace(r.Fingerprint),
		Ciphertext:    append([]byte(nil), r.Ciphertext...),
		DEKWrapped:    append([]byte(nil), r.DEKWrapped...),
		KMSKeyVersion: strings.TrimSpace(r.KMSKeyVersion),
		Status:        strings.TrimSpace(r.Status),
		CreatedAt:     r.CreatedAt.UTC(),
		RotatedAt:     cloneTimePtr(r.RotatedAt),
		RevokedAt:     cloneTimePtr(r.RevokedAt),
		Version:       r.Version,
	}
}

// ListUserByokKeys lists Personal BYOK keys owned strictly by (accountID, userID).
func (s *Store) ListUserByokKeys(ctx context.Context, accountID, userID string) ([]UserByokKey, error) {
	acctID := strings.TrimSpace(accountID)
	var rows []userByokKeyRow
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return tx.Where("account_id = ? AND user_id = ?", acctID, strings.TrimSpace(userID)).
			Order("id ASC").
			Find(&rows).Error
	}); err != nil {
		return nil, fmt.Errorf("inferencetiers: list user byok keys: %w", err)
	}
	out := make([]UserByokKey, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.toDomain())
	}
	return out, nil
}

// GetUserByokKey fetches a Personal BYOK key strictly owned by (accountID, userID).
func (s *Store) GetUserByokKey(ctx context.Context, accountID, userID, keyID string) (UserByokKey, error) {
	acctID := strings.TrimSpace(accountID)
	var row userByokKeyRow
	var found bool
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		res := tx.Where("account_id = ? AND user_id = ? AND id = ?", acctID, strings.TrimSpace(userID), strings.TrimSpace(keyID)).
			Limit(1).
			Find(&row)
		if res.Error != nil {
			return fmt.Errorf("inferencetiers: get user byok key: %w", res.Error)
		}
		found = res.RowsAffected > 0 && strings.TrimSpace(row.ID) != ""
		return nil
	}); err != nil {
		return UserByokKey{}, err
	}
	if !found {
		return UserByokKey{}, ports.ErrNotFound
	}
	return row.toDomain(), nil
}

// CreateUserByokKey seals a write-only Personal BYOK provider API key at rest.
func (s *Store) CreateUserByokKey(ctx context.Context, accountID, userID, provider, label, baseURL, plaintextAPIKey string) (UserByokKey, error) {
	if s.cipher == nil {
		return UserByokKey{}, ErrCipherUnavailable
	}
	acctID := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	prov := strings.ToLower(strings.TrimSpace(provider))
	lbl := strings.TrimSpace(label)
	burl, err := validateOptionalBaseURL(baseURL)
	if err != nil {
		return UserByokKey{}, err
	}
	secret := strings.TrimSpace(plaintextAPIKey)
	if acctID == "" || uid == "" || !ValidByokProvider(prov) || lbl == "" || len(secret) < 4 {
		return UserByokKey{}, fmt.Errorf("%w: provider, label, and api_key are required", ErrInvalidInput)
	}

	now := s.clock.Now().UTC()
	id := newULID(now)
	sealed, err := s.cipher.Seal(ctx, aadScopeUserByok+acctID+":"+uid, id, map[string]string{
		"api_key":  secret,
		"provider": prov,
	})
	if err != nil {
		return UserByokKey{}, fmt.Errorf("inferencetiers: seal user byok key: %w", err)
	}
	row := userByokKeyRow{
		ID:            id,
		AccountID:     acctID,
		UserID:        uid,
		Provider:      prov,
		Label:         lbl,
		BaseURL:       burl,
		Fingerprint:   FingerprintSecret(secret),
		Ciphertext:    sealed.Ciphertext,
		DEKWrapped:    sealed.DEKWrapped,
		KMSKeyVersion: sealed.KeyVersion,
		Status:        StatusActive,
		CreatedAt:     now,
		Version:       1,
	}
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return tx.Create(&row).Error
	}); err != nil {
		return UserByokKey{}, fmt.Errorf("inferencetiers: create user byok key: %w", err)
	}
	return row.toDomain(), nil
}

// RotateUserByokKey re-seals an active Personal BYOK key owned by (accountID, userID).
func (s *Store) RotateUserByokKey(ctx context.Context, accountID, userID, keyID, plaintextAPIKey string, label, baseURL *string) (UserByokKey, error) {
	if s.cipher == nil {
		return UserByokKey{}, ErrCipherUnavailable
	}
	secret := strings.TrimSpace(plaintextAPIKey)
	if len(secret) < 4 {
		return UserByokKey{}, fmt.Errorf("%w: api_key must be at least 4 characters", ErrInvalidInput)
	}
	existing, err := s.GetUserByokKey(ctx, accountID, userID, keyID)
	if err != nil {
		return UserByokKey{}, err
	}
	if existing.Status != StatusActive {
		return UserByokKey{}, ErrKeyRevoked
	}
	nextLabel := existing.Label
	if label != nil && strings.TrimSpace(*label) != "" {
		nextLabel = strings.TrimSpace(*label)
	}
	nextBaseURL := existing.BaseURL
	if baseURL != nil {
		cleanURL, err := validateOptionalBaseURL(*baseURL)
		if err != nil {
			return UserByokKey{}, err
		}
		nextBaseURL = cleanURL
	}

	now := s.clock.Now().UTC()
	sealed, err := s.cipher.Seal(ctx, aadScopeUserByok+existing.AccountID+":"+existing.UserID, existing.ID, map[string]string{
		"api_key":  secret,
		"provider": existing.Provider,
	})
	if err != nil {
		return UserByokKey{}, fmt.Errorf("inferencetiers: seal rotated user byok key: %w", err)
	}
	fp := FingerprintSecret(secret)
	nextVer := existing.Version + 1
	var rowsAffected int64
	if err := s.withTenantTx(ctx, existing.AccountID, func(tx *gorm.DB) error {
		upd := tx.Model(&userByokKeyRow{}).
			Where("account_id = ? AND user_id = ? AND id = ? AND status = ? AND version = ?", existing.AccountID, existing.UserID, existing.ID, StatusActive, existing.Version).
			Updates(map[string]any{
				"label":           nextLabel,
				"base_url":        nextBaseURL,
				"fingerprint":     fp,
				"ciphertext":      sealed.Ciphertext,
				"dek_wrapped":     sealed.DEKWrapped,
				"kms_key_version": sealed.KeyVersion,
				"rotated_at":      now,
				"version":         nextVer,
			})
		if upd.Error != nil {
			return fmt.Errorf("inferencetiers: rotate user byok key: %w", upd.Error)
		}
		rowsAffected = upd.RowsAffected
		return nil
	}); err != nil {
		return UserByokKey{}, err
	}
	if rowsAffected == 0 {
		return UserByokKey{}, ports.ErrConflict
	}
	existing.Label = nextLabel
	existing.BaseURL = nextBaseURL
	existing.Fingerprint = fp
	existing.Ciphertext = sealed.Ciphertext
	existing.DEKWrapped = sealed.DEKWrapped
	existing.KMSKeyVersion = sealed.KeyVersion
	existing.RotatedAt = &now
	existing.Version = nextVer
	return existing, nil
}

// RevokeUserByokKey revokes a caller's Personal BYOK key and scrubs sealed blobs.
func (s *Store) RevokeUserByokKey(ctx context.Context, accountID, userID, keyID string) (UserByokKey, error) {
	existing, err := s.GetUserByokKey(ctx, accountID, userID, keyID)
	if err != nil {
		return UserByokKey{}, err
	}
	if existing.Status == StatusRevoked {
		return existing, nil
	}
	now := s.clock.Now().UTC()
	nextVer := existing.Version + 1
	if err := s.withTenantTx(ctx, existing.AccountID, func(tx *gorm.DB) error {
		return tx.Model(&userByokKeyRow{}).
			Where("account_id = ? AND user_id = ? AND id = ?", existing.AccountID, existing.UserID, existing.ID).
			Updates(map[string]any{
				"status":      StatusRevoked,
				"ciphertext":  nil,
				"dek_wrapped": nil,
				"revoked_at":  now,
				"version":     nextVer,
			}).Error
	}); err != nil {
		return UserByokKey{}, fmt.Errorf("inferencetiers: revoke user byok key: %w", err)
	}
	existing.Status = StatusRevoked
	existing.Ciphertext = nil
	existing.DEKWrapped = nil
	existing.RevokedAt = &now
	existing.Version = nextVer
	return existing, nil
}

// UnsealUserByokKey decrypts an active Personal BYOK key for direct-to-provider bot runtime dispatch.
func (s *Store) UnsealUserByokKey(ctx context.Context, accountID, userID, keyID string) (string, error) {
	if err := s.CheckPersonalByokRuntimeAllowed(ctx, accountID, userID); err != nil {
		return "", err
	}
	if s.cipher == nil {
		return "", ErrCipherUnavailable
	}
	key, err := s.GetUserByokKey(ctx, accountID, userID, keyID)
	if err != nil {
		return "", err
	}
	if key.Status != StatusActive {
		return "", ErrKeyRevoked
	}
	if len(key.Ciphertext) == 0 || len(key.DEKWrapped) == 0 {
		return "", ErrKeyNotSealed
	}
	plain, err := s.cipher.Open(ctx, aadScopeUserByok+key.AccountID+":"+key.UserID, key.ID, key.KMSKeyVersion, key.Ciphertext, key.DEKWrapped)
	if err != nil {
		return "", fmt.Errorf("inferencetiers: open user byok key: %w", err)
	}
	apiKey := strings.TrimSpace(plain["api_key"])
	if apiKey == "" {
		return "", ErrKeyNotSealed
	}
	return apiKey, nil
}

// ---- User Personal BYOK Models ----

type userByokModelRow struct {
	ID             string    `gorm:"column:id;primaryKey"`
	AccountID      string    `gorm:"column:account_id"`
	UserID         string    `gorm:"column:user_id"`
	KeyID          string    `gorm:"column:key_id"`
	Provider       string    `gorm:"column:provider"`
	ModelID        string    `gorm:"column:model_id"`
	DisplayName    string    `gorm:"column:display_name"`
	ModelRef       string    `gorm:"column:model_ref"`
	Enabled        bool      `gorm:"column:enabled"`
	SupportsTools  bool      `gorm:"column:supports_tools"`
	SupportsVision bool      `gorm:"column:supports_vision"`
	ContextWindow  int32     `gorm:"column:context_window"`
	CreatedAt      time.Time `gorm:"column:created_at"`
	UpdatedAt      time.Time `gorm:"column:updated_at"`
}

func (userByokModelRow) TableName() string { return "user_byok_models" }

func (r userByokModelRow) toDomain() UserByokModel {
	return UserByokModel{
		ID:             strings.TrimSpace(r.ID),
		AccountID:      strings.TrimSpace(r.AccountID),
		UserID:         strings.TrimSpace(r.UserID),
		KeyID:          strings.TrimSpace(r.KeyID),
		Provider:       strings.TrimSpace(r.Provider),
		ModelID:        strings.TrimSpace(r.ModelID),
		DisplayName:    strings.TrimSpace(r.DisplayName),
		ModelRef:       strings.TrimSpace(r.ModelRef),
		Enabled:        r.Enabled,
		SupportsTools:  r.SupportsTools,
		SupportsVision: r.SupportsVision,
		ContextWindow:  r.ContextWindow,
		CreatedAt:      r.CreatedAt.UTC(),
		UpdatedAt:      r.UpdatedAt.UTC(),
	}
}

// ListUserByokModels lists personal models owned strictly by (accountID, userID).
func (s *Store) ListUserByokModels(ctx context.Context, accountID, userID string) ([]UserByokModel, error) {
	acctID := strings.TrimSpace(accountID)
	var rows []userByokModelRow
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return tx.Where("account_id = ? AND user_id = ?", acctID, strings.TrimSpace(userID)).
			Order("id ASC").
			Find(&rows).Error
	}); err != nil {
		return nil, fmt.Errorf("inferencetiers: list user byok models: %w", err)
	}
	out := make([]UserByokModel, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.toDomain())
	}
	return out, nil
}

// GetUserByokModel fetches a Personal BYOK model strictly owned by (accountID, userID).
func (s *Store) GetUserByokModel(ctx context.Context, accountID, userID, id string) (UserByokModel, error) {
	acctID := strings.TrimSpace(accountID)
	var row userByokModelRow
	var found bool
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		res := tx.Where("account_id = ? AND user_id = ? AND id = ?", acctID, strings.TrimSpace(userID), strings.TrimSpace(id)).
			Limit(1).
			Find(&row)
		if res.Error != nil {
			return fmt.Errorf("inferencetiers: get user byok model: %w", res.Error)
		}
		found = res.RowsAffected > 0 && strings.TrimSpace(row.ID) != ""
		return nil
	}); err != nil {
		return UserByokModel{}, err
	}
	if !found {
		return UserByokModel{}, ports.ErrNotFound
	}
	return row.toDomain(), nil
}

// GetUserByokModelByRef looks up an enabled Personal BYOK model by canonical model_ref.
func (s *Store) GetUserByokModelByRef(ctx context.Context, accountID, userID, modelRef string) (UserByokModel, error) {
	acctID := strings.TrimSpace(accountID)
	var row userByokModelRow
	var found bool
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		res := tx.Where("account_id = ? AND user_id = ? AND LOWER(model_ref) = ?", acctID, strings.TrimSpace(userID), strings.ToLower(strings.TrimSpace(modelRef))).
			Limit(1).
			Find(&row)
		if res.Error != nil {
			return fmt.Errorf("inferencetiers: get user byok model by ref: %w", res.Error)
		}
		found = res.RowsAffected > 0 && strings.TrimSpace(row.ID) != ""
		return nil
	}); err != nil {
		return UserByokModel{}, err
	}
	if !found {
		return UserByokModel{}, ports.ErrNotFound
	}
	return row.toDomain(), nil
}

// CreateUserByokModel registers a new Personal BYOK model bound to an active caller-owned key.
func (s *Store) CreateUserByokModel(ctx context.Context, m UserByokModel) (UserByokModel, error) {
	acctID := strings.TrimSpace(m.AccountID)
	uid := strings.TrimSpace(m.UserID)
	keyID := strings.TrimSpace(m.KeyID)
	modelID := strings.TrimSpace(m.ModelID)
	displayName := strings.TrimSpace(m.DisplayName)
	if acctID == "" || uid == "" || keyID == "" || modelID == "" || displayName == "" {
		return UserByokModel{}, fmt.Errorf("%w: key_id, model_id, and display_name are required", ErrInvalidInput)
	}
	if strings.ContainsAny(modelID, " \t\r\n") || strings.Contains(modelID, "..") || strings.HasPrefix(modelID, "/") || strings.HasSuffix(modelID, "/") {
		return UserByokModel{}, fmt.Errorf("%w: model_id contains invalid characters", ErrInvalidInput)
	}
	key, err := s.GetUserByokKey(ctx, acctID, uid, keyID)
	if err != nil {
		return UserByokModel{}, err
	}
	if key.Status != StatusActive {
		return UserByokModel{}, ErrKeyRevoked
	}
	ctxWindow := m.ContextWindow
	if ctxWindow == 0 {
		ctxWindow = 128000
	}
	if ctxWindow < 1024 || ctxWindow > 10_000_000 {
		return UserByokModel{}, fmt.Errorf("%w: context_window must be between 1024 and 10000000", ErrInvalidInput)
	}
	modelRef := CanonicalPersonalModelRef(key.Provider, modelID)
	if _, err := modelselect.ParseModelRef(modelRef); err != nil {
		return UserByokModel{}, fmt.Errorf("%w: invalid personal model reference: %v", ErrInvalidInput, err)
	}
	// Fail cleanly with ErrConflict on duplicate (account_id, user_id, model_ref).
	if _, err := s.GetUserByokModelByRef(ctx, acctID, uid, modelRef); err == nil {
		return UserByokModel{}, ports.ErrConflict
	} else if !errors.Is(err, ports.ErrNotFound) {
		return UserByokModel{}, err
	}

	now := s.clock.Now().UTC()
	row := userByokModelRow{
		ID:             newULID(now),
		AccountID:      acctID,
		UserID:         uid,
		KeyID:          key.ID,
		Provider:       key.Provider,
		ModelID:        modelID,
		DisplayName:    displayName,
		ModelRef:       modelRef,
		Enabled:        m.Enabled,
		SupportsTools:  m.SupportsTools,
		SupportsVision: m.SupportsVision,
		ContextWindow:  ctxWindow,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return tx.Create(&row).Error
	}); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return UserByokModel{}, ports.ErrConflict
		}
		return UserByokModel{}, fmt.Errorf("inferencetiers: create user byok model: %w", err)
	}
	return row.toDomain(), nil
}

// UpdateUserByokModel applies partial updates to a caller-owned Personal BYOK model.
func (s *Store) UpdateUserByokModel(ctx context.Context, accountID, userID, id string, patch UserByokModelPatch) (UserByokModel, error) {
	existing, err := s.GetUserByokModel(ctx, accountID, userID, id)
	if err != nil {
		return UserByokModel{}, err
	}
	updates := map[string]any{}
	if patch.DisplayName != nil {
		dn := strings.TrimSpace(*patch.DisplayName)
		if dn == "" {
			return UserByokModel{}, fmt.Errorf("%w: display_name cannot be empty", ErrInvalidInput)
		}
		existing.DisplayName = dn
		updates["display_name"] = dn
	}
	if patch.Enabled != nil {
		existing.Enabled = *patch.Enabled
		updates["enabled"] = *patch.Enabled
	}
	if patch.SupportsTools != nil {
		existing.SupportsTools = *patch.SupportsTools
		updates["supports_tools"] = *patch.SupportsTools
	}
	if patch.SupportsVision != nil {
		existing.SupportsVision = *patch.SupportsVision
		updates["supports_vision"] = *patch.SupportsVision
	}
	if patch.ContextWindow != nil {
		if *patch.ContextWindow < 1024 || *patch.ContextWindow > 10_000_000 {
			return UserByokModel{}, fmt.Errorf("%w: context_window must be between 1024 and 10000000", ErrInvalidInput)
		}
		existing.ContextWindow = *patch.ContextWindow
		updates["context_window"] = *patch.ContextWindow
	}
	if len(updates) == 0 {
		return existing, nil
	}
	now := s.clock.Now().UTC()
	updates["updated_at"] = now
	if err := s.withTenantTx(ctx, existing.AccountID, func(tx *gorm.DB) error {
		return tx.Model(&userByokModelRow{}).
			Where("account_id = ? AND user_id = ? AND id = ?", existing.AccountID, existing.UserID, existing.ID).
			Updates(updates).Error
	}); err != nil {
		return UserByokModel{}, fmt.Errorf("inferencetiers: update user byok model: %w", err)
	}
	existing.UpdatedAt = now
	return existing, nil
}

// DeleteUserByokModel removes a caller-owned Personal BYOK model.
func (s *Store) DeleteUserByokModel(ctx context.Context, accountID, userID, id string) error {
	acctID := strings.TrimSpace(accountID)
	var rowsAffected int64
	if err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		res := tx.Where("account_id = ? AND user_id = ? AND id = ?", acctID, strings.TrimSpace(userID), strings.TrimSpace(id)).
			Delete(&userByokModelRow{})
		if res.Error != nil {
			return fmt.Errorf("inferencetiers: delete user byok model: %w", res.Error)
		}
		rowsAffected = res.RowsAffected
		return nil
	}); err != nil {
		return err
	}
	if rowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// ---- Helpers ----

func sanitizeEnabledModels(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		low := strings.ToLower(trimmed)
		// Never allow personal_byok or user_byok entries inside a Team/Org allowlist.
		if IsPersonalByokModelRef(low) || strings.HasPrefix(low, "local:") {
			continue
		}
		if _, dup := seen[low]; dup {
			continue
		}
		seen[low] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

func validateOptionalBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return "", fmt.Errorf("%w: base_url must be a valid http(s) URL", ErrInvalidInput)
	}
	return trimmed, nil
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := t.UTC()
	return &cp
}

func newULID(now time.Time) string {
	return storebilling.NewULID(now)
}

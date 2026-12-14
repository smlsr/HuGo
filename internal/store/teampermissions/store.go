package teampermissions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	mcpNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,79}$`)
	intKeyRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,79}$`)
	skillKeyRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,79}$`)
	pluginNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/@-]{0,119}$`)
)

// Store persists CR-036 Team / Org Permissions governance tables across
// PostgreSQL 17 and SQLite.
type Store struct {
	db       *gorm.DB
	dialect  Dialect
	cipher   *vault.EnvelopeCipher
	clock    ports.Clock
	policyMu sync.Mutex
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

// WithCipher attaches the AES-256-GCM envelope cipher used to seal per-member
// Team MCP credentials at rest.
func WithCipher(c *vault.EnvelopeCipher) Option {
	return func(s *Store) {
		s.cipher = c
	}
}

// New constructs a Store over db with the given dialect.
func New(dialect Dialect, db *gorm.DB, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, errors.New("teampermissions: nil db")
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

// EnsureSchema applies an idempotent DDL mirror of 0033_team_permissions_governance.sql
// so SQLite tests and auto-booted dev instances share identical tables.
func (s *Store) EnsureSchema(ctx context.Context) error {
	var stmts []string
	if s.dialect == DialectPostgres {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS team_permissions_policies (
				account_id char(26) PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
				allow_personal_mcp boolean NOT NULL DEFAULT true,
				mcp_allowlist jsonb NOT NULL DEFAULT '[]'::jsonb,
				allow_personal_integrations boolean NOT NULL DEFAULT true,
				allow_personal_skills boolean NOT NULL DEFAULT true,
				allow_personal_plugins boolean NOT NULL DEFAULT true,
				allow_personal_byok boolean NOT NULL DEFAULT true,
				cloud_inference_enabled boolean NOT NULL DEFAULT true,
				allowed_models jsonb NOT NULL DEFAULT '[]'::jsonb,
				version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
				updated_by text NOT NULL DEFAULT '',
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`CREATE TABLE IF NOT EXISTS team_mcp_servers (
				id char(26) PRIMARY KEY,
				account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
				name text NOT NULL,
				display_name text NOT NULL,
				description text NOT NULL DEFAULT '',
				server_url text NOT NULL,
				transport text NOT NULL DEFAULT 'streamable_http' CHECK (transport IN ('streamable_http', 'sse', 'stdio')),
				auth_type text NOT NULL DEFAULT 'oauth' CHECK (auth_type IN ('oauth', 'bearer', 'header')),
				required_scopes jsonb NOT NULL DEFAULT '[]'::jsonb,
				per_member_auth boolean NOT NULL DEFAULT true CHECK (per_member_auth = true),
				enabled boolean NOT NULL DEFAULT true,
				created_by text NOT NULL DEFAULT '',
				version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, name)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_mcp_servers_account ON team_mcp_servers (account_id, enabled)`,
			`CREATE TABLE IF NOT EXISTS team_mcp_member_auth (
				id char(26) PRIMARY KEY,
				account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
				server_id char(26) NOT NULL REFERENCES team_mcp_servers(id) ON DELETE CASCADE,
				user_id char(26) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				status text NOT NULL DEFAULT 'disconnected' CHECK (status IN ('connected', 'disconnected', 'expired')),
				account_hint text NOT NULL DEFAULT '',
				granted_scopes jsonb NOT NULL DEFAULT '[]'::jsonb,
				fingerprint text NOT NULL DEFAULT '',
				ciphertext bytea,
				dek_wrapped bytea,
				kms_key_version text NOT NULL DEFAULT '',
				connected_at timestamptz,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, server_id, user_id)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_mcp_member_auth_user ON team_mcp_member_auth (account_id, user_id, status)`,
			`CREATE TABLE IF NOT EXISTS team_shared_integrations (
				id char(26) PRIMARY KEY,
				account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
				integration_key text NOT NULL,
				display_name text NOT NULL,
				category text NOT NULL DEFAULT 'general',
				description text NOT NULL DEFAULT '',
				auth_mode text NOT NULL DEFAULT 'per_member_oauth' CHECK (auth_mode IN ('per_member_oauth', 'org_app', 'webhook')),
				enabled boolean NOT NULL DEFAULT true,
				updated_by text NOT NULL DEFAULT '',
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, integration_key)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_shared_integrations_account ON team_shared_integrations (account_id, enabled)`,
			`CREATE TABLE IF NOT EXISTS team_shared_skills (
				id char(26) PRIMARY KEY,
				account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
				skill_key text NOT NULL,
				display_name text NOT NULL,
				description text NOT NULL DEFAULT '',
				enabled boolean NOT NULL DEFAULT true,
				updated_by text NOT NULL DEFAULT '',
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, skill_key)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_shared_skills_account ON team_shared_skills (account_id, enabled)`,
			`CREATE TABLE IF NOT EXISTS team_shared_plugins (
				id char(26) PRIMARY KEY,
				account_id char(26) NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
				plugin_name text NOT NULL,
				display_name text NOT NULL,
				description text NOT NULL DEFAULT '',
				pinned_version text NOT NULL DEFAULT '',
				enabled boolean NOT NULL DEFAULT true,
				updated_by text NOT NULL DEFAULT '',
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, plugin_name)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_shared_plugins_account ON team_shared_plugins (account_id, enabled)`,
		}
	} else {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS team_permissions_policies (
				account_id text PRIMARY KEY,
				allow_personal_mcp integer NOT NULL DEFAULT 1,
				mcp_allowlist text NOT NULL DEFAULT '[]',
				allow_personal_integrations integer NOT NULL DEFAULT 1,
				allow_personal_skills integer NOT NULL DEFAULT 1,
				allow_personal_plugins integer NOT NULL DEFAULT 1,
				allow_personal_byok integer NOT NULL DEFAULT 1,
				cloud_inference_enabled integer NOT NULL DEFAULT 1,
				allowed_models text NOT NULL DEFAULT '[]',
				version integer NOT NULL DEFAULT 1 CHECK (version >= 1),
				updated_by text NOT NULL DEFAULT '',
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`CREATE TABLE IF NOT EXISTS team_mcp_servers (
				id text PRIMARY KEY,
				account_id text NOT NULL,
				name text NOT NULL,
				display_name text NOT NULL,
				description text NOT NULL DEFAULT '',
				server_url text NOT NULL,
				transport text NOT NULL DEFAULT 'streamable_http' CHECK (transport IN ('streamable_http', 'sse', 'stdio')),
				auth_type text NOT NULL DEFAULT 'oauth' CHECK (auth_type IN ('oauth', 'bearer', 'header')),
				required_scopes text NOT NULL DEFAULT '[]',
				per_member_auth integer NOT NULL DEFAULT 1 CHECK (per_member_auth = 1),
				enabled integer NOT NULL DEFAULT 1,
				created_by text NOT NULL DEFAULT '',
				version integer NOT NULL DEFAULT 1 CHECK (version >= 1),
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, name)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_mcp_servers_account ON team_mcp_servers (account_id, enabled)`,
			`CREATE TABLE IF NOT EXISTS team_mcp_member_auth (
				id text PRIMARY KEY,
				account_id text NOT NULL,
				server_id text NOT NULL,
				user_id text NOT NULL,
				status text NOT NULL DEFAULT 'disconnected' CHECK (status IN ('connected', 'disconnected', 'expired')),
				account_hint text NOT NULL DEFAULT '',
				granted_scopes text NOT NULL DEFAULT '[]',
				fingerprint text NOT NULL DEFAULT '',
				ciphertext blob,
				dek_wrapped blob,
				kms_key_version text NOT NULL DEFAULT '',
				connected_at datetime,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, server_id, user_id)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_mcp_member_auth_user ON team_mcp_member_auth (account_id, user_id, status)`,
			`CREATE TABLE IF NOT EXISTS team_shared_integrations (
				id text PRIMARY KEY,
				account_id text NOT NULL,
				integration_key text NOT NULL,
				display_name text NOT NULL,
				category text NOT NULL DEFAULT 'general',
				description text NOT NULL DEFAULT '',
				auth_mode text NOT NULL DEFAULT 'per_member_oauth' CHECK (auth_mode IN ('per_member_oauth', 'org_app', 'webhook')),
				enabled integer NOT NULL DEFAULT 1,
				updated_by text NOT NULL DEFAULT '',
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, integration_key)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_shared_integrations_account ON team_shared_integrations (account_id, enabled)`,
			`CREATE TABLE IF NOT EXISTS team_shared_skills (
				id text PRIMARY KEY,
				account_id text NOT NULL,
				skill_key text NOT NULL,
				display_name text NOT NULL,
				description text NOT NULL DEFAULT '',
				enabled integer NOT NULL DEFAULT 1,
				updated_by text NOT NULL DEFAULT '',
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, skill_key)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_shared_skills_account ON team_shared_skills (account_id, enabled)`,
			`CREATE TABLE IF NOT EXISTS team_shared_plugins (
				id text PRIMARY KEY,
				account_id text NOT NULL,
				plugin_name text NOT NULL,
				display_name text NOT NULL,
				description text NOT NULL DEFAULT '',
				pinned_version text NOT NULL DEFAULT '',
				enabled integer NOT NULL DEFAULT 1,
				updated_by text NOT NULL DEFAULT '',
				created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
				UNIQUE (account_id, plugin_name)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_team_shared_plugins_account ON team_shared_plugins (account_id, enabled)`,
		}
	}
	for _, stmt := range stmts {
		if err := s.db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("teampermissions: ensure schema: %w", err)
		}
	}
	return nil
}

// withTenantTx scopes queries and mutations to accountID, setting PostgreSQL
// transaction-local `app.account_id` for row-level security enforcement.
func (s *Store) withTenantTx(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return ports.ErrNotFound
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres {
			if err := tx.Exec(`SELECT set_config('app.account_id', ?, true)`, acctID).Error; err != nil {
				return fmt.Errorf("teampermissions: set app.account_id: %w", err)
			}
		}
		return fn(tx)
	})
}

// LookupAccount resolves account display name, slug, and kind (`org` vs `personal`).
func (s *Store) LookupAccount(ctx context.Context, accountID string) (AccountInfo, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return AccountInfo{}, ports.ErrNotFound
	}
	var row struct {
		ID   string
		Slug string
		Name string
		Kind string
	}
	err := s.db.WithContext(ctx).
		Raw(`SELECT id, slug, name, COALESCE(NULLIF(kind, ''), 'personal') AS kind FROM accounts WHERE id = ? LIMIT 1`, acctID).
		Scan(&row).Error
	if err != nil {
		var basic struct {
			ID   string
			Slug string
			Name string
		}
		if err2 := s.db.WithContext(ctx).
			Raw(`SELECT id, slug, name FROM accounts WHERE id = ? LIMIT 1`, acctID).
			Scan(&basic).Error; err2 != nil {
			return AccountInfo{}, fmt.Errorf("teampermissions: lookup account: %w", err2)
		}
		if strings.TrimSpace(basic.ID) == "" {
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
		ID:   strings.TrimSpace(row.ID),
		Slug: strings.TrimSpace(row.Slug),
		Name: strings.TrimSpace(row.Name),
		Kind: kind,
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
			return UserInfo{}, fmt.Errorf("teampermissions: lookup user: %w", err2)
		}
		if strings.TrimSpace(basic.ID) == "" {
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

// RequireOrgAccount verifies accountID exists and has kind == "org".
func (s *Store) RequireOrgAccount(ctx context.Context, accountID string) (AccountInfo, error) {
	acct, err := s.LookupAccount(ctx, accountID)
	if err != nil {
		return AccountInfo{}, err
	}
	if acct.Kind != AccountKindOrg {
		return AccountInfo{}, ErrOrgRequired
	}
	return acct, nil
}

// --- Policy row ---

type policyRow struct {
	AccountID                 string    `gorm:"column:account_id;primaryKey"`
	AllowPersonalMCP          bool      `gorm:"column:allow_personal_mcp"`
	MCPAllowlist              string    `gorm:"column:mcp_allowlist"`
	AllowPersonalIntegrations bool      `gorm:"column:allow_personal_integrations"`
	AllowPersonalSkills       bool      `gorm:"column:allow_personal_skills"`
	AllowPersonalPlugins      bool      `gorm:"column:allow_personal_plugins"`
	AllowPersonalBYOK         bool      `gorm:"column:allow_personal_byok"`
	CloudInferenceEnabled     bool      `gorm:"column:cloud_inference_enabled"`
	AllowedModels             string    `gorm:"column:allowed_models"`
	Version                   int64     `gorm:"column:version"`
	UpdatedBy                 string    `gorm:"column:updated_by"`
	CreatedAt                 time.Time `gorm:"column:created_at"`
	UpdatedAt                 time.Time `gorm:"column:updated_at"`
}

func (policyRow) TableName() string { return "team_permissions_policies" }

func (r policyRow) toDomain() Policy {
	return Policy{
		AccountID:                 strings.TrimSpace(r.AccountID),
		AllowPersonalMCP:          r.AllowPersonalMCP,
		MCPAllowlist:              decodeStringSlice(r.MCPAllowlist),
		AllowPersonalIntegrations: r.AllowPersonalIntegrations,
		AllowPersonalSkills:       r.AllowPersonalSkills,
		AllowPersonalPlugins:      r.AllowPersonalPlugins,
		AllowPersonalBYOK:         r.AllowPersonalBYOK,
		CloudInferenceEnabled:     r.CloudInferenceEnabled,
		AllowedModels:             decodeStringSlice(r.AllowedModels),
		Version:                   r.Version,
		UpdatedBy:                 strings.TrimSpace(r.UpdatedBy),
		CreatedAt:                 r.CreatedAt.UTC(),
		UpdatedAt:                 r.UpdatedAt.UTC(),
	}
}

func defaultPolicy(accountID string, now time.Time) Policy {
	return Policy{
		AccountID:                 strings.TrimSpace(accountID),
		AllowPersonalMCP:          true,
		MCPAllowlist:              []string{},
		AllowPersonalIntegrations: true,
		AllowPersonalSkills:       true,
		AllowPersonalPlugins:      true,
		AllowPersonalBYOK:         true,
		CloudInferenceEnabled:     true,
		AllowedModels:             []string{},
		Version:                   1,
		UpdatedBy:                 "",
		CreatedAt:                 now,
		UpdatedAt:                 now,
	}
}

// GetPolicy returns the Team Permissions policy for accountID, or permissive
// defaults if no row has been written yet. The second return value reports
// whether an explicit row exists in team_permissions_policies.
func (s *Store) GetPolicy(ctx context.Context, accountID string) (Policy, bool, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return Policy{}, false, ports.ErrNotFound
	}
	var row policyRow
	found := false
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		err := tx.Where("account_id = ?", acctID).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil {
		return Policy{}, false, fmt.Errorf("teampermissions: get policy: %w", err)
	}
	if !found {
		return defaultPolicy(acctID, s.clock.Now().UTC()), false, nil
	}
	return row.toDomain(), true, nil
}

// EffectivePolicy resolves the enforced Team Permissions policy for accountID.
// For standalone `personal` accounts (or org accounts without an explicit row),
// Enforced is false and every personal capability defaults to allowed so existing
// personal workflows and minimal tests stay intact.
func (s *Store) EffectivePolicy(ctx context.Context, accountID string) (EffectivePolicy, error) {
	acct, err := s.LookupAccount(ctx, accountID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return EffectivePolicy{
				Enforced:                  false,
				AccountKind:               AccountKindPersonal,
				AllowPersonalMCP:          true,
				MCPAllowlist:              []string{},
				AllowPersonalIntegrations: true,
				AllowPersonalSkills:       true,
				AllowPersonalPlugins:      true,
				AllowPersonalBYOK:         true,
				CloudInferenceEnabled:     true,
				AllowedModels:             []string{},
			}, nil
		}
		return EffectivePolicy{}, err
	}
	if acct.Kind != AccountKindOrg {
		return EffectivePolicy{
			Enforced:                  false,
			AccountKind:               AccountKindPersonal,
			AllowPersonalMCP:          true,
			MCPAllowlist:              []string{},
			AllowPersonalIntegrations: true,
			AllowPersonalSkills:       true,
			AllowPersonalPlugins:      true,
			AllowPersonalBYOK:         true,
			CloudInferenceEnabled:     true,
			AllowedModels:             []string{},
		}, nil
	}
	pol, exists, err := s.GetPolicy(ctx, acct.ID)
	if err != nil {
		return EffectivePolicy{}, err
	}
	return EffectivePolicy{
		Enforced:                  exists,
		AccountKind:               AccountKindOrg,
		AllowPersonalMCP:          pol.AllowPersonalMCP,
		MCPAllowlist:              pol.MCPAllowlist,
		AllowPersonalIntegrations: pol.AllowPersonalIntegrations,
		AllowPersonalSkills:       pol.AllowPersonalSkills,
		AllowPersonalPlugins:      pol.AllowPersonalPlugins,
		AllowPersonalBYOK:         pol.AllowPersonalBYOK,
		CloudInferenceEnabled:     pol.CloudInferenceEnabled,
		AllowedModels:             pol.AllowedModels,
	}, nil
}

// UpsertPolicy atomically creates or updates the Team Permissions policy for an org account.
func (s *Store) UpsertPolicy(ctx context.Context, accountID string, upd PolicyUpdate) (Policy, error) {
	acct, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return Policy{}, err
	}
	var normAllowlist []string
	if upd.MCPAllowlist != nil {
		normAllowlist, err = NormalizeAllowlist(*upd.MCPAllowlist)
		if err != nil {
			return Policy{}, err
		}
	}

	// Serialize concurrent in-process SQLite updates cleanly; Postgres additionally takes
	// an atomic row-level FOR UPDATE lock + ON CONFLICT upsert inside the same transaction.
	if s.dialect != DialectPostgres {
		s.policyMu.Lock()
		defer s.policyMu.Unlock()
	}

	var result Policy
	err = s.withTenantTx(ctx, acct.ID, func(tx *gorm.DB) error {
		now := s.clock.Now().UTC()
		seedRow := policyRow{
			AccountID:                 acct.ID,
			AllowPersonalMCP:          true,
			MCPAllowlist:              "[]",
			AllowPersonalIntegrations: true,
			AllowPersonalSkills:       true,
			AllowPersonalPlugins:      true,
			AllowPersonalBYOK:         true,
			CloudInferenceEnabled:     true,
			AllowedModels:             "[]",
			Version:                   1,
			UpdatedBy:                 "",
			CreatedAt:                 now,
			UpdatedAt:                 now,
		}
		// Ensure the row exists atomically without primary-key race on initial insert.
		insertRes := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "account_id"}},
			DoNothing: true,
		}).Create(&seedRow)
		if insertRes.Error != nil {
			return insertRes.Error
		}

		q := tx.Where("account_id = ?", acct.ID)
		if s.dialect == DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var existing policyRow
		if err := q.First(&existing).Error; err != nil {
			return err
		}

		next := existing.toDomain()
		if upd.AllowPersonalMCP != nil {
			next.AllowPersonalMCP = *upd.AllowPersonalMCP
		}
		if upd.MCPAllowlist != nil {
			next.MCPAllowlist = normAllowlist
		}
		if upd.AllowPersonalIntegrations != nil {
			next.AllowPersonalIntegrations = *upd.AllowPersonalIntegrations
		}
		if upd.AllowPersonalSkills != nil {
			next.AllowPersonalSkills = *upd.AllowPersonalSkills
		}
		if upd.AllowPersonalPlugins != nil {
			next.AllowPersonalPlugins = *upd.AllowPersonalPlugins
		}
		if upd.AllowPersonalBYOK != nil {
			next.AllowPersonalBYOK = *upd.AllowPersonalBYOK
		}
		if upd.CloudInferenceEnabled != nil {
			next.CloudInferenceEnabled = *upd.CloudInferenceEnabled
		}
		if upd.AllowedModels != nil {
			next.AllowedModels = normalizeStringSlice(*upd.AllowedModels)
		}
		if strings.TrimSpace(upd.UpdatedBy) != "" {
			next.UpdatedBy = strings.TrimSpace(upd.UpdatedBy)
		}
		next.UpdatedAt = now
		if insertRes.RowsAffected == 1 {
			next.Version = 1
		} else {
			next.Version = existing.Version + 1
		}

		if err := tx.Model(&policyRow{}).
			Where("account_id = ?", acct.ID).
			Updates(map[string]any{
				"allow_personal_mcp":          next.AllowPersonalMCP,
				"mcp_allowlist":               encodeStringSlice(next.MCPAllowlist),
				"allow_personal_integrations": next.AllowPersonalIntegrations,
				"allow_personal_skills":       next.AllowPersonalSkills,
				"allow_personal_plugins":      next.AllowPersonalPlugins,
				"allow_personal_byok":         next.AllowPersonalBYOK,
				"cloud_inference_enabled":     next.CloudInferenceEnabled,
				"allowed_models":              encodeStringSlice(next.AllowedModels),
				"version":                     next.Version,
				"updated_by":                  next.UpdatedBy,
				"updated_at":                  next.UpdatedAt,
			}).Error; err != nil {
			return err
		}
		result = next
		return nil
	})
	if err != nil {
		return Policy{}, fmt.Errorf("teampermissions: upsert policy: %w", err)
	}
	return result, nil
}

// SyncInferencePolicy updates cloud_inference_enabled, allow_personal_byok, and
// allowed_models on team_permissions_policies when PUT /api/v1/team/inference runs,
// keeping CR-031, CR-034, and CR-036 cleanly synchronized.
func (s *Store) SyncInferencePolicy(ctx context.Context, accountID string, cloudInferenceEnabled bool, allowPersonalByok *bool, allowedModels []string, updatedBy string) error {
	_, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return nil
	}
	modelsCopy := normalizeStringSlice(allowedModels)
	_, err = s.UpsertPolicy(ctx, accountID, PolicyUpdate{
		CloudInferenceEnabled: &cloudInferenceEnabled,
		AllowPersonalBYOK:     allowPersonalByok,
		AllowedModels:         &modelsCopy,
		UpdatedBy:             updatedBy,
	})
	return err
}

// --- Team-Enabled MCP Servers ---

type teamMCPServerRow struct {
	ID             string    `gorm:"column:id;primaryKey"`
	AccountID      string    `gorm:"column:account_id"`
	Name           string    `gorm:"column:name"`
	DisplayName    string    `gorm:"column:display_name"`
	Description    string    `gorm:"column:description"`
	ServerURL      string    `gorm:"column:server_url"`
	Transport      string    `gorm:"column:transport"`
	AuthType       string    `gorm:"column:auth_type"`
	RequiredScopes string    `gorm:"column:required_scopes"`
	PerMemberAuth  bool      `gorm:"column:per_member_auth"`
	Enabled        bool      `gorm:"column:enabled"`
	CreatedBy      string    `gorm:"column:created_by"`
	Version        int64     `gorm:"column:version"`
	CreatedAt      time.Time `gorm:"column:created_at"`
	UpdatedAt      time.Time `gorm:"column:updated_at"`
}

func (teamMCPServerRow) TableName() string { return "team_mcp_servers" }

func (r teamMCPServerRow) toDomain(connectedCount int) TeamMCPServer {
	return TeamMCPServer{
		ID:                   strings.TrimSpace(r.ID),
		AccountID:            strings.TrimSpace(r.AccountID),
		Name:                 strings.TrimSpace(r.Name),
		DisplayName:          strings.TrimSpace(r.DisplayName),
		Description:          strings.TrimSpace(r.Description),
		ServerURL:            strings.TrimSpace(r.ServerURL),
		Transport:            strings.TrimSpace(r.Transport),
		AuthType:             strings.TrimSpace(r.AuthType),
		RequiredScopes:       decodeStringSlice(r.RequiredScopes),
		PerMemberAuth:        true, // Always enforced true by CR-036 invariant + DB CHECK.
		Enabled:              r.Enabled,
		ConnectedMemberCount: connectedCount,
		CreatedBy:            strings.TrimSpace(r.CreatedBy),
		Version:              r.Version,
		CreatedAt:            r.CreatedAt.UTC(),
		UpdatedAt:            r.UpdatedAt.UTC(),
	}
}

// ListTeamMCPServers returns all Team-Enabled MCP Servers for accountID with
// aggregate connected member counts (never exposing individual member tokens).
func (s *Store) ListTeamMCPServers(ctx context.Context, accountID string) ([]TeamMCPServer, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return []TeamMCPServer{}, nil
	}
	var rows []teamMCPServerRow
	counts := map[string]int{}
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		if err := tx.Where("account_id = ?", acctID).Order("name ASC").Find(&rows).Error; err != nil {
			return err
		}
		var agg []struct {
			ServerID string `gorm:"column:server_id"`
			Total    int    `gorm:"column:total"`
		}
		if err := tx.Raw(
			`SELECT server_id, COUNT(*) AS total FROM team_mcp_member_auth WHERE account_id = ? AND status = ? GROUP BY server_id`,
			acctID, MemberAuthConnected,
		).Scan(&agg).Error; err != nil {
			return err
		}
		for _, a := range agg {
			counts[strings.TrimSpace(a.ServerID)] = a.Total
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("teampermissions: list team mcp servers: %w", err)
	}
	out := make([]TeamMCPServer, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.toDomain(counts[strings.TrimSpace(r.ID)]))
	}
	return out, nil
}

// CreateTeamMCPServer adds a Team-Enabled MCP Server with per_member_auth=true enforced.
func (s *Store) CreateTeamMCPServer(ctx context.Context, accountID string, in CreateTeamMCPServerInput) (TeamMCPServer, error) {
	acct, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return TeamMCPServer{}, err
	}
	name := strings.ToLower(strings.TrimSpace(in.Name))
	if !mcpNameRe.MatchString(name) {
		return TeamMCPServer{}, fmt.Errorf("%w: name must match %s", ErrInvalidInput, mcpNameRe.String())
	}
	display := strings.TrimSpace(in.DisplayName)
	if display == "" || len(display) > 120 {
		return TeamMCPServer{}, fmt.Errorf("%w: display_name is required (max 120 chars)", ErrInvalidInput)
	}
	serverURL, err := validateMCPServerURL(in.ServerURL)
	if err != nil {
		return TeamMCPServer{}, err
	}
	transport := strings.ToLower(strings.TrimSpace(in.Transport))
	if transport == "" {
		transport = TransportStreamableHTTP
	}
	if !ValidTransport(transport) {
		return TeamMCPServer{}, fmt.Errorf("%w: unsupported transport %q", ErrInvalidInput, in.Transport)
	}
	authType := strings.ToLower(strings.TrimSpace(in.AuthType))
	if authType == "" {
		authType = AuthTypeOAuth
	}
	if !ValidAuthType(authType) {
		return TeamMCPServer{}, fmt.Errorf("%w: unsupported auth_type %q", ErrInvalidInput, in.AuthType)
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := s.clock.Now().UTC()
	row := teamMCPServerRow{
		ID:             storebilling.NewULID(now),
		AccountID:      acct.ID,
		Name:           name,
		DisplayName:    display,
		Description:    strings.TrimSpace(in.Description),
		ServerURL:      serverURL,
		Transport:      transport,
		AuthType:       authType,
		RequiredScopes: encodeStringSlice(normalizeStringSlice(in.RequiredScopes)),
		PerMemberAuth:  true,
		Enabled:        enabled,
		CreatedBy:      strings.TrimSpace(in.CreatedBy),
		Version:        1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	err = s.withTenantTx(ctx, acct.ID, func(tx *gorm.DB) error {
		var existing int64
		if err := tx.Model(&teamMCPServerRow{}).Where("account_id = ? AND name = ?", acct.ID, name).Count(&existing).Error; err != nil {
			return err
		}
		if existing > 0 {
			return ErrConflict
		}
		return tx.Create(&row).Error
	})
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return TeamMCPServer{}, ErrConflict
		}
		return TeamMCPServer{}, fmt.Errorf("teampermissions: create team mcp server: %w", err)
	}
	return row.toDomain(0), nil
}

// UpdateTeamMCPServer updates an existing Team-Enabled MCP Server within accountID.
func (s *Store) UpdateTeamMCPServer(ctx context.Context, accountID, serverID string, in UpdateTeamMCPServerInput) (TeamMCPServer, error) {
	acct, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return TeamMCPServer{}, err
	}
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		return TeamMCPServer{}, ports.ErrNotFound
	}
	var updated teamMCPServerRow
	var connectedCount int
	err = s.withTenantTx(ctx, acct.ID, func(tx *gorm.DB) error {
		var row teamMCPServerRow
		if err := tx.Where("account_id = ? AND id = ?", acct.ID, sid).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if in.DisplayName != nil {
			d := strings.TrimSpace(*in.DisplayName)
			if d == "" || len(d) > 120 {
				return fmt.Errorf("%w: display_name is required (max 120 chars)", ErrInvalidInput)
			}
			row.DisplayName = d
		}
		if in.Description != nil {
			row.Description = strings.TrimSpace(*in.Description)
		}
		if in.ServerURL != nil {
			u, err := validateMCPServerURL(*in.ServerURL)
			if err != nil {
				return err
			}
			row.ServerURL = u
		}
		if in.Transport != nil {
			t := strings.ToLower(strings.TrimSpace(*in.Transport))
			if !ValidTransport(t) {
				return fmt.Errorf("%w: unsupported transport %q", ErrInvalidInput, *in.Transport)
			}
			row.Transport = t
		}
		if in.AuthType != nil {
			a := strings.ToLower(strings.TrimSpace(*in.AuthType))
			if !ValidAuthType(a) {
				return fmt.Errorf("%w: unsupported auth_type %q", ErrInvalidInput, *in.AuthType)
			}
			row.AuthType = a
		}
		if in.RequiredScopes != nil {
			row.RequiredScopes = encodeStringSlice(normalizeStringSlice(*in.RequiredScopes))
		}
		if in.Enabled != nil {
			row.Enabled = *in.Enabled
		}
		row.PerMemberAuth = true
		row.Version++
		row.UpdatedAt = s.clock.Now().UTC()
		if err := tx.Model(&teamMCPServerRow{}).
			Where("account_id = ? AND id = ?", acct.ID, sid).
			Updates(map[string]any{
				"display_name":    row.DisplayName,
				"description":     row.Description,
				"server_url":      row.ServerURL,
				"transport":       row.Transport,
				"auth_type":       row.AuthType,
				"required_scopes": row.RequiredScopes,
				"per_member_auth": true,
				"enabled":         row.Enabled,
				"version":         row.Version,
				"updated_at":      row.UpdatedAt,
			}).Error; err != nil {
			return err
		}
		var cnt int64
		_ = tx.Model(&memberMCPAuthRow{}).
			Where("account_id = ? AND server_id = ? AND status = ?", acct.ID, sid, MemberAuthConnected).
			Count(&cnt).Error
		connectedCount = int(cnt)
		updated = row
		return nil
	})
	if err != nil {
		return TeamMCPServer{}, err
	}
	return updated.toDomain(connectedCount), nil
}

// DeleteTeamMCPServer deletes a Team-Enabled MCP Server and scrubs all associated per-member auth rows.
func (s *Store) DeleteTeamMCPServer(ctx context.Context, accountID, serverID string) error {
	acct, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return err
	}
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		return ports.ErrNotFound
	}
	return s.withTenantTx(ctx, acct.ID, func(tx *gorm.DB) error {
		if err := tx.Where("account_id = ? AND server_id = ?", acct.ID, sid).Delete(&memberMCPAuthRow{}).Error; err != nil {
			return err
		}
		res := tx.Where("account_id = ? AND id = ?", acct.ID, sid).Delete(&teamMCPServerRow{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
}

// --- Per-Member Team MCP Auth ---

type memberMCPAuthRow struct {
	ID            string     `gorm:"column:id;primaryKey"`
	AccountID     string     `gorm:"column:account_id"`
	ServerID      string     `gorm:"column:server_id"`
	UserID        string     `gorm:"column:user_id"`
	Status        string     `gorm:"column:status"`
	AccountHint   string     `gorm:"column:account_hint"`
	GrantedScopes string     `gorm:"column:granted_scopes"`
	Fingerprint   string     `gorm:"column:fingerprint"`
	Ciphertext    []byte     `gorm:"column:ciphertext"`
	DEKWrapped    []byte     `gorm:"column:dek_wrapped"`
	KMSKeyVersion string     `gorm:"column:kms_key_version"`
	ConnectedAt   *time.Time `gorm:"column:connected_at"`
	UpdatedAt     time.Time  `gorm:"column:updated_at"`
}

func (memberMCPAuthRow) TableName() string { return "team_mcp_member_auth" }

func (r memberMCPAuthRow) toDomain() MemberMCPAuth {
	return MemberMCPAuth{
		ID:            strings.TrimSpace(r.ID),
		AccountID:     strings.TrimSpace(r.AccountID),
		ServerID:      strings.TrimSpace(r.ServerID),
		UserID:        strings.TrimSpace(r.UserID),
		Status:        strings.TrimSpace(r.Status),
		AccountHint:   strings.TrimSpace(r.AccountHint),
		GrantedScopes: decodeStringSlice(r.GrantedScopes),
		Fingerprint:   strings.TrimSpace(r.Fingerprint),
		ConnectedAt:   cloneTimePtr(r.ConnectedAt),
		UpdatedAt:     r.UpdatedAt.UTC(),
	}
}

func memberAuthAADScope(accountID, userID string) string {
	return aadScopeTeamMCPMember + strings.TrimSpace(accountID) + ":" + strings.TrimSpace(userID)
}

// ListMemberTeamMCPServers lists enabled Team-Enabled MCP Servers in accountID
// annotated strictly with ONLY userID's own per-member auth status.
func (s *Store) ListMemberTeamMCPServers(ctx context.Context, accountID, userID string) ([]MemberTeamMCPServer, error) {
	acctID := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	if acctID == "" {
		return []MemberTeamMCPServer{}, nil
	}
	var servers []teamMCPServerRow
	authByServer := map[string]memberMCPAuthRow{}
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		if err := tx.Where("account_id = ? AND enabled = ?", acctID, true).Order("name ASC").Find(&servers).Error; err != nil {
			return err
		}
		if uid != "" {
			var authRows []memberMCPAuthRow
			if err := tx.Where("account_id = ? AND user_id = ?", acctID, uid).Find(&authRows).Error; err != nil {
				return err
			}
			for _, ar := range authRows {
				authByServer[strings.TrimSpace(ar.ServerID)] = ar
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("teampermissions: list member team mcp servers: %w", err)
	}
	out := make([]MemberTeamMCPServer, 0, len(servers))
	for _, srv := range servers {
		item := MemberTeamMCPServer{
			TeamMCPServer:    srv.toDomain(0),
			MemberAuthStatus: MemberAuthDisconnected,
			MemberScopes:     []string{},
		}
		if ar, ok := authByServer[strings.TrimSpace(srv.ID)]; ok {
			dom := ar.toDomain()
			item.MemberAuthStatus = dom.Status
			item.MemberAccountHint = dom.AccountHint
			item.MemberScopes = dom.GrantedScopes
			item.MemberFingerprint = dom.Fingerprint
			item.MemberConnectedAt = dom.ConnectedAt
		}
		out = append(out, item)
	}
	return out, nil
}

// ConnectMemberMCPAuth vault-seals the caller's own credential for an enabled
// Team-Enabled MCP Server under per-member AAD. Never shares tokens across users.
func (s *Store) ConnectMemberMCPAuth(ctx context.Context, accountID, userID, serverID, credential, accountHint string, scopes []string) (MemberTeamMCPServer, error) {
	if s.cipher == nil {
		return MemberTeamMCPServer{}, ErrCipherUnavailable
	}
	acctID := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	sid := strings.TrimSpace(serverID)
	cred := strings.TrimSpace(credential)
	if acctID == "" || uid == "" || sid == "" {
		return MemberTeamMCPServer{}, ports.ErrNotFound
	}
	if len(cred) < 6 || len(cred) > 4096 {
		return MemberTeamMCPServer{}, fmt.Errorf("%w: credential must be between 6 and 4096 characters", ErrInvalidInput)
	}
	hint := strings.TrimSpace(accountHint)
	if len(hint) > 160 {
		return MemberTeamMCPServer{}, fmt.Errorf("%w: account_hint exceeds 160 characters", ErrInvalidInput)
	}
	normScopes := normalizeStringSlice(scopes)

	var srv teamMCPServerRow
	var authOut memberMCPAuthRow
	now := s.clock.Now().UTC()

	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		if err := tx.Where("account_id = ? AND id = ?", acctID, sid).First(&srv).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if !srv.Enabled {
			return ErrServerDisabled
		}
		sealed, err := s.cipher.Seal(ctx, memberAuthAADScope(acctID, uid), sid, map[string]string{
			"credential": cred,
			"auth_type":  srv.AuthType,
			"server_id":  sid,
		})
		if err != nil {
			return fmt.Errorf("teampermissions: seal member mcp auth: %w", err)
		}
		fp := FingerprintCredential(cred)
		var existing memberMCPAuthRow
		err = tx.Where("account_id = ? AND server_id = ? AND user_id = ?", acctID, sid, uid).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			row := memberMCPAuthRow{
				ID:            storebilling.NewULID(now),
				AccountID:     acctID,
				ServerID:      sid,
				UserID:        uid,
				Status:        MemberAuthConnected,
				AccountHint:   hint,
				GrantedScopes: encodeStringSlice(normScopes),
				Fingerprint:   fp,
				Ciphertext:    sealed.Ciphertext,
				DEKWrapped:    sealed.DEKWrapped,
				KMSKeyVersion: sealed.KeyVersion,
				ConnectedAt:   &now,
				UpdatedAt:     now,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			authOut = row
			return nil
		}
		if err != nil {
			return err
		}
		existing.Status = MemberAuthConnected
		existing.AccountHint = hint
		existing.GrantedScopes = encodeStringSlice(normScopes)
		existing.Fingerprint = fp
		existing.Ciphertext = sealed.Ciphertext
		existing.DEKWrapped = sealed.DEKWrapped
		existing.KMSKeyVersion = sealed.KeyVersion
		existing.ConnectedAt = &now
		existing.UpdatedAt = now
		if err := tx.Model(&memberMCPAuthRow{}).
			Where("account_id = ? AND id = ?", acctID, existing.ID).
			Updates(map[string]any{
				"status":          existing.Status,
				"account_hint":    existing.AccountHint,
				"granted_scopes":  existing.GrantedScopes,
				"fingerprint":     existing.Fingerprint,
				"ciphertext":      existing.Ciphertext,
				"dek_wrapped":     existing.DEKWrapped,
				"kms_key_version": existing.KMSKeyVersion,
				"connected_at":    existing.ConnectedAt,
				"updated_at":      existing.UpdatedAt,
			}).Error; err != nil {
			return err
		}
		authOut = existing
		return nil
	})
	if err != nil {
		return MemberTeamMCPServer{}, err
	}
	dom := authOut.toDomain()
	return MemberTeamMCPServer{
		TeamMCPServer:     srv.toDomain(0),
		MemberAuthStatus:  dom.Status,
		MemberAccountHint: dom.AccountHint,
		MemberScopes:      dom.GrantedScopes,
		MemberFingerprint: dom.Fingerprint,
		MemberConnectedAt: dom.ConnectedAt,
	}, nil
}

// DisconnectMemberMCPAuth revokes the caller's own credential and scrubs ciphertext at rest.
func (s *Store) DisconnectMemberMCPAuth(ctx context.Context, accountID, userID, serverID string) (MemberTeamMCPServer, error) {
	acctID := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	sid := strings.TrimSpace(serverID)
	if acctID == "" || uid == "" || sid == "" {
		return MemberTeamMCPServer{}, ports.ErrNotFound
	}
	var srv teamMCPServerRow
	now := s.clock.Now().UTC()
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		if err := tx.Where("account_id = ? AND id = ?", acctID, sid).First(&srv).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		return tx.Model(&memberMCPAuthRow{}).
			Where("account_id = ? AND server_id = ? AND user_id = ?", acctID, sid, uid).
			Updates(map[string]any{
				"status":          MemberAuthDisconnected,
				"account_hint":    "",
				"granted_scopes":  "[]",
				"fingerprint":     "",
				"ciphertext":      nil,
				"dek_wrapped":     nil,
				"kms_key_version": "",
				"connected_at":    nil,
				"updated_at":      now,
			}).Error
	})
	if err != nil {
		return MemberTeamMCPServer{}, err
	}
	return MemberTeamMCPServer{
		TeamMCPServer:    srv.toDomain(0),
		MemberAuthStatus: MemberAuthDisconnected,
		MemberScopes:     []string{},
	}, nil
}

// UnsealMemberMCPCredential unseals ONLY userID's own credential for serverID
// using per-member AAD. Used exclusively by runtime dispatch (never exposed via HTTP).
func (s *Store) UnsealMemberMCPCredential(ctx context.Context, accountID, userID, serverID string) (string, error) {
	if s.cipher == nil {
		return "", ErrCipherUnavailable
	}
	acctID := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	sid := strings.TrimSpace(serverID)
	var row memberMCPAuthRow
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		var srv teamMCPServerRow
		if err := tx.Where("id = ? AND account_id = ? AND enabled = ?", sid, acctID, true).First(&srv).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		err := tx.Where("account_id = ? AND server_id = ? AND user_id = ? AND status = ?", acctID, sid, uid, MemberAuthConnected).
			First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		return err
	})
	if err != nil {
		return "", err
	}
	if len(row.Ciphertext) == 0 || len(row.DEKWrapped) == 0 {
		return "", ErrCredentialNotSealed
	}
	fields, err := s.cipher.Open(ctx, memberAuthAADScope(acctID, uid), sid, row.KMSKeyVersion, row.Ciphertext, row.DEKWrapped)
	if err != nil {
		return "", fmt.Errorf("teampermissions: unseal member mcp auth: %w", err)
	}
	cred := strings.TrimSpace(fields["credential"])
	if cred == "" {
		return "", ErrCredentialNotSealed
	}
	return cred, nil
}

// --- Team-Shared Integrations ---

type teamIntegrationRow struct {
	ID             string    `gorm:"column:id;primaryKey"`
	AccountID      string    `gorm:"column:account_id"`
	IntegrationKey string    `gorm:"column:integration_key"`
	DisplayName    string    `gorm:"column:display_name"`
	Category       string    `gorm:"column:category"`
	Description    string    `gorm:"column:description"`
	AuthMode       string    `gorm:"column:auth_mode"`
	Enabled        bool      `gorm:"column:enabled"`
	UpdatedBy      string    `gorm:"column:updated_by"`
	CreatedAt      time.Time `gorm:"column:created_at"`
	UpdatedAt      time.Time `gorm:"column:updated_at"`
}

func (teamIntegrationRow) TableName() string { return "team_shared_integrations" }

func (r teamIntegrationRow) toDomain() TeamSharedIntegration {
	return TeamSharedIntegration{
		ID:             strings.TrimSpace(r.ID),
		AccountID:      strings.TrimSpace(r.AccountID),
		IntegrationKey: strings.TrimSpace(r.IntegrationKey),
		DisplayName:    strings.TrimSpace(r.DisplayName),
		Category:       strings.TrimSpace(r.Category),
		Description:    strings.TrimSpace(r.Description),
		AuthMode:       strings.TrimSpace(r.AuthMode),
		Enabled:        r.Enabled,
		UpdatedBy:      strings.TrimSpace(r.UpdatedBy),
		CreatedAt:      r.CreatedAt.UTC(),
		UpdatedAt:      r.UpdatedAt.UTC(),
	}
}

// ListTeamSharedIntegrations returns all Team-Enabled Integrations for accountID.
func (s *Store) ListTeamSharedIntegrations(ctx context.Context, accountID string, onlyEnabled bool) ([]TeamSharedIntegration, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return []TeamSharedIntegration{}, nil
	}
	var rows []teamIntegrationRow
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		q := tx.Where("account_id = ?", acctID)
		if onlyEnabled {
			q = q.Where("enabled = ?", true)
		}
		return q.Order("integration_key ASC").Find(&rows).Error
	})
	if err != nil {
		return nil, fmt.Errorf("teampermissions: list team integrations: %w", err)
	}
	out := make([]TeamSharedIntegration, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.toDomain())
	}
	return out, nil
}

// UpsertTeamSharedIntegration inserts or updates a Team-Enabled Integration by (account_id, integration_key).
func (s *Store) UpsertTeamSharedIntegration(ctx context.Context, accountID string, in UpsertTeamSharedIntegrationInput) (TeamSharedIntegration, error) {
	acct, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return TeamSharedIntegration{}, err
	}
	key := strings.ToLower(strings.TrimSpace(in.IntegrationKey))
	if !intKeyRe.MatchString(key) {
		return TeamSharedIntegration{}, fmt.Errorf("%w: integration_key must match %s", ErrInvalidInput, intKeyRe.String())
	}
	display := strings.TrimSpace(in.DisplayName)
	if display == "" || len(display) > 120 {
		return TeamSharedIntegration{}, fmt.Errorf("%w: display_name is required (max 120 chars)", ErrInvalidInput)
	}
	cat := strings.TrimSpace(in.Category)
	if cat == "" {
		cat = "general"
	}
	authMode := strings.ToLower(strings.TrimSpace(in.AuthMode))
	if authMode == "" {
		authMode = IntegrationAuthPerMemberOAuth
	}
	if !ValidIntegrationAuthMode(authMode) {
		return TeamSharedIntegration{}, fmt.Errorf("%w: unsupported auth_mode %q", ErrInvalidInput, in.AuthMode)
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := s.clock.Now().UTC()
	var saved teamIntegrationRow
	err = s.withTenantTx(ctx, acct.ID, func(tx *gorm.DB) error {
		var existing teamIntegrationRow
		err := tx.Where("account_id = ? AND integration_key = ?", acct.ID, key).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			row := teamIntegrationRow{
				ID:             storebilling.NewULID(now),
				AccountID:      acct.ID,
				IntegrationKey: key,
				DisplayName:    display,
				Category:       cat,
				Description:    strings.TrimSpace(in.Description),
				AuthMode:       authMode,
				Enabled:        enabled,
				UpdatedBy:      strings.TrimSpace(in.UpdatedBy),
				CreatedAt:      now,
				UpdatedAt:      now,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			saved = row
			return nil
		}
		if err != nil {
			return err
		}
		existing.DisplayName = display
		existing.Category = cat
		existing.Description = strings.TrimSpace(in.Description)
		existing.AuthMode = authMode
		existing.Enabled = enabled
		existing.UpdatedBy = strings.TrimSpace(in.UpdatedBy)
		existing.UpdatedAt = now
		if err := tx.Model(&teamIntegrationRow{}).
			Where("account_id = ? AND id = ?", acct.ID, existing.ID).
			Updates(map[string]any{
				"display_name": existing.DisplayName,
				"category":     existing.Category,
				"description":  existing.Description,
				"auth_mode":    existing.AuthMode,
				"enabled":      existing.Enabled,
				"updated_by":   existing.UpdatedBy,
				"updated_at":   existing.UpdatedAt,
			}).Error; err != nil {
			return err
		}
		saved = existing
		return nil
	})
	if err != nil {
		return TeamSharedIntegration{}, fmt.Errorf("teampermissions: upsert team integration: %w", err)
	}
	return saved.toDomain(), nil
}

// DeleteTeamSharedIntegration removes a Team-Enabled Integration by ID.
func (s *Store) DeleteTeamSharedIntegration(ctx context.Context, accountID, integrationID string) error {
	acct, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(integrationID)
	if id == "" {
		return ports.ErrNotFound
	}
	return s.withTenantTx(ctx, acct.ID, func(tx *gorm.DB) error {
		res := tx.Where("account_id = ? AND id = ?", acct.ID, id).Delete(&teamIntegrationRow{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
}

// --- Team-Shared Skills ---

type teamSkillRow struct {
	ID          string    `gorm:"column:id;primaryKey"`
	AccountID   string    `gorm:"column:account_id"`
	SkillKey    string    `gorm:"column:skill_key"`
	DisplayName string    `gorm:"column:display_name"`
	Description string    `gorm:"column:description"`
	Enabled     bool      `gorm:"column:enabled"`
	UpdatedBy   string    `gorm:"column:updated_by"`
	CreatedAt   time.Time `gorm:"column:created_at"`
	UpdatedAt   time.Time `gorm:"column:updated_at"`
}

func (teamSkillRow) TableName() string { return "team_shared_skills" }

func (r teamSkillRow) toDomain() TeamSharedSkill {
	return TeamSharedSkill{
		ID:          strings.TrimSpace(r.ID),
		AccountID:   strings.TrimSpace(r.AccountID),
		SkillKey:    strings.TrimSpace(r.SkillKey),
		DisplayName: strings.TrimSpace(r.DisplayName),
		Description: strings.TrimSpace(r.Description),
		Enabled:     r.Enabled,
		UpdatedBy:   strings.TrimSpace(r.UpdatedBy),
		CreatedAt:   r.CreatedAt.UTC(),
		UpdatedAt:   r.UpdatedAt.UTC(),
	}
}

// ListTeamSharedSkills returns Team Skills for accountID.
func (s *Store) ListTeamSharedSkills(ctx context.Context, accountID string, onlyEnabled bool) ([]TeamSharedSkill, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return []TeamSharedSkill{}, nil
	}
	var rows []teamSkillRow
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		q := tx.Where("account_id = ?", acctID)
		if onlyEnabled {
			q = q.Where("enabled = ?", true)
		}
		return q.Order("skill_key ASC").Find(&rows).Error
	})
	if err != nil {
		return nil, fmt.Errorf("teampermissions: list team skills: %w", err)
	}
	out := make([]TeamSharedSkill, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.toDomain())
	}
	return out, nil
}

// UpsertTeamSharedSkill inserts or updates a Team Skill by (account_id, skill_key).
func (s *Store) UpsertTeamSharedSkill(ctx context.Context, accountID string, in UpsertTeamSharedSkillInput) (TeamSharedSkill, error) {
	acct, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return TeamSharedSkill{}, err
	}
	key := strings.ToLower(strings.TrimSpace(in.SkillKey))
	if !skillKeyRe.MatchString(key) {
		return TeamSharedSkill{}, fmt.Errorf("%w: skill_key must match %s", ErrInvalidInput, skillKeyRe.String())
	}
	display := strings.TrimSpace(in.DisplayName)
	if display == "" || len(display) > 120 {
		return TeamSharedSkill{}, fmt.Errorf("%w: display_name is required (max 120 chars)", ErrInvalidInput)
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := s.clock.Now().UTC()
	var saved teamSkillRow
	err = s.withTenantTx(ctx, acct.ID, func(tx *gorm.DB) error {
		var existing teamSkillRow
		err := tx.Where("account_id = ? AND skill_key = ?", acct.ID, key).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			row := teamSkillRow{
				ID:          storebilling.NewULID(now),
				AccountID:   acct.ID,
				SkillKey:    key,
				DisplayName: display,
				Description: strings.TrimSpace(in.Description),
				Enabled:     enabled,
				UpdatedBy:   strings.TrimSpace(in.UpdatedBy),
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			saved = row
			return nil
		}
		if err != nil {
			return err
		}
		existing.DisplayName = display
		existing.Description = strings.TrimSpace(in.Description)
		existing.Enabled = enabled
		existing.UpdatedBy = strings.TrimSpace(in.UpdatedBy)
		existing.UpdatedAt = now
		if err := tx.Model(&teamSkillRow{}).
			Where("account_id = ? AND id = ?", acct.ID, existing.ID).
			Updates(map[string]any{
				"display_name": existing.DisplayName,
				"description":  existing.Description,
				"enabled":      existing.Enabled,
				"updated_by":   existing.UpdatedBy,
				"updated_at":   existing.UpdatedAt,
			}).Error; err != nil {
			return err
		}
		saved = existing
		return nil
	})
	if err != nil {
		return TeamSharedSkill{}, fmt.Errorf("teampermissions: upsert team skill: %w", err)
	}
	return saved.toDomain(), nil
}

// DeleteTeamSharedSkill deletes a Team Skill by ID.
func (s *Store) DeleteTeamSharedSkill(ctx context.Context, accountID, skillID string) error {
	acct, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(skillID)
	if id == "" {
		return ports.ErrNotFound
	}
	return s.withTenantTx(ctx, acct.ID, func(tx *gorm.DB) error {
		res := tx.Where("account_id = ? AND id = ?", acct.ID, id).Delete(&teamSkillRow{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
}

// --- Team-Shared Plugins ---

type teamPluginRow struct {
	ID            string    `gorm:"column:id;primaryKey"`
	AccountID     string    `gorm:"column:account_id"`
	PluginName    string    `gorm:"column:plugin_name"`
	DisplayName   string    `gorm:"column:display_name"`
	Description   string    `gorm:"column:description"`
	PinnedVersion string    `gorm:"column:pinned_version"`
	Enabled       bool      `gorm:"column:enabled"`
	UpdatedBy     string    `gorm:"column:updated_by"`
	CreatedAt     time.Time `gorm:"column:created_at"`
	UpdatedAt     time.Time `gorm:"column:updated_at"`
}

func (teamPluginRow) TableName() string { return "team_shared_plugins" }

func (r teamPluginRow) toDomain() TeamSharedPlugin {
	return TeamSharedPlugin{
		ID:            strings.TrimSpace(r.ID),
		AccountID:     strings.TrimSpace(r.AccountID),
		PluginName:    strings.TrimSpace(r.PluginName),
		DisplayName:   strings.TrimSpace(r.DisplayName),
		Description:   strings.TrimSpace(r.Description),
		PinnedVersion: strings.TrimSpace(r.PinnedVersion),
		Enabled:       r.Enabled,
		UpdatedBy:     strings.TrimSpace(r.UpdatedBy),
		CreatedAt:     r.CreatedAt.UTC(),
		UpdatedAt:     r.UpdatedAt.UTC(),
	}
}

// ListTeamSharedPlugins returns Team Plugins for accountID.
func (s *Store) ListTeamSharedPlugins(ctx context.Context, accountID string, onlyEnabled bool) ([]TeamSharedPlugin, error) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return []TeamSharedPlugin{}, nil
	}
	var rows []teamPluginRow
	err := s.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		q := tx.Where("account_id = ?", acctID)
		if onlyEnabled {
			q = q.Where("enabled = ?", true)
		}
		return q.Order("plugin_name ASC").Find(&rows).Error
	})
	if err != nil {
		return nil, fmt.Errorf("teampermissions: list team plugins: %w", err)
	}
	out := make([]TeamSharedPlugin, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.toDomain())
	}
	return out, nil
}

// UpsertTeamSharedPlugin inserts or updates a Team Plugin by (account_id, plugin_name).
func (s *Store) UpsertTeamSharedPlugin(ctx context.Context, accountID string, in UpsertTeamSharedPluginInput) (TeamSharedPlugin, error) {
	acct, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return TeamSharedPlugin{}, err
	}
	name := strings.ToLower(strings.TrimSpace(in.PluginName))
	if !pluginNameRe.MatchString(name) {
		return TeamSharedPlugin{}, fmt.Errorf("%w: plugin_name must match %s", ErrInvalidInput, pluginNameRe.String())
	}
	display := strings.TrimSpace(in.DisplayName)
	if display == "" || len(display) > 120 {
		return TeamSharedPlugin{}, fmt.Errorf("%w: display_name is required (max 120 chars)", ErrInvalidInput)
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := s.clock.Now().UTC()
	var saved teamPluginRow
	err = s.withTenantTx(ctx, acct.ID, func(tx *gorm.DB) error {
		var existing teamPluginRow
		err := tx.Where("account_id = ? AND plugin_name = ?", acct.ID, name).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			row := teamPluginRow{
				ID:            storebilling.NewULID(now),
				AccountID:     acct.ID,
				PluginName:    name,
				DisplayName:   display,
				Description:   strings.TrimSpace(in.Description),
				PinnedVersion: strings.TrimSpace(in.PinnedVersion),
				Enabled:       enabled,
				UpdatedBy:     strings.TrimSpace(in.UpdatedBy),
				CreatedAt:     now,
				UpdatedAt:     now,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			saved = row
			return nil
		}
		if err != nil {
			return err
		}
		existing.DisplayName = display
		existing.Description = strings.TrimSpace(in.Description)
		existing.PinnedVersion = strings.TrimSpace(in.PinnedVersion)
		existing.Enabled = enabled
		existing.UpdatedBy = strings.TrimSpace(in.UpdatedBy)
		existing.UpdatedAt = now
		if err := tx.Model(&teamPluginRow{}).
			Where("account_id = ? AND id = ?", acct.ID, existing.ID).
			Updates(map[string]any{
				"display_name":   existing.DisplayName,
				"description":    existing.Description,
				"pinned_version": existing.PinnedVersion,
				"enabled":        existing.Enabled,
				"updated_by":     existing.UpdatedBy,
				"updated_at":     existing.UpdatedAt,
			}).Error; err != nil {
			return err
		}
		saved = existing
		return nil
	})
	if err != nil {
		return TeamSharedPlugin{}, fmt.Errorf("teampermissions: upsert team plugin: %w", err)
	}
	return saved.toDomain(), nil
}

// DeleteTeamSharedPlugin deletes a Team Plugin by ID.
func (s *Store) DeleteTeamSharedPlugin(ctx context.Context, accountID, pluginID string) error {
	acct, err := s.RequireOrgAccount(ctx, accountID)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return ports.ErrNotFound
	}
	return s.withTenantTx(ctx, acct.ID, func(tx *gorm.DB) error {
		res := tx.Where("account_id = ? AND id = ?", acct.ID, id).Delete(&teamPluginRow{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
}

// --- Helpers ---

func validateMCPServerURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 512 {
		return "", fmt.Errorf("%w: server_url is required (max 512 chars)", ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%w: server_url must be a valid http(s) URL without userinfo", ErrInvalidInput)
	}
	return trimmed, nil
}

func decodeStringSlice(raw string) []string {
	var out []string
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		return []string{}
	}
	return out
}

func encodeStringSlice(items []string) string {
	if items == nil {
		items = []string{}
	}
	b, _ := json.Marshal(items)
	return string(b)
}

func normalizeStringSlice(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, s := range items {
		t := strings.TrimSpace(s)
		if t == "" {
			continue
		}
		low := strings.ToLower(t)
		if _, dup := seen[low]; dup {
			continue
		}
		seen[low] = struct{}{}
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := t.UTC()
	return &cp
}

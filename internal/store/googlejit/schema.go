// Package googlejit provides persistence for Google/Gmail OIDC provider presets,
// verified-email external identity bindings, public login provider discovery,
// and atomic JIT user+workspace+grant+Casbin provisioning (CAP-AUTH-GMAIL-JIT).
package googlejit

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// EnsureSchema applies the additive 0020_google_jit_oidc schema extensions
// idempotently on both PostgreSQL and SQLite databases.
func EnsureSchema(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return ErrNilDB
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if isPostgres(db) {
		return ensurePostgresSchema(ctx, db)
	}
	return ensureSQLiteSchema(ctx, db)
}

func isPostgres(db *gorm.DB) bool {
	if db == nil || db.Dialector == nil {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(db.Dialector.Name()))
	return name == "postgres" || name == "pgx"
}

func ensurePostgresSchema(ctx context.Context, db *gorm.DB) error {
	stmts := []string{
		`ALTER TABLE oidc_providers ADD COLUMN IF NOT EXISTS provider_preset text NOT NULL DEFAULT 'generic'`,
		`ALTER TABLE oidc_providers ADD COLUMN IF NOT EXISTS jit_provision boolean NOT NULL DEFAULT false`,
		`ALTER TABLE oidc_providers ADD COLUMN IF NOT EXISTS jit_default_plan_id text NOT NULL DEFAULT 'free'`,
		`ALTER TABLE oidc_providers ADD COLUMN IF NOT EXISTS allowed_email_domains jsonb NOT NULL DEFAULT '[]'::jsonb`,
		`CREATE INDEX IF NOT EXISTS idx_oidc_providers_enabled_preset ON oidc_providers (enabled, provider_preset, idp)`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_url text`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS locale text`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified_at timestamptz`,
		`CREATE TABLE IF NOT EXISTS identities (
			id char(26) PRIMARY KEY,
			user_id char(26) NOT NULL REFERENCES users ON DELETE CASCADE,
			idp text NOT NULL,
			issuer text NOT NULL,
			subject text NOT NULL,
			email text NOT NULL,
			email_verified boolean NOT NULL DEFAULT false,
			provider_preset text NOT NULL DEFAULT 'generic',
			linked_at timestamptz NOT NULL DEFAULT now(),
			last_used_at timestamptz,
			UNIQUE (issuer, subject),
			UNIQUE (user_id, issuer)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_identities_user_id ON identities (user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_identities_email_lower ON identities (lower(email))`,
	}
	for _, stmt := range stmts {
		if err := db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("googlejit: ensure postgres schema: %w", err)
		}
	}
	return nil
}

func ensureSQLiteSchema(ctx context.Context, db *gorm.DB) error {
	oidcCols, err := sqliteTableColumns(ctx, db, "oidc_providers")
	if err != nil {
		return err
	}
	oidcAdditions := []struct {
		name string
		ddl  string
	}{
		{"provider_preset", `ALTER TABLE oidc_providers ADD COLUMN provider_preset text NOT NULL DEFAULT 'generic'`},
		{"jit_provision", `ALTER TABLE oidc_providers ADD COLUMN jit_provision boolean NOT NULL DEFAULT 0`},
		{"jit_default_plan_id", `ALTER TABLE oidc_providers ADD COLUMN jit_default_plan_id text NOT NULL DEFAULT 'free'`},
		{"allowed_email_domains", `ALTER TABLE oidc_providers ADD COLUMN allowed_email_domains text NOT NULL DEFAULT '[]'`},
	}
	for _, col := range oidcAdditions {
		if !oidcCols[col.name] {
			if err := db.WithContext(ctx).Exec(col.ddl).Error; err != nil {
				return fmt.Errorf("googlejit: ensure sqlite oidc_providers.%s: %w", col.name, err)
			}
		}
	}

	userCols, err := sqliteTableColumns(ctx, db, "users")
	if err != nil {
		return err
	}
	userAdditions := []struct {
		name string
		ddl  string
	}{
		{"avatar_url", `ALTER TABLE users ADD COLUMN avatar_url text`},
		{"locale", `ALTER TABLE users ADD COLUMN locale text`},
		{"email_verified_at", `ALTER TABLE users ADD COLUMN email_verified_at datetime`},
	}
	for _, col := range userAdditions {
		if !userCols[col.name] {
			if err := db.WithContext(ctx).Exec(col.ddl).Error; err != nil {
				return fmt.Errorf("googlejit: ensure sqlite users.%s: %w", col.name, err)
			}
		}
	}

	stmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_oidc_providers_enabled_preset ON oidc_providers (enabled, provider_preset, idp)`,
		`CREATE TABLE IF NOT EXISTS identities (
			id text PRIMARY KEY,
			user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			idp text NOT NULL,
			issuer text NOT NULL,
			subject text NOT NULL,
			email text NOT NULL,
			email_verified boolean NOT NULL DEFAULT 0,
			provider_preset text NOT NULL DEFAULT 'generic',
			linked_at datetime NOT NULL,
			last_used_at datetime,
			UNIQUE (issuer, subject),
			UNIQUE (user_id, issuer)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_identities_user_id ON identities (user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_identities_email_lower ON identities (lower(email))`,
	}
	for _, stmt := range stmts {
		if err := db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("googlejit: ensure sqlite schema: %w", err)
		}
	}
	return nil
}

func sqliteTableColumns(ctx context.Context, db *gorm.DB, table string) (map[string]bool, error) {
	type pragmaRow struct {
		Name string `gorm:"column:name"`
	}
	var rows []pragmaRow
	if err := db.WithContext(ctx).Raw("PRAGMA table_info(" + table + ")").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("googlejit: inspect sqlite table %s: %w", table, err)
	}
	cols := make(map[string]bool, len(rows))
	for _, r := range rows {
		cols[strings.ToLower(strings.TrimSpace(r.Name))] = true
	}
	return cols, nil
}

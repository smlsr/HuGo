package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/hugo-ai/hugo/db"
)

// sqliteCoreSchemaStatements is the deterministic, expand-only, idempotent
// SQLite DDL mirror of db/migrations/0001_core.sql (all 11 tables, columns,
// PKs, NOT NULLs, UNIQUE constraints, foreign keys, and indexes; Postgres RLS
// statements omitted since SQLite enforces tenancy at the repository layer).
var sqliteCoreSchemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS accounts (
  id TEXT NOT NULL PRIMARY KEY,
  name TEXT NOT NULL,
  slug TEXT NOT NULL UNIQUE,
  plan_id TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'personal',
  created_at DATETIME NOT NULL
);`,
	`CREATE TABLE IF NOT EXISTS users (
  id TEXT NOT NULL PRIMARY KEY,
  email TEXT NOT NULL UNIQUE,
  display_name TEXT,
  auth_type TEXT NOT NULL,
  idp TEXT,
  idp_subject TEXT,
  status TEXT NOT NULL,
  created_at DATETIME NOT NULL
);`,
	`CREATE INDEX IF NOT EXISTS idx_users_idp_subject ON users (idp_subject);`,
	`CREATE TABLE IF NOT EXISTS memberships (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES accounts(id),
  user_id TEXT NOT NULL REFERENCES users(id),
  created_at DATETIME NOT NULL
);`,
	`CREATE INDEX IF NOT EXISTS idx_memberships_account ON memberships (account_id);`,
	`CREATE TABLE IF NOT EXISTS grants (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES accounts(id),
  user_id TEXT NOT NULL REFERENCES users(id),
  role TEXT NOT NULL,
  scope_type TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  granted_by TEXT NOT NULL,
  created_at DATETIME NOT NULL
);`,
	`CREATE INDEX IF NOT EXISTS idx_grants_account ON grants (account_id);`,
	`CREATE TABLE IF NOT EXISTS sessions (
  id TEXT NOT NULL PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  account_id TEXT NOT NULL REFERENCES accounts(id),
  refresh_hash TEXT NOT NULL UNIQUE,
  expires_at DATETIME NOT NULL,
  revoked_at DATETIME
);`,
	`CREATE TABLE IF NOT EXISTS api_keys (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES accounts(id),
  name TEXT NOT NULL,
  key_hash TEXT NOT NULL UNIQUE,
  scopes TEXT NOT NULL,
  last_used_at DATETIME,
  revoked_at DATETIME,
  created_at DATETIME NOT NULL
);`,
	`CREATE INDEX IF NOT EXISTS idx_api_keys_account ON api_keys (account_id);`,
	`CREATE TABLE IF NOT EXISTS oidc_providers (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES accounts(id),
  idp TEXT NOT NULL,
  issuer TEXT NOT NULL,
  client_id TEXT NOT NULL,
  secret_ref TEXT,
  redirect_uris TEXT NOT NULL,
  enabled INTEGER NOT NULL
);`,
	`CREATE INDEX IF NOT EXISTS idx_oidc_providers_account ON oidc_providers (account_id);`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uq_oidc_providers_one_active_per_account ON oidc_providers (account_id) WHERE enabled = 1;`,
	`CREATE TABLE IF NOT EXISTS sso_group_mappings (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES accounts(id),
  idp TEXT NOT NULL,
  idp_group TEXT NOT NULL,
  role TEXT NOT NULL,
  scope_type TEXT NOT NULL,
  scope_id TEXT NOT NULL
);`,
	`CREATE INDEX IF NOT EXISTS idx_sso_group_mappings_account ON sso_group_mappings (account_id);`,
	`CREATE TABLE IF NOT EXISTS sso_states (
  state TEXT NOT NULL PRIMARY KEY,
  pending BLOB NOT NULL,
  expires_at DATETIME NOT NULL
);`,
	`CREATE INDEX IF NOT EXISTS idx_sso_states_expires_at ON sso_states (expires_at);`,
	`CREATE TABLE IF NOT EXISTS casbin_rule (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ptype TEXT NOT NULL,
  v0 TEXT,
  v1 TEXT,
  v2 TEXT,
  v3 TEXT,
  v4 TEXT,
  v5 TEXT
);`,
	`CREATE TABLE IF NOT EXISTS push_tokens (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES accounts(id),
  user_id TEXT NOT NULL REFERENCES users(id),
  platform TEXT NOT NULL,
  token TEXT NOT NULL UNIQUE,
  created_at DATETIME NOT NULL
);`,
	`CREATE INDEX IF NOT EXISTS idx_push_tokens_account ON push_tokens (account_id);`,
}

// MigrateSQLite applies the idempotent 0001_core SQLite schema inside a single
// transaction. Safe to call repeatedly against an already-migrated database.
func MigrateSQLite(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return errors.New("core: sql.DB must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("core: begin sqlite core migration: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	for _, stmt := range sqliteCoreSchemaStatements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("core: exec sqlite core migration: %w", err)
		}
	}
	if err := ensureSQLiteAccountKindColumn(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("core: commit sqlite core migration: %w", err)
	}
	return nil
}

func ensureSQLiteAccountKindColumn(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info("accounts")`)
	if err != nil {
		return fmt.Errorf("core: inspect accounts columns: %w", err)
	}
	hasKind := false
	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			_ = rows.Close()
			return fmt.Errorf("core: scan accounts columns: %w", err)
		}
		if strings.EqualFold(name, "kind") {
			hasKind = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("core: iterate accounts columns: %w", err)
	}
	_ = rows.Close()
	if !hasKind {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE accounts ADD COLUMN kind TEXT NOT NULL DEFAULT 'personal'`); err != nil {
			return fmt.Errorf("core: add accounts.kind column: %w", err)
		}
	}
	return nil
}

// CoreMigrationUpSQL returns the `-- +goose Up` SQL body of the embedded
// db/migrations/0001_core.sql migration.
func CoreMigrationUpSQL() (string, error) {
	raw, err := fs.ReadFile(db.CloudMigrations(), "0001_core.sql")
	if err != nil {
		return "", fmt.Errorf("core: read embedded 0001_core.sql: %w", err)
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var out []string
	inUp := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "-- +goose Up") {
			inUp = true
			continue
		}
		if strings.HasPrefix(trimmed, "-- +goose Down") {
			break
		}
		if inUp {
			out = append(out, line)
		}
	}
	sqlBody := strings.TrimSpace(strings.Join(out, "\n"))
	if sqlBody == "" {
		return "", errors.New("core: embedded 0001_core.sql has empty Up section")
	}
	return sqlBody, nil
}

// ApplyCoreMigrationUpSQL executes the `-- +goose Up` section of
// db/migrations/0001_core.sql directly against a PostgreSQL *sql.DB inside a
// single transaction. Re-running it is expand-only and idempotent (AC-3).
func ApplyCoreMigrationUpSQL(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return errors.New("core: sql.DB must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	upSQL, err := CoreMigrationUpSQL()
	if err != nil {
		return err
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("core: begin postgres 0001_core migration: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, upSQL); err != nil {
		return fmt.Errorf("core: exec postgres 0001_core migration: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("core: commit postgres 0001_core migration: %w", err)
	}
	return nil
}

package tokenpolicy

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// sqliteTokenPolicyStatements mirrors db/migrations/0019_token_policies_and_reauth.sql
// for pure-Go SQLite test and bot-local environments.
var sqliteTokenPolicyStatements = []string{
	`CREATE TABLE IF NOT EXISTS platform_token_policies (
  token_class TEXT NOT NULL PRIMARY KEY
    CHECK (token_class IN ('web_session','interactive_app','companion_daemon','subagent_worker','api_key')),
  min_access_ttl_sec INTEGER NOT NULL CHECK (min_access_ttl_sec >= 60),
  max_access_ttl_sec INTEGER NOT NULL CHECK (max_access_ttl_sec >= min_access_ttl_sec),
  default_access_ttl_sec INTEGER NOT NULL CHECK (default_access_ttl_sec BETWEEN min_access_ttl_sec AND max_access_ttl_sec),
  min_max_lifetime_sec INTEGER NOT NULL DEFAULT 300 CHECK (min_max_lifetime_sec >= 300),
  max_max_lifetime_sec INTEGER NOT NULL CHECK (max_max_lifetime_sec >= min_max_lifetime_sec),
  default_max_lifetime_sec INTEGER NOT NULL CHECK (default_max_lifetime_sec BETWEEN min_max_lifetime_sec AND max_max_lifetime_sec),
  min_idle_expiry_sec INTEGER NOT NULL DEFAULT 60 CHECK (min_idle_expiry_sec >= 60),
  max_idle_expiry_sec INTEGER NOT NULL DEFAULT 31536000 CHECK (max_idle_expiry_sec >= min_idle_expiry_sec),
  default_idle_expiry_sec INTEGER NOT NULL CHECK (default_idle_expiry_sec BETWEEN min_idle_expiry_sec AND max_idle_expiry_sec),
  reauth_grace_sec INTEGER NOT NULL DEFAULT 300 CHECK (reauth_grace_sec >= 0),
  updated_by TEXT NOT NULL DEFAULT 'system',
  updated_at DATETIME NOT NULL
);`,
	`CREATE TABLE IF NOT EXISTS token_policies (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  token_class TEXT NOT NULL
    CHECK (token_class IN ('web_session','interactive_app','companion_daemon','subagent_worker','api_key')),
  access_ttl_sec INTEGER NOT NULL CHECK (access_ttl_sec >= 60),
  max_lifetime_sec INTEGER NOT NULL CHECK (max_lifetime_sec >= 300),
  idle_expiry_sec INTEGER NOT NULL CHECK (idle_expiry_sec >= 60),
  reauth_grace_sec INTEGER NOT NULL DEFAULT 300 CHECK (reauth_grace_sec >= 0),
  version INTEGER NOT NULL DEFAULT 1,
  updated_by TEXT,
  updated_at DATETIME NOT NULL,
  UNIQUE (account_id, token_class)
);`,
	`CREATE INDEX IF NOT EXISTS token_policies_acct_idx ON token_policies (account_id);`,
	`CREATE TABLE IF NOT EXISTS reauth_requests (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  token_class TEXT NOT NULL CHECK (token_class IN ('companion_daemon','subagent_worker')),
  device_id TEXT,
  bot_id TEXT,
  run_id TEXT,
  challenge_hash TEXT NOT NULL,
  idempotency_hash TEXT,
  reason TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending','approved','denied','consumed','expired')),
  approved_by TEXT,
  approved_at DATETIME,
  expires_at DATETIME NOT NULL,
  consumed_at DATETIME,
  created_at DATETIME NOT NULL
);`,
	`CREATE INDEX IF NOT EXISTS reauth_requests_acct_idx ON reauth_requests (account_id);`,
	`CREATE INDEX IF NOT EXISTS reauth_requests_user_status_idx ON reauth_requests (account_id, user_id, status);`,
	`CREATE INDEX IF NOT EXISTS reauth_requests_expires_idx ON reauth_requests (expires_at);`,
}

var additiveReauthColumns = []columnSpec{
	{table: "reauth_requests", name: "idempotency_hash", ddl: `ALTER TABLE reauth_requests ADD COLUMN idempotency_hash TEXT`},
}

const sqliteReauthIdemIndexStmt = `CREATE UNIQUE INDEX IF NOT EXISTS reauth_requests_idem_pending_uq ON reauth_requests (account_id, idempotency_hash) WHERE idempotency_hash IS NOT NULL AND status = 'pending';`

type columnSpec struct {
	table string
	name  string
	ddl   string
}

var additiveSessionColumns = []columnSpec{
	{table: "sessions", name: "token_class", ddl: `ALTER TABLE sessions ADD COLUMN token_class TEXT NOT NULL DEFAULT 'web_session'`},
	{table: "sessions", name: "max_expires_at", ddl: `ALTER TABLE sessions ADD COLUMN max_expires_at DATETIME`},
	{table: "sessions", name: "idle_expires_at", ddl: `ALTER TABLE sessions ADD COLUMN idle_expires_at DATETIME`},
	{table: "sessions", name: "last_used_at", ddl: `ALTER TABLE sessions ADD COLUMN last_used_at DATETIME`},
	{table: "sessions", name: "device_id", ddl: `ALTER TABLE sessions ADD COLUMN device_id TEXT`},
	{table: "sessions", name: "client_label", ddl: `ALTER TABLE sessions ADD COLUMN client_label TEXT`},
	{table: "sessions", name: "reauth_required", ddl: `ALTER TABLE sessions ADD COLUMN reauth_required INTEGER NOT NULL DEFAULT 0`},
	{table: "sessions", name: "reauth_reason", ddl: `ALTER TABLE sessions ADD COLUMN reauth_reason TEXT`},
}

var additiveDeviceColumns = []columnSpec{
	{table: "devices", name: "token_class", ddl: `ALTER TABLE devices ADD COLUMN token_class TEXT NOT NULL DEFAULT 'companion_daemon'`},
	{table: "devices", name: "token_expires_at", ddl: `ALTER TABLE devices ADD COLUMN token_expires_at DATETIME`},
	{table: "devices", name: "token_max_expires_at", ddl: `ALTER TABLE devices ADD COLUMN token_max_expires_at DATETIME`},
	{table: "devices", name: "token_idle_expires_at", ddl: `ALTER TABLE devices ADD COLUMN token_idle_expires_at DATETIME`},
	{table: "devices", name: "reauth_required", ddl: `ALTER TABLE devices ADD COLUMN reauth_required INTEGER NOT NULL DEFAULT 0`},
	{table: "devices", name: "reauth_reason", ddl: `ALTER TABLE devices ADD COLUMN reauth_reason TEXT`},
}

// MigrateSQLite applies the idempotent SQLite schema for token policies,
// reauth requests, and additive columns on sessions and devices (when those
// parent tables exist). Safe to invoke repeatedly.
func MigrateSQLite(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("store/tokenpolicy: nil gorm.DB")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("store/tokenpolicy: underlying sql.DB: %w", err)
	}
	for _, stmt := range sqliteTokenPolicyStatements {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("store/tokenpolicy: exec sqlite schema: %w", err)
		}
	}
	if err := ensureSQLiteColumns(ctx, sqlDB, "reauth_requests", additiveReauthColumns); err != nil {
		return err
	}
	if _, err := sqlDB.ExecContext(ctx, sqliteReauthIdemIndexStmt); err != nil {
		return fmt.Errorf("store/tokenpolicy: create reauth idempotency index: %w", err)
	}
	if err := ensureSQLiteColumns(ctx, sqlDB, "sessions", additiveSessionColumns); err != nil {
		return err
	}
	if err := ensureSQLiteColumns(ctx, sqlDB, "devices", additiveDeviceColumns); err != nil {
		return err
	}
	return nil
}

func ensureSQLiteColumns(ctx context.Context, sqlDB *sql.DB, table string, cols []columnSpec) error {
	var exists int
	if err := sqlDB.QueryRowContext(
		ctx,
		`SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name = ?`,
		table,
	).Scan(&exists); err != nil {
		return fmt.Errorf("store/tokenpolicy: check table %s: %w", table, err)
	}
	if exists == 0 {
		return nil
	}

	existing := make(map[string]struct{})
	rows, err := sqlDB.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return fmt.Errorf("store/tokenpolicy: table_info %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if scanErr := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); scanErr != nil {
			return fmt.Errorf("store/tokenpolicy: scan table_info %s: %w", table, scanErr)
		}
		existing[strings.ToLower(name)] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store/tokenpolicy: rows table_info %s: %w", table, err)
	}

	for _, col := range cols {
		if _, ok := existing[strings.ToLower(col.name)]; ok {
			continue
		}
		if _, err := sqlDB.ExecContext(ctx, col.ddl); err != nil {
			return fmt.Errorf("store/tokenpolicy: add column %s.%s: %w", table, col.name, err)
		}
	}
	return nil
}

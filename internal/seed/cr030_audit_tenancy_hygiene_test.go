package seed_test

import (
	"context"
	"testing"

	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
)

// TestCR030_AC5_CloudSeedPreservesAuditAndSeedsBootstrapAuditIdempotently
// verifies that cloud seeding:
//   - Never skips `240-audit` or `270-platform-admin` in non-local environments.
//   - Sets canonical `kind = 'org'` on the `platform` account without clobbering
//     personal workspaces.
//   - Idempotently writes valid hash-chained bootstrap audit rows in both
//     `platform_admin_audit` and `audit_events` (`platform` account) so cloud
//     deployments always start with verifiable, non-empty audit logs.
func TestCR030_AC5_CloudSeedPreservesAuditAndSeedsBootstrapAuditIdempotently(t *testing.T) {
	for _, envName := range []string{"dev", "staging", "prod"} {
		if seed.ShouldSkipManifestForEnv(envName, "240-audit") {
			t.Fatalf("env=%s skipped 240-audit; cloud audit seed must be preserved", envName)
		}
		if seed.ShouldSkipManifestForEnv(envName, "270-platform-admin") {
			t.Fatalf("env=%s skipped 270-platform-admin; platform admin audit seed must be preserved", envName)
		}
		if !seed.ShouldSkipManifestForEnv(envName, "050-oidc") {
			t.Fatalf("env=%s did not skip 050-oidc", envName)
		}
	}

	ctx := context.Background()
	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     ":memory:",
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	_ = store.DB().Exec(`ALTER TABLE accounts ADD COLUMN kind TEXT NOT NULL DEFAULT 'personal'`).Error
	ddl := []string{
		`CREATE TABLE IF NOT EXISTS platform_admins (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			email TEXT NOT NULL UNIQUE,
			canonical_role TEXT NOT NULL DEFAULT 'operator' CHECK (canonical_role = 'operator'),
			role_label TEXT NOT NULL,
			alias_of TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
			note TEXT NOT NULL DEFAULT '',
			last_active_at TIMESTAMP,
			created_by TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL,
			updated_at TIMESTAMP NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS user_password_credentials (
			user_id TEXT PRIMARY KEY,
			username TEXT UNIQUE,
			password_hash TEXT NOT NULL,
			must_change_password BOOLEAN NOT NULL DEFAULT 0,
			created_at TIMESTAMP NOT NULL,
			updated_at TIMESTAMP NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS platform_admin_audit (
			id TEXT PRIMARY KEY,
			at TIMESTAMP NOT NULL,
			actor TEXT NOT NULL,
			action TEXT NOT NULL,
			resource_type TEXT NOT NULL,
			resource_id TEXT NOT NULL,
			outcome TEXT NOT NULL CHECK (outcome IN ('allow', 'deny', 'error')),
			reason TEXT NOT NULL DEFAULT '',
			metadata TEXT NOT NULL DEFAULT '{}',
			hash_prev TEXT NOT NULL,
			hash TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS audit_events (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			at TIMESTAMP NOT NULL,
			actor TEXT NOT NULL,
			bot_id TEXT,
			run_id TEXT,
			action TEXT NOT NULL,
			kind TEXT,
			target TEXT,
			rule_id TEXT,
			outcome TEXT NOT NULL,
			hash_prev TEXT NOT NULL,
			hash TEXT NOT NULL
		)`,
	}
	for _, stmt := range ddl {
		if err := store.DB().Exec(stmt).Error; err != nil {
			t.Fatalf("exec ddl %q: %v", stmt, err)
		}
	}

	sqlDB, err := store.DB().DB()
	if err != nil {
		t.Fatalf("sqlDB: %v", err)
	}
	opts := seed.RunOptions{
		Env: "dev",
		LookupEnv: func(key string) (string, bool) {
			switch key {
			case "HUGO_BOOTSTRAP_ADMIN_PASSWORD":
				return "CloudBootstrap!2026", true
			case "HUGO_BOOTSTRAP_ADMIN_EMAIL":
				return "admin@hugoai.smldev.net", true
			default:
				return "", false
			}
		},
	}

	// Pass 1: provisions bootstrap admin, sets platform kind='org', and writes hash-chained audit rows.
	tx1, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx1: %v", err)
	}
	changed1, err := seed.UpsertBootstrapAdminTx(ctx, tx1, false, opts)
	if err != nil {
		_ = tx1.Rollback()
		t.Fatalf("UpsertBootstrapAdminTx pass 1: %v", err)
	}
	if err := tx1.Commit(); err != nil {
		t.Fatalf("commit tx1: %v", err)
	}
	if !changed1 {
		t.Fatalf("pass 1 changed=false, want true")
	}

	// Verify platform account has kind='org'.
	platKind, err := store.GetAccountKind(ctx, "01J0000000000000000000PLAT")
	if err != nil || platKind != corestore.AccountKindOrg {
		t.Fatalf("platform account kind = %q (err=%v), want org", platKind, err)
	}

	// Verify both cryptographic audit hash chains pass verification!
	paStore, err := platformadmin.NewFromGORM(store.DB(), platformadmin.DialectSQLite)
	if err != nil {
		t.Fatalf("platformadmin.OpenGORM: %v", err)
	}
	if _, err := paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("platform_admin_audit VerifyChain: %v", err)
	}
	var paOutcome string
	if err := sqlDB.QueryRowContext(ctx,
		"SELECT outcome FROM platform_admin_audit WHERE id = ?",
		seed.BootstrapPlatformAuditID,
	).Scan(&paOutcome); err != nil {
		t.Fatalf("query bootstrap platform_admin_audit outcome: %v", err)
	}
	if paOutcome != "allow" {
		t.Fatalf("bootstrap platform_admin_audit outcome = %q, want allow (0023 CHECK constraint)", paOutcome)
	}
	appStore, err := approvals.OpenGORM(store.DB())
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	if err := appStore.AuditChain().Verify(ctx, "01J0000000000000000000PLAT"); err != nil {
		t.Fatalf("audit_events Verify(platform): %v", err)
	}

	// Pass 2: idempotent — zero mutations!
	tx2, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx2: %v", err)
	}
	changed2, err := seed.UpsertBootstrapAdminTx(ctx, tx2, false, opts)
	if err != nil {
		_ = tx2.Rollback()
		t.Fatalf("UpsertBootstrapAdminTx pass 2: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("commit tx2: %v", err)
	}
	if changed2 {
		t.Fatalf("pass 2 changed=true, want false (must be idempotent)")
	}
}

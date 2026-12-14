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

// TestCR030_AC5_BootstrapPreservesPreseededPlatformAdminAuditChain verifies
// that when `270-platform-admin` (or runtime mutations) already populated
// `platform_admin_audit` with IDs sorting after `BootstrapPlatformAuditID`
// (`01JPLAT...` > `01J0...`), `UpsertBootstrapAdminTx` does not insert an
// out-of-order bootstrap row that would break `VerifyChain`.
func TestCR030_AC5_BootstrapPreservesPreseededPlatformAdminAuditChain(t *testing.T) {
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
	}
	for _, stmt := range ddl {
		if err := store.DB().Exec(stmt).Error; err != nil {
			t.Fatalf("exec ddl: %v", err)
		}
	}

	// Pre-seed a valid 2-row chain with IDs matching 270-platform-admin.yaml (`01JPLAT...` > `01J0...`).
	paStore, err := platformadmin.NewFromGORM(store.DB(), platformadmin.DialectSQLite)
	if err != nil {
		t.Fatalf("platformadmin.NewFromGORM: %v", err)
	}
	ev1 := platformadmin.PlatformAdminAudit{
		ID:           "01JPLATADMNAUDIT0000000001",
		At:           store.DB().NowFunc().UTC().Truncate(1000),
		Actor:        "seed",
		Action:       "platform_admin.seed_bootstrap",
		ResourceType: "platform_admin",
		ResourceID:   "plat-admin-1",
		Outcome:      "allow",
		Reason:       "initial platform operator bootstrap",
		Metadata:     platformadmin.JSONMap{"email": "operator@hugo.test"},
		HashPrev:     platformadmin.AuditGenesisHash,
	}
	h1, err := platformadmin.ComputeAuditHash(ev1)
	if err != nil {
		t.Fatalf("ComputeAuditHash ev1: %v", err)
	}
	ev1.Hash = h1
	sqlDB, err := store.DB().DB()
	if err != nil {
		t.Fatalf("sqlDB: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO platform_admin_audit (id, at, actor, action, resource_type, resource_id, outcome, reason, metadata, hash_prev, hash)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, '{"email":"operator@hugo.test"}', ?, ?)`,
		ev1.ID, ev1.At, ev1.Actor, ev1.Action, ev1.ResourceType, ev1.ResourceID, ev1.Outcome, ev1.Reason, ev1.HashPrev, ev1.Hash,
	); err != nil {
		t.Fatalf("insert pre-seeded audit row: %v", err)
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
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := seed.UpsertBootstrapAdminTx(ctx, tx, false, opts); err != nil {
		_ = tx.Rollback()
		t.Fatalf("UpsertBootstrapAdminTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit tx: %v", err)
	}

	n, err := paStore.Audit().VerifyChain(ctx)
	if err != nil {
		t.Fatalf("VerifyChain failed after UpsertBootstrapAdminTx on pre-seeded audit table: %v", err)
	}
	if n != 1 {
		t.Fatalf("VerifyChain count = %d, want 1 (pre-seeded chain preserved without out-of-order bootstrap row)", n)
	}

	// Verify PlatformAdminAuditRecordFitsChain allows appending a valid next
	// manifest row (`01JPLAT...02` chaining off `ev1.Hash`).
	fitsNext, err := seed.PlatformAdminAuditRecordFitsChain(ctx, sqlDB, seed.Record{
		"id":        "01JPLATADMNAUDIT0000000002",
		"hash_prev": ev1.Hash,
	})
	if err != nil {
		t.Fatalf("PlatformAdminAuditRecordFitsChain next: %v", err)
	}
	if !fitsNext {
		t.Fatal("PlatformAdminAuditRecordFitsChain = false for valid chained manifest row, want true")
	}

	// Self-heal scenario: simulate a corrupted leading BootstrapPlatformAuditID
	// row (`hash_prev = ev1.Hash != AuditGenesisHash`) written by an earlier
	// build alongside pre-seeded `01JPLAT...01`. VerifyChain must fail before
	// and pass after UpsertBootstrapAdminTx prunes the unreferenced broken row.
	broken := platformadmin.PlatformAdminAudit{
		ID:           seed.BootstrapPlatformAuditID,
		At:           store.DB().NowFunc().UTC().Truncate(1000),
		Actor:        "admin@hugoai.smldev.net",
		Action:       "platform.bootstrap.initialized",
		ResourceType: "platform",
		ResourceID:   "bootstrap",
		Outcome:      "allow",
		Reason:       "simulated stale out-of-order row",
		Metadata:     platformadmin.JSONMap{"source": "cloud_bootstrap"},
		HashPrev:     ev1.Hash,
	}
	brokenHash, err := platformadmin.ComputeAuditHash(broken)
	if err != nil {
		t.Fatalf("ComputeAuditHash broken: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO platform_admin_audit (id, at, actor, action, resource_type, resource_id, outcome, reason, metadata, hash_prev, hash)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, '{"source":"cloud_bootstrap"}', ?, ?)`,
		broken.ID, broken.At, broken.Actor, broken.Action, broken.ResourceType, broken.ResourceID, broken.Outcome, broken.Reason, broken.HashPrev, brokenHash,
	); err != nil {
		t.Fatalf("insert simulated broken bootstrap row: %v", err)
	}
	if _, err := paStore.Audit().VerifyChain(ctx); err == nil {
		t.Fatal("expected VerifyChain to fail while out-of-order BootstrapPlatformAuditID row is present")
	}

	tx2, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx2: %v", err)
	}
	healed, err := seed.UpsertBootstrapAdminTx(ctx, tx2, false, opts)
	if err != nil {
		_ = tx2.Rollback()
		t.Fatalf("UpsertBootstrapAdminTx heal: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("commit tx2: %v", err)
	}
	if !healed {
		t.Fatal("UpsertBootstrapAdminTx heal changed = false, want true")
	}
	n, err = paStore.Audit().VerifyChain(ctx)
	if err != nil {
		t.Fatalf("VerifyChain failed after self-healing broken bootstrap row: %v", err)
	}
	if n != 1 {
		t.Fatalf("VerifyChain count after heal = %d, want 1", n)
	}
}

// TestCR030_AC5_StartupBootstrapBeforeCloudSeedPreservesChain verifies the
// startup-before-seed order on fresh cloud DBs: when `EnsureBootstrapAdminOnStartup`
// inserts `BootstrapPlatformAuditID` as genesis on an empty table, subsequent
// `270-platform-admin` manifest upserts see `PlatformAdminAuditRecordFitsChain == false`
// and skip inserting duplicate-genesis `01JPLATADMNAUDIT0000000001/02` rows.
func TestCR030_AC5_StartupBootstrapBeforeCloudSeedPreservesChain(t *testing.T) {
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
	for _, stmt := range []string{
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
	} {
		if err := store.DB().Exec(stmt).Error; err != nil {
			t.Fatalf("exec ddl: %v", err)
		}
	}

	sqlDB, err := store.DB().DB()
	if err != nil {
		t.Fatalf("sqlDB: %v", err)
	}

	// On an empty table, 270-platform-admin's genesis row fits cleanly.
	fitsEmpty, err := seed.PlatformAdminAuditRecordFitsChain(ctx, sqlDB, seed.Record{
		"id":        "01JPLATADMNAUDIT0000000001",
		"hash_prev": platformadmin.AuditGenesisHash,
	})
	if err != nil {
		t.Fatalf("PlatformAdminAuditRecordFitsChain empty: %v", err)
	}
	if !fitsEmpty {
		t.Fatal("PlatformAdminAuditRecordFitsChain on empty table = false, want true")
	}

	// Startup bootstrap runs first on the empty DB and establishes genesis.
	opts := seed.RunOptions{
		Env: "dev",
		LookupEnv: func(key string) (string, bool) {
			if key == "HUGO_BOOTSTRAP_ADMIN_PASSWORD" {
				return "CloudBootstrap!2026", true
			}
			return "", false
		},
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := seed.UpsertBootstrapAdminTx(ctx, tx, false, opts); err != nil {
		_ = tx.Rollback()
		t.Fatalf("UpsertBootstrapAdminTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit tx: %v", err)
	}

	// Now 270-platform-admin's genesis row and chained row must both be skipped.
	for _, rec := range []seed.Record{
		{"id": "01JPLATADMNAUDIT0000000001", "hash_prev": platformadmin.AuditGenesisHash},
		{"id": "01JPLATADMNAUDIT0000000002", "hash_prev": "b7de5dc098fc40ccb1626654598c4a437161f97038a4f10d45ea2827451afac2"},
	} {
		fits, err := seed.PlatformAdminAuditRecordFitsChain(ctx, sqlDB, rec)
		if err != nil {
			t.Fatalf("PlatformAdminAuditRecordFitsChain(%v): %v", rec["id"], err)
		}
		if fits {
			t.Fatalf("PlatformAdminAuditRecordFitsChain(%v) = true after startup bootstrap genesis, want false", rec["id"])
		}
	}

	paStore, err := platformadmin.NewFromGORM(store.DB(), platformadmin.DialectSQLite)
	if err != nil {
		t.Fatalf("platformadmin.NewFromGORM: %v", err)
	}
	n, err := paStore.Audit().VerifyChain(ctx)
	if err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
	if n != 1 {
		t.Fatalf("VerifyChain count = %d, want 1", n)
	}
}

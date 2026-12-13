package seed_test

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"

	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	"github.com/hugo-ai/hugo/internal/seed"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func TestAC1_LocalSeedPasswordOverrideIsDeterministicAndIdempotent(t *testing.T) {
	ctx := context.Background()
	sec := seed.Section{Entity: "user_password_credentials"}
	orig := seed.Record{
		"user_id":              "01J00000000000000000ACME01",
		"username":             "owner",
		"password_hash":        "$argon2id$v=19$m=65536,t=3,p=4$origsalt$orighash",
		"must_change_password": false,
	}

	const customPW = "CustomLocalDevPass!2026"
	opts := seed.RunOptions{
		Env: "local",
		LookupEnv: func(k string) (string, bool) {
			if k == seed.EnvSeedPassword {
				return customPW, true
			}
			return "", false
		},
	}

	rec1 := seed.TransformRecordForEnv(ctx, sec, orig, opts)
	rec2 := seed.TransformRecordForEnv(ctx, sec, orig, opts)

	hash1, _ := rec1["password_hash"].(string)
	hash2, _ := rec2["password_hash"].(string)
	if hash1 == "" || hash1 == orig["password_hash"] {
		t.Fatalf("expected overridden password_hash, got %q", hash1)
	}
	if hash1 != hash2 {
		t.Fatalf("expected deterministic hash across runs for idempotent seed; got %q vs %q", hash1, hash2)
	}
	ok, err := passwordauth.VerifyPassword(customPW, hash1)
	if err != nil || !ok {
		t.Fatalf("VerifyPassword(%q) = %v, %v; want true, nil", customPW, ok, err)
	}

	// Default password (or unset env) leaves the manifest record untouched.
	recDefault := seed.TransformRecordForEnv(ctx, sec, orig, seed.RunOptions{
		Env: "local",
		LookupEnv: func(k string) (string, bool) {
			if k == seed.EnvSeedPassword {
				return seed.DefaultLocalSeedPassword, true
			}
			return "", false
		},
	})
	if recDefault["password_hash"] != orig["password_hash"] {
		t.Fatalf("default password should leave manifest hash unchanged")
	}
}

func TestAC2_EnsureBootstrapAdminOnStartupIdempotentAndCloudScoped(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	for _, ddl := range []string{
		`CREATE TABLE accounts (id TEXT PRIMARY KEY, name TEXT NOT NULL, slug TEXT NOT NULL UNIQUE, plan_id TEXT NOT NULL, created_at DATETIME NOT NULL)`,
		`CREATE TABLE users (id TEXT PRIMARY KEY, email TEXT NOT NULL UNIQUE, display_name TEXT, auth_type TEXT NOT NULL, status TEXT NOT NULL, created_at DATETIME NOT NULL)`,
		`CREATE TABLE memberships (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, user_id TEXT NOT NULL, created_at DATETIME NOT NULL)`,
		`CREATE TABLE grants (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, user_id TEXT NOT NULL, role TEXT NOT NULL, scope_type TEXT NOT NULL, scope_id TEXT NOT NULL, granted_by TEXT NOT NULL, created_at DATETIME NOT NULL)`,
		`CREATE TABLE platform_admins (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, email TEXT NOT NULL, canonical_role TEXT NOT NULL, role_label TEXT NOT NULL, alias_of TEXT NOT NULL, status TEXT NOT NULL, note TEXT NOT NULL, last_active_at DATETIME NOT NULL, created_by TEXT NOT NULL, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`CREATE TABLE user_password_credentials (user_id TEXT PRIMARY KEY, username TEXT, password_hash TEXT NOT NULL, must_change_password INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`CREATE TABLE casbin_rule (id INTEGER PRIMARY KEY AUTOINCREMENT, ptype TEXT NOT NULL, v0 TEXT, v1 TEXT, v2 TEXT, v3 TEXT, v4 TEXT, v5 TEXT)`,
	} {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			t.Fatalf("exec ddl: %v", err)
		}
	}

	sec := corefakes.NewMemorySecrets()
	const bootPW = "FreshCloudDeployAdmin!2026"
	if err := sec.Put(ctx, "gsm:hugo-admin-password", bootPW); err != nil {
		t.Fatalf("sec.Put: %v", err)
	}

	// Local env must be a no-op.
	changedLocal, err := seed.EnsureBootstrapAdminOnStartup(ctx, db, false, seed.RunOptions{
		Env:     "local",
		Secrets: sec,
	})
	if err != nil || changedLocal {
		t.Fatalf("local EnsureBootstrapAdminOnStartup = (%v, %v), want (false, nil)", changedLocal, err)
	}

	// Placeholder password must be ignored (no-op).
	changedPlaceholder, err := seed.EnsureBootstrapAdminOnStartup(ctx, db, false, seed.RunOptions{
		Env: "dev",
		LookupEnv: func(k string) (string, bool) {
			if k == "HUGO_BOOTSTRAP_ADMIN_PASSWORD" {
				return "__GENERATE__", true
			}
			return "", false
		},
	})
	if err != nil || changedPlaceholder {
		t.Fatalf("placeholder EnsureBootstrapAdminOnStartup = (%v, %v), want (false, nil)", changedPlaceholder, err)
	}

	// Cloud env provisions bootstrap admin + Argon2id hash + Casbin operator binding on first startup.
	cloudOpts := seed.RunOptions{
		Env:     "dev",
		Secrets: sec,
	}
	changed1, err := seed.EnsureBootstrapAdminOnStartup(ctx, db, false, cloudOpts)
	if err != nil || !changed1 {
		t.Fatalf("first cloud EnsureBootstrapAdminOnStartup = (%v, %v), want (true, nil)", changed1, err)
	}

	var storedHash string
	if err := db.QueryRowContext(ctx, "SELECT password_hash FROM user_password_credentials WHERE user_id = ?", seed.BootstrapAdminUserID).Scan(&storedHash); err != nil {
		t.Fatalf("read bootstrap credential: %v", err)
	}
	if ok, err := passwordauth.VerifyPassword(bootPW, storedHash); err != nil || !ok {
		t.Fatalf("VerifyPassword = (%v, %v), want (true, nil)", ok, err)
	}

	var opRuleCount int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM casbin_rule WHERE ptype='g' AND v0=? AND v1='role:operator' AND v2='*'", "user:"+seed.BootstrapAdminUserID).Scan(&opRuleCount); err != nil {
		t.Fatalf("query casbin_rule: %v", err)
	}
	if opRuleCount != 1 {
		t.Fatalf("casbin operator binding count = %d, want 1", opRuleCount)
	}

	var pRuleCount int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM casbin_rule WHERE ptype='p'").Scan(&pRuleCount); err != nil {
		t.Fatalf("query casbin_rule p rows: %v", err)
	}
	if pRuleCount == 0 {
		t.Fatalf("expected baseline Casbin policy p rows to be loaded on fresh cloud startup, got 0")
	}

	// Second startup run is strictly idempotent (`changed == false`).
	changed2, err := seed.EnsureBootstrapAdminOnStartup(ctx, db, false, cloudOpts)
	if err != nil || changed2 {
		t.Fatalf("second cloud EnsureBootstrapAdminOnStartup = (%v, %v), want (false, nil)", changed2, err)
	}
}

func TestAC3_BootstrapSecretPrecedenceMatchesCredsScript(t *testing.T) {
	ctx := context.Background()
	sec := corefakes.NewMemorySecrets()
	if err := sec.Put(ctx, "gsm:hugo-admin-password", "LegacyAdminPass!2026"); err != nil {
		t.Fatalf("sec.Put legacy: %v", err)
	}
	if err := sec.Put(ctx, "gsm:hugo-bootstrap-admin-password", "PrimaryBootstrapPass!2026"); err != nil {
		t.Fatalf("sec.Put primary: %v", err)
	}

	got := seed.ResolveBootstrapAdminPassword(ctx, seed.RunOptions{Env: "dev", Secrets: sec})
	if got != "PrimaryBootstrapPass!2026" {
		t.Fatalf("ResolveBootstrapAdminPassword = %q, want hugo-bootstrap-admin-password precedence", got)
	}

	// Placeholder primary falls back cleanly to legacy hugo-admin-password.
	for _, placeholder := range []string{"__GENERATE__", "changeme", "placeholder", "replace-me", "todo"} {
		if err := sec.Put(ctx, "gsm:hugo-bootstrap-admin-password", placeholder); err != nil {
			t.Fatalf("sec.Put placeholder %q: %v", placeholder, err)
		}
		gotFallback := seed.ResolveBootstrapAdminPassword(ctx, seed.RunOptions{Env: "dev", Secrets: sec})
		if gotFallback != "LegacyAdminPass!2026" {
			t.Fatalf("ResolveBootstrapAdminPassword(%q) = %q, want legacy password", placeholder, gotFallback)
		}
	}

	// Unresolved secret references (`gsm:`, `env:`, `keychain:`) must never be
	// accepted as literal passwords; valid refs resolve via Secrets when available
	// and otherwise fall through cleanly.
	for _, ref := range []string{"gsm:missing-secret", "env:HUGO_BOOTSTRAP_ADMIN_PASSWORD", "keychain:admin/pw"} {
		gotRefFallback := seed.ResolveBootstrapAdminPassword(ctx, seed.RunOptions{
			LookupEnv: func(k string) (string, bool) {
				if k == "HUGO_BOOTSTRAP_ADMIN_PASSWORD" {
					return ref, true
				}
				return "", false
			},
			Secrets: sec,
		})
		if gotRefFallback != "LegacyAdminPass!2026" {
			t.Fatalf("ResolveBootstrapAdminPassword(env=%q) = %q, want legacy fallback (not literal ref)", ref, gotRefFallback)
		}
		gotRefNil := seed.ResolveBootstrapAdminPassword(ctx, seed.RunOptions{
			LookupEnv: func(k string) (string, bool) {
				if k == "HUGO_BOOTSTRAP_ADMIN_PASSWORD" {
					return ref, true
				}
				return "", false
			},
		})
		if gotRefNil != "" {
			t.Fatalf("ResolveBootstrapAdminPassword(env=%q, nil secrets) = %q, want empty", ref, gotRefNil)
		}
	}
}

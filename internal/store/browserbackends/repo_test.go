package browserbackends_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/browser/conformance"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J00000000000000000GLOBEX"
	botAtlas   = "01J000000000000000000ATLAS"
	botScout   = "01J000000000000000000SCOUT"
	botGlobex  = "01J00000000000000000GBOT01"
	compAcme   = "01J00000000000000000COMP01"
	signInAcme = "01J00000000000000000SIGN01"
	signInGlob = "01J00000000000000000SIGN02"
)

type mapSecrets map[string]string

func (m mapSecrets) Get(_ context.Context, ref string) (string, error) {
	v, ok := m[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m mapSecrets) Put(_ context.Context, ref string, value string) error {
	m[ref] = value
	return nil
}

func newTestCipher(t *testing.T) *browserbackends.EnvelopeAADCipher {
	t.Helper()
	hexKEK := hex.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	wrapper, err := browserbackends.NewSecretKMSWrapper(
		mapSecrets{browserbackends.DefaultKMSKeySecretRef: hexKEK},
		"",
	)
	if err != nil {
		t.Fatalf("NewSecretKMSWrapper: %v", err)
	}
	c, err := browserbackends.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	return c
}

func openSQLiteTestStore(t *testing.T, opts ...browserbackends.StoreOption) (*browserbackends.Store, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "bot.db")

	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("bot migrate.Up: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("runner.Close: %v", err)
	}

	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	store, err := browserbackends.OpenSQLDB(sqlDB, browserbackends.DialectSQLite, opts...)
	if err != nil {
		t.Fatalf("OpenSQLDB(sqlite): %v", err)
	}
	seedSQLiteParents(t, sqlDB)
	return store, sqlDB
}

func seedSQLiteParents(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339)

	for _, b := range []struct {
		id   string
		acct string
		name string
	}{
		{botAtlas, acctAcme, "atlas"},
		{botScout, acctAcme, "scout"},
		{botGlobex, acctGlobex, "globex-bot"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
			 VALUES (?, ?, ?, 'help', '["claude"]', 'local', 'ask', 1, 1, ?)`,
			b.id, b.acct, b.name, now,
		); err != nil {
			t.Fatalf("seed bot %s: %v", b.id, err)
		}
	}

	for _, s := range []struct {
		id   string
		acct string
		bot  string
		site string
	}{
		{signInAcme, acctAcme, botAtlas, "https://strict-partner.test"},
		{signInGlob, acctGlobex, botGlobex, "https://globex-partner.test"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO sign_in_requests (id, account_id, bot_id, computer_id, site, status, created_at)
			 VALUES (?, ?, ?, ?, ?, 'open', ?)`,
			s.id, s.acct, s.bot, compAcme, s.site, now,
		); err != nil {
			t.Fatalf("seed sign_in_request %s: %v", s.id, err)
		}
	}
}

func seedPostgresParents(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	for _, a := range []struct {
		id   string
		name string
		slug string
	}{
		{acctAcme, "Acme", "acme"},
		{acctGlobex, "Globex", "globex"},
		{"acct-acme", "Conformance Acme", "conf-acme"},
		{"acct-globex", "Conformance Globex", "conf-globex"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES ($1, $2, $3, 'pro', $4) ON CONFLICT (id) DO NOTHING`,
			a.id, a.name, a.slug, now,
		); err != nil {
			t.Fatalf("seed pg account %s: %v", a.id, err)
		}
	}

	for _, b := range []struct {
		id   string
		acct string
		name string
	}{
		{botAtlas, acctAcme, "atlas"},
		{botScout, acctAcme, "scout"},
		{botGlobex, acctGlobex, "globex-bot"},
		{"bot-atlas", "acct-acme", "atlas"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
			 VALUES ($1, $2, $3, 'help', '["claude"]'::jsonb, 'local', 'ask', true, 1, $4) ON CONFLICT (id) DO NOTHING`,
			b.id, b.acct, b.name, now,
		); err != nil {
			t.Fatalf("seed pg bot %s: %v", b.id, err)
		}
	}

	for _, s := range []struct {
		id   string
		acct string
		bot  string
		site string
	}{
		{signInAcme, acctAcme, botAtlas, "https://strict-partner.test"},
		{signInGlob, acctGlobex, botGlobex, "https://globex-partner.test"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO sign_in_requests (id, account_id, bot_id, computer_id, site, status, created_at)
			 VALUES ($1, $2, $3, $4, $5, 'open', $6) ON CONFLICT (id) DO NOTHING`,
			s.id, s.acct, s.bot, compAcme, s.site, now,
		); err != nil {
			t.Fatalf("seed pg sign_in_request %s: %v", s.id, err)
		}
	}
}

func extractGooseUpSQL(t *testing.T, raw string) string {
	t.Helper()
	const upMarker = "-- +goose Up"
	const downMarker = "-- +goose Down"
	start := strings.Index(raw, upMarker)
	if start < 0 {
		t.Fatalf("migration missing %q", upMarker)
	}
	body := raw[start+len(upMarker):]
	if end := strings.Index(body, downMarker); end >= 0 {
		body = body[:end]
	}
	return strings.TrimSpace(body)
}

func TestAC1_MigrationsIdempotentAndRLS(t *testing.T) {
	ctx := context.Background()

	t.Run("bot_sqlite_0003_idempotent_with_defaults", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "ac1-bot.db")
		runner, err := migrate.OpenBot(ctx, dbPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		defer runner.Close()

		first, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first Up: %v", err)
		}
		if first.CurrentVersion < 3 || first.Pending != 0 {
			t.Fatalf("first Up = %+v, want current>=3 pending=0", first)
		}
		found0003 := false
		for _, m := range first.Applied {
			if m.Version == 3 && m.Name == "0003_browser_backends.sql" {
				found0003 = true
			}
		}
		if !found0003 {
			t.Fatalf("first Up did not apply 0003_browser_backends.sql: %+v", first.Applied)
		}

		// Second Up must be a safe 0-applied no-op.
		second, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second Up: %v", err)
		}
		if len(second.Applied) != 0 || second.Pending != 0 || second.CurrentVersion != first.CurrentVersion {
			t.Fatalf("second Up = %+v, want 0 applied and version %d", second, first.CurrentVersion)
		}

		sqlDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		defer sqlDB.Close()

		for _, tbl := range []string{
			"browser_backends",
			"browser_routing_policies",
			"browser_routing_rules",
			"browser_sessions",
		} {
			var name string
			if err := sqlDB.QueryRowContext(ctx,
				"SELECT name FROM sqlite_master WHERE type='table' AND name=?", tbl,
			).Scan(&name); err != nil {
				t.Fatalf("expected table %q in SQLite: %v", tbl, err)
			}
		}

		// Verify additive sign_in_requests columns and defaults.
		now := time.Now().UTC().Format(time.RFC3339)
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO sign_in_requests (id, account_id, bot_id, computer_id, site, status, created_at)
			 VALUES (?, ?, ?, ?, 'https://example.test', 'open', ?)`,
			signInAcme, acctAcme, botAtlas, compAcme, now,
		); err != nil {
			t.Fatalf("insert sign_in_requests default check: %v", err)
		}
		var handoffMode, backendKind string
		var liveViewEnc []byte
		var liveViewExp sql.NullString
		if err := sqlDB.QueryRowContext(ctx,
			`SELECT handoff_mode, backend_kind, live_view_url_enc, live_view_expires_at FROM sign_in_requests WHERE id = ?`,
			signInAcme,
		).Scan(&handoffMode, &backendKind, &liveViewEnc, &liveViewExp); err != nil {
			t.Fatalf("select additive sign_in_requests columns: %v", err)
		}
		if handoffMode != string(ports.LiveViewModeBoxScreencast) || backendKind != string(ports.BrowserBackendBoxChromeDP) {
			t.Fatalf("sign_in_requests defaults = (%q, %q), want (box_screencast, box-chromedp)", handoffMode, backendKind)
		}
		if len(liveViewEnc) != 0 || liveViewExp.Valid {
			t.Fatalf("expected NULL live_view_url_enc/expires_at by default, got len=%d exp=%+v", len(liveViewEnc), liveViewExp)
		}
	})

	t.Run("embedded_0010_postgres_sql_declares_rls_and_check_constraints", func(t *testing.T) {
		rawBytes, err := fs.ReadFile(db.CloudMigrations(), "0010_browser_backends.sql")
		if err != nil {
			t.Fatalf("ReadFile 0010_browser_backends.sql: %v", err)
		}
		upSQL := extractGooseUpSQL(t, string(rawBytes))
		for _, want := range []string{
			"CREATE TABLE IF NOT EXISTS browser_backends",
			"ALTER TABLE browser_backends ENABLE ROW LEVEL SECURITY",
			"CREATE TABLE IF NOT EXISTS browser_routing_policies",
			"ALTER TABLE browser_routing_policies ENABLE ROW LEVEL SECURITY",
			"CREATE TABLE IF NOT EXISTS browser_routing_rules",
			"ALTER TABLE browser_routing_rules ENABLE ROW LEVEL SECURITY",
			"CREATE TABLE IF NOT EXISTS browser_sessions",
			"ALTER TABLE browser_sessions ENABLE ROW LEVEL SECURITY",
			"ALTER TABLE sign_in_requests ADD COLUMN IF NOT EXISTS handoff_mode",
			"ALTER TABLE sign_in_requests ADD COLUMN IF NOT EXISTS backend_kind",
			"ALTER TABLE sign_in_requests ADD COLUMN IF NOT EXISTS live_view_url_enc",
			"ALTER TABLE sign_in_requests ADD COLUMN IF NOT EXISTS live_view_expires_at",
			"mode = 'local_only' AND offline_fallback = 'fallback_cloud_stealth'",
		} {
			if !strings.Contains(upSQL, want) {
				t.Errorf("0010_browser_backends.sql missing %q", want)
			}
		}
	})

	if pgTestsEnabled {
		t.Run("cloud_postgres_0010_idempotent_and_rls", func(t *testing.T) {
			_, sqlDB, _ := openPostgresTestStore(t)

			// Re-run Goose Up — must be a 0-applied no-op.
			runner, err := migrate.NewCloud(sqlDB)
			if err != nil {
				t.Fatalf("migrate.NewCloud: %v", err)
			}
			res, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("second cloud Up: %v", err)
			}
			if len(res.Applied) != 0 || res.Pending != 0 || res.CurrentVersion < 10 {
				t.Fatalf("second cloud Up = %+v, want 0 applied, 0 pending, current>=10", res)
			}

			// Re-execute raw 0010_browser_backends.sql Up DDL directly to verify SQL-level idempotency.
			rawBytes, err := fs.ReadFile(db.CloudMigrations(), "0010_browser_backends.sql")
			if err != nil {
				t.Fatalf("ReadFile 0010_browser_backends.sql: %v", err)
			}
			if _, err := sqlDB.ExecContext(ctx, extractGooseUpSQL(t, string(rawBytes))); err != nil {
				t.Fatalf("re-exec raw 0010_browser_backends.sql failed: %v", err)
			}

			// Verify RLS is enabled on all 4 new tenant tables and sign_in_requests.
			for _, tbl := range []string{
				"browser_backends",
				"browser_routing_policies",
				"browser_routing_rules",
				"browser_sessions",
				"sign_in_requests",
			} {
				var rls bool
				if err := sqlDB.QueryRowContext(ctx,
					`SELECT c.relrowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
					 WHERE n.nspname = 'public' AND c.relname = $1 AND c.relkind = 'r'`,
					tbl,
				).Scan(&rls); err != nil {
					t.Fatalf("query relrowsecurity(%s): %v", tbl, err)
				}
				if !rls {
					t.Errorf("Postgres table %q has relrowsecurity=false, want true", tbl)
				}
			}
		})
	}
}

func TestAC2_LocalOnlyCheckConstraint(t *testing.T) {
	ctx := context.Background()

	runCheck := func(t *testing.T, store *browserbackends.Store, sqlDB *sql.DB, isPostgres bool) {
		acmeCtx := ports.WithAccount(ctx, acctAcme)
		now := time.Now().UTC()

		// 1. Repository rejects local_only + fallback_cloud_stealth on policy and rules.
		if err := store.Routing().PutOrgPolicy(acmeCtx, ports.BrowserRoutingPolicy{
			ID:              browserbackends.NewULID(),
			Mode:            ports.BrowserRoutingModeLocalOnly,
			OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
			SnapshotFirst:   true,
			ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		}, 0); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("PutOrgPolicy(local_only+fallback_cloud_stealth) err = %v, want ErrInvalidInput", err)
		}

		polID := browserbackends.NewULID()
		if err := store.Routing().PutOrgPolicy(acmeCtx, ports.BrowserRoutingPolicy{
			ID:              polID,
			Mode:            ports.BrowserRoutingModeAuto,
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
			SnapshotFirst:   true,
			ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		}, 0); err != nil {
			t.Fatalf("PutOrgPolicy(valid): %v", err)
		}

		if err := store.Routing().ReplaceRules(acmeCtx, polID, []ports.BrowserRoutingRule{
			{
				ID:              browserbackends.NewULID(),
				Priority:        10,
				DomainPattern:   "*.corp.acme.test",
				Mode:            ports.BrowserRoutingModeLocalOnly,
				OfflineFallback: ports.BrowserOfflineFallbackCloudStealth,
			},
		}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("ReplaceRules(local_only+fallback_cloud_stealth) err = %v, want ErrInvalidInput", err)
		}

		// 2. Direct SQL INSERT into browser_routing_rules MUST fail via CHECK constraint.
		var ruleInsertSQL, policyInsertSQL string
		if isPostgres {
			ruleInsertSQL = `INSERT INTO browser_routing_rules
				(id, account_id, policy_id, priority, domain_pattern, mode, backend_order, offline_fallback, sticky_proxy, persistent_context, locked, created_at)
				VALUES ($1, $2, $3, 1, '*.corp.acme.test', 'local_only', '[]'::jsonb, 'fallback_cloud_stealth', false, false, true, $4)`
			policyInsertSQL = `INSERT INTO browser_routing_policies
				(id, account_id, bot_id, mode, backend_order, offline_fallback, snapshot_first, screenshot_mode, version, updated_at)
				VALUES ($1, $2, $3, 'local_only', '[]'::jsonb, 'fallback_cloud_stealth', true, 'on_demand', 1, $4)`
		} else {
			ruleInsertSQL = `INSERT INTO browser_routing_rules
				(id, account_id, policy_id, priority, domain_pattern, mode, backend_order, offline_fallback, sticky_proxy, persistent_context, locked, created_at)
				VALUES (?, ?, ?, 1, '*.corp.acme.test', 'local_only', '[]', 'fallback_cloud_stealth', 0, 0, 1, ?)`
			policyInsertSQL = `INSERT INTO browser_routing_policies
				(id, account_id, bot_id, mode, backend_order, offline_fallback, snapshot_first, screenshot_mode, version, updated_at)
				VALUES (?, ?, ?, 'local_only', '[]', 'fallback_cloud_stealth', 1, 'on_demand', 1, ?)`
		}

		if _, err := sqlDB.ExecContext(ctx, ruleInsertSQL, browserbackends.NewULID(), acctAcme, polID, now); err == nil {
			t.Fatal("raw SQL insert into browser_routing_rules with local_only + fallback_cloud_stealth succeeded, want CHECK constraint error")
		}
		if _, err := sqlDB.ExecContext(ctx, policyInsertSQL, browserbackends.NewULID(), acctAcme, botAtlas, now); err == nil {
			t.Fatal("raw SQL insert into browser_routing_policies with local_only + fallback_cloud_stealth succeeded, want CHECK constraint error")
		}

		// 3. Valid local_only + queue_and_notify rule succeeds.
		if err := store.Routing().ReplaceRules(acmeCtx, polID, []ports.BrowserRoutingRule{
			{
				ID:              browserbackends.NewULID(),
				Priority:        10,
				DomainPattern:   "*.corp.acme.test",
				Mode:            ports.BrowserRoutingModeLocalOnly,
				BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightPersistentMCP},
				OfflineFallback: ports.BrowserOfflineQueueAndNotify,
				Locked:          true,
			},
		}); err != nil {
			t.Fatalf("ReplaceRules(valid local_only+queue_and_notify): %v", err)
		}
	}

	t.Run("sqlite", func(t *testing.T) {
		store, sqlDB := openSQLiteTestStore(t)
		runCheck(t, store, sqlDB, false)
	})

	if pgTestsEnabled {
		t.Run("postgres", func(t *testing.T) {
			store, sqlDB, _ := openPostgresTestStore(t)
			seedPostgresParents(t, sqlDB)
			runCheck(t, store, sqlDB, true)
		})
	}
}

func TestAC3_TenantIsolationAndKMSEnvelopeEncryption(t *testing.T) {
	ctx := context.Background()

	runSuite := func(t *testing.T, newStore func(t *testing.T, opts ...browserbackends.StoreOption) (*browserbackends.Store, *sql.DB)) {
		// 1. Official pkg/ports/browser/conformance repository suites.
		t.Run("conformance_backend_config_repo", func(t *testing.T) {
			conformance.RunBackendConfigRepoSuite(t, func(t *testing.T) ports.BrowserBackendConfigRepo {
				st, _ := newStore(t)
				return st.Backends()
			})
		})

		t.Run("conformance_routing_repo", func(t *testing.T) {
			conformance.RunRoutingRepoSuite(t, func(t *testing.T) ports.BrowserRoutingRepo {
				st, _ := newStore(t)
				return st.Routing()
			})
		})

		// 2. Cross-tenant isolation, KMS envelope encryption, and zero plaintext/secret leakage.
		t.Run("cross_tenant_and_kms_encryption", func(t *testing.T) {
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
			cipher := newTestCipher(t)
			st, sqlDB := newStore(t, browserbackends.WithCipher(cipher), browserbackends.WithLogger(logger))

			acmeCtx := ports.WithAccount(ctx, acctAcme)
			globexCtx := ports.WithAccount(ctx, acctGlobex)

			backendID := browserbackends.NewULID()
			cfg := ports.BrowserBackendConfig{
				ID:               backendID,
				Name:             "Acme Browserbase",
				Kind:             ports.BrowserBackendBrowserbaseMCP,
				RunsOn:           ports.BrowserRunsOnGateway,
				Enabled:          true,
				EndpointURL:      "https://mcp.browserbase.example/v1",
				Config:           map[string]any{"sticky_proxy": true, "proxy_country": "US"},
				CredentialSource: ports.BrowserCredentialBYOK,
				Health:           ports.BrowserHealthHealthy,
			}
			if err := st.Backends().PutIfVersion(acmeCtx, cfg, 0); err != nil {
				t.Fatalf("PutIfVersion(acme): %v", err)
			}

			// Encrypt a BYOK API key via KMS_KEY_TOKENS envelope encryption.
			const apiKeyPlaintext = "bb_live_super_secret_key_987654321"
			if err := st.Backends().SetSecretPlaintext(acmeCtx, backendID, []byte(apiKeyPlaintext)); err != nil {
				t.Fatalf("SetSecretPlaintext: %v", err)
			}

			// Raw DB column must be opaque ciphertext, never plaintext.
			var rawEnc []byte
			queryRaw := "SELECT secret_enc FROM browser_backends WHERE id = ?"
			if st.Dialect() == browserbackends.DialectPostgres {
				queryRaw = "SELECT secret_enc FROM browser_backends WHERE id = $1"
			}
			if err := sqlDB.QueryRowContext(ctx, queryRaw, backendID).Scan(&rawEnc); err != nil {
				t.Fatalf("query raw secret_enc: %v", err)
			}
			if len(rawEnc) == 0 || bytes.Contains(rawEnc, []byte(apiKeyPlaintext)) {
				t.Fatalf("secret_enc is empty or contains plaintext secret")
			}

			// Standard DTO reads expose HasSecret=true and never contain plaintext or ciphertext.
			got, err := st.Backends().Get(acmeCtx, backendID)
			if err != nil {
				t.Fatalf("Get(acme): %v", err)
			}
			if !got.HasSecret {
				t.Fatalf("Get(acme).HasSecret = false, want true")
			}
			dtoJSON, _ := json.Marshal(got)
			if strings.Contains(string(dtoJSON), apiKeyPlaintext) {
				t.Fatalf("DTO JSON leaked plaintext secret: %s", dtoJSON)
			}

			// Plaintext decrypt works for owning account.
			decrypted, err := st.Backends().GetSecretPlaintext(acmeCtx, backendID)
			if err != nil {
				t.Fatalf("GetSecretPlaintext(acme): %v", err)
			}
			if string(decrypted) != apiKeyPlaintext {
				t.Fatalf("GetSecretPlaintext = %q, want %q", decrypted, apiKeyPlaintext)
			}

			// Cross-tenant reads, mutations, deletes, and secret accesses fail closed with ErrNotFound / ErrConflict.
			if _, err := st.Backends().Get(globexCtx, backendID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("Get(globex) err = %v, want ErrNotFound", err)
			}
			if _, err := st.Backends().GetEncryptedSecret(globexCtx, backendID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("GetEncryptedSecret(globex) err = %v, want ErrNotFound", err)
			}
			if _, err := st.Backends().GetSecretPlaintext(globexCtx, backendID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("GetSecretPlaintext(globex) err = %v, want ErrNotFound", err)
			}
			if err := st.Backends().SetEncryptedSecret(globexCtx, backendID, []byte("evil")); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("SetEncryptedSecret(globex) err = %v, want ErrNotFound", err)
			}
			if err := st.Backends().Delete(globexCtx, backendID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("Delete(globex) err = %v, want ErrNotFound", err)
			}
			if err := st.Backends().Put(globexCtx, cfg); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("Put(globex colliding ID) err = %v, want ErrConflict", err)
			}
			if err := st.Backends().PutIfVersion(globexCtx, cfg, 1); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("PutIfVersion(globex colliding ID) err = %v, want ErrConflict", err)
			}

			// AAD prevents cross-tenant or cross-record ciphertext replay even if someone copies secret_enc.
			if _, err := cipher.Open(ctx, acctGlobex, "browser_backends.secret_enc:"+backendID, rawEnc); err == nil {
				t.Fatal("cipher.Open with wrong accountID succeeded, want AAD auth failure")
			}
			if _, err := cipher.Open(ctx, acctAcme, "browser_backends.secret_enc:other-id", rawEnc); err == nil {
				t.Fatal("cipher.Open with wrong purpose succeeded, want AAD auth failure")
			}

			// Routing policy & rules cross-tenant isolation.
			orgPolID := browserbackends.NewULID()
			if err := st.Routing().PutOrgPolicy(acmeCtx, ports.BrowserRoutingPolicy{
				ID:              orgPolID,
				Mode:            ports.BrowserRoutingModeAuto,
				OfflineFallback: ports.BrowserOfflineQueueAndNotify,
				SnapshotFirst:   true,
				ScreenshotMode:  ports.BrowserScreenshotOnDemand,
			}, 0); err != nil {
				t.Fatalf("PutOrgPolicy(acme): %v", err)
			}
			if _, err := st.Routing().GetOrgPolicy(globexCtx); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("GetOrgPolicy(globex) err = %v, want ErrNotFound", err)
			}
			if err := st.Routing().PutOrgPolicy(globexCtx, ports.BrowserRoutingPolicy{
				ID:              orgPolID,
				Mode:            ports.BrowserRoutingModeAuto,
				OfflineFallback: ports.BrowserOfflineQueueAndNotify,
				SnapshotFirst:   true,
			}, 0); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("PutOrgPolicy(globex colliding ID) err = %v, want ErrConflict", err)
			}
			if _, err := st.Routing().ListRules(globexCtx, orgPolID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("ListRules(globex) err = %v, want ErrNotFound", err)
			}
			if err := st.Routing().ReplaceRules(globexCtx, orgPolID, nil); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("ReplaceRules(globex) err = %v, want ErrNotFound", err)
			}
			// Cross-tenant bot policy creation must fail closed (globex cannot attach policy to acme's botAtlas).
			if err := st.Routing().PutBotPolicy(globexCtx, ports.BrowserRoutingPolicy{
				BotID:           botAtlas,
				Mode:            ports.BrowserRoutingModeCloudStateless,
				OfflineFallback: ports.BrowserOfflineQueueAndNotify,
				SnapshotFirst:   true,
			}, 0); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("PutBotPolicy(globex on acme bot) err = %v, want ErrNotFound", err)
			}

			// Sign-in Live View KMS encryption and cross-tenant isolation.
			const signedLiveViewURL = "https://live.browserbase.example/session/signed-tok-xyz123"
			expiresAt := time.Now().UTC().Add(10 * time.Minute).Truncate(time.Microsecond)
			if err := st.SignInLiveViews().SetLiveViewHandoff(acmeCtx, signInAcme, ports.LiveViewHandoff{
				Mode:        ports.LiveViewModeProviderLiveView,
				URL:         signedLiveViewURL,
				ExpiresAt:   expiresAt,
				BackendKind: ports.BrowserBackendBrowserbaseMCP,
			}); err != nil {
				t.Fatalf("SetLiveViewHandoff(acme): %v", err)
			}

			// Metadata-only read (decryptURL=false) must NOT expose signed URL.
			metaOnly, err := st.SignInLiveViews().GetLiveViewHandoff(acmeCtx, signInAcme, false)
			if err != nil {
				t.Fatalf("GetLiveViewHandoff(meta): %v", err)
			}
			if metaOnly.URL != "" || metaOnly.Mode != ports.LiveViewModeProviderLiveView || metaOnly.BackendKind != ports.BrowserBackendBrowserbaseMCP {
				t.Fatalf("metaOnly = %+v, want empty URL and provider_live_view/browserbase-mcp", metaOnly)
			}
			if !metaOnly.ExpiresAt.Equal(expiresAt) {
				t.Fatalf("metaOnly.ExpiresAt = %v, want %v", metaOnly.ExpiresAt, expiresAt)
			}

			// Authenticated takeover read (decryptURL=true) returns decrypted signed URL.
			takeover, err := st.SignInLiveViews().GetLiveViewHandoff(acmeCtx, signInAcme, true)
			if err != nil {
				t.Fatalf("GetLiveViewHandoff(decrypt): %v", err)
			}
			if takeover.URL != signedLiveViewURL {
				t.Fatalf("takeover.URL = %q, want %q", takeover.URL, signedLiveViewURL)
			}

			// Cross-tenant Live View access returns ErrNotFound.
			if _, err := st.SignInLiveViews().GetLiveViewHandoff(globexCtx, signInAcme, true); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("GetLiveViewHandoff(globex) err = %v, want ErrNotFound", err)
			}
			if err := st.SignInLiveViews().SetLiveViewHandoff(globexCtx, signInAcme, ports.LiveViewHandoff{
				Mode:        ports.LiveViewModeBoxScreencast,
				BackendKind: ports.BrowserBackendBoxChromeDP,
			}); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("SetLiveViewHandoff(globex) err = %v, want ErrNotFound", err)
			}

			// Raw DB column live_view_url_enc must never hold plaintext signed URL.
			var rawLiveEnc []byte
			queryLive := "SELECT live_view_url_enc FROM sign_in_requests WHERE id = ?"
			if st.Dialect() == browserbackends.DialectPostgres {
				queryLive = "SELECT live_view_url_enc FROM sign_in_requests WHERE id = $1"
			}
			if err := sqlDB.QueryRowContext(ctx, queryLive, signInAcme).Scan(&rawLiveEnc); err != nil {
				t.Fatalf("query raw live_view_url_enc: %v", err)
			}
			if len(rawLiveEnc) == 0 || bytes.Contains(rawLiveEnc, []byte(signedLiveViewURL)) {
				t.Fatalf("live_view_url_enc is empty or contains plaintext URL")
			}

			// Structured logs and LogValue redaction must never emit plaintext secrets or signed URLs.
			logger.InfoContext(ctx, "audit_record_redaction",
				slog.Any("backend", browserbackends.BrowserBackendRecord{ID: backendID, SecretEnc: []byte(apiKeyPlaintext)}),
				slog.Any("live_view", browserbackends.SignInLiveViewRecord{ID: signInAcme, LiveViewURLEnc: []byte(signedLiveViewURL)}),
			)
			logs := logBuf.String()
			if strings.Contains(logs, apiKeyPlaintext) {
				t.Fatalf("logs leaked API key plaintext: %s", logs)
			}
			if strings.Contains(logs, signedLiveViewURL) {
				t.Fatalf("logs leaked signed Live View URL: %s", logs)
			}
		})
	}

	t.Run("sqlite", func(t *testing.T) {
		runSuite(t, openSQLiteTestStore)
	})

	if pgTestsEnabled {
		t.Run("postgres", func(t *testing.T) {
			runSuite(t, func(t *testing.T, opts ...browserbackends.StoreOption) (*browserbackends.Store, *sql.DB) {
				st, sqlDB, _ := openPostgresTestStore(t, opts...)
				seedPostgresParents(t, sqlDB)
				return st, sqlDB
			})
		})
	}
}

func TestAC4_TransactionsSessionsFiltersAndDialectContracts(t *testing.T) {
	ctx := context.Background()

	t.Run("backends_crud_cas_filters_pagination_and_secret_preservation", func(t *testing.T) {
		st, _ := openSQLiteTestStore(t, browserbackends.WithCipher(newTestCipher(t)))
		acmeCtx := ports.WithAccount(ctx, acctAcme)

		b1 := ports.BrowserBackendConfig{
			ID:               browserbackends.NewULID(),
			Name:             "Playwright Stateless",
			Kind:             ports.BrowserBackendPlaywrightMCP,
			RunsOn:           ports.BrowserRunsOnComputer,
			Enabled:          true,
			Config:           map[string]any{"snapshot_first": true},
			CredentialSource: ports.BrowserCredentialNone,
			Health:           ports.BrowserHealthHealthy,
		}
		b2 := ports.BrowserBackendConfig{
			ID:               browserbackends.NewULID(),
			Name:             "Browserbase Cloud",
			Kind:             ports.BrowserBackendBrowserbaseMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			CredentialSource: ports.BrowserCredentialBYOK,
			Health:           ports.BrowserHealthDegraded,
		}
		b3 := ports.BrowserBackendConfig{
			ID:               browserbackends.NewULID(),
			Name:             "DevTools Local",
			Kind:             ports.BrowserBackendChromeDevToolsMCP,
			RunsOn:           ports.BrowserRunsOnHost,
			Enabled:          false,
			EndpointURL:      "http://127.0.0.1:9222",
			CredentialSource: ports.BrowserCredentialNone,
			Health:           ports.BrowserHealthDisabled,
		}
		for _, item := range []ports.BrowserBackendConfig{b1, b2, b3} {
			if err := st.Backends().PutIfVersion(acmeCtx, item, 0); err != nil {
				t.Fatalf("PutIfVersion(%s): %v", item.Name, err)
			}
		}

		// Attach secret to b2, then update b2 with Enabled=false via PutIfVersion(v1) -> secret must be preserved!
		if err := st.Backends().SetSecretPlaintext(acmeCtx, b2.ID, []byte("keep-me-secret")); err != nil {
			t.Fatalf("SetSecretPlaintext: %v", err)
		}
		b2Updated := b2
		b2Updated.Enabled = false
		b2Updated.Health = ports.BrowserHealthUnhealthy
		if err := st.Backends().PutIfVersion(acmeCtx, b2Updated, 1); err != nil {
			t.Fatalf("PutIfVersion(v1->v2): %v", err)
		}
		gotB2, err := st.Backends().Get(acmeCtx, b2.ID)
		if err != nil {
			t.Fatalf("Get(b2): %v", err)
		}
		if gotB2.Enabled || gotB2.Version != 2 || !gotB2.HasSecret || gotB2.Health != ports.BrowserHealthUnhealthy {
			t.Fatalf("gotB2 = %+v, want enabled=false version=2 hasSecret=true health=unhealthy", gotB2)
		}
		pt, err := st.Backends().GetSecretPlaintext(acmeCtx, b2.ID)
		if err != nil || string(pt) != "keep-me-secret" {
			t.Fatalf("secret after PutIfVersion = (%q, %v), want keep-me-secret", pt, err)
		}

		// Clearing secret sets HasSecret=false.
		if err := st.Backends().SetSecretPlaintext(acmeCtx, b2.ID, nil); err != nil {
			t.Fatalf("clear secret: %v", err)
		}
		gotB2, _ = st.Backends().Get(acmeCtx, b2.ID)
		if gotB2.HasSecret {
			t.Fatalf("HasSecret = true after clearing secret")
		}

		// Cursor pagination (limit 2 + next page).
		page1, err := st.Backends().List(acmeCtx, ports.ListOpts{Limit: 2})
		if err != nil || len(page1.Items) != 2 || page1.NextCursor == "" {
			t.Fatalf("page1 = (%d items, cursor=%q, err=%v), want 2 items + cursor", len(page1.Items), page1.NextCursor, err)
		}
		page2, err := st.Backends().List(acmeCtx, ports.ListOpts{Limit: 2, Cursor: page1.NextCursor})
		if err != nil || len(page2.Items) != 1 || page2.NextCursor != "" {
			t.Fatalf("page2 = (%d items, cursor=%q, err=%v), want 1 item + empty cursor", len(page2.Items), page2.NextCursor, err)
		}

		// Filters and ListByKind.
		filtered, err := st.Backends().List(acmeCtx, ports.ListOpts{
			Filter: map[string]string{"enabled": "true", "runs_on": "computer"},
		})
		if err != nil || len(filtered.Items) != 1 || filtered.Items[0].ID != b1.ID {
			t.Fatalf("filtered = (%+v, %v), want [b1]", filtered.Items, err)
		}
		if _, err := st.Backends().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"unknown": "x"}}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("unsupported filter err = %v, want ErrInvalidInput", err)
		}
		byKind, err := st.Backends().ListByKind(acmeCtx, ports.BrowserBackendChromeDevToolsMCP)
		if err != nil || len(byKind) != 1 || byKind[0].ID != b3.ID {
			t.Fatalf("ListByKind = (%+v, %v), want [b3]", byKind, err)
		}

		// Non-loopback chrome-devtools-mcp is refused.
		badDevTools := b3
		badDevTools.ID = browserbackends.NewULID()
		badDevTools.EndpointURL = "http://0.0.0.0:9222"
		if err := st.Backends().Put(acmeCtx, badDevTools); !errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
			t.Fatalf("Put(non-loopback devtools) err = %v, want ErrNonLoopbackDevToolsRefused", err)
		}
	})

	t.Run("routing_policies_rules_atomic_replace_and_cascade_delete", func(t *testing.T) {
		st, _ := openSQLiteTestStore(t)
		acmeCtx := ports.WithAccount(ctx, acctAcme)

		botPol := ports.BrowserRoutingPolicy{
			ID:              browserbackends.NewULID(),
			BotID:           botAtlas,
			Mode:            ports.BrowserRoutingModeAuto,
			BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightMCP, ports.BrowserBackendBrowserbaseMCP},
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
			SnapshotFirst:   true,
			ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		}
		if err := st.Routing().PutBotPolicy(acmeCtx, botPol, 0); err != nil {
			t.Fatalf("PutBotPolicy(v0): %v", err)
		}
		// Update with SnapshotFirst=false (zero-value boolean) at v1 -> v2.
		botPol.SnapshotFirst = false
		botPol.ScreenshotMode = ports.BrowserScreenshotDisabled
		if err := st.Routing().PutBotPolicy(acmeCtx, botPol, 1); err != nil {
			t.Fatalf("PutBotPolicy(v1->v2): %v", err)
		}
		gotPol, err := st.Routing().GetBotPolicy(acmeCtx, botAtlas)
		if err != nil {
			t.Fatalf("GetBotPolicy: %v", err)
		}
		if gotPol.Version != 2 || gotPol.SnapshotFirst || gotPol.ScreenshotMode != ports.BrowserScreenshotDisabled {
			t.Fatalf("gotPol = %+v, want version=2 snapshot_first=false disabled", gotPol)
		}
		wantOrder := []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightMCP, ports.BrowserBackendBrowserbaseMCP}
		if !reflect.DeepEqual(gotPol.BackendOrder, wantOrder) {
			t.Fatalf("BackendOrder = %+v, want %+v", gotPol.BackendOrder, wantOrder)
		}

		// ReplaceRules sorts by priority ASC, id ASC.
		rHigh := ports.BrowserRoutingRule{
			ID:                browserbackends.NewULID(),
			Priority:          20,
			DomainPattern:     "*.strict-partner.test",
			Mode:              ports.BrowserRoutingModeCloudStealth,
			BackendOrder:      []ports.BrowserBackendKind{ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP},
			OfflineFallback:   ports.BrowserOfflineFallbackCloudStealth,
			StickyProxy:       true,
			ProxyCountry:      "US",
			PersistentContext: true,
		}
		rLow := ports.BrowserRoutingRule{
			ID:              browserbackends.NewULID(),
			Priority:        10,
			DomainPattern:   "*.corp.acme.test",
			Mode:            ports.BrowserRoutingModeLocalOnly,
			BackendOrder:    []ports.BrowserBackendKind{ports.BrowserBackendPlaywrightPersistentMCP},
			OfflineFallback: ports.BrowserOfflineQueueAndNotify,
			Locked:          true,
		}
		if err := st.Routing().ReplaceRules(acmeCtx, botPol.ID, []ports.BrowserRoutingRule{rHigh, rLow}); err != nil {
			t.Fatalf("ReplaceRules: %v", err)
		}
		rules, err := st.Routing().ListRules(acmeCtx, botPol.ID)
		if err != nil {
			t.Fatalf("ListRules: %v", err)
		}
		if len(rules) != 2 || rules[0].ID != rLow.ID || rules[1].ID != rHigh.ID {
			t.Fatalf("rules order = %+v, want [rLow, rHigh]", rules)
		}

		// Failed ReplaceRules must leave existing rules intact.
		if err := st.Routing().ReplaceRules(acmeCtx, botPol.ID, []ports.BrowserRoutingRule{
			{ID: browserbackends.NewULID(), Priority: 1, DomainPattern: "10.0.0.0/8", Mode: ports.BrowserRoutingModeAuto, OfflineFallback: ports.BrowserOfflineFallbackCloudStealth},
		}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("ReplaceRules(private IP + cloud fallback) err = %v, want ErrInvalidInput", err)
		}
		afterFailed, _ := st.Routing().ListRules(acmeCtx, botPol.ID)
		if len(afterFailed) != 2 {
			t.Fatalf("existing rules lost after failed ReplaceRules: got %d", len(afterFailed))
		}

		// DeleteBotPolicy removes policy and its rules.
		if err := st.Routing().DeleteBotPolicy(acmeCtx, botAtlas); err != nil {
			t.Fatalf("DeleteBotPolicy: %v", err)
		}
		if _, err := st.Routing().GetBotPolicy(acmeCtx, botAtlas); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("GetBotPolicy after delete err = %v, want ErrNotFound", err)
		}
		if _, err := st.Routing().ListRules(acmeCtx, botPol.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("ListRules after policy delete err = %v, want ErrNotFound", err)
		}
	})

	t.Run("browser_sessions_and_nested_transactions", func(t *testing.T) {
		st, _ := openSQLiteTestStore(t)
		acmeCtx := ports.WithAccount(ctx, acctAcme)
		globexCtx := ports.WithAccount(ctx, acctGlobex)

		backendID := browserbackends.NewULID()
		if err := st.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
			ID:      backendID,
			Name:    "Kernel Cloud",
			Kind:    ports.BrowserBackendKernelMCP,
			RunsOn:  ports.BrowserRunsOnGateway,
			Enabled: true,
		}); err != nil {
			t.Fatalf("Backends.Put: %v", err)
		}

		origin := "https://strict-partner.test"
		ctxID1 := "ctx-kernel-001"
		ctxID2 := "ctx-kernel-002"
		t1 := time.Now().UTC().Add(-2 * time.Minute)
		t2 := time.Now().UTC().Add(-1 * time.Minute)

		s1 := browserbackends.BrowserSessionRecord{
			ID:              browserbackends.NewULID(),
			BotID:           botAtlas,
			BackendID:       backendID,
			BackendKind:     string(ports.BrowserBackendKernelMCP),
			Tier:            string(ports.BrowserTierCloudStealth),
			RemoteContextID: &ctxID1,
			SiteOrigin:      &origin,
			State:           string(ports.BrowserSessionClosed),
			StartedAt:       t1,
		}
		s2 := browserbackends.BrowserSessionRecord{
			ID:              browserbackends.NewULID(),
			BotID:           botAtlas,
			BackendID:       backendID,
			BackendKind:     string(ports.BrowserBackendKernelMCP),
			Tier:            string(ports.BrowserTierCloudStealth),
			RemoteContextID: &ctxID2,
			SiteOrigin:      &origin,
			State:           string(ports.BrowserSessionActive),
			StartedAt:       t2,
		}
		if err := st.Sessions().Put(acmeCtx, s1); err != nil {
			t.Fatalf("Sessions.Put(s1): %v", err)
		}
		if err := st.Sessions().Put(acmeCtx, s2); err != nil {
			t.Fatalf("Sessions.Put(s2): %v", err)
		}

		latest, err := st.Sessions().FindLatestContext(acmeCtx, botAtlas, origin)
		if err != nil || latest.ID != s2.ID || latest.RemoteContextID == nil || *latest.RemoteContextID != ctxID2 {
			t.Fatalf("FindLatestContext = (%+v, %v), want s2 with %q", latest, err, ctxID2)
		}
		if _, err := st.Sessions().FindLatestContext(globexCtx, botAtlas, origin); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("FindLatestContext(globex) err = %v, want ErrNotFound", err)
		}

		endTime := time.Now().UTC()
		if err := st.Sessions().UpdateState(acmeCtx, s2.ID, ports.BrowserSessionWaitingSignIn, &endTime); err != nil {
			t.Fatalf("Sessions.UpdateState: %v", err)
		}
		gotS2, err := st.Sessions().Get(acmeCtx, s2.ID)
		if err != nil || gotS2.State != string(ports.BrowserSessionWaitingSignIn) || gotS2.EndedAt == nil {
			t.Fatalf("Get(s2) after UpdateState = (%+v, %v)", gotS2, err)
		}

		// Nested savepoint rollback inside committed outer transaction.
		outerID := browserbackends.NewULID()
		innerID := browserbackends.NewULID()
		if err := st.InTx(acmeCtx, func(txCtx context.Context) error {
			if err := st.Backends().Put(txCtx, ports.BrowserBackendConfig{
				ID: outerID, Name: "Outer Kept", Kind: ports.BrowserBackendPlaywrightMCP, RunsOn: ports.BrowserRunsOnComputer, Enabled: true,
			}); err != nil {
				return err
			}
			_ = st.InTx(txCtx, func(innerCtx context.Context) error {
				if err := st.Backends().Put(innerCtx, ports.BrowserBackendConfig{
					ID: innerID, Name: "Inner Rolled Back", Kind: ports.BrowserBackendPlaywrightMCP, RunsOn: ports.BrowserRunsOnComputer, Enabled: true,
				}); err != nil {
					return err
				}
				return errors.New("rollback inner savepoint")
			})
			return nil
		}); err != nil {
			t.Fatalf("InTx outer: %v", err)
		}
		if _, err := st.Backends().Get(acmeCtx, outerID); err != nil {
			t.Fatalf("outer backend missing after inner savepoint rollback: %v", err)
		}
		if _, err := st.Backends().Get(acmeCtx, innerID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("inner backend survived savepoint rollback: err=%v", err)
		}
	})

	t.Run("dialect_crypto_ulid_and_dsn_redaction", func(t *testing.T) {
		if d, err := browserbackends.ParseDialect("PostgreSQL"); err != nil || d != browserbackends.DialectPostgres {
			t.Fatalf("ParseDialect(PostgreSQL) = (%q, %v)", d, err)
		}
		if d, err := browserbackends.ParseDialect("sqlite3"); err != nil || d != browserbackends.DialectSQLite {
			t.Fatalf("ParseDialect(sqlite3) = (%q, %v)", d, err)
		}
		if _, err := browserbackends.ParseDialect("mysql"); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("ParseDialect(mysql) err = %v, want ErrInvalidInput", err)
		}

		const secretPW = "superSecretPgPass999"
		_, err := browserbackends.Open(ctx, browserbackends.DialectPostgres, "postgres://hugo:"+secretPW+"@127.0.0.1:1/hugo?sslmode=disable")
		if err == nil || strings.Contains(err.Error(), secretPW) {
			t.Fatalf("Open(postgres) err = %v, want non-nil without leaking password", err)
		}

		// KEK parsing supports raw 32 bytes, 64-char hex, and base64, and rejects placeholders.
		rawKey := []byte("0123456789abcdef0123456789abcdef")
		if _, err := browserbackends.NewStaticKMSWrapper(rawKey); err != nil {
			t.Fatalf("NewStaticKMSWrapper(raw32): %v", err)
		}
		if _, err := browserbackends.NewStaticKMSWrapper([]byte(base64.StdEncoding.EncodeToString(rawKey))); err != nil {
			t.Fatalf("NewStaticKMSWrapper(base64): %v", err)
		}
		if _, err := browserbackends.NewStaticKMSWrapper([]byte("__GENERATE_HEX32__")); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("NewStaticKMSWrapper(placeholder) err = %v, want ErrInvalidInput", err)
		}

		u1 := browserbackends.NewULID()
		u2 := browserbackends.NewULID()
		if !browserbackends.IsValidULID(u1) || !browserbackends.IsValidULID(u2) || u1 >= u2 {
			t.Fatalf("ULIDs not valid/monotonic: u1=%q u2=%q", u1, u2)
		}
	})
}

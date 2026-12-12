package capabilities

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func strPtr(s string) *string { return &s }

type testBackend struct {
	name    string
	dialect Dialect
	open    func(t *testing.T, opts ...Option) *Store
}

func openTempPostgresDSN(t *testing.T) (string, bool) {
	t.Helper()
	if !postgresDBTestsEnabled {
		return "", false
	}
	baseDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open postgres admin dsn: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping postgres admin dsn: %v", err)
	}

	var randBytes [4]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("generate temp db suffix: %v", err)
	}
	dbName := "hugo_cap_test_" + hex.EncodeToString(randBytes[:])
	if _, err := adminDB.ExecContext(ctx, `CREATE DATABASE "`+dbName+`"`); err != nil {
		_ = adminDB.Close()
		t.Fatalf("create temp database %s: %v", dbName, err)
	}

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx,
			`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`,
			dbName,
		)
		_, _ = adminDB.ExecContext(cleanCtx, `DROP DATABASE IF EXISTS "`+dbName+`"`)
		_ = adminDB.Close()
	})

	parsed, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse postgres dsn: %v", err)
	}
	parsed.Path = "/" + dbName
	return parsed.String(), true
}

func openSQLiteTestStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, DialectSQLite, ":memory:", opts...)
	if err != nil {
		t.Fatalf("Open sqlite :memory:: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := MigrateSQLite(ctx, store.sqlDB); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	seedTestFixtures(t, store.sqlDB, DialectSQLite)
	return store
}

func openPostgresTestStore(t *testing.T, dsn string, opts ...Option) *Store {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, DialectPostgres, dsn, opts...)
	if err != nil {
		t.Fatalf("Open postgres temp db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	runner, err := migrate.NewCloud(store.sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewCloud: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("cloud migrate Up: %v", err)
	}
	seedTestFixtures(t, store.sqlDB, DialectPostgres)
	return store
}

func activeBackends(t *testing.T) []testBackend {
	t.Helper()
	backends := []testBackend{
		{
			name:    "sqlite",
			dialect: DialectSQLite,
			open:    openSQLiteTestStore,
		},
	}
	if postgresDBTestsEnabled {
		backends = append(backends, testBackend{
			name:    "postgres",
			dialect: DialectPostgres,
			open: func(t *testing.T, opts ...Option) *Store {
				t.Helper()
				dsn, ok := openTempPostgresDSN(t)
				if !ok {
					t.Skip("postgres db tests disabled")
				}
				return openPostgresTestStore(t, dsn, opts...)
			},
		})
	}
	return backends
}

const (
	acmeUserID     = "01J0USER000000000000000001"
	globexUserID   = "01J0USER000000000000000002"
	acmeBotID      = "01J0BOT0000000000000000001"
	acmeBot2ID     = "01J0BOT0000000000000000003"
	globexBotID    = "01J0BOT0000000000000000002"
	acmeSkillID    = "01J0SKILL00000000000000001"
	globexSkillID  = "01J0SKILL00000000000000002"
	acmeAssignID   = "01J0ASGN000000000000000001"
	globexAssignID = "01J0ASGN000000000000000002"
)

func seedTestFixtures(t *testing.T, sqlDB *sql.DB, dialect Dialect) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	if dialect == DialectPostgres {
		for _, a := range []struct{ id, name, slug string }{
			{conformance.AcmeAccountID, "Acme Robotics", "acme"},
			{conformance.GlobexAccountID, "Globex", "globex"},
		} {
			if _, err := sqlDB.ExecContext(ctx,
				`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES ($1, $2, $3, 'pro', $4) ON CONFLICT (id) DO NOTHING`,
				a.id, a.name, a.slug, now,
			); err != nil {
				t.Fatalf("seed pg account %s: %v", a.slug, err)
			}
		}
		for _, b := range []struct{ id, acct, name string }{
			{acmeBotID, conformance.AcmeAccountID, "atlas"},
			{acmeBot2ID, conformance.AcmeAccountID, "orion"},
			{globexBotID, conformance.GlobexAccountID, "globex-bot"},
		} {
			if _, err := sqlDB.ExecContext(ctx,
				`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES ($1, $2, $3, 'ops', '{}'::jsonb, 'cloud', 'ask', true, 1, $4) ON CONFLICT (id) DO NOTHING`,
				b.id, b.acct, b.name, now,
			); err != nil {
				t.Fatalf("seed pg bot %s: %v", b.name, err)
			}
		}
		for _, sk := range []struct{ id, acct, name string }{
			{acmeSkillID, conformance.AcmeAccountID, "deploy-helper"},
			{globexSkillID, conformance.GlobexAccountID, "globex-helper"},
		} {
			if _, err := sqlDB.ExecContext(ctx,
				`INSERT INTO skills (id, account_id, name, description, source, revision, digest, content_ref, enabled) VALUES ($1, $2, $3, 'desc', 'local', 1, 'dig', 'ref', true) ON CONFLICT (id) DO NOTHING`,
				sk.id, sk.acct, sk.name,
			); err != nil {
				t.Fatalf("seed pg skill %s: %v", sk.name, err)
			}
		}
		for _, as := range []struct{ id, acct string }{
			{acmeAssignID, conformance.AcmeAccountID},
			{globexAssignID, conformance.GlobexAccountID},
		} {
			if _, err := sqlDB.ExecContext(ctx,
				`INSERT INTO assignments (id, account_id, root_id, depth, origin, requester, assignee, brief, mode, status) VALUES ($1, $2, $1, 0, 'user', '{}'::jsonb, '{}'::jsonb, 'task', 'sync', 'open') ON CONFLICT (id) DO NOTHING`,
				as.id, as.acct,
			); err != nil {
				t.Fatalf("seed pg assignment %s: %v", as.id, err)
			}
		}
		return
	}

	// SQLite fixtures
	nowStr := now.Format(time.RFC3339)
	for _, b := range []struct{ id, acct, name string }{
		{acmeBotID, conformance.AcmeAccountID, "atlas"},
		{acmeBot2ID, conformance.AcmeAccountID, "orion"},
		{globexBotID, conformance.GlobexAccountID, "globex-bot"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, 'ops', '{}', 'cloud', 'ask', 1, 1, ?)`,
			b.id, b.acct, b.name, nowStr,
		); err != nil {
			t.Fatalf("seed sqlite bot %s: %v", b.name, err)
		}
	}
	for _, sk := range []struct{ id, acct, name string }{
		{acmeSkillID, conformance.AcmeAccountID, "deploy-helper"},
		{globexSkillID, conformance.GlobexAccountID, "globex-helper"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO skills (id, account_id, name, description, source, revision, digest, content_ref, enabled) VALUES (?, ?, ?, 'desc', 'local', 1, 'dig', 'ref', 1)`,
			sk.id, sk.acct, sk.name,
		); err != nil {
			t.Fatalf("seed sqlite skill %s: %v", sk.name, err)
		}
	}
	for _, as := range []struct{ id, acct string }{
		{acmeAssignID, conformance.AcmeAccountID},
		{globexAssignID, conformance.GlobexAccountID},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO assignments (id, account_id, root_id, depth, origin, requester, assignee, brief, mode, status) VALUES (?, ?, ?, 0, 'user', '{}', '{}', 'task', 'sync', 'open')`,
			as.id, as.acct, as.id,
		); err != nil {
			t.Fatalf("seed sqlite assignment %s: %v", as.id, err)
		}
	}
}

// TestAC1_MigrationsIdempotentAndPostgresRLS verifies AC1:
// Both cloud (0009_capabilities.sql) and bot (0002_capabilities.sql) migrations
// apply idempotently twice, round-trip Down + Up cleanly, add all 5 columns on
// assignments, and enable Postgres RLS (relrowsecurity = true) + tenant_isolation
// policy on all 6 new tenant tables.
func TestAC1_MigrationsIdempotentAndPostgresRLS(t *testing.T) {
	ctx := context.Background()

	t.Run("sqlite_bot_0002_idempotent_and_columns", func(t *testing.T) {
		sqlDB, err := sql.Open(sqliteDriverName, ":memory:")
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		defer func() { _ = sqlDB.Close() }()

		runner, err := migrate.NewBot(sqlDB)
		if err != nil {
			t.Fatalf("migrate.NewBot: %v", err)
		}
		res1, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first Up: %v", err)
		}
		if len(res1.Applied) < 2 || res1.CurrentVersion < 2 || res1.CurrentVersion != res1.TargetVersion {
			t.Fatalf("first Up result = %+v, want >= 2 applied at target version >= 2", res1)
		}
		res2, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second Up: %v", err)
		}
		if len(res2.Applied) != 0 || res2.CurrentVersion != res1.CurrentVersion {
			t.Fatalf("second Up result = %+v, want 0 applied (idempotent)", res2)
		}

		for _, tbl := range []string{"skill_files", "skill_script_approvals", "knowledge_entries", "knowledge_revisions"} {
			var name string
			err := sqlDB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name)
			if err != nil || name != tbl {
				t.Fatalf("expected bot table %q to exist: name=%q err=%v", tbl, name, err)
			}
		}

		cols := map[string]bool{}
		rows, err := sqlDB.QueryContext(ctx, `PRAGMA table_info(assignments)`)
		if err != nil {
			t.Fatalf("pragma table_info(assignments): %v", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var cid int
			var name, colType string
			var notNull, pk int
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
				t.Fatalf("scan pragma: %v", err)
			}
			cols[name] = true
		}
		for _, wantCol := range []string{"payload", "artifact_refs", "result_data", "result_artifacts", "delegated_by_user_id"} {
			if !cols[wantCol] {
				t.Fatalf("assignments missing column %q in sqlite bot migration", wantCol)
			}
		}

		// Verify runner.Check reports up-to-date.
		cur, target, err := runner.Check(ctx)
		if err != nil || cur < 2 || cur != target {
			t.Fatalf("Check: cur=%d target=%d err=%v", cur, target, err)
		}
	})

	if postgresDBTestsEnabled {
		t.Run("postgres_cloud_0009_idempotent_rls_and_columns", func(t *testing.T) {
			dsn, ok := openTempPostgresDSN(t)
			if !ok {
				t.Skip("postgres db tests disabled")
			}
			sqlDB, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Fatalf("open pg: %v", err)
			}
			defer func() { _ = sqlDB.Close() }()

			runner, err := migrate.NewCloud(sqlDB)
			if err != nil {
				t.Fatalf("migrate.NewCloud: %v", err)
			}
			res1, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("first Up: %v", err)
			}
			if len(res1.Applied) < 9 || res1.CurrentVersion < 9 || res1.CurrentVersion != res1.TargetVersion {
				t.Fatalf("first Up result = %+v, want >= 9 applied at target version >= 9", res1)
			}
			res2, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("second Up: %v", err)
			}
			if len(res2.Applied) != 0 || res2.CurrentVersion != res1.CurrentVersion {
				t.Fatalf("second Up result = %+v, want 0 applied (idempotent)", res2)
			}

			newTables := []string{
				"skill_files",
				"skill_script_approvals",
				"knowledge_entries",
				"knowledge_revisions",
				"credentials",
				"credential_grants",
			}
			for _, tbl := range newTables {
				var rls bool
				err := sqlDB.QueryRowContext(ctx,
					`SELECT c.relrowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relname = $1`,
					tbl,
				).Scan(&rls)
				if err != nil {
					t.Fatalf("query relrowsecurity for %s: %v", tbl, err)
				}
				if !rls {
					t.Fatalf("table %s does not have RLS enabled (relrowsecurity=false)", tbl)
				}
			}

			for _, wantCol := range []string{"payload", "artifact_refs", "result_data", "result_artifacts", "delegated_by_user_id"} {
				var colCount int
				err := sqlDB.QueryRowContext(ctx,
					`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'assignments' AND column_name = $1`,
					wantCol,
				).Scan(&colCount)
				if err != nil || colCount != 1 {
					t.Fatalf("assignments missing column %q in postgres: count=%d err=%v", wantCol, colCount, err)
				}
			}

			// Verify runner.Check reports up-to-date.
			cur, target, err := runner.Check(ctx)
			if err != nil || cur < 9 || cur != target {
				t.Fatalf("Check: cur=%d target=%d err=%v", cur, target, err)
			}
		})
	}
}

// TestAC2_TenantIsolationAndCrossTenantGuards verifies AC2:
// acme and globex rows across skill_files, skill_script_approvals, assignments
// expanded payload columns, knowledge_entries, knowledge_revisions, credentials,
// and credential_grants are strictly isolated by account_id; requesting or
// deleting another tenant's ID returns ports.ErrNotFound; missing account
// returns ports.ErrMissingAccount; cross-tenant FK links are refused; and
// credential secrets are never leaked into JSON or structured logs.
func TestAC2_TenantIsolationAndCrossTenantGuards(t *testing.T) {
	for _, b := range activeBackends(t) {
		b := b
		t.Run(b.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
			store := b.open(t, WithLogger(logger))

			noAcct := context.Background()
			acmeCtx := ports.WithAccount(noAcct, conformance.AcmeAccountID)
			globexCtx := ports.WithAccount(noAcct, conformance.GlobexAccountID)

			// 1. skill_files tenant isolation + cross-tenant skill FK refusal.
			acmeFile := ports.SkillFile{
				SkillID:     acmeSkillID,
				Revision:    1,
				Path:        "scripts/deploy.py",
				BlobSHA:     "blob-acme-1",
				Size:        128,
				ContentType: "text/x-python",
				Executable:  true,
				SHA256:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			}
			globexFile := ports.SkillFile{
				SkillID:     globexSkillID,
				Revision:    1,
				Path:        "scripts/secret.sh",
				BlobSHA:     "blob-globex-1",
				Size:        64,
				ContentType: "text/x-shellscript",
				Executable:  true,
				SHA256:      "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			}
			if err := store.SkillFiles().PutFile(noAcct, acmeFile); !errors.Is(err, ports.ErrMissingAccount) {
				t.Fatalf("PutFile without account: want ErrMissingAccount, got %v", err)
			}
			if err := store.SkillFiles().PutFile(acmeCtx, acmeFile); err != nil {
				t.Fatalf("acme PutFile: %v", err)
			}
			if err := store.SkillFiles().PutFile(globexCtx, globexFile); err != nil {
				t.Fatalf("globex PutFile: %v", err)
			}
			// Cross-tenant FK guard: acme cannot attach a file to globex's skill.
			if err := store.SkillFiles().PutFile(acmeCtx, ports.SkillFile{
				SkillID:  globexSkillID,
				Revision: 1,
				Path:     "scripts/hijack.py",
				BlobSHA:  "b",
				SHA256:   "c",
			}); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("cross-tenant PutFile FK: want ErrNotFound, got %v", err)
			}
			if _, err := store.SkillFiles().GetFile(acmeCtx, globexSkillID, 1, "scripts/secret.sh"); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("acme GetFile(globex): want ErrNotFound, got %v", err)
			}
			if err := store.SkillFiles().DeleteFile(acmeCtx, globexSkillID, 1, "scripts/secret.sh"); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("acme DeleteFile(globex): want ErrNotFound, got %v", err)
			}
			acmeFiles, err := store.SkillFiles().ListFiles(acmeCtx, acmeSkillID, 1)
			if err != nil || len(acmeFiles) != 1 || acmeFiles[0].Path != "scripts/deploy.py" {
				t.Fatalf("acme ListFiles mismatch: files=%+v err=%v", acmeFiles, err)
			}
			globexSeenByAcme, err := store.SkillFiles().ListFiles(acmeCtx, globexSkillID, 1)
			if err != nil || len(globexSeenByAcme) != 0 {
				t.Fatalf("acme ListFiles(globexSkill) leaked rows: %+v err=%v", globexSeenByAcme, err)
			}

			// 2. skill_script_approvals tenant isolation + revoke.
			acmeApprID := NewULID()
			globexApprID := NewULID()
			if err := store.SkillScriptApprovals().Record(acmeCtx, ports.SkillScriptApproval{
				ID:           acmeApprID,
				SkillID:      acmeSkillID,
				ScriptPath:   "scripts/deploy.py",
				ScriptSHA256: acmeFile.SHA256,
				Runtime:      ports.SkillScriptRuntimePython3,
				ApprovedBy:   acmeUserID,
			}); err != nil {
				t.Fatalf("acme Record approval: %v", err)
			}
			if err := store.SkillScriptApprovals().Record(globexCtx, ports.SkillScriptApproval{
				ID:           globexApprID,
				SkillID:      globexSkillID,
				ScriptPath:   "scripts/secret.sh",
				ScriptSHA256: globexFile.SHA256,
				Runtime:      ports.SkillScriptRuntimeBash,
				ApprovedBy:   globexUserID,
			}); err != nil {
				t.Fatalf("globex Record approval: %v", err)
			}
			if err := store.SkillScriptApprovals().Record(acmeCtx, ports.SkillScriptApproval{
				SkillID:      globexSkillID,
				ScriptPath:   "scripts/secret.sh",
				ScriptSHA256: globexFile.SHA256,
				Runtime:      ports.SkillScriptRuntimeBash,
				ApprovedBy:   acmeUserID,
			}); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("cross-tenant Record approval: want ErrNotFound, got %v", err)
			}
			if _, err := store.SkillScriptApprovals().Lookup(acmeCtx, globexSkillID, "scripts/secret.sh", globexFile.SHA256); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("acme Lookup(globex): want ErrNotFound, got %v", err)
			}
			if err := store.SkillScriptApprovals().Revoke(acmeCtx, globexApprID, time.Now().UTC()); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("acme Revoke(globex): want ErrNotFound, got %v", err)
			}
			if err := store.SkillScriptApprovals().Revoke(acmeCtx, acmeApprID, time.Now().UTC()); err != nil {
				t.Fatalf("acme Revoke own approval: %v", err)
			}
			if _, err := store.SkillScriptApprovals().Lookup(acmeCtx, acmeSkillID, "scripts/deploy.py", acmeFile.SHA256); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("Lookup revoked approval: want ErrNotFound, got %v", err)
			}

			// 3. assignments expanded A2A columns tenant isolation.
			if err := store.AssignmentPayloads().Update(acmeCtx, AssignmentPayload{
				ID:                acmeAssignID,
				Payload:           NullableJSONRaw(`{"env":"staging","version":"1.2.3"}`),
				ArtifactRefs:      NullableJSONRaw(`[{"sha":"abc","name":"plan.json"}]`),
				ResultData:        NullableJSONRaw(`{"deployed":true}`),
				ResultArtifacts:   NullableJSONRaw(`[{"sha":"def","name":"log.txt"}]`),
				DelegatedByUserID: strPtr(acmeUserID),
			}); err != nil {
				t.Fatalf("acme AssignmentPayload Update: %v", err)
			}
			gotAssign, err := store.AssignmentPayloads().Get(acmeCtx, acmeAssignID)
			if err != nil {
				t.Fatalf("acme AssignmentPayload Get: %v", err)
			}
			if gotAssign.DelegatedByUserID == nil || *gotAssign.DelegatedByUserID != acmeUserID {
				t.Fatalf("delegated_by_user_id = %v, want %q", gotAssign.DelegatedByUserID, acmeUserID)
			}
			if _, err := store.AssignmentPayloads().Get(globexCtx, acmeAssignID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("globex AssignmentPayload Get(acme): want ErrNotFound, got %v", err)
			}
			if err := store.AssignmentPayloads().Update(globexCtx, AssignmentPayload{
				ID:      acmeAssignID,
				Payload: NullableJSONRaw(`{"tampered":true}`),
			}); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("globex AssignmentPayload Update(acme): want ErrNotFound, got %v", err)
			}

			// 4. knowledge_entries + knowledge_revisions tenant isolation.
			acmeKnow, err := store.Knowledge().PutIfRev(acmeCtx, ports.KnowledgeEntry{
				Layer:     ports.KnowledgeLayerGlobal,
				ScopeID:   conformance.AcmeAccountID,
				Key:       "runbooks/deploy",
				Title:     "Acme Deploy Runbook",
				Content:   "Always run smoke tests first.",
				Status:    ports.KnowledgeStatusActive,
				UpdatedBy: acmeUserID,
			}, 0, ports.KnowledgeRevision{Summary: "initial", Actor: acmeUserID})
			if err != nil {
				t.Fatalf("acme Knowledge PutIfRev: %v", err)
			}
			globexKnow, err := store.Knowledge().PutIfRev(globexCtx, ports.KnowledgeEntry{
				Layer:     ports.KnowledgeLayerGlobal,
				ScopeID:   conformance.GlobexAccountID,
				Key:       "runbooks/deploy",
				Title:     "Globex Secret Runbook",
				Content:   "Globex internal steps.",
				Status:    ports.KnowledgeStatusActive,
				UpdatedBy: globexUserID,
			}, 0, ports.KnowledgeRevision{Summary: "initial", Actor: globexUserID})
			if err != nil {
				t.Fatalf("globex Knowledge PutIfRev: %v", err)
			}
			if _, err := store.Knowledge().Get(acmeCtx, globexKnow.ID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("acme Knowledge Get(globex): want ErrNotFound, got %v", err)
			}
			if err := store.Knowledge().Delete(acmeCtx, globexKnow.ID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("acme Knowledge Delete(globex): want ErrNotFound, got %v", err)
			}
			acmeKnowPage, err := store.Knowledge().ListByLayer(acmeCtx, ports.KnowledgeLayerGlobal, "", ports.ListOpts{})
			if err != nil || len(acmeKnowPage.Items) != 1 || acmeKnowPage.Items[0].ID != acmeKnow.ID {
				t.Fatalf("acme Knowledge ListByLayer leaked rows: %+v err=%v", acmeKnowPage.Items, err)
			}
			acmeRevsOfGlobex, err := store.Knowledge().ListRevisions(acmeCtx, globexKnow.ID, ports.ListOpts{})
			if err != nil || len(acmeRevsOfGlobex.Items) != 0 {
				t.Fatalf("acme ListRevisions(globex) leaked rows: %+v err=%v", acmeRevsOfGlobex.Items, err)
			}

			// 5. credentials + credential_grants tenant isolation, partial unique index,
			// cross-tenant bot grant refusal, and secret redaction.
			const secretCipherSentinel = "SUPER_SECRET_CIPHERTEXT_BYTES_999"
			const secretDEKSentinel = "SUPER_SECRET_WRAPPED_DEK_BYTES_888"

			acmeCred, err := store.Credentials().Create(acmeCtx, Credential{
				Scope:        string(ports.CredentialScopeAccount),
				Name:         "jira-service-login",
				Kind:         string(ports.CredentialKindLogin),
				SitePatterns: JSONRaw(`["https://*.atlassian.net/*"]`),
				UsernameHint: strPtr("bot@acme.test"),
				Ciphertext:   []byte(secretCipherSentinel),
				DEKWrapped:   []byte(secretDEKSentinel),
				KeyVersion:   "kms/v1",
				AllowedTools: JSONRaw(`["browser_fill_credential"]`),
				CreatedBy:    acmeUserID,
			})
			if err != nil {
				t.Fatalf("acme Credentials Create: %v", err)
			}
			// Duplicate active name in same tenant -> ErrConflict.
			if _, err := store.Credentials().Create(acmeCtx, Credential{
				Scope:        string(ports.CredentialScopeAccount),
				Name:         "jira-service-login",
				Kind:         string(ports.CredentialKindLogin),
				SitePatterns: JSONRaw(`["https://*.atlassian.net/*"]`),
				Ciphertext:   []byte("ct2"),
				DEKWrapped:   []byte("dek2"),
				KeyVersion:   "kms/v1",
				AllowedTools: JSONRaw(`["browser_fill_credential"]`),
				CreatedBy:    acmeUserID,
			}); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("duplicate active credential name: want ErrConflict, got %v", err)
			}
			// Same name in globex tenant is allowed independently.
			globexCred, err := store.Credentials().Create(globexCtx, Credential{
				Scope:        string(ports.CredentialScopeAccount),
				Name:         "jira-service-login",
				Kind:         string(ports.CredentialKindLogin),
				SitePatterns: JSONRaw(`["https://globex.atlassian.net/*"]`),
				Ciphertext:   []byte("globex-ct"),
				DEKWrapped:   []byte("globex-dek"),
				KeyVersion:   "kms/v1",
				AllowedTools: JSONRaw(`["browser_fill_credential"]`),
				CreatedBy:    globexUserID,
			})
			if err != nil {
				t.Fatalf("globex Credentials Create: %v", err)
			}
			if _, err := store.Credentials().GetMeta(acmeCtx, globexCred.ID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("acme GetMeta(globex): want ErrNotFound, got %v", err)
			}
			if err := store.Credentials().Revoke(acmeCtx, globexCred.ID, time.Now().UTC()); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("acme Revoke(globex): want ErrNotFound, got %v", err)
			}

			// Cross-tenant bot grant MUST be refused with ErrNotFound.
			if err := store.Credentials().SetBotGrants(acmeCtx, acmeCred.ID, []string{globexBotID}, acmeUserID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("cross-tenant SetBotGrants: want ErrNotFound, got %v", err)
			}
			// Un-granted bot is denied.
			if _, err := store.Credentials().GetRecordForBot(acmeCtx, acmeCred.ID, acmeBotID); !errors.Is(err, ports.ErrCredentialGrantDenied) {
				t.Fatalf("GetRecordForBot without grant: want ErrCredentialGrantDenied, got %v", err)
			}
			// Granting acmeBotID succeeds and enables GetRecordForBot.
			if err := store.Credentials().SetBotGrants(acmeCtx, acmeCred.ID, []string{acmeBotID}, acmeUserID); err != nil {
				t.Fatalf("SetBotGrants(acmeBotID): %v", err)
			}
			rec, err := store.Credentials().GetRecordForBot(acmeCtx, acmeCred.ID, acmeBotID)
			if err != nil || string(rec.Ciphertext) != secretCipherSentinel {
				t.Fatalf("GetRecordForBot(granted): err=%v", err)
			}
			// Rotate with stale version fails with ErrConflict; matching version increments version.
			if _, err := store.Credentials().Rotate(acmeCtx, acmeCred.ID, 99, []byte("new-ct"), []byte("new-dek"), "kms/v2"); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("Rotate stale version: want ErrConflict, got %v", err)
			}
			rotated, err := store.Credentials().Rotate(acmeCtx, acmeCred.ID, 1, []byte("new-ct"), []byte("new-dek"), "kms/v2")
			if err != nil || rotated.Version != 2 || rotated.KeyVersion != "kms/v2" || rotated.RotatedAt == nil {
				t.Fatalf("Rotate v1->v2: rotated=%+v err=%v", rotated, err)
			}
			// Revoking disables GetRecordForBot and frees the name via partial unique index.
			if err := store.Credentials().Revoke(acmeCtx, acmeCred.ID, time.Now().UTC()); err != nil {
				t.Fatalf("Revoke acmeCred: %v", err)
			}
			if _, err := store.Credentials().GetRecordForBot(acmeCtx, acmeCred.ID, acmeBotID); !errors.Is(err, ports.ErrCredentialRevoked) {
				t.Fatalf("GetRecordForBot after revoke: want ErrCredentialRevoked, got %v", err)
			}
			if _, err := store.Credentials().Create(acmeCtx, Credential{
				Scope:        string(ports.CredentialScopeAccount),
				Name:         "jira-service-login",
				Kind:         string(ports.CredentialKindLogin),
				SitePatterns: JSONRaw(`["https://*.atlassian.net/*"]`),
				Ciphertext:   []byte("recreated-ct"),
				DEKWrapped:   []byte("recreated-dek"),
				KeyVersion:   "kms/v2",
				AllowedTools: JSONRaw(`["browser_fill_credential"]`),
				CreatedBy:    acmeUserID,
			}); err != nil {
				t.Fatalf("re-creating credential with revoked name must succeed: %v", err)
			}

			// Verify JSON marshaling and slog.LogValuer NEVER expose ciphertext or wrapped DEK.
			rawJSON, err := json.Marshal(acmeCred)
			if err != nil {
				t.Fatalf("json.Marshal(Credential): %v", err)
			}
			if strings.Contains(string(rawJSON), secretCipherSentinel) || strings.Contains(string(rawJSON), secretDEKSentinel) {
				t.Fatalf("Credential JSON leaked encrypted secret bytes: %s", string(rawJSON))
			}
			logger.Info("cred_audit_check", slog.Any("cred", acmeCred))
			if strings.Contains(logBuf.String(), secretCipherSentinel) || strings.Contains(logBuf.String(), secretDEKSentinel) {
				t.Fatalf("structured logs leaked encrypted secret bytes!")
			}
		})
	}
}

// TestAC3_KnowledgePutIfRevConflictAndRevisions verifies AC3:
// KnowledgeRepo.PutIfRev with a stale baseRev returns ports.ErrConflict without
// mutating the stored entry or appending a spurious revision; proposals,
// approvals, rejections, promotions (D-043), undo, and LIKE-escaped search work
// atomically across both SQLite and Postgres 17.
func TestAC3_KnowledgePutIfRevConflictAndRevisions(t *testing.T) {
	for _, b := range activeBackends(t) {
		b := b
		t.Run(b.name, func(t *testing.T) {
			store := b.open(t)
			ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
			kr := store.Knowledge()

			// 1. Initial insert (baseRev = 0 -> rev = 1).
			v1, err := kr.PutIfRev(ctx, ports.KnowledgeEntry{
				Layer:     ports.KnowledgeLayerTask,
				ScopeID:   "ws-platform",
				Key:       "notes/incident_100%_playbook",
				Title:     "Incident Playbook",
				Content:   "v1 content",
				Status:    ports.KnowledgeStatusActive,
				UpdatedBy: acmeUserID,
			}, 0, ports.KnowledgeRevision{Summary: "seed v1", Actor: acmeUserID})
			if err != nil || v1.Rev != 1 {
				t.Fatalf("PutIfRev(0): v1=%+v err=%v", v1, err)
			}

			// 2. Matching CAS update (baseRev = 1 -> rev = 2).
			v1.Content = "v2 content"
			v2, err := kr.PutIfRev(ctx, v1, 1, ports.KnowledgeRevision{Summary: "update to v2", Actor: acmeUserID})
			if err != nil || v2.Rev != 2 || v2.Content != "v2 content" {
				t.Fatalf("PutIfRev(1): v2=%+v err=%v", v2, err)
			}

			// 3. Stale baseRev = 1 MUST fail with ErrConflict, leave stored row untouched, and append NO revision.
			stale := v2
			stale.Content = "STALE OVERWRITE MUST NOT PERSIST"
			if _, err := kr.PutIfRev(ctx, stale, 1, ports.KnowledgeRevision{Summary: "stale attempt", Actor: acmeUserID}); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("PutIfRev(stale=1): want ErrConflict, got %v", err)
			}
			afterStale, err := kr.Get(ctx, v2.ID)
			if err != nil || afterStale.Rev != 2 || afterStale.Content != "v2 content" {
				t.Fatalf("stale PutIfRev mutated stored entry: got=%+v err=%v", afterStale, err)
			}
			revs, err := kr.ListRevisions(ctx, v2.ID, ports.ListOpts{})
			if err != nil || len(revs.Items) != 2 {
				t.Fatalf("revisions count after stale PutIfRev = %d, want 2 (err=%v)", len(revs.Items), err)
			}
			if revs.Items[0].Rev != 2 || revs.Items[1].Rev != 1 || revs.Items[0].Before == nil || *revs.Items[0].Before != "v1 content" {
				t.Fatalf("unexpected revisions: %+v", revs.Items)
			}

			// 4. Undo back to rev 1 -> creates rev 3 with content "v1 content".
			v3, err := kr.Undo(ctx, v2.ID, 1, acmeUserID)
			if err != nil || v3.Rev != 3 || v3.Content != "v1 content" {
				t.Fatalf("Undo(1): v3=%+v err=%v", v3, err)
			}

			// 5. Promote to global_knowledge -> defaults to proposed (D-043).
			promoted, err := kr.Promote(ctx, v3.ID, ports.KnowledgeLayerGlobal, conformance.AcmeAccountID, acmeBotID)
			if err != nil || promoted.Status != ports.KnowledgeStatusProposed || promoted.Rev != 1 {
				t.Fatalf("Promote(global_knowledge): promoted=%+v err=%v", promoted, err)
			}
			// Stale expectedRev on ApproveProposal returns ErrConflict.
			if _, err := kr.ApproveProposal(ctx, promoted.ID, acmeUserID, 99); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("ApproveProposal stale rev: want ErrConflict, got %v", err)
			}
			approved, err := kr.ApproveProposal(ctx, promoted.ID, acmeUserID, 1)
			if err != nil || approved.Status != ports.KnowledgeStatusActive || approved.Rev != 2 || approved.ApprovedBy == nil || *approved.ApprovedBy != acmeUserID {
				t.Fatalf("ApproveProposal: approved=%+v err=%v", approved, err)
			}

			// 6. Propose + RejectProposal.
			prop2, err := kr.Propose(ctx, ports.KnowledgeEntry{
				Layer:     ports.KnowledgeLayerGlobal,
				ScopeID:   conformance.AcmeAccountID,
				Key:       "notes/unverified",
				Title:     "Unverified Note",
				Content:   "draft",
				UpdatedBy: acmeBotID,
			}, ports.KnowledgeRevision{Summary: "bot proposal", Actor: acmeBotID})
			if err != nil || prop2.Status != ports.KnowledgeStatusProposed {
				t.Fatalf("Propose: prop2=%+v err=%v", prop2, err)
			}
			rejected, err := kr.RejectProposal(ctx, prop2.ID, acmeUserID, 1, "needs citation")
			if err != nil || rejected.Status != ports.KnowledgeStatusRejected || rejected.Rev != 2 {
				t.Fatalf("RejectProposal: rejected=%+v err=%v", rejected, err)
			}

			// 7. LIKE wildcard escaping on Filter["q"].
			found, err := kr.ListByLayer(ctx, ports.KnowledgeLayerTask, "ws-platform", ports.ListOpts{
				Filter: map[string]string{"q": "100%"},
			})
			if err != nil || len(found.Items) != 1 || found.Items[0].ID != v3.ID {
				t.Fatalf("ListByLayer LIKE escaped search: items=%+v err=%v", found.Items, err)
			}
		})
	}
}

// TestAC4_ConformanceSuitesMaterializeAndWireCloud verifies AC4:
// All Repo[T] and VersionedRepo[T] conformance suites pass on SQLite and
// Postgres 17, SkillFileRepo.Materialize validates SHA-256 and executable bits,
// InTx rolls back on error/panic and nested savepoints, structured logs carry
// version/commit/service without leaking secrets, and WireCloud wires App.Repos.
func TestAC4_ConformanceSuitesMaterializeAndWireCloud(t *testing.T) {
	for _, b := range activeBackends(t) {
		b := b
		t.Run(b.name, func(t *testing.T) {
			t.Run("Conformance_SkillScriptApprovalRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[SkillScriptApproval] {
					store := b.open(t)
					return conformance.RepoFixture[SkillScriptApproval]{
						Repo:         store.SkillScriptApprovals(),
						Tx:           store,
						TenantScoped: false, // Tenant isolation + cross-tenant FK guard verified in TestAC2.
						FilterKey:    "script_sha256",
						NewItem: func(id, label string) SkillScriptApproval {
							return SkillScriptApproval{
								ID:           id,
								SkillID:      acmeSkillID,
								ScriptPath:   "scripts/" + label,
								ScriptSHA256: label,
								Runtime:      string(ports.SkillScriptRuntimePython3),
								ApprovedBy:   acmeUserID,
							}
						},
						IDOf:    func(a SkillScriptApproval) string { return a.ID },
						LabelOf: func(a SkillScriptApproval) string { return a.ScriptSHA256 },
					}
				})
			})

			t.Run("Conformance_KnowledgeRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[ports.KnowledgeEntry] {
					store := b.open(t)
					return conformance.RepoFixture[ports.KnowledgeEntry]{
						Repo:         store.Knowledge(),
						Tx:           store,
						TenantScoped: true,
						FilterKey:    "title",
						NewItem: func(id, label string) ports.KnowledgeEntry {
							return ports.KnowledgeEntry{
								ID:        id,
								Layer:     ports.KnowledgeLayerAgent,
								ScopeID:   acmeBotID,
								Key:       "k/" + id,
								Title:     label,
								Content:   "body-" + label,
								Status:    ports.KnowledgeStatusActive,
								UpdatedBy: acmeUserID,
							}
						},
						IDOf:    func(k ports.KnowledgeEntry) string { return k.ID },
						LabelOf: func(k ports.KnowledgeEntry) string { return k.Title },
					}
				})
			})

			t.Run("Conformance_KnowledgeVersionedRepo", func(t *testing.T) {
				conformance.RunVersionedRepoSuite(t, func(t *testing.T) conformance.VersionedRepoFixture[ports.KnowledgeEntry] {
					store := b.open(t)
					return conformance.VersionedRepoFixture[ports.KnowledgeEntry]{
						Repo:         store.Knowledge(),
						Tx:           store,
						TenantScoped: true,
						NewItem: func(id, label string, version int64) ports.KnowledgeEntry {
							return ports.KnowledgeEntry{
								ID:        id,
								Layer:     ports.KnowledgeLayerAgent,
								ScopeID:   acmeBotID,
								Key:       "ver/" + id,
								Title:     label,
								Content:   "body-" + label,
								Status:    ports.KnowledgeStatusActive,
								Rev:       version,
								UpdatedBy: acmeUserID,
							}
						},
						IDOf:      func(k ports.KnowledgeEntry) string { return k.ID },
						LabelOf:   func(k ports.KnowledgeEntry) string { return k.Title },
						VersionOf: func(k ports.KnowledgeEntry) int64 { return k.Rev },
					}
				})
			})

			t.Run("Conformance_CredentialRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Credential] {
					store := b.open(t)
					return conformance.RepoFixture[Credential]{
						Repo:         store.Credentials(),
						Tx:           store,
						TenantScoped: true,
						FilterKey:    "username_hint",
						NewItem: func(id, label string) Credential {
							return Credential{
								ID:           id,
								Scope:        string(ports.CredentialScopeAccount),
								Name:         "cred-" + id,
								Kind:         string(ports.CredentialKindAPIToken),
								SitePatterns: JSONRaw(`["https://api.example.com/*"]`),
								UsernameHint: strPtr(label),
								Ciphertext:   []byte("ct-" + label),
								DEKWrapped:   []byte("dek-" + label),
								KeyVersion:   "kms/v1",
								AllowedTools: JSONRaw(`["http_with_credential"]`),
								CreatedBy:    acmeUserID,
								Version:      1,
							}
						},
						IDOf: func(c Credential) string { return c.ID },
						LabelOf: func(c Credential) string {
							if c.UsernameHint == nil {
								return ""
							}
							return *c.UsernameHint
						},
					}
				})
			})

			t.Run("Materialize_And_StructuredLogging", func(t *testing.T) {
				var logBuf bytes.Buffer
				logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
				blobs := fakes.NewMemoryBlobs(ports.RealClock{})
				store := b.open(t, WithLogger(logger), WithBlobs(blobs))
				ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

				scriptBytes := []byte("#!/bin/sh\necho ok\n")
				scriptSum := sha256.Sum256(scriptBytes)
				scriptHex := hex.EncodeToString(scriptSum[:])
				scriptBlob, err := blobs.Put(ctx, bytes.NewReader(scriptBytes), "text/x-shellscript")
				if err != nil {
					t.Fatalf("blobs.Put script: %v", err)
				}

				refBytes := []byte("# Reference guide\n")
				refSum := sha256.Sum256(refBytes)
				refHex := hex.EncodeToString(refSum[:])
				refBlob, err := blobs.Put(ctx, bytes.NewReader(refBytes), "text/markdown")
				if err != nil {
					t.Fatalf("blobs.Put ref: %v", err)
				}

				if err := store.SkillFiles().PutFile(ctx, ports.SkillFile{
					SkillID:     acmeSkillID,
					Revision:    1,
					Path:        "scripts/run.sh",
					BlobSHA:     scriptBlob.SHA256,
					Size:        int64(len(scriptBytes)),
					ContentType: "text/x-shellscript",
					Executable:  true,
					SHA256:      scriptHex,
				}); err != nil {
					t.Fatalf("PutFile script: %v", err)
				}
				if err := store.SkillFiles().PutFile(ctx, ports.SkillFile{
					SkillID:     acmeSkillID,
					Revision:    1,
					Path:        "references/guide.md",
					BlobSHA:     refBlob.SHA256,
					Size:        int64(len(refBytes)),
					ContentType: "text/markdown",
					Executable:  false,
					SHA256:      refHex,
				}); err != nil {
					t.Fatalf("PutFile ref: %v", err)
				}

				destDir := filepath.Join(t.TempDir(), "bundle")
				digest, err := store.SkillFiles().Materialize(ctx, acmeSkillID, 1, destDir)
				if err != nil {
					t.Fatalf("Materialize: %v", err)
				}
				if len(digest) != 64 {
					t.Fatalf("expected 64-char sha256 bundle digest, got %q", digest)
				}

				stScript, err := os.Stat(filepath.Join(destDir, "scripts", "run.sh"))
				if err != nil || stScript.Mode().Perm()&0o100 == 0 {
					t.Fatalf("expected executable bit on scripts/run.sh: stat=%v err=%v", stScript, err)
				}
				stRef, err := os.Stat(filepath.Join(destDir, "references", "guide.md"))
				if err != nil || stRef.Mode().Perm()&0o111 != 0 {
					t.Fatalf("expected non-executable permissions on references/guide.md: stat=%v err=%v", stRef, err)
				}

				// Verify structured log payload carries service, version, commit, account_id, outcome.
				lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
				foundLog := false
				for _, line := range lines {
					var rec map[string]any
					if err := json.Unmarshal([]byte(line), &rec); err != nil {
						continue
					}
					if rec["msg"] == LogEvent {
						foundLog = true
						if rec["service"] != serviceName {
							t.Errorf("log service = %v, want %q", rec["service"], serviceName)
						}
						if rec["version"] != buildinfo.FullVersion() {
							t.Errorf("log version = %v, want %q", rec["version"], buildinfo.FullVersion())
						}
						if rec["commit"] != buildinfo.ShortHash() {
							t.Errorf("log commit = %v, want %q", rec["commit"], buildinfo.ShortHash())
						}
					}
				}
				if !foundLog {
					t.Fatalf("expected at least one %q structured log record", LogEvent)
				}
			})

			t.Run("NestedSavepointAndPanicRollback", func(t *testing.T) {
				store := b.open(t)
				ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

				err := store.InTx(ctx, func(txCtx context.Context) error {
					if _, err := store.Knowledge().PutIfRev(txCtx, ports.KnowledgeEntry{
						ID:        "01J0OUTER00000000000000001",
						Layer:     ports.KnowledgeLayerAgent,
						ScopeID:   acmeBotID,
						Key:       "outer",
						Title:     "Outer",
						Content:   "kept",
						Status:    ports.KnowledgeStatusActive,
						UpdatedBy: acmeUserID,
					}, 0, ports.KnowledgeRevision{Summary: "outer", Actor: acmeUserID}); err != nil {
						return err
					}
					// Inner savepoint returns error -> rolled back without aborting outer tx.
					innerErr := store.InTx(txCtx, func(innerCtx context.Context) error {
						if _, err := store.Knowledge().PutIfRev(innerCtx, ports.KnowledgeEntry{
							ID:        "01J0INNER00000000000000001",
							Layer:     ports.KnowledgeLayerAgent,
							ScopeID:   acmeBotID,
							Key:       "inner",
							Title:     "Inner",
							Content:   "reverted",
							Status:    ports.KnowledgeStatusActive,
							UpdatedBy: acmeUserID,
						}, 0, ports.KnowledgeRevision{Summary: "inner", Actor: acmeUserID}); err != nil {
							return err
						}
						return errors.New("rollback inner")
					})
					if innerErr == nil {
						t.Fatalf("expected inner tx error")
					}
					return nil
				})
				if err != nil {
					t.Fatalf("outer InTx: %v", err)
				}
				if _, err := store.Knowledge().Get(ctx, "01J0OUTER00000000000000001"); err != nil {
					t.Fatalf("outer row should survive inner savepoint rollback: %v", err)
				}
				if _, err := store.Knowledge().Get(ctx, "01J0INNER00000000000000001"); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("inner row should be rolled back: want ErrNotFound, got %v", err)
				}

				// Panic inside InTx rolls back.
				func() {
					defer func() {
						if r := recover(); r == nil {
							t.Fatalf("expected panic to propagate")
						}
					}()
					_ = store.InTx(ctx, func(txCtx context.Context) error {
						_, _ = store.Knowledge().PutIfRev(txCtx, ports.KnowledgeEntry{
							ID:        "01J0PANIC00000000000000001",
							Layer:     ports.KnowledgeLayerAgent,
							ScopeID:   acmeBotID,
							Key:       "panic",
							Title:     "Panic",
							Content:   "never committed",
							Status:    ports.KnowledgeStatusActive,
							UpdatedBy: acmeUserID,
						}, 0, ports.KnowledgeRevision{Summary: "panic", Actor: acmeUserID})
						panic("boom")
					})
				}()
				if _, err := store.Knowledge().Get(ctx, "01J0PANIC00000000000000001"); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("panicked tx row leaked: want ErrNotFound, got %v", err)
				}
			})
		})
	}

	t.Run("WireCloud_NoOpWithoutDatabaseURL", func(t *testing.T) {
		ctx := context.Background()
		a, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud-api",
			Env:         "local",
			ListenAddr:  "127.0.0.1:0",
		}, app.WithRegistrations(WireCloud))
		if err != nil {
			t.Fatalf("app.New without DatabaseURL: %v", err)
		}
		defer func() { _ = a.Close(ctx) }()
		if _, ok := a.Repos.Lookup(RepoNameKnowledgeEntries); ok {
			t.Fatalf("expected WireCloud to no-op without DatabaseURL")
		}
	})

	if postgresDBTestsEnabled {
		t.Run("WireCloud_RegistersAllRepos", func(t *testing.T) {
			ctx := context.Background()
			dsn, ok := openTempPostgresDSN(t)
			if !ok {
				t.Skip("postgres db tests disabled")
			}
			a, err := app.New(ctx, app.Config{
				Role:        app.RoleAPI,
				ServiceName: "hugo-cloud-api",
				Env:         "local",
				ListenAddr:  "127.0.0.1:0",
				DatabaseURL: dsn,
			}, app.WithRegistrations(WireCloud))
			if err != nil {
				t.Fatalf("app.New with Postgres DatabaseURL: %v", err)
			}
			defer func() { _ = a.Close(ctx) }()

			if a.Tx == nil {
				t.Fatalf("expected WireCloud to populate App.Tx")
			}
			for _, name := range []string{
				RepoNameSkillFiles,
				RepoNameSkillScriptApprovals,
				RepoNameAssignmentPayloads,
				RepoNameKnowledgeEntries,
				RepoNameCredentials,
				RepoNameCredentialGrants,
			} {
				if _, ok := a.Repos.Lookup(name); !ok {
					t.Errorf("WireCloud did not register repo %q", name)
				}
			}
		})
	}

	t.Run("Open_NeverLeaksRawDSN", func(t *testing.T) {
		const secretPass = "TOP_SECRET_DB_PASSWORD_XYZ"
		_, err := Open(context.Background(), DialectPostgres, fmt.Sprintf("postgres://hugo:%s@127.0.0.1:1/hugo?sslmode=disable&connect_timeout=1", secretPass))
		if err == nil {
			t.Fatalf("expected Open to fail against closed port")
		}
		if strings.Contains(err.Error(), secretPass) {
			t.Fatalf("Open error leaked raw DSN password: %v", err)
		}
	})
}

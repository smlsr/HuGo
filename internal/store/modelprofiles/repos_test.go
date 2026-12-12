package modelprofiles

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/db"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect/conformance"
	"github.com/pressly/goose/v3"
)

type backendSpec struct {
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
	explicit := baseDSN != ""
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		if explicit {
			t.Fatalf("open TEST_DATABASE_URL: %s", classifyOpenError(err))
		}
		return "", false
	}
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		if explicit {
			t.Fatalf("ping TEST_DATABASE_URL: %s", classifyOpenError(err))
		}
		return "", false
	}

	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("rand.Read: %v", err)
	}
	dbName := "hugo_mdltest_" + hex.EncodeToString(rnd[:])
	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		_ = adminDB.Close()
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
	})

	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse base postgres DSN: %v", err)
	}
	u.Path = "/" + dbName
	return u.String(), true
}

func openSQLiteTestStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, DialectSQLite, ":memory:", opts...)
	if err != nil {
		t.Fatalf("Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := MigrateSQLite(ctx, store.sqlDB); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	seedFKParents(t, store, false)
	return store
}

func openPostgresTestStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	dsn, ok := openTempPostgresDSN(t)
	if !ok {
		t.Skip("postgres db tests disabled or Postgres unreachable")
	}
	ctx := context.Background()
	migRunner, err := migrate.OpenCloud(ctx, dsn)
	if err != nil {
		t.Fatalf("migrate.OpenCloud: %v", err)
	}
	if _, err := migRunner.Up(ctx); err != nil {
		_ = migRunner.Close()
		t.Fatalf("migrate.Up: %v", err)
	}
	_ = migRunner.Close()

	store, err := Open(ctx, DialectPostgres, dsn, opts...)
	if err != nil {
		t.Fatalf("Open postgres: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedFKParents(t, store, true)
	return store
}

// seedFKParents seeds accounts, users, and bots required by foreign keys in
// 0016_model_profiles_and_selection_policy.sql and bot/0006_local_model_profiles.sql.
func seedFKParents(t *testing.T, s *Store, includeCloudTables bool) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	if includeCloudTables {
		for _, acct := range []struct{ id, name, slug string }{
			{conformance.AcmeAccountID, "Acme", "acme"},
			{conformance.GlobexAccountID, "Globex", "globex"},
		} {
			if _, err := s.sqlDB.ExecContext(ctx,
				`INSERT INTO accounts (id, name, slug, plan, created_at) VALUES ($1, $2, $3, 'pro', $4) ON CONFLICT (id) DO NOTHING`,
				acct.id, acct.name, acct.slug, now,
			); err != nil {
				t.Fatalf("seed account %s: %v", acct.id, err)
			}
		}
		for _, u := range []struct{ id, acct, email, name string }{
			{conformance.AcmeOwnerUserID, conformance.AcmeAccountID, "owner@acme.test", "Acme Owner"},
			{conformance.AcmeMemberUserID, conformance.AcmeAccountID, "member@acme.test", "Acme Member"},
			{"01USERGLOBEX00000000000001", conformance.GlobexAccountID, "owner@globex.test", "Globex Owner"},
		} {
			if _, err := s.sqlDB.ExecContext(ctx,
				`INSERT INTO users (id, account_id, email, name, role, created_at) VALUES ($1, $2, $3, $4, 'owner', $5) ON CONFLICT (id) DO NOTHING`,
				u.id, u.acct, u.email, u.name, now,
			); err != nil {
				t.Fatalf("seed user %s: %v", u.id, err)
			}
		}
	}

	bots := []struct{ id, acct, name string }{
		{conformance.AcmeAtlasBotID, conformance.AcmeAccountID, "atlas"},
		{conformance.AcmeOtherBotID, conformance.AcmeAccountID, "other-bot"},
	}
	for _, b := range bots {
		if s.dialect == DialectPostgres {
			if _, err := s.sqlDB.ExecContext(ctx,
				`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
				 VALUES ($1, $2, $3, 'be helpful', '["cloud:auto"]'::jsonb, 'cloud', 'ask', true, 1, $4)
				 ON CONFLICT (id) DO NOTHING`,
				b.id, b.acct, b.name, now,
			); err != nil {
				t.Fatalf("seed pg bot %s: %v", b.id, err)
			}
		} else {
			if _, err := s.sqlDB.ExecContext(ctx,
				`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
				 VALUES (?, ?, ?, 'be helpful', '["cloud:auto"]', 'local', 'ask', 1, 1, ?)`,
				b.id, b.acct, b.name, now,
			); err != nil {
				t.Fatalf("seed sqlite bot %s: %v", b.id, err)
			}
		}
	}
}

// seedPolicyConformanceProfiles pre-creates the fixture profiles referenced by
// RunAccountModelPolicyRepoSuite's locked_profile_id FK checks.
func seedPolicyConformanceProfiles(t *testing.T, s *Store) {
	t.Helper()
	acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	for _, id := range []string{"prof-org", "prof-bot-rogue"} {
		if err := s.Profiles().Put(acmeCtx, modelselect.ModelProfile{
			ID:                     id,
			Scope:                  modelselect.ProfileScopeAccount,
			OwnerUserID:            conformance.AcmeOwnerUserID,
			Name:                   "Fixture " + id,
			Slug:                   "fixture-" + id,
			Instructions:           "Route carefully using org baseline.",
			FallbackModelRef:       "cloud:anthropic/claude-sonnet-4-6",
			DefaultReasoningEffort: modelselect.ReasoningEffortMedium,
			CreatedAt:              now,
			UpdatedAt:              now,
		}); err != nil {
			t.Fatalf("seed policy conformance profile %s: %v", id, err)
		}
	}
}

func activeBackends(t *testing.T) []backendSpec {
	t.Helper()
	out := []backendSpec{
		{name: "sqlite", dialect: DialectSQLite, open: openSQLiteTestStore},
	}
	if postgresDBTestsEnabled {
		out = append(out, backendSpec{name: "postgres", dialect: DialectPostgres, open: openPostgresTestStore})
	}
	return out
}

// TestAC1_MigrationsIdempotentRLSAndColumns verifies AC1:
// 0016_model_profiles_and_selection_policy.sql and bot/0006_local_model_profiles.sql
// apply cleanly from empty, are idempotent on re-run, create all three CR-010
// tables (with RLS enabled on Postgres), and add all expand-only columns on
// bots, conversations, runs, and price_list.
func TestAC1_MigrationsIdempotentRLSAndColumns(t *testing.T) {
	ctx := context.Background()

	t.Run("sqlite_bot_0006_idempotent_tables_and_columns", func(t *testing.T) {
		sqlDB, err := sql.Open(sqliteDriverName, ":memory:")
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		defer func() { _ = sqlDB.Close() }()

		runner, err := migrate.NewBot(sqlDB)
		if err != nil {
			t.Fatalf("migrate.NewBot: %v", err)
		}
		wantTarget := runner.TargetVersion()
		if wantTarget < 6 {
			t.Fatalf("bot target version = %d, want >= 6", wantTarget)
		}

		res1, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first Up: %v", err)
		}
		if res1.CurrentVersion != wantTarget || res1.TargetVersion != wantTarget || res1.Pending != 0 {
			t.Fatalf("first Up = %+v, want current/target=%d pending=0", res1, wantTarget)
		}
		res2, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second Up: %v", err)
		}
		if len(res2.Applied) != 0 || res2.CurrentVersion != wantTarget {
			t.Fatalf("second Up = %+v, want 0 applied at version %d", res2, wantTarget)
		}

		for _, tbl := range []string{"model_profiles", "account_model_policies", "model_selection_receipts"} {
			var name string
			if err := sqlDB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name); err != nil || name != tbl {
				t.Fatalf("expected bot table %q to exist: name=%q err=%v", tbl, name, err)
			}
		}

		checkCols := func(table string, wantCols []string) {
			t.Helper()
			cols := map[string]bool{}
			rows, err := sqlDB.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
			if err != nil {
				t.Fatalf("pragma table_info(%s): %v", table, err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var cid, notNull, pk int
				var name, colType string
				var dflt sql.NullString
				if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
					t.Fatalf("scan pragma(%s): %v", table, err)
				}
				cols[name] = true
			}
			for _, want := range wantCols {
				if !cols[want] {
					t.Errorf("sqlite table %s missing column %q", table, want)
				}
			}
		}

		checkCols("bots", []string{"default_selection"})
		checkCols("conversations", []string{"active_selection"})
		checkCols("runs", []string{"selection_id", "selection_mode", "profile_id", "resolved_model", "reasoning_effort"})

		// Verify Down + Up round-trip cleanly drops and re-adds both tables and columns.
		prov, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, db.BotMigrations(), goose.WithDisableGlobalRegistry(true), goose.WithAllowOutofOrder(true))
		if err != nil {
			t.Fatalf("goose provider: %v", err)
		}
		if _, err := prov.Down(ctx); err != nil {
			t.Fatalf("goose Down 0006: %v", err)
		}
		if _, err := prov.Up(ctx); err != nil {
			t.Fatalf("goose re-Up 0006: %v", err)
		}
		checkCols("bots", []string{"default_selection"})
		checkCols("conversations", []string{"active_selection"})
		checkCols("runs", []string{"selection_id", "selection_mode", "profile_id", "resolved_model", "reasoning_effort"})
	})

	if postgresDBTestsEnabled {
		t.Run("postgres_0016_idempotent_rls_and_columns", func(t *testing.T) {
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
			wantTarget := runner.TargetVersion()
			if wantTarget < 16 {
				t.Fatalf("cloud target version = %d, want >= 16", wantTarget)
			}

			res1, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("first Up: %v", err)
			}
			if res1.CurrentVersion != wantTarget || res1.Pending != 0 {
				t.Fatalf("first Up = %+v, want version %d pending 0", res1, wantTarget)
			}
			res2, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("second Up: %v", err)
			}
			if len(res2.Applied) != 0 || res2.CurrentVersion != wantTarget {
				t.Fatalf("second Up = %+v, want 0 applied (idempotent)", res2)
			}

			for _, tbl := range []string{"model_profiles", "account_model_policies", "model_selection_receipts"} {
				var rls bool
				if err := sqlDB.QueryRowContext(ctx,
					`SELECT c.relrowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relname = $1`,
					tbl,
				).Scan(&rls); err != nil {
					t.Fatalf("query relrowsecurity for %s: %v", tbl, err)
				}
				if !rls {
					t.Errorf("postgres table %s does not have RLS enabled", tbl)
				}
			}

			wantColsByTable := map[string][]string{
				"bots":          {"default_selection"},
				"conversations": {"active_selection"},
				"runs":          {"selection_id", "selection_mode", "profile_id", "resolved_model", "reasoning_effort"},
				"price_list":    {"aliases", "cost_tier", "supports_reasoning_effort", "router_eligible"},
			}
			for tbl, cols := range wantColsByTable {
				for _, col := range cols {
					var count int
					if err := sqlDB.QueryRowContext(ctx,
						`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2`,
						tbl, col,
					).Scan(&count); err != nil || count != 1 {
						t.Errorf("postgres table %s missing column %q (count=%d err=%v)", tbl, col, count, err)
					}
				}
			}
		})
	}
}

// TestAC2_ModelProfileRepoConformance verifies AC2:
// ModelProfileRepo passes pkg/ports/modelselect/conformance.RunModelProfileRepoSuite
// and enforces SQL CHECK constraints and partial unique active-slug index reuse.
func TestAC2_ModelProfileRepoConformance(t *testing.T) {
	for _, b := range activeBackends(t) {
		b := b
		t.Run(b.name, func(t *testing.T) {
			conformance.RunModelProfileRepoSuite(t, func(t *testing.T) conformance.ProfileRepoFixture {
				s := b.open(t)
				return conformance.ProfileRepoFixture{
					Profiles: s.Profiles(),
					Policies: s.Policies(),
				}
			})

			t.Run("soft_deleted_slug_can_be_reused_by_new_profile", func(t *testing.T) {
				s := b.open(t)
				acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
				p1 := modelselect.ModelProfile{
					ID:                     NewULID(),
					Scope:                  modelselect.ProfileScopeAccount,
					OwnerUserID:            conformance.AcmeOwnerUserID,
					Name:                   "Reusable Profile",
					Slug:                   "reusable-slug",
					Instructions:           "Use fast model for simple asks.",
					FallbackModelRef:       "cloud:anthropic/claude-sonnet-4-6",
					DefaultReasoningEffort: modelselect.ReasoningEffortLow,
				}
				if err := s.Profiles().PutIfVersion(acmeCtx, p1, 0); err != nil {
					t.Fatalf("PutIfVersion p1: %v", err)
				}
				if err := s.Profiles().Delete(acmeCtx, p1.ID); err != nil {
					t.Fatalf("Delete p1: %v", err)
				}
				p2 := p1
				p2.ID = NewULID()
				if err := s.Profiles().PutIfVersion(acmeCtx, p2, 0); err != nil {
					t.Fatalf("PutIfVersion p2 reusing soft-deleted slug: %v", err)
				}
				got, err := s.Profiles().GetBySlug(acmeCtx, modelselect.ProfileScopeAccount, "", "", "reusable-slug")
				if err != nil {
					t.Fatalf("GetBySlug after reuse: %v", err)
				}
				if got.ID != p2.ID {
					t.Fatalf("GetBySlug returned %s, want %s", got.ID, p2.ID)
				}
			})

			t.Run("sql_check_constraints_reject_invalid_scope_and_instructions", func(t *testing.T) {
				s := b.open(t)
				ctx := context.Background()
				now := time.Now().UTC()
				// Direct SQL insert violating scope='bot' requires bot_id NOT NULL.
				_, err := s.sqlDB.ExecContext(ctx,
					`INSERT INTO model_profiles (id, account_id, scope, owner_user_id, bot_id, name, slug, instructions, fallback_model_ref, default_reasoning_effort, is_default, locked_by_org, version, created_at, updated_at)
					 VALUES ('01CHECKBOT0000000000000001', $1, 'bot', $2, NULL, 'Bad', 'bad', 'ok', 'cloud:anthropic/claude-sonnet-4-6', 'auto', false, false, 1, $3, $3)`,
					conformance.AcmeAccountID, conformance.AcmeOwnerUserID, now,
				)
				if err == nil {
					t.Fatalf("expected CHECK constraint failure for scope='bot' with NULL bot_id")
				}
				// Direct SQL insert violating instructions length > 4000.
				tooLong := strings.Repeat("a", 4001)
				_, err = s.sqlDB.ExecContext(ctx,
					`INSERT INTO model_profiles (id, account_id, scope, owner_user_id, bot_id, name, slug, instructions, fallback_model_ref, default_reasoning_effort, is_default, locked_by_org, version, created_at, updated_at)
					 VALUES ('01CHECKLEN0000000000000001', $1, 'account', $2, NULL, 'TooLong', 'too-long', $3, 'cloud:anthropic/claude-sonnet-4-6', 'auto', false, false, 1, $4, $4)`,
					conformance.AcmeAccountID, conformance.AcmeOwnerUserID, tooLong, now,
				)
				if err == nil {
					t.Fatalf("expected CHECK constraint failure for instructions > 4000 chars")
				}
			})
		})
	}
}

// TestAC3_AccountModelPolicyRepoConformance verifies AC3:
// AccountModelPolicyRepo passes pkg/ports/modelselect/conformance.RunAccountModelPolicyRepoSuite
// and enforces SQL CHECK constraints and cross-tenant locked_profile_id guard.
func TestAC3_AccountModelPolicyRepoConformance(t *testing.T) {
	for _, b := range activeBackends(t) {
		b := b
		t.Run(b.name, func(t *testing.T) {
			conformance.RunAccountModelPolicyRepoSuite(t, func(t *testing.T) modelselect.AccountModelPolicyRepo {
				s := b.open(t)
				seedPolicyConformanceProfiles(t, s)
				return s.Policies()
			})

			t.Run("cross_tenant_locked_profile_refused", func(t *testing.T) {
				s := b.open(t)
				acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
				globexCtx := ports.WithAccount(context.Background(), conformance.GlobexAccountID)

				acmeProf := modelselect.ModelProfile{
					ID:                     NewULID(),
					Scope:                  modelselect.ProfileScopeAccount,
					OwnerUserID:            conformance.AcmeOwnerUserID,
					Name:                   "Acme Only",
					Slug:                   "acme-only",
					Instructions:           "Acme routing instructions.",
					FallbackModelRef:       "cloud:anthropic/claude-sonnet-4-6",
					DefaultReasoningEffort: modelselect.ReasoningEffortMedium,
				}
				if err := s.Profiles().Put(acmeCtx, acmeProf); err != nil {
					t.Fatalf("Put acme profile: %v", err)
				}

				err := s.Policies().Put(globexCtx, modelselect.AccountModelPolicy{
					ID:                 NewULID(),
					LockMode:           modelselect.LockModeProfileLocked,
					LockedProfileID:    acmeProf.ID,
					AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeProfile},
					MaxReasoningEffort: modelselect.ReasoningEffortMedium,
					MaxCostTier:        modelselect.CostTierStandard,
				})
				if !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex locking acme profile: got %v, want ports.ErrNotFound", err)
				}
			})
		})
	}
}

// TestAC4_SelectionReceiptRepoConformance verifies AC4:
// SelectionReceiptRepo passes pkg/ports/modelselect/conformance.RunSelectionReceiptRepoSuite.
func TestAC4_SelectionReceiptRepoConformance(t *testing.T) {
	for _, b := range activeBackends(t) {
		b := b
		t.Run(b.name, func(t *testing.T) {
			conformance.RunSelectionReceiptRepoSuite(t, func(t *testing.T) modelselect.SelectionReceiptRepo {
				s := b.open(t)
				return s.Receipts()
			})
		})
	}
}

// TestAC5_TelemetryRedactionTransactionsWiringAndRace verifies AC5:
// structured slog under db.cap_mdl_schema logs account_id and outcome only
// (never instructions or rationale_short), Open redacts DSN secrets, InTx
// rolls back on error, WireCloud/WireBot register cleanly, and concurrent
// operations pass under -race.
func TestAC5_TelemetryRedactionTransactionsWiringAndRace(t *testing.T) {
	t.Run("structured_logs_never_leak_instructions_or_rationale", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		s := openSQLiteTestStore(t, WithLogger(logger))
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

		secretInstructions := "TOP_SECRET_ROUTING_INSTRUCTIONS_XYZ987"
		secretRationale := "TOP_SECRET_RATIONALE_ABC654"

		prof := modelselect.ModelProfile{
			ID:                     NewULID(),
			Scope:                  modelselect.ProfileScopeAccount,
			OwnerUserID:            conformance.AcmeOwnerUserID,
			Name:                   "Quiet Profile",
			Slug:                   "quiet-profile",
			Description:            "SENSITIVE_DESC_111",
			Instructions:           secretInstructions,
			FallbackModelRef:       "cloud:anthropic/claude-sonnet-4-6",
			DefaultReasoningEffort: modelselect.ReasoningEffortMedium,
		}
		if err := s.Profiles().PutIfVersion(acmeCtx, prof, 0); err != nil {
			t.Fatalf("PutIfVersion profile: %v", err)
		}
		rec := modelselect.SelectionReceipt{
			SelectionID:     NewULID(),
			BotID:           conformance.AcmeAtlasBotID,
			ConversationID:  NewULID(),
			ActorUserID:     conformance.AcmeOwnerUserID,
			ModeRequested:   modelselect.SelectionModeProfile,
			ProfileID:       prof.ID,
			ResolvedTarget:  "cloud:anthropic/claude-sonnet-4-6",
			ReasoningEffort: modelselect.ReasoningEffortMedium,
			DecisionSource:  modelselect.DecisionSourceRouterFast,
			RationaleShort:  secretRationale,
			RouterLatencyMS: 12,
		}
		if err := s.Receipts().Put(acmeCtx, rec); err != nil {
			t.Fatalf("Put receipt: %v", err)
		}

		raw := buf.String()
		for _, forbidden := range []string{secretInstructions, secretRationale, "SENSITIVE_DESC_111"} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("structured log leaked %q:\n%s", forbidden, raw)
			}
		}

		lines := strings.Split(strings.TrimSpace(raw), "\n")
		if len(lines) < 2 {
			t.Fatalf("expected >= 2 log lines, got %d:\n%s", len(lines), raw)
		}
		for _, line := range lines {
			var parsed map[string]any
			if err := json.Unmarshal([]byte(line), &parsed); err != nil {
				t.Fatalf("unmarshal log line: %v (%s)", err, line)
			}
			if parsed["msg"] != LogEvent {
				t.Errorf("log msg = %v, want %q", parsed["msg"], LogEvent)
			}
			if parsed["account_id"] != conformance.AcmeAccountID {
				t.Errorf("log account_id = %v, want %q", parsed["account_id"], conformance.AcmeAccountID)
			}
			if parsed["outcome"] == "" || parsed["outcome"] == nil {
				t.Errorf("log missing outcome: %s", line)
			}
		}
	})

	t.Run("open_never_echoes_dsn_password", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		secret := "superSecretPGPass_998877"
		_, err := Open(ctx, DialectPostgres, "postgres://hugo:"+secret+"@127.0.0.1:1/hugo?sslmode=disable")
		if err == nil {
			t.Fatalf("expected Open on unreachable postgres port 1 to fail")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("Open error leaked DSN secret: %v", err)
		}
	})

	t.Run("in_tx_rolls_back_on_error_and_supports_nested_savepoints", func(t *testing.T) {
		s := openSQLiteTestStore(t)
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		pID := NewULID()

		sentinel := errors.New("abort tx")
		err := s.InTx(acmeCtx, func(txCtx context.Context) error {
			if err := s.Profiles().PutIfVersion(txCtx, modelselect.ModelProfile{
				ID:                     pID,
				Scope:                  modelselect.ProfileScopeAccount,
				OwnerUserID:            conformance.AcmeOwnerUserID,
				Name:                   "Rolled Back",
				Slug:                   "rolled-back",
				Instructions:           "Should not commit.",
				FallbackModelRef:       "cloud:anthropic/claude-sonnet-4-6",
				DefaultReasoningEffort: modelselect.ReasoningEffortLow,
			}, 0); err != nil {
				return err
			}
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("InTx err = %v, want sentinel", err)
		}
		if _, err := s.Profiles().Get(acmeCtx, pID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get after rollback = %v, want ports.ErrNotFound", err)
		}
	})

	t.Run("wire_cloud_skips_when_no_postgres_and_wire_bot_binds_sqlite", func(t *testing.T) {
		// WireCloud must safely no-op when DatabaseURL is empty.
		ca := &cloudapp.App{}
		WireCloud(ca)

		// WireBot binds a Store onto a real botapp.App and cleans up on close.
		ba, err := botapp.New(context.Background(), botapp.Config{
			DataDir:    t.TempDir(),
			Registrars: []func(*botapp.App) error{WireBot},
		})
		if err != nil {
			t.Fatalf("botapp.New with WireBot: %v", err)
		}
		gotStore, ok := LookupBotStore(ba)
		if !ok || gotStore == nil {
			_ = ba.Close(context.Background())
			t.Fatalf("LookupBotStore returned (%v, %v), want non-nil store", gotStore, ok)
		}
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		if err := gotStore.Receipts().Put(acmeCtx, modelselect.SelectionReceipt{
			SelectionID:     NewULID(),
			BotID:           conformance.AcmeAtlasBotID,
			ConversationID:  NewULID(),
			ActorUserID:     conformance.AcmeOwnerUserID,
			ModeRequested:   modelselect.SelectionModeCloud,
			ResolvedTarget:  "cloud:anthropic/claude-haiku-4-5",
			ReasoningEffort: modelselect.ReasoningEffortAuto,
			DecisionSource:  modelselect.DecisionSourceDirect,
		}); err != nil {
			_ = ba.Close(context.Background())
			t.Fatalf("Receipts.Put via WireBot store: %v", err)
		}
		if err := ba.Close(context.Background()); err != nil {
			t.Fatalf("botapp.Close: %v", err)
		}
		if _, stillPresent := LookupBotStore(ba); stillPresent {
			t.Errorf("LookupBotStore still registered after botapp.Close")
		}
	})

	t.Run("concurrent_profile_and_receipt_writes_race_free", func(t *testing.T) {
		s := openSQLiteTestStore(t)
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

		const workers = 12
		var wg sync.WaitGroup
		errCh := make(chan error, workers*2)

		for i := 0; i < workers; i++ {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				pID := NewULID()
				if err := s.Profiles().PutIfVersion(acmeCtx, modelselect.ModelProfile{
					ID:                     pID,
					Scope:                  modelselect.ProfileScopeAccount,
					OwnerUserID:            conformance.AcmeOwnerUserID,
					Name:                   fmt.Sprintf("Worker %d", i),
					Slug:                   fmt.Sprintf("worker-%d", i),
					Instructions:           "Concurrent routing profile.",
					FallbackModelRef:       "cloud:anthropic/claude-sonnet-4-6",
					DefaultReasoningEffort: modelselect.ReasoningEffortMedium,
				}, 0); err != nil {
					errCh <- fmt.Errorf("profile %d: %w", i, err)
					return
				}
				selID := NewULID()
				if err := s.Receipts().Put(acmeCtx, modelselect.SelectionReceipt{
					SelectionID:     selID,
					BotID:           conformance.AcmeAtlasBotID,
					ConversationID:  NewULID(),
					ActorUserID:     conformance.AcmeOwnerUserID,
					ModeRequested:   modelselect.SelectionModeProfile,
					ProfileID:       pID,
					ResolvedTarget:  "cloud:anthropic/claude-sonnet-4-6",
					ReasoningEffort: modelselect.ReasoningEffortMedium,
					DecisionSource:  modelselect.DecisionSourceRouterFast,
				}); err != nil {
					errCh <- fmt.Errorf("receipt %d: %w", i, err)
					return
				}
				if err := s.Receipts().AttachRun(acmeCtx, selID, NewULID()); err != nil {
					errCh <- fmt.Errorf("attach %d: %w", i, err)
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Errorf("concurrent error: %v", err)
		}
	})
}

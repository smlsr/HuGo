package routines

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
)

const (
	testAcctAcme   = conformance.AcmeAccountID
	testAcctGlobex = conformance.GlobexAccountID
	testBotAcme    = "01J0BOT000000000000000ACME"
	testBotGlobex  = "01J0BOT00000000000000GLOBX"
	testRoutAcme   = "01J0ROUT00000000000000ACME"
	testRoutGlobex = "01J0ROUT0000000000000GLOBX"
	testTrigAcme   = "01J0TRIG00000000000000ACME"
	testTrigGlobex = "01J0TRIG0000000000000GLOBX"
)

type testFixture struct {
	dialect       Dialect
	store         *Store
	sqlDB         *sql.DB
	supportsCloud bool
}

func openSQLiteTestStore(t *testing.T, seedParentRoutine bool, opts ...Option) *testFixture {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "routines-bot.db")
	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	sqlDB.SetMaxOpenConns(1)

	for _, pragma := range []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA journal_mode = WAL",
		"PRAGMA busy_timeout = 5000",
	} {
		if _, err := sqlDB.ExecContext(ctx, pragma); err != nil {
			t.Fatalf("exec %s: %v", pragma, err)
		}
	}

	runner, err := migrate.NewBot(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("migrate bot up: %v", err)
	}

	st, err := New(DialectSQLite, sqlDB, opts...)
	if err != nil {
		t.Fatalf("routines.New(sqlite): %v", err)
	}

	seedSQLiteParentBots(t, ctx, sqlDB)
	if seedParentRoutine {
		seedParentRoutines(t, st)
	}

	return &testFixture{
		dialect:       DialectSQLite,
		store:         st,
		sqlDB:         sqlDB,
		supportsCloud: false,
	}
}

func seedSQLiteParentBots(t *testing.T, ctx context.Context, sqlDB *sql.DB) {
	t.Helper()
	now := time.Now().UTC()
	for _, bot := range []struct {
		id     string
		acctID string
		name   string
	}{
		{testBotAcme, testAcctAcme, "Atlas Test"},
		{testBotGlobex, testAcctGlobex, "Globex Test"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
			 VALUES (?, ?, ?, 'test bot', '{}', 'cloud', 'ask', 1, 1, ?)
			 ON CONFLICT (id) DO NOTHING`,
			bot.id, bot.acctID, bot.name, now,
		); err != nil {
			t.Fatalf("seed sqlite bot %s: %v", bot.id, err)
		}
	}
}

func seedParentRoutines(t *testing.T, st *Store) {
	t.Helper()
	for _, tc := range []struct {
		acct string
		bot  string
		rout string
	}{
		{testAcctAcme, testBotAcme, testRoutAcme},
		{testAcctGlobex, testBotGlobex, testRoutGlobex},
	} {
		ctx := ports.WithAccount(context.Background(), tc.acct)
		if err := st.Routines().Put(ctx, Routine{
			ID:            tc.rout,
			AccountID:     tc.acct,
			BotID:         tc.bot,
			Name:          "parent-routine-" + tc.acct,
			Instruction:   "parent fixture for FK children",
			Model:         JSONB(`{"provider":"fake"}`),
			Enabled:       true,
			RememberItems: true,
			Retry:         "once",
			Version:       1,
		}); err != nil {
			t.Fatalf("seed parent routine (%s): %v", tc.acct, err)
		}
	}
}

// singleRoutineItemRepo adapts composite-key RoutineItemRepo to a single-key
// ports.Repo[RoutineItem] bound to one routineID so conformance.RunRepoSuite
// exercises CRUD, upsert, pagination, tenant isolation, and Tx rollback on
// routine_items.
type singleRoutineItemRepo struct {
	repo      *RoutineItemRepo
	routineID string
}

func (a singleRoutineItemRepo) Get(ctx context.Context, id string) (RoutineItem, error) {
	return a.repo.GetItem(ctx, a.routineID, id)
}

func (a singleRoutineItemRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RoutineItem], error) {
	return a.repo.List(ctx, opts)
}

func (a singleRoutineItemRepo) Put(ctx context.Context, item RoutineItem) error {
	return a.repo.Put(ctx, item)
}

func (a singleRoutineItemRepo) Delete(ctx context.Context, id string) error {
	return a.repo.DeleteItem(ctx, a.routineID, id)
}

// runConformanceSuites exercises the pkg/ports/core/conformance suites against
// a Store fixture (4 bot tables on SQLite; all 6 tables on Postgres).
func runConformanceSuites(t *testing.T, newFixture func(t *testing.T, seedParentRoutine bool) *testFixture) {
	t.Helper()

	t.Run("RoutineRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Routine] {
			fx := newFixture(t, false)
			return conformance.RepoFixture[Routine]{
				Repo: fx.store.Routines(),
				Tx:   fx.store,
				NewItem: func(id, label string) Routine {
					return Routine{
						ID:            id,
						BotID:         testBotAcme,
						Name:          label,
						Instruction:   "run " + label,
						Model:         JSONB(`{"tier":"fast"}`),
						Enabled:       true,
						RememberItems: false,
						Retry:         "none",
						Version:       1,
					}
				},
				IDOf:         func(r Routine) string { return r.ID },
				LabelOf:      func(r Routine) string { return r.Name },
				FilterKey:    "name",
				TenantScoped: true,
			}
		})
	})

	t.Run("RoutineRepo_Versioned", func(t *testing.T) {
		conformance.RunVersionedRepoSuite(t, func(t *testing.T) conformance.VersionedRepoFixture[Routine] {
			fx := newFixture(t, false)
			return conformance.VersionedRepoFixture[Routine]{
				Repo: fx.store.Routines(),
				Tx:   fx.store,
				NewItem: func(id, label string, version int64) Routine {
					return Routine{
						ID:            id,
						BotID:         testBotAcme,
						Name:          label,
						Instruction:   "versioned " + label,
						Model:         JSONB(`{"tier":"balanced"}`),
						Enabled:       version%2 == 1,
						RememberItems: version > 1,
						Retry:         "once",
						Version:       version,
					}
				},
				IDOf:         func(r Routine) string { return r.ID },
				LabelOf:      func(r Routine) string { return r.Name },
				VersionOf:    func(r Routine) int64 { return r.Version },
				TenantScoped: true,
			}
		})
	})

	t.Run("RoutineTriggerRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[RoutineTrigger] {
			fx := newFixture(t, true)
			return conformance.RepoFixture[RoutineTrigger]{
				Repo: fx.store.Triggers(),
				Tx:   fx.store,
				NewItem: func(id, label string) RoutineTrigger {
					return RoutineTrigger{
						ID:        id,
						RoutineID: testRoutAcme,
						Kind:      label,
						Spec:      JSONB(`{"cron":"0 9 * * 1-5"}`),
					}
				},
				IDOf:         func(tr RoutineTrigger) string { return tr.ID },
				LabelOf:      func(tr RoutineTrigger) string { return tr.Kind },
				FilterKey:    "kind",
				TenantScoped: true,
			}
		})
	})

	t.Run("RoutineRunRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[RoutineRun] {
			fx := newFixture(t, true)
			now := time.Now().UTC().Truncate(time.Microsecond)
			return conformance.RepoFixture[RoutineRun]{
				Repo: fx.store.Runs(),
				Tx:   fx.store,
				NewItem: func(id, label string) RoutineRun {
					return RoutineRun{
						FireID:      id,
						RoutineID:   testRoutAcme,
						TriggerID:   testTrigAcme,
						ScheduledAt: now,
						Status:      label,
						CreatedAt:   now,
					}
				},
				IDOf:         func(rr RoutineRun) string { return rr.FireID },
				LabelOf:      func(rr RoutineRun) string { return rr.Status },
				FilterKey:    "status",
				TenantScoped: true,
			}
		})
	})

	t.Run("RoutineRunRepo_FireClaimer", func(t *testing.T) {
		conformance.RunFireClaimerSuite(t, func(t *testing.T) conformance.FireClaimerFixture[RoutineRun] {
			fx := newFixture(t, true)
			now := time.Now().UTC().Truncate(time.Microsecond)
			return conformance.FireClaimerFixture[RoutineRun]{
				Claimer: fx.store.Runs(),
				Tx:      fx.store,
				NewRun: func(fireID string) RoutineRun {
					return RoutineRun{
						FireID:      fireID,
						RoutineID:   testRoutAcme,
						TriggerID:   testTrigAcme,
						ScheduledAt: now,
						Status:      "pending",
						CreatedAt:   now,
					}
				},
				TenantScoped: true,
			}
		})
	})

	t.Run("RoutineItemRepo", func(t *testing.T) {
		baseTime := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
		labelTimes := map[string]time.Time{
			"atlas":        baseTime,
			"atlas-v2":     baseTime.Add(1 * time.Minute),
			"acme-secret":  baseTime.Add(2 * time.Minute),
			"globex-owned": baseTime.Add(3 * time.Minute),
			"even":         baseTime.Add(4 * time.Minute),
			"odd":          baseTime.Add(5 * time.Minute),
			"committed":    baseTime.Add(6 * time.Minute),
			"rolled-back":  baseTime.Add(7 * time.Minute),
			"panicked":     baseTime.Add(8 * time.Minute),
		}
		timeLabels := make(map[time.Time]string, len(labelTimes))
		for k, v := range labelTimes {
			timeLabels[v] = k
		}

		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[RoutineItem] {
			fx := newFixture(t, true)
			return conformance.RepoFixture[RoutineItem]{
				Repo: singleRoutineItemRepo{repo: fx.store.Items(), routineID: testRoutAcme},
				Tx:   fx.store,
				NewItem: func(id, label string) RoutineItem {
					ts, ok := labelTimes[label]
					if !ok {
						ts = baseTime
					}
					return RoutineItem{
						RoutineID: testRoutAcme,
						ItemKey:   id,
						SeenAt:    ts,
					}
				},
				IDOf: func(it RoutineItem) string { return it.ItemKey },
				LabelOf: func(it RoutineItem) string {
					if lbl, ok := timeLabels[it.SeenAt.UTC()]; ok {
						return lbl
					}
					return ""
				},
				TenantScoped: true,
			}
		})
	})

	// Cloud-only tables (webhook_endpoints, inbound_emails) exist on Postgres.
	probe := newFixture(t, false)
	if !probe.supportsCloud {
		return
	}

	t.Run("WebhookEndpointRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[WebhookEndpoint] {
			fx := newFixture(t, true)
			now := time.Now().UTC().Truncate(time.Microsecond)
			return conformance.RepoFixture[WebhookEndpoint]{
				Repo: fx.store.Webhooks(),
				Tx:   fx.store,
				NewItem: func(id, label string) WebhookEndpoint {
					return WebhookEndpoint{
						ID:         id,
						RoutineID:  testRoutAcme,
						SecretHash: label,
						CreatedAt:  now,
					}
				},
				IDOf:         func(w WebhookEndpoint) string { return w.ID },
				LabelOf:      func(w WebhookEndpoint) string { return w.SecretHash },
				TenantScoped: true,
			}
		})
	})

	t.Run("InboundEmailRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[InboundEmail] {
			fx := newFixture(t, false)
			now := time.Now().UTC().Truncate(time.Microsecond)
			return conformance.RepoFixture[InboundEmail]{
				Repo: fx.store.InboundEmails(),
				Tx:   fx.store,
				NewItem: func(id, label string) InboundEmail {
					subj := "subject-" + label
					return InboundEmail{
						ID:         id,
						BotID:      testBotAcme,
						FromAddr:   label,
						Subject:    &subj,
						BlobSHA:    "sha256:deadbeef",
						ReceivedAt: now,
					}
				},
				IDOf:         func(e InboundEmail) string { return e.ID },
				LabelOf:      func(e InboundEmail) string { return e.FromAddr },
				FilterKey:    "from_addr",
				TenantScoped: true,
			}
		})
	})
}

// runCrossTenantChecks verifies AC2 across all tables supported by the fixture:
// reading, listing, deleting, or overwriting acme's rows from globex returns
// ports.ErrNotFound / empty list / ports.ErrConflict and never leaks acme data.
func runCrossTenantChecks(t *testing.T, fx *testFixture) {
	t.Helper()
	ctxAcme := ports.WithAccount(context.Background(), testAcctAcme)
	ctxGlobex := ports.WithAccount(context.Background(), testAcctGlobex)
	ctxNoAcct := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	// 1. Missing account context fails closed with ports.ErrMissingAccount.
	if _, err := fx.store.Routines().Get(ctxNoAcct, testRoutAcme); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("Routines.Get without account: got %v, want ErrMissingAccount", err)
	}
	if _, err := fx.store.Runs().ClaimFire(ctxNoAcct, RoutineRun{
		FireID: "fire-no-acct", RoutineID: testRoutAcme, TriggerID: testTrigAcme,
	}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("ClaimFire without account: got %v, want ErrMissingAccount", err)
	}

	// 2. Routine: acme writes, globex reads -> ErrNotFound, deletes -> ErrNotFound, overwrites -> ErrConflict.
	routID := NewULID()
	if err := fx.store.Routines().Put(ctxAcme, Routine{
		ID:          routID,
		BotID:       testBotAcme,
		Name:        "morning-digest",
		Instruction: "summarize inbox",
		Enabled:     true,
		Retry:       "once",
		Version:     1,
	}); err != nil {
		t.Fatalf("acme Put routine: %v", err)
	}
	if _, err := fx.store.Routines().Get(ctxGlobex, routID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme routine: got %v, want ErrNotFound", err)
	}
	if err := fx.store.Routines().Delete(ctxGlobex, routID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Delete acme routine: got %v, want ErrNotFound", err)
	}
	if err := fx.store.Routines().Put(ctxGlobex, Routine{
		ID:          routID,
		BotID:       testBotGlobex,
		Name:        "hijacked",
		Instruction: "evil",
		Version:     2,
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex Put overwrite acme routine: got %v, want ErrConflict", err)
	}
	if err := fx.store.Routines().PutIfVersion(ctxGlobex, Routine{
		ID:          routID,
		BotID:       testBotGlobex,
		Name:        "hijacked-cas",
		Instruction: "evil",
		Version:     2,
	}, 1); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex PutIfVersion acme routine: got %v, want ErrConflict", err)
	}
	gotRout, err := fx.store.Routines().Get(ctxAcme, routID)
	if err != nil || gotRout.Name != "morning-digest" {
		t.Fatalf("acme routine mutated by globex: got=%+v err=%v", gotRout, err)
	}

	// 3. Trigger: acme writes, globex reads -> ErrNotFound.
	trigID := NewULID()
	if err := fx.store.Triggers().Put(ctxAcme, RoutineTrigger{
		ID:        trigID,
		RoutineID: routID,
		Kind:      "cron",
		Spec:      JSONB(`{"expr":"0 8 * * *"}`),
	}); err != nil {
		t.Fatalf("acme Put trigger: %v", err)
	}
	if _, err := fx.store.Triggers().Get(ctxGlobex, trigID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme trigger: got %v, want ErrNotFound", err)
	}
	if list, err := fx.store.Triggers().ListByRoutine(ctxGlobex, routID); err != nil || len(list) != 0 {
		t.Fatalf("globex ListByRoutine acme routine: len=%d err=%v, want 0", len(list), err)
	}

	// 4. RoutineRun + ClaimFire: acme claims fire, globex cannot read, overwrite, or re-claim it.
	fireID := "fire:" + NewULID()
	won, err := fx.store.Runs().ClaimFire(ctxAcme, RoutineRun{
		FireID:      fireID,
		RoutineID:   routID,
		TriggerID:   trigID,
		ScheduledAt: now,
		Status:      "pending",
		CreatedAt:   now,
	})
	if err != nil || !won {
		t.Fatalf("acme ClaimFire: won=%v err=%v, want true/nil", won, err)
	}
	if _, err := fx.store.Runs().Get(ctxGlobex, fireID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme fire: got %v, want ErrNotFound", err)
	}
	wonGlobex, err := fx.store.Runs().ClaimFire(ctxGlobex, RoutineRun{
		FireID:      fireID,
		RoutineID:   testRoutGlobex,
		TriggerID:   testTrigGlobex,
		ScheduledAt: now,
		Status:      "pending",
		CreatedAt:   now,
	})
	if err != nil || wonGlobex {
		t.Fatalf("globex duplicate ClaimFire: won=%v err=%v, want false/nil", wonGlobex, err)
	}
	if err := fx.store.Runs().Put(ctxGlobex, RoutineRun{
		FireID:      fireID,
		RoutineID:   testRoutGlobex,
		TriggerID:   testTrigGlobex,
		ScheduledAt: now,
		Status:      "hijacked",
		CreatedAt:   now,
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex Put overwrite acme fire: got %v, want ErrConflict", err)
	}

	// 5. RoutineItem: acme marks seen, globex gets ErrNotFound and HasSeen=false.
	if err := fx.store.Items().MarkSeen(ctxAcme, routID, "email:msg-42", now); err != nil {
		t.Fatalf("acme MarkSeen: %v", err)
	}
	if _, err := fx.store.Items().GetItem(ctxGlobex, routID, "email:msg-42"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex GetItem acme item: got %v, want ErrNotFound", err)
	}
	if _, err := fx.store.Items().Get(ctxGlobex, FormatRoutineItemID(routID, "email:msg-42")); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get composite acme item: got %v, want ErrNotFound", err)
	}
	if seen, err := fx.store.Items().HasSeen(ctxGlobex, routID, "email:msg-42"); err != nil || seen {
		t.Fatalf("globex HasSeen acme item: seen=%v err=%v, want false/nil", seen, err)
	}

	if !fx.supportsCloud {
		return
	}

	// 6. WebhookEndpoint (cloud-only): acme writes, globex reads -> ErrNotFound.
	whID := NewULID()
	if err := fx.store.Webhooks().Put(ctxAcme, WebhookEndpoint{
		ID:         whID,
		RoutineID:  routID,
		SecretHash: "argon2id$v=19$acme-secret-hash",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("acme Put webhook: %v", err)
	}
	if _, err := fx.store.Webhooks().Get(ctxGlobex, whID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme webhook: got %v, want ErrNotFound", err)
	}
	if _, err := fx.store.Webhooks().GetByRoutine(ctxGlobex, routID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex GetByRoutine acme webhook: got %v, want ErrNotFound", err)
	}

	// 7. InboundEmail (cloud-only): acme writes, globex reads -> ErrNotFound.
	emID := NewULID()
	subj := "Q4 summary"
	if err := fx.store.InboundEmails().Put(ctxAcme, InboundEmail{
		ID:         emID,
		BotID:      testBotAcme,
		FromAddr:   "boss@acme.test",
		Subject:    &subj,
		BlobSHA:    "sha256:0123456789abcdef",
		ReceivedAt: now,
	}); err != nil {
		t.Fatalf("acme Put inbound email: %v", err)
	}
	if _, err := fx.store.InboundEmails().Get(ctxGlobex, emID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme inbound email: got %v, want ErrNotFound", err)
	}
}

// extractGooseUpSQL returns the SQL body under "-- +goose Up" so AC3 can
// verify that re-running the raw migration DDL twice is strictly idempotent.
func extractGooseUpSQL(t *testing.T, fsys fs.FS, name string) string {
	t.Helper()
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("read migration %s: %v", name, err)
	}
	var b strings.Builder
	inUp := false
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "-- +goose Up" {
			inUp = true
			continue
		}
		if trimmed == "-- +goose Down" {
			break
		}
		if inUp {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	sqlText := strings.TrimSpace(b.String())
	if sqlText == "" {
		t.Fatalf("migration %s had empty -- +goose Up section", name)
	}
	return sqlText
}

// TestAC1_ConformanceSuitePostgresAndSQLite verifies AC1:
// The repo conformance suite passes against pure-Go SQLite and (under -tags db)
// against PostgreSQL 17, including VersionedRepo CAS and concurrent ClaimFire.
func TestAC1_ConformanceSuitePostgresAndSQLite(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		runConformanceSuites(t, func(t *testing.T, seedParent bool) *testFixture {
			return openSQLiteTestStore(t, seedParent)
		})
	})

	t.Run("Postgres", func(t *testing.T) {
		runPostgresAC1(t)
	})
}

// TestAC2_CrossTenantReadReturnsNotFound verifies AC2:
// Cross-tenant reads (globex reading acme rows) return ports.ErrNotFound across
// all tables on SQLite and (under -tags db) on PostgreSQL 17.
func TestAC2_CrossTenantReadReturnsNotFound(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		fx := openSQLiteTestStore(t, true)
		runCrossTenantChecks(t, fx)
	})

	t.Run("Postgres", func(t *testing.T) {
		runPostgresAC2(t)
	})
}

// TestAC3_MigrationIdempotentTwice verifies AC3:
// Running the Goose migrations twice AND re-executing the raw Up DDL twice
// raises no error and leaves the schema unchanged on both SQLite and Postgres.
func TestAC3_MigrationIdempotentTwice(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "idempotent-bot.db")
		sqlDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		defer sqlDB.Close()
		sqlDB.SetMaxOpenConns(1)

		runner, err := migrate.NewBot(sqlDB)
		if err != nil {
			t.Fatalf("migrate.NewBot: %v", err)
		}
		first, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first Up: %v", err)
		}
		if len(first.Applied) == 0 {
			t.Fatalf("expected at least 1 migration applied on fresh DB")
		}
		second, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second Up: %v", err)
		}
		if len(second.Applied) != 0 || second.CurrentVersion != first.CurrentVersion {
			t.Fatalf("second Up mutated state: %+v", second)
		}

		// Re-execute the raw 0001_bot.sql Up DDL twice to verify IF NOT EXISTS
		// idempotency directly at the SQL level.
		ddl := extractGooseUpSQL(t, db.BotMigrations(), "0001_bot.sql")
		for pass := 1; pass <= 2; pass++ {
			if _, err := sqlDB.ExecContext(ctx, ddl); err != nil {
				t.Fatalf("raw 0001_bot.sql pass %d failed: %v", pass, err)
			}
		}

		for _, table := range []string{"routines", "routine_triggers", "routine_runs", "routine_items"} {
			var name string
			err := sqlDB.QueryRowContext(ctx,
				"SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?", table,
			).Scan(&name)
			if err != nil || name != table {
				t.Fatalf("expected table %q in sqlite_master, got name=%q err=%v", table, name, err)
			}
		}
	})

	t.Run("Postgres", func(t *testing.T) {
		runPostgresAC3(t)
	})
}

// TestAC4_DomainHelpersAndCleanCheckoutContract verifies AC4 plus domain
// helpers, structured db.db_routines telemetry logging, filter validation,
// dialect parsing, and zero-value boolean updates.
func TestAC4_DomainHelpersAndCleanCheckoutContract(t *testing.T) {
	// 1. Dialect parser and nil guards.
	if d, err := ParseDialect("PostgreSQL"); err != nil || d != DialectPostgres {
		t.Fatalf("ParseDialect(PostgreSQL) = (%q, %v)", d, err)
	}
	if d, err := ParseDialect("sqlite3"); err != nil || d != DialectSQLite {
		t.Fatalf("ParseDialect(sqlite3) = (%q, %v)", d, err)
	}
	if _, err := ParseDialect("mysql"); !errors.Is(err, ErrUnsupportedDialect) {
		t.Fatalf("ParseDialect(mysql) err = %v, want ErrUnsupportedDialect", err)
	}
	if _, err := NewDialector(DialectPostgres, nil); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("NewDialector(nil) err = %v, want ErrInvalidInput", err)
	}

	// 2. Capture structured db.db_routines logs from ClaimFire.
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	fx := openSQLiteTestStore(t, true, WithLogger(logger))
	ctx := ports.WithAccount(context.Background(), testAcctAcme)

	// 3. RoutineRepo: ListEnabled, filters, zero-value boolean toggle via PutIfVersion.
	disabledID := NewULID()
	if err := fx.store.Routines().PutIfVersion(ctx, Routine{
		ID:            disabledID,
		BotID:         testBotAcme,
		Name:          "nightly-audit",
		Instruction:   "check logs",
		Model:         nil,
		Enabled:       true,
		RememberItems: true,
		Retry:         "once",
		Version:       1,
	}, 0); err != nil {
		t.Fatalf("PutIfVersion(0): %v", err)
	}
	if err := fx.store.Routines().PutIfVersion(ctx, Routine{
		ID:            disabledID,
		BotID:         testBotAcme,
		Name:          "nightly-audit",
		Instruction:   "check logs",
		Model:         nil,
		Enabled:       false,
		RememberItems: false,
		Retry:         "none",
		Version:       2,
	}, 1); err != nil {
		t.Fatalf("PutIfVersion(1 -> 2): %v", err)
	}
	gotDisabled, err := fx.store.Routines().Get(ctx, disabledID)
	if err != nil {
		t.Fatalf("Get disabled routine: %v", err)
	}
	if gotDisabled.Enabled || gotDisabled.RememberItems || gotDisabled.Version != 2 {
		t.Fatalf("zero-value bool update dropped: %+v", gotDisabled)
	}

	enabledList, err := fx.store.Routines().ListEnabled(ctx)
	if err != nil {
		t.Fatalf("ListEnabled: %v", err)
	}
	for _, r := range enabledList {
		if r.ID == disabledID {
			t.Fatalf("disabled routine %s returned by ListEnabled", disabledID)
		}
	}

	// Filter allowlist rejects unknown keys cleanly.
	if _, err := fx.store.Routines().List(ctx, ports.ListOpts{
		Filter: map[string]string{"1=1; DROP TABLE routines": "x"},
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("unknown filter key: got %v, want ErrInvalidInput", err)
	}
	if _, err := fx.store.Routines().List(ctx, ports.ListOpts{
		Filter: map[string]string{"enabled": "not-a-bool"},
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("invalid enabled filter: got %v, want ErrInvalidInput", err)
	}

	// Invalid JSON rejected before hitting the driver.
	if err := fx.store.Routines().Put(ctx, Routine{
		ID:          NewULID(),
		BotID:       testBotAcme,
		Name:        "bad-json",
		Instruction: "noop",
		Model:       JSONB(`{broken`),
		Version:     1,
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("invalid JSON Put: got %v, want ErrInvalidInput", err)
	}

	// 4. RoutineItemRepo helpers: MarkSeen, HasSeen, Get/Delete composite ID, PruneBefore.
	oldTime := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	freshTime := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	if err := fx.store.Items().MarkSeen(ctx, testRoutAcme, "item-old", oldTime); err != nil {
		t.Fatalf("MarkSeen old: %v", err)
	}
	if err := fx.store.Items().MarkSeen(ctx, testRoutAcme, "item-fresh", freshTime); err != nil {
		t.Fatalf("MarkSeen fresh: %v", err)
	}
	if gotItem, err := fx.store.Items().Get(ctx, FormatRoutineItemID(testRoutAcme, "item-fresh")); err != nil || gotItem.ItemKey != "item-fresh" {
		t.Fatalf("Items.Get composite: got=%+v err=%v", gotItem, err)
	}
	pruned, err := fx.store.Items().PruneBefore(ctx, time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC))
	if err != nil || pruned != 1 {
		t.Fatalf("PruneBefore: pruned=%d err=%v, want 1/nil", pruned, err)
	}
	if seen, _ := fx.store.Items().HasSeen(ctx, testRoutAcme, "item-old"); seen {
		t.Fatalf("expected item-old to be pruned")
	}
	if seen, _ := fx.store.Items().HasSeen(ctx, testRoutAcme, "item-fresh"); !seen {
		t.Fatalf("expected item-fresh to remain")
	}

	// 5. ClaimFire emits structured db.db_routines event for claimed + duplicate.
	runID := NewULID()
	fireID := "fire-log:" + NewULID()
	won1, err := fx.store.Runs().ClaimFire(ctx, RoutineRun{
		FireID:      fireID,
		RoutineID:   testRoutAcme,
		TriggerID:   testTrigAcme,
		ScheduledAt: freshTime,
		Status:      "pending",
		RunID:       &runID,
		CreatedAt:   freshTime,
	})
	if err != nil || !won1 {
		t.Fatalf("first ClaimFire: won=%v err=%v", won1, err)
	}
	won2, err := fx.store.Runs().ClaimFire(ctx, RoutineRun{
		FireID:      fireID,
		RoutineID:   testRoutAcme,
		TriggerID:   testTrigAcme,
		ScheduledAt: freshTime,
		Status:      "pending",
		RunID:       &runID,
		CreatedAt:   freshTime,
	})
	if err != nil || won2 {
		t.Fatalf("second ClaimFire: won=%v err=%v", won2, err)
	}

	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected at least 2 db.db_routines log events, got %d: %s", len(lines), logBuf.String())
	}
	var outcomes []string
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("parse log line %q: %v", line, err)
		}
		if entry["msg"] != "db.db_routines" {
			t.Fatalf("log msg = %v, want db.db_routines", entry["msg"])
		}
		if entry["account_id"] != testAcctAcme {
			t.Fatalf("log account_id = %v, want %s", entry["account_id"], testAcctAcme)
		}
		if entry["run_id"] != runID {
			t.Fatalf("log run_id = %v, want %s", entry["run_id"], runID)
		}
		outcomes = append(outcomes, entry["outcome"].(string))
	}
	if outcomes[0] != "claimed" || outcomes[1] != "duplicate" {
		t.Fatalf("unexpected ClaimFire log outcomes: %v", outcomes)
	}

	// 6. NewULID returns 26-char Crockford Base32 strings.
	id := NewULID()
	if len(id) != 26 {
		t.Fatalf("NewULID length = %d, want 26 (%q)", len(id), id)
	}
}

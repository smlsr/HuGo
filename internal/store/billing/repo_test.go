package billing

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func openMigratedSQLiteStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "billing.db")
	store, err := Open(ctx, DialectSQLite, dbPath, opts...)
	if err != nil {
		t.Fatalf("Open(sqlite): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.MigrateSQLite(ctx); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	return store
}

type storeFactory func(t *testing.T) *Store

func runAllBillingConformanceSuites(t *testing.T, newStore storeFactory) {
	t.Helper()
	fixedNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("PriceListRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[PriceList] {
			st := newStore(t)
			return conformance.RepoFixture[PriceList]{
				Repo: st.PriceLists(),
				Tx:   st,
				NewItem: func(id, label string) PriceList {
					return PriceList{
						Model:               id,
						InputPerMTokMicros:  3_000_000,
						OutputPerMTokMicros: 15_000_000,
						UpstreamModel:       label,
						Enabled:             true,
					}
				},
				IDOf:         func(p PriceList) string { return p.Model },
				LabelOf:      func(p PriceList) string { return p.UpstreamModel },
				FilterKey:    "upstream_model",
				TenantScoped: false,
			}
		})
	})

	t.Run("UsageLedgerRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[UsageLedgerEntry] {
			st := newStore(t)
			return conformance.RepoFixture[UsageLedgerEntry]{
				Repo: st.UsageLedger(),
				Tx:   st,
				NewItem: func(id, label string) UsageLedgerEntry {
					model := "hugo/smart"
					inTok := int64(1200)
					outTok := int64(400)
					return UsageLedgerEntry{
						ID:           id,
						At:           fixedNow,
						Kind:         label,
						Model:        &model,
						InputTokens:  &inTok,
						OutputTokens: &outTok,
						CostMicros:   9600,
					}
				},
				IDOf:         func(e UsageLedgerEntry) string { return e.ID },
				LabelOf:      func(e UsageLedgerEntry) string { return e.Kind },
				FilterKey:    "kind",
				TenantScoped: true,
			}
		})
	})

	t.Run("InvoiceRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Invoice] {
			st := newStore(t)
			return conformance.RepoFixture[Invoice]{
				Repo: st.Invoices(),
				Tx:   st,
				NewItem: func(id, label string) Invoice {
					ref := "in_stripe_123"
					return Invoice{
						ID:          id,
						PeriodStart: fixedNow,
						PeriodEnd:   fixedNow.Add(30 * 24 * time.Hour),
						TotalMicros: 50_000_000,
						ProviderRef: &ref,
						Status:      label,
					}
				},
				IDOf:         func(inv Invoice) string { return inv.ID },
				LabelOf:      func(inv Invoice) string { return inv.Status },
				FilterKey:    "status",
				TenantScoped: true,
			}
		})
	})

	t.Run("BalanceLedger", func(t *testing.T) {
		conformance.RunBalanceLedgerSuite(t, func(t *testing.T) conformance.BalanceLedgerFixture {
			st := newStore(t)
			return conformance.BalanceLedgerFixture{
				Ledger: st.BalanceLedger(),
				Tx:     st,
				SeedBalance: func(t *testing.T, accountID string, balanceMicros int64) {
					t.Helper()
					ensureAccountRow(t, st, accountID)
					acctCtx := ports.WithAccount(context.Background(), accountID)
					err := st.CreditBalances().Put(acctCtx, CreditBalance{
						AccountID:      accountID,
						BalanceMicros:  balanceMicros,
						ReservedMicros: 0,
						UpdatedAt:      fixedNow,
					})
					if err != nil {
						t.Fatalf("SeedBalance(%s, %d): %v", accountID, balanceMicros, err)
					}
				},
			}
		})
	})

	t.Run("VirtualKeyRepoSingletonCRUDAndTx", func(t *testing.T) {
		st := newStore(t)
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, conformance.AcmeAccountID)
		repo := st.VirtualKeys()

		if _, err := repo.Get(noAcct, conformance.AcmeAccountID); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Get without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := repo.List(noAcct, ports.ListOpts{}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("List without account: want ErrMissingAccount, got %v", err)
		}
		if err := repo.Put(noAcct, VirtualKey{Ciphertext: []byte("enc"), BifrostKeyID: "vk-1"}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Put without account: want ErrMissingAccount, got %v", err)
		}
		if err := repo.Delete(noAcct, conformance.AcmeAccountID); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Delete without account: want ErrMissingAccount, got %v", err)
		}

		if _, err := repo.Get(acmeCtx, conformance.AcmeAccountID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get before Put: want ErrNotFound, got %v", err)
		}

		vk := VirtualKey{
			AccountID:    conformance.AcmeAccountID,
			Ciphertext:   []byte{0x01, 0x02, 0x03, 0x04},
			BifrostKeyID: "bf_vk_acme_v1",
			CreatedAt:    fixedNow,
		}
		if err := repo.Put(acmeCtx, vk); err != nil {
			t.Fatalf("Put initial: %v", err)
		}
		// Mutate caller slice to verify defensive copy on write.
		vk.Ciphertext[0] = 0xFF

		got, err := repo.Get(acmeCtx, conformance.AcmeAccountID)
		if err != nil {
			t.Fatalf("Get after Put: %v", err)
		}
		if got.AccountID != conformance.AcmeAccountID || got.BifrostKeyID != "bf_vk_acme_v1" || !bytes.Equal(got.Ciphertext, []byte{0x01, 0x02, 0x03, 0x04}) {
			t.Fatalf("Get mismatch: %+v", got)
		}

		// Upsert rotates the key.
		if err := repo.Put(acmeCtx, VirtualKey{
			Ciphertext:   []byte("rotated-ciphertext"),
			BifrostKeyID: "bf_vk_acme_v2",
			CreatedAt:    fixedNow.Add(time.Hour),
		}); err != nil {
			t.Fatalf("Put upsert: %v", err)
		}
		page, err := repo.List(acmeCtx, ports.ListOpts{Filter: map[string]string{"bifrost_key_id": "bf_vk_acme_v2"}})
		if err != nil || len(page.Items) != 1 || page.Items[0].BifrostKeyID != "bf_vk_acme_v2" {
			t.Fatalf("List after upsert: page=%+v err=%v", page, err)
		}

		// Transaction rollback preserves previous state.
		sentinel := errors.New("abort vk rotation")
		err = st.InTx(acmeCtx, func(txCtx context.Context) error {
			if putErr := repo.Put(txCtx, VirtualKey{Ciphertext: []byte("aborted"), BifrostKeyID: "bf_vk_aborted"}); putErr != nil {
				return putErr
			}
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("InTx rollback err: want %v, got %v", sentinel, err)
		}
		got, err = repo.Get(acmeCtx, conformance.AcmeAccountID)
		if err != nil || got.BifrostKeyID != "bf_vk_acme_v2" {
			t.Fatalf("rollback did not preserve v2: got=%+v err=%v", got, err)
		}

		if err := repo.Delete(acmeCtx, conformance.AcmeAccountID); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if err := repo.Delete(acmeCtx, conformance.AcmeAccountID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("second Delete: want ErrNotFound, got %v", err)
		}
	})

	t.Run("CreditBalanceRepoSingletonCRUDAndTx", func(t *testing.T) {
		st := newStore(t)
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, conformance.AcmeAccountID)
		repo := st.CreditBalances()

		if _, err := repo.Get(noAcct, conformance.AcmeAccountID); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Get without account: want ErrMissingAccount, got %v", err)
		}
		if err := repo.Put(noAcct, CreditBalance{BalanceMicros: 100}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Put without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := repo.Get(acmeCtx, conformance.AcmeAccountID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get before Put: want ErrNotFound, got %v", err)
		}

		if err := repo.Put(acmeCtx, CreditBalance{BalanceMicros: 25_000_000, ReservedMicros: 1_000_000, UpdatedAt: fixedNow}); err != nil {
			t.Fatalf("Put initial: %v", err)
		}
		got, err := repo.Get(acmeCtx, conformance.AcmeAccountID)
		if err != nil || got.BalanceMicros != 25_000_000 || got.ReservedMicros != 1_000_000 {
			t.Fatalf("Get after Put: got=%+v err=%v", got, err)
		}

		if err := repo.Put(acmeCtx, CreditBalance{BalanceMicros: 30_000_000, ReservedMicros: 0, UpdatedAt: fixedNow.Add(time.Minute)}); err != nil {
			t.Fatalf("Put upsert: %v", err)
		}
		page, err := repo.List(acmeCtx, ports.ListOpts{})
		if err != nil || len(page.Items) != 1 || page.Items[0].BalanceMicros != 30_000_000 {
			t.Fatalf("List after upsert: page=%+v err=%v", page, err)
		}

		if err := repo.Delete(acmeCtx, conformance.AcmeAccountID); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, err := repo.Get(acmeCtx, conformance.AcmeAccountID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get after Delete: want ErrNotFound, got %v", err)
		}
	})
}

// TestAC1_ConformanceSuitePassesOnPostgresAndSQLite verifies AC-1:
// Given the migration is applied, when the conformance suite runs on Postgres
// and on SQLite, then every case passes on both.
func TestAC1_ConformanceSuitePassesOnPostgresAndSQLite(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		runAllBillingConformanceSuites(t, func(t *testing.T) *Store {
			return openMigratedSQLiteStore(t)
		})
	})

	t.Run("Postgres", func(t *testing.T) {
		if _, ok := openTempPostgresDB(t); !ok {
			t.Skip("local Postgres not reachable and TEST_DATABASE_URL unset; skipping live Postgres subtest")
		}
		runAllBillingConformanceSuites(t, func(t *testing.T) *Store {
			st, _, ok := openMigratedPostgresStore(t)
			if !ok {
				t.Fatalf("expected reachable Postgres for conformance subtest")
			}
			return st
		})
	})
}

func runCrossTenantIsolationChecks(t *testing.T, st *Store) {
	t.Helper()
	fixedNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
	globexCtx := ports.WithAccount(context.Background(), conformance.GlobexAccountID)

	// Seed acme rows in every tenant-scoped billing table.
	if err := st.VirtualKeys().Put(acmeCtx, VirtualKey{
		AccountID:    conformance.AcmeAccountID,
		Ciphertext:   []byte("acme-secret-vk-bytes"),
		BifrostKeyID: "bf_vk_acme",
		CreatedAt:    fixedNow,
	}); err != nil {
		t.Fatalf("acme VirtualKeys.Put: %v", err)
	}
	if err := st.CreditBalances().Put(acmeCtx, CreditBalance{
		AccountID:      conformance.AcmeAccountID,
		BalanceMicros:  50_000_000,
		ReservedMicros: 5_000_000,
		UpdatedAt:      fixedNow,
	}); err != nil {
		t.Fatalf("acme CreditBalances.Put: %v", err)
	}
	const usageID = "01J0ACMEUSG000000000000001"
	model := "hugo/smart"
	if err := st.UsageLedger().Put(acmeCtx, UsageLedgerEntry{
		ID:         usageID,
		At:         fixedNow,
		Kind:       "inference",
		Model:      &model,
		CostMicros: 12_500,
	}); err != nil {
		t.Fatalf("acme UsageLedger.Put: %v", err)
	}
	const invoiceID = "01J0ACMEINV000000000000001"
	if err := st.Invoices().Put(acmeCtx, Invoice{
		ID:          invoiceID,
		PeriodStart: fixedNow,
		PeriodEnd:   fixedNow.Add(30 * 24 * time.Hour),
		TotalMicros: 100_000_000,
		Status:      "paid",
	}); err != nil {
		t.Fatalf("acme Invoices.Put: %v", err)
	}

	// Cross-tenant reads as globex MUST return ports.ErrNotFound.
	if _, err := st.VirtualKeys().Get(globexCtx, conformance.AcmeAccountID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex VirtualKeys.Get(acme): want ErrNotFound, got %v", err)
	}
	if _, err := st.CreditBalances().Get(globexCtx, conformance.AcmeAccountID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex CreditBalances.Get(acme): want ErrNotFound, got %v", err)
	}
	if _, err := st.UsageLedger().Get(globexCtx, usageID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex UsageLedger.Get(acme): want ErrNotFound, got %v", err)
	}
	if _, err := st.Invoices().Get(globexCtx, invoiceID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Invoices.Get(acme): want ErrNotFound, got %v", err)
	}

	// Cross-tenant List as globex MUST return 0 rows.
	if p, err := st.VirtualKeys().List(globexCtx, ports.ListOpts{}); err != nil || len(p.Items) != 0 {
		t.Fatalf("globex VirtualKeys.List leaked: page=%+v err=%v", p, err)
	}
	if p, err := st.CreditBalances().List(globexCtx, ports.ListOpts{}); err != nil || len(p.Items) != 0 {
		t.Fatalf("globex CreditBalances.List leaked: page=%+v err=%v", p, err)
	}
	if p, err := st.UsageLedger().List(globexCtx, ports.ListOpts{}); err != nil || len(p.Items) != 0 {
		t.Fatalf("globex UsageLedger.List leaked: page=%+v err=%v", p, err)
	}
	if p, err := st.Invoices().List(globexCtx, ports.ListOpts{}); err != nil || len(p.Items) != 0 {
		t.Fatalf("globex Invoices.List leaked: page=%+v err=%v", p, err)
	}

	// Cross-tenant Delete as globex MUST return ports.ErrNotFound.
	if err := st.VirtualKeys().Delete(globexCtx, conformance.AcmeAccountID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex VirtualKeys.Delete(acme): want ErrNotFound, got %v", err)
	}
	if err := st.CreditBalances().Delete(globexCtx, conformance.AcmeAccountID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex CreditBalances.Delete(acme): want ErrNotFound, got %v", err)
	}
	if err := st.UsageLedger().Delete(globexCtx, usageID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex UsageLedger.Delete(acme): want ErrNotFound, got %v", err)
	}
	if err := st.Invoices().Delete(globexCtx, invoiceID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Invoices.Delete(acme): want ErrNotFound, got %v", err)
	}

	// Cross-tenant Put colliding on acme's PK MUST return ports.ErrConflict and leave acme untouched.
	if err := st.VirtualKeys().Put(globexCtx, VirtualKey{AccountID: conformance.AcmeAccountID, Ciphertext: []byte("hijack"), BifrostKeyID: "evil"}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex VirtualKeys.Put(acme acct): want ErrConflict, got %v", err)
	}
	if err := st.CreditBalances().Put(globexCtx, CreditBalance{AccountID: conformance.AcmeAccountID, BalanceMicros: 999}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex CreditBalances.Put(acme acct): want ErrConflict, got %v", err)
	}
	if err := st.UsageLedger().Put(globexCtx, UsageLedgerEntry{ID: usageID, Kind: "hijack", CostMicros: 1}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex UsageLedger.Put(acme id): want ErrConflict, got %v", err)
	}
	if err := st.Invoices().Put(globexCtx, Invoice{ID: invoiceID, Status: "hijack"}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex Invoices.Put(acme id): want ErrConflict, got %v", err)
	}

	// Cross-tenant BalanceLedger calls as globex cannot draw or release acme's funds.
	if err := st.BalanceLedger().Reserve(globexCtx, 1); !errors.Is(err, ports.ErrInsufficientBalance) {
		t.Fatalf("globex BalanceLedger.Reserve: want ErrInsufficientBalance, got %v", err)
	}
	if err := st.BalanceLedger().Release(globexCtx, 1); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex BalanceLedger.Release: want ErrConflict, got %v", err)
	}

	// Confirm acme rows remain completely unaltered.
	if got, err := st.UsageLedger().Get(acmeCtx, usageID); err != nil || got.Kind != "inference" || got.CostMicros != 12_500 {
		t.Fatalf("acme usage row altered: got=%+v err=%v", got, err)
	}
	if got, err := st.Invoices().Get(acmeCtx, invoiceID); err != nil || got.Status != "paid" || got.TotalMicros != 100_000_000 {
		t.Fatalf("acme invoice row altered: got=%+v err=%v", got, err)
	}
	if got, err := st.CreditBalances().Get(acmeCtx, conformance.AcmeAccountID); err != nil || got.BalanceMicros != 50_000_000 || got.ReservedMicros != 5_000_000 {
		t.Fatalf("acme balance row altered: got=%+v err=%v", got, err)
	}
}

// TestAC2_CrossTenantReadReturnsErrNotFound verifies AC-2:
// Given a context for account globex, when a repository reads an acme row by id,
// then it returns ports.ErrNotFound.
func TestAC2_CrossTenantReadReturnsErrNotFound(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		st := openMigratedSQLiteStore(t)
		runCrossTenantIsolationChecks(t, st)
	})

	t.Run("Postgres", func(t *testing.T) {
		st, _, ok := openMigratedPostgresStore(t)
		if !ok {
			t.Skip("local Postgres not reachable and TEST_DATABASE_URL unset; skipping live Postgres subtest")
		}
		runCrossTenantIsolationChecks(t, st)
	})
}

func snapshotSQLiteSchema(t *testing.T, sqlDB *sql.DB) []string {
	t.Helper()
	rows, err := sqlDB.Query(`SELECT type, name, COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var typ, name, ddl string
		if err := rows.Scan(&typ, &name, &ddl); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		out = append(out, typ+"|"+name+"|"+ddl)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate sqlite_master: %v", err)
	}
	return out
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

func snapshotPostgresBillingSchema(t *testing.T, sqlDB *sql.DB) []string {
	t.Helper()
	var out []string

	colRows, err := sqlDB.Query(`
		SELECT table_name, ordinal_position, column_name, data_type, COALESCE(character_maximum_length, 0), is_nullable
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND table_name IN ('price_list', 'virtual_keys', 'credit_balances', 'usage_ledger', 'invoices')
		ORDER BY table_name, ordinal_position`)
	if err != nil {
		t.Fatalf("query columns: %v", err)
	}
	defer colRows.Close()
	for colRows.Next() {
		var tbl, col, dtype, nullable string
		var pos, maxLen int
		if err := colRows.Scan(&tbl, &pos, &col, &dtype, &maxLen, &nullable); err != nil {
			t.Fatalf("scan column: %v", err)
		}
		out = append(out, "col|"+tbl+"|"+col+"|"+dtype+"|"+nullable)
	}

	idxRows, err := sqlDB.Query(`
		SELECT tablename, indexname, indexdef
		FROM pg_indexes
		WHERE schemaname = 'public'
		  AND tablename IN ('price_list', 'virtual_keys', 'credit_balances', 'usage_ledger', 'invoices')
		ORDER BY tablename, indexname`)
	if err != nil {
		t.Fatalf("query indexes: %v", err)
	}
	defer idxRows.Close()
	for idxRows.Next() {
		var tbl, name, def string
		if err := idxRows.Scan(&tbl, &name, &def); err != nil {
			t.Fatalf("scan index: %v", err)
		}
		out = append(out, "idx|"+tbl+"|"+name+"|"+def)
	}

	rlsRows, err := sqlDB.Query(`
		SELECT c.relname, c.relrowsecurity
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND c.relname IN ('price_list', 'virtual_keys', 'credit_balances', 'usage_ledger', 'invoices')
		ORDER BY c.relname`)
	if err != nil {
		t.Fatalf("query RLS flags: %v", err)
	}
	defer rlsRows.Close()
	for rlsRows.Next() {
		var name string
		var rls bool
		if err := rlsRows.Scan(&name, &rls); err != nil {
			t.Fatalf("scan RLS: %v", err)
		}
		flag := "false"
		if rls {
			flag = "true"
		}
		out = append(out, "rls|"+name+"|"+flag)
	}
	return out
}

// TestAC3_MigrationIdempotentOnRerun verifies AC-3:
// Given the migration runs twice, when it finishes, then no error is raised and
// the schema is unchanged.
func TestAC3_MigrationIdempotentOnRerun(t *testing.T) {
	ctx := context.Background()

	t.Run("SQLite", func(t *testing.T) {
		st := openMigratedSQLiteStore(t)
		sqlDB, err := st.DB().DB()
		if err != nil {
			t.Fatalf("extract sql.DB: %v", err)
		}

		// Seed a row to ensure rerun is expand-only and preserves existing data.
		if err := st.PriceLists().Put(ctx, PriceList{
			Model:               "hugo/fast",
			InputPerMTokMicros:  500_000,
			OutputPerMTokMicros: 1_500_000,
			UpstreamModel:       "claude-haiku-4-5",
			Enabled:             true,
		}); err != nil {
			t.Fatalf("PriceLists.Put: %v", err)
		}

		before := snapshotSQLiteSchema(t, sqlDB)
		if err := st.MigrateSQLite(ctx); err != nil {
			t.Fatalf("second MigrateSQLite raised error: %v", err)
		}
		after := snapshotSQLiteSchema(t, sqlDB)

		if !reflect.DeepEqual(before, after) {
			t.Fatalf("SQLite schema changed on rerun:\nbefore=%v\nafter=%v", before, after)
		}
		got, err := st.PriceLists().Get(ctx, "hugo/fast")
		if err != nil || got.UpstreamModel != "claude-haiku-4-5" {
			t.Fatalf("data lost on SQLite rerun: got=%+v err=%v", got, err)
		}
	})

	t.Run("Postgres", func(t *testing.T) {
		dsn, ok := openTempPostgresDB(t)
		if !ok {
			t.Skip("local Postgres not reachable and TEST_DATABASE_URL unset; skipping live Postgres subtest")
		}

		runner, err := migrate.OpenCloud(ctx, dsn)
		if err != nil {
			t.Fatalf("migrate.OpenCloud: %v", err)
		}
		defer runner.Close()

		first, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first migrate.Up: %v", err)
		}
		if first.CurrentVersion < 8 || first.CurrentVersion != first.TargetVersion || first.Pending != 0 {
			t.Fatalf("first Up unexpected: %+v", first)
		}

		st, err := Open(ctx, DialectPostgres, dsn)
		if err != nil {
			t.Fatalf("billing.Open: %v", err)
		}
		defer st.Close()

		if err := st.PriceLists().Put(ctx, PriceList{
			Model:               "hugo/fast",
			InputPerMTokMicros:  500_000,
			OutputPerMTokMicros: 1_500_000,
			UpstreamModel:       "claude-haiku-4-5",
			Enabled:             true,
		}); err != nil {
			t.Fatalf("PriceLists.Put: %v", err)
		}

		sqlDB, err := st.DB().DB()
		if err != nil {
			t.Fatalf("extract sql.DB: %v", err)
		}
		before := snapshotPostgresBillingSchema(t, sqlDB)

		// 1. Re-run Goose runner.Up — must be a 0-applied no-op.
		second, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second migrate.Up: %v", err)
		}
		if len(second.Applied) != 0 || second.Pending != 0 || second.CurrentVersion != first.CurrentVersion {
			t.Fatalf("second Up unexpected: %+v", second)
		}

		// 2. Also re-execute raw 0008_billing.sql Up DDL directly — must raise no error and leave schema identical.
		rawSQL, err := fs.ReadFile(db.CloudMigrations(), "0008_billing.sql")
		if err != nil {
			t.Fatalf("ReadFile 0008_billing.sql: %v", err)
		}
		upSQL := extractGooseUpSQL(t, string(rawSQL))
		if _, err := sqlDB.ExecContext(ctx, upSQL); err != nil {
			t.Fatalf("direct re-execution of 0008_billing.sql Up DDL failed: %v", err)
		}

		after := snapshotPostgresBillingSchema(t, sqlDB)
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("Postgres billing schema changed on rerun:\nbefore=%v\nafter=%v", before, after)
		}

		got, err := st.PriceLists().Get(ctx, "hugo/fast")
		if err != nil || got.UpstreamModel != "claude-haiku-4-5" {
			t.Fatalf("data lost on Postgres rerun: got=%+v err=%v", got, err)
		}
	})
}

// TestAC4_CleanCheckoutContractsDialectAndLogging verifies AC-4:
// Clean checkout contracts, dialect switch, ULID generation, nullable column
// round-trips, structured logging without secret leakage, and error validation.
func TestAC4_CleanCheckoutContractsDialectAndLogging(t *testing.T) {
	start := time.Date(2026, 12, 10, 15, 30, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(start)

	var logBuf bytes.Buffer
	logHandler := slog.New(slog.NewJSONHandler(&logBuf, nil))

	st := openMigratedSQLiteStore(t, WithClock(clk), WithLogger(logHandler), WithServiceName("hugo-cloud"))
	acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

	// ULID format and uniqueness.
	ulidRe := regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)
	u1 := NewULID(clk.Now())
	u2 := NewULID(clk.Now())
	if !ulidRe.MatchString(u1) || !ulidRe.MatchString(u2) {
		t.Fatalf("NewULID format invalid: u1=%q u2=%q", u1, u2)
	}
	if u1 == u2 {
		t.Fatalf("NewULID returned duplicate values: %q", u1)
	}

	// Credit helper + Reserve/Settle/Release + structured logging without secrets.
	if err := st.BalanceLedger().Credit(acmeCtx, 10_000); err != nil {
		t.Fatalf("Credit initial: %v", err)
	}
	if err := st.BalanceLedger().Credit(acmeCtx, 5_000); err != nil {
		t.Fatalf("Credit increment: %v", err)
	}
	bal, err := st.BalanceLedger().GetBalance(acmeCtx)
	if err != nil || bal.BalanceMicros != 15_000 || bal.ReservedMicros != 0 {
		t.Fatalf("GetBalance after Credit: got=%+v err=%v", bal, err)
	}
	if !bal.UpdatedAt.Equal(start) {
		t.Fatalf("UpdatedAt = %v, want %v", bal.UpdatedAt, start)
	}

	clk.Advance(5 * time.Second)
	if err := st.BalanceLedger().Reserve(acmeCtx, 4_000); err != nil {
		t.Fatalf("Reserve(4000): %v", err)
	}
	if err := st.BalanceLedger().Settle(acmeCtx, 4_000, 3_200); err != nil {
		t.Fatalf("Settle(4000, 3200): %v", err)
	}
	bal, err = st.BalanceLedger().GetBalance(acmeCtx)
	if err != nil || bal.BalanceMicros != 11_800 || bal.ReservedMicros != 0 {
		t.Fatalf("GetBalance after Settle: got=%+v err=%v", bal, err)
	}

	// Verify structured log lines match db.db_billing schema with buildinfo and no secrets.
	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) < 4 {
		t.Fatalf("expected >=4 structured log entries, got %d:\n%s", len(lines), logBuf.String())
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &rec); err != nil {
		t.Fatalf("unmarshal log JSON: %v", err)
	}
	if rec["msg"] != "db.db_billing" || rec["service"] != "hugo-cloud" ||
		rec["version"] != buildinfo.FullVersion() || rec["commit"] != buildinfo.ShortHash() ||
		rec["account_id"] != conformance.AcmeAccountID || rec["outcome"] != "settled" {
		t.Fatalf("unexpected structured log fields: %+v", rec)
	}

	// Nullable columns on UsageLedgerEntry and Invoice round-trip cleanly as nil and non-nil.
	if err := st.UsageLedger().Put(acmeCtx, UsageLedgerEntry{
		ID:         u1,
		Kind:       "storage",
		CostMicros: 42,
	}); err != nil {
		t.Fatalf("UsageLedger.Put nil optionals: %v", err)
	}
	gotU, err := st.UsageLedger().Get(acmeCtx, u1)
	if err != nil {
		t.Fatalf("UsageLedger.Get nil optionals: %v", err)
	}
	if gotU.Model != nil || gotU.InputTokens != nil || gotU.OutputTokens != nil || gotU.Seconds != nil || gotU.RunID != nil || gotU.UpstreamID != nil {
		t.Fatalf("expected nil optional pointers, got %+v", gotU)
	}

	if err := st.Invoices().Put(acmeCtx, Invoice{
		ID:          u2,
		PeriodStart: start,
		PeriodEnd:   start.Add(24 * time.Hour),
		TotalMicros: 42,
		Status:      "open",
	}); err != nil {
		t.Fatalf("Invoices.Put nil ProviderRef: %v", err)
	}
	gotInv, err := st.Invoices().Get(acmeCtx, u2)
	if err != nil || gotInv.ProviderRef != nil {
		t.Fatalf("Invoices.Get nil ProviderRef: got=%+v err=%v", gotInv, err)
	}

	// Input validation & error hygiene: malformed cursor, unknown filter, redacted DSN error.
	if _, err := st.PriceLists().List(context.Background(), ports.ListOpts{Cursor: "!!!not-base64!!!"}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("malformed cursor: want ErrInvalidInput, got %v", err)
	}
	if _, err := st.PriceLists().List(context.Background(), ports.ListOpts{Filter: map[string]string{"unknown": "x"}}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("unknown filter: want ErrInvalidInput, got %v", err)
	}
	if _, err := st.UsageLedger().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"bad_col": "x"}}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("unknown usage filter: want ErrInvalidInput, got %v", err)
	}
	if _, err := st.Invoices().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"bad_col": "x"}}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("unknown invoice filter: want ErrInvalidInput, got %v", err)
	}
	if err := st.Invoices().Put(acmeCtx, Invoice{
		ID:          NewULID(clk.Now()),
		PeriodStart: start.Add(time.Hour),
		PeriodEnd:   start,
		Status:      "open",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("inverted invoice period: want ErrInvalidInput, got %v", err)
	}

	// DSN password must never leak in Open error.
	const secretPw = "BillingSuperSecretPw999"
	_, openErr := Open(context.Background(), DialectPostgres, "postgres://hugo:"+secretPw+"@127.0.0.1:1/hugo?sslmode=disable&connect_timeout=1")
	if openErr == nil {
		t.Fatalf("Open against closed port unexpectedly succeeded")
	}
	if strings.Contains(openErr.Error(), secretPw) {
		t.Fatalf("Open error leaked password: %s", openErr)
	}

	// SQLite query must NOT contain FOR UPDATE; Postgres lock clause check runs under -tags db.
	sqliteSQL := st.DB().ToSQL(func(tx *gorm.DB) *gorm.DB {
		var b CreditBalance
		return tx.Where("account_id = ?", conformance.AcmeAccountID).Take(&b)
	})
	if strings.Contains(strings.ToUpper(sqliteSQL), "FOR UPDATE") {
		t.Fatalf("SQLite lock query must not include FOR UPDATE: %s", sqliteSQL)
	}

	// Verify pure-Go SQLite dialector compiles and works with NewDialector.
	rawSQL, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open(sqlite): %v", err)
	}
	defer rawSQL.Close()
	dial, err := NewDialector(DialectSQLite, rawSQL)
	if err != nil {
		t.Fatalf("NewDialector(sqlite): %v", err)
	}
	if dial.Name() != "sqlite" {
		t.Fatalf("dial.Name() = %q, want sqlite", dial.Name())
	}

	// Verify clause.Locking{Strength: "UPDATE"} renders FOR UPDATE on Postgres dry-run.
	if pgStore, _, ok := openMigratedPostgresStore(t); ok {
		pgSQL := pgStore.DB().ToSQL(func(tx *gorm.DB) *gorm.DB {
			var b CreditBalance
			return tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("account_id = ?", conformance.AcmeAccountID).
				Take(&b)
		})
		if !strings.Contains(strings.ToUpper(pgSQL), "FOR UPDATE") {
			t.Fatalf("Postgres lock query missing FOR UPDATE: %s", pgSQL)
		}
	}
}

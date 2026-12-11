// Package conformance defines reusable contract test suites that every
// implementation of the CON-PORTS-CORE interfaces (Postgres/SQLite stores,
// Secret Manager/env/keychain stores, GCS blobs, Redis/Postgres buses, clocks,
// command logs, appliers, and tunnel forwarders) must pass.
package conformance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// AcmeAccountID is the default primary test tenant matching docs/spec/SEED.md.
	AcmeAccountID = "01J0ACME000000000000000001"

	// GlobexAccountID is the secondary test tenant used to verify cross-tenant isolation.
	GlobexAccountID = "01J0GLBX000000000000000002"
)

// RepoFixture supplies a repository under test along with constructors and
// field accessors needed by RunRepoSuite.
type RepoFixture[T any] struct {
	// Repo is the repository implementation under test.
	Repo ports.Repo[T]

	// Tx optionally supplies a transaction coordinator to test atomic commit and rollback.
	Tx ports.Tx

	// NewItem constructs a test entity with the given primary key ID and mutable label.
	NewItem func(id, label string) T

	// IDOf extracts the primary key from an entity.
	IDOf func(T) string

	// LabelOf extracts the mutable label used to assert updates and filtering.
	LabelOf func(T) string

	// FilterKey optionally names the ListOpts.Filter key matching LabelOf.
	FilterKey string

	// TenantScoped enables multi-tenant isolation assertions (missing account
	// refusal and cross-tenant 404/ErrNotFound behavior).
	TenantScoped bool
}

// VersionedRepoFixture supplies a VersionedRepo under test along with
// constructors and version accessors needed by RunVersionedRepoSuite.
type VersionedRepoFixture[T any] struct {
	Repo         ports.VersionedRepo[T]
	Tx           ports.Tx
	NewItem      func(id, label string, version int64) T
	IDOf         func(T) string
	LabelOf      func(T) string
	VersionOf    func(T) int64
	TenantScoped bool
}

// FireClaimerFixture supplies a FireClaimer under test for RunFireClaimerSuite.
type FireClaimerFixture[T any] struct {
	Claimer      ports.FireClaimer[T]
	Tx           ports.Tx
	NewRun       func(fireID string) T
	TenantScoped bool
}

// BalanceLedgerFixture supplies a BalanceLedger under test together with a
// helper to seed an account's starting balance in micro-units.
type BalanceLedgerFixture struct {
	Ledger      ports.BalanceLedger
	Tx          ports.Tx
	SeedBalance func(t *testing.T, accountID string, balanceMicros int64)
}

// ForwarderFixture supplies a Forwarder under test together with one online
// device ID and one offline device ID.
type ForwarderFixture struct {
	Forwarder       ports.Forwarder
	OnlineDeviceID  string
	OfflineDeviceID string
	ExpectedBody    string
	ExpectedHeader  string
	ExpectedValue   string
}

// CoreFactory constructs fresh instances of every core port for RunAll.
type CoreFactory[T any] struct {
	NewRepo          func(t *testing.T) RepoFixture[T]
	NewVersionedRepo func(t *testing.T) VersionedRepoFixture[T]
	NewFireClaimer   func(t *testing.T) FireClaimerFixture[T]
	NewBalanceLedger func(t *testing.T) BalanceLedgerFixture
	NewSecrets       func(t *testing.T) ports.Secrets
	NewBlobs         func(t *testing.T) ports.Blobs
	NewBus           func(t *testing.T) ports.Bus
	NewClock         func(t *testing.T) (ports.Clock, func(d time.Duration))
	NewCommands      func(t *testing.T) ports.Commands
	NewAppliers      func(t *testing.T) ports.Appliers
	NewForwarder     func(t *testing.T) ForwarderFixture
}

// RunAll executes every core port conformance suite provided by f.
func RunAll[T any](t *testing.T, f CoreFactory[T]) {
	t.Helper()
	if f.NewRepo != nil {
		t.Run("Repo", func(t *testing.T) { RunRepoSuite(t, f.NewRepo) })
	}
	if f.NewVersionedRepo != nil {
		t.Run("VersionedRepo", func(t *testing.T) { RunVersionedRepoSuite(t, f.NewVersionedRepo) })
	}
	if f.NewFireClaimer != nil {
		t.Run("FireClaimer", func(t *testing.T) { RunFireClaimerSuite(t, f.NewFireClaimer) })
	}
	if f.NewBalanceLedger != nil {
		t.Run("BalanceLedger", func(t *testing.T) { RunBalanceLedgerSuite(t, f.NewBalanceLedger) })
	}
	if f.NewSecrets != nil {
		t.Run("Secrets", func(t *testing.T) { RunSecretsSuite(t, f.NewSecrets) })
	}
	if f.NewBlobs != nil {
		t.Run("Blobs", func(t *testing.T) { RunBlobsSuite(t, f.NewBlobs) })
	}
	if f.NewBus != nil {
		t.Run("Bus", func(t *testing.T) { RunBusSuite(t, f.NewBus) })
	}
	if f.NewClock != nil {
		t.Run("Clock", func(t *testing.T) { RunClockSuite(t, f.NewClock) })
	}
	if f.NewCommands != nil {
		t.Run("Commands", func(t *testing.T) { RunCommandsSuite(t, f.NewCommands) })
	}
	if f.NewAppliers != nil {
		t.Run("Appliers", func(t *testing.T) { RunAppliersSuite(t, f.NewAppliers) })
	}
	if f.NewForwarder != nil {
		t.Run("Forwarder", func(t *testing.T) { RunForwarderSuite(t, f.NewForwarder) })
	}
}

// RunRepoSuite verifies CRUD, upsert idempotency, cursor pagination, optional
// filtering, tenant isolation, and transactional commit/rollback on a Repo[T].
func RunRepoSuite[T any](t *testing.T, newFixture func(t *testing.T) RepoFixture[T]) {
	t.Helper()

	t.Run("PutGetUpsertDelete", func(t *testing.T) {
		fx := newFixture(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		if _, err := fx.Repo.Get(ctx, "01J0MISSING000000000000000"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get unknown: want ErrNotFound, got %v", err)
		}

		item := fx.NewItem("01J0ITEM000000000000000001", "atlas")
		if err := fx.Repo.Put(ctx, item); err != nil {
			t.Fatalf("Put initial: %v", err)
		}

		got, err := fx.Repo.Get(ctx, fx.IDOf(item))
		if err != nil {
			t.Fatalf("Get after Put: %v", err)
		}
		if fx.IDOf(got) != fx.IDOf(item) || fx.LabelOf(got) != "atlas" {
			t.Fatalf("Get mismatch: got id=%q label=%q", fx.IDOf(got), fx.LabelOf(got))
		}

		updated := fx.NewItem(fx.IDOf(item), "atlas-v2")
		if err := fx.Repo.Put(ctx, updated); err != nil {
			t.Fatalf("Put upsert: %v", err)
		}
		got, err = fx.Repo.Get(ctx, fx.IDOf(item))
		if err != nil {
			t.Fatalf("Get after upsert: %v", err)
		}
		if fx.LabelOf(got) != "atlas-v2" {
			t.Fatalf("upsert did not persist: want label=%q, got %q", "atlas-v2", fx.LabelOf(got))
		}

		if err := fx.Repo.Delete(ctx, fx.IDOf(item)); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, err := fx.Repo.Get(ctx, fx.IDOf(item)); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get after Delete: want ErrNotFound, got %v", err)
		}
		if err := fx.Repo.Delete(ctx, fx.IDOf(item)); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("second Delete: want ErrNotFound, got %v", err)
		}
	})

	t.Run("ListPaginationAndFilter", func(t *testing.T) {
		fx := newFixture(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		ids := []string{
			"01J0PAGE000000000000000001",
			"01J0PAGE000000000000000002",
			"01J0PAGE000000000000000003",
			"01J0PAGE000000000000000004",
			"01J0PAGE000000000000000005",
		}
		for i, id := range ids {
			label := "even"
			if i%2 == 1 {
				label = "odd"
			}
			if err := fx.Repo.Put(ctx, fx.NewItem(id, label)); err != nil {
				t.Fatalf("Put %s: %v", id, err)
			}
		}

		var seen []string
		cursor := ""
		pages := 0
		for {
			page, err := fx.Repo.List(ctx, ports.ListOpts{Cursor: cursor, Limit: 2})
			if err != nil {
				t.Fatalf("List page %d: %v", pages, err)
			}
			pages++
			if len(page.Items) > 2 {
				t.Fatalf("page %d exceeded limit 2: got %d", pages, len(page.Items))
			}
			for _, it := range page.Items {
				seen = append(seen, fx.IDOf(it))
			}
			if page.NextCursor == "" {
				break
			}
			if pages > 10 {
				t.Fatalf("pagination did not terminate after %d pages", pages)
			}
			cursor = page.NextCursor
		}

		if len(seen) != len(ids) {
			t.Fatalf("paginated count mismatch: want %d, got %d (%v)", len(ids), len(seen), seen)
		}
		for i := range ids {
			if seen[i] != ids[i] {
				t.Fatalf("paginated order mismatch at %d: want %q, got %q", i, ids[i], seen[i])
			}
		}

		if fx.FilterKey != "" {
			filtered, err := fx.Repo.List(ctx, ports.ListOpts{
				Filter: map[string]string{fx.FilterKey: "odd"},
			})
			if err != nil {
				t.Fatalf("List filtered: %v", err)
			}
			if len(filtered.Items) != 2 {
				t.Fatalf("filtered count: want 2, got %d", len(filtered.Items))
			}
			for _, it := range filtered.Items {
				if fx.LabelOf(it) != "odd" {
					t.Fatalf("filtered item mismatch: want label odd, got %q", fx.LabelOf(it))
				}
			}
		}
	})

	t.Run("TenantIsolation", func(t *testing.T) {
		fx := newFixture(t)
		if !fx.TenantScoped {
			return
		}

		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, AcmeAccountID)
		globexCtx := ports.WithAccount(noAcct, GlobexAccountID)

		acmeItem := fx.NewItem("01J0ACMEITEM00000000000001", "acme-secret")
		if err := fx.Repo.Put(noAcct, acmeItem); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Put without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := fx.Repo.Get(noAcct, fx.IDOf(acmeItem)); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Get without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := fx.Repo.List(noAcct, ports.ListOpts{}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("List without account: want ErrMissingAccount, got %v", err)
		}
		if err := fx.Repo.Delete(noAcct, fx.IDOf(acmeItem)); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Delete without account: want ErrMissingAccount, got %v", err)
		}

		if err := fx.Repo.Put(acmeCtx, acmeItem); err != nil {
			t.Fatalf("Put acme: %v", err)
		}

		if _, err := fx.Repo.Get(globexCtx, fx.IDOf(acmeItem)); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Get: want ErrNotFound, got %v", err)
		}

		globexPage, err := fx.Repo.List(globexCtx, ports.ListOpts{})
		if err != nil {
			t.Fatalf("globex List: %v", err)
		}
		if len(globexPage.Items) != 0 {
			t.Fatalf("cross-tenant List leaked %d items", len(globexPage.Items))
		}

		if err := fx.Repo.Delete(globexCtx, fx.IDOf(acmeItem)); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Delete: want ErrNotFound, got %v", err)
		}

		if err := fx.Repo.Put(globexCtx, fx.NewItem(fx.IDOf(acmeItem), "globex-owned")); err == nil {
			// When PKs are scoped by (account_id, id), each tenant sees only its own item
			// and deleting one tenant's row must leave the other tenant's row intact.
			gotAcme, getErr := fx.Repo.Get(acmeCtx, fx.IDOf(acmeItem))
			if getErr != nil || fx.LabelOf(gotAcme) != "acme-secret" {
				t.Fatalf("cross-tenant Put corrupted acme row: got=%v err=%v", gotAcme, getErr)
			}
			gotGlobex, getErr := fx.Repo.Get(globexCtx, fx.IDOf(acmeItem))
			if getErr != nil || fx.LabelOf(gotGlobex) != "globex-owned" {
				t.Fatalf("globex Get own same-ID row failed: got=%v err=%v", gotGlobex, getErr)
			}
			acmePage, listErr := fx.Repo.List(acmeCtx, ports.ListOpts{})
			if listErr != nil || len(acmePage.Items) != 1 || fx.LabelOf(acmePage.Items[0]) != "acme-secret" {
				t.Fatalf("acme List polluted by globex same-ID row: page=%+v err=%v", acmePage, listErr)
			}
			globexPage, listErr := fx.Repo.List(globexCtx, ports.ListOpts{})
			if listErr != nil || len(globexPage.Items) != 1 || fx.LabelOf(globexPage.Items[0]) != "globex-owned" {
				t.Fatalf("globex List mismatch for same-ID row: page=%+v err=%v", globexPage, listErr)
			}
			if delErr := fx.Repo.Delete(globexCtx, fx.IDOf(acmeItem)); delErr != nil {
				t.Fatalf("globex Delete own same-ID row failed: %v", delErr)
			}
		} else if !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("cross-tenant Put with same ID: want nil or ErrConflict, got %v", err)
		}

		got, err := fx.Repo.Get(acmeCtx, fx.IDOf(acmeItem))
		if err != nil || fx.LabelOf(got) != "acme-secret" {
			t.Fatalf("acme row altered after cross-tenant attempts: got=%v err=%v", got, err)
		}
	})

	t.Run("TxCommitAndRollback", func(t *testing.T) {
		fx := newFixture(t)
		if fx.Tx == nil {
			return
		}
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		committed := fx.NewItem("01J0TX00000000000000000001", "committed")
		if err := fx.Tx.InTx(ctx, func(txCtx context.Context) error {
			return fx.Repo.Put(txCtx, committed)
		}); err != nil {
			t.Fatalf("InTx commit: %v", err)
		}
		if _, err := fx.Repo.Get(ctx, fx.IDOf(committed)); err != nil {
			t.Fatalf("committed item not readable: %v", err)
		}

		rolledBack := fx.NewItem("01J0TX00000000000000000002", "rolled-back")
		sentinel := errors.New("abort transaction")
		err := fx.Tx.InTx(ctx, func(txCtx context.Context) error {
			if putErr := fx.Repo.Put(txCtx, rolledBack); putErr != nil {
				return putErr
			}
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("InTx rollback error: want %v, got %v", sentinel, err)
		}
		if _, err := fx.Repo.Get(ctx, fx.IDOf(rolledBack)); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("rolled-back item leaked: want ErrNotFound, got %v", err)
		}

		panickedItem := fx.NewItem("01J0TX00000000000000000003", "panicked")
		var recovered any
		func() {
			defer func() {
				recovered = recover()
			}()
			_ = fx.Tx.InTx(ctx, func(txCtx context.Context) error {
				if putErr := fx.Repo.Put(txCtx, panickedItem); putErr != nil {
					t.Errorf("Put before panic failed: %v", putErr)
				}
				panic("simulated tx panic")
			})
		}()
		if recovered != "simulated tx panic" {
			t.Fatalf("InTx panic did not propagate: got %v", recovered)
		}
		if _, err := fx.Repo.Get(ctx, fx.IDOf(panickedItem)); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("panicked tx item leaked: want ErrNotFound, got %v", err)
		}
	})
}

// RunVersionedRepoSuite verifies compare-and-swap optimistic concurrency
// (PutIfVersion) and tenant isolation on a ports.VersionedRepo[T].
func RunVersionedRepoSuite[T any](t *testing.T, newFixture func(t *testing.T) VersionedRepoFixture[T]) {
	t.Helper()

	t.Run("CompareAndSwapAndConflicts", func(t *testing.T) {
		fx := newFixture(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)
		const id = "01J0VER0000000000000000001"

		// Non-zero baseVersion on missing row must fail with ErrConflict.
		if err := fx.Repo.PutIfVersion(ctx, fx.NewItem(id, "bad-init", 2), 1); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("PutIfVersion missing row base=1: want ErrConflict, got %v", err)
		}

		// Initial insert with baseVersion=0 succeeds.
		if err := fx.Repo.PutIfVersion(ctx, fx.NewItem(id, "v1", 1), 0); err != nil {
			t.Fatalf("PutIfVersion initial base=0: %v", err)
		}
		got, err := fx.Repo.Get(ctx, id)
		if err != nil || fx.VersionOf(got) != 1 || fx.LabelOf(got) != "v1" {
			t.Fatalf("Get after initial PutIfVersion: got=%v err=%v", got, err)
		}

		// Stale baseVersion=0 or future baseVersion=99 must fail with ErrConflict.
		if err := fx.Repo.PutIfVersion(ctx, fx.NewItem(id, "stale", 2), 0); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("PutIfVersion stale base=0: want ErrConflict, got %v", err)
		}
		if err := fx.Repo.PutIfVersion(ctx, fx.NewItem(id, "future", 100), 99); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("PutIfVersion future base=99: want ErrConflict, got %v", err)
		}

		// Matching baseVersion=1 succeeds.
		if err := fx.Repo.PutIfVersion(ctx, fx.NewItem(id, "v2", 2), 1); err != nil {
			t.Fatalf("PutIfVersion matching base=1: %v", err)
		}
		got, err = fx.Repo.Get(ctx, id)
		if err != nil || fx.VersionOf(got) != 2 || fx.LabelOf(got) != "v2" {
			t.Fatalf("Get after v2 PutIfVersion: got=%v err=%v", got, err)
		}
	})

	t.Run("TenantIsolation", func(t *testing.T) {
		fx := newFixture(t)
		if !fx.TenantScoped {
			return
		}
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, AcmeAccountID)
		globexCtx := ports.WithAccount(noAcct, GlobexAccountID)
		const id = "plugin/github"

		if err := fx.Repo.PutIfVersion(noAcct, fx.NewItem(id, "anon", 1), 0); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("PutIfVersion without account: want ErrMissingAccount, got %v", err)
		}
		if err := fx.Repo.PutIfVersion(acmeCtx, fx.NewItem(id, "acme-v1", 1), 0); err != nil {
			t.Fatalf("acme PutIfVersion base=0: %v", err)
		}

		if err := fx.Repo.PutIfVersion(globexCtx, fx.NewItem(id, "globex-v1", 1), 0); err == nil {
			// Per-(account, id) scoped implementations keep independent versions per tenant.
			if err := fx.Repo.PutIfVersion(globexCtx, fx.NewItem(id, "globex-v2", 2), 1); err != nil {
				t.Fatalf("globex PutIfVersion base=1: %v", err)
			}
			gotGlobex, getErr := fx.Repo.Get(globexCtx, id)
			if getErr != nil || fx.VersionOf(gotGlobex) != 2 || fx.LabelOf(gotGlobex) != "globex-v2" {
				t.Fatalf("globex Get mismatch: got=%v err=%v", gotGlobex, getErr)
			}
		} else if !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("globex PutIfVersion same ID: want nil or ErrConflict, got %v", err)
		}

		gotAcme, err := fx.Repo.Get(acmeCtx, id)
		if err != nil || fx.VersionOf(gotAcme) != 1 || fx.LabelOf(gotAcme) != "acme-v1" {
			t.Fatalf("acme row mutated by cross-tenant PutIfVersion: got=%v err=%v", gotAcme, err)
		}
	})
}

// RunFireClaimerSuite verifies idempotent single-winner fire deduplication,
// concurrent claim safety, tenant scoping, and transactional rollback on a
// ports.FireClaimer[T].
func RunFireClaimerSuite[T any](t *testing.T, newFixture func(t *testing.T) FireClaimerFixture[T]) {
	t.Helper()

	t.Run("SingleWinnerAndConcurrency", func(t *testing.T) {
		fx := newFixture(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		won1, err := fx.Claimer.ClaimFire(ctx, fx.NewRun("fire-seq-1"))
		if err != nil || !won1 {
			t.Fatalf("first ClaimFire: want (true, nil), got (%v, %v)", won1, err)
		}
		won2, err := fx.Claimer.ClaimFire(ctx, fx.NewRun("fire-seq-1"))
		if err != nil || won2 {
			t.Fatalf("duplicate ClaimFire: want (false, nil), got (%v, %v)", won2, err)
		}
		wonDistinct, err := fx.Claimer.ClaimFire(ctx, fx.NewRun("fire-seq-2"))
		if err != nil || !wonDistinct {
			t.Fatalf("distinct ClaimFire: want (true, nil), got (%v, %v)", wonDistinct, err)
		}

		// Concurrent race on the same fire ID: exactly one winner.
		const racers = 16
		start := make(chan struct{})
		var winners atomic.Int32
		var errCount atomic.Int32
		var wg sync.WaitGroup
		wg.Add(racers)
		for i := 0; i < racers; i++ {
			go func() {
				defer wg.Done()
				<-start
				won, claimErr := fx.Claimer.ClaimFire(ctx, fx.NewRun("fire-concurrent-1"))
				if claimErr != nil {
					errCount.Add(1)
					return
				}
				if won {
					winners.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if errCount.Load() != 0 {
			t.Fatalf("concurrent ClaimFire produced %d errors", errCount.Load())
		}
		if winners.Load() != 1 {
			t.Fatalf("concurrent ClaimFire winners: want 1, got %d", winners.Load())
		}
	})

	t.Run("TenancyAndTxRollback", func(t *testing.T) {
		fx := newFixture(t)
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, AcmeAccountID)
		globexCtx := ports.WithAccount(noAcct, GlobexAccountID)

		if fx.TenantScoped {
			if _, err := fx.Claimer.ClaimFire(noAcct, fx.NewRun("fire-no-acct")); !errors.Is(err, ports.ErrMissingAccount) {
				t.Fatalf("ClaimFire without account: want ErrMissingAccount, got %v", err)
			}
			wonAcme, err := fx.Claimer.ClaimFire(acmeCtx, fx.NewRun("fire-shared-id"))
			if err != nil || !wonAcme {
				t.Fatalf("acme ClaimFire: want (true, nil), got (%v, %v)", wonAcme, err)
			}
			// Globex claiming the same fire ID must not fail with an error.
			if _, err := fx.Claimer.ClaimFire(globexCtx, fx.NewRun("fire-shared-id")); err != nil {
				t.Fatalf("globex ClaimFire: unexpected error %v", err)
			}
		}

		if fx.Tx != nil {
			sentinel := errors.New("abort fire claim")
			err := fx.Tx.InTx(acmeCtx, func(txCtx context.Context) error {
				won, claimErr := fx.Claimer.ClaimFire(txCtx, fx.NewRun("fire-tx-rollback"))
				if claimErr != nil || !won {
					return errors.New("expected win inside tx")
				}
				return sentinel
			})
			if !errors.Is(err, sentinel) {
				t.Fatalf("InTx fire rollback error: want %v, got %v", sentinel, err)
			}
			wonAfter, err := fx.Claimer.ClaimFire(acmeCtx, fx.NewRun("fire-tx-rollback"))
			if err != nil || !wonAfter {
				t.Fatalf("ClaimFire after tx rollback: want (true, nil), got (%v, %v)", wonAfter, err)
			}
		}
	})
}

// RunBalanceLedgerSuite verifies atomic reservation, settlement, release,
// insufficient balance enforcement, tenant isolation, and concurrency safety on
// a ports.BalanceLedger implementation.
func RunBalanceLedgerSuite(t *testing.T, newFixture func(t *testing.T) BalanceLedgerFixture) {
	t.Helper()

	t.Run("ReserveSettleReleaseAndValidation", func(t *testing.T) {
		fx := newFixture(t)
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, AcmeAccountID)
		globexCtx := ports.WithAccount(noAcct, GlobexAccountID)

		fx.SeedBalance(t, AcmeAccountID, 1000)
		fx.SeedBalance(t, GlobexAccountID, 500)

		if err := fx.Ledger.Reserve(noAcct, 100); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Reserve without account: want ErrMissingAccount, got %v", err)
		}
		if err := fx.Ledger.Settle(noAcct, 0, 0); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Settle without account: want ErrMissingAccount, got %v", err)
		}
		if err := fx.Ledger.Release(noAcct, 100); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Release without account: want ErrMissingAccount, got %v", err)
		}

		if err := fx.Ledger.Reserve(acmeCtx, 0); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Reserve(0): want ErrInvalidInput, got %v", err)
		}
		if err := fx.Ledger.Reserve(acmeCtx, -10); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Reserve(-10): want ErrInvalidInput, got %v", err)
		}
		if err := fx.Ledger.Release(acmeCtx, 0); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Release(0): want ErrInvalidInput, got %v", err)
		}
		if err := fx.Ledger.Release(acmeCtx, -5); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Release(-5): want ErrInvalidInput, got %v", err)
		}
		if err := fx.Ledger.Settle(acmeCtx, -1, 0); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Settle(-1, 0): want ErrInvalidInput, got %v", err)
		}
		if err := fx.Ledger.Settle(acmeCtx, 0, -1); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Settle(0, -1): want ErrInvalidInput, got %v", err)
		}

		// Reserve above available fails with ErrInsufficientBalance.
		if err := fx.Ledger.Reserve(acmeCtx, 1001); !errors.Is(err, ports.ErrInsufficientBalance) {
			t.Fatalf("Reserve(1001) on 1000: want ErrInsufficientBalance, got %v", err)
		}

		// Reserve then Release restores full available balance.
		if err := fx.Ledger.Reserve(acmeCtx, 1000); err != nil {
			t.Fatalf("Reserve(1000): %v", err)
		}
		if err := fx.Ledger.Reserve(acmeCtx, 1); !errors.Is(err, ports.ErrInsufficientBalance) {
			t.Fatalf("Reserve(1) with 0 available: want ErrInsufficientBalance, got %v", err)
		}
		if err := fx.Ledger.Release(acmeCtx, 1000); err != nil {
			t.Fatalf("Release(1000): %v", err)
		}
		if err := fx.Ledger.Release(acmeCtx, 1); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("Release exceeding reserved: want ErrConflict, got %v", err)
		}

		// Reserve 600, reject 500, settle (600 -> 400 actual), leaving 600 available.
		if err := fx.Ledger.Reserve(acmeCtx, 600); err != nil {
			t.Fatalf("Reserve(600): %v", err)
		}
		if err := fx.Ledger.Reserve(acmeCtx, 500); !errors.Is(err, ports.ErrInsufficientBalance) {
			t.Fatalf("Reserve(500) with 400 available: want ErrInsufficientBalance, got %v", err)
		}
		if err := fx.Ledger.Settle(acmeCtx, 601, 400); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("Settle exceeding reserved: want ErrConflict, got %v", err)
		}
		if err := fx.Ledger.Settle(acmeCtx, 600, 400); err != nil {
			t.Fatalf("Settle(600, 400): %v", err)
		}
		if err := fx.Ledger.Reserve(acmeCtx, 600); err != nil {
			t.Fatalf("Reserve remaining 600 after settle: %v", err)
		}
		if err := fx.Ledger.Reserve(acmeCtx, 1); !errors.Is(err, ports.ErrInsufficientBalance) {
			t.Fatalf("Reserve(1) when depleted: want ErrInsufficientBalance, got %v", err)
		}

		// Tenant isolation: globex still has its full 500 available.
		if err := fx.Ledger.Reserve(globexCtx, 500); err != nil {
			t.Fatalf("globex Reserve(500): %v", err)
		}
		if err := fx.Ledger.Reserve(globexCtx, 1); !errors.Is(err, ports.ErrInsufficientBalance) {
			t.Fatalf("globex Reserve(1) when depleted: want ErrInsufficientBalance, got %v", err)
		}
	})

	t.Run("ConcurrentReserveNoDoubleSpendAndTxRollback", func(t *testing.T) {
		fx := newFixture(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)
		fx.SeedBalance(t, AcmeAccountID, 1000)

		const racers = 10
		start := make(chan struct{})
		var succeeded atomic.Int32
		var insufficient atomic.Int32
		var otherErr atomic.Int32
		var wg sync.WaitGroup
		wg.Add(racers)
		for i := 0; i < racers; i++ {
			go func() {
				defer wg.Done()
				<-start
				err := fx.Ledger.Reserve(ctx, 300)
				switch {
				case err == nil:
					succeeded.Add(1)
				case errors.Is(err, ports.ErrInsufficientBalance):
					insufficient.Add(1)
				default:
					otherErr.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if otherErr.Load() != 0 {
			t.Fatalf("concurrent Reserve saw %d unexpected errors", otherErr.Load())
		}
		if succeeded.Load() != 3 || insufficient.Load() != 7 {
			t.Fatalf("concurrent Reserve(300) against 1000: want 3 ok / 7 insufficient, got %d ok / %d insufficient",
				succeeded.Load(), insufficient.Load())
		}

		if fx.Tx != nil {
			sentinel := errors.New("abort reserve tx")
			err := fx.Tx.InTx(ctx, func(txCtx context.Context) error {
				if rErr := fx.Ledger.Reserve(txCtx, 100); rErr != nil {
					return rErr
				}
				return sentinel
			})
			if !errors.Is(err, sentinel) {
				t.Fatalf("InTx ledger rollback error: want %v, got %v", sentinel, err)
			}
			// Remaining 100 must still be reservable after rollback.
			if err := fx.Ledger.Reserve(ctx, 100); err != nil {
				t.Fatalf("Reserve(100) after rolled-back tx: %v", err)
			}
		}
	})
}

// RunSecretsSuite verifies secret storage, reference scheme validation
// (keychain:, gsm:, env:), not-found handling, and non-leakage in errors.
func RunSecretsSuite(t *testing.T, newSecrets func(t *testing.T) ports.Secrets) {
	t.Helper()

	t.Run("SchemesRoundTripAndOverwrite", func(t *testing.T) {
		sec := newSecrets(t)
		ctx := context.Background()

		refs := []struct {
			ref string
			val string
		}{
			{"keychain:mcp/github/token", "ghp_secret_1"},
			{"gsm:SESSION_SIGNING_KEY", "ed25519_secret_2"},
			{"env:DATABASE_URL", "postgres://local:secret@localhost/hugo"},
		}
		for _, tc := range refs {
			if err := sec.Put(ctx, tc.ref, tc.val); err != nil {
				t.Fatalf("Put %q: %v", tc.ref, err)
			}
			got, err := sec.Get(ctx, tc.ref)
			if err != nil {
				t.Fatalf("Get %q: %v", tc.ref, err)
			}
			if got != tc.val {
				t.Fatalf("Get %q: value mismatch", tc.ref)
			}
		}

		if err := sec.Put(ctx, "gsm:SESSION_SIGNING_KEY", "rotated_secret"); err != nil {
			t.Fatalf("Put overwrite: %v", err)
		}
		got, err := sec.Get(ctx, "gsm:SESSION_SIGNING_KEY")
		if err != nil || got != "rotated_secret" {
			t.Fatalf("Get after overwrite: got=%q err=%v", got, err)
		}
	})

	t.Run("NotFoundAndInvalidRefs", func(t *testing.T) {
		sec := newSecrets(t)
		ctx := context.Background()

		if _, err := sec.Get(ctx, "gsm:DOES_NOT_EXIST"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get missing secret: want ErrNotFound, got %v", err)
		}

		invalid := []string{
			"",
			"no-scheme",
			"vault:unsupported/scheme",
			"keychain:",
			"gsm:has space",
			"env:has\nnewline",
			"keychain:../escape",
		}
		for _, ref := range invalid {
			if _, err := sec.Get(ctx, ref); !errors.Is(err, ports.ErrInvalidSecretRef) || !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("Get invalid ref %q: want ErrInvalidSecretRef/ErrInvalidInput, got %v", ref, err)
			}
			const secretSentinel = "super-sensitive-token-value-999"
			err := sec.Put(ctx, ref, secretSentinel)
			if !errors.Is(err, ports.ErrInvalidSecretRef) || !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("Put invalid ref %q: want ErrInvalidSecretRef/ErrInvalidInput, got %v", ref, err)
			}
			if strings.Contains(err.Error(), secretSentinel) {
				t.Fatalf("error leaked secret value for ref %q", ref)
			}
		}
	})
}

// RunBlobsSuite verifies SHA-256 content addressing, deduplication, non-nil
// reader guarantees on unknown SHA (AC-2), signed upload URLs, and tenant isolation.
func RunBlobsSuite(t *testing.T, newBlobs func(t *testing.T) ports.Blobs) {
	t.Helper()

	t.Run("PutGetExistsAndDedupe", func(t *testing.T) {
		blobs := newBlobs(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		payload := []byte("hugo content-addressed blob payload")
		wantSum := sha256.Sum256(payload)
		wantSHA := hex.EncodeToString(wantSum[:])

		exists, err := blobs.Exists(ctx, wantSHA)
		if err != nil || exists {
			t.Fatalf("Exists before Put: want (false, nil), got (%v, %v)", exists, err)
		}

		info1, err := blobs.Put(ctx, bytes.NewReader(payload), "text/plain")
		if err != nil {
			t.Fatalf("Put 1: %v", err)
		}
		if info1.SHA256 != wantSHA {
			t.Fatalf("SHA256 mismatch: want %s, got %s", wantSHA, info1.SHA256)
		}
		if info1.Size != int64(len(payload)) {
			t.Fatalf("Size mismatch: want %d, got %d", len(payload), info1.Size)
		}

		info2, err := blobs.Put(ctx, bytes.NewReader(payload), "text/plain")
		if err != nil {
			t.Fatalf("Put 2 (dedupe): %v", err)
		}
		if info2.SHA256 != info1.SHA256 || info2.Size != info1.Size {
			t.Fatalf("dedupe mismatch: first=%+v second=%+v", info1, info2)
		}

		exists, err = blobs.Exists(ctx, wantSHA)
		if err != nil || !exists {
			t.Fatalf("Exists after Put: want (true, nil), got (%v, %v)", exists, err)
		}

		rc, gotInfo, err := blobs.Get(ctx, wantSHA)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if rc == nil {
			t.Fatalf("Get returned nil reader with nil error")
		}
		defer rc.Close()

		data, err := io.ReadAll(rc)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if !bytes.Equal(data, payload) {
			t.Fatalf("Get bytes mismatch: want %q, got %q", payload, data)
		}
		if gotInfo.SHA256 != wantSHA || gotInfo.Size != int64(len(payload)) {
			t.Fatalf("Get info mismatch: %+v", gotInfo)
		}
	})

	t.Run("GetUnknownReturnsErrNotFound", func(t *testing.T) {
		blobs := newBlobs(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		unknownSHA := strings.Repeat("a", 64)
		rc, _, err := blobs.Get(ctx, unknownSHA)
		if rc == nil && err == nil {
			t.Fatalf("Blobs.Get returned nil reader with nil error for unknown sha")
		}
		if !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Blobs.Get unknown sha: want ErrNotFound, got %v", err)
		}
		if rc != nil {
			_ = rc.Close()
			t.Fatalf("Blobs.Get unknown sha: expected nil reader on ErrNotFound")
		}
	})

	t.Run("SignedUploadURLAndTenantIsolation", func(t *testing.T) {
		blobs := newBlobs(t)
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, AcmeAccountID)
		globexCtx := ports.WithAccount(noAcct, GlobexAccountID)

		payload := []byte("tenant isolated attachment")
		sum := sha256.Sum256(payload)
		digest := hex.EncodeToString(sum[:])

		if _, err := blobs.Put(noAcct, bytes.NewReader(payload), "application/octet-stream"); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Put without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := blobs.SignedUploadURL(noAcct, ports.SignedUploadRequest{
			SHA256:      digest,
			Size:        int64(len(payload)),
			ContentType: "application/octet-stream",
		}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("SignedUploadURL without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := blobs.Exists(noAcct, digest); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Exists without account: want ErrMissingAccount, got %v", err)
		}
		if _, _, err := blobs.Get(noAcct, digest); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Get without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := blobs.SignedUploadURL(acmeCtx, ports.SignedUploadRequest{SHA256: "not-a-sha", Size: 10}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("SignedUploadURL invalid sha: want ErrInvalidInput, got %v", err)
		}
		if _, err := blobs.SignedUploadURL(acmeCtx, ports.SignedUploadRequest{SHA256: digest, Size: -1}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("SignedUploadURL negative size: want ErrInvalidInput, got %v", err)
		}

		signed, err := blobs.SignedUploadURL(acmeCtx, ports.SignedUploadRequest{
			SHA256:      digest,
			Size:        int64(len(payload)),
			ContentType: "application/octet-stream",
		})
		if err != nil {
			t.Fatalf("SignedUploadURL before Put: %v", err)
		}
		if signed.Exists || signed.URL == "" || signed.Method == "" {
			t.Fatalf("SignedUploadURL before Put: expected Exists=false with URL and Method, got %+v", signed)
		}

		if _, err := blobs.Put(acmeCtx, bytes.NewReader(payload), "application/octet-stream"); err != nil {
			t.Fatalf("Put acme: %v", err)
		}

		signedAfter, err := blobs.SignedUploadURL(acmeCtx, ports.SignedUploadRequest{
			SHA256:      digest,
			Size:        int64(len(payload)),
			ContentType: "application/octet-stream",
		})
		if err != nil {
			t.Fatalf("SignedUploadURL after Put: %v", err)
		}
		if !signedAfter.Exists || signedAfter.URL != "" {
			t.Fatalf("SignedUploadURL after Put: want Exists=true and empty URL, got %+v", signedAfter)
		}

		// Cross-tenant isolation: globex must not observe acme's blob.
		if exists, err := blobs.Exists(globexCtx, digest); err != nil || exists {
			t.Fatalf("cross-tenant Exists: want (false, nil), got (%v, %v)", exists, err)
		}
		rc, _, err := blobs.Get(globexCtx, digest)
		if !errors.Is(err, ports.ErrNotFound) || rc != nil {
			if rc != nil {
				_ = rc.Close()
			}
			t.Fatalf("cross-tenant Get: want (nil, ErrNotFound), got (rc=%v, err=%v)", rc, err)
		}
		globexSigned, err := blobs.SignedUploadURL(globexCtx, ports.SignedUploadRequest{
			SHA256:      digest,
			Size:        int64(len(payload)),
			ContentType: "application/octet-stream",
		})
		if err != nil || globexSigned.Exists || globexSigned.URL == "" {
			t.Fatalf("cross-tenant SignedUploadURL leaked existence: %+v err=%v", globexSigned, err)
		}
	})
}

// RunBusSuite verifies topic fan-out, publish order, topic isolation,
// unsubscribe closing, context cancellation, and input validation on a Bus.
func RunBusSuite(t *testing.T, newBus func(t *testing.T) ports.Bus) {
	t.Helper()

	t.Run("FanOutOrderingAndIsolation", func(t *testing.T) {
		bus := newBus(t)
		ctx := context.Background()

		sub1, err := bus.Subscribe(ctx, "events.bot.1")
		if err != nil {
			t.Fatalf("Subscribe sub1: %v", err)
		}
		defer func() { _ = sub1.Unsubscribe() }()

		sub2, err := bus.Subscribe(ctx, "events.bot.1")
		if err != nil {
			t.Fatalf("Subscribe sub2: %v", err)
		}
		defer func() { _ = sub2.Unsubscribe() }()

		other, err := bus.Subscribe(ctx, "events.bot.2")
		if err != nil {
			t.Fatalf("Subscribe other: %v", err)
		}
		defer func() { _ = other.Unsubscribe() }()

		want := [][]byte{[]byte("msg-1"), []byte("msg-2"), []byte("msg-3")}
		for _, p := range want {
			if err := bus.Publish(ctx, "events.bot.1", p); err != nil {
				t.Fatalf("Publish %q: %v", p, err)
			}
		}

		for _, sub := range []ports.Subscription{sub1, sub2} {
			for i, w := range want {
				select {
				case msg, ok := <-sub.Messages():
					if !ok {
						t.Fatalf("subscription closed prematurely at index %d", i)
					}
					if msg.Topic != "events.bot.1" || !bytes.Equal(msg.Payload, w) {
						t.Fatalf("message %d mismatch: got topic=%q payload=%q", i, msg.Topic, msg.Payload)
					}
				case <-time.After(2 * time.Second):
					t.Fatalf("timed out waiting for message %d", i)
				}
			}
		}

		select {
		case msg := <-other.Messages():
			t.Fatalf("topic isolation violated: other topic received %+v", msg)
		default:
		}
	})

	t.Run("UnsubscribeAndCancelCloseChannel", func(t *testing.T) {
		bus := newBus(t)
		ctx := context.Background()

		sub, err := bus.Subscribe(ctx, "events.close")
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		if err := sub.Unsubscribe(); err != nil {
			t.Fatalf("Unsubscribe 1: %v", err)
		}
		if err := sub.Unsubscribe(); err != nil {
			t.Fatalf("Unsubscribe 2 (idempotent): %v", err)
		}
		if _, ok := <-sub.Messages(); ok {
			t.Fatalf("expected closed channel after Unsubscribe")
		}

		cancelCtx, cancel := context.WithCancel(ctx)
		sub2, err := bus.Subscribe(cancelCtx, "events.cancel")
		if err != nil {
			t.Fatalf("Subscribe cancel: %v", err)
		}
		cancel()
		select {
		case _, ok := <-sub2.Messages():
			if ok {
				t.Fatalf("expected closed channel after context cancellation")
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for cancelled subscription channel to close")
		}

		if err := bus.Publish(ctx, "", []byte("x")); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Publish empty topic: want ErrInvalidInput, got %v", err)
		}
		if _, err := bus.Subscribe(ctx, ""); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Subscribe empty topic: want ErrInvalidInput, got %v", err)
		}
	})
}

// RunClockSuite verifies Now and After semantics for both controllable fake
// clocks (when advance is non-nil) and real clocks (when advance is nil).
func RunClockSuite(t *testing.T, newClock func(t *testing.T) (ports.Clock, func(d time.Duration))) {
	t.Helper()

	t.Run("NowAndAfter", func(t *testing.T) {
		clk, advance := newClock(t)
		start := clk.Now()
		if start.IsZero() {
			t.Fatalf("Now returned zero time")
		}
		if start.Location() != time.UTC {
			t.Fatalf("Now should return UTC time, got %v", start.Location())
		}

		select {
		case fired := <-clk.After(0):
			if fired.Before(start) {
				t.Fatalf("After(0) fired before start: %v < %v", fired, start)
			}
		case <-time.After(time.Second):
			t.Fatalf("After(0) did not fire immediately")
		}

		if advance == nil {
			select {
			case fired := <-clk.After(5 * time.Millisecond):
				if fired.Before(start) {
					t.Fatalf("real clock After fired before start")
				}
			case <-time.After(time.Second):
				t.Fatalf("real clock After(5ms) timed out")
			}
			return
		}

		ch10 := clk.After(10 * time.Second)
		ch30 := clk.After(30 * time.Second)

		advance(5 * time.Second)
		if got := clk.Now(); !got.Equal(start.Add(5 * time.Second)) {
			t.Fatalf("Now after +5s: want %v, got %v", start.Add(5*time.Second), got)
		}
		select {
		case ts := <-ch10:
			t.Fatalf("10s timer fired early at +5s: %v", ts)
		default:
		}

		advance(5 * time.Second)
		select {
		case ts := <-ch10:
			if !ts.Equal(start.Add(10 * time.Second)) {
				t.Fatalf("10s timer timestamp: want %v, got %v", start.Add(10*time.Second), ts)
			}
		default:
			t.Fatalf("10s timer did not fire at +10s")
		}
		select {
		case ts := <-ch30:
			t.Fatalf("30s timer fired early at +10s: %v", ts)
		default:
		}

		advance(20 * time.Second)
		select {
		case ts := <-ch30:
			if !ts.Equal(start.Add(30 * time.Second)) {
				t.Fatalf("30s timer timestamp: want %v, got %v", start.Add(30*time.Second), ts)
			}
		default:
			t.Fatalf("30s timer did not fire at +30s")
		}
	})
}

// RunCommandsSuite verifies monotonic per-device CSeq assignment, tenant
// scoping, and input validation on a ports.Commands implementation.
func RunCommandsSuite(t *testing.T, newCommands func(t *testing.T) ports.Commands) {
	t.Helper()

	t.Run("MonotonicCSeqAndTenancy", func(t *testing.T) {
		cmds := newCommands(t)
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, AcmeAccountID)
		globexCtx := ports.WithAccount(noAcct, GlobexAccountID)

		if _, err := cmds.Enqueue(noAcct, "dev-1", "bot.update", json.RawMessage(`{}`)); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Enqueue without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := cmds.Enqueue(acmeCtx, "", "bot.update", json.RawMessage(`{}`)); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Enqueue empty deviceID: want ErrInvalidInput, got %v", err)
		}
		if _, err := cmds.Enqueue(acmeCtx, "dev-1", "", json.RawMessage(`{}`)); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Enqueue empty cmdType: want ErrInvalidInput, got %v", err)
		}

		for wantSeq := int64(1); wantSeq <= 3; wantSeq++ {
			cmd, err := cmds.Enqueue(acmeCtx, "dev-1", "bot.update", json.RawMessage(`{"name":"atlas"}`))
			if err != nil {
				t.Fatalf("Enqueue %d: %v", wantSeq, err)
			}
			if cmd.CSeq != wantSeq {
				t.Fatalf("CSeq mismatch: want %d, got %d", wantSeq, cmd.CSeq)
			}
			if cmd.Status != ports.CommandStatusPending {
				t.Fatalf("Status mismatch: want %q, got %q", ports.CommandStatusPending, cmd.Status)
			}
			if cmd.AccountID != AcmeAccountID || cmd.DeviceID != "dev-1" {
				t.Fatalf("command metadata mismatch: %+v", cmd)
			}
		}

		// Independent device and independent tenant each start at CSeq 1.
		dev2Cmd, err := cmds.Enqueue(acmeCtx, "dev-2", "routine.fire", json.RawMessage(`{}`))
		if err != nil || dev2Cmd.CSeq != 1 {
			t.Fatalf("dev-2 first command: want CSeq 1, got %+v err=%v", dev2Cmd, err)
		}
		globexCmd, err := cmds.Enqueue(globexCtx, "dev-1", "bot.update", json.RawMessage(`{}`))
		if err != nil || globexCmd.CSeq != 1 {
			t.Fatalf("globex dev-1 first command: want CSeq 1, got %+v err=%v", globexCmd, err)
		}
	})
}

// RunAppliersSuite verifies registration validation and duplicate conflict
// handling on a ports.Appliers implementation.
func RunAppliersSuite(t *testing.T, newAppliers func(t *testing.T) ports.Appliers) {
	t.Helper()

	t.Run("RegisterAndDuplicateConflict", func(t *testing.T) {
		appliers := newAppliers(t)
		noop := func(context.Context, ports.Command) (ports.CommandResult, error) {
			return ports.CommandResult{}, nil
		}

		if err := appliers.Register("", noop); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Register empty cmdType: want ErrInvalidInput, got %v", err)
		}
		if err := appliers.Register("bot.update", nil); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Register nil applier: want ErrInvalidInput, got %v", err)
		}
		if err := appliers.Register("bot.update", noop); err != nil {
			t.Fatalf("Register first: %v", err)
		}
		if err := appliers.Register("bot.update", noop); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("Register duplicate: want ErrConflict, got %v", err)
		}
	})
}

// RunForwarderSuite verifies live forwarding to an online device and clean
// ErrBotOffline signaling (without partial writes) for offline devices.
func RunForwarderSuite(t *testing.T, newFixture func(t *testing.T) ForwarderFixture) {
	t.Helper()

	t.Run("OnlineAndOfflineForwarding", func(t *testing.T) {
		fx := newFixture(t)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		if err := fx.Forwarder.Forward(rec, req, ""); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Forward empty deviceID: want ErrInvalidInput, got %v", err)
		}

		onlineRec := httptest.NewRecorder()
		onlineReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		if err := fx.Forwarder.Forward(onlineRec, onlineReq, fx.OnlineDeviceID); err != nil {
			t.Fatalf("Forward online device: %v", err)
		}
		if onlineRec.Code != http.StatusOK {
			t.Fatalf("online status: want 200, got %d", onlineRec.Code)
		}
		if fx.ExpectedBody != "" && onlineRec.Body.String() != fx.ExpectedBody {
			t.Fatalf("online body: want %q, got %q", fx.ExpectedBody, onlineRec.Body.String())
		}
		if fx.ExpectedHeader != "" && onlineRec.Header().Get(fx.ExpectedHeader) != fx.ExpectedValue {
			t.Fatalf("online header %q: want %q, got %q", fx.ExpectedHeader, fx.ExpectedValue, onlineRec.Header().Get(fx.ExpectedHeader))
		}

		offlineRec := httptest.NewRecorder()
		offlineReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/1/messages", nil)
		err := fx.Forwarder.Forward(offlineRec, offlineReq, fx.OfflineDeviceID)
		if !errors.Is(err, ports.ErrBotOffline) {
			t.Fatalf("Forward offline device: want ErrBotOffline, got %v", err)
		}
		if offlineRec.Flushed || offlineRec.Body.Len() != 0 {
			t.Fatalf("Forward offline device wrote partial response: flushed=%v body=%q", offlineRec.Flushed, offlineRec.Body.String())
		}
	})
}

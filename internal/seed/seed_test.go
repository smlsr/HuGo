package seed

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "Makefile")); err != nil {
		t.Fatalf("expected Makefile at repo root %s: %v", root, err)
	}
	return root
}

func openTempPostgresDB(t *testing.T) (string, bool) {
	t.Helper()
	baseDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		if os.Getenv("TEST_DATABASE_URL") != "" {
			t.Fatalf("open TEST_DATABASE_URL (%s): %v", safePostgresLabel(baseDSN), classifyConnError(err))
		}
		return "", false
	}
	defer adminDB.Close()

	pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := adminDB.PingContext(pingCtx); err != nil {
		if os.Getenv("TEST_DATABASE_URL") != "" {
			t.Fatalf("ping TEST_DATABASE_URL (%s): %v", safePostgresLabel(baseDSN), classifyConnError(err))
		}
		return "", false
	}

	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	dbName := "hugo_seed_test_" + hex.EncodeToString(rnd[:])

	if _, err := adminDB.ExecContext(context.Background(), fmt.Sprintf(`CREATE DATABASE "%s"`, dbName)); err != nil {
		t.Fatalf("create temp database %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		cleanupDB, err := sql.Open("pgx", baseDSN)
		if err != nil {
			return
		}
		defer cleanupDB.Close()
		_, _ = cleanupDB.ExecContext(context.Background(),
			`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`,
			dbName,
		)
		_, _ = cleanupDB.ExecContext(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS "%s"`, dbName))
	})

	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse base DSN: %v", err)
	}
	u.Path = "/" + dbName
	return u.String(), true
}

type recordingStore struct {
	inner      Store
	resetOrder []string
	failOn     string
}

func (s *recordingStore) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.inner.InTx(ctx, fn)
}

func (s *recordingStore) Upsert(ctx context.Context, section Section, record Record) (bool, error) {
	if s.failOn != "" && section.Entity == s.failOn {
		return false, errors.New("injected upsert failure")
	}
	return s.inner.Upsert(ctx, section, record)
}

func (s *recordingStore) Reset(ctx context.Context, entity string, tenantScoped bool) (int, error) {
	s.resetOrder = append(s.resetOrder, entity)
	return s.inner.Reset(ctx, entity, tenantScoped)
}

func (s *recordingStore) PrepareResetAccounts(ctx context.Context, manifestAccountIDs []string) error {
	if p, ok := s.inner.(resetAccountPreparer); ok {
		return p.PrepareResetAccounts(ctx, manifestAccountIDs)
	}
	return nil
}

type typedPlan struct {
	ID           string
	Name         string
	Entitlements map[string]any
}

type typedDevice struct {
	ID        string
	AccountID string
	Name      string
}

func TestAC1_IdempotentSeedReportsZeroRowsChangedOnSecondRun(t *testing.T) {
	ctx := context.Background()

	t.Run("repo_store_load_order_idempotency_update_reset_and_rollback", func(t *testing.T) {
		tx := fakes.NewMemoryTx()
		plansRepo := fakes.NewMemoryRepo(
			func(p typedPlan) string { return p.ID },
			fakes.WithTx[typedPlan](tx),
			fakes.WithGlobalScope[typedPlan](),
		)
		recordID := func(r Record) string { s, _ := r["id"].(string); return s }
		accountsRepo := fakes.NewMemoryRepo(recordID, fakes.WithTx[Record](tx), fakes.WithGlobalScope[Record](), fakes.WithClone(cloneRecord))
		grantsRepo := fakes.NewMemoryRepo(recordID, fakes.WithTx[Record](tx), fakes.WithClone(cloneRecord))
		mappingsRepo := fakes.NewMemoryRepo(recordID, fakes.WithTx[Record](tx), fakes.WithClone(cloneRecord))

		store, err := NewRepoStore(tx, map[string]EntityRepository{
			"plans": NewTypedRepoAdapter(plansRepo, TypedRepoConfig[typedPlan]{
				GetID: func(p typedPlan) string { return p.ID },
				FromRecord: func(r Record) (typedPlan, error) {
					id, _ := r["id"].(string)
					name, _ := r["name"].(string)
					ent, _ := r["entitlements"].(map[string]any)
					return typedPlan{ID: id, Name: name, Entitlements: ent}, nil
				},
				ToRecord: func(p typedPlan) Record {
					return Record{"id": p.ID, "name": p.Name, "entitlements": p.Entitlements}
				},
			}),
			"accounts":           NewRecordRepoAdapter(accountsRepo, RecordRepoOptions{}),
			"grants":             NewRecordRepoAdapter(grantsRepo, RecordRepoOptions{TenantScoped: true}),
			"sso_group_mappings": NewRecordRepoAdapter(mappingsRepo, RecordRepoOptions{TenantScoped: true}),
		})
		if err != nil {
			t.Fatalf("NewRepoStore: %v", err)
		}
		recStore := &recordingStore{inner: store}

		manifestsFS := fstest.MapFS{
			"000-index.yaml": {Data: []byte(`
version: 1
manifests:
  - 010-plans.yaml
  - file: 020-accounts.yaml
    owner: SEED-CORE
  - 040-grants.yaml
`)},
			"010-plans.yaml": {Data: []byte(`
version: 1
entity: plans
natural_key: [id]
records:
  - id: free
    name: Free
    entitlements:
      max_bots: 1
  - id: pro
    name: Pro
    entitlements:
      max_bots: 10
`)},
			"020-accounts.yaml": {Data: []byte(`
version: 1
depends_on: [010-plans]
entity: accounts
natural_key: [slug]
records:
  - id: 01J0000000000000000000ACME
    slug: acme
    name: Acme Robotics
    plan_id: pro
  - id: 01J0000000000000000000GLOB
    slug: globex
    name: Globex
    plan_id: free
`)},
			"040-grants.yaml": {Data: []byte(`
version: 1
depends_on: [020-accounts.yaml]
sections:
  - entity: grants
    natural_key: [account_id, user_id, role, scope_type, scope_id]
    tenant_scoped: true
    records:
      - account_id: 01J0000000000000000000ACME
        user_id: 01J0000000000000000000OWNR
        role: owner
        scope_type: account
        scope_id: 01J0000000000000000000ACME
      - account_id: 01J0000000000000000000GLOB
        user_id: 01J0000000000000000000GLOW
        role: owner
        scope_type: account
        scope_id: 01J0000000000000000000GLOB
  - entity: sso_group_mappings
    natural_key: [account_id, idp, idp_group]
    tenant_scoped: true
    records:
      - account_id: 01J0000000000000000000ACME
        idp: fake
        idp_group: hugo-owners
        role: owner
        scope_type: account
        scope_id: 01J0000000000000000000ACME
`)},
		}

		runner, err := NewRunner(recStore, WithFS(manifestsFS), WithClock(fakes.NewFakeClock(time.Time{})))
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		// Run #1: inserts all 7 records across 3 manifests.
		r1, err := runner.Run(ctx, RunOptions{})
		if err != nil {
			t.Fatalf("Run #1: %v", err)
		}
		if r1.TotalRecords != 7 || r1.RowsChanged != 7 || len(r1.Manifests) != 3 {
			t.Fatalf("Run #1 report = %+v, want total=7 changed=7 manifests=3", r1)
		}
		if r1.Manifests[0].Changed != 2 || r1.Manifests[1].Changed != 2 || r1.Manifests[2].Changed != 3 {
			t.Errorf("Run #1 per-manifest changed = [%d, %d, %d], want [2, 2, 3]",
				r1.Manifests[0].Changed, r1.Manifests[1].Changed, r1.Manifests[2].Changed)
		}

		// Verify tenant isolation in grantsRepo: acme sees only acme's grant.
		acmeGrants, err := grantsRepo.List(ports.WithAccount(ctx, "01J0000000000000000000ACME"), ports.ListOpts{})
		if err != nil || len(acmeGrants.Items) != 1 {
			t.Fatalf("acme grants = (%d, %v), want (1, nil)", len(acmeGrants.Items), err)
		}

		// Run #2: completely idempotent — 0 rows changed.
		r2, err := runner.Run(ctx, RunOptions{})
		if err != nil {
			t.Fatalf("Run #2: %v", err)
		}
		if r2.TotalRecords != 7 || r2.RowsChanged != 0 {
			t.Fatalf("Run #2 report = %+v, want total=7 changed=0", r2)
		}
		for _, m := range r2.Manifests {
			if m.Changed != 0 || m.Unchanged != m.Total {
				t.Errorf("Run #2 manifest %s = %+v, want changed=0 unchanged=%d", m.Manifest, m, m.Total)
			}
		}

		// Update 1 record -> reports exactly 1 row changed, then rerun reports 0.
		manifestsFS["020-accounts.yaml"].Data = []byte(`
version: 1
depends_on: [010-plans]
entity: accounts
natural_key: [slug]
records:
  - id: 01J0000000000000000000ACME
    slug: acme
    name: Acme Robotics Inc
    plan_id: pro
  - id: 01J0000000000000000000GLOB
    slug: globex
    name: Globex
    plan_id: free
`)
		r3, err := runner.Run(ctx, RunOptions{})
		if err != nil {
			t.Fatalf("Run #3 (update): %v", err)
		}
		if r3.RowsChanged != 1 || r3.Manifests[1].Changed != 1 || r3.Manifests[0].Changed != 0 || r3.Manifests[2].Changed != 0 {
			t.Errorf("Run #3 report = %+v, want 1 row changed in 020-accounts only", r3)
		}
		r4, err := runner.Run(ctx, RunOptions{})
		if err != nil || r4.RowsChanged != 0 {
			t.Fatalf("Run #4 after update = (%+v, %v), want changed=0", r4, err)
		}

		// Reset clears in exact reverse dependency order, then reloads cleanly.
		recStore.resetOrder = nil
		rReset, err := runner.Run(ctx, RunOptions{Reset: true})
		if err != nil {
			t.Fatalf("Run --reset: %v", err)
		}
		wantOrder := []string{"sso_group_mappings", "grants", "accounts", "plans"}
		if !slices.Equal(recStore.resetOrder, wantOrder) {
			t.Errorf("reset order = %v, want %v", recStore.resetOrder, wantOrder)
		}
		if rReset.RowsReset != 7 || rReset.RowsChanged != 7 || !rReset.Reset {
			t.Errorf("Run --reset report = %+v, want reset=true rowsReset=7 rowsChanged=7", rReset)
		}
		rAfterReset, err := runner.Run(ctx, RunOptions{})
		if err != nil || rAfterReset.RowsChanged != 0 {
			t.Fatalf("Run after --reset = (%+v, %v), want changed=0", rAfterReset, err)
		}

		// Mid-transaction failure rolls back earlier reset/upserts atomically.
		recStore.failOn = "grants"
		if _, err := runner.Run(ctx, RunOptions{Reset: true}); err == nil {
			t.Fatal("expected error when grants upsert fails")
		}
		recStore.failOn = ""
		// Because InTx rolled back, all 7 rows must still be present and unchanged!
		rAfterRollback, err := runner.Run(ctx, RunOptions{})
		if err != nil || rAfterRollback.RowsChanged != 0 {
			t.Fatalf("Run after rolled-back --reset = (%+v, %v), want changed=0 (state preserved)", rAfterRollback, err)
		}
	})

	t.Run("repeated_parent_entity_resets_after_child_introduced_later", func(t *testing.T) {
		tx := fakes.NewMemoryTx()
		recordID := func(r Record) string { s, _ := r["id"].(string); return s }
		usersRepo := fakes.NewMemoryRepo(recordID, fakes.WithTx[Record](tx), fakes.WithGlobalScope[Record](), fakes.WithClone(cloneRecord))
		membershipsRepo := fakes.NewMemoryRepo(recordID, fakes.WithTx[Record](tx), fakes.WithGlobalScope[Record](), fakes.WithClone(cloneRecord))

		store, err := NewRepoStore(tx, map[string]EntityRepository{
			"users":       NewRecordRepoAdapter(usersRepo, RecordRepoOptions{}),
			"memberships": NewRecordRepoAdapter(membershipsRepo, RecordRepoOptions{}),
		})
		if err != nil {
			t.Fatalf("NewRepoStore: %v", err)
		}
		recStore := &recordingStore{inner: store}

		manifestsFS := fstest.MapFS{
			"000-index.yaml": {Data: []byte(`
version: 1
manifests:
  - 010-users.yaml
  - 020-memberships.yaml
  - 030-extra-users.yaml
`)},
			"010-users.yaml": {Data: []byte(`
version: 1
entity: users
natural_key: [email]
records:
  - id: 01J0000000000000000000OWNR
    email: owner@acme.test
`)},
			"020-memberships.yaml": {Data: []byte(`
version: 1
depends_on: [010-users]
entity: memberships
natural_key: [user_id]
records:
  - id: 01J0000000000000000000MEM1
    user_id: 01J0000000000000000000OWNR
`)},
			"030-extra-users.yaml": {Data: []byte(`
version: 1
depends_on: [020-memberships]
entity: users
natural_key: [email]
records:
  - id: 01J0000000000000000000ADMN
    email: admin@acme.test
`)},
		}

		runner, err := NewRunner(recStore, WithFS(manifestsFS))
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		if _, err := runner.Run(ctx, RunOptions{}); err != nil {
			t.Fatalf("initial Run: %v", err)
		}

		recStore.resetOrder = nil
		rep, err := runner.Run(ctx, RunOptions{Reset: true})
		if err != nil {
			t.Fatalf("Run --reset: %v", err)
		}
		wantOrder := []string{"memberships", "users"}
		if !slices.Equal(recStore.resetOrder, wantOrder) {
			t.Fatalf("reset order = %v, want %v (parent repeated in later manifest must still reset after child)", recStore.resetOrder, wantOrder)
		}
		if rep.RowsReset != 3 || rep.RowsChanged != 3 {
			t.Errorf("Run --reset report = %+v, want rowsReset=3 rowsChanged=3", rep)
		}
	})

	t.Run("fresh_repo_store_reset_clears_existing_and_manifest_tenant_scopes", func(t *testing.T) {
		tx := fakes.NewMemoryTx()
		recordID := func(r Record) string { s, _ := r["id"].(string); return s }
		accountsRepo := fakes.NewMemoryRepo(recordID, fakes.WithTx[Record](tx), fakes.WithGlobalScope[Record](), fakes.WithClone(cloneRecord))
		grantsRepo := fakes.NewMemoryRepo(recordID, fakes.WithTx[Record](tx), fakes.WithClone(cloneRecord))
		devicesRepo := fakes.NewMemoryRepo(func(d typedDevice) string { return d.ID }, fakes.WithTx[typedDevice](tx))

		// Pre-populate repositories directly (simulating rows left from a prior
		// run/process before this fresh RepoStore was created).
		const (
			acmeAcct  = "01J0000000000000000000ACME"
			staleAcct = "01J0000000000000000000STAL"
			extraAcct = "01J0000000000000000000EXTR"
		)
		if err := accountsRepo.Put(ctx, Record{"id": acmeAcct, "slug": "acme"}); err != nil {
			t.Fatalf("seed existing acme account: %v", err)
		}
		if err := accountsRepo.Put(ctx, Record{"id": staleAcct, "slug": "stale"}); err != nil {
			t.Fatalf("seed existing stale account: %v", err)
		}
		if err := grantsRepo.Put(ports.WithAccount(ctx, acmeAcct), Record{"id": "01J0000000000000000000GRT1", "account_id": acmeAcct, "role": "old-role"}); err != nil {
			t.Fatalf("seed existing acme grant: %v", err)
		}
		if err := grantsRepo.Put(ports.WithAccount(ctx, staleAcct), Record{"id": "01J0000000000000000000GRT2", "account_id": staleAcct, "role": "stale-role"}); err != nil {
			t.Fatalf("seed existing stale grant: %v", err)
		}
		if err := grantsRepo.Put(ports.WithAccount(ctx, extraAcct), Record{"id": "01J0000000000000000000GRT3", "account_id": extraAcct, "role": "orphan-role"}); err != nil {
			t.Fatalf("seed existing extra grant: %v", err)
		}
		if err := devicesRepo.Put(ports.WithAccount(ctx, staleAcct), typedDevice{ID: "01J0000000000000000000DEVX", AccountID: staleAcct, Name: "stale-host"}); err != nil {
			t.Fatalf("seed existing stale device: %v", err)
		}

		// Create a brand-new RepoStore with empty KnownAccounts and never call Upsert first.
		freshStore, err := NewRepoStore(tx, map[string]EntityRepository{
			"accounts": NewRecordRepoAdapter(accountsRepo, RecordRepoOptions{}),
			"grants":   NewRecordRepoAdapter(grantsRepo, RecordRepoOptions{TenantScoped: true}),
			"devices": NewTypedRepoAdapter(devicesRepo, TypedRepoConfig[typedDevice]{
				TenantScoped: true,
				GetID:        func(d typedDevice) string { return d.ID },
				FromRecord: func(r Record) (typedDevice, error) {
					id, _ := r["id"].(string)
					acct, _ := r["account_id"].(string)
					name, _ := r["name"].(string)
					return typedDevice{ID: id, AccountID: acct, Name: name}, nil
				},
				ToRecord: func(d typedDevice) Record {
					return Record{"id": d.ID, "account_id": d.AccountID, "name": d.Name}
				},
			}),
		})
		if err != nil {
			t.Fatalf("NewRepoStore: %v", err)
		}

		manifestsFS := fstest.MapFS{
			"000-index.yaml": {Data: []byte(`
version: 1
manifests:
  - 010-accounts.yaml
  - 020-tenant-data.yaml
`)},
			"010-accounts.yaml": {Data: []byte(`
version: 1
entity: accounts
natural_key: [slug]
records:
  - id: 01J0000000000000000000ACME
    slug: acme
`)},
			"020-tenant-data.yaml": {Data: []byte(`
version: 1
depends_on: [010-accounts]
sections:
  - entity: grants
    natural_key: [account_id, role]
    tenant_scoped: true
    records:
      - account_id: 01J0000000000000000000ACME
        role: owner
      - account_id: 01J0000000000000000000EXTR
        role: viewer
  - entity: devices
    natural_key: [account_id, name]
    tenant_scoped: true
    records:
      - account_id: 01J0000000000000000000ACME
        name: atlas-host
`)},
		}

		runner, err := NewRunner(freshStore, WithFS(manifestsFS))
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		rep, err := runner.Run(ctx, RunOptions{Reset: true})
		if err != nil {
			t.Fatalf("Run --reset on fresh RepoStore: %v", err)
		}
		// 2 existing accounts + 3 existing grants (acme, stale, extra) + 1 existing stale device = 6 reset.
		if rep.RowsReset != 6 || rep.RowsChanged != 4 {
			t.Fatalf("fresh RepoStore --reset report = %+v, want rowsReset=6 rowsChanged=4", rep)
		}

		// Verify stale tenant rows were completely wiped.
		staleGrants, err := grantsRepo.List(ports.WithAccount(ctx, staleAcct), ports.ListOpts{})
		if err != nil || len(staleGrants.Items) != 0 {
			t.Errorf("stale grants after reset = (%d, %v), want (0, nil)", len(staleGrants.Items), err)
		}
		staleDevices, err := devicesRepo.List(ports.WithAccount(ctx, staleAcct), ports.ListOpts{})
		if err != nil || len(staleDevices.Items) != 0 {
			t.Errorf("stale devices after reset = (%d, %v), want (0, nil)", len(staleDevices.Items), err)
		}
		// Verify acme only has the fresh "owner" grant (not the pre-existing "old-role" grant).
		acmeGrants, err := grantsRepo.List(ports.WithAccount(ctx, acmeAcct), ports.ListOpts{})
		if err != nil || len(acmeGrants.Items) != 1 || acmeGrants.Items[0]["role"] != "owner" {
			t.Errorf("acme grants after reset = (%+v, %v), want single owner grant", acmeGrants.Items, err)
		}
		// Verify extraAcct only has the fresh "viewer" grant (not "orphan-role").
		extraGrants, err := grantsRepo.List(ports.WithAccount(ctx, extraAcct), ports.ListOpts{})
		if err != nil || len(extraGrants.Items) != 1 || extraGrants.Items[0]["role"] != "viewer" {
			t.Errorf("extra grants after reset = (%+v, %v), want single viewer grant", extraGrants.Items, err)
		}
	})

	t.Run("typed_repo_adapter_derives_deterministic_ulid_when_id_omitted", func(t *testing.T) {
		tx := fakes.NewMemoryTx()
		devicesRepo := fakes.NewMemoryRepo(func(d typedDevice) string { return d.ID }, fakes.WithTx[typedDevice](tx))

		store, err := NewRepoStore(tx, map[string]EntityRepository{
			"devices": NewTypedRepoAdapter(devicesRepo, TypedRepoConfig[typedDevice]{
				TenantScoped: true,
				GetID:        func(d typedDevice) string { return d.ID },
				FromRecord: func(r Record) (typedDevice, error) {
					id, _ := r["id"].(string)
					acct, _ := r["account_id"].(string)
					name, _ := r["name"].(string)
					return typedDevice{ID: id, AccountID: acct, Name: name}, nil
				},
				ToRecord: func(d typedDevice) Record {
					return Record{"id": d.ID, "account_id": d.AccountID, "name": d.Name}
				},
			}),
		})
		if err != nil {
			t.Fatalf("NewRepoStore: %v", err)
		}

		const acmeAcct = "01J0000000000000000000ACME"
		manifestsFS := fstest.MapFS{
			"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n  - 010-devices.yaml\n")},
			"010-devices.yaml": {Data: []byte(`
version: 1
entity: devices
natural_key: [account_id, name]
tenant_scoped: true
records:
  - account_id: 01J0000000000000000000ACME
    name: atlas-host
`)},
		}

		runner, err := NewRunner(store, WithFS(manifestsFS))
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		r1, err := runner.Run(ctx, RunOptions{})
		if err != nil || r1.RowsChanged != 1 {
			t.Fatalf("Run #1 = (%+v, %v), want changed=1", r1, err)
		}

		wantID := DeterministicULID("devices", []string{"account_id", "name"}, Record{
			"account_id": acmeAcct,
			"name":       "atlas-host",
		})
		if len(wantID) != 26 {
			t.Fatalf("DeterministicULID len = %d, want 26", len(wantID))
		}
		page, err := devicesRepo.List(ports.WithAccount(ctx, acmeAcct), ports.ListOpts{})
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("devicesRepo.List = (%d, %v), want (1, nil)", len(page.Items), err)
		}
		if page.Items[0].ID != wantID {
			t.Fatalf("inserted typedDevice.ID = %q, want deterministic ULID %q", page.Items[0].ID, wantID)
		}

		// Re-run reports 0 changes and preserves the exact same ULID.
		r2, err := runner.Run(ctx, RunOptions{})
		if err != nil || r2.RowsChanged != 0 {
			t.Fatalf("Run #2 = (%+v, %v), want changed=0", r2, err)
		}

		// Reset deletes the generated-ID row cleanly and re-inserts the same ULID.
		rReset, err := runner.Run(ctx, RunOptions{Reset: true})
		if err != nil || rReset.RowsReset != 1 || rReset.RowsChanged != 1 {
			t.Fatalf("Run --reset = (%+v, %v), want reset=1 changed=1", rReset, err)
		}
		page, err = devicesRepo.List(ports.WithAccount(ctx, acmeAcct), ports.ListOpts{})
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != wantID {
			t.Fatalf("devices after reset = (%+v, %v), want single item with ID %q", page.Items, err, wantID)
		}
	})

	t.Run("postgres_live_idempotency_reset_and_types", func(t *testing.T) {
		dsn, ok := openTempPostgresDB(t)
		if !ok {
			t.Skip("local Postgres not reachable and TEST_DATABASE_URL unset; skipping live Postgres subtest")
		}

		migRunner, err := migrate.OpenCloud(ctx, dsn)
		if err != nil {
			t.Fatalf("migrate.OpenCloud: %v", err)
		}
		if _, err := migRunner.Up(ctx); err != nil {
			_ = migRunner.Close()
			t.Fatalf("migrate Up: %v", err)
		}
		_ = migRunner.Close()

		manifestDir := t.TempDir()
		writeFile := func(name, body string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(manifestDir, name), []byte(body), 0o600); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}

		writeFile("000-index.yaml", `
version: 1
manifests:
  - 010-plans.yaml
  - 020-accounts.yaml
  - 030-users.yaml
  - 040-devices-and-policy.yaml
`)
		writeFile("010-plans.yaml", `
version: 1
entity: plans
natural_key: [id]
records:
  - id: free
    name: Free
    entitlements:
      max_bots: 1
      companions: 0
  - id: pro
    name: Pro
    entitlements:
      max_bots: 10
      companions: 3
`)
		writeFile("020-accounts.yaml", `
version: 1
depends_on: [010-plans]
entity: accounts
natural_key: [slug]
records:
  - id: 01J0000000000000000000ACME
    name: Acme Robotics
    slug: acme
    plan_id: pro
    created_at: "2026-12-10T00:00:00Z"
`)
		writeFile("030-users.yaml", `
version: 1
depends_on: [020-accounts]
sections:
  - entity: users
    natural_key: [email]
    records:
      - id: 01J0000000000000000000OWNR
        email: owner@acme.test
        display_name: Acme Owner
        auth_type: oidc
        idp: fake
        idp_subject: sub-owner-acme
        status: active
        created_at: "2026-12-10T00:00:00Z"
  - entity: memberships
    natural_key: [account_id, user_id]
    tenant_scoped: true
    records:
      - account_id: 01J0000000000000000000ACME
        user_id: 01J0000000000000000000OWNR
        created_at: "2026-12-10T00:00:00Z"
`)
		writeFile("040-devices-and-policy.yaml", `
version: 1
depends_on: [020-accounts]
sections:
  - entity: devices
    natural_key: [id]
    tenant_scoped: true
    records:
      - id: 01J0000000000000000000DEV1
        account_id: 01J0000000000000000000ACME
        name: atlas-host
        kind: host
        public_key: "base64:AQIDBAUG"
        version: "0.1.0"
        created_at: "2026-12-10T00:00:00Z"
  - entity: policy_rules
    natural_key: [id]
    tenant_scoped: true
    records:
      - id: 01J0000000000000000000POL1
        account_id: 01J0000000000000000000ACME
        scope: account
        rule_id: allow-read
        when_cel: "action.kind == 'read'"
        then: allow
        reason: baseline read rule
        granted_on_kind_card: false
        version: 1
  - entity: casbin_rule
    natural_key: [ptype, v0, v1, v2, v3, v4, v5]
    records:
      - ptype: p
        v0: role:owner
        v1: "*"
        v2: bot
        v3: read
        v4: allow
        v5: null
`)

		var stdout, stderr bytes.Buffer
		envLookup := func(k string) (string, bool) {
			if k == "HUGO_ENV" {
				return "local", true
			}
			return "", false
		}

		// CLI Run #1 (--json): all 8 records inserted.
		code := RunCLI(ctx, []string{"--dir", manifestDir, "--dsn", dsn, "--json"}, &stdout, &stderr, CommandDeps{LookupEnv: envLookup})
		if code != 0 {
			t.Fatalf("CLI Run #1 exit=%d stderr=%s", code, stderr.String())
		}
		var rep1 Report
		if err := json.Unmarshal(stdout.Bytes(), &rep1); err != nil {
			t.Fatalf("decode Run #1 JSON: %v\n%s", err, stdout.String())
		}
		if rep1.TotalRecords != 8 || rep1.RowsChanged != 8 {
			t.Fatalf("CLI Run #1 report = %+v, want total=8 changed=8", rep1)
		}

		// Reorder JSONB keys and use an equivalent UTC+2 timestamp -> still 0 rows changed!
		writeFile("010-plans.yaml", `
version: 1
entity: plans
natural_key: [id]
records:
  - id: free
    name: Free
    entitlements:
      companions: 0
      max_bots: 1
  - id: pro
    name: Pro
    entitlements:
      companions: 3
      max_bots: 10
`)
		writeFile("020-accounts.yaml", `
version: 1
depends_on: [010-plans]
entity: accounts
natural_key: [slug]
records:
  - id: 01J0000000000000000000ACME
    name: Acme Robotics
    slug: acme
    plan_id: pro
    created_at: "2026-12-10T02:00:00+02:00"
`)

		stdout.Reset()
		stderr.Reset()
		code = RunCLI(ctx, []string{"--dir", manifestDir, "--dsn", dsn, "--json"}, &stdout, &stderr, CommandDeps{LookupEnv: envLookup})
		if code != 0 {
			t.Fatalf("CLI Run #2 exit=%d stderr=%s", code, stderr.String())
		}
		var rep2 Report
		if err := json.Unmarshal(stdout.Bytes(), &rep2); err != nil {
			t.Fatalf("decode Run #2 JSON: %v\n%s", err, stdout.String())
		}
		if rep2.TotalRecords != 8 || rep2.RowsChanged != 0 {
			t.Fatalf("CLI Run #2 report = %+v, want total=8 changed=0", rep2)
		}

		// Insert runtime child rows in unseeded FK-referencing tables (sessions,
		// api_keys, and 2-hop transitive child device_events) to prove --reset
		// deletes transitive FK descendants first without SQLSTATE 23503 and
		// never touches schema_migrations.
		checkDB, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open(pgx) for runtime child rows: %v", err)
		}
		defer checkDB.Close()

		var migCountBefore int
		if err := checkDB.QueryRowContext(ctx, `SELECT count(*) FROM goose_db_version`).Scan(&migCountBefore); err != nil {
			t.Fatalf("count goose_db_version before reset: %v", err)
		}
		if _, err := checkDB.ExecContext(ctx, `
INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at)
VALUES ('01J0000000000000000000SES1', '01J0000000000000000000OWNR', '01J0000000000000000000ACME', 'hash-session-1', '2026-12-31T00:00:00Z')`); err != nil {
			t.Fatalf("insert runtime session: %v", err)
		}
		if _, err := checkDB.ExecContext(ctx, `
INSERT INTO api_keys (id, account_id, name, key_hash, scopes, created_at)
VALUES ('01J0000000000000000000KEY1', '01J0000000000000000000ACME', 'runtime-key', 'hash-key-1', '["bot:read"]'::jsonb, '2026-12-10T00:00:00Z')`); err != nil {
			t.Fatalf("insert runtime api_key: %v", err)
		}
		if _, err := checkDB.ExecContext(ctx, `
INSERT INTO device_events (device_id, seq, account_id, fence, type, payload, received_at)
VALUES ('01J0000000000000000000DEV1', 1, '01J0000000000000000000ACME', 1, 'heartbeat', '{}'::jsonb, '2026-12-10T00:00:00Z')`); err != nil {
			t.Fatalf("insert runtime device_event: %v", err)
		}

		// CLI Run #3 (--reset): wipes all 8 seeded rows + 3 runtime FK child rows cleanly and reloads.
		stdout.Reset()
		stderr.Reset()
		code = RunCLI(ctx, []string{"--dir", manifestDir, "--dsn", dsn, "--reset", "--json"}, &stdout, &stderr, CommandDeps{LookupEnv: envLookup})
		if code != 0 {
			t.Fatalf("CLI Run --reset exit=%d stderr=%s", code, stderr.String())
		}
		var rep3 Report
		if err := json.Unmarshal(stdout.Bytes(), &rep3); err != nil {
			t.Fatalf("decode Run --reset JSON: %v\n%s", err, stdout.String())
		}
		if !rep3.Reset || rep3.RowsReset != 11 || rep3.RowsChanged != 8 {
			t.Fatalf("CLI Run --reset report = %+v, want reset=true rowsReset=11 rowsChanged=8", rep3)
		}
		for _, tbl := range []string{"sessions", "api_keys", "device_events"} {
			var cnt int
			if err := checkDB.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*) FROM "%s"`, tbl)).Scan(&cnt); err != nil {
				t.Fatalf("count %s after reset: %v", tbl, err)
			}
			if cnt != 0 {
				t.Errorf("runtime child table %s still has %d rows after --reset, want 0", tbl, cnt)
			}
		}
		var migCountAfter int
		if err := checkDB.QueryRowContext(ctx, `SELECT count(*) FROM goose_db_version`).Scan(&migCountAfter); err != nil {
			t.Fatalf("count goose_db_version after reset: %v", err)
		}
		if migCountAfter != migCountBefore {
			t.Errorf("goose_db_version count changed from %d to %d during --reset", migCountBefore, migCountAfter)
		}

		// CLI Run #4 (text output): 0 rows changed.
		stdout.Reset()
		stderr.Reset()
		code = RunCLI(ctx, []string{"--dir", manifestDir, "--dsn", dsn}, &stdout, &stderr, CommandDeps{LookupEnv: envLookup})
		if code != 0 {
			t.Fatalf("CLI Run #4 exit=%d stderr=%s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "0 row(s) changed") {
			t.Errorf("CLI Run #4 text output missing '0 row(s) changed':\n%s", stdout.String())
		}
	})
}

func TestAC2_RefusesProdWithoutSeedDemoBeforeConnectingOrWriting(t *testing.T) {
	ctx := context.Background()

	// Write a local.env containing SEED_DEMO=1 (mirroring config/local.env.example)
	// to prove that a dotenv file can NEVER bypass caller HUGO_ENV=prod.
	localEnvFile := filepath.Join(t.TempDir(), "local.env")
	if err := os.WriteFile(localEnvFile, []byte("HUGO_ENV=local\nSEED_DEMO=1\nPOSTGRES_PASSWORD=localpass\n"), 0o600); err != nil {
		t.Fatalf("write local.env: %v", err)
	}
	prodEnvFile := filepath.Join(t.TempDir(), "prod.env")
	if err := os.WriteFile(prodEnvFile, []byte("HUGO_ENV=prod\nSEED_DEMO=1\n"), 0o600); err != nil {
		t.Fatalf("write prod.env: %v", err)
	}

	refusedCases := []struct {
		name      string
		args      []string
		env       map[string]string
		noLeakStr string
	}{
		{
			name: "hugo_env_prod_unset_seed_demo",
			args: []string{"--env-file", localEnvFile},
			env:  map[string]string{"HUGO_ENV": "prod"},
		},
		{
			name: "hugo_env_prod_seed_demo_0",
			args: []string{"--env-file", localEnvFile},
			env:  map[string]string{"HUGO_ENV": "prod", "SEED_DEMO": "0"},
		},
		{
			name: "hugo_env_prod_seed_demo_true_not_1",
			args: []string{"--env-file", localEnvFile},
			env:  map[string]string{"HUGO_ENV": "prod", "SEED_DEMO": "true"},
		},
		{
			name: "hugo_env_production",
			args: []string{"--env-file", localEnvFile},
			env:  map[string]string{"HUGO_ENV": "production"},
		},
		{
			name: "hugo_env_staging",
			args: []string{"--env-file", localEnvFile},
			env:  map[string]string{"HUGO_ENV": "staging"},
		},
		{
			name: "env_flag_prod",
			args: []string{"--env", "prod", "--env-file", localEnvFile},
			env:  map[string]string{},
		},
		{
			name: "env_flag_prod_overrides_local_hugo_env",
			args: []string{"--env", "prod", "--env-file", localEnvFile},
			env:  map[string]string{"HUGO_ENV": "local"},
		},
		{
			name: "hugo_env_prod_not_masked_by_env_flag_local",
			args: []string{"--env", "local", "--env-file", localEnvFile},
			env:  map[string]string{"HUGO_ENV": "prod"},
		},
		{
			name: "env_file_sets_hugo_env_prod",
			args: []string{"--env-file", prodEnvFile},
			env:  map[string]string{},
		},
		{
			name: "hugo_env_prod_with_reset_refused",
			args: []string{"--reset", "--env-file", localEnvFile},
			env:  map[string]string{"HUGO_ENV": "prod"},
		},
		{
			name:      "hugo_env_secret_value_not_echoed",
			args:      []string{"--env-file", localEnvFile},
			env:       map[string]string{"HUGO_ENV": "postgres://u:envSecretVal@h/d"},
			noLeakStr: "envSecretVal",
		},
	}

	for _, tc := range refusedCases {
		t.Run(tc.name, func(t *testing.T) {
			storeCalled := false
			var stdout, stderr bytes.Buffer
			deps := CommandDeps{
				LookupEnv: func(k string) (string, bool) {
					v, ok := tc.env[k]
					return v, ok
				},
				StoreFactory: func(context.Context, string) (Store, func() error, error) {
					storeCalled = true
					return nil, nil, errors.New("StoreFactory must never be called when refused")
				},
			}
			code := RunCLI(ctx, tc.args, &stdout, &stderr, deps)
			if code != 1 {
				t.Errorf("exit code = %d, want 1 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
			}
			if storeCalled {
				t.Fatal("StoreFactory was called despite environment safety refusal")
			}
			if !strings.Contains(stderr.String(), "SEED_DEMO=1") {
				t.Errorf("stderr = %q, want mention of SEED_DEMO=1", stderr.String())
			}
			if tc.noLeakStr != "" && strings.Contains(stderr.String(), tc.noLeakStr) {
				t.Errorf("stderr leaked secret %q: %s", tc.noLeakStr, stderr.String())
			}
		})
	}

	t.Run("prod_with_process_seed_demo_1_and_local_dev_ci_allowed", func(t *testing.T) {
		emptyFS := fstest.MapFS{"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n")}}
		for _, env := range []map[string]string{
			{"HUGO_ENV": "prod", "SEED_DEMO": "1", "DATABASE_URL": "postgres://hugo:hugo@127.0.0.1:5432/hugo"},
			{"HUGO_ENV": "production", "SEED_DEMO": "1", "DATABASE_URL": "postgres://hugo:hugo@127.0.0.1:5432/hugo"},
			{"HUGO_ENV": "local", "DATABASE_URL": "postgres://hugo:hugo@127.0.0.1:5432/hugo"},
			{"HUGO_ENV": "dev", "DATABASE_URL": "postgres://hugo:hugo@127.0.0.1:5432/hugo"},
			{"HUGO_ENV": "ci", "DATABASE_URL": "postgres://hugo:hugo@127.0.0.1:5432/hugo"},
			{"DATABASE_URL": "postgres://hugo:hugo@127.0.0.1:5432/hugo"},
		} {
			var stdout, stderr bytes.Buffer
			storeCalled := false
			tx := fakes.NewMemoryTx()
			st, err := NewRepoStore(tx, nil)
			if err != nil {
				t.Fatalf("NewRepoStore: %v", err)
			}
			deps := CommandDeps{
				LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
				FSFactory: func(string) fs.FS { return emptyFS },
				StoreFactory: func(context.Context, string) (Store, func() error, error) {
					storeCalled = true
					return st, nil, nil
				},
			}
			code := RunCLI(ctx, nil, &stdout, &stderr, deps)
			if code != 0 || !storeCalled {
				t.Errorf("env=%v -> code=%d storeCalled=%v stderr=%q, want code=0 storeCalled=true", env, code, storeCalled, stderr.String())
			}
		}
	})
}

func TestAC3_CleanCheckoutContractsSecurityAndMakeTarget(t *testing.T) {
	ctx := context.Background()
	root := repoRoot(t)

	t.Run("repo_manifest_index_and_dir_valid", func(t *testing.T) {
		manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
		if err := ValidateDir(manifestsFS); err != nil {
			t.Fatalf("ValidateDir(seed/manifests): %v", err)
		}
		idx, err := LoadIndex(manifestsFS)
		if err != nil {
			t.Fatalf("LoadIndex: %v", err)
		}
		if idx.Version != SupportedSchemaVersion {
			t.Errorf("000-index.yaml version = %d, want %d", idx.Version, SupportedSchemaVersion)
		}
	})

	t.Run("manifest_validation_rejects_invalid_inputs", func(t *testing.T) {
		badCases := []struct {
			name string
			fsys fstest.MapFS
		}{
			{
				name: "bad_index_version",
				fsys: fstest.MapFS{"000-index.yaml": {Data: []byte("version: 99\nmanifests: []\n")}},
			},
			{
				name: "duplicate_index_entry",
				fsys: fstest.MapFS{
					"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n  - 010-a.yaml\n  - 010-a.yaml\n")},
					"010-a.yaml":     {Data: []byte("version: 1\nentity: plans\nnatural_key: [id]\nrecords: [{id: free}]\n")},
				},
			},
			{
				name: "path_traversal",
				fsys: fstest.MapFS{"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n  - ../escape.yaml\n")}},
			},
			{
				name: "self_reference",
				fsys: fstest.MapFS{"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n  - 000-index.yaml\n")}},
			},
			{
				name: "out_of_order_depends_on",
				fsys: fstest.MapFS{
					"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n  - 020-b.yaml\n  - 010-a.yaml\n")},
					"020-b.yaml":     {Data: []byte("version: 1\ndepends_on: [010-a]\nentity: accounts\nnatural_key: [id]\nrecords: [{id: a}]\n")},
					"010-a.yaml":     {Data: []byte("version: 1\nentity: plans\nnatural_key: [id]\nrecords: [{id: free}]\n")},
				},
			},
			{
				name: "invalid_sql_entity_name",
				fsys: fstest.MapFS{
					"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n  - 010-bad.yaml\n")},
					"010-bad.yaml":   {Data: []byte("version: 1\nentity: \"plans; DROP TABLE users\"\nnatural_key: [id]\nrecords: [{id: free}]\n")},
				},
			},
			{
				name: "missing_natural_key_in_record",
				fsys: fstest.MapFS{
					"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n  - 010-bad.yaml\n")},
					"010-bad.yaml":   {Data: []byte("version: 1\nentity: plans\nnatural_key: [id]\nrecords: [{name: Free}]\n")},
				},
			},
			{
				name: "unlisted_orphan_manifest",
				fsys: fstest.MapFS{
					"000-index.yaml":  {Data: []byte("version: 1\nmanifests:\n")},
					"099-orphan.yaml": {Data: []byte("version: 1\nentity: plans\nnatural_key: [id]\nrecords: [{id: x}]\n")},
				},
			},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				err := ValidateDir(tc.fsys)
				if !errors.Is(err, ErrInvalidManifest) {
					t.Errorf("ValidateDir(%s) = %v, want ErrInvalidManifest", tc.name, err)
				}
			})
		}
	})

	t.Run("open_postgres_dsn_redaction_and_static_error_classifier", func(t *testing.T) {
		const secret = "seedSuperSecret99"
		for _, dsn := range []string{
			"postgres://hugo:" + secret + "#frag@127.0.0.1:1/hugo",
			"host=127.0.0.1 password='" + secret,
			secret,
			"db.example:5432:hugo:alice:" + secret,
			"postgres://hugo:" + secret + "@127.0.0.1:1/hugo?sslmode=disable",
		} {
			shortCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, err := OpenPostgresStore(shortCtx, dsn)
			cancel()
			if err == nil {
				t.Fatalf("OpenPostgresStore(%q) unexpectedly succeeded", dsn)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("OpenPostgresStore leaked secret %q: %s", secret, err.Error())
			}
		}

		classifierCases := []struct {
			name     string
			err      error
			want     string
			sentinel error
		}{
			{"deadline", fmt.Errorf("dial %s: %w", secret, context.DeadlineExceeded), "connection timed out", context.DeadlineExceeded},
			{"canceled", fmt.Errorf("dial %s: %w", secret, context.Canceled), "connection canceled", context.Canceled},
			{"pg_error", &pgconn.PgError{Code: "23505", Message: secret, Detail: secret}, "postgres server error (SQLSTATE 23505)", nil},
			{"pg_error_invalid_code", &pgconn.PgError{Code: secret}, "postgres server error (SQLSTATE unknown)", nil},
			{"dns", &net.OpError{Op: "dial", Err: &net.DNSError{Name: secret, Server: secret}}, "dns lookup failed", nil},
			{"refused", &net.OpError{Op: "dial", Err: &os.SyscallError{Syscall: secret, Err: syscall.ECONNREFUSED}}, "connection refused", nil},
			{"timeout", &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, "network i/o timeout", nil},
			{"net_other", &net.OpError{Op: "read", Err: errors.New(secret)}, "network error", nil},
			{"not_exist", fmt.Errorf("%s: %w", secret, fs.ErrNotExist), "path does not exist", nil},
			{"permission", fmt.Errorf("%s: %w", secret, fs.ErrPermission), "permission denied", nil},
			{"other", errors.New("driver failure: " + secret), "invalid configuration or driver error", nil},
		}
		for _, tc := range classifierCases {
			got := classifyConnError(tc.err)
			if got.Error() != tc.want {
				t.Errorf("%s: classifyConnError = %q, want %q", tc.name, got, tc.want)
			}
			if strings.Contains(got.Error(), secret) {
				t.Errorf("%s: classifyConnError leaked %q: %s", tc.name, secret, got)
			}
			if tc.sentinel != nil && !errors.Is(got, tc.sentinel) {
				t.Errorf("%s: errors.Is(%v, %v) = false", tc.name, got, tc.sentinel)
			}
		}
	})

	t.Run("cli_flag_and_positional_errors_never_echo_secrets", func(t *testing.T) {
		const secret = "cliSecretToken42"
		for _, args := range [][]string{
			{"postgres://u:" + secret + "@host/db"},
			{"--" + secret + "=val"},
			{"--reset=" + secret},
		} {
			var stdout, stderr bytes.Buffer
			code := RunCLI(ctx, args, &stdout, &stderr, CommandDeps{})
			if code != 2 {
				t.Errorf("RunCLI(%q) exit = %d, want 2 (stderr=%q)", args, code, stderr.String())
			}
			if strings.Contains(stdout.String()+stderr.String(), secret) {
				t.Errorf("RunCLI(%q) echoed secret:\n%s%s", args, stdout.String(), stderr.String())
			}
		}
	})

	t.Run("structured_logging_emits_con_seed_fw_without_secrets", func(t *testing.T) {
		var buf bytes.Buffer
		logger := telemetry.NewLogger("hugo-cloud",
			telemetry.WithLogOutput(&buf),
			telemetry.WithDisableOTelLogBridge(),
		)
		tx := fakes.NewMemoryTx()
		st, err := NewRepoStore(tx, nil)
		if err != nil {
			t.Fatalf("NewRepoStore: %v", err)
		}
		runner, err := NewRunner(st,
			WithFS(fstest.MapFS{"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n")}}),
			WithLogger(logger),
		)
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		if _, err := runner.Run(ctx, RunOptions{}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		var line map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &line); err != nil {
			t.Fatalf("parse structured log: %v\n%s", err, buf.String())
		}
		for _, key := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
			if _, ok := line[key]; !ok {
				t.Errorf("structured log missing required field %q: %s", key, buf.String())
			}
		}
		if line["msg"] != "con.con_seed_fw" {
			t.Errorf("log msg = %v, want con.con_seed_fw", line["msg"])
		}
	})

	t.Run("make_seed_help_and_prod_refusal_through_make", func(t *testing.T) {
		helpCmd := exec.Command("make", "--no-print-directory", "help")
		helpCmd.Dir = root
		helpOut, err := helpCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make help: %v\n%s", err, helpOut)
		}
		if !strings.Contains(string(helpOut), "  seed ") {
			t.Errorf("make help missing seed target:\n%s", helpOut)
		}

		// Both `make seed` and `make seed -- --reset` must refuse in prod with exit != 0
		// without hitting GNU Make target errors for `--reset`.
		for _, args := range [][]string{
			{"--no-print-directory", "seed"},
			{"--no-print-directory", "seed", "--", "--reset"},
		} {
			cmd := exec.Command("make", args...)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "HUGO_ENV=prod", "SEED_DEMO=")
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("HUGO_ENV=prod make %v unexpectedly succeeded:\n%s", args, out)
			}
			text := string(out)
			if strings.Contains(text, "No rule to make target") {
				t.Errorf("make %v failed to accept --reset passthrough:\n%s", args, text)
			}
			if !strings.Contains(text, "SEED_DEMO=1") {
				t.Errorf("HUGO_ENV=prod make %v output missing SEED_DEMO=1 refusal:\n%s", args, text)
			}
		}
	})
}

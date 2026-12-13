package kv_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	storekv "github.com/hugo-ai/hugo/internal/store/kv"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func openTestStore(t *testing.T, clk ports.Clock, opts ...storekv.Option) *storekv.Store {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "kv.db")
	allOpts := append([]storekv.Option{storekv.WithClock(clk)}, opts...)
	st, err := storekv.Open(storekv.DialectSQLite, dsn, allOpts...)
	if err != nil {
		t.Fatalf("open sqlite kv store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.EnsureSQLiteSchema(context.Background()); err != nil {
		t.Fatalf("migrate sqlite bot schema: %v", err)
	}
	return st
}

func TestStore_CRUD_CAS_TTL_Pinned_Sync_And_TenantIsolation(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	st := openTestStore(t, clk)
	repo := st.Entries()

	acmeCtx := ports.WithAccount(context.Background(), "01J0000000000000000000ACME")
	globCtx := ports.WithAccount(context.Background(), "01J0000000000000000000GLOB")
	botID := "01J0SEED0000000000000B0T01"

	// Create-only with expected_version = 0.
	v0 := int64(0)
	res1, err := repo.Put(acmeCtx, storekv.PutInput{
		EntryKey:        storekv.EntryKey{Namespace: storekv.NamespaceBot, BotID: botID, Key: "prefs.tone"},
		Value:           []byte(`"concise"`),
		ValueType:       storekv.ValueTypeString,
		ExpectedVersion: &v0,
		Pinned:          true,
		Provenance:      storekv.ProvenancePerson,
		UpdatedByKind:   storekv.ActorUser,
		UpdatedByID:     "01J00000000000000000ACME01",
	})
	if err != nil {
		t.Fatalf("put v0: %v", err)
	}
	if !res1.Created || res1.Entry.Version != 1 {
		t.Fatalf("unexpected v1 result: %+v", res1)
	}

	// Second create-only must conflict with current_version=1.
	_, err = repo.Put(acmeCtx, storekv.PutInput{
		EntryKey:        storekv.EntryKey{Namespace: storekv.NamespaceBot, BotID: botID, Key: "prefs.tone"},
		Value:           []byte(`"formal"`),
		ValueType:       storekv.ValueTypeString,
		ExpectedVersion: &v0,
		UpdatedByKind:   storekv.ActorUser,
		UpdatedByID:     "01J00000000000000000ACME01",
	})
	var conflictErr *storekv.ConflictError
	if !errors.As(err, &conflictErr) || conflictErr.CurrentVersion != 1 {
		t.Fatalf("want ConflictError(current=1), got %v", err)
	}

	// Update to version 2 with expected_version=1, then stale CAS with expected_version=1 fails.
	v1 := int64(1)
	res2, err := repo.Put(acmeCtx, storekv.PutInput{
		EntryKey:        storekv.EntryKey{Namespace: storekv.NamespaceBot, BotID: botID, Key: "prefs.tone"},
		Value:           []byte(`"executive"`),
		ValueType:       storekv.ValueTypeString,
		ExpectedVersion: &v1,
		Pinned:          true,
		Provenance:      storekv.ProvenancePerson,
		UpdatedByKind:   storekv.ActorUser,
		UpdatedByID:     "01J00000000000000000ACME01",
	})
	if err != nil || res2.Entry.Version != 2 {
		t.Fatalf("put v2: res=%+v err=%v", res2, err)
	}
	_, err = repo.Put(acmeCtx, storekv.PutInput{
		EntryKey:        storekv.EntryKey{Namespace: storekv.NamespaceBot, BotID: botID, Key: "prefs.tone"},
		Value:           []byte(`"stale"`),
		ValueType:       storekv.ValueTypeString,
		ExpectedVersion: &v1,
		UpdatedByKind:   storekv.ActorUser,
		UpdatedByID:     "01J00000000000000000ACME01",
	})
	if !errors.As(err, &conflictErr) || conflictErr.CurrentVersion != 2 {
		t.Fatalf("want stale CAS ConflictError(current=2), got %v", err)
	}

	// Cross-tenant isolation: globex cannot see acme's key.
	if _, err := repo.Get(globCtx, storekv.EntryKey{Namespace: storekv.NamespaceBot, BotID: botID, Key: "prefs.tone"}, false, nil); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Get want ErrNotFound, got %v", err)
	}

	// TTL expiration & sweep.
	ttl := 60
	if _, err := repo.Put(acmeCtx, storekv.PutInput{
		EntryKey:      storekv.EntryKey{Namespace: storekv.NamespaceBot, BotID: botID, Key: "cache.temp"},
		Value:         []byte(`"ephemeral"`),
		ValueType:     storekv.ValueTypeString,
		TTLSeconds:    &ttl,
		UpdatedByKind: storekv.ActorBot,
		UpdatedByID:   botID,
	}); err != nil {
		t.Fatalf("put ttl entry: %v", err)
	}
	clk.Advance(61 * time.Second)
	if _, err := repo.Get(acmeCtx, storekv.EntryKey{Namespace: storekv.NamespaceBot, BotID: botID, Key: "cache.temp"}, false, nil); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expired Get want ErrNotFound, got %v", err)
	}
	swept, err := repo.SweepExpired(acmeCtx, nil, 10)
	if err != nil || len(swept) != 1 || swept[0].Key != "cache.temp" {
		t.Fatalf("SweepExpired got %+v err=%v", swept, err)
	}

	// Pinned snapshot excludes tainted entries and respects namespace order.
	if _, err := repo.Put(acmeCtx, storekv.PutInput{
		EntryKey:      storekv.EntryKey{Namespace: storekv.NamespaceAccount, Key: "org.fiscal_year_start"},
		Value:         []byte(`"02-01"`),
		ValueType:     storekv.ValueTypeString,
		Pinned:        true,
		Provenance:    storekv.ProvenancePerson,
		UpdatedByKind: storekv.ActorUser,
		UpdatedByID:   "01J00000000000000000ACME01",
	}); err != nil {
		t.Fatalf("put account pinned: %v", err)
	}
	if _, err := repo.Put(acmeCtx, storekv.PutInput{
		EntryKey:      storekv.EntryKey{Namespace: storekv.NamespaceBot, BotID: botID, Key: "tainted.pinned"},
		Value:         []byte(`"ignore-me"`),
		ValueType:     storekv.ValueTypeString,
		Pinned:        true,
		Tainted:       true,
		Provenance:    storekv.ProvenanceBot,
		UpdatedByKind: storekv.ActorBot,
		UpdatedByID:   botID,
	}); err != nil {
		t.Fatalf("put tainted pinned: %v", err)
	}
	pinned, err := repo.ListPinnedForSnapshot(acmeCtx, botID, "", nil)
	if err != nil {
		t.Fatalf("ListPinnedForSnapshot: %v", err)
	}
	if len(pinned) != 2 || pinned[0].Key != "org.fiscal_year_start" || pinned[1].Key != "prefs.tone" {
		t.Fatalf("unexpected pinned snapshot: %+v", pinned)
	}

	// Sync LWW & conflict reporting.
	syncRes, err := repo.ApplySyncEntry(acmeCtx, storekv.Entry{
		Namespace:     storekv.NamespaceBot,
		BotID:         botID,
		Key:           "prefs.tone",
		Value:         storekv.JSON(`"stale-remote"`),
		ValueType:     storekv.ValueTypeString,
		Version:       1,
		Provenance:    storekv.ProvenanceBot,
		UpdatedByKind: storekv.ActorBot,
		UpdatedByID:   botID,
		CreatedAt:     clk.Now(),
		UpdatedAt:     clk.Now(),
	}, false)
	if err != nil || !syncRes.Conflict || syncRes.Winner.Version != 2 {
		t.Fatalf("stale sync want conflict keeping v2, got %+v err=%v", syncRes, err)
	}
}

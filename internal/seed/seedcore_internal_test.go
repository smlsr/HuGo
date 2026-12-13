package seed

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgconn"

	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/store/migrate"
)

func TestSEEDCORE_Internal_ClassifyAfterSeedErrorSanitizesDriverErrors(t *testing.T) {
	t.Run("pg_error_sanitized_to_sqlstate", func(t *testing.T) {
		raw := &pgconn.PgError{
			Code:    "42P01",
			Message: `relation "casbin_rule" does not exist in dsn=postgres://hugo:TopSecretPass@db:5432/hugo`,
			Detail:  "TopSecretPass leaked detail",
		}
		got := classifyAfterSeedError("backfill casbin g rows", raw)
		if got == nil {
			t.Fatal("expected non-nil error")
		}
		msg := got.Error()
		if !strings.Contains(msg, "SQLSTATE 42P01") {
			t.Errorf("classified error = %q, want SQLSTATE 42P01", msg)
		}
		for _, forbidden := range []string{"TopSecretPass", "postgres://", "casbin_rule"} {
			if strings.Contains(msg, forbidden) {
				t.Errorf("classified error leaked %q: %q", forbidden, msg)
			}
		}
	})

	t.Run("network_and_unknown_driver_errors_sanitized", func(t *testing.T) {
		netErr := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
		gotNet := classifyAfterSeedError("load casbin policy rows", netErr)
		if !strings.Contains(gotNet.Error(), "connection refused") {
			t.Errorf("net error = %q, want connection refused", gotNet.Error())
		}

		unknownErr := errors.New("driver exploded with password=UltraSecretValue123")
		gotUnknown := classifyAfterSeedError("backfill casbin g rows", unknownErr)
		if strings.Contains(gotUnknown.Error(), "UltraSecretValue123") {
			t.Errorf("unknown error leaked secret: %q", gotUnknown.Error())
		}
		if !strings.Contains(gotUnknown.Error(), "invalid configuration or driver error") {
			t.Errorf("unknown error = %q, want static classified description", gotUnknown.Error())
		}
	})

	t.Run("validation_sentinels_preserved_without_raw_message", func(t *testing.T) {
		grantErr := fmt.Errorf("%w: raw-detail-should-not-leak", authzgrants.ErrInvalidGrant)
		gotGrant := classifyAfterSeedError("backfill casbin g rows", grantErr)
		if !errors.Is(gotGrant, authzgrants.ErrInvalidGrant) {
			t.Errorf("expected ErrInvalidGrant sentinel, got %v", gotGrant)
		}
		if strings.Contains(gotGrant.Error(), "raw-detail-should-not-leak") {
			t.Errorf("grant error leaked raw detail: %q", gotGrant.Error())
		}

		polErr := fmt.Errorf("%w: raw-policy-detail", authzload.ErrInvalidPolicyRow)
		gotPol := classifyAfterSeedError("load casbin policy rows", polErr)
		if !errors.Is(gotPol, authzload.ErrInvalidPolicyRow) {
			t.Errorf("expected ErrInvalidPolicyRow sentinel, got %v", gotPol)
		}
		if strings.Contains(gotPol.Error(), "raw-policy-detail") {
			t.Errorf("policy error leaked raw detail: %q", gotPol.Error())
		}
	})
}

func TestSEEDCORE_Internal_PgTxStateTracksCascadedResetTables(t *testing.T) {
	st := &pgTxState{}
	if st.wasReset("grants") {
		t.Fatal("fresh pgTxState unexpectedly reports grants reset")
	}

	var wg sync.WaitGroup
	for _, tbl := range []string{"memberships", "grants", "accounts"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			st.markReset(name)
		}(tbl)
	}
	wg.Wait()

	if !st.wasReset("grants") || !st.wasReset("accounts") || st.wasReset("plans") {
		t.Errorf("unexpected resetTables state: grants=%v accounts=%v plans=%v",
			st.wasReset("grants"), st.wasReset("accounts"), st.wasReset("plans"))
	}

	// nil state fails closed cleanly.
	var nilState *pgTxState
	nilState.markReset("grants")
	if nilState.wasReset("grants") {
		t.Fatal("nil pgTxState reported reset=true")
	}
}

func TestSEEDCORE_Internal_PostgresResetCascadeClearsOrphanCasbinGRows(t *testing.T) {
	dsn, ok := openTempPostgresDB(t)
	if !ok {
		t.Skip("local Postgres not reachable and TEST_DATABASE_URL unset; skipping live Postgres cascade test")
	}

	ctx := context.Background()
	migRunner, err := migrate.OpenCloud(ctx, dsn)
	if err != nil {
		t.Fatalf("migrate.OpenCloud: %v", err)
	}
	if _, err := migRunner.Up(ctx); err != nil {
		_ = migRunner.Close()
		t.Fatalf("migrate Up: %v", err)
	}
	_ = migRunner.Close()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	pgStore, err := NewPostgresStore(db)
	if err != nil {
		t.Fatalf("NewPostgresStore: %v", err)
	}

	// 1. Seed accounts + users + grants so casbin_rule has p and g rows.
	fullFS := fstest.MapFS{
		"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n  - 010-plans.yaml\n  - 020-accounts.yaml\n  - 030-users.yaml\n  - 040-grants.yaml\n")},
		"010-plans.yaml": {Data: []byte("version: 1\nentity: plans\nnatural_key: [id]\nrecords:\n  - id: pro\n    name: Pro\n    entitlements: {max_bots: 10}\n")},
		"020-accounts.yaml": {Data: []byte(`version: 1
depends_on: [010-plans]
entity: accounts
natural_key: [slug]
records:
  - id: 01J0000000000000000000ACME
    name: Acme Robotics
    slug: acme
    plan_id: pro
    created_at: "2026-01-01T00:00:00Z"
`)},
		"030-users.yaml": {Data: []byte(`version: 1
depends_on: [020-accounts]
entity: users
natural_key: [email]
records:
  - id: 01J00000000000000000ACME01
    email: owner@acme.test
    display_name: Acme Owner
    auth_type: sso
    idp: fake
    idp_subject: fake-sub-owner-acme
    status: active
    created_at: "2026-01-01T00:00:00Z"
`)},
		"040-grants.yaml": {Data: []byte(`version: 1
depends_on: [020-accounts, 030-users]
entity: grants
natural_key: [account_id, user_id, role, scope_type, scope_id, granted_by]
tenant_scoped: true
records:
  - account_id: 01J0000000000000000000ACME
    user_id: 01J00000000000000000ACME01
    role: owner
    scope_type: acct
    scope_id: 01J0000000000000000000ACME
    granted_by: sso:fake
    created_at: "2026-01-01T00:00:00Z"
`)},
	}
	fullRunner, err := NewRunner(pgStore, WithFS(fullFS))
	if err != nil {
		t.Fatalf("NewRunner(full): %v", err)
	}
	if _, err := fullRunner.Run(ctx, RunOptions{Reset: true}); err != nil {
		t.Fatalf("fullRunner.Run: %v", err)
	}

	var gBefore, pBefore int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM casbin_rule WHERE ptype = 'g'`).Scan(&gBefore); err != nil {
		t.Fatalf("count g before: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM casbin_rule WHERE ptype = 'p'`).Scan(&pBefore); err != nil {
		t.Fatalf("count p before: %v", err)
	}
	if gBefore == 0 || pBefore == 0 {
		t.Fatalf("expected non-zero p (%d) and g (%d) rows after full seed", pBefore, gBefore)
	}

	// 2. Run --reset with ONLY accounts (no 040-grants manifest): Reset cascades
	// DELETE FROM grants via FK, and AfterSeed must clear orphaned g rows while
	// leaving all p rows untouched.
	acctOnlyFS := fstest.MapFS{
		"000-index.yaml":    {Data: []byte("version: 1\nmanifests:\n  - 010-plans.yaml\n  - 020-accounts.yaml\n")},
		"010-plans.yaml":    fullFS["010-plans.yaml"],
		"020-accounts.yaml": fullFS["020-accounts.yaml"],
	}
	acctRunner, err := NewRunner(pgStore, WithFS(acctOnlyFS))
	if err != nil {
		t.Fatalf("NewRunner(acctOnly): %v", err)
	}
	if _, err := acctRunner.Run(ctx, RunOptions{Reset: true}); err != nil {
		t.Fatalf("acctRunner.Run(--reset): %v", err)
	}

	var gAfter, pAfter int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM casbin_rule WHERE ptype = 'g'`).Scan(&gAfter); err != nil {
		t.Fatalf("count g after: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM casbin_rule WHERE ptype = 'p'`).Scan(&pAfter); err != nil {
		t.Fatalf("count p after: %v", err)
	}
	if gAfter != 0 {
		t.Errorf("casbin_rule g count after accounts-only --reset = %d, want 0", gAfter)
	}
	if pAfter != pBefore {
		t.Errorf("casbin_rule p count changed across --reset: got %d, want %d", pAfter, pBefore)
	}
}

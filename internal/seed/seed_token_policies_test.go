package seed_test

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	_ "modernc.org/sqlite"

	authtp "github.com/hugo-ai/hugo/internal/auth/tokenpolicy"
	"github.com/hugo-ai/hugo/internal/seed"
	storetp "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func tokenPolicyRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

type tokenPolicyMemoryStore struct {
	mu     sync.Mutex
	tables map[string]map[string]seed.Record
}

func newTokenPolicyMemoryStore() *tokenPolicyMemoryStore {
	return &tokenPolicyMemoryStore{
		tables: make(map[string]map[string]seed.Record),
	}
}

func (s *tokenPolicyMemoryStore) InTx(ctx context.Context, fn func(context.Context) error) error {
	s.mu.Lock()
	snap := make(map[string]map[string]seed.Record, len(s.tables))
	for ent, rows := range s.tables {
		copyRows := make(map[string]seed.Record, len(rows))
		for k, v := range rows {
			copyRows[k] = maps.Clone(v)
		}
		snap[ent] = copyRows
	}
	s.mu.Unlock()

	if err := fn(ctx); err != nil {
		s.mu.Lock()
		s.tables = snap
		s.mu.Unlock()
		return err
	}
	return nil
}

func (s *tokenPolicyMemoryStore) Upsert(_ context.Context, section seed.Section, record seed.Record) (bool, error) {
	keyParts := make([]string, 0, len(section.NaturalKey))
	for _, nk := range section.NaturalKey {
		val, ok := record[nk]
		if !ok || strings.TrimSpace(fmt.Sprint(val)) == "" {
			return false, fmt.Errorf("entity %q missing natural key %q", section.Entity, nk)
		}
		keyParts = append(keyParts, fmt.Sprint(val))
	}
	key := strings.Join(keyParts, "|")

	s.mu.Lock()
	defer s.mu.Unlock()
	tbl := s.tables[section.Entity]
	if tbl == nil {
		tbl = make(map[string]seed.Record)
		s.tables[section.Entity] = tbl
	}
	if existing, ok := tbl[key]; ok && reflect.DeepEqual(existing, record) {
		return false, nil
	}
	tbl[key] = maps.Clone(record)
	return true, nil
}

func (s *tokenPolicyMemoryStore) Reset(_ context.Context, entity string, _ bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.tables[entity])
	s.tables[entity] = make(map[string]seed.Record)
	return n, nil
}

var _ ports.Tx = (*tokenPolicyMemoryStore)(nil)

// sqliteFKSeedStore executes real parameterized SQL upserts against SQLite with
// PRAGMA foreign_keys = ON so foreign-key integrity, NULL resets, and natural-key
// idempotency (RowsChanged == 0 on 2nd run) are verified against a real SQL engine.
type sqliteFKSeedStore struct {
	db *sql.DB
}

type tokenPolicySqliteTxKey struct{}

func newSQLiteFKSeedStore(t *testing.T) *sqliteFKSeedStore {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	ddl := []string{
		`PRAGMA foreign_keys = ON;`,
		`CREATE TABLE accounts (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			slug TEXT NOT NULL UNIQUE,
			plan_id TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE users (
			id TEXT PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			display_name TEXT,
			auth_type TEXT NOT NULL,
			idp TEXT,
			idp_subject TEXT,
			status TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE memberships (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL REFERENCES accounts(id),
			user_id TEXT NOT NULL REFERENCES users(id),
			created_at TEXT NOT NULL,
			UNIQUE (account_id, user_id)
		);`,
		`CREATE TABLE devices (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL REFERENCES accounts(id),
			name TEXT NOT NULL
		);`,
		`CREATE TABLE platform_token_policies (
			token_class TEXT PRIMARY KEY,
			min_access_ttl_sec INTEGER NOT NULL,
			max_access_ttl_sec INTEGER NOT NULL,
			default_access_ttl_sec INTEGER NOT NULL,
			min_max_lifetime_sec INTEGER NOT NULL,
			max_max_lifetime_sec INTEGER NOT NULL,
			default_max_lifetime_sec INTEGER NOT NULL,
			min_idle_expiry_sec INTEGER NOT NULL,
			max_idle_expiry_sec INTEGER NOT NULL,
			default_idle_expiry_sec INTEGER NOT NULL,
			reauth_grace_sec INTEGER NOT NULL,
			updated_by TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE token_policies (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL REFERENCES accounts(id),
			token_class TEXT NOT NULL,
			access_ttl_sec INTEGER NOT NULL,
			max_lifetime_sec INTEGER NOT NULL,
			idle_expiry_sec INTEGER NOT NULL,
			reauth_grace_sec INTEGER NOT NULL,
			version INTEGER NOT NULL,
			updated_by TEXT,
			updated_at TEXT NOT NULL,
			UNIQUE (account_id, token_class)
		);`,
		`CREATE TABLE reauth_requests (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL REFERENCES accounts(id),
			user_id TEXT NOT NULL REFERENCES users(id),
			token_class TEXT NOT NULL,
			device_id TEXT REFERENCES devices(id),
			bot_id TEXT,
			run_id TEXT,
			challenge_hash TEXT NOT NULL,
			idempotency_hash TEXT,
			reason TEXT NOT NULL,
			status TEXT NOT NULL,
			approved_by TEXT,
			approved_at TEXT,
			expires_at TEXT NOT NULL,
			consumed_at TEXT,
			created_at TEXT NOT NULL
		);`,
	}
	for _, stmt := range ddl {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("exec sqlite DDL (%s): %v", stmt, err)
		}
	}
	return &sqliteFKSeedStore{db: db}
}

func (s *sqliteFKSeedStore) InTx(ctx context.Context, fn func(context.Context) error) (retErr error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if retErr != nil {
			_ = tx.Rollback()
		}
	}()
	if err := fn(context.WithValue(ctx, tokenPolicySqliteTxKey{}, tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sqliteFKSeedStore) Upsert(ctx context.Context, section seed.Section, record seed.Record) (bool, error) {
	tx, _ := ctx.Value(tokenPolicySqliteTxKey{}).(*sql.Tx)
	rec := maps.Clone(record)
	if section.Entity == "memberships" {
		if _, hasID := rec["id"]; !hasID {
			rec["id"] = seed.DeterministicULID(section.Entity, section.NaturalKey, rec)
		}
	}

	cols := make([]string, 0, len(rec))
	for k := range rec {
		cols = append(cols, k)
	}
	slices.Sort(cols)

	placeholders := make([]string, len(cols))
	args := make([]any, len(cols))
	for i, c := range cols {
		placeholders[i] = "?"
		args[i] = rec[c]
	}

	// Build conflict update clause excluding natural-key columns and PK id,
	// with SQLite `IS NOT` change detection (mirrors Postgres IS DISTINCT FROM).
	nkSet := make(map[string]bool, len(section.NaturalKey))
	for _, nk := range section.NaturalKey {
		nkSet[nk] = true
	}
	setClauses := make([]string, 0, len(cols))
	diffClauses := make([]string, 0, len(cols))
	for _, c := range cols {
		if nkSet[c] || c == "id" {
			continue
		}
		setClauses = append(setClauses, fmt.Sprintf(`"%s" = excluded."%s"`, c, c))
		diffClauses = append(diffClauses, fmt.Sprintf(`"%s"."%s" IS NOT excluded."%s"`, section.Entity, c, c))
	}

	var query string
	if len(setClauses) > 0 {
		query = fmt.Sprintf(
			`INSERT INTO "%s" (%s) VALUES (%s) ON CONFLICT (%s) DO UPDATE SET %s WHERE %s`,
			section.Entity,
			quoteCols(cols),
			strings.Join(placeholders, ", "),
			quoteCols(section.NaturalKey),
			strings.Join(setClauses, ", "),
			strings.Join(diffClauses, " OR "),
		)
	} else {
		query = fmt.Sprintf(
			`INSERT INTO "%s" (%s) VALUES (%s) ON CONFLICT (%s) DO NOTHING`,
			section.Entity,
			quoteCols(cols),
			strings.Join(placeholders, ", "),
			quoteCols(section.NaturalKey),
		)
	}

	var res sql.Result
	var err error
	if tx != nil {
		res, err = tx.ExecContext(ctx, query, args...)
	} else {
		res, err = s.db.ExecContext(ctx, query, args...)
	}
	if err != nil {
		return false, fmt.Errorf("sqlite upsert %s: %w", section.Entity, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *sqliteFKSeedStore) Reset(ctx context.Context, entity string, _ bool) (int, error) {
	tx, _ := ctx.Value(tokenPolicySqliteTxKey{}).(*sql.Tx)
	q := fmt.Sprintf(`DELETE FROM "%s"`, entity)
	var res sql.Result
	var err error
	if tx != nil {
		res, err = tx.ExecContext(ctx, q)
	} else {
		res, err = s.db.ExecContext(ctx, q)
	}
	if err != nil {
		return 0, fmt.Errorf("sqlite reset %s: %w", entity, err)
	}
	n, err := res.RowsAffected()
	return int(n), err
}

func quoteCols(cols []string) string {
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = `"` + c + `"`
	}
	return strings.Join(quoted, ", ")
}

// TestAC4_SeedTokenPoliciesIdempotent proves AC4 for CAP-AUTH-TOKEN-TTL:
// seed/manifests/280-auth-token-policies.yaml is registered in 000-index.yaml,
// validates cleanly, includes canonical SEED-CORE parent rows for FK integrity,
// seeds all 5 platform_token_policies, all 5 acme tenant token_policies, and 1
// sample pending companion reauth_requests fixture (non-empty-string secret hash,
// future expiry > 2090, explicit null reset columns), reports 0 rows changed on
// an idempotent second run, and reloads cleanly on --reset.
func TestAC4_SeedTokenPoliciesIdempotent(t *testing.T) {
	root := tokenPolicyRepoRoot(t)
	manifestsDir := filepath.Join(root, "seed", "manifests")
	fsys := os.DirFS(manifestsDir)

	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("ValidateDir(seed/manifests): %v", err)
	}

	manifests, err := seed.LoadManifests(fsys)
	if err != nil {
		t.Fatalf("LoadManifests(seed/manifests): %v", err)
	}

	var tpManifest *seed.Manifest
	for i := range manifests {
		if manifests[i].File == "280-auth-token-policies.yaml" {
			tpManifest = &manifests[i]
			break
		}
	}
	if tpManifest == nil {
		t.Fatal("280-auth-token-policies.yaml not listed in seed/manifests/000-index.yaml")
	}

	sections := tpManifest.NormalizedSections()
	if len(sections) != 6 {
		t.Fatalf("expected 6 sections (accounts, users, memberships, platform_token_policies, token_policies, reauth_requests), got %d", len(sections))
	}

	byEntity := make(map[string]seed.Section, len(sections))
	for _, sec := range sections {
		byEntity[sec.Entity] = sec
	}

	wantCounts := map[string]int{
		"accounts":                1,
		"users":                   1,
		"memberships":             1,
		"platform_token_policies": 5,
		"token_policies":          5,
		"reauth_requests":         1,
	}
	for ent, want := range wantCounts {
		sec, ok := byEntity[ent]
		if !ok {
			t.Fatalf("missing section for entity %q", ent)
		}
		if len(sec.Records) != want {
			t.Fatalf("entity %q has %d records, want %d", ent, len(sec.Records), want)
		}
	}

	// Verify canonical SEED-CORE acme & owner IDs are wired across tenant entities.
	const (
		wantAcmeID  = "01J0000000000000000000ACME"
		wantOwnerID = "01J00000000000000000ACME01"
	)
	if got, _ := byEntity["accounts"].Records[0]["id"].(string); got != wantAcmeID {
		t.Fatalf("accounts[0].id = %q, want %q", got, wantAcmeID)
	}
	if got, _ := byEntity["users"].Records[0]["id"].(string); got != wantOwnerID {
		t.Fatalf("users[0].id = %q, want %q", got, wantOwnerID)
	}
	for _, rec := range byEntity["token_policies"].Records {
		if got, _ := rec["account_id"].(string); got != wantAcmeID {
			t.Errorf("token_policies account_id = %q, want %q", got, wantAcmeID)
		}
		if got, _ := rec["updated_by"].(string); got != wantOwnerID {
			t.Errorf("token_policies updated_by = %q, want %q", got, wantOwnerID)
		}
	}

	// Cross-check seeded platform bounds against CanonicalPlatformDefaults.
	defaults := authtp.CanonicalPlatformDefaults(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	seenClasses := make(map[string]bool, 5)
	for _, rec := range byEntity["platform_token_policies"].Records {
		cls, _ := rec["token_class"].(string)
		def, ok := defaults[cls]
		if !ok {
			t.Fatalf("unexpected seeded platform token_class %q", cls)
		}
		seenClasses[cls] = true
		if got, _ := rec["default_access_ttl_sec"].(int); int64(got) != def.DefaultAccessTTLSec {
			t.Errorf("%s default_access_ttl_sec = %d, want %d", cls, got, def.DefaultAccessTTLSec)
		}
		if got, _ := rec["max_max_lifetime_sec"].(int); int64(got) != def.MaxMaxLifetimeSec {
			t.Errorf("%s max_max_lifetime_sec = %d, want %d", cls, got, def.MaxMaxLifetimeSec)
		}
	}
	for _, cls := range storetp.AllTokenClasses {
		if !seenClasses[cls] {
			t.Errorf("missing platform_token_policies row for class %q", cls)
		}
	}

	// Verify reauth_requests fixture stores non-empty-input SHA-256 challenge_hash,
	// future expires_at > 2090, and explicit null reset fields.
	reauthRec := byEntity["reauth_requests"].Records[0]
	hashStr, _ := reauthRec["challenge_hash"].(string)
	if len(hashStr) != 64 {
		t.Fatalf("reauth_requests challenge_hash must be 64-char SHA-256 hex, got len=%d", len(hashStr))
	}
	if hashStr == storetp.HashSecret("") {
		t.Fatalf("reauth_requests challenge_hash must not be SHA-256 of empty string")
	}
	wantFixtureHash := storetp.HashSecret("rps_seed_cap_auth_token_ttl_fixture_v1")
	if hashStr != wantFixtureHash {
		t.Fatalf("reauth_requests challenge_hash = %q, want SHA-256 of fixture secret %q", hashStr, wantFixtureHash)
	}
	if _, hasPlain := reauthRec["poll_secret"]; hasPlain {
		t.Fatalf("reauth_requests seed must never store plaintext poll_secret")
	}
	expStr, _ := reauthRec["expires_at"].(string)
	expTime, err := time.Parse(time.RFC3339, expStr)
	if err != nil {
		t.Fatalf("parse reauth_requests expires_at %q: %v", expStr, err)
	}
	if expTime.Year() <= 2090 {
		t.Fatalf("reauth_requests expires_at = %s, want year > 2090 so fixture never expires in CI", expTime)
	}
	for _, nullField := range []string{"approved_by", "approved_at", "consumed_at"} {
		val, exists := reauthRec[nullField]
		if !exists || val != nil {
			t.Fatalf("reauth_requests %s must be explicitly null for idempotent re-seed reset, got exists=%v val=%v", nullField, exists, val)
		}
	}

	// Run seed.Runner twice + --reset on in-memory store.
	rawManifest, err := os.ReadFile(filepath.Join(manifestsDir, "280-auth-token-policies.yaml"))
	if err != nil {
		t.Fatalf("ReadFile(280-auth-token-policies.yaml): %v", err)
	}
	tpOnlyFS := fstest.MapFS{
		"000-index.yaml": {
			Data: []byte("version: 1\nmanifests:\n  - file: 280-auth-token-policies.yaml\n    owner: CAP-AUTH-TOKEN-TTL\n    description: Platform and Acme token policies plus sample companion re-auth fixture.\n"),
		},
		"280-auth-token-policies.yaml": {Data: rawManifest},
	}

	memStore := newTokenPolicyMemoryStore()
	runner, err := seed.NewRunner(memStore, seed.WithFS(tpOnlyFS))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(context.Background(), seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged != 14 {
		t.Fatalf("Run #1 RowsChanged=%d, want 14", r1.RowsChanged)
	}

	r2, err := runner.Run(context.Background(), seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 RowsChanged=%d, want 0 (idempotent)", r2.RowsChanged)
	}

	rReset, err := runner.Run(context.Background(), seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("Run --reset: %v", err)
	}
	if rReset.RowsReset != 14 || rReset.RowsChanged != 14 {
		t.Fatalf("Run --reset reset=%d changed=%d, want 14/14", rReset.RowsReset, rReset.RowsChanged)
	}
}

// TestAC4_SeedTokenPoliciesRealSQLForeignKeys applies 280-auth-token-policies.yaml
// through seed.Runner against a real SQLite database with PRAGMA foreign_keys = ON,
// verifying FK integrity, 0 rows changed on second run, and re-seed restoration
// of a consumed reauth_requests fixture (approved_by/approved_at/consumed_at -> NULL).
func TestAC4_SeedTokenPoliciesRealSQLForeignKeys(t *testing.T) {
	root := tokenPolicyRepoRoot(t)
	rawManifest, err := os.ReadFile(filepath.Join(root, "seed", "manifests", "280-auth-token-policies.yaml"))
	if err != nil {
		t.Fatalf("ReadFile(280-auth-token-policies.yaml): %v", err)
	}
	tpOnlyFS := fstest.MapFS{
		"000-index.yaml": {
			Data: []byte("version: 1\nmanifests:\n  - file: 280-auth-token-policies.yaml\n    owner: CAP-AUTH-TOKEN-TTL\n    description: Platform and Acme token policies plus sample companion re-auth fixture.\n"),
		},
		"280-auth-token-policies.yaml": {Data: rawManifest},
	}

	sqlStore := newSQLiteFKSeedStore(t)
	runner, err := seed.NewRunner(sqlStore, seed.WithFS(tpOnlyFS))
	if err != nil {
		t.Fatalf("NewRunner(sqlStore): %v", err)
	}

	ctx := context.Background()
	r1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("SQL FK Run #1 failed: %v", err)
	}
	if r1.RowsChanged != 14 {
		t.Fatalf("SQL FK Run #1 RowsChanged=%d, want 14", r1.RowsChanged)
	}

	r2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("SQL FK Run #2 failed: %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("SQL FK Run #2 RowsChanged=%d, want 0 (idempotent)", r2.RowsChanged)
	}

	// Simulate consuming the fixture reauth_requests row, then confirm re-seeding
	// resets status='pending' and NULLs approved_by, approved_at, consumed_at.
	if _, err := sqlStore.db.ExecContext(ctx,
		`UPDATE reauth_requests SET status = 'consumed', approved_by = '01J00000000000000000ACME01', approved_at = '2026-12-12T13:00:00Z', consumed_at = '2026-12-12T13:01:00Z' WHERE id = '01J00000000000000000000701'`,
	); err != nil {
		t.Fatalf("simulate consumed fixture: %v", err)
	}

	r3, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("SQL FK Run #3 (restore consumed fixture) failed: %v", err)
	}
	if r3.RowsChanged != 1 {
		t.Fatalf("SQL FK Run #3 RowsChanged=%d, want 1 (restored fixture)", r3.RowsChanged)
	}

	var status string
	var approvedBy, approvedAt, consumedAt sql.NullString
	if err := sqlStore.db.QueryRowContext(ctx,
		`SELECT status, approved_by, approved_at, consumed_at FROM reauth_requests WHERE id = '01J00000000000000000000701'`,
	).Scan(&status, &approvedBy, &approvedAt, &consumedAt); err != nil {
		t.Fatalf("query restored fixture: %v", err)
	}
	if status != "pending" || approvedBy.Valid || approvedAt.Valid || consumedAt.Valid {
		t.Fatalf("fixture not cleanly restored: status=%q approved_by=%v approved_at=%v consumed_at=%v",
			status, approvedBy, approvedAt, consumedAt)
	}

	// Full --reset must delete in reverse FK order and reinsert cleanly.
	rReset, err := runner.Run(ctx, seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("SQL FK Run --reset failed: %v", err)
	}
	if rReset.RowsReset != 14 || rReset.RowsChanged != 14 {
		t.Fatalf("SQL FK Run --reset reset=%d changed=%d, want 14/14", rReset.RowsReset, rReset.RowsChanged)
	}
}

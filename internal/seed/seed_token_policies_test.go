package seed_test

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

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

type inMemoryMultiEntityStore struct {
	mu     sync.Mutex
	tables map[string]map[string]seed.Record
}

func newInMemoryMultiEntityStore() *inMemoryMultiEntityStore {
	return &inMemoryMultiEntityStore{
		tables: make(map[string]map[string]seed.Record),
	}
}

func (s *inMemoryMultiEntityStore) InTx(ctx context.Context, fn func(context.Context) error) error {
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

func (s *inMemoryMultiEntityStore) Upsert(_ context.Context, section seed.Section, record seed.Record) (bool, error) {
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

func (s *inMemoryMultiEntityStore) Reset(_ context.Context, entity string, _ bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.tables[entity])
	s.tables[entity] = make(map[string]seed.Record)
	return n, nil
}

var _ ports.Tx = (*inMemoryMultiEntityStore)(nil)

// TestAC4_SeedTokenPoliciesIdempotent proves AC4 for CAP-AUTH-TOKEN-TTL:
// seed/manifests/280-auth-token-policies.yaml is registered in 000-index.yaml,
// validates cleanly, seeds all 5 platform_token_policies, all 5 acme tenant
// token_policies, and 1 sample pending companion reauth_requests fixture, and
// reports 0 rows changed on an idempotent second run and clean reload on --reset.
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
	if len(sections) != 3 {
		t.Fatalf("expected 3 sections (platform_token_policies, token_policies, reauth_requests), got %d", len(sections))
	}
	if sections[0].Entity != "platform_token_policies" || len(sections[0].Records) != 5 {
		t.Fatalf("platform_token_policies section = %q (%d records), want 5", sections[0].Entity, len(sections[0].Records))
	}
	if sections[1].Entity != "token_policies" || len(sections[1].Records) != 5 {
		t.Fatalf("token_policies section = %q (%d records), want 5", sections[1].Entity, len(sections[1].Records))
	}
	if sections[2].Entity != "reauth_requests" || len(sections[2].Records) != 1 {
		t.Fatalf("reauth_requests section = %q (%d records), want 1", sections[2].Entity, len(sections[2].Records))
	}

	// Cross-check seeded platform bounds against CanonicalPlatformDefaults.
	defaults := authtp.CanonicalPlatformDefaults(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	seenClasses := make(map[string]bool, 5)
	for _, rec := range sections[0].Records {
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

	// Verify reauth_requests fixture stores only a 64-hex SHA-256 challenge_hash (never plaintext).
	reauthRec := sections[2].Records[0]
	hashStr, _ := reauthRec["challenge_hash"].(string)
	if len(hashStr) != 64 {
		t.Fatalf("reauth_requests challenge_hash must be 64-char SHA-256 hex, got len=%d", len(hashStr))
	}
	if _, hasPlain := reauthRec["poll_secret"]; hasPlain {
		t.Fatalf("reauth_requests seed must never store plaintext poll_secret")
	}

	// Run seed.Runner twice + --reset to prove idempotency (rowsChanged == 0 on 2nd run).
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

	store := newInMemoryMultiEntityStore()
	runner, err := seed.NewRunner(store, seed.WithFS(tpOnlyFS))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(context.Background(), seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged != 11 {
		t.Fatalf("Run #1 RowsChanged=%d, want 11", r1.RowsChanged)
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
	if rReset.RowsReset != 11 || rReset.RowsChanged != 11 {
		t.Fatalf("Run --reset reset=%d changed=%d, want 11/11", rReset.RowsReset, rReset.RowsChanged)
	}
}

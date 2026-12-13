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

	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func profileRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// inMemoryUsersProfileStore is a transactional ports.Tx + seed.Store double for
// the users entity keyed by natural key [email].
type inMemoryUsersProfileStore struct {
	mu   sync.Mutex
	rows map[string]seed.Record
}

func newInMemoryUsersProfileStore() *inMemoryUsersProfileStore {
	return &inMemoryUsersProfileStore{rows: make(map[string]seed.Record)}
}

func (s *inMemoryUsersProfileStore) InTx(ctx context.Context, fn func(context.Context) error) error {
	s.mu.Lock()
	snap := make(map[string]seed.Record, len(s.rows))
	for k, v := range s.rows {
		snap[k] = maps.Clone(v)
	}
	s.mu.Unlock()

	if err := fn(ctx); err != nil {
		s.mu.Lock()
		s.rows = snap
		s.mu.Unlock()
		return err
	}
	return nil
}

func (s *inMemoryUsersProfileStore) Upsert(_ context.Context, section seed.Section, record seed.Record) (bool, error) {
	if section.Entity != "users" {
		return false, fmt.Errorf("unexpected entity %q", section.Entity)
	}
	email, _ := record["email"].(string)
	if strings.TrimSpace(email) == "" {
		return false, fmt.Errorf("users record missing natural key email")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.rows[email]; ok && reflect.DeepEqual(existing, record) {
		return false, nil
	}
	s.rows[email] = maps.Clone(record)
	return true, nil
}

func (s *inMemoryUsersProfileStore) Reset(_ context.Context, entity string, _ bool) (int, error) {
	if entity != "users" {
		return 0, fmt.Errorf("unexpected entity %q", entity)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.rows)
	s.rows = make(map[string]seed.Record)
	return n, nil
}

var _ ports.Tx = (*inMemoryUsersProfileStore)(nil)

// TestAC4_SeedUserProfilesIdempotent proves AC4:
// seed/manifests/282-user-profiles.yaml is registered in 000-index.yaml,
// validates cleanly, seeds profile metadata for owner@acme.test,
// admin@acme.test, member@acme.test, and owner@globex.test, and reports
// rowsChanged == 0 on a second idempotent run.
func TestAC4_SeedUserProfilesIdempotent(t *testing.T) {
	root := profileRepoRoot(t)
	manifestsDir := filepath.Join(root, "seed", "manifests")
	fsys := os.DirFS(manifestsDir)

	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("ValidateDir(seed/manifests): %v", err)
	}

	manifests, err := seed.LoadManifests(fsys)
	if err != nil {
		t.Fatalf("LoadManifests(seed/manifests): %v", err)
	}

	var profileManifest *seed.Manifest
	for i := range manifests {
		if manifests[i].File == "282-user-profiles.yaml" {
			profileManifest = &manifests[i]
			break
		}
	}
	if profileManifest == nil {
		t.Fatal("282-user-profiles.yaml not listed in seed/manifests/000-index.yaml")
	}

	raw, err := os.ReadFile(filepath.Join(manifestsDir, "282-user-profiles.yaml"))
	if err != nil {
		t.Fatalf("read 282-user-profiles.yaml: %v", err)
	}
	isolatedFS := fstest.MapFS{
		"000-index.yaml": &fstest.MapFile{
			Data: []byte("version: 1\nmanifests:\n  - file: 282-user-profiles.yaml\n    owner: CAP-USER-PROFILE\n"),
		},
		"282-user-profiles.yaml": &fstest.MapFile{Data: raw},
	}

	store := newInMemoryUsersProfileStore()
	runner, err := seed.NewRunner(store, seed.WithFS(isolatedFS))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	ctx := context.Background()

	run1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if run1.RowsChanged != 4 {
		t.Fatalf("Run #1 RowsChanged = %d, want 4", run1.RowsChanged)
	}

	for _, email := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test", "owner@globex.test"} {
		rec, ok := store.rows[email]
		if !ok {
			t.Fatalf("missing seeded profile row for %s", email)
		}
		if rec["locale"] == "" || rec["timezone"] == "" {
			t.Fatalf("seeded profile for %s missing locale/timezone: %+v", email, rec)
		}
	}

	run2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if run2.RowsChanged != 0 {
		t.Fatalf("Run #2 RowsChanged = %d, want 0 (idempotency violation)", run2.RowsChanged)
	}
}

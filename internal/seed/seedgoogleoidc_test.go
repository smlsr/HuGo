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

func googleOIDCRepoRoot(t *testing.T) string {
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
	for tbl, rows := range s.tables {
		cp := make(map[string]seed.Record, len(rows))
		for k, v := range rows {
			cp[k] = maps.Clone(v)
		}
		snap[tbl] = cp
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
	for _, col := range section.NaturalKey {
		v, ok := record[col]
		if !ok {
			return false, fmt.Errorf("entity %s missing natural key %s", section.Entity, col)
		}
		keyParts = append(keyParts, fmt.Sprint(v))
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
	tbl := s.tables[entity]
	n := len(tbl)
	delete(s.tables, entity)
	return n, nil
}

var _ ports.Tx = (*inMemoryMultiEntityStore)(nil)

// TestSeedGoogleOIDCPresetIdempotent proves seed/manifests/281-google-oidc-preset.yaml
// is registered in 000-index.yaml, validates cleanly with a valid ports.SecretRef,
// seeds the Google OIDC preset with jit_provision=true, and reports 0 rows changed
// on an idempotent second run.
func TestSeedGoogleOIDCPresetIdempotent(t *testing.T) {
	root := googleOIDCRepoRoot(t)
	manifestsDir := filepath.Join(root, "seed", "manifests")
	fsys := os.DirFS(manifestsDir)

	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("ValidateDir(seed/manifests): %v", err)
	}

	manifests, err := seed.LoadManifests(fsys)
	if err != nil {
		t.Fatalf("LoadManifests(seed/manifests): %v", err)
	}

	var googleManifest *seed.Manifest
	for i := range manifests {
		if manifests[i].File == "281-google-oidc-preset.yaml" {
			googleManifest = &manifests[i]
			break
		}
	}
	if googleManifest == nil {
		t.Fatal("281-google-oidc-preset.yaml not listed in seed/manifests/000-index.yaml")
	}

	sections := googleManifest.NormalizedSections()
	if len(sections) != 2 || sections[0].Entity != "accounts" || sections[1].Entity != "oidc_providers" {
		t.Fatalf("281-google-oidc-preset.yaml sections = %+v, want [accounts, oidc_providers]", sections)
	}
	if len(sections[1].Records) != 1 {
		t.Fatalf("oidc_providers record count = %d, want 1", len(sections[1].Records))
	}
	rec := sections[1].Records[0]
	if got, _ := rec["idp"].(string); got != "google" {
		t.Errorf("idp = %q, want google", got)
	}
	if got, _ := rec["provider_preset"].(string); got != "google" {
		t.Errorf("provider_preset = %q, want google", got)
	}
	if got, _ := rec["jit_provision"].(bool); !got {
		t.Errorf("jit_provision = %v, want true", got)
	}
	if got, _ := rec["jit_default_plan_id"].(string); got != "free" {
		t.Errorf("jit_default_plan_id = %q, want free", got)
	}
	secretRef, _ := rec["secret_ref"].(string)
	if _, err := ports.ParseSecretRef(secretRef); err != nil {
		t.Errorf("secret_ref %q failed ports.ParseSecretRef: %v", secretRef, err)
	}

	rawPlans, err := os.ReadFile(filepath.Join(manifestsDir, "010-plans.yaml"))
	if err != nil {
		t.Fatalf("read 010-plans.yaml: %v", err)
	}
	rawGoogle, err := os.ReadFile(filepath.Join(manifestsDir, "281-google-oidc-preset.yaml"))
	if err != nil {
		t.Fatalf("read 281-google-oidc-preset.yaml: %v", err)
	}

	subFS := fstest.MapFS{
		"000-index.yaml": {
			Data: []byte("version: 1\nmanifests:\n  - file: 010-plans.yaml\n  - file: 281-google-oidc-preset.yaml\n"),
		},
		"010-plans.yaml":              {Data: rawPlans},
		"281-google-oidc-preset.yaml": {Data: rawGoogle},
	}

	store := newInMemoryMultiEntityStore()
	runner, err := seed.NewRunner(store, seed.WithFS(subFS))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(context.Background(), seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged == 0 {
		t.Fatalf("Run #1 RowsChanged = 0, want > 0")
	}

	r2, err := runner.Run(context.Background(), seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 RowsChanged = %d, want 0 (idempotent rerun)", r2.RowsChanged)
	}

	r3, err := runner.Run(context.Background(), seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("Run #3 (reset): %v", err)
	}
	if r3.RowsReset == 0 || r3.RowsChanged != r1.RowsChanged {
		t.Fatalf("Run #3 reset=%d changed=%d, want reset>0 changed=%d", r3.RowsReset, r3.RowsChanged, r1.RowsChanged)
	}
}

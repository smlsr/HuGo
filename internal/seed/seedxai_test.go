package seed_test

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/internal/engine/xai"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func xaiRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// inMemoryPriceListStore is a transactional ports.Tx + seed.Store double for
// the price_list entity used to prove seed idempotency without requiring a live DB.
type inMemoryPriceListStore struct {
	mu   sync.Mutex
	rows map[string]seed.Record
}

func newInMemoryPriceListStore() *inMemoryPriceListStore {
	return &inMemoryPriceListStore{rows: make(map[string]seed.Record)}
}

func (s *inMemoryPriceListStore) InTx(ctx context.Context, fn func(context.Context) error) error {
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

func (s *inMemoryPriceListStore) Upsert(_ context.Context, section seed.Section, record seed.Record) (bool, error) {
	if section.Entity != "price_list" {
		return false, fmt.Errorf("unexpected entity %q", section.Entity)
	}
	model, _ := record["model"].(string)
	if strings.TrimSpace(model) == "" {
		return false, fmt.Errorf("price_list record missing natural key model")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.rows[model]; ok && reflect.DeepEqual(existing, record) {
		return false, nil
	}
	s.rows[model] = maps.Clone(record)
	return true, nil
}

func (s *inMemoryPriceListStore) Reset(_ context.Context, entity string, _ bool) (int, error) {
	if entity != "price_list" {
		return 0, fmt.Errorf("unexpected entity %q", entity)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.rows)
	s.rows = make(map[string]seed.Record)
	return n, nil
}

var _ ports.Tx = (*inMemoryPriceListStore)(nil)

// TestAC5_SeedXAIModelsIdempotent proves AC-5:
// seed/manifests/255-xai-models.yaml is registered in 000-index.yaml, validates
// cleanly, seeds all 7 xai/grok-* price_list rows matching xai.CuratedCatalog()
// pricing, and reports 0 rows changed on an idempotent second run.
func TestAC5_SeedXAIModelsIdempotent(t *testing.T) {
	root := xaiRepoRoot(t)
	manifestsDir := filepath.Join(root, "seed", "manifests")
	fsys := os.DirFS(manifestsDir)

	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("ValidateDir(seed/manifests): %v", err)
	}

	manifests, err := seed.LoadManifests(fsys)
	if err != nil {
		t.Fatalf("LoadManifests(seed/manifests): %v", err)
	}

	var xaiManifest *seed.Manifest
	for i := range manifests {
		if manifests[i].File == "255-xai-models.yaml" {
			xaiManifest = &manifests[i]
			break
		}
	}
	if xaiManifest == nil {
		t.Fatal("255-xai-models.yaml not listed in seed/manifests/000-index.yaml")
	}

	sections := xaiManifest.NormalizedSections()
	if len(sections) != 1 || sections[0].Entity != "price_list" {
		t.Fatalf("255-xai-models.yaml sections = %+v, want 1 price_list section", sections)
	}
	if len(sections[0].Records) != 7 {
		t.Fatalf("255-xai-models.yaml record count = %d, want 7", len(sections[0].Records))
	}

	// Cross-check every seeded row against xai.CuratedCatalog() USD/MTok prices.
	curated := xai.CuratedCatalog()
	expectedByModel := make(map[string]xai.ModelSpec, len(curated))
	for _, spec := range curated {
		expectedByModel["xai/"+spec.Info.ID] = spec
	}

	for _, rec := range sections[0].Records {
		model, _ := rec["model"].(string)
		spec, ok := expectedByModel[model]
		if !ok {
			t.Fatalf("unexpected seeded model %q not in xai.CuratedCatalog()", model)
		}
		wantIn := int(math.Round(spec.Info.InputPerMTok * 1_000_000))
		wantOut := int(math.Round(spec.Info.OutputPerMTok * 1_000_000))
		gotIn, _ := rec["input_per_mtok_micros"].(int)
		gotOut, _ := rec["output_per_mtok_micros"].(int)
		if gotIn != wantIn || gotOut != wantOut {
			t.Errorf("model %s micros = (%d, %d), want (%d, %d)", model, gotIn, gotOut, wantIn, wantOut)
		}
		if up, _ := rec["upstream_model"].(string); up != model {
			t.Errorf("model %s upstream_model = %q, want %q", model, up, model)
		}
		if en, _ := rec["enabled"].(bool); !en {
			t.Errorf("model %s enabled = %v, want true", model, en)
		}
	}

	// Execute Runner twice against the transactional store to prove idempotency
	// for 255-xai-models.yaml independent of sibling manifests in 000-index.yaml.
	rawXAI, err := os.ReadFile(filepath.Join(manifestsDir, "255-xai-models.yaml"))
	if err != nil {
		t.Fatalf("ReadFile(255-xai-models.yaml): %v", err)
	}
	xaiOnlyFS := fstest.MapFS{
		"000-index.yaml": {
			Data: []byte("version: 1\nmanifests:\n  - file: 255-xai-models.yaml\n    owner: CAP-ENG-GROK\n    description: Curated xAI Grok model pricing catalog.\n"),
		},
		"255-xai-models.yaml": {Data: rawXAI},
	}
	store := newInMemoryPriceListStore()
	runner, err := seed.NewRunner(store, seed.WithFS(xaiOnlyFS))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(context.Background(), seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged != 7 || len(store.rows) != 7 {
		t.Fatalf("Run #1 rowsChanged=%d stored=%d, want 7/7", r1.RowsChanged, len(store.rows))
	}

	r2, err := runner.Run(context.Background(), seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 rowsChanged=%d, want 0 (idempotent)", r2.RowsChanged)
	}

	rReset, err := runner.Run(context.Background(), seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("Run --reset: %v", err)
	}
	if rReset.RowsReset != 7 || rReset.RowsChanged != 7 {
		t.Fatalf("Run --reset reset=%d changed=%d, want 7/7", rReset.RowsReset, rReset.RowsChanged)
	}

	// If TEST_DATABASE_URL is set, also prove PostgresStore idempotency directly.
	if dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")); dsn != "" {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		defer db.Close()
		pgStore, err := seed.NewPostgresStore(db)
		if err != nil {
			t.Fatalf("NewPostgresStore: %v", err)
		}
		pgRunner, err := seed.NewRunner(pgStore, seed.WithFS(fsys))
		if err != nil {
			t.Fatalf("NewRunner(pg): %v", err)
		}
		if _, err := pgRunner.Run(context.Background(), seed.RunOptions{}); err != nil {
			t.Fatalf("pg Run #1: %v", err)
		}
		pgR2, err := pgRunner.Run(context.Background(), seed.RunOptions{})
		if err != nil {
			t.Fatalf("pg Run #2: %v", err)
		}
		if pgR2.RowsChanged != 0 {
			t.Fatalf("pg Run #2 rowsChanged=%d, want 0", pgR2.RowsChanged)
		}
	}
}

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

	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func notifyRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// inMemoryMultiEntityStore is a transactional ports.Tx + seed.Store test double
// that stores arbitrary entity tables keyed by natural key to verify idempotent
// seeding and --reset semantics for 283-notification-endpoints.yaml.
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
		cp := make(map[string]seed.Record, len(rows))
		for k, r := range rows {
			cp[k] = maps.Clone(r)
		}
		snap[ent] = cp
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
	keyParts := make([]string, len(section.NaturalKey))
	for i, k := range section.NaturalKey {
		keyParts[i] = fmt.Sprint(record[k])
	}
	nk := strings.Join(keyParts, "|")
	if nk == "" {
		return false, fmt.Errorf("empty natural key for entity %s", section.Entity)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tables[section.Entity] == nil {
		s.tables[section.Entity] = make(map[string]seed.Record)
	}
	if existing, ok := s.tables[section.Entity][nk]; ok && reflect.DeepEqual(existing, record) {
		return false, nil
	}
	s.tables[section.Entity][nk] = maps.Clone(record)
	return true, nil
}

func (s *inMemoryMultiEntityStore) Reset(_ context.Context, entity string, _ bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.tables[entity])
	s.tables[entity] = make(map[string]seed.Record)
	return n, nil
}

func TestAC4_SeedNotificationEndpointsIdempotent(t *testing.T) {
	ctx := context.Background()
	manifestsDir := filepath.Join(notifyRepoRoot(t), "seed", "manifests")
	fsys := os.DirFS(manifestsDir)

	// 1) Validate the real seed/manifests directory including 000-index.yaml and 283-notification-endpoints.yaml.
	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("seed.ValidateDir(%s): %v", manifestsDir, err)
	}

	store := newInMemoryMultiEntityStore()
	runner, err := seed.NewRunner(store, seed.WithFS(fsys))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// 2) First run inserts all records.
	r1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged == 0 {
		t.Fatalf("Run #1 RowsChanged = 0, want > 0")
	}

	// 3) Second run must be strictly idempotent (RowsChanged == 0).
	r2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 RowsChanged = %d, want 0 (idempotent)", r2.RowsChanged)
	}

	// 4) Verify seeded human endpoints and companion exclusion invariant.
	devices := store.tables["devices"]
	pushTokens := store.tables["push_tokens"]

	wantHumanKinds := map[ports.NotificationEndpointKind]bool{
		ports.NotificationEndpointKindMacOS:   false,
		ports.NotificationEndpointKindIOS:     false,
		ports.NotificationEndpointKindWindows: false,
		ports.NotificationEndpointKindAndroid: false,
		ports.NotificationEndpointKindWeb:     false,
	}
	var companionDeviceID string
	for _, d := range devices {
		kind := ports.NotificationEndpointKind(fmt.Sprint(d["endpoint_kind"]))
		if kind == ports.NotificationEndpointKindCompanion {
			companionDeviceID = fmt.Sprint(d["id"])
			if enabled, ok := d["notifications_enabled"].(bool); ok && enabled {
				t.Errorf("companion device %s has notifications_enabled=true, want false", companionDeviceID)
			}
		} else if _, ok := wantHumanKinds[kind]; ok {
			wantHumanKinds[kind] = true
		}
	}
	if companionDeviceID == "" {
		t.Fatal("expected seeded headless companion device (Atlas box)")
	}
	for kind, found := range wantHumanKinds {
		if !found {
			t.Errorf("missing seeded human endpoint kind %q in 283-notification-endpoints.yaml", kind)
		}
	}

	if len(pushTokens) != 5 {
		t.Fatalf("seeded push_tokens len = %d, want 5 (all 5 human kinds, zero companion)", len(pushTokens))
	}
	for _, pt := range pushTokens {
		if fmt.Sprint(pt["device_id"]) == companionDeviceID {
			t.Fatalf("companion device %s must not have a seeded push token: %+v", companionDeviceID, pt)
		}
		if fmt.Sprint(pt["endpoint_kind"]) == string(ports.NotificationEndpointKindCompanion) {
			t.Fatalf("push_token has endpoint_kind=companion: %+v", pt)
		}
	}

	// 5) Reset + re-seed restores the exact same dataset.
	r3, err := runner.Run(ctx, seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("Run #3 (--reset): %v", err)
	}
	if r3.RowsReset == 0 || r3.RowsChanged == 0 {
		t.Fatalf("Run #3 (--reset) report = %+v, want non-zero reset and changed counts", r3)
	}
	r4, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #4 (post-reset idempotency): %v", err)
	}
	if r4.RowsChanged != 0 {
		t.Fatalf("Run #4 RowsChanged = %d, want 0", r4.RowsChanged)
	}
}

package seed_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"go.yaml.in/yaml/v4"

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

func loadManifestFromDisk(t *testing.T, path string) (seed.Manifest, bool) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return seed.Manifest{}, false
		}
		t.Fatalf("read %s: %v", path, err)
	}
	var m seed.Manifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	return m, true
}

func findSectionRecord(m seed.Manifest, entity, field, value string) (seed.Record, bool) {
	for _, sec := range m.Sections {
		if sec.Entity != entity {
			continue
		}
		for _, rec := range sec.Records {
			if fmt.Sprint(rec[field]) == value {
				return rec, true
			}
		}
	}
	return nil, false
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

	// 4) Verify seeded human endpoints, canonical companion exclusion, and Ed25519 keys.
	devices := store.tables["devices"]
	pushTokens := store.tables["push_tokens"]
	notifs := store.tables["notifications"]

	wantHumanKinds := map[ports.NotificationEndpointKind]bool{
		ports.NotificationEndpointKindMacOS:   false,
		ports.NotificationEndpointKindIOS:     false,
		ports.NotificationEndpointKindWindows: false,
		ports.NotificationEndpointKindAndroid: false,
		ports.NotificationEndpointKindWeb:     false,
	}
	var companionDeviceID string
	for _, d := range devices {
		rawKind := strings.ToLower(strings.TrimSpace(fmt.Sprint(d["kind"])))
		rawEpKind := strings.ToLower(strings.TrimSpace(fmt.Sprint(d["endpoint_kind"])))
		if d["endpoint_kind"] == nil {
			rawEpKind = ""
		}

		// Verify valid 32-byte Ed25519 public_key encoding on every seeded device.
		pk := fmt.Sprint(d["public_key"])
		if !strings.HasPrefix(pk, "base64:") {
			t.Errorf("device %v public_key %q missing base64: prefix", d["id"], pk)
		} else if decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(pk, "base64:")); decErr != nil || len(decoded) != 32 {
			t.Errorf("device %v public_key decoded len = %d (err=%v), want 32-byte Ed25519 key", d["id"], len(decoded), decErr)
		}

		if rawKind == string(ports.NotificationEndpointKindCompanion) || rawEpKind == string(ports.NotificationEndpointKindCompanion) {
			companionDeviceID = fmt.Sprint(d["id"])
			if rawVal, present := d["notifications_enabled"]; present {
				if enabled, ok := rawVal.(bool); ok && enabled {
					t.Errorf("companion device %s has notifications_enabled=true, want false", companionDeviceID)
				}
			}
			continue
		}

		if rawKind != "desktop" && rawKind != "server" {
			t.Errorf("human device %v has invalid Device.kind=%q, want desktop", d["id"], rawKind)
		}
		epKind := ports.NotificationEndpointKind(rawEpKind)
		if _, ok := wantHumanKinds[epKind]; ok {
			wantHumanKinds[epKind] = true
		}
	}
	if companionDeviceID != "01J0SEED000000000000DEV002" {
		t.Fatalf("companionDeviceID = %q, want canonical 01J0SEED000000000000DEV002", companionDeviceID)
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
		if fmt.Sprint(pt["account_id"]) != "01J0000000000000000000ACME" {
			t.Errorf("push_token %v account_id = %v, want 01J0000000000000000000ACME", pt["id"], pt["account_id"])
		}
		if fmt.Sprint(pt["user_id"]) != "01J00000000000000000ACME01" {
			t.Errorf("push_token %v user_id = %v, want 01J00000000000000000ACME01", pt["id"], pt["user_id"])
		}
	}

	// Verify seeded notifications 501 (account-wide) and 502 (private) exist without read_at/metadata.
	for _, id := range []string{"01J00000000000000000000501", "01J00000000000000000000502"} {
		rec, ok := notifs[id]
		if !ok {
			t.Fatalf("missing seeded notification %s", id)
		}
		if _, hasReadAt := rec["read_at"]; hasReadAt {
			t.Errorf("seeded notification %s must omit read_at so make seed stays idempotent after mark-read tests", id)
		}
		if _, hasMeta := rec["metadata"]; hasMeta {
			t.Errorf("seeded notification %s must omit metadata (column default applies)", id)
		}
	}
	if _, hasTargetUser := notifs["01J00000000000000000000501"]["target_user_id"]; hasTargetUser {
		t.Errorf("seeded notification 501 must omit target_user_id (account-wide)")
	}
	if got := fmt.Sprint(notifs["01J00000000000000000000502"]["target_user_id"]); got != "01J00000000000000000ACME01" {
		t.Errorf("seeded notification 502 target_user_id = %q, want 01J00000000000000000ACME01", got)
	}

	// 5) Mirror guard: when parent manifests exist in seed/manifests, 283's verbatim
	//    copies of acme, owner@acme.test, and acme-companion-01 must match byte-for-byte.
	m283, ok := loadManifestFromDisk(t, filepath.Join(manifestsDir, "283-notification-endpoints.yaml"))
	if !ok {
		t.Fatal("283-notification-endpoints.yaml not found")
	}
	mirrors := []struct {
		parentFile string
		entity     string
		field      string
		value      string
	}{
		{"020-accounts.yaml", "accounts", "slug", "acme"},
		{"030-users.yaml", "users", "email", "owner@acme.test"},
		{"210-devices.yaml", "devices", "name", "acme-companion-01"},
	}
	for _, mc := range mirrors {
		parent, exists := loadManifestFromDisk(t, filepath.Join(manifestsDir, mc.parentFile))
		if !exists {
			continue
		}
		wantRec, ok := findSectionRecord(parent, mc.entity, mc.field, mc.value)
		if !ok {
			t.Fatalf("%s missing %s[%s=%s]", mc.parentFile, mc.entity, mc.field, mc.value)
		}
		gotRec, ok := findSectionRecord(m283, mc.entity, mc.field, mc.value)
		if !ok {
			t.Fatalf("283-notification-endpoints.yaml missing mirrored %s[%s=%s]", mc.entity, mc.field, mc.value)
		}
		if !reflect.DeepEqual(gotRec, wantRec) {
			t.Errorf("283-notification-endpoints.yaml copy of %s[%s=%s] drifted from %s:\ngot:  %#v\nwant: %#v",
				mc.entity, mc.field, mc.value, mc.parentFile, gotRec, wantRec)
		}
	}

	// 6) Reset + re-seed restores the exact same dataset.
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
